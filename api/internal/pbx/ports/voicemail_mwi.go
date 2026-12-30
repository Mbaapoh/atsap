package ports

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	shareddomain "atsap-api/internal/shared/domain"
)

// MailboxPublisher pushes message-waiting indicator counts to the media
// engine outside any database transaction (LLD-03 §3.5.1, pbx-voicemail
// design D8). Satisfied by telephony/acl.MailboxPublisher.
type MailboxPublisher interface {
	Set(ctx context.Context, name string, newMessages, oldMessages int) error
	Delete(ctx context.Context, name string) error
}

// VoicemailMWIRef identifies one mailbox returned by the D-101 scan
// function voicemail_mwi_changed (migration 0045).
type VoicemailMWIRef struct {
	TenantID  shareddomain.TenantID
	MailboxID uuid.UUID
}

// VoicemailMWIScanner lists mailboxes that need an MWI publish across
// tenants via the D-101 function voicemail_mwi_changed (design D8).
type VoicemailMWIScanner interface {
	ChangedMailboxes(ctx context.Context, since time.Time) ([]VoicemailMWIRef, error)
}

// VoicemailMWIStore reads message counts and updates the mailbox's MWI
// bookkeeping timestamps inside a caller-owned tenant transaction.
type VoicemailMWIStore interface {
	CountByMailbox(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID) (newCount, savedCount int, err error)
	TouchMailboxUpdatedAt(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, at time.Time) error
	RecordMailboxMWI(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, at time.Time) error
}
