//go:build integration

package asterisk_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/acl/asterisk"
	"atsap-api/internal/pbx/domain"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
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
	return filepath.Join(filepath.Dir(thisFile), "..", "..", "..", "..", "migrations")
}

type harness struct {
	pool      *corepostgres.Pool
	projector *asterisk.Projector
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

	return &harness{
		pool: pool,
		projector: asterisk.NewProjector(asterisk.Config{
			Realm:           testRealm,
			SIPTransport:    "transport-udp",
			WebRTCTransport: "transport-wss",
			Domain:          "pbx.example.test",
		}, pool),
	}
}

// inTx runs fn in a plain transaction. The projection tables carry no
// RLS, so no tenant context is needed to reach them — which is exactly
// why the write path is gated upstream (design D9).
func (h *harness) inTx(t *testing.T, fn func(ctx context.Context, tx pgx.Tx) error) error {
	t.Helper()
	ctx := context.Background()
	tx, err := h.pool.Unwrap().Begin(ctx)
	require.NoError(t, err)
	if err := fn(ctx, tx); err != nil {
		_ = tx.Rollback(ctx)
		return err
	}
	return tx.Commit(ctx)
}

func newExtension(number string, device domain.DeviceType) domain.Extension {
	id := shareddomain.NewExtensionID()
	username := domain.EndpointIdentifier(id)
	return domain.Extension{
		ID:           id,
		TenantID:     shareddomain.NewTenantID(),
		Number:       number,
		DisplayName:  "Test " + number,
		AuthUsername: username,
		SecretDigest: domain.HA1(username, testRealm, "a-generated-secret"),
		DeviceType:   device,
		CreatedAt:    time.Now().UTC(),
		UpdatedAt:    time.Now().UTC(),
	}
}

// TestProjectExtension_WritesAllThreeRows covers task 4.2.
func TestProjectExtension_WritesAllThreeRows(t *testing.T) {
	h := newHarness(t)
	ext := newExtension("1000", domain.DeviceSIP)
	id := domain.EndpointIdentifier(ext.ID)

	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return h.projector.ProjectExtension(ctx, tx, ext)
	}))

	ctx := context.Background()

	var (
		transport, aors, auth, dialplanContext, allow string
	)
	require.NoError(t, h.pool.Unwrap().QueryRow(ctx,
		`SELECT transport, aors, auth, context, allow FROM ps_endpoints WHERE id = $1`, id,
	).Scan(&transport, &aors, &auth, &dialplanContext, &allow))
	assert.Equal(t, "transport-udp", transport)
	assert.Equal(t, id, aors, "the endpoint points at its own aor")
	assert.Equal(t, id, auth, "the endpoint points at its own auth")
	assert.Equal(t, "stasis-in", dialplanContext,
		"every endpoint enters Stasis — pbx-core generates no dialplan (D-47)")
	assert.Equal(t, "ulaw,alaw", allow)

	// The credential assertion that matters: the HA1 is stored and the
	// plaintext password column is empty. A recoverable secret here would
	// undo the whole reason for auth_type=md5 (LLD-03 §7.3).
	var (
		authType, username, digest, realm string
		password                          *string
	)
	require.NoError(t, h.pool.Unwrap().QueryRow(ctx,
		`SELECT auth_type, username, md5_cred, realm, password FROM ps_auths WHERE id = $1`, id,
	).Scan(&authType, &username, &digest, &realm, &password))
	assert.Equal(t, "md5", authType)
	assert.Equal(t, id, username, "the SIP username is the endpoint identifier, not a second value")
	assert.Equal(t, ext.SecretDigest, digest)
	assert.Equal(t, testRealm, realm, "a realm mismatch yields a credential that can never authenticate")
	assert.Nil(t, password, "no plaintext password may ever be written")

	var maxContacts int
	var removeExisting string
	require.NoError(t, h.pool.Unwrap().QueryRow(ctx,
		`SELECT max_contacts, remove_existing FROM ps_aors WHERE id = $1`, id,
	).Scan(&maxContacts, &removeExisting))
	assert.Equal(t, 1, maxContacts)
	assert.Equal(t, "yes", removeExisting,
		"a fresh REGISTER must replace a stale contact, not be refused")
}

// Projection is an upsert, so re-projecting a changed extension must
// leave the engine holding exactly what the domain says — not a
// duplicate, and not the stale value.
func TestProjectExtension_IsIdempotentAndUpdatesInPlace(t *testing.T) {
	h := newHarness(t)
	ext := newExtension("1000", domain.DeviceSIP)
	id := domain.EndpointIdentifier(ext.ID)

	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return h.projector.ProjectExtension(ctx, tx, ext)
	}))

	ext.DeviceType = domain.DeviceWebRTC
	ext.SecretDigest = domain.HA1(id, testRealm, "a-rotated-secret")
	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return h.projector.ProjectExtension(ctx, tx, ext)
	}))

	ctx := context.Background()
	var count int
	require.NoError(t, h.pool.Unwrap().QueryRow(ctx,
		`SELECT count(*) FROM ps_endpoints WHERE id = $1`, id).Scan(&count))
	assert.Equal(t, 1, count, "re-projecting must update in place, never duplicate")

	var transport, digest, allow, webrtc, enc, dtls, ice, avpf, rtcp, fromDomain string
	require.NoError(t, h.pool.Unwrap().QueryRow(ctx, `
		SELECT transport, allow, COALESCE(webrtc,''), COALESCE(media_encryption,''),
		       COALESCE(dtls_auto_generate_cert,''), COALESCE(ice_support,''),
		       COALESCE(use_avpf,''), COALESCE(rtcp_mux,''), COALESCE(from_domain,'')
		FROM ps_endpoints WHERE id = $1`, id).Scan(&transport, &allow, &webrtc, &enc, &dtls, &ice, &avpf, &rtcp, &fromDomain))
	require.NoError(t, h.pool.Unwrap().QueryRow(ctx,
		`SELECT md5_cred FROM ps_auths WHERE id = $1`, id).Scan(&digest))
	assert.Equal(t, "transport-wss", transport, "the device type change must reach the engine")
	assert.Equal(t, "ulaw,alaw", allow, "a browser endpoint uses the engine's narrow-band codecs")
	assert.Equal(t, "yes", webrtc)
	assert.Equal(t, "dtls", enc)
	assert.Equal(t, "yes", dtls)
	assert.Equal(t, "yes", ice)
	assert.Equal(t, "yes", avpf)
	assert.Equal(t, "yes", rtcp)
	assert.Equal(t, "pbx.example.test", fromDomain, "the From domain is configured, not the engine hostname")
	assert.Equal(t, ext.SecretDigest, digest, "a rotated credential must replace the old one")
}

// TestRemoveExtension_DeletesAllThreeRows covers task 4.3.
func TestRemoveExtension_DeletesAllThreeRows(t *testing.T) {
	h := newHarness(t)
	keep := newExtension("1000", domain.DeviceSIP)
	drop := newExtension("1001", domain.DeviceSIP)

	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := h.projector.ProjectExtension(ctx, tx, keep); err != nil {
			return err
		}
		return h.projector.ProjectExtension(ctx, tx, drop)
	}))

	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return h.projector.RemoveExtension(ctx, tx, drop.ID)
	}))

	ctx := context.Background()
	droppedID := domain.EndpointIdentifier(drop.ID)
	keptID := domain.EndpointIdentifier(keep.ID)

	for _, table := range []string{"ps_endpoints", "ps_auths", "ps_aors"} {
		var gone, kept int
		require.NoError(t, h.pool.Unwrap().QueryRow(ctx,
			`SELECT count(*) FROM `+table+` WHERE id = $1`, droppedID).Scan(&gone))
		assert.Zero(t, gone, "%s must no longer hold the removed extension", table)

		require.NoError(t, h.pool.Unwrap().QueryRow(ctx,
			`SELECT count(*) FROM `+table+` WHERE id = $1`, keptID).Scan(&kept))
		assert.Equal(t, 1, kept, "%s must still hold the extension that was not removed", table)
	}
}

// The projection must not be observable without the domain write it rode
// in with. A rolled-back transaction leaves the engine untouched — this
// is design D1's guarantee seen from the projector's side.
func TestProjectExtension_RollsBackWithItsTransaction(t *testing.T) {
	h := newHarness(t)
	ext := newExtension("1000", domain.DeviceSIP)

	err := h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := h.projector.ProjectExtension(ctx, tx, ext); err != nil {
			return err
		}
		return assert.AnError // force a rollback the way a failing domain write would
	})
	require.ErrorIs(t, err, assert.AnError)

	var count int
	require.NoError(t, h.pool.Unwrap().QueryRow(context.Background(),
		`SELECT count(*) FROM ps_endpoints WHERE id = $1`,
		domain.EndpointIdentifier(ext.ID)).Scan(&count))
	assert.Zero(t, count, "a rolled-back transaction must leave no engine state behind")
}

// TestRegistrationStatus covers task 4.4: one query for many extensions,
// expiry respected, and unregistered ids simply absent.
func TestRegistrationStatus(t *testing.T) {
	h := newHarness(t)
	registered := newExtension("1000", domain.DeviceSIP)
	expired := newExtension("1001", domain.DeviceSIP)
	never := newExtension("1002", domain.DeviceSIP)

	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		for _, e := range []domain.Extension{registered, expired, never} {
			if err := h.projector.ProjectExtension(ctx, tx, e); err != nil {
				return err
			}
		}
		return nil
	}))

	ctx := context.Background()
	// Contacts are written by Asterisk itself; standing in for it here.
	_, err := h.pool.Unwrap().Exec(ctx,
		`INSERT INTO ps_contacts (id, endpoint, uri, expiration_time) VALUES ($1, $2, $3, $4)`,
		"c-live", domain.EndpointIdentifier(registered.ID), "sip:x@10.0.0.1:5060",
		time.Now().Add(time.Hour).Unix())
	require.NoError(t, err)

	_, err = h.pool.Unwrap().Exec(ctx,
		`INSERT INTO ps_contacts (id, endpoint, uri, expiration_time) VALUES ($1, $2, $3, $4)`,
		"c-stale", domain.EndpointIdentifier(expired.ID), "sip:y@10.0.0.2:5060",
		time.Now().Add(-time.Hour).Unix())
	require.NoError(t, err)

	status, err := h.projector.RegistrationStatus(ctx,
		[]shareddomain.ExtensionID{registered.ID, expired.ID, never.ID})
	require.NoError(t, err)

	assert.Equal(t, domain.StatusRegistered, status[registered.ID])

	// Asterisk prunes expired contacts lazily, so presence alone is not
	// registration — a phone unplugged a week ago must not read as live.
	_, staleReported := status[expired.ID]
	assert.False(t, staleReported, "an expired contact must not count as registered")

	_, neverReported := status[never.ID]
	assert.False(t, neverReported, "an extension with no contact is simply absent from the result")
}

func TestRegistrationStatus_EmptyInputDoesNotQuery(t *testing.T) {
	h := newHarness(t)
	status, err := h.projector.RegistrationStatus(context.Background(), nil)
	require.NoError(t, err)
	assert.Empty(t, status)
}

// softphone-call-presence task 2.2: a WEBRTC endpoint bounds a call with
// no media (30 s, 300 s on hold) so the engine releases the far end of a
// vanished browser; a SIP endpoint keeps the engine default (NULL).
func TestProjectExtension_MediaTimeoutOnBrowserEndpointsOnly(t *testing.T) {
	h := newHarness(t)
	browser := newExtension("1000", domain.DeviceWebRTC)
	phone := newExtension("1001", domain.DeviceSIP)
	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := h.projector.ProjectExtension(ctx, tx, browser); err != nil {
			return err
		}
		return h.projector.ProjectExtension(ctx, tx, phone)
	}))

	read := func(ext domain.Extension) (timeout, hold *int) {
		require.NoError(t, h.pool.Unwrap().QueryRow(context.Background(),
			`SELECT rtp_timeout, rtp_timeout_hold FROM ps_endpoints WHERE id = $1`,
			domain.EndpointIdentifier(ext.ID)).Scan(&timeout, &hold))
		return timeout, hold
	}
	timeout, hold := read(browser)
	require.NotNil(t, timeout)
	require.NotNil(t, hold)
	assert.Equal(t, 30, *timeout)
	assert.Equal(t, 300, *hold)

	timeout, hold = read(phone)
	assert.Nil(t, timeout, "a SIP endpoint is unchanged: no media timeout")
	assert.Nil(t, hold)

	for _, ext := range []domain.Extension{browser, phone} {
		drift, err := h.projector.DiffExtension(context.Background(), ext)
		require.NoError(t, err)
		assert.Empty(t, drift)
	}
}

// A WEBRTC endpoint projected before the media timeout existed is
// reported as drift and repaired by re-projection (spec: "A stale media
// timeout is repaired").
func TestProjectExtension_ReportsAndRepairsStaleMediaTimeout(t *testing.T) {
	h := newHarness(t)
	ext := newExtension("1000", domain.DeviceWebRTC)
	id := domain.EndpointIdentifier(ext.ID)
	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return h.projector.ProjectExtension(ctx, tx, ext)
	}))
	_, err := h.pool.Unwrap().Exec(context.Background(),
		`UPDATE ps_endpoints SET rtp_timeout = NULL, rtp_timeout_hold = NULL WHERE id = $1`, id)
	require.NoError(t, err)

	drift, err := h.projector.DiffExtension(context.Background(), ext)
	require.NoError(t, err)
	assert.Contains(t, drift, "rtp_timeout")
	assert.Contains(t, drift, "rtp_timeout_hold")

	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return h.projector.ProjectExtension(ctx, tx, ext)
	}))
	drift, err = h.projector.DiffExtension(context.Background(), ext)
	require.NoError(t, err)
	assert.Empty(t, drift)
}

// A SIP endpoint carrying a media timeout (a hand edit, or a WEBRTC
// extension switched to SIP) is drift too: SIP stays at the default.
func TestProjectExtension_SwitchToSIPClearsMediaTimeout(t *testing.T) {
	h := newHarness(t)
	ext := newExtension("1000", domain.DeviceWebRTC)
	id := domain.EndpointIdentifier(ext.ID)
	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return h.projector.ProjectExtension(ctx, tx, ext)
	}))

	ext.DeviceType = domain.DeviceSIP
	drift, err := h.projector.DiffExtension(context.Background(), ext)
	require.NoError(t, err)
	assert.Contains(t, drift, "rtp_timeout")

	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return h.projector.ProjectExtension(ctx, tx, ext)
	}))
	var timeout, hold *int
	require.NoError(t, h.pool.Unwrap().QueryRow(context.Background(),
		`SELECT rtp_timeout, rtp_timeout_hold FROM ps_endpoints WHERE id = $1`, id).Scan(&timeout, &hold))
	assert.Nil(t, timeout)
	assert.Nil(t, hold)
}

// softphone-keypad-ringtone task 2.2: a WEBRTC endpoint declares RFC 4733
// DTMF; a SIP endpoint keeps the default (NULL). A stale value is drift
// and re-projection repairs it.
func TestProjectExtension_DTMFModeOnBrowserEndpointsOnly(t *testing.T) {
	h := newHarness(t)
	browser := newExtension("1000", domain.DeviceWebRTC)
	phone := newExtension("1001", domain.DeviceSIP)
	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := h.projector.ProjectExtension(ctx, tx, browser); err != nil {
			return err
		}
		return h.projector.ProjectExtension(ctx, tx, phone)
	}))
	read := func(ext domain.Extension) *string {
		var m *string
		require.NoError(t, h.pool.Unwrap().QueryRow(context.Background(),
			`SELECT dtmf_mode FROM ps_endpoints WHERE id = $1`, domain.EndpointIdentifier(ext.ID)).Scan(&m))
		return m
	}
	require.NotNil(t, read(browser))
	assert.Equal(t, "rfc4733", *read(browser))
	assert.Nil(t, read(phone))

	_, err := h.pool.Unwrap().Exec(context.Background(),
		`UPDATE ps_endpoints SET dtmf_mode = NULL WHERE id = $1`, domain.EndpointIdentifier(browser.ID))
	require.NoError(t, err)
	drift, err := h.projector.DiffExtension(context.Background(), browser)
	require.NoError(t, err)
	assert.Contains(t, drift, "dtmf_mode")

	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return h.projector.ProjectExtension(ctx, tx, browser)
	}))
	drift, err = h.projector.DiffExtension(context.Background(), browser)
	require.NoError(t, err)
	assert.Empty(t, drift)
}

// prod-readiness 1.4b: every projected endpoint, desk phone and browser,
// carries the endpoint-side NAT settings, so a device behind its own NAT
// gets two-way audio. A row missing them (projected before 1.4b, or a
// hand edit) is drift, and re-projection repairs it.
func TestProjectExtension_NATSettingsOnEveryEndpoint(t *testing.T) {
	h := newHarness(t)
	browser := newExtension("1000", domain.DeviceWebRTC)
	phone := newExtension("1001", domain.DeviceSIP)
	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := h.projector.ProjectExtension(ctx, tx, browser); err != nil {
			return err
		}
		return h.projector.ProjectExtension(ctx, tx, phone)
	}))

	type nat struct{ rtpSymmetric, rewriteContact, forceRport, directMedia *string }
	read := func(ext domain.Extension) nat {
		var n nat
		require.NoError(t, h.pool.Unwrap().QueryRow(context.Background(), `
			SELECT rtp_symmetric, rewrite_contact, force_rport, direct_media
			FROM ps_endpoints WHERE id = $1`, domain.EndpointIdentifier(ext.ID)).
			Scan(&n.rtpSymmetric, &n.rewriteContact, &n.forceRport, &n.directMedia))
		return n
	}
	for _, ext := range []domain.Extension{browser, phone} {
		n := read(ext)
		require.NotNil(t, n.rtpSymmetric)
		require.NotNil(t, n.rewriteContact)
		require.NotNil(t, n.forceRport)
		require.NotNil(t, n.directMedia)
		assert.Equal(t, "yes", *n.rtpSymmetric, ext.DeviceType)
		assert.Equal(t, "yes", *n.rewriteContact, ext.DeviceType)
		assert.Equal(t, "yes", *n.forceRport, ext.DeviceType)
		assert.Equal(t, "no", *n.directMedia, ext.DeviceType)
	}

	_, err := h.pool.Unwrap().Exec(context.Background(), `
		UPDATE ps_endpoints
		SET rtp_symmetric = NULL, rewrite_contact = NULL, force_rport = NULL, direct_media = 'yes'
		WHERE id = $1`, domain.EndpointIdentifier(phone.ID))
	require.NoError(t, err)
	drift, err := h.projector.DiffExtension(context.Background(), phone)
	require.NoError(t, err)
	assert.Equal(t, []string{"direct_media", "rtp_symmetric", "rewrite_contact", "force_rport"}, drift)

	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return h.projector.ProjectExtension(ctx, tx, phone)
	}))
	drift, err = h.projector.DiffExtension(context.Background(), phone)
	require.NoError(t, err)
	assert.Empty(t, drift)
	assert.Equal(t, "yes", *read(phone).rtpSymmetric)
}

// pbx-voicemail task 4.3 (design D8, SPIKE-V2): the extension projector
// writes the opaque vm_<hex> mailbox name to both ps_endpoints.mailboxes
// (unsolicited NOTIFY for browsers) and ps_aors.mailboxes (for subscribing
// phones), sets ps_endpoints.mwi_subscribe_replaces_unsolicited = 'yes',
// and reconcile detects and repairs drift across all three columns.
func TestProjector_WritesEndpointMailboxes(t *testing.T) {
	h := newHarness(t)
	browser := newExtension("1000", domain.DeviceWebRTC)
	browser.MailboxID = uuid.New()
	phone := newExtension("1001", domain.DeviceSIP)
	phone.MailboxID = uuid.New()

	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		if err := h.projector.ProjectExtension(ctx, tx, browser); err != nil {
			return err
		}
		return h.projector.ProjectExtension(ctx, tx, phone)
	}))

	ctx := context.Background()
	for _, ext := range []domain.Extension{browser, phone} {
		want := domain.MailboxMWIName(ext.MailboxID)
		id := domain.EndpointIdentifier(ext.ID)

		var epMailbox, mwiFlag, aorMailbox *string
		require.NoError(t, h.pool.Unwrap().QueryRow(ctx, `
			SELECT e.mailboxes, e.mwi_subscribe_replaces_unsolicited, r.mailboxes
			FROM ps_endpoints e
			JOIN ps_aors r ON r.id = e.id
			WHERE e.id = $1`, id).Scan(&epMailbox, &mwiFlag, &aorMailbox))
		require.NotNil(t, epMailbox)
		require.NotNil(t, mwiFlag)
		require.NotNil(t, aorMailbox)
		assert.Equal(t, want, *epMailbox)
		assert.Equal(t, "yes", *mwiFlag)
		assert.Equal(t, want, *aorMailbox)
		assert.NotContains(t, *epMailbox, ext.Number, "mailbox name carries no extension number")
		assert.NotContains(t, *epMailbox, ext.TenantID.String(), "mailbox name carries no tenant id")

		drift, err := h.projector.DiffExtension(ctx, ext)
		require.NoError(t, err)
		assert.Empty(t, drift)
	}

	// Engine role can read the new realtime column alongside mailboxes.
	if engineURL := os.Getenv("ENGINE_DATABASE_URL"); engineURL != "" {
		engineConn, err := pgx.Connect(ctx, engineURL)
		require.NoError(t, err)
		t.Cleanup(func() { _ = engineConn.Close(ctx) })
		var epMailbox, mwiFlag, aorMailbox *string
		require.NoError(t, engineConn.QueryRow(ctx, `
			SELECT e.mailboxes, e.mwi_subscribe_replaces_unsolicited, r.mailboxes
			FROM ps_endpoints e
			JOIN ps_aors r ON r.id = e.id
			WHERE e.id = $1`, domain.EndpointIdentifier(phone.ID)).Scan(&epMailbox, &mwiFlag, &aorMailbox))
		require.NotNil(t, epMailbox)
		require.NotNil(t, mwiFlag)
		require.NotNil(t, aorMailbox)
		assert.Equal(t, domain.MailboxMWIName(phone.MailboxID), *epMailbox)
		assert.Equal(t, "yes", *mwiFlag)
		assert.Equal(t, domain.MailboxMWIName(phone.MailboxID), *aorMailbox)
	}

	// Drift in any of the three MWI columns is reported and repaired.
	phoneID := domain.EndpointIdentifier(phone.ID)
	_, err := h.pool.Unwrap().Exec(ctx, `
		UPDATE ps_endpoints SET mailboxes = NULL, mwi_subscribe_replaces_unsolicited = NULL WHERE id = $1`, phoneID)
	require.NoError(t, err)
	_, err = h.pool.Unwrap().Exec(ctx, `UPDATE ps_aors SET mailboxes = NULL WHERE id = $1`, phoneID)
	require.NoError(t, err)

	drift, err := h.projector.DiffExtension(ctx, phone)
	require.NoError(t, err)
	assert.Equal(t, []string{"mailboxes", "aor_mailboxes", "mwi_subscribe_replaces_unsolicited"}, drift)

	require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
		return h.projector.ProjectExtension(ctx, tx, phone)
	}))
	drift, err = h.projector.DiffExtension(ctx, phone)
	require.NoError(t, err)
	assert.Empty(t, drift)
}
