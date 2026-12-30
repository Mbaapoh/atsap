package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// VoicemailDepositAdapter implements ports.VoicemailDepositStore over
// VoicemailMessageStore and voicemail_mailboxes (pbx-voicemail task 3.6).
type VoicemailDepositAdapter struct {
	messages *VoicemailMessageStore
}

var _ ports.VoicemailDepositStore = (*VoicemailDepositAdapter)(nil)

// NewVoicemailDepositAdapter returns a VoicemailDepositAdapter.
func NewVoicemailDepositAdapter(messages *VoicemailMessageStore) *VoicemailDepositAdapter {
	if messages == nil {
		messages = NewVoicemailMessageStore()
	}
	return &VoicemailDepositAdapter{messages: messages}
}

// DepositMessage inserts a NEW voicemail message under FOR UPDATE on the
// mailbox, idempotent on (tenant_id, storage_key).
func (a *VoicemailDepositAdapter) DepositMessage(ctx context.Context, tx pgx.Tx, msg ports.DepositMessageInput) (bool, error) {
	_, created, err := a.messages.Deposit(ctx, tx, VoicemailMessage{
		ID:           msg.ID,
		TenantID:     msg.TenantID,
		MailboxID:    msg.MailboxID,
		Folder:       VoicemailFolderNew,
		CallerNumber: msg.CallerNumber,
		CallerName:   msg.CallerName,
		DurationMS:   msg.DurationMS,
		StorageKey:   msg.StorageKey,
		StoreRef:     msg.StoreRef,
		ReceivedAt:   msg.ReceivedAt,
		ExpiresAt:    msg.ExpiresAt,
		NextNotifyAt: msg.NextNotifyAt,
	})
	if errors.Is(err, ErrVoicemailMailboxFull) {
		return false, ports.ErrDepositMailboxFull
	}
	if errors.Is(err, ErrVoicemailTooShort) {
		return false, ports.ErrDepositTooShort
	}
	return created, err
}

// TouchMailboxUpdated bumps voicemail_mailboxes.updated_at for MWI reconciliation.
func (a *VoicemailDepositAdapter) TouchMailboxUpdated(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `
		UPDATE voicemail_mailboxes
		SET updated_at = GREATEST(updated_at, $3)
		WHERE tenant_id = $1 AND id = $2`,
		tenantID.String(), mailboxID, at)
	if err != nil {
		return fmt.Errorf("touch mailbox updated_at on deposit: %w", err)
	}
	return nil
}

// MailboxCounts returns the new and saved counts for mailboxID.
func (a *VoicemailDepositAdapter) MailboxCounts(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID) (int, int, error) {
	return a.messages.CountByMailbox(ctx, tx, tenantID, mailboxID)
}

// ClaimFullNotice atomically sets voicemail_mailboxes.full_notified_on to
// tenantDate (YYYY-MM-DD in the tenant's IANA time zone) when it differs,
// ensuring at most one "mailbox full" notice per day (design D7).
func (a *VoicemailDepositAdapter) ClaimFullNotice(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, tenantDate string) (bool, error) {
	tag, err := tx.Exec(ctx, `
		UPDATE voicemail_mailboxes
		SET full_notified_on = $3::date, updated_at = NOW()
		WHERE tenant_id = $1
		  AND id = $2
		  AND full_notified_on IS DISTINCT FROM $3::date`,
		tenantID.String(), mailboxID, tenantDate)
	if err != nil {
		return false, fmt.Errorf("claim mailbox full notice: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
