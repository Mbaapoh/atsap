package application

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	identitydomain "atsap-api/internal/identity/domain"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
)

// Voicemail retention sweeper cadence and audit/event constants
// (pbx-voicemail design D2, D8, D9; task 6.3).
const (
	VoicemailRetentionInterval = 10 * time.Minute
	defaultRetentionBatchSize  = 100

	auditVoicemailDeleted  = "voicemail.deleted"
	OutboxVoicemailDeleted = "pbx.voicemail_deleted"
	deleteReasonRetention  = "retention"
)

// VoicemailRetentionDeps are the ports VoicemailRetentionSweeper orchestrates.
type VoicemailRetentionDeps struct {
	Scanner   ports.VoicemailRetentionScanner
	Store     ports.VoicemailRetentionStore
	Audio     ports.VoicemailAudioDeleter
	Audit     AuditAppender
	Outbox    ports.OutboxWriter
	MWI       ports.VoicemailMWIPublisher
	BatchSize int
	Logger    *slog.Logger
}

// VoicemailRetentionSweeper deletes expired voicemail rows (with retention
// audit, outbox event, and post-commit MWI) and purges queued encrypted
// audio objects through RecordingStore.Delete (design D2, task 6.3).
type VoicemailRetentionSweeper struct {
	pool *corepostgres.Pool
	d    VoicemailRetentionDeps
}

// NewVoicemailRetentionSweeper constructs a VoicemailRetentionSweeper.
func NewVoicemailRetentionSweeper(pool *corepostgres.Pool, d VoicemailRetentionDeps) *VoicemailRetentionSweeper {
	if d.BatchSize <= 0 {
		d.BatchSize = defaultRetentionBatchSize
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &VoicemailRetentionSweeper{pool: pool, d: d}
}

// Run sweeps every interval until ctx ends.
func (s *VoicemailRetentionSweeper) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = VoicemailRetentionInterval
	}
	for {
		if err := s.Sweep(ctx, time.Now().UTC()); err != nil && ctx.Err() == nil {
			s.d.Logger.Error("pbx: voicemail retention sweep failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// Sweep runs one pass of expired-message deletion followed by queued audio
// purge at now.
func (s *VoicemailRetentionSweeper) Sweep(ctx context.Context, now time.Time) error {
	expErr := s.sweepExpired(ctx, now)
	purgeErr := s.sweepPurge(ctx)
	return errors.Join(expErr, purgeErr)
}

type voicemailDeletedFact struct {
	MessageID string `json:"message_id"`
	MailboxID string `json:"mailbox_id"`
	Reason    string `json:"reason"`
}

func (s *VoicemailRetentionSweeper) sweepExpired(ctx context.Context, now time.Time) error {
	refs, err := s.d.Scanner.ExpiredMessages(ctx, s.d.BatchSize)
	if err != nil {
		return err
	}
	var failed []error
	for _, ref := range refs {
		if err := s.expireOne(ctx, ref, now); err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

func (s *VoicemailRetentionSweeper) expireOne(ctx context.Context, ref ports.VoicemailScanRef, now time.Time) error {
	var (
		deleted    bool
		mailboxID  uuid.UUID
		newCount   int
		savedCount int
	)
	err := s.pool.WithTenant(ctx, ref.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		msg, locked, err := s.d.Store.LockMessageForExpiry(ctx, tx, ref.TenantID, ref.ID)
		if err != nil || !locked {
			return err
		}
		if !domain.IsMessageRetentionDue(msg.ExpiresAt, now) {
			return nil
		}
		ok, err := s.d.Store.DeleteMessage(ctx, tx, ref.TenantID, msg.ID)
		if err != nil || !ok {
			return err
		}
		if err := s.recordExpiryEffects(ctx, tx, ref.TenantID, msg, now); err != nil {
			return err
		}
		newCount, savedCount, err = s.d.Store.CountByMailbox(ctx, tx, ref.TenantID, msg.MailboxID)
		if err != nil {
			return err
		}
		deleted = true
		mailboxID = msg.MailboxID
		return nil
	})
	if err != nil {
		return err
	}
	if deleted && s.d.MWI != nil {
		if err := s.d.MWI.SetMailboxCounts(ctx, domain.MailboxMWIName(mailboxID), newCount, savedCount); err != nil {
			s.d.Logger.Warn("pbx: voicemail retention MWI publish failed",
				"tenant_id", ref.TenantID.String(), "mailbox_id", mailboxID.String(), "error", err)
		}
	}
	return nil
}

func (s *VoicemailRetentionSweeper) recordExpiryEffects(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, msg ports.VoicemailMessage, now time.Time) error {
	if s.d.Audit != nil {
		entry := identitydomain.NewAuditEntry(
			tenantID, identitydomain.SystemActorID, identitydomain.ActorSystem,
			auditVoicemailDeleted, "voicemail_message", msg.ID.String(),
			nil,
			map[string]any{
				"mailbox_id": msg.MailboxID.String(),
				"reason":     deleteReasonRetention,
			},
			nil, now,
		)
		if err := s.d.Audit.AppendAuditTx(ctx, tx, entry); err != nil {
			return fmt.Errorf("audit retention delete: %w", err)
		}
	}
	if s.d.Outbox != nil {
		fact := voicemailDeletedFact{
			MessageID: msg.ID.String(),
			MailboxID: msg.MailboxID.String(),
			Reason:    deleteReasonRetention,
		}
		if err := s.d.Outbox.AppendOutbox(ctx, tx, tenantID, OutboxVoicemailDeleted, msg.ID.String(), fact); err != nil {
			return fmt.Errorf("outbox retention delete: %w", err)
		}
	}
	return nil
}

func (s *VoicemailRetentionSweeper) sweepPurge(ctx context.Context) error {
	if s.d.Audio == nil {
		return nil
	}
	refs, err := s.d.Scanner.PurgeDue(ctx, s.d.BatchSize)
	if err != nil {
		return err
	}
	var failed []error
	for _, ref := range refs {
		err := s.purgeOne(ctx, ref)
		if err == nil {
			continue
		}
		if errors.Is(err, recordingstore.ErrUnavailable) {
			s.d.Logger.Warn("pbx: recording storage unavailable during voicemail purge; skipping batch",
				"tenant_id", ref.TenantID.String(), "error", err)
			failed = append(failed, err)
			break
		}
		failed = append(failed, err)
	}
	return errors.Join(failed...)
}

func (s *VoicemailRetentionSweeper) purgeOne(ctx context.Context, ref ports.VoicemailScanRef) error {
	return s.pool.WithTenant(ctx, ref.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		item, locked, err := s.d.Store.LockPurgeItem(ctx, tx, ref.TenantID, ref.ID)
		if err != nil || !locked {
			return err
		}
		key, err := recordingstore.ParseKey(ref.TenantID, item.StorageKey)
		if err != nil {
			return fmt.Errorf("parse purge storage key: %w", err)
		}
		delErr := s.d.Audio.Delete(ctx, ref.TenantID, recordingstore.StoreRef(item.StoreRef), key)
		if delErr != nil && !errors.Is(delErr, recordingstore.ErrNotFound) {
			return delErr
		}
		return s.d.Store.DeletePurgeItem(ctx, tx, ref.TenantID, item.ID)
	})
}
