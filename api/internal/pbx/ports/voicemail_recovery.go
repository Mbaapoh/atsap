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

// VoicemailDepositStore persists deposited voicemail messages, bumps
// mailbox timestamps for MWI reconciliation, and claims the once-per-day
// mailbox-full notice inside the caller's tenant transaction (task 3.6).
type VoicemailDepositStore interface {
	DepositMessage(ctx context.Context, tx pgx.Tx, msg DepositMessageInput) (created bool, err error)
	TouchMailboxUpdated(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, at time.Time) error
	MailboxCounts(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID) (newCount, savedCount int, err error)
	ClaimFullNotice(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, tenantDate string) (bool, error)
}
