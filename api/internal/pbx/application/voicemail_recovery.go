package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/handoff"
	shareddomain "atsap-api/internal/shared/domain"
)

// VoicemailHandoffPurpose is the recording_handoffs.purpose value for
// voicemail message deposits (design D4, D12).
const VoicemailHandoffPurpose = "voicemail"

// VoicemailDepositMeta is the JSON metadata stored in recording_handoffs.meta
// for a voicemail deposit. It holds ids and caller identity only, never a
// storage key, store ref, or engine identifier (design D11).
type VoicemailDepositMeta struct {
	MailboxID    uuid.UUID `json:"mailbox_id"`
	MessageID    uuid.UUID `json:"message_id"`
	CallerNumber string    `json:"caller_number,omitempty"`
	CallerName   string    `json:"caller_name,omitempty"`
	ReceivedAt   time.Time `json:"received_at,omitempty"`
}

// VoicemailDepositCompleterDeps configures VoicemailDepositCompleter.
type VoicemailDepositCompleterDeps struct {
	Store    ports.VoicemailDepositStore
	Settings ports.VoicemailSettingsStore
	Outbox   ports.OutboxWriter
	Zones    ports.TenantZones
	Logger   *slog.Logger
	Now      func() time.Time
	// OnDeposited is invoked strictly outside the database transaction after
	// a new message commits so MWI counts can be published (design D8).
	OnDeposited func(ctx context.Context, tenantID shareddomain.TenantID, mailboxID uuid.UUID, newCount, savedCount int)
	// OnMailboxFull is invoked outside the transaction only when the
	// conditional full_notified_on update claimed today's once-per-day
	// mailbox-full notice (design D7, task 3.6/6.2).
	OnMailboxFull func(ctx context.Context, tenantID shareddomain.TenantID, mailboxID uuid.UUID)
}

// VoicemailDepositCompleter implements recordingstore.Completer for
// purpose "voicemail": deposits the message idempotently on storage_key,
// emits pbx.voicemail_deposited (ids only), handles mailbox-full conditional
// daily notices, and invokes post-commit hooks (pbx-voicemail task 3.6,
// design D7, D12).
type VoicemailDepositCompleter struct {
	pool *corepostgres.Pool
	d    VoicemailDepositCompleterDeps
}

var _ recordingstore.Completer = (*VoicemailDepositCompleter)(nil)

// NewVoicemailDepositCompleter constructs a VoicemailDepositCompleter.
func NewVoicemailDepositCompleter(pool *corepostgres.Pool, d VoicemailDepositCompleterDeps) *VoicemailDepositCompleter {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Now == nil {
		d.Now = func() time.Time { return time.Now().UTC() }
	}
	return &VoicemailDepositCompleter{pool: pool, d: d}
}

// Complete commits the uploaded voicemail recording into voicemail_messages.
// Replaying the same storage_key is a no-op; a message under 2 s or into a
// full/missing mailbox returns handoff.ErrDiscard so the worker cleans up
// the stored object and spool file.
func (c *VoicemailDepositCompleter) Complete(ctx context.Context, meta recordingstore.HandoffMeta) error {
	if !domain.IsDepositLongEnough(meta.DurationMS) {
		return handoff.ErrDiscard
	}
	var payload VoicemailDepositMeta
	if err := json.Unmarshal(meta.Meta, &payload); err != nil {
		return fmt.Errorf("%w: decode voicemail deposit meta: %v", handoff.ErrDiscard, err)
	}
	if payload.MailboxID == uuid.Nil || payload.MessageID == uuid.Nil {
		return fmt.Errorf("%w: voicemail deposit meta missing mailbox_id or message_id", handoff.ErrDiscard)
	}

	now := c.d.Now()
	receivedAt := payload.ReceivedAt
	if receivedAt.IsZero() {
		receivedAt = now
	}

	tenantZone := c.tenantLocation(ctx, meta.TenantID)
	tenantDate := now.In(tenantZone).Format("2006-01-02")

	var (
		created     bool
		discardFull bool
		claimedFull bool
		discarded   bool
		newCount    int
		savedCount  int
	)
	if err := c.pool.WithTenant(ctx, meta.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		settings, err := c.d.Settings.GetVoicemailSettings(ctx, tx, meta.TenantID)
		if err != nil {
			return err
		}
		expiresAt := receivedAt.Add(time.Duration(settings.RetentionDays) * 24 * time.Hour)

		var derr error
		created, derr = c.d.Store.DepositMessage(ctx, tx, ports.DepositMessageInput{
			ID:           payload.MessageID,
			TenantID:     meta.TenantID,
			MailboxID:    payload.MailboxID,
			CallerNumber: payload.CallerNumber,
			CallerName:   payload.CallerName,
			DurationMS:   meta.DurationMS,
			StorageKey:   meta.Key.String(),
			StoreRef:     meta.StoreRef.String(),
			ReceivedAt:   receivedAt,
			ExpiresAt:    expiresAt,
			NextNotifyAt: now,
		})
		switch {
		case errors.Is(derr, ports.ErrDepositTooShort), errors.Is(derr, ports.ErrNotFound):
			discarded = true
			return nil
		case errors.Is(derr, ports.ErrDepositMailboxFull):
			discardFull = true
			claimedFull, err = c.d.Store.ClaimFullNotice(ctx, tx, meta.TenantID, payload.MailboxID, tenantDate)
			return err
		case derr != nil:
			return derr
		}
		if !created {
			return nil
		}
		if err := c.d.Store.TouchMailboxUpdated(ctx, tx, meta.TenantID, payload.MailboxID, now); err != nil {
			return err
		}
		if c.d.Outbox != nil {
			if err := c.d.Outbox.AppendOutbox(ctx, tx, meta.TenantID, "pbx.voicemail_deposited", payload.MessageID.String(), map[string]any{
				"mailbox_id":    payload.MailboxID.String(),
				"message_id":    payload.MessageID.String(),
				"caller_number": payload.CallerNumber,
				"duration_ms":   meta.DurationMS,
			}); err != nil {
				return err
			}
		}
		newCount, savedCount, err = c.d.Store.MailboxCounts(ctx, tx, meta.TenantID, payload.MailboxID)
		return err
	}); err != nil {
		return err
	}

	if discardFull {
		if claimedFull && c.d.OnMailboxFull != nil {
			c.d.OnMailboxFull(ctx, meta.TenantID, payload.MailboxID)
		}
		return handoff.ErrDiscard
	}
	if discarded {
		return handoff.ErrDiscard
	}
	if created && c.d.OnDeposited != nil {
		c.d.OnDeposited(ctx, meta.TenantID, payload.MailboxID, newCount, savedCount)
	}
	return nil
}

func (c *VoicemailDepositCompleter) tenantLocation(ctx context.Context, tenantID shareddomain.TenantID) *time.Location {
	if c.d.Zones == nil {
		return time.UTC
	}
	tz, err := c.d.Zones.TenantTimeZone(ctx, tenantID)
	if err != nil || tz == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}
