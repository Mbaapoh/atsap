//go:build integration

package application_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identityapp "atsap-api/internal/identity/application"
	identitydomain "atsap-api/internal/identity/domain"
	identityports "atsap-api/internal/identity/ports"
	identitypg "atsap-api/internal/identity/postgres"
	"atsap-api/internal/pbx/acl/asterisk"
	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

const testRealm = "asterisk"

func testDatabaseURL(t *testing.T) string {
	t.Helper()
	if v := os.Getenv("DATABASE_URL"); v != "" {
		return v
	}
	return "postgres://atsapbx_app:devpassword123@localhost:15432/atsapbx_test?sslmode=disable"
}

func migrationsDir(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Join(filepath.Dir(thisFile), "..", "..", "..", "migrations")
}

// fakeAuthorizer records what was asked and can be told to refuse, so a
// test can prove authorization happens BEFORE anything is written rather
// than inferring it from a happy path.
// fakeAuthorizer is safe for concurrent use: the concurrency suites call
// the service from several goroutines.
type fakeAuthorizer struct {
	mu    sync.Mutex
	deny  error
	calls []string
}

func (f *fakeAuthorizer) AuthorizeAction(_ context.Context, _ shareddomain.PrincipalID, action, resource string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, action+" on "+resource)
	return f.deny
}

// failingProjector wraps the real one and fails on demand, so atomicity
// can be proven rather than assumed.
type failingProjector struct {
	ports.EndpointProjector
	failProject      error
	failRemove       error
	failProjectTrunk error
}

func (f *failingProjector) ProjectExtension(ctx context.Context, tx pgx.Tx, e domain.Extension) error {
	if f.failProject != nil {
		return f.failProject
	}
	return f.EndpointProjector.ProjectExtension(ctx, tx, e)
}

func (f *failingProjector) RemoveExtension(ctx context.Context, tx pgx.Tx, id shareddomain.ExtensionID) error {
	if f.failRemove != nil {
		return f.failRemove
	}
	return f.EndpointProjector.RemoveExtension(ctx, tx, id)
}

type harness struct {
	pool      *corepostgres.Pool
	svc       *application.Service
	authz     *fakeAuthorizer
	projector *failingProjector
	identity  *identitypg.Store
	extCap    *atomic.Int64 // the licence's extension cap; 0 = unlimited
	tenant    shareddomain.TenantID
	ctx       context.Context
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	url := testDatabaseURL(t)
	_ = corepostgres.MigrateDownAll(url, migrationsDir(t))
	require.NoError(t, corepostgres.MigrateUp(url, migrationsDir(t)))
	t.Cleanup(func() { _ = corepostgres.MigrateDownAll(url, migrationsDir(t)) })

	pool, err := corepostgres.Open(context.Background(), url)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	identityStore := identitypg.NewStore(pool)
	tenant := identitydomain.Tenant{
		ID:            shareddomain.NewTenantID(),
		Name:          "Acme",
		Status:        identitydomain.TenantActive,
		ResidencyZone: "EU",
	}
	require.NoError(t, identityStore.CreateTenant(context.Background(), tenant, 0))

	authz := &fakeAuthorizer{}
	engine := asterisk.NewProjector(asterisk.Config{
		Realm:           testRealm,
		SIPTransport:    "transport-udp",
		WebRTCTransport: "transport-wss",
	}, pool)
	// As the app does at startup (D-77): the carrier ingress exists.
	require.NoError(t, engine.EnsureIngress(context.Background()))
	projector := &failingProjector{EndpointProjector: engine}

	extCap := &atomic.Int64{}
	capSource := ports.ExtensionCapFunc(func(context.Context) (int, error) { return int(extCap.Load()), nil })
	svc := application.NewService(pool, pbxpg.NewStore(), pbxpg.NewTrunkStore(), pbxpg.NewRouteStore(), capSource, projector, authz, identityStore, testRealm).
		WithAssignments(pbxpg.NewAssignmentStore(), identityStore).
		// Every extension has a mailbox, created and renamed with it
		// (pbx-voicemail design D2), as in production.
		WithMailboxes(pbxpg.NewMailboxStore())

	ctx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{
		TenantID:    tenant.ID,
		PrincipalID: shareddomain.NewPrincipalID(),
	})

	return &harness{pool: pool, svc: svc, authz: authz, projector: projector, identity: identityStore, extCap: extCap, tenant: tenant.ID, ctx: ctx}
}

func (h *harness) create(t *testing.T, number string) ports.CreatedExtension {
	t.Helper()
	got, err := h.svc.CreateExtension(h.ctx, ports.CreateExtensionCommand{
		TenantID: h.tenant, Number: number, DisplayName: "Ext " + number, DeviceType: domain.DeviceSIP,
		Outbound: domain.OutboundInternational,
	})
	require.NoError(t, err)
	return got
}

// countRow counts rows on tables with NO row-level security — the ps_*
// projection. It uses the raw pool deliberately.
func (h *harness) countRow(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, h.pool.Unwrap().QueryRow(context.Background(), query, args...).Scan(&n))
	return n
}

// countTenantRow counts rows on RLS-protected tables (extensions,
// audit_logs). Those are invisible without a tenant context — which is
// RLS doing its job, and was worth discovering here rather than in
// production: an unscoped read simply returns nothing rather than
// failing, so a test that forgets the context quietly asserts against an
// empty set.
func (h *harness) countTenantRow(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, query, args...).Scan(&n)
	}))
	return n
}

// --- 5.1: domain row, projection and audit in one transaction --------

func TestCreateExtension_WritesDomainProjectionAndAudit(t *testing.T) {
	h := newHarness(t)
	created := h.create(t, "1000")

	id := domain.EndpointIdentifier(created.Extension.ID)

	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM extensions WHERE id = $1`, created.Extension.ID.String()))
	assert.Equal(t, 1, h.countRow(t, `SELECT count(*) FROM ps_endpoints WHERE id = $1`, id))
	assert.Equal(t, 1, h.countRow(t, `SELECT count(*) FROM ps_auths WHERE id = $1`, id))
	assert.Equal(t, 1, h.countRow(t, `SELECT count(*) FROM ps_aors WHERE id = $1`, id))
	assert.Equal(t, 1, h.countTenantRow(t,
		`SELECT count(*) FROM audit_logs WHERE resource_id = $1 AND action = 'extension.created'`,
		created.Extension.ID.String()))

	// The generated secret is returned once and is a real credential for
	// the digest that was stored.
	require.NotEmpty(t, created.Secret)
	var digest string
	require.NoError(t, h.pool.Unwrap().QueryRow(context.Background(),
		`SELECT md5_cred FROM ps_auths WHERE id = $1`, id).Scan(&digest))
	assert.Equal(t, domain.HA1(created.Extension.AuthUsername, testRealm, created.Secret), digest,
		"the projected digest must be the HA1 of the secret handed to the caller, or the device cannot register")

	assert.Equal(t, domain.StatusNotRegistered, created.Extension.Registration)
	assert.Contains(t, h.authz.calls[0], "extension.create", "authorization must precede the write")
}

func TestCreateExtension_RefusedWithoutPermission(t *testing.T) {
	h := newHarness(t)
	h.authz.deny = identityports.ErrPermissionDenied

	_, err := h.svc.CreateExtension(h.ctx, ports.CreateExtensionCommand{
		TenantID: h.tenant, Number: "1000", DisplayName: "Nope", DeviceType: domain.DeviceSIP,
	})
	require.ErrorIs(t, err, identityports.ErrPermissionDenied)
	assert.Zero(t, h.countTenantRow(t, `SELECT count(*) FROM extensions`), "a refused call must write nothing")
	assert.Zero(t, h.countRow(t, `SELECT count(*) FROM ps_endpoints WHERE id <> 'carrier-ingress'`))
}

func TestCreateExtension_RejectsInvalidNumber(t *testing.T) {
	h := newHarness(t)
	_, err := h.svc.CreateExtension(h.ctx, ports.CreateExtensionCommand{
		TenantID: h.tenant, Number: "10*", DisplayName: "Bad", DeviceType: domain.DeviceSIP,
	})
	require.ErrorIs(t, err, ports.ErrInvalidInput)
	assert.Zero(t, h.countTenantRow(t, `SELECT count(*) FROM extensions`))
}

// --- 5.2: atomicity, both directions ---------------------------------

func TestCreateExtension_ProjectionFailureLeavesNoDomainRow(t *testing.T) {
	h := newHarness(t)
	h.projector.failProject = errors.New("engine unavailable")

	_, err := h.svc.CreateExtension(h.ctx, ports.CreateExtensionCommand{
		TenantID: h.tenant, Number: "1000", DisplayName: "Ext", DeviceType: domain.DeviceSIP,
	})
	require.Error(t, err)

	assert.Zero(t, h.countTenantRow(t, `SELECT count(*) FROM extensions`),
		"a failed projection must leave no extension: the console must never show one no phone can register to")
	assert.Zero(t, h.countTenantRow(t, `SELECT count(*) FROM audit_logs`),
		"and no audit record of something that did not happen")
}

func TestCreateExtension_DomainFailureLeavesNoProjection(t *testing.T) {
	h := newHarness(t)
	first := h.create(t, "1000")

	// A duplicate number fails the domain write; the projection for it
	// must not survive. Any extra ps_* row would be an orphan the engine
	// would honour and the platform would not know about.
	before := h.countRow(t, `SELECT count(*) FROM ps_endpoints WHERE id <> 'carrier-ingress'`)
	_, err := h.svc.CreateExtension(h.ctx, ports.CreateExtensionCommand{
		TenantID: h.tenant, Number: "1000", DisplayName: "Duplicate", DeviceType: domain.DeviceSIP,
	})
	require.ErrorIs(t, err, ports.ErrNumberTaken)

	assert.Equal(t, before, h.countRow(t, `SELECT count(*) FROM ps_endpoints WHERE id <> 'carrier-ingress'`),
		"a failed domain write must leave no engine state behind")
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM extensions`))
	_ = first
}

// --- 5.3: update, delete, rotation -----------------------------------

func TestUpdateExtension_ReprojectsAndAudits(t *testing.T) {
	h := newHarness(t)
	created := h.create(t, "1000")
	id := domain.EndpointIdentifier(created.Extension.ID)

	require.NoError(t, h.svc.UpdateExtension(h.ctx, ports.UpdateExtensionCommand{
		TenantID: h.tenant, ID: created.Extension.ID,
		DisplayName: "Renamed", DeviceType: domain.DeviceWebRTC,
	}))

	got, err := h.svc.GetExtension(h.ctx, h.tenant, created.Extension.ID)
	require.NoError(t, err)
	assert.Equal(t, "Renamed", got.DisplayName)

	var transport string
	require.NoError(t, h.pool.Unwrap().QueryRow(context.Background(),
		`SELECT transport FROM ps_endpoints WHERE id = $1`, id).Scan(&transport))
	assert.Equal(t, "transport-wss", transport,
		"a device-type change the engine never learns about is a change that did not happen")

	assert.Equal(t, 1, h.countTenantRow(t,
		`SELECT count(*) FROM audit_logs WHERE action = 'extension.updated'`))
}

func TestDeleteExtension_RemovesDomainAndProjection(t *testing.T) {
	h := newHarness(t)
	created := h.create(t, "1000")
	id := domain.EndpointIdentifier(created.Extension.ID)

	require.NoError(t, h.svc.DeleteExtension(h.ctx, h.tenant, created.Extension.ID))

	assert.Zero(t, h.countTenantRow(t, `SELECT count(*) FROM extensions WHERE id = $1`, created.Extension.ID.String()))
	for _, table := range []string{"ps_endpoints", "ps_auths", "ps_aors"} {
		assert.Zero(t, h.countRow(t, `SELECT count(*) FROM `+table+` WHERE id = $1`, id),
			"%s must be deprovisioned with the extension", table)
	}
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM audit_logs WHERE action = 'extension.deleted'`))
}

// The projection is only reached after RLS authorized the domain delete
// (design D9). Deleting an id the tenant cannot see must therefore leave
// the engine untouched — this is the cross-tenant deprovisioning hole,
// asserted at the layer that closes it.
func TestDeleteExtension_UnknownIdLeavesProjectionIntact(t *testing.T) {
	h := newHarness(t)
	created := h.create(t, "1000")
	id := domain.EndpointIdentifier(created.Extension.ID)

	err := h.svc.DeleteExtension(h.ctx, h.tenant, shareddomain.NewExtensionID())
	require.ErrorIs(t, err, ports.ErrNotFound)

	assert.Equal(t, 1, h.countRow(t, `SELECT count(*) FROM ps_endpoints WHERE id = $1`, id),
		"a delete that removed no domain row must never reach the unguarded projection")
}

// pbx-ivr-flow-graph 5.1 (design D7), scenario "Deleting an extension a
// flow uses": an extension any active revision routes to is refused,
// naming the flows; an inactive revision does not block. A menu option, a
// menu fallback and a v1 row (converted on read) all count.
func TestDeleteExtension_RefusedWhileAnActiveRevisionTargetsIt(t *testing.T) {
	h := newFlowHarness(t)
	option := h.createExtension(t, "1701")
	fallback := h.createExtension(t, "1702")
	v1Closed := h.createExtension(t, "1703")

	// Flow 4601: revision 1 (v1) rings a fresh extension; revision 2, now
	// active, rings option on key 1. The fresh one is only in revision 1.
	f1 := h.createFlow(t, "4601")
	inactiveOnly := *f1.Config.OpenExtensionID
	require.NoError(t, h.publishCandidate(t, f1.ID, graphDoc("menu", map[string]string{
		"menu":  menuNode(`"1":"sales"`),
		"sales": gotoNode("extension", option.Extension.ID.String()),
	})))

	// Flow 4602: key 1 rings option too; no input falls back to fallback.
	f2 := h.createFlow(t, "4602")
	require.NoError(t, h.publishCandidate(t, f2.ID, graphDoc("menu", map[string]string{
		"menu":  strings.Replace(menuNode(`"1":"sales"`), `"options"`, `"no_input":"late","options"`, 1),
		"sales": gotoNode("extension", option.Extension.ID.String()),
		"late":  gotoNode("extension", fallback.Extension.ID.String()),
	})))

	// Flow 4603: an active v1 row whose closed branch rings v1Closed.
	f3 := h.createFlow(t, "4603")
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, open_extension_id, closed_extension_id,
			business_start_minute, business_end_minute, schema_version, graph, published_by)
			VALUES ($1, $2, 2, $3, $4, 540, 1020, 1, NULL, $5)`,
			h.tenant.String(), f3.ID.String(), f3.Config.OpenExtensionID.String(), v1Closed.Extension.ID.String(), uuid.New())
		return err
	}))
	_, err := h.svc.RollbackFlow(h.ctx, h.tenant, f3.ID, 2)
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		id    shareddomain.ExtensionID
		flows []string
	}{
		{name: "menu option in two flows", id: option.Extension.ID, flows: []string{"Flow 4601", "Flow 4602"}},
		{name: "menu fallback", id: fallback.Extension.ID, flows: []string{"Flow 4602"}},
		{name: "v1 row", id: v1Closed.Extension.ID, flows: []string{"Flow 4603"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := h.svc.DeleteExtension(h.ctx, h.tenant, tc.id)
			require.ErrorIs(t, err, ports.ErrExtensionInUse)
			var inUse *ports.ExtensionInUseError
			require.True(t, errors.As(err, &inUse))
			assert.Equal(t, tc.flows, inUse.Flows, "the refusal names the flows, sorted")
			_, gerr := h.svc.GetExtension(h.ctx, h.tenant, tc.id)
			assert.NoError(t, gerr, "the extension remains")
		})
	}

	t.Run("an inactive revision does not block", func(t *testing.T) {
		require.NoError(t, h.svc.DeleteExtension(h.ctx, h.tenant, inactiveOnly))
		_, gerr := h.svc.GetExtension(h.ctx, h.tenant, inactiveOnly)
		assert.ErrorIs(t, gerr, ports.ErrNotFound)
	})
}

// pbx-ivr-flow-graph 5.1 (design D7): a delete and a publish naming the
// same extension serialize on its row. The delete locks it FOR UPDATE
// before the in-use check; publish validation reads it FOR KEY SHARE. Each
// subtest holds one side's lock in its own transaction, proves the other
// side waits on it, then commits: the waiter re-reads and refuses, so no
// published flow is left ringing a deleted extension.
func TestExtensionDeleteAndPublish_SerializeOnTheExtensionRow(t *testing.T) {
	h := newFlowHarness(t)
	store := pbxpg.NewStore()

	t.Run("a delete waits for a publish holding the key-share lock, then refuses", func(t *testing.T) {
		ext := h.createExtension(t, "1881")
		f := h.createFlow(t, "4891")
		done := make(chan error, 1)
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := store.GetForKeyShare(ctx, tx, h.tenant, ext.Extension.ID); err != nil {
				return err
			}
			// What the publish then writes: an active revision ringing ext.
			if _, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_start_minute, business_end_minute, schema_version, graph, published_by)
				VALUES ($1, $2, 2, 0, 0, 2, $3::jsonb, $4)`, h.tenant.String(), f.ID.String(),
				graphDoc("ring", map[string]string{"ring": gotoNode("extension", ext.Extension.ID.String())}), uuid.New()); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE ivr_flows SET active_version = 2 WHERE id = $1`, f.ID.String()); err != nil {
				return err
			}
			go func() { done <- h.svc.DeleteExtension(h.ctx, h.tenant, ext.Extension.ID) }()
			h.waitForLockWaiter(t, done)
			return nil
		}))
		err := receive(t, done)
		require.ErrorIs(t, err, ports.ErrExtensionInUse, "the delete re-checks after the publish commits")
		_, gerr := h.svc.GetExtension(h.ctx, h.tenant, ext.Extension.ID)
		assert.NoError(t, gerr, "the extension remains")
	})

	t.Run("a publish naming the extension waits for a delete holding it, then refuses", func(t *testing.T) {
		ext := h.createExtension(t, "1882")
		f := h.createFlow(t, "4892")
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_start_minute, business_end_minute, schema_version, graph, published_by)
				VALUES ($1, $2, 2, 0, 0, 2, $3::jsonb, $4)`, h.tenant.String(), f.ID.String(),
				graphDoc("ring", map[string]string{"ring": gotoNode("extension", ext.Extension.ID.String())}), uuid.New())
			return err
		}))
		done := make(chan error, 1)
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := store.GetForUpdate(ctx, tx, h.tenant, ext.Extension.ID); err != nil {
				return err
			}
			go func() {
				_, err := h.svc.RollbackFlow(h.ctx, h.tenant, f.ID, 2)
				done <- err
			}()
			h.waitForLockWaiter(t, done)
			return store.Delete(ctx, tx, h.tenant, ext.Extension.ID)
		}))
		err := receive(t, done)
		require.ErrorIs(t, err, ports.ErrInvalidInput, "validation re-reads after the delete commits")
		assert.ErrorIs(t, err, domain.ErrGraphExtensionNotFound)
	})
}

// waitForLockWaiter returns once another session of this database waits
// on a row lock, failing if the operation behind done finished instead.
// It polls on its own connection: pg_stat_activity is a per-transaction
// snapshot inside the lock holder's transaction.
func (h *flowHarness) waitForLockWaiter(t *testing.T, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("the operation finished instead of waiting on the lock: %v", err)
		default:
		}
		var waiting int
		require.NoError(t, h.pool.Unwrap().QueryRow(context.Background(),
			`SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting))
		if waiting > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no session waited on the lock")
}

func receive(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the waiting operation never finished")
		return nil
	}
}

func TestRegenerateSecret_ReplacesTheCredential(t *testing.T) {
	h := newHarness(t)
	created := h.create(t, "1000")
	id := domain.EndpointIdentifier(created.Extension.ID)

	rotated, err := h.svc.RegenerateSecret(h.ctx, h.tenant, created.Extension.ID)
	require.NoError(t, err)
	require.NotEmpty(t, rotated.Secret)
	assert.NotEqual(t, created.Secret, rotated.Secret)

	var digest string
	require.NoError(t, h.pool.Unwrap().QueryRow(context.Background(),
		`SELECT md5_cred FROM ps_auths WHERE id = $1`, id).Scan(&digest))
	assert.Equal(t, domain.HA1(created.Extension.AuthUsername, testRealm, rotated.Secret), digest,
		"the new secret must authenticate")
	assert.NotEqual(t, domain.HA1(created.Extension.AuthUsername, testRealm, created.Secret), digest,
		"and the old one must not — a rotation exists to end two live credentials, not create them")
}

// --- 5.4: listing carries registration state -------------------------

func TestListExtensions_AttachesRegistrationStatus(t *testing.T) {
	h := newHarness(t)
	registered := h.create(t, "1000")
	_ = h.create(t, "1001")

	// Standing in for Asterisk, which writes contacts itself.
	_, err := h.pool.Unwrap().Exec(context.Background(),
		`INSERT INTO ps_contacts (id, endpoint, uri, expiration_time)
		 VALUES ($1, $2, $3, extract(epoch from now())::bigint + 3600)`,
		"c1", domain.EndpointIdentifier(registered.Extension.ID), "sip:x@10.0.0.1:5060")
	require.NoError(t, err)

	views, err := h.svc.ListExtensions(h.ctx, h.tenant, ports.Page{Limit: 10})
	require.NoError(t, err)
	require.Len(t, views, 2)

	byNumber := map[string]ports.ExtensionView{}
	for _, v := range views {
		byNumber[v.Number] = v
	}
	assert.Equal(t, domain.StatusRegistered, byNumber["1000"].Registration)
	assert.Equal(t, domain.StatusNotRegistered, byNumber["1001"].Registration,
		"an extension with no contact defaults to not registered rather than being omitted")
}

// --- 5.5: no audit row carries credential material -------------------

func TestAuditRows_NeverContainCredentialMaterial(t *testing.T) {
	h := newHarness(t)
	created := h.create(t, "1000")

	require.NoError(t, h.svc.UpdateExtension(h.ctx, ports.UpdateExtensionCommand{
		TenantID: h.tenant, ID: created.Extension.ID,
		DisplayName: "Renamed", DeviceType: domain.DeviceSIP,
	}))
	rotated, err := h.svc.RegenerateSecret(h.ctx, h.tenant, created.Extension.ID)
	require.NoError(t, err)
	require.NoError(t, h.svc.DeleteExtension(h.ctx, h.tenant, created.Extension.ID))

	var states []string
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT coalesce(before_state::text, '') || coalesce(after_state::text, '') FROM audit_logs`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			states = append(states, s)
		}
		return rows.Err()
	}))

	var digest string
	n := 0
	for _, state := range states {
		n++

		assert.NotContains(t, state, created.Secret, "the generated plaintext must never be audited")
		assert.NotContains(t, state, rotated.Secret, "nor a rotated one")
		digest = domain.HA1(created.Extension.AuthUsername, testRealm, created.Secret)
		assert.NotContains(t, state, digest, "nor the stored digest, which is password-equivalent")
		assert.NotContains(t, strings.ToLower(state), "secret_digest",
			"the field must be absent by construction, not merely empty")
	}
	assert.GreaterOrEqual(t, n, 4, "create, update, rotate and delete must each be audited")
}

// --- pbx-voicemail 3.5: no-answer fallback --------------------------------

func (h *inboundHarness) mailboxForExtension(t *testing.T, extID shareddomain.ExtensionID) ports.MailboxRecord {
	t.Helper()
	var mb ports.MailboxRecord
	mbStore := pbxpg.NewMailboxStore()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		mb, err = mbStore.GetMailboxByExtension(ctx, tx, h.tenant, extID)
		return err
	}))
	return mb
}

// coverage.md: "No answer reaches the mailbox" (I, 3.5).
func TestResolveInbound_DIDToExtensionCarriesNoAnswerWhenMailboxEnabled(t *testing.T) {
	h := newInboundHarness(t)
	ext := h.createExtension(t, "1001")
	callerExt := h.createExtension(t, "1002")
	mb := h.mailboxForExtension(t, ext.Extension.ID)

	_, err := h.svc.CreateInboundNumber(h.ctx, ports.CreateInboundNumberCommand{
		TenantID: h.tenant, Number: "442071234568", ExtensionID: ext.Extension.ID,
	})
	require.NoError(t, err)
	trunk := h.createTrunk(t, "carrier", "203.0.113.11", 30)

	// Carrier DID -> extension carries NoAnswer + RingSeconds=20.
	didDecision := h.route(t, trunkSource(trunk.ID), "+442071234568", "+1555000111")
	assert.Equal(t, telephonyports.RefusalNone, didDecision.Refuse)
	assert.Equal(t, domain.VoicemailNoAnswerSeconds, didDecision.RingSeconds)
	require.NotNil(t, didDecision.NoAnswer)
	assert.Equal(t, string(domain.FlowDestVoicemail), didDecision.NoAnswer.Kind)
	parsed, err := domain.ParseVoicemailRef(didDecision.NoAnswer.Ref)
	require.NoError(t, err)
	assert.Equal(t, mb.Mailbox.ID, parsed.MailboxID)

	// Desk phone -> extension also carries NoAnswer + RingSeconds=20.
	deskDecision := h.route(t, extSource(callerExt.Extension.ID), "1001", extSource(callerExt.Extension.ID))
	assert.Equal(t, telephonyports.RefusalNone, deskDecision.Refuse)
	assert.Equal(t, domain.VoicemailNoAnswerSeconds, deskDecision.RingSeconds)
	require.NotNil(t, deskDecision.NoAnswer)
	parsedDesk, err := domain.ParseVoicemailRef(deskDecision.NoAnswer.Ref)
	require.NoError(t, err)
	assert.Equal(t, mb.Mailbox.ID, parsedDesk.MailboxID)
}

// coverage.md: "An extension with no phone registered reaches the mailbox at once" (I, 3.5).
func TestResolveInbound_UnregisteredExtensionWithMailboxResolvesVoicemail(t *testing.T) {
	h := newInboundHarness(t)
	ext := h.createExtension(t, "1003")
	mb := h.mailboxForExtension(t, ext.Extension.ID)
	_, err := h.svc.CreateInboundNumber(h.ctx, ports.CreateInboundNumberCommand{
		TenantID: h.tenant, Number: "442071234569", ExtensionID: ext.Extension.ID,
	})
	require.NoError(t, err)
	trunk := h.createTrunk(t, "carrier", "203.0.113.12", 30)

	// Extension has no registered SIP contact; ResolveInbound still supplies
	// the NoAnswer fallback so telephony continues straight to voicemail on 480.
	decision := h.route(t, trunkSource(trunk.ID), "+442071234569", "+1555000222")
	require.NotNil(t, decision.NoAnswer)
	assert.Equal(t, domain.VoicemailNoAnswerSeconds, decision.RingSeconds)

	// Continue with unreachable (480) returns a live deposit session playing unavailable.
	res, err := h.svc.Continue(context.Background(), telephonyports.ContinueRequest{
		TenantID:     h.tenant,
		CallID:       shareddomain.NewCallID(),
		CallerNumber: "+1555000222",
		Target:       *decision.NoAnswer,
		Cause:        telephonyports.ContinueCauseUnreachable,
	})
	require.NoError(t, err)
	require.NotNil(t, res.Voicemail)
	assert.Empty(t, res.Refused)

	unavailCmds, err := res.Voicemail.Start(context.Background())
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(unavailCmds), 2)
	assert.Equal(t, telephonyports.MediaCommandAnswer, unavailCmds[0].Kind)
	assert.Equal(t, telephonyports.MediaCommandPlay, unavailCmds[1].Kind)
	assert.Contains(t, unavailCmds[1].Media, "sound:vm-isunavail")

	// Continue with busy (486) returns a deposit session playing the busy greeting.
	busyRes, err := h.svc.Continue(context.Background(), telephonyports.ContinueRequest{
		TenantID:     h.tenant,
		CallID:       shareddomain.NewCallID(),
		CallerNumber: "+1555000222",
		Target:       *decision.NoAnswer,
		Cause:        telephonyports.ContinueCauseBusy,
	})
	require.NoError(t, err)
	require.NotNil(t, busyRes.Voicemail)
	busyCmds, err := busyRes.Voicemail.Start(context.Background())
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(busyCmds), 2)
	assert.Contains(t, busyCmds[1].Media, "sound:vm-isonphone")

	// Disabling the mailbox between ResolveInbound and Continue refuses cleanly.
	disabled := mb.Mailbox.Config
	disabled.Enabled = false
	mbStore := pbxpg.NewMailboxStore()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return mbStore.UpdateMailboxConfig(ctx, tx, h.tenant, mb.Mailbox.ID, disabled, time.Now().UTC())
	}))

	refusedRes, err := h.svc.Continue(context.Background(), telephonyports.ContinueRequest{
		TenantID:     h.tenant,
		CallID:       shareddomain.NewCallID(),
		CallerNumber: "+1555000222",
		Target:       *decision.NoAnswer,
		Cause:        telephonyports.ContinueCauseNoAnswer,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.ReasonVoicemailUnavailable, refusedRes.Refused)
	assert.Nil(t, refusedRes.Voicemail)
}

// coverage.md: "A disabled mailbox keeps today's behaviour" (I, 3.5).
func TestResolveInbound_DisabledMailboxCarriesNoFallback(t *testing.T) {
	h := newInboundHarness(t)
	ext := h.createExtension(t, "1004")
	mb := h.mailboxForExtension(t, ext.Extension.ID)
	disabled := mb.Mailbox.Config
	disabled.Enabled = false
	mbStore := pbxpg.NewMailboxStore()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return mbStore.UpdateMailboxConfig(ctx, tx, h.tenant, mb.Mailbox.ID, disabled, time.Now().UTC())
	}))

	_, err := h.svc.CreateInboundNumber(h.ctx, ports.CreateInboundNumberCommand{
		TenantID: h.tenant, Number: "442071234570", ExtensionID: ext.Extension.ID,
	})
	require.NoError(t, err)
	trunk := h.createTrunk(t, "carrier", "203.0.113.13", 30)

	decision := h.route(t, trunkSource(trunk.ID), "+442071234570", "+1555000333")
	assert.Equal(t, telephonyports.RefusalNone, decision.Refuse)
	assert.Nil(t, decision.NoAnswer)
	assert.Zero(t, decision.RingSeconds)
}
