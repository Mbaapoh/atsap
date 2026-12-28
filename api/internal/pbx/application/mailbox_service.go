package application

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	identitydomain "atsap-api/internal/identity/domain"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// The voicemail actions and audit names (pbx-voicemail design D9, task 1.3).
const (
	actionVoicemailSelf    = "pbx.self.voicemail"
	actionVoicemailReadAny = "pbx.voicemail.read_any"
	actionVoicemailWrite   = "pbx.voicemail.write"

	auditMailboxUpdated  = "voicemail.mailbox_updated"
	auditPinSet          = "voicemail.pin_set"
	auditPinReset        = "voicemail.pin_reset"
	auditSettingsUpdated = "voicemail.settings_updated"
)

// MailboxDeps are the ports MailboxService orchestrates.
type MailboxDeps struct {
	Mailboxes  ports.MailboxStore
	Settings   ports.VoicemailSettingsStore
	Pins       ports.PhonePinStore
	Extensions ports.ExtensionStore
	Principals PrincipalReader
	Authz      Authorizer
	Audit      AuditAppender
	Hasher     *PinHasher
	Now        func() time.Time
}

// MailboxService implements ports.MailboxService: listing, reading and
// updating mailboxes, setting or resetting phone PINs, and managing the
// tenant's voicemail settings (design D2, D9, D10).
type MailboxService struct {
	pool *corepostgres.Pool
	d    MailboxDeps
}

var _ ports.MailboxService = (*MailboxService)(nil)

// NewMailboxService wires the slice-1 voicemail use cases.
func NewMailboxService(pool *corepostgres.Pool, d MailboxDeps) *MailboxService {
	if d.Hasher == nil {
		d.Hasher = NewPinHasher()
	}
	if d.Now == nil {
		d.Now = func() time.Time { return time.Now().UTC() }
	}
	return &MailboxService{pool: pool, d: d}
}

// voicemailInvalidErr wraps a domain validation refusal together with
// ports.ErrInvalidInput while keeping the exact contract refusal text.
type voicemailInvalidErr struct {
	err error
}

func (e voicemailInvalidErr) Error() string { return e.err.Error() }
func (e voicemailInvalidErr) Unwrap() []error {
	return []error{ports.ErrInvalidInput, e.err}
}

func (s *MailboxService) may(ctx context.Context, principal shareddomain.PrincipalID, action string, tenantID shareddomain.TenantID) bool {
	return s.d.Authz.AuthorizeAction(ctx, principal, action, tenantID.String()) == nil
}

func (s *MailboxService) accessFor(ctx context.Context, principal shareddomain.PrincipalID, tenantID shareddomain.TenantID, owner shareddomain.PrincipalID) domain.VoicemailAccess {
	hasSelf := s.may(ctx, principal, actionVoicemailSelf, tenantID)
	return domain.VoicemailAccess{
		Owner:   hasSelf && !owner.IsZero() && owner == principal,
		ReadAny: s.may(ctx, principal, actionVoicemailReadAny, tenantID),
		Write:   s.may(ctx, principal, actionVoicemailWrite, tenantID),
	}
}

func (s *MailboxService) view(ctx context.Context, tenantID shareddomain.TenantID, rec ports.MailboxRecord, now time.Time, names map[shareddomain.PrincipalID]string) ports.MailboxView {
	var name string
	if !rec.Owner.IsZero() {
		if cached, ok := names[rec.Owner]; ok {
			name = cached
		} else if s.d.Principals != nil {
			if p, err := s.d.Principals.GetPrincipal(ctx, tenantID, rec.Owner); err == nil {
				name = p.DisplayName
				if names != nil {
					names[rec.Owner] = name
				}
			}
		}
	}
	return ports.MailboxView{
		Mailbox:          rec.Mailbox,
		Greetings:        rec.Greetings,
		PinSet:           rec.PinSet,
		PinLocked:        rec.PinLock.Locked(now),
		OwnerID:          rec.Owner,
		OwnerDisplayName: name,
		NewCount:         rec.NewCount,
		SavedCount:       rec.SavedCount,
	}
}

func (s *MailboxService) auditTx(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, actor Actor, action, resourceType, resourceID string, before, after map[string]any, at time.Time) error {
	if s.d.Audit == nil {
		return errors.New("voicemail audit is not configured")
	}
	entry := identitydomain.NewAuditEntry(tenantID, uuid.UUID(actor.PrincipalID), identitydomain.ActorPrincipal,
		action, resourceType, resourceID, before, after, nil, at)
	return s.d.Audit.AppendAuditTx(ctx, tx, entry)
}

func mailboxAuditState(cfg domain.MailboxConfig) map[string]any {
	return map[string]any{
		"enabled":             cfg.Enabled,
		"notify_email":        cfg.NotifyEmail,
		"max_messages":        cfg.MaxMessages,
		"max_message_seconds": cfg.MaxMessageSeconds,
	}
}

func voicemailSettingsAuditState(set domain.VoicemailSettings) map[string]any {
	return map[string]any{
		"retention_days":         set.RetentionDays,
		"email_link_days":        set.EmailLinkDays,
		"require_pin_own_device": set.RequirePinOwnDevice,
	}
}

// ListMailboxes returns a page ordered by extension number. A caller with
// read_any sees every mailbox unless OwnedOnly is true; a caller with
// pbx.self.voicemail alone always sees only their own.
func (s *MailboxService) ListMailboxes(ctx context.Context, q ports.ListMailboxesQuery) ([]ports.MailboxView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return nil, err
	}
	readAny := s.may(ctx, actor.PrincipalID, actionVoicemailReadAny, q.TenantID)
	self := s.may(ctx, actor.PrincipalID, actionVoicemailSelf, q.TenantID)
	if !readAny && !self {
		return nil, identityports.ErrPermissionDenied
	}
	if q.Page.Offset < 0 {
		return nil, voicemailInvalidErr{err: errors.New("offset must not be negative")}
	}
	filter := ports.MailboxFilter{Page: q.Page}
	if !readAny || q.OwnedOnly {
		owner := actor.PrincipalID
		filter.Owner = &owner
	}
	var recs []ports.MailboxRecord
	err = s.pool.WithTenant(ctx, q.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		recs, err = s.d.Mailboxes.ListMailboxes(ctx, tx, q.TenantID, filter)
		return err
	})
	if err != nil {
		return nil, err
	}
	now := s.d.Now()
	names := make(map[shareddomain.PrincipalID]string)
	out := make([]ports.MailboxView, len(recs))
	for i, rec := range recs {
		out[i] = s.view(ctx, q.TenantID, rec, now, names)
	}
	return out, nil
}

// GetMailbox returns one mailbox if the caller may see it; otherwise it
// answers ErrMailboxNotFound (INV-10).
func (s *MailboxService) GetMailbox(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) (ports.MailboxView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return ports.MailboxView{}, err
	}
	var rec ports.MailboxRecord
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		rec, err = s.d.Mailboxes.GetMailbox(ctx, tx, tenantID, id)
		return err
	})
	if errors.Is(err, ports.ErrNotFound) {
		return ports.MailboxView{}, ports.ErrMailboxNotFound
	}
	if err != nil {
		return ports.MailboxView{}, err
	}
	if !s.accessFor(ctx, actor.PrincipalID, tenantID, rec.Owner).MaySee() {
		return ports.MailboxView{}, ports.ErrMailboxNotFound
	}
	return s.view(ctx, tenantID, rec, s.d.Now(), nil), nil
}

// UpdateMailbox applies a partial update under the owner-versus-admin
// field rule and audits every actual change.
func (s *MailboxService) UpdateMailbox(ctx context.Context, cmd ports.UpdateMailboxCommand) (ports.MailboxView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return ports.MailboxView{}, err
	}
	now := s.d.Now()
	var afterRec ports.MailboxRecord
	err = s.pool.WithTenant(ctx, cmd.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		rec, err := s.d.Mailboxes.GetMailboxForUpdate(ctx, tx, cmd.TenantID, cmd.MailboxID)
		if errors.Is(err, ports.ErrNotFound) {
			return ports.ErrMailboxNotFound
		}
		if err != nil {
			return err
		}
		access := s.accessFor(ctx, actor.PrincipalID, cmd.TenantID, rec.Owner)
		if err := access.AuthorizeUpdate(cmd.Update); err != nil {
			if errors.Is(err, domain.ErrMailboxNotVisible) {
				return ports.ErrMailboxNotFound
			}
			return identityports.ErrPermissionDenied
		}
		if cmd.Update.IsEmpty() {
			afterRec = rec
			return nil
		}
		before := rec.Mailbox.Config
		after := cmd.Update.Apply(before)
		if err := after.Validate(); err != nil {
			return voicemailInvalidErr{err: err}
		}
		if err := s.d.Mailboxes.UpdateMailboxConfig(ctx, tx, cmd.TenantID, cmd.MailboxID, after, now); err != nil {
			return err
		}
		rec.Mailbox.Config = after
		afterRec = rec
		return s.auditTx(ctx, tx, cmd.TenantID, actor, auditMailboxUpdated, "voicemail_mailbox",
			cmd.MailboxID.String(), mailboxAuditState(before), mailboxAuditState(after), now)
	})
	if err != nil {
		return ports.MailboxView{}, err
	}
	return s.view(ctx, cmd.TenantID, afterRec, now, nil), nil
}

// SetPhonePin validates, Argon2id-hashes and stores an extension's phone
// PIN, clearing any lock and failure window in the same statement. The
// PIN itself is never logged, audited or returned.
func (s *MailboxService) SetPhonePin(ctx context.Context, cmd ports.SetPhonePinCommand) (ports.MailboxView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return ports.MailboxView{}, err
	}
	now := s.d.Now()
	var afterRec ports.MailboxRecord
	err = s.pool.WithTenant(ctx, cmd.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		ext, err := s.d.Extensions.Get(ctx, tx, cmd.TenantID, cmd.ExtensionID)
		if errors.Is(err, ports.ErrNotFound) {
			return ports.ErrNoSuchExtension
		}
		if err != nil {
			return err
		}
		rec, err := s.d.Mailboxes.GetMailboxByExtension(ctx, tx, cmd.TenantID, cmd.ExtensionID)
		if errors.Is(err, ports.ErrNotFound) {
			return ports.ErrNoSuchExtension
		}
		if err != nil {
			return err
		}
		access := s.accessFor(ctx, actor.PrincipalID, cmd.TenantID, rec.Owner)
		if !access.MaySetPin() {
			return identityports.ErrPermissionDenied
		}
		if err := domain.ValidatePin(cmd.Pin, ext.Number); err != nil {
			return voicemailInvalidErr{err: err}
		}
		hash, err := s.d.Hasher.Hash(cmd.Pin)
		if err != nil {
			return err
		}
		wasSet := rec.PinSet
		wasLocked := rec.PinLock.Locked(now)
		if err := s.d.Pins.SetPinHash(ctx, tx, cmd.TenantID, cmd.ExtensionID, hash, now); err != nil {
			return err
		}
		rec.PinSet = true
		rec.PinLock = domain.PinLock{}
		afterRec = rec

		auditAction := auditPinSet
		if access.Write && (!access.Owner || wasLocked) {
			auditAction = auditPinReset
		}
		return s.auditTx(ctx, tx, cmd.TenantID, actor, auditAction, "extension_pin",
			cmd.ExtensionID.String(),
			map[string]any{"pin_set": wasSet, "pin_locked": wasLocked},
			map[string]any{"pin": "[REDACTED]", "pin_set": true, "pin_locked": false},
			now)
	})
	if err != nil {
		return ports.MailboxView{}, err
	}
	return s.view(ctx, cmd.TenantID, afterRec, now, nil), nil
}

// GetVoicemailSettings returns the tenant's voicemail policy. Needs
// pbx.voicemail.read_any or pbx.voicemail.write.
func (s *MailboxService) GetVoicemailSettings(ctx context.Context, tenantID shareddomain.TenantID) (domain.VoicemailSettings, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return domain.VoicemailSettings{}, err
	}
	if !s.may(ctx, actor.PrincipalID, actionVoicemailReadAny, tenantID) &&
		!s.may(ctx, actor.PrincipalID, actionVoicemailWrite, tenantID) {
		return domain.VoicemailSettings{}, identityports.ErrPermissionDenied
	}
	var out domain.VoicemailSettings
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.d.Settings.GetVoicemailSettings(ctx, tx, tenantID)
		return err
	})
	return out, err
}

// UpdateVoicemailSettings replaces the tenant's voicemail policy. Needs
// pbx.voicemail.write and is audited with before and after states.
func (s *MailboxService) UpdateVoicemailSettings(ctx context.Context, tenantID shareddomain.TenantID, settings domain.VoicemailSettings) (domain.VoicemailSettings, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return domain.VoicemailSettings{}, err
	}
	if err := s.d.Authz.AuthorizeAction(ctx, actor.PrincipalID, actionVoicemailWrite, tenantID.String()); err != nil {
		return domain.VoicemailSettings{}, identityports.ErrPermissionDenied
	}
	if err := settings.Validate(); err != nil {
		return domain.VoicemailSettings{}, voicemailInvalidErr{err: err}
	}
	now := s.d.Now()
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		before, err := s.d.Settings.GetVoicemailSettings(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		if err := s.d.Settings.PutVoicemailSettings(ctx, tx, tenantID, settings); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, tenantID, actor, auditSettingsUpdated, "voicemail_settings",
			tenantID.String(), voicemailSettingsAuditState(before), voicemailSettingsAuditState(settings), now)
	})
	if err != nil {
		return domain.VoicemailSettings{}, err
	}
	return settings, nil
}
