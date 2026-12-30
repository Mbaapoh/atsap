package ports

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	shareddomain "atsap-api/internal/shared/domain"
)

// Deposit refusals returned by VoicemailDepositStore.DepositMessage.
var (
	ErrDepositMailboxFull = errors.New("voicemail mailbox is full")
	ErrDepositTooShort    = errors.New("voicemail message is shorter than minimum duration")
)

// DepositMessageInput carries the fields persisted for one deposited
// voicemail message (pbx-voicemail design D2, D7, D12).
type DepositMessageInput struct {
	ID           uuid.UUID
	TenantID     shareddomain.TenantID
	MailboxID    uuid.UUID
	CallerNumber string
	CallerName   string
	DurationMS   int
	StorageKey   string
	StoreRef     string
	ReceivedAt   time.Time
	ExpiresAt    time.Time
	NextNotifyAt time.Time
}

// VoicemailDepositStore persists deposited voicemail messages and bumps
// mailbox timestamps for MWI reconciliation inside the caller's tenant
// transaction (task 3.6). The once-per-day full_notified_on claim is owned
// by VoicemailNotifier.NotifyMailboxFull (task 6.2) inside its send
// transaction so a failed email rolls back the claim.
type VoicemailDepositStore interface {
	DepositMessage(ctx context.Context, tx pgx.Tx, msg DepositMessageInput) (created bool, err error)
	TouchMailboxUpdated(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, at time.Time) error
	MailboxCounts(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID) (newCount, savedCount int, err error)
}
