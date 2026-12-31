package application

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	identitydomain "atsap-api/internal/identity/domain"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
)

// Slice-4 voicemail audit action names and outbox event types (design D9).
const (
	auditVoicemailListened       = "voicemail.listened"
	auditVoicemailMsgDeleted     = "voicemail.deleted"
	auditVoicemailGreetingDel    = "voicemail.greeting_deleted"
	OutboxVoicemailFolderChanged = "pbx.voicemail_folder_changed"
	OutboxVoicemailMsgDeleted    = "pbx.voicemail_deleted"
	deleteReasonUser             = "user"
)

// VoicemailMessageDeps are the ports VoicemailMessageService orchestrates.
type VoicemailMessageDeps struct {
	Messages  ports.VoicemailMessageQueryStore
	Mailboxes ports.MailboxStore
	Settings  ports.VoicemailSettingsStore
	Signer    ports.VoicemailURLSigner
	Authz     Authorizer
	Audit     AuditAppender
	Outbox    ports.OutboxWriter
	MWI       ports.VoicemailMWISetter
	Now       func() time.Time
	Logger    *slog.Logger
}

// VoicemailMessageService implements ports.VoicemailMessageService
// (pbx-voicemail design D5, D8, D9, D10; task 4.2).
type VoicemailMessageService struct {
	pool *corepostgres.Pool
	d    VoicemailMessageDeps
}

var _ ports.VoicemailMessageService = (*VoicemailMessageService)(nil)

// NewVoicemailMessageService constructs a VoicemailMessageService.
func NewVoicemailMessageService(pool *corepostgres.Pool, d VoicemailMessageDeps) *VoicemailMessageService {
	if d.Now == nil {
		d.Now = func() time.Time { return time.Now().UTC() }
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &VoicemailMessageService{pool: pool, d: d}
}

func (s *VoicemailMessageService) may(ctx context.Context, principal shareddomain.PrincipalID, action string, tenantID shareddomain.TenantID) bool {
	return s.d.Authz.AuthorizeAction(ctx, principal, action, tenantID.String()) == nil
}

func (s *VoicemailMessageService) accessFor(ctx context.Context, principal shareddomain.PrincipalID, tenantID shareddomain.TenantID, owner shareddomain.PrincipalID) domain.VoicemailAccess {
	hasSelf := s.may(ctx, principal, actionVoicemailSelf, tenantID)
	return domain.VoicemailAccess{
		Owner:   hasSelf && !owner.IsZero() && owner == principal,
		ReadAny: s.may(ctx, principal, actionVoicemailReadAny, tenantID),
		Write:   s.may(ctx, principal, actionVoicemailWrite, tenantID),
	}
}

func (s *VoicemailMessageService) requireAnyVoicemailPerm(ctx context.Context, actor Actor, tenantID shareddomain.TenantID) error {
	if s.may(ctx, actor.PrincipalID, actionVoicemailSelf, tenantID) ||
		s.may(ctx, actor.PrincipalID, actionVoicemailReadAny, tenantID) ||
		s.may(ctx, actor.PrincipalID, actionVoicemailWrite, tenantID) {
		return nil
	}
	return identityports.ErrPermissionDenied
}

func toVoicemailView(rec ports.VoicemailMessageRecord, emailLinkDays int, now time.Time) ports.VoicemailMessageView {
	return ports.VoicemailMessageView{
		ID:           rec.ID,
		MailboxID:    rec.MailboxID,
		Folder:       rec.Folder,
		CallerNumber: rec.CallerNumber,
		CallerName:   rec.CallerName,
		DurationMS:   rec.DurationMS,
		ReceivedAt:   rec.ReceivedAt,
		ExpiresAt:    rec.ExpiresAt,
		LinkExpired:  domain.IsEmailLinkExpired(rec.ReceivedAt, emailLinkDays, now),
	}
}

func vmMWIName(mailboxID uuid.UUID) string {
	return "vm_" + strings.ReplaceAll(mailboxID.String(), "-", "")
}

func (s *VoicemailMessageService) publishMWI(ctx context.Context, tenantID shareddomain.TenantID, mailboxID uuid.UUID, newCount, savedCount int) {
	if s.d.MWI == nil {
		return
	}
	if err := s.d.MWI.SetMailboxCounts(ctx, vmMWIName(mailboxID), newCount, savedCount); err != nil {
		s.d.Logger.Warn("pbx: voicemail MWI publish failed",
			"tenant_id", tenantID.String(), "mailbox_id", mailboxID.String(), "error", err)
	}
}

// ListVoicemails lists messages in q.MailboxID ordered newest first.
func (s *VoicemailMessageService) ListVoicemails(ctx context.Context, q ports.ListVoicemailsQuery) ([]ports.VoicemailMessageView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.requireAnyVoicemailPerm(ctx, actor, q.TenantID); err != nil {
		return nil, err
	}
	if q.Folder != "" && !q.Folder.Valid() {
		return nil, voicemailInvalidErr{err: domain.ErrMessageFolderInvalid}
	}
	if q.Page.Offset < 0 {
		return nil, voicemailInvalidErr{err: errors.New("offset must not be negative")}
	}
	now := s.d.Now()
	var views []ports.VoicemailMessageView
	err = s.pool.WithTenant(ctx, q.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		mb, err := s.d.Mailboxes.GetMailbox(ctx, tx, q.TenantID, q.MailboxID)
		if errors.Is(err, ports.ErrNotFound) {
			return ports.ErrMailboxNotFound
		}
		if err != nil {
			return err
		}
		access := s.accessFor(ctx, actor.PrincipalID, q.TenantID, mb.Owner)
		if !access.Owner && !access.ReadAny && !access.Write {
			return ports.ErrMailboxNotFound
		}
		settings, err := s.d.Settings.GetVoicemailSettings(ctx, tx, q.TenantID)
		if err != nil {
			return err
		}
		recs, err := s.d.Messages.ListMessages(ctx, tx, q.TenantID, q.MailboxID, q.Folder, q.Page)
		if err != nil {
			return err
		}
		views = make([]ports.VoicemailMessageView, 0, len(recs))
		for _, rec := range recs {
			views = append(views, toVoicemailView(rec, settings.EmailLinkDays, now))
		}
		return nil
	})
	return views, err
}

// GetVoicemail returns one message view when visible to the caller.
func (s *VoicemailMessageService) GetVoicemail(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) (ports.VoicemailMessageView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return ports.VoicemailMessageView{}, err
	}
	if err := s.requireAnyVoicemailPerm(ctx, actor, tenantID); err != nil {
		return ports.VoicemailMessageView{}, err
	}
	now := s.d.Now()
	var view ports.VoicemailMessageView
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rec, err := s.d.Messages.GetMessage(ctx, tx, tenantID, id)
		if errors.Is(err, ports.ErrNotFound) {
			return ports.ErrVoicemailNotFound
		}
		if err != nil {
			return err
		}
		mb, err := s.d.Mailboxes.GetMailbox(ctx, tx, tenantID, rec.MailboxID)
		if errors.Is(err, ports.ErrNotFound) {
			return ports.ErrVoicemailNotFound
		}
		if err != nil {
			return err
		}
		access := s.accessFor(ctx, actor.PrincipalID, tenantID, mb.Owner)
		if !access.Owner && !access.ReadAny && !access.Write {
			return ports.ErrVoicemailNotFound
		}
		settings, err := s.d.Settings.GetVoicemailSettings(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		view = toVoicemailView(rec, settings.EmailLinkDays, now)
		return nil
	})
	return view, err
}

// GetVoicemailPlaybackURL mints a short-lived opaque /media/rec/{token} URL
// for message id. Owners write an access log line (no audit row); non-owner
// administrators must provide a reason and write one BR-04 audit row (D5, D9).
func (s *VoicemailMessageService) GetVoicemailPlaybackURL(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID, reason string) (ports.VoicemailPlaybackURL, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return ports.VoicemailPlaybackURL{}, err
	}
	if err := s.requireAnyVoicemailPerm(ctx, actor, tenantID); err != nil {
		return ports.VoicemailPlaybackURL{}, err
	}
	if s.d.Signer == nil {
		return ports.VoicemailPlaybackURL{}, recordingstore.ErrUnavailable
	}
	now := s.d.Now()
	trimmedReason := strings.TrimSpace(reason)

	var (
		rec     ports.VoicemailMessageRecord
		isOwner bool
	)
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var rerr error
		rec, rerr = s.d.Messages.GetMessage(ctx, tx, tenantID, id)
		if errors.Is(rerr, ports.ErrNotFound) {
			return ports.ErrVoicemailNotFound
		}
		if rerr != nil {
			return rerr
		}
		mb, rerr := s.d.Mailboxes.GetMailbox(ctx, tx, tenantID, rec.MailboxID)
		if errors.Is(rerr, ports.ErrNotFound) {
			return ports.ErrVoicemailNotFound
		}
		if rerr != nil {
			return rerr
		}
		access := s.accessFor(ctx, actor.PrincipalID, tenantID, mb.Owner)
		if aerr := domain.AuthorizeMessageRead(access, trimmedReason); aerr != nil {
			switch {
			case errors.Is(aerr, domain.ErrMailboxNotVisible):
				return ports.ErrVoicemailNotFound
			case errors.Is(aerr, domain.ErrListenReasonRequired):
				return voicemailInvalidErr{err: aerr}
			default:
				return aerr
			}
		}
		isOwner = access.Owner
		if !isOwner {
			if s.d.Audit == nil {
				return errors.New("voicemail audit is not configured")
			}
			entry := identitydomain.NewAuditEntry(
				tenantID, uuid.UUID(actor.PrincipalID), identitydomain.ActorPrincipal,
				auditVoicemailListened, "voicemail_message", rec.ID.String(),
				nil,
				map[string]any{
					"mailbox_id": rec.MailboxID.String(),
					"message_id": rec.ID.String(),
					"reason":     trimmedReason,
				},
				nil, now,
			)
			if err := s.d.Audit.AppendAuditTx(ctx, tx, entry); err != nil {
				return fmt.Errorf("audit voicemail listen: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return ports.VoicemailPlaybackURL{}, err
	}

	key, err := recordingstore.ParseKey(tenantID, rec.StorageKey)
	if err != nil {
		return ports.VoicemailPlaybackURL{}, err
	}
	mediaURL, expiresAt, err := s.d.Signer.SignedURL(ctx, tenantID, recordingstore.StoreRef(rec.StoreRef), key, recordingstore.MaxMediaTokenTTL)
	if err != nil {
		return ports.VoicemailPlaybackURL{}, err
	}
	if isOwner {
		s.d.Logger.Info("pbx: voicemail owner playback access",
			"tenant_id", tenantID.String(), "principal_id", actor.PrincipalID.String(),
			"mailbox_id", rec.MailboxID.String(), "message_id", rec.ID.String())
	}
	return ports.VoicemailPlaybackURL{URL: mediaURL, ExpiresAt: expiresAt}, nil
}

type voicemailFolderChangedFact struct {
	MessageID string `json:"message_id"`
	MailboxID string `json:"mailbox_id"`
	Folder    string `json:"folder"`
}

type voicemailDeletedByUserFact struct {
	MessageID string `json:"message_id"`
	MailboxID string `json:"mailbox_id"`
	Reason    string `json:"reason"`
}

func (s *VoicemailMessageService) loadMessageForMutation(ctx context.Context, tx pgx.Tx, actor Actor, tenantID shareddomain.TenantID, id uuid.UUID) (ports.VoicemailMessageRecord, error) {
	rec, err := s.d.Messages.GetMessageForUpdate(ctx, tx, tenantID, id)
	if errors.Is(err, ports.ErrNotFound) {
		return ports.VoicemailMessageRecord{}, ports.ErrVoicemailNotFound
	}
	if err != nil {
		return ports.VoicemailMessageRecord{}, err
	}
	mb, err := s.d.Mailboxes.GetMailbox(ctx, tx, tenantID, rec.MailboxID)
	if errors.Is(err, ports.ErrNotFound) {
		return ports.VoicemailMessageRecord{}, ports.ErrVoicemailNotFound
	}
	if err != nil {
		return ports.VoicemailMessageRecord{}, err
	}
	access := s.accessFor(ctx, actor.PrincipalID, tenantID, mb.Owner)
	if !access.Owner && !access.Write {
		if access.ReadAny {
			return ports.VoicemailMessageRecord{}, identityports.ErrPermissionDenied
		}
		return ports.VoicemailMessageRecord{}, ports.ErrVoicemailNotFound
	}
	return rec, nil
}

// MarkVoicemail moves a message between New and Saved, emits
// pbx.voicemail_folder_changed, and publishes updated MWI counts outside tx.
func (s *VoicemailMessageService) MarkVoicemail(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID, folder domain.MessageFolder) (ports.VoicemailMessageView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return ports.VoicemailMessageView{}, err
	}
	if err := s.requireAnyVoicemailPerm(ctx, actor, tenantID); err != nil {
		return ports.VoicemailMessageView{}, err
	}
	if !folder.Valid() {
		return ports.VoicemailMessageView{}, voicemailInvalidErr{err: domain.ErrMessageFolderInvalid}
	}
	now := s.d.Now()
	var (
		view       ports.VoicemailMessageView
		mailboxID  uuid.UUID
		newCount   int
		savedCount int
		changed    bool
	)
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rec, err := s.loadMessageForMutation(ctx, tx, actor, tenantID, id)
		if err != nil {
			return err
		}
		next, err := domain.TransitionMessageFolder(rec.Folder, folder)
		if err != nil {
			return voicemailInvalidErr{err: err}
		}
		if rec.Folder != next {
			if err := s.d.Messages.UpdateMessageFolder(ctx, tx, tenantID, rec.ID, next); err != nil {
				return err
			}
			rec.Folder = next
			changed = true
			if err := appendVoicemailFolderChangedOutbox(ctx, tx, s.d.Outbox, tenantID, rec.ID, rec.MailboxID, next); err != nil {
				return err
			}
		}
		newCount, savedCount, err = s.d.Messages.CountByMailbox(ctx, tx, tenantID, rec.MailboxID)
		if err != nil {
			return err
		}
		settings, err := s.d.Settings.GetVoicemailSettings(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		mailboxID = rec.MailboxID
		view = toVoicemailView(rec, settings.EmailLinkDays, now)
		return nil
	})
	if err != nil {
		return ports.VoicemailMessageView{}, err
	}
	if changed {
		s.publishMWI(ctx, tenantID, mailboxID, newCount, savedCount)
	}
	return view, nil
}

// DeleteVoicemail deletes message id (its AFTER DELETE trigger queues the
// audio in voicemail_purge_queue), writes a redacted audit row with reason
// "user", emits pbx.voicemail_deleted, and publishes updated MWI counts.
func (s *VoicemailMessageService) DeleteVoicemail(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) error {
	actor, err := actorFrom(ctx)
	if err != nil {
		return err
	}
	if err := s.requireAnyVoicemailPerm(ctx, actor, tenantID); err != nil {
		return err
	}
	now := s.d.Now()
	var (
		mailboxID  uuid.UUID
		newCount   int
		savedCount int
		deleted    bool
	)
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rec, err := s.loadMessageForMutation(ctx, tx, actor, tenantID, id)
		if err != nil {
			return err
		}
		ok, err := s.d.Messages.DeleteMessageByID(ctx, tx, tenantID, rec.ID)
		if err != nil {
			return err
		}
		if !ok {
			return ports.ErrVoicemailNotFound
		}
		if err := s.recordUserDeleteEffects(ctx, tx, tenantID, actor, rec, now); err != nil {
			return err
		}
		newCount, savedCount, err = s.d.Messages.CountByMailbox(ctx, tx, tenantID, rec.MailboxID)
		if err != nil {
			return err
		}
		mailboxID = rec.MailboxID
		deleted = true
		return nil
	})
	if err != nil {
		return err
	}
	if deleted {
		s.publishMWI(ctx, tenantID, mailboxID, newCount, savedCount)
	}
	return nil
}

func (s *VoicemailMessageService) recordUserDeleteEffects(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, actor Actor, rec ports.VoicemailMessageRecord, now time.Time) error {
	if s.d.Audit == nil {
		return errors.New("voicemail audit is not configured")
	}
	return appendVoicemailDeletedEffects(
		ctx, tx, s.d.Audit, s.d.Outbox, tenantID,
		uuid.UUID(actor.PrincipalID), identitydomain.ActorPrincipal,
		rec, nil, now,
	)
}

func appendVoicemailFolderChangedOutbox(
	ctx context.Context, tx pgx.Tx, outbox ports.OutboxWriter,
	tenantID shareddomain.TenantID, msgID, mailboxID uuid.UUID, folder domain.MessageFolder,
) error {
	if outbox == nil {
		return nil
	}
	if err := outbox.AppendOutbox(ctx, tx, tenantID, OutboxVoicemailFolderChanged, msgID.String(), voicemailFolderChangedFact{
		MessageID: msgID.String(),
		MailboxID: mailboxID.String(),
		Folder:    string(folder),
	}); err != nil {
		return fmt.Errorf("outbox folder changed: %w", err)
	}
	return nil
}

func appendVoicemailDeletedEffects(
	ctx context.Context, tx pgx.Tx, audit AuditAppender, outbox ports.OutboxWriter,
	tenantID shareddomain.TenantID, actorID uuid.UUID, actorType identitydomain.ActorType,
	rec ports.VoicemailMessageRecord, extraAfter map[string]any, now time.Time,
) error {
	if audit != nil {
		after := map[string]any{
			"mailbox_id": rec.MailboxID.String(),
			"reason":     deleteReasonUser,
		}
		for k, v := range extraAfter {
			after[k] = v
		}
		entry := identitydomain.NewAuditEntry(
			tenantID, actorID, actorType,
			auditVoicemailMsgDeleted, "voicemail_message", rec.ID.String(),
			nil, after, nil, now,
		)
		if err := audit.AppendAuditTx(ctx, tx, entry); err != nil {
			return fmt.Errorf("audit voicemail delete: %w", err)
		}
	}
	if outbox != nil {
		if err := outbox.AppendOutbox(ctx, tx, tenantID, OutboxVoicemailMsgDeleted, rec.ID.String(), voicemailDeletedByUserFact{
			MessageID: rec.ID.String(),
			MailboxID: rec.MailboxID.String(),
			Reason:    deleteReasonUser,
		}); err != nil {
			return fmt.Errorf("outbox voicemail delete: %w", err)
		}
	}
	return nil
}

func appendVoicemailGreetingDeletedAudit(
	ctx context.Context, tx pgx.Tx, audit AuditAppender,
	tenantID shareddomain.TenantID, actorID uuid.UUID, actorType identitydomain.ActorType,
	mailboxID uuid.UUID, kind string, extraAfter map[string]any, now time.Time,
) error {
	if audit == nil {
		return nil
	}
	after := map[string]any{
		"mailbox_id": mailboxID.String(),
		"kind":       kind,
	}
	for k, v := range extraAfter {
		after[k] = v
	}
	entry := identitydomain.NewAuditEntry(
		tenantID, actorID, actorType,
		auditVoicemailGreetingDel, "voicemail_greeting", mailboxID.String()+":"+kind,
		nil, after, nil, now,
	)
	if err := audit.AppendAuditTx(ctx, tx, entry); err != nil {
		return fmt.Errorf("audit greeting delete: %w", err)
	}
	return nil
}

// DeleteMailboxGreeting deletes a recorded greeting of kind (unavailable,
// busy, name, or temporary). Its AFTER DELETE trigger queues the old audio
// in voicemail_purge_queue, and the deletion is audited (design D6, D9).
func (s *VoicemailMessageService) DeleteMailboxGreeting(ctx context.Context, tenantID shareddomain.TenantID, mailboxID uuid.UUID, kind string) error {
	actor, err := actorFrom(ctx)
	if err != nil {
		return err
	}
	if err := s.requireAnyVoicemailPerm(ctx, actor, tenantID); err != nil {
		return err
	}
	switch kind {
	case recordingstore.GreetingUnavailable, recordingstore.GreetingBusy, recordingstore.GreetingName, recordingstore.GreetingTemporary:
	default:
		return voicemailInvalidErr{err: fmt.Errorf("unknown greeting kind %q", kind)}
	}
	now := s.d.Now()
	return s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		mb, err := s.d.Mailboxes.GetMailbox(ctx, tx, tenantID, mailboxID)
		if errors.Is(err, ports.ErrNotFound) {
			return ports.ErrMailboxNotFound
		}
		if err != nil {
			return err
		}
		access := s.accessFor(ctx, actor.PrincipalID, tenantID, mb.Owner)
		if !access.Owner && !access.Write {
			if access.ReadAny {
				return identityports.ErrPermissionDenied
			}
			return ports.ErrMailboxNotFound
		}
		removed, err := s.d.Messages.DeleteGreeting(ctx, tx, tenantID, mailboxID, kind)
		if err != nil {
			return err
		}
		if !removed {
			return ports.ErrNotFound
		}
		if s.d.Audit == nil {
			return errors.New("voicemail audit is not configured")
		}
		return appendVoicemailGreetingDeletedAudit(
			ctx, tx, s.d.Audit, tenantID,
			uuid.UUID(actor.PrincipalID), identitydomain.ActorPrincipal,
			mailboxID, kind, nil, now,
		)
	})
}

// VoicemailNamespaceAuthorizer implements recordingstore.NamespaceAuthorizer
// for the "voicemail" namespace: checks under tenant RLS that the key is
// still referenced by a live voicemail message or greeting, so a deleted
// message's signed URL stops playing at once (design D5).
type VoicemailNamespaceAuthorizer struct {
	pool     *corepostgres.Pool
	messages ports.VoicemailMessageQueryStore
}

var _ recordingstore.NamespaceAuthorizer = (*VoicemailNamespaceAuthorizer)(nil)

// NewVoicemailNamespaceAuthorizer returns a NamespaceAuthorizer for voicemail.
func NewVoicemailNamespaceAuthorizer(pool *corepostgres.Pool, messages ports.VoicemailMessageQueryStore) *VoicemailNamespaceAuthorizer {
	return &VoicemailNamespaceAuthorizer{pool: pool, messages: messages}
}

// AuthorizeRead returns nil iff (key, ref) exists in voicemail_messages or
// voicemail_greetings for tenant under RLS.
func (a *VoicemailNamespaceAuthorizer) AuthorizeRead(ctx context.Context, tenant shareddomain.TenantID, key recordingstore.Key, ref recordingstore.StoreRef) error {
	var ok bool
	err := a.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		var cerr error
		ok, cerr = a.messages.HasStorageKey(ctx, tx, tenant, key.String(), ref.String())
		return cerr
	})
	if err != nil {
		return err
	}
	if !ok {
		return recordingstore.ErrNotFound
	}
	return nil
}
