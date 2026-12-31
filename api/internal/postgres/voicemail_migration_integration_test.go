//go:build integration

package postgres_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/postgres"
	"atsap-api/internal/shared/domain"
)

var voicemailTables = []string{"voicemail_mailboxes", "voicemail_greetings", "tenant_voicemail_settings", "extension_pins"}

// voicemailFixture is two tenants with extensions created before 0036, so
// the backfill has live data to work on.
type voicemailFixture struct {
	pool          *postgres.Pool
	tenantA       domain.TenantID
	tenantB       domain.TenantID
	ana, ben, bob string // extension ids: A's 1001 and 1002, B's 1001
}

func newVoicemailFixture(t *testing.T, databaseURL string) voicemailFixture {
	t.Helper()
	ctx := context.Background()
	pool, err := postgres.Open(ctx, databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	f := voicemailFixture{pool: pool, tenantA: domain.NewTenantID(), tenantB: domain.NewTenantID(),
		ana: uuid.NewString(), ben: uuid.NewString(), bob: uuid.NewString()}
	for _, tenant := range []domain.TenantID{f.tenantA, f.tenantB} {
		_, err := pool.Unwrap().Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`, tenant.String(), "vm-"+tenant.String())
		require.NoError(t, err)
	}
	f.extension(t, f.tenantA, f.ana, "1001", "Ana Ndip")
	f.extension(t, f.tenantA, f.ben, "1002", "Ben Tabi")
	f.extension(t, f.tenantB, f.bob, "1001", "Bob Other")
	return f
}

func (f voicemailFixture) extension(t *testing.T, tenant domain.TenantID, id, number, name string) {
	t.Helper()
	require.NoError(t, f.pool.WithTenant(context.Background(), tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO extensions (id, tenant_id, extension_number, display_name, auth_username, secret_digest)
			VALUES ($1, $2, $3, $4, $5, 'd')`, id, tenant.String(), number, name, "u"+uuid.NewString())
		return err
	}))
}

func (f voicemailFixture) exec(t *testing.T, tenant domain.TenantID, sql string, args ...any) error {
	t.Helper()
	return f.pool.WithTenant(context.Background(), tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
}

func (f voicemailFixture) count(t *testing.T, tenant domain.TenantID, sql string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, f.pool.WithTenant(context.Background(), tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, sql, args...).Scan(&n)
	}))
	return n
}

func (f voicemailFixture) mailboxOf(t *testing.T, tenant domain.TenantID, extension string) string {
	t.Helper()
	var id string
	require.NoError(t, f.pool.WithTenant(context.Background(), tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM voicemail_mailboxes WHERE extension_id = $1`, extension).Scan(&id)
	}))
	return id
}

func tableExists(t *testing.T, pool *postgres.Pool, table string) bool {
	t.Helper()
	var exists bool
	require.NoError(t, pool.Unwrap().QueryRow(context.Background(), `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists))
	return exists
}

// Scenario "Extensions that existed before voicemail have mailboxes"
// (pbx-voicemail task 1.2, design D2): 0036 gives every existing extension
// of every tenant one enabled mailbox numbered and named as the extension,
// with the default limits; extensions keep their RLS; down drops the four
// tables, and up again backfills once more, still one per extension.
func TestMigration0036_BackfillsOneMailboxPerExtension(t *testing.T) {
	databaseURL := flowGraphDatabaseURL(t)
	_ = postgres.MigrateDownAll(databaseURL, migrationsDir(t))
	t.Cleanup(func() { _ = postgres.MigrateDownAll(databaseURL, migrationsDir(t)) })
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 35))
	f := newVoicemailFixture(t, databaseURL)
	ctx := context.Background()

	backfilled := func() {
		t.Helper()
		type row struct {
			number, name string
			enabled      bool
			maxMessages  int
			maxSeconds   int
			email        *string
		}
		read := func(tenant domain.TenantID, extension string) row {
			var r row
			require.NoError(t, f.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT number, name, enabled, max_messages, max_message_seconds, notify_email
					FROM voicemail_mailboxes WHERE extension_id = $1`, extension).
					Scan(&r.number, &r.name, &r.enabled, &r.maxMessages, &r.maxSeconds, &r.email)
			}))
			return r
		}
		assert.Equal(t, row{"1001", "Ana Ndip", true, 100, 180, nil}, read(f.tenantA, f.ana))
		assert.Equal(t, row{"1002", "Ben Tabi", true, 100, 180, nil}, read(f.tenantA, f.ben))
		assert.Equal(t, row{"1001", "Bob Other", true, 100, 180, nil}, read(f.tenantB, f.bob))
		assert.Equal(t, 2, f.count(t, f.tenantA, `SELECT count(*) FROM voicemail_mailboxes`), "one mailbox per extension")
		assert.Equal(t, 1, f.count(t, f.tenantB, `SELECT count(*) FROM voicemail_mailboxes`))
	}

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 36))
	backfilled()
	var forced bool
	require.NoError(t, f.pool.Unwrap().QueryRow(ctx,
		`SELECT relrowsecurity AND relforcerowsecurity FROM pg_class WHERE relname = 'extensions'`).Scan(&forced))
	assert.True(t, forced, "the backfill restores extensions' FORCE RLS")
	var unscoped int
	require.NoError(t, f.pool.Unwrap().QueryRow(ctx, `SELECT count(*) FROM extensions`).Scan(&unscoped))
	assert.Zero(t, unscoped, "extensions stay invisible without a tenant")

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 35), "down to 35")
	for _, table := range voicemailTables {
		assert.False(t, tableExists(t, f.pool, table), "down drops %s", table)
	}
	assert.Equal(t, 2, f.count(t, f.tenantA, `SELECT count(*) FROM extensions`), "down keeps the extensions")

	require.NoError(t, postgres.MigrateUp(databaseURL, migrationsDir(t)), "up again")
	backfilled()
}

// Migration 0036's schema (task 1.2, design D2, LLD-03 §3.4 item 5): the
// four tables are FORCE RLS and invisible without a tenant; the checks
// hold the documented ranges and greeting kinds; composite foreign keys
// refuse another tenant's extension or mailbox; an extension delete
// cascades to its mailbox, greetings and PIN; the engine role reads none
// of them.
func TestMigration0036_ConstraintsRLSCascadeAndEngineRole(t *testing.T) {
	databaseURL := flowGraphDatabaseURL(t)
	_ = postgres.MigrateDownAll(databaseURL, migrationsDir(t))
	t.Cleanup(func() { _ = postgres.MigrateDownAll(databaseURL, migrationsDir(t)) })
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 35))
	f := newVoicemailFixture(t, databaseURL)
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 36))
	ctx := context.Background()

	for _, table := range voicemailTables {
		var forced bool
		require.NoError(t, f.pool.Unwrap().QueryRow(ctx,
			`SELECT relrowsecurity AND relforcerowsecurity FROM pg_class WHERE relname = $1`, table).Scan(&forced))
		assert.True(t, forced, "%s is FORCE RLS", table)
	}

	ana := f.mailboxOf(t, f.tenantA, f.ana)
	bob := f.mailboxOf(t, f.tenantB, f.bob)

	// voicemail_mailboxes: ranges, uniqueness, composite FK.
	set := func(column string, value any) error {
		return f.exec(t, f.tenantA, `UPDATE voicemail_mailboxes SET `+pgx.Identifier{column}.Sanitize()+` = $2 WHERE id = $1`, ana, value)
	}
	for _, bad := range []struct {
		column string
		value  any
	}{{"max_messages", 9}, {"max_messages", 1001}, {"max_message_seconds", 9}, {"max_message_seconds", 601}, {"name", ""}} {
		assert.Error(t, set(bad.column, bad.value), "%s = %v is refused", bad.column, bad.value)
	}
	require.NoError(t, set("max_messages", 1000))
	require.NoError(t, set("max_message_seconds", 10))
	mailbox := func(tenant domain.TenantID, extension, number string) error {
		return f.exec(t, tenant, `INSERT INTO voicemail_mailboxes (id, tenant_id, extension_id, number, name) VALUES ($1, $2, $3, $4, 'x')`,
			uuid.NewString(), tenant.String(), extension, number)
	}
	assert.Error(t, mailbox(f.tenantA, f.ana, "1901"), "one mailbox per extension")
	assert.Error(t, mailbox(f.tenantA, f.ben, "1001"), "one mailbox per number")
	assert.Error(t, mailbox(f.tenantA, f.bob, "1901"), "another tenant's extension is refused (composite FK)")
	assert.Error(t, f.exec(t, f.tenantA, `INSERT INTO voicemail_mailboxes (id, tenant_id, number, name) VALUES ($1, $2, '1901', 'x')`,
		uuid.NewString(), f.tenantA.String()), "a mailbox belongs to an extension")

	// voicemail_greetings: the four kinds, one of each, the tenant's mailbox.
	greeting := func(tenant domain.TenantID, mailboxID, kind string) error {
		return f.exec(t, tenant, `INSERT INTO voicemail_greetings (tenant_id, mailbox_id, kind, storage_key, store_ref, duration_ms)
			VALUES ($1, $2, $3, $4, 'platform:local', 3000)`, tenant.String(), mailboxID, kind, "k/"+uuid.NewString())
	}
	for _, kind := range []string{"unavailable", "busy", "name", "temporary"} {
		require.NoError(t, greeting(f.tenantA, ana, kind), "kind %s", kind)
	}
	assert.Error(t, greeting(f.tenantA, ana, "busy"), "one greeting of each kind")
	assert.Error(t, greeting(f.tenantA, ana, "holiday"), "only the four kinds")
	assert.Error(t, greeting(f.tenantA, bob, "busy"), "another tenant's mailbox is refused (composite FK)")

	// tenant_voicemail_settings: defaults and ranges.
	require.NoError(t, f.exec(t, f.tenantA, `INSERT INTO tenant_voicemail_settings (tenant_id) VALUES ($1)`, f.tenantA.String()))
	var retention, linkDays int
	var requirePin bool
	require.NoError(t, f.pool.WithTenant(ctx, f.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT retention_days, email_link_days, require_pin_own_device FROM tenant_voicemail_settings`).
			Scan(&retention, &linkDays, &requirePin)
	}))
	assert.Equal(t, []any{180, 7, true}, []any{retention, linkDays, requirePin})
	for _, bad := range []string{`retention_days = 6`, `retention_days = 3651`, `email_link_days = 0`, `email_link_days = 31`} {
		assert.Error(t, f.exec(t, f.tenantA, `UPDATE tenant_voicemail_settings SET `+bad), "%s is refused", bad)
	}

	// extension_pins: the tenant's extension only.
	pin := func(tenant domain.TenantID, extension string) error {
		return f.exec(t, tenant, `INSERT INTO extension_pins (tenant_id, extension_id, pin_hash) VALUES ($1, $2, '$argon2id$x')`,
			tenant.String(), extension)
	}
	require.NoError(t, pin(f.tenantA, f.ana))
	assert.Error(t, pin(f.tenantA, f.ana), "one PIN per extension")
	assert.Error(t, pin(f.tenantA, f.bob), "another tenant's extension is refused (composite FK)")
	assert.Error(t, f.exec(t, f.tenantA, `UPDATE extension_pins SET failures = -1`), "failures are never negative")

	for _, table := range voicemailTables {
		var unscoped int
		require.NoError(t, f.pool.Unwrap().QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{table}.Sanitize()).Scan(&unscoped))
		assert.Zero(t, unscoped, "no tenant scope sees nothing in %s", table)
		assert.Zero(t, f.count(t, f.tenantB, `SELECT count(*) FROM `+pgx.Identifier{table}.Sanitize()+` WHERE tenant_id = $1`, f.tenantA.String()),
			"tenant B sees none of A's %s", table)
	}

	// The engine role reads none of them.
	engine, err := pgx.Connect(ctx, engineDatabaseURL(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = engine.Close(ctx) })
	for _, table := range voicemailTables {
		var n int
		err := engine.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{table}.Sanitize()).Scan(&n)
		assert.Error(t, err, "the engine role has no grant on %s", table)
	}

	// An extension delete takes its mailbox, greetings and PIN with it.
	require.NoError(t, f.exec(t, f.tenantA, `DELETE FROM extensions WHERE id = $1`, f.ana))
	assert.Zero(t, f.count(t, f.tenantA, `SELECT count(*) FROM voicemail_mailboxes WHERE extension_id = $1`, f.ana))
	assert.Zero(t, f.count(t, f.tenantA, `SELECT count(*) FROM voicemail_greetings`))
	assert.Zero(t, f.count(t, f.tenantA, `SELECT count(*) FROM extension_pins`))
	assert.Equal(t, 1, f.count(t, f.tenantA, `SELECT count(*) FROM voicemail_mailboxes`), "Ben's mailbox stays")
}

// pbx-voicemail task 4.3 (design D8, SPIKE-V2): migration 0051 lifts
// voicemail_mailboxes RLS inside its migration transaction so the backfill
// actually updates pre-existing ps_endpoints and ps_aors rows when run as the
// NOBYPASSRLS migrator role (atsapbx_app), restores FORCE RLS, cleans up on
// down, and is idempotent on re-up.
func TestMigration0051_BackfillsEndpointMailboxes(t *testing.T) {
	databaseURL := flowGraphDatabaseURL(t)
	_ = postgres.MigrateDownAll(databaseURL, migrationsDir(t))
	t.Cleanup(func() { _ = postgres.MigrateDownAll(databaseURL, migrationsDir(t)) })

	// Migrate to the pre-0051 schema (0048_self_signup).
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 48))

	ctx := context.Background()
	pool, err := postgres.Open(ctx, databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	tenantA := domain.NewTenantID()
	tenantB := domain.NewTenantID()
	extA := uuid.NewString()
	extB := uuid.NewString()
	mbA := uuid.NewString()
	mbB := uuid.NewString()
	epA := "e_" + strings.ReplaceAll(extA, "-", "")
	epB := "e_" + strings.ReplaceAll(extB, "-", "")
	wantMwiA := "vm_" + strings.ReplaceAll(mbA, "-", "")
	wantMwiB := "vm_" + strings.ReplaceAll(mbB, "-", "")

	for _, pair := range []struct {
		tenant domain.TenantID
		extID  string
		mbID   string
		epID   string
		number string
	}{
		{tenantA, extA, mbA, epA, "1001"},
		{tenantB, extB, mbB, epB, "1001"},
	} {
		_, err := pool.Unwrap().Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`, pair.tenant.String(), "mwi-"+pair.tenant.String())
		require.NoError(t, err)
		require.NoError(t, pool.WithTenant(ctx, pair.tenant, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO extensions (id, tenant_id, extension_number, display_name, auth_username, secret_digest)
				VALUES ($1, $2, $3, 'User', $4, 'd')`, pair.extID, pair.tenant.String(), pair.number, pair.epID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO voicemail_mailboxes (id, tenant_id, extension_id, number, name)
				VALUES ($1, $2, $3, $4, 'User')`, pair.mbID, pair.tenant.String(), pair.extID, pair.number)
			return err
		}))
		// Pre-0051 projection: ps_endpoints and ps_aors exist with NULL mailboxes.
		_, err = pool.Unwrap().Exec(ctx, `INSERT INTO ps_aors (id, max_contacts) VALUES ($1, 1)`, pair.epID)
		require.NoError(t, err)
		_, err = pool.Unwrap().Exec(ctx, `INSERT INTO ps_endpoints (id, aors) VALUES ($1, $1)`, pair.epID)
		require.NoError(t, err)
	}

	assertBackfilled := func() {
		t.Helper()
		for _, want := range []struct {
			epID   string
			mwi    string
			notMwi string
		}{
			{epA, wantMwiA, wantMwiB},
			{epB, wantMwiB, wantMwiA},
		} {
			var epMailboxes, epFlag, aorMailboxes *string
			require.NoError(t, pool.Unwrap().QueryRow(ctx,
				`SELECT mailboxes, mwi_subscribe_replaces_unsolicited FROM ps_endpoints WHERE id = $1`, want.epID).
				Scan(&epMailboxes, &epFlag))
			require.NotNil(t, epMailboxes, "ps_endpoints.mailboxes must be backfilled for %s", want.epID)
			require.NotNil(t, epFlag, "ps_endpoints.mwi_subscribe_replaces_unsolicited must be set for %s", want.epID)
			assert.Equal(t, want.mwi, *epMailboxes)
			assert.NotEqual(t, want.notMwi, *epMailboxes)
			assert.Equal(t, "yes", *epFlag)

			require.NoError(t, pool.Unwrap().QueryRow(ctx,
				`SELECT mailboxes FROM ps_aors WHERE id = $1`, want.epID).
				Scan(&aorMailboxes))
			require.NotNil(t, aorMailboxes, "ps_aors.mailboxes must be backfilled for %s", want.epID)
			assert.Equal(t, want.mwi, *aorMailboxes)
			assert.NotEqual(t, want.notMwi, *aorMailboxes)
		}

		// voicemail_mailboxes must still have RLS and FORCE RLS enabled.
		var rls, forceRLS bool
		require.NoError(t, pool.Unwrap().QueryRow(ctx,
			`SELECT relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = 'voicemail_mailboxes'`).
			Scan(&rls, &forceRLS))
		assert.True(t, rls, "voicemail_mailboxes must keep ENABLE ROW LEVEL SECURITY")
		assert.True(t, forceRLS, "voicemail_mailboxes must keep FORCE ROW LEVEL SECURITY")
	}

	// Up to 51: both tenants' endpoints and AORs are backfilled.
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 51))
	assertBackfilled()

	// Down to 48: mailboxes are cleared to NULL and the column is gone.
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 48))
	for _, epID := range []string{epA, epB} {
		var epMailboxes, aorMailboxes *string
		require.NoError(t, pool.Unwrap().QueryRow(ctx, `SELECT mailboxes FROM ps_endpoints WHERE id = $1`, epID).Scan(&epMailboxes))
		require.NoError(t, pool.Unwrap().QueryRow(ctx, `SELECT mailboxes FROM ps_aors WHERE id = $1`, epID).Scan(&aorMailboxes))
		assert.Nil(t, epMailboxes, "down must clear ps_endpoints.mailboxes")
		assert.Nil(t, aorMailboxes, "down must clear ps_aors.mailboxes")
	}
	var colExists bool
	require.NoError(t, pool.Unwrap().QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_name = 'ps_endpoints' AND column_name = 'mwi_subscribe_replaces_unsolicited'
		)`).Scan(&colExists))
	assert.False(t, colExists, "down must drop mwi_subscribe_replaces_unsolicited")

	// Up to 51 again: idempotent backfill produces the same state.
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 51))
	assertBackfilled()
}
