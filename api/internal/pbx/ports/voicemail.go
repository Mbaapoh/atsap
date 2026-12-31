package ports

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	shareddomain "atsap-api/internal/shared/domain"
)

// Mailboxes, phone PINs and the tenant's voicemail settings
// (pbx-voicemail design D2, D9, D10; tasks 1.2-1.4).

// The voicemail lookups that are answered as not found, with the
// console's texts (1.0c contract). Another tenant's mailbox or extension
// is answered exactly as a missing one (INV-10).
// Both wrap ErrNotFound.
var (
	ErrMailboxNotFound error = voicemailNotFound("Mailbox not found")
	ErrNoSuchExtension error = voicemailNotFound("No such extension")
)

type voicemailNotFound string

func (e voicemailNotFound) Error() string { return string(e) }
func (voicemailNotFound) Unwrap() error   { return ErrNotFound }

// MailboxRecord is a stored mailbox with what its view needs: the
// greetings recorded, whether the extension has a PIN and its failure
// window, and the extension's owner (zero when unassigned). It never
// carries the PIN hash.
type MailboxRecord struct {
	Mailbox   domain.Mailbox
	Greetings domain.MailboxGreetings
	PinSet    bool
	PinLock   domain.PinLock
	Owner     shareddomain.PrincipalID
	// NewCount and SavedCount are the folders' messages; zero until the
	// message store exists (task 3.2).
	NewCount   int
	SavedCount int
}

// MailboxFilter narrows a listing: Owner, when set, keeps the mailboxes of
// the extensions that member owns.
type MailboxFilter struct {
	Owner *shareddomain.PrincipalID
	Page  Page
}

// MailboxStore persists mailboxes inside the caller's tenant transaction.
// A mailbox invisible under RLS is ErrNotFound.
type MailboxStore interface {
	// InsertMailbox creates the extension's mailbox (CreateExtension's
	// transaction, design D2). Another tenant's extension is ErrNotFound.
	InsertMailbox(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mb domain.Mailbox) error
	// FollowExtension keeps the extension's mailbox number and name in step
	// with ext (UpdateExtension's transaction).
	FollowExtension(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ext domain.Extension) error
	GetMailbox(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (MailboxRecord, error)
	// GetMailboxForUpdate reads like GetMailbox and locks the mailbox row
	// until tx ends.
	GetMailboxForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (MailboxRecord, error)
	// GetMailboxForKeyShare locks the mailbox FOR KEY SHARE until tx ends so
	// a concurrent DeleteExtension waits for a flow or queue save to commit
	// (pbx-voicemail design D3).
	GetMailboxForKeyShare(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (MailboxRecord, error)
	GetMailboxByExtension(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ext shareddomain.ExtensionID) (MailboxRecord, error)
	// GetMailboxByNumber reads a mailbox by its extension number (*98 / voicemail_main).
	GetMailboxByNumber(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, number string) (MailboxRecord, error)
	// GetMailboxGreetings returns the stored greeting keys and their store
	// refs (keyed by storage_key) for deposit playback (design D6).
	GetMailboxGreetings(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (domain.MailboxGreetingRefs, map[string]string, error)
	// ListMailboxes returns a page ordered by number.
	ListMailboxes(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, f MailboxFilter) ([]MailboxRecord, error)
	UpdateMailboxConfig(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID, cfg domain.MailboxConfig, at time.Time) error
}

// VoicemailSettingsStore persists the tenant's voicemail policy; absent
// means the defaults.
type VoicemailSettingsStore interface {
	GetVoicemailSettings(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) (domain.VoicemailSettings, error)
	PutVoicemailSettings(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, s domain.VoicemailSettings) error
}

// PhonePin is an extension's stored PIN: the Argon2id hash and its failure
// window. The hash never leaves the application layer.
type PhonePin struct {
	Hash      string
	Lock      domain.PinLock
	ChangedAt time.Time
}

// PhonePinStore persists extension PINs (extension_pins).
type PhonePinStore interface {
	// SetPinHash stores hash for the extension and, in the same
	// statement, clears the failure count, the window and any lock, so
	// the new PIN works at once (design D9).
	SetPinHash(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ext shareddomain.ExtensionID, hash string, at time.Time) error
	// GetPin reads the extension's PIN; ErrNotFound when none is set.
	GetPin(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ext shareddomain.ExtensionID) (PhonePin, error)
	// GetPinForUpdate reads the extension's PIN holding a row-level FOR UPDATE
	// lock so concurrent verification attempts on the same extension are
	// serialized within a single transaction (design D9).
	GetPinForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ext shareddomain.ExtensionID) (PhonePin, error)
	// RecordPinFailure atomically updates the extension's PIN failure window
	// and lock state in one conditional UPDATE ... RETURNING (design D9, task 5.3).
	RecordPinFailure(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ext shareddomain.ExtensionID, now time.Time, window, lockDuration time.Duration, maxFailures int) (domain.PinLock, error)
	// ClearPinFailures clears the failure window and lock iff the PIN is not
	// currently locked at now, returning true when accepted and cleared.
	ClearPinFailures(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ext shareddomain.ExtensionID, now time.Time) (bool, error)
}

// MailboxView is a mailbox as a caller sees it: the record and the
// owner's display name, with the PIN reduced to two flags.
type MailboxView struct {
	Mailbox          domain.Mailbox
	Greetings        domain.MailboxGreetings
	PinSet           bool
	PinLocked        bool
	OwnerID          shareddomain.PrincipalID
	OwnerDisplayName string
	NewCount         int
	SavedCount       int
}

// ListMailboxesQuery is a listing request. OwnedOnly narrows a reader's
// list to the caller's own; a member without read_any always gets only
// their own.
type ListMailboxesQuery struct {
	TenantID  shareddomain.TenantID
	Page      Page
	OwnedOnly bool
}

// UpdateMailboxCommand is a partial mailbox update.
type UpdateMailboxCommand struct {
	TenantID  shareddomain.TenantID
	MailboxID uuid.UUID
	Update    domain.MailboxUpdate
}

// SetPhonePinCommand sets an extension's phone PIN. Pin is write-only:
// never logged, audited or returned.
type SetPhonePinCommand struct {
	TenantID    shareddomain.TenantID
	ExtensionID shareddomain.ExtensionID
	Pin         string
}

// MailboxService is the slice-1 voicemail RPCs' application surface
// (design D9, D10). Every method authorizes the caller in ctx.
type MailboxService interface {
	ListMailboxes(ctx context.Context, q ListMailboxesQuery) ([]MailboxView, error)
	GetMailbox(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) (MailboxView, error)
	UpdateMailbox(ctx context.Context, cmd UpdateMailboxCommand) (MailboxView, error)
	SetPhonePin(ctx context.Context, cmd SetPhonePinCommand) (MailboxView, error)
	GetVoicemailSettings(ctx context.Context, tenantID shareddomain.TenantID) (domain.VoicemailSettings, error)
	UpdateVoicemailSettings(ctx context.Context, tenantID shareddomain.TenantID, s domain.VoicemailSettings) (domain.VoicemailSettings, error)
}
