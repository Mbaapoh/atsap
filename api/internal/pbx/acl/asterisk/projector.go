// Package asterisk is pbx-core's Anti-Corruption Layer onto the media
// engine's own configuration state.
//
// It is the ONLY package in the codebase permitted to name a PJSIP
// Realtime table (ps_endpoints, ps_auths, ps_aors, ps_contacts) or the
// identifier those tables key on (DECISIONS D-41, D-47). Nothing in
// pbx/domain, pbx/application or pbx/rpc may reference them, and
// golangci-lint's depguard enforces that.
//
// The direction of translation is one-way and narrow: a domain
// Extension goes in, engine rows come out. Nothing engine-shaped comes
// back — RegistrationStatus returns a domain status, never a contact
// row — so a second engine could implement ports.EndpointProjector
// without reshaping anything above this package.
package asterisk

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// Engine-side constants. These are Asterisk's vocabulary and they stop
// here.
const (
	// stasisContext is the dialplan context that hands a call straight to
	// the Go application (core/conf/extensions.conf). Every projected
	// endpoint enters there: pbx-core does not generate dialplan, so an
	// endpoint's only job is to reach Stasis (D-47).
	stasisContext = "stasis-in"

	// Codec policy. Narrow on purpose — a codec the platform cannot
	// transcode is worse than one it refuses.
	disallowedCodecs = "all"
	allowedCodecs    = "ulaw,alaw"
	// Browser endpoints use the same narrow-band codecs as a desk phone.
	// These browsers support PCMU/PCMA; the engine image does not ship
	// codec_opus, and adding one would be a new codec dependency. A
	// deployment with codec_opus may add it here (D-81).
	webRTCCodecs = "ulaw,alaw"

	// One contact per extension: a fresh REGISTER replaces a stale one
	// rather than being refused, which matters because a device's address
	// changes on every network move.
	maxContacts    = 1
	removeExisting = "yes"

	// A browser that vanishes mid-call (crash, lost network, killed tab)
	// sends no BYE; without a media timeout the engine keeps the call up
	// until the far end hangs up (Asterisk's default is 0, never). These
	// bound it: seconds with no RTP, and a longer bound while on hold
	// (softphone-call-presence D3, OQ-1). SIP endpoints keep the default.
	webRTCRTPTimeout     = 30
	webRTCRTPTimeoutHold = 300

	// SPIKE-V2 (pbx-voicemail design D8): setting mailboxes on both
	// ps_endpoints (unsolicited NOTIFY for browsers) and ps_aors (for
	// subscribing phones such as baresip) requires this flag so Asterisk
	// accepts SUBSCRIBE instead of returning 500.
	mwiSubscribeReplacesUnsolicited = "yes"
)

// Config carries the engine-side values that are deployment choices
// rather than domain facts.
type Config struct {
	// Realm the SIP digest is computed over. It MUST match the realm used
	// when the credential digest was generated — the HA1 is computed over
	// it, so a mismatch produces a credential that can never authenticate
	// (LLD-03 §7.3).
	Realm string

	// SIPTransport and WebRTCTransport name transports defined in the
	// engine's own configuration.
	//
	// WebRTCTransport requires a WSS transport that core/conf does not
	// define yet — it lands with the engine configuration task in this
	// same change. Until it does, projecting a WEBRTC extension produces
	// an endpoint pointing at a transport that does not exist, so the
	// wiring must not offer WebRTC before that config ships.
	SIPTransport    string
	WebRTCTransport string

	// Domain is the SIP domain in a platform-originated leg's From URI.
	// Empty leaves the engine's own default; the installation's public
	// host is used when known, "localhost" on the dev rig.
	Domain string
}

// setVarFor is the endpoint configuration that carries the tenant onto
// every channel the endpoint creates (pbx-inbound-and-emergency design
// D1): ATSA_TENANT_ID=<tenant>. Set by configuration, so no SIP header
// can forge it, and pbx-core never needs a cross-tenant lookup.
func setVarFor(tenantID shareddomain.TenantID) string {
	return "ATSA_TENANT_ID=" + tenantID.String()
}

// Projector implements ports.EndpointProjector against PJSIP Realtime.
//
// It holds a pool as well as taking transactions, because its two kinds
// of operation genuinely differ. Writes MUST join the caller's
// transaction so the domain row and the projection commit together
// (design D1). A status read is not part of any domain write — it
// answers "what is the engine seeing right now" — so it runs on its own
// connection and takes no tx.
//
// The projection tables carry no RLS, so the pool needs no tenant
// context. That is also why every write path is gated upstream by a
// domain operation RLS authorized (design D9): nothing here can tell
// one tenant's endpoint from another's.
type Projector struct {
	cfg  Config
	pool *corepostgres.Pool
}

var (
	_ ports.EndpointProjector    = (*Projector)(nil)
	_ ports.ProjectionReconciler = (*Projector)(nil)
)

// NewProjector returns a Projector writing endpoints for cfg's realm and
// transports, reading registration state through pool.
func NewProjector(cfg Config, pool *corepostgres.Pool) *Projector {
	return &Projector{cfg: cfg, pool: pool}
}

// projectedMedia is the endpoint media configuration for a device type.
// A SIP phone gets the previous values (nil browser fields); a WEBRTC
// endpoint asks the engine for DTLS, ICE, AVPF and RTCP muxing, and
// bounds a call with no media.
type projectedMedia struct {
	allow                                                         string
	webrtc, mediaEncryption, dtlsAutoGenerate, ice, avpf, rtcpMux any
	rtpTimeout, rtpTimeoutHold                                    any
	dtmfMode                                                      any
}

func mediaFor(d domain.DeviceType) projectedMedia {
	if d == domain.DeviceWebRTC {
		return projectedMedia{
			allow: webRTCCodecs, webrtc: "yes", mediaEncryption: "dtls",
			dtlsAutoGenerate: "yes", ice: "yes", avpf: "yes", rtcpMux: "yes",
			rtpTimeout: webRTCRTPTimeout, rtpTimeoutHold: webRTCRTPTimeoutHold,
			dtmfMode: "rfc4733",
		}
	}
	return projectedMedia{allow: allowedCodecs}
}

// natConfig is the endpoint-side NAT traversal every projected endpoint
// carries, desk phone and browser alike (prod-readiness 1.4b, design D3).
// The engine sits behind a NAT of its own (a Docker bridge behind the
// host's published ports) and devices often sit behind theirs, so the
// engine must answer to where a packet came from, not to the private
// address a device writes into its Contact or SDP: rtp_symmetric sends
// media back to the RTP source, rewrite_contact and force_rport send
// signalling back to the request's source address and port. webrtc=yes
// implies none of these, so a browser endpoint needs them too.
// direct_media=no keeps the media through the engine, which recording,
// the Stasis bridge and the NAT settings above all rely on.
type natConfig struct {
	rtpSymmetric, rewriteContact, forceRport, directMedia string
}

func natSettings() natConfig {
	return natConfig{rtpSymmetric: "yes", rewriteContact: "yes", forceRport: "yes", directMedia: "no"}
}

// mailboxNameFor returns the opaque MWI mailbox name ("vm_<hex>") for
// ext's mailbox, or nil when ext has no mailbox id.
func mailboxNameFor(ext domain.Extension) any {
	if ext.MailboxID == uuid.Nil {
		return nil
	}
	return domain.MailboxMWIName(ext.MailboxID)
}

// transportFor maps a domain device type onto an engine transport name.
func (p *Projector) transportFor(d domain.DeviceType) string {
	if d == domain.DeviceWebRTC {
		return p.cfg.WebRTCTransport
	}
	return p.cfg.SIPTransport
}

// ProjectExtension makes ext registrable by a device, inside the
// caller's transaction.
//
// Every statement is an upsert, so this is the same code path for a
// create and for an update: an extension whose display name changed and
// one that never existed both end with the engine holding exactly the
// rows the domain says it should. That matters because the alternative —
// branching on whether the row exists — is a race against any concurrent
// write.
//
// Written aor → auth → endpoint, the order of dependency. There are no
// foreign keys between them (the engine's schema has none), so the order
// is for a human reading the log, not for the database.
func (p *Projector) ProjectExtension(ctx context.Context, tx pgx.Tx, ext domain.Extension) error {
	id := domain.EndpointIdentifier(ext.ID)

	// A suspended tenant's endpoints are projected as absent, so its
	// devices can neither register nor place calls (self-signup-google
	// design D7). Calls already up hold their own channels and continue.
	// Every projection path comes through here, so a create, an update
	// or a repair while suspended cannot bring an endpoint back.
	disabled, err := tenantDisabled(ctx, tx, ext.TenantID)
	if err != nil {
		return err
	}
	if disabled {
		return p.RemoveExtension(ctx, tx, ext.ID)
	}
	mailboxName := mailboxNameFor(ext)

	if _, err := tx.Exec(ctx, `
		INSERT INTO ps_aors (id, max_contacts, remove_existing, mailboxes)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (id) DO UPDATE SET
			max_contacts    = EXCLUDED.max_contacts,
			remove_existing = EXCLUDED.remove_existing,
			mailboxes       = EXCLUDED.mailboxes
	`, id, maxContacts, removeExisting, mailboxName); err != nil {
		return fmt.Errorf("project aor: %w", err)
	}

	// auth_type=md5 with md5_cred and NO password: SIP digest requires the
	// server to hold the plaintext or the HA1, and holding the HA1 means
	// no recoverable secret is ever at rest (LLD-03 §7.3). The password
	// column is left NULL deliberately and asserted empty by test.
	//
	// The username is the endpoint identifier, not a separate value:
	// Asterisk matches an inbound REGISTER by From-user against the
	// endpoint id, so a different username would never be presented.
	if _, err := tx.Exec(ctx, `
		INSERT INTO ps_auths (id, auth_type, username, md5_cred, realm)
		VALUES ($1, 'md5', $2, $3, $4)
		ON CONFLICT (id) DO UPDATE SET
			auth_type = EXCLUDED.auth_type,
			username  = EXCLUDED.username,
			md5_cred  = EXCLUDED.md5_cred,
			realm     = EXCLUDED.realm
	`, id, id, ext.SecretDigest, p.cfg.Realm); err != nil {
		return fmt.Errorf("project auth: %w", err)
	}

	media := mediaFor(ext.DeviceType)
	nat := natSettings()
	var fromDomain any
	if p.cfg.Domain != "" {
		fromDomain = p.cfg.Domain
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO ps_endpoints
			(id, transport, aors, auth, context, disallow, allow, direct_media, set_var, from_domain,
			 webrtc, media_encryption, dtls_auto_generate_cert, ice_support, use_avpf, rtcp_mux,
			 rtp_timeout, rtp_timeout_hold, dtmf_mode, rtp_symmetric, rewrite_contact, force_rport,
			 mailboxes, mwi_subscribe_replaces_unsolicited)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19,
			$20, $21, $22, $23, $24)
		ON CONFLICT (id) DO UPDATE SET
			transport    = EXCLUDED.transport,
			aors         = EXCLUDED.aors,
			auth         = EXCLUDED.auth,
			context      = EXCLUDED.context,
			disallow     = EXCLUDED.disallow,
			allow        = EXCLUDED.allow,
			direct_media = EXCLUDED.direct_media,
			set_var      = EXCLUDED.set_var,
			from_domain  = EXCLUDED.from_domain,
			webrtc       = EXCLUDED.webrtc,
			media_encryption = EXCLUDED.media_encryption,
			dtls_auto_generate_cert = EXCLUDED.dtls_auto_generate_cert,
			ice_support  = EXCLUDED.ice_support,
			use_avpf     = EXCLUDED.use_avpf,
			rtcp_mux     = EXCLUDED.rtcp_mux,
			rtp_timeout  = EXCLUDED.rtp_timeout,
			rtp_timeout_hold = EXCLUDED.rtp_timeout_hold,
			dtmf_mode    = EXCLUDED.dtmf_mode,
			rtp_symmetric   = EXCLUDED.rtp_symmetric,
			rewrite_contact = EXCLUDED.rewrite_contact,
			force_rport     = EXCLUDED.force_rport,
			mailboxes       = EXCLUDED.mailboxes,
			mwi_subscribe_replaces_unsolicited = EXCLUDED.mwi_subscribe_replaces_unsolicited
	`, id, p.transportFor(ext.DeviceType), id, id, stasisContext,
		disallowedCodecs, media.allow, nat.directMedia, setVarFor(ext.TenantID), fromDomain,
		media.webrtc, media.mediaEncryption, media.dtlsAutoGenerate, media.ice, media.avpf, media.rtcpMux,
		media.rtpTimeout, media.rtpTimeoutHold, media.dtmfMode,
		nat.rtpSymmetric, nat.rewriteContact, nat.forceRport,
		mailboxName, mwiSubscribeReplacesUnsolicited); err != nil {
		return fmt.Errorf("project endpoint: %w", err)
	}

	return nil
}

// tenantDisabled reports whether the tenant exists and is not ACTIVE.
// tenants carries no RLS (it is the root of tenancy), as Reconcile's
// listing relies on.
func tenantDisabled(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, tenant shareddomain.TenantID) (bool, error) {
	var disabled bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenants WHERE id = $1 AND status <> 'ACTIVE')`,
		tenant.String()).Scan(&disabled); err != nil {
		return false, fmt.Errorf("read tenant status: %w", err)
	}
	return disabled, nil
}

// RemoveExtension deprovisions the extension inside the caller's
// transaction.
//
// Contacts are deliberately NOT deleted here. They are the engine's own
// rows, written on registration and pruned by it on expiry; removing the
// endpoint is what stops a device re-registering, and reaching into the
// engine's bookkeeping would be this ACL exceeding its remit.
//
// The caller MUST have already performed a domain delete that RLS
// authorized. These tables have no row-level security, so this method
// would happily remove another tenant's endpoint if handed its id — the
// gate is ExtensionStore.Delete failing closed (design D9), not anything
// here.
func (p *Projector) RemoveExtension(ctx context.Context, tx pgx.Tx, extID shareddomain.ExtensionID) error {
	id := domain.EndpointIdentifier(extID)

	for _, stmt := range []struct{ table, sql string }{
		{"ps_endpoints", `DELETE FROM ps_endpoints WHERE id = $1`},
		{"ps_auths", `DELETE FROM ps_auths WHERE id = $1`},
		{"ps_aors", `DELETE FROM ps_aors WHERE id = $1`},
	} {
		if _, err := tx.Exec(ctx, stmt.sql, id); err != nil {
			return fmt.Errorf("deproject %s: %w", stmt.table, err)
		}
	}
	return nil
}

// RegistrationStatus reports which of ids currently have a device
// registered, as one query rather than one per extension.
//
// Registration is read from the engine's own contact table: a contact
// exists, and its expiry is in the future. Asterisk prunes expired
// contacts lazily, so an expiry check is required — trusting the row's
// presence alone would report a phone that has been unplugged for a week
// as registered.
//
// Ids with no current contact are simply absent from the returned map;
// the caller supplies the NOT_REGISTERED default rather than this method
// guessing at extensions it was not asked about.
func (p *Projector) RegistrationStatus(ctx context.Context, ids []shareddomain.ExtensionID) (map[shareddomain.ExtensionID]domain.RegistrationStatus, error) {
	status := make(map[shareddomain.ExtensionID]domain.RegistrationStatus, len(ids))
	if len(ids) == 0 {
		return status, nil
	}

	// Endpoint identifiers are derived, so the mapping back to an
	// ExtensionID is a local lookup rather than a second query.
	byIdentifier := make(map[string]shareddomain.ExtensionID, len(ids))
	identifiers := make([]string, 0, len(ids))
	for _, id := range ids {
		identifier := domain.EndpointIdentifier(id)
		byIdentifier[identifier] = id
		identifiers = append(identifiers, identifier)
	}

	rows, err := p.pool.Unwrap().Query(ctx, `
		SELECT DISTINCT endpoint
		FROM ps_contacts
		WHERE endpoint = ANY($1) AND expiration_time > $2
	`, identifiers, time.Now().Unix())
	if err != nil {
		return nil, fmt.Errorf("read registration status: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var endpoint string
		if err := rows.Scan(&endpoint); err != nil {
			return nil, fmt.Errorf("scan registration status: %w", err)
		}
		if extID, ok := byIdentifier[endpoint]; ok {
			status[extID] = domain.StatusRegistered
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read registration status: %w", err)
	}
	return status, nil
}

// --- reconciliation --------------------------------------------------

// ListProjected reports every endpoint the engine currently holds.
func (p *Projector) ListProjected(ctx context.Context) (ports.ProjectionInventory, error) {
	rows, err := p.pool.Unwrap().Query(ctx, `SELECT id FROM ps_endpoints ORDER BY id`)
	if err != nil {
		return ports.ProjectionInventory{}, fmt.Errorf("list projected endpoints: %w", err)
	}
	defer rows.Close()

	var inv ports.ProjectionInventory
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return ports.ProjectionInventory{}, fmt.Errorf("scan projected endpoint: %w", err)
		}
		if extID, ok := domain.ExtensionIDFromIdentifier(id); ok {
			inv.Extensions = append(inv.Extensions, extID)
			continue
		}
		if trunkID, ok := domain.TrunkIDFromIdentifier(id); ok {
			inv.Trunks = append(inv.Trunks, trunkID)
			continue
		}
		if id == domain.CarrierIngressEndpoint {
			continue // the platform's own (D-77); compared by DiffIngress
		}
		inv.Unattributable = append(inv.Unattributable, id)
	}
	if err := rows.Err(); err != nil {
		return ports.ProjectionInventory{}, fmt.Errorf("list projected endpoints: %w", err)
	}
	return inv, nil
}

// DiffExtension reports which projected fields disagree with what ext
// says they should be, naming each one.
//
// Presence alone is not agreement: a row edited by hand — a changed
// context, a blanked credential, a different transport — leaves the
// extension listed in the console and broken on the phone. The comparison
// re-derives what the projection ought to be and compares field by field,
// so the report says what differs rather than merely that something does.
//
// An absent row is reported as "missing" rather than as every field
// differing, because one line an operator can act on beats eight they
// have to read.
func (p *Projector) DiffExtension(ctx context.Context, ext domain.Extension) ([]string, error) {
	id := domain.EndpointIdentifier(ext.ID)

	// A suspended tenant's extension should have no projection (design D7).
	disabled, err := tenantDisabled(ctx, p.pool.Unwrap(), ext.TenantID)
	if err != nil {
		return nil, err
	}
	if disabled {
		var present bool
		if err := p.pool.Unwrap().QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM ps_endpoints WHERE id = $1)
			OR EXISTS (SELECT 1 FROM ps_auths WHERE id = $1) OR EXISTS (SELECT 1 FROM ps_aors WHERE id = $1)`,
			id).Scan(&present); err != nil {
			return nil, fmt.Errorf("read projected extension: %w", err)
		}
		if present {
			return []string{"projected while the tenant is suspended"}, nil
		}
		return nil, nil
	}

	var row projectedRow
	err = p.pool.Unwrap().QueryRow(ctx, `
		SELECT e.transport, e.aors, e.auth, e.context, e.allow, e.set_var,
		       a.auth_type, a.username, a.md5_cred, a.realm,
		       r.max_contacts,
		       e.webrtc, e.media_encryption, e.dtls_auto_generate_cert,
		       e.ice_support, e.use_avpf, e.rtcp_mux, e.from_domain,
		       e.rtp_timeout, e.rtp_timeout_hold, e.dtmf_mode,
		       e.direct_media, e.rtp_symmetric, e.rewrite_contact, e.force_rport,
		       e.mailboxes, e.mwi_subscribe_replaces_unsolicited, r.mailboxes
		FROM ps_endpoints e
		JOIN ps_auths a ON a.id = e.id
		JOIN ps_aors  r ON r.id = e.id
		WHERE e.id = $1
	`, id).Scan(&row.transport, &row.aors, &row.auth, &row.dialplanContext, &row.allow, &row.setVar,
		&row.authType, &row.username, &row.digest, &row.realm, &row.maxContacts,
		&row.webrtc, &row.mediaEncryption, &row.dtlsAuto, &row.ice, &row.avpf, &row.rtcpMux, &row.fromDomain,
		&row.rtpTimeout, &row.rtpTimeoutHold, &row.dtmfMode,
		&row.directMedia, &row.rtpSymmetric, &row.rewriteContact, &row.forceRport,
		&row.mailboxes, &row.mwiSubscribeReplacesUnsolicited, &row.aorMailboxes)
	if errors.Is(err, pgx.ErrNoRows) {
		return []string{"missing"}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read projected extension: %w", err)
	}
	return p.endpointDrift(ext, row), nil
}

// projectedRow is what the engine tables hold for one extension, scanned
// as-is: nullable columns stay pointers so NULL and empty stay distinct.
type projectedRow struct {
	transport, aors, auth, dialplanContext, allow string
	authType, username, digest, realm             string
	setVar                                        *string
	maxContacts                                   int
	webrtc, mediaEncryption, dtlsAuto             *string
	ice, avpf, rtcpMux                            *string
	fromDomain                                    *string
	rtpTimeout, rtpTimeoutHold                    *int
	dtmfMode                                      *string
	directMedia, rtpSymmetric                     *string
	rewriteContact, forceRport                    *string
	mailboxes, mwiSubscribeReplacesUnsolicited    *string
	aorMailboxes                                  *string
}

// endpointDrift names every field of row that disagrees with what ext and
// cfg say it should be, in a stable order. Pure, so it is unit-tested.
func (p *Projector) endpointDrift(ext domain.Extension, row projectedRow) []string {
	id := domain.EndpointIdentifier(ext.ID)
	strOrEmpty := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	anyString := func(v any) string {
		if s, ok := v.(string); ok {
			return s
		}
		return ""
	}
	var drift []string
	expect := func(field, want, got string) {
		if want != got {
			drift = append(drift, field)
		}
	}
	// An unset timeout (nil) and a NULL column agree; any other mismatch,
	// including a value where none is wanted, is drift.
	expectInt := func(field string, want any, got *int) {
		if intDrifts(want, got) {
			drift = append(drift, field)
		}
	}
	expect("transport", p.transportFor(ext.DeviceType), row.transport)
	expect("aors", id, row.aors)
	expect("auth", id, row.auth)
	expect("context", stasisContext, row.dialplanContext)
	media := mediaFor(ext.DeviceType)
	expect("allow", media.allow, row.allow)
	expect("webrtc", anyString(media.webrtc), strOrEmpty(row.webrtc))
	expect("media_encryption", anyString(media.mediaEncryption), strOrEmpty(row.mediaEncryption))
	expect("dtls_auto_generate_cert", anyString(media.dtlsAutoGenerate), strOrEmpty(row.dtlsAuto))
	expect("ice_support", anyString(media.ice), strOrEmpty(row.ice))
	expect("use_avpf", anyString(media.avpf), strOrEmpty(row.avpf))
	expect("rtcp_mux", anyString(media.rtcpMux), strOrEmpty(row.rtcpMux))
	expectInt("rtp_timeout", media.rtpTimeout, row.rtpTimeout)
	expectInt("rtp_timeout_hold", media.rtpTimeoutHold, row.rtpTimeoutHold)
	expect("dtmf_mode", anyString(media.dtmfMode), strOrEmpty(row.dtmfMode))
	nat := natSettings()
	expect("direct_media", nat.directMedia, strOrEmpty(row.directMedia))
	expect("rtp_symmetric", nat.rtpSymmetric, strOrEmpty(row.rtpSymmetric))
	expect("rewrite_contact", nat.rewriteContact, strOrEmpty(row.rewriteContact))
	expect("force_rport", nat.forceRport, strOrEmpty(row.forceRport))
	expect("from_domain", p.cfg.Domain, strOrEmpty(row.fromDomain))
	expect("auth_type", "md5", row.authType)
	expect("username", id, row.username)
	expect("md5_cred", ext.SecretDigest, row.digest)
	expect("realm", p.cfg.Realm, row.realm)
	expect("set_var", setVarFor(ext.TenantID), strOrEmpty(row.setVar))
	wantMailbox := anyString(mailboxNameFor(ext))
	expect("mailboxes", wantMailbox, strOrEmpty(row.mailboxes))
	expect("aor_mailboxes", wantMailbox, strOrEmpty(row.aorMailboxes))
	expect("mwi_subscribe_replaces_unsolicited", mwiSubscribeReplacesUnsolicited, strOrEmpty(row.mwiSubscribeReplacesUnsolicited))
	if row.maxContacts != maxContacts {
		drift = append(drift, "max_contacts")
	}
	return drift
}

// intDrifts reports whether a nullable integer column differs from the
// projected value: want is an int when the column should be set and nil
// when it should be NULL.
func intDrifts(want any, got *int) bool {
	w, wantSet := want.(int)
	return wantSet != (got != nil) || (wantSet && w != *got)
}
