package ports

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
)

// ErrVoicemailNotFound reports a missing or invisible voicemail message
// (design D9, INV-10). Wraps ErrNotFound.
var ErrVoicemailNotFound error = voicemailNotFound("Voicemail message not found")

// VoicemailMessageRecord is the internal persistence representation of a
// voicemail_messages row. StorageKey and StoreRef stay inside the
// application and persistence layers and never reach API responses or
// events (PRD principle 4, design D4).
type VoicemailMessageRecord struct {
	ID           uuid.UUID
	TenantID     shareddomain.TenantID
	MailboxID    uuid.UUID
	Folder       domain.MessageFolder
	CallerNumber string
	CallerName   string
	DurationMS   int
	StorageKey   string
	StoreRef     string
	ReceivedAt   time.Time
	ExpiresAt    time.Time
}

// VoicemailMessageView is the caller-facing view of a voicemail message.
// Never carries StorageKey, StoreRef, or any engine identifier.
type VoicemailMessageView struct {
	ID           uuid.UUID
	MailboxID    uuid.UUID
	Folder       domain.MessageFolder
	CallerNumber string
	CallerName   string
	DurationMS   int
	ReceivedAt   time.Time
	ExpiresAt    time.Time
	LinkExpired  bool
}

// VoicemailPlaybackURL is a short-lived opaque platform playback URL
// minted for one voicemail message (design D5).
type VoicemailPlaybackURL struct {
	URL       string
	ExpiresAt time.Time
}

// ListVoicemailsQuery lists messages in one mailbox, optionally filtered by
// folder ("new" or "saved"), ordered newest first.
type ListVoicemailsQuery struct {
	TenantID  shareddomain.TenantID
	MailboxID uuid.UUID
	Folder    domain.MessageFolder
	Page      Page
}

// VoicemailMessageQueryStore persists slice-4 voicemail message reads,
// folder updates, deletions, greeting deletions, and storage-key ownership
// checks inside the caller's tenant transaction.
type VoicemailMessageQueryStore interface {
	ListMessages(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, folder domain.MessageFolder, page Page) ([]VoicemailMessageRecord, error)
	GetMessage(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (VoicemailMessageRecord, error)
	GetMessageForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (VoicemailMessageRecord, error)
	UpdateMessageFolder(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID, folder domain.MessageFolder) error
	DeleteMessageByID(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (bool, error)
	CountByMailbox(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID) (newCount, savedCount int, err error)
	HasStorageKey(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, storageKey, storeRef string) (bool, error)
	DeleteGreeting(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, kind string) (bool, error)
	ReplaceGreeting(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, kind, storageKey, storeRef string, durationMS int, at time.Time) error
}

// VoicemailURLSigner mints short-lived platform playback URLs for one
// recording object. Satisfied by recordingstore.RecordingStore.
type VoicemailURLSigner interface {
	SignedURL(ctx context.Context, tenant shareddomain.TenantID, ref recordingstore.StoreRef, key recordingstore.Key, ttl time.Duration) (string, time.Time, error)
}

// VoicemailMWISetter publishes updated mailbox counts outside the database
// transaction after any count-changing commit (design D8).
type VoicemailMWISetter interface {
	SetMailboxCounts(ctx context.Context, mailboxName string, newCount, savedCount int) error
}

// VoicemailMessageService is the slice-4 application surface for listing,
// reading, playing, marking, deleting voicemail messages, and deleting
// recorded mailbox greetings (design D5, D9, D10; task 4.2).
type VoicemailMessageService interface {
	ListVoicemails(ctx context.Context, q ListVoicemailsQuery) ([]VoicemailMessageView, error)
	GetVoicemail(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) (VoicemailMessageView, error)
	GetVoicemailPlaybackURL(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID, reason string) (VoicemailPlaybackURL, error)
	MarkVoicemail(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID, folder domain.MessageFolder) (VoicemailMessageView, error)
	DeleteVoicemail(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) error
	DeleteMailboxGreeting(ctx context.Context, tenantID shareddomain.TenantID, mailboxID uuid.UUID, kind string) error
}
