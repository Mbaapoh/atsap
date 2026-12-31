package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// VoicemailMWIStore implements ports.VoicemailMWIStore against
// voicemail_messages and voicemail_mailboxes (pbx-voicemail task 4.3,
// design D8).
type VoicemailMWIStore struct{}

var _ ports.VoicemailMWIStore = (*VoicemailMWIStore)(nil)

// NewVoicemailMWIStore returns a VoicemailMWIStore.
func NewVoicemailMWIStore() *VoicemailMWIStore { return &VoicemailMWIStore{} }

// CountByMailbox returns the new and saved message counts for mailboxID
// inside the caller's tenant transaction.
func (s *VoicemailMWIStore) CountByMailbox(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID) (int, int, error) {
	var newCount, savedCount int
	err := tx.QueryRow(ctx, `
		SELECT
			COALESCE(COUNT(*) FILTER (WHERE folder = 'new'), 0),
			COALESCE(COUNT(*) FILTER (WHERE folder = 'saved'), 0)
		FROM voicemail_messages
		WHERE tenant_id = $1 AND mailbox_id = $2`,
		tenantID.String(), mailboxID).Scan(&newCount, &savedCount)
	if err != nil {
		return 0, 0, fmt.Errorf("count mailbox messages for mwi: %w", err)
	}
	return newCount, savedCount, nil
}

// TouchMailboxUpdatedAt bumps voicemail_mailboxes.updated_at inside a
// count-changing transaction so a missed MWI publish is detected by
// voicemail_mwi_changed (updated_at > last_mwi_at).
func (s *VoicemailMWIStore) TouchMailboxUpdatedAt(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `
		UPDATE voicemail_mailboxes
		SET updated_at = GREATEST(updated_at, $3)
		WHERE tenant_id = $1 AND id = $2`,
		tenantID.String(), mailboxID, at)
	if err != nil {
		return fmt.Errorf("touch mailbox updated_at: %w", err)
	}
	return nil
}

// RecordMailboxMWI records the timestamp of the last successful MWI
// publish without advancing updated_at.
func (s *VoicemailMWIStore) RecordMailboxMWI(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `
		UPDATE voicemail_mailboxes
		SET last_mwi_at = $3
		WHERE tenant_id = $1 AND id = $2`,
		tenantID.String(), mailboxID, at)
	if err != nil {
		return fmt.Errorf("record mailbox last_mwi_at: %w", err)
	}
	return nil
}

// VoicemailMWIScanner implements ports.VoicemailMWIScanner over the D-101
// function voicemail_mwi_changed (migration 0045).
type VoicemailMWIScanner struct {
	pool *corepostgres.Pool
}

var _ ports.VoicemailMWIScanner = (*VoicemailMWIScanner)(nil)

// NewVoicemailMWIScanner returns a scanner using pool.
func NewVoicemailMWIScanner(pool *corepostgres.Pool) *VoicemailMWIScanner {
	return &VoicemailMWIScanner{pool: pool}
}

// ChangedMailboxes returns every mailbox needing an MWI publish since
// since (ids only, D-101).
func (s *VoicemailMWIScanner) ChangedMailboxes(ctx context.Context, since time.Time) ([]ports.VoicemailMWIRef, error) {
	refs, err := VoicemailMWIChanged(ctx, s.pool, since)
	if err != nil {
		return nil, err
	}
	out := make([]ports.VoicemailMWIRef, len(refs))
	for i, r := range refs {
		out[i] = ports.VoicemailMWIRef{TenantID: r.TenantID, MailboxID: r.ID}
	}
	return out, nil
}
