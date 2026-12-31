package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

var _ ports.VoicemailMessageQueryStore = (*VoicemailMessageStore)(nil)

// ListMessages returns a page of voicemail_messages for mailboxID ordered
// newest first, optionally filtered by folder.
func (s *VoicemailMessageStore) ListMessages(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, folder domain.MessageFolder, page ports.Page) ([]ports.VoicemailMessageRecord, error) {
	limit := page.Limit
	if limit <= 0 {
		limit = 50
	}
	var folderParam *string
	if folder != "" {
		f := string(folder)
		folderParam = &f
	}
	rows, err := tx.Query(ctx, `
		SELECT id, tenant_id, mailbox_id, folder, caller_number, caller_name,
			duration_ms, storage_key, store_ref, received_at, expires_at
		FROM voicemail_messages
		WHERE tenant_id = $1 AND mailbox_id = $2
		  AND ($3::varchar IS NULL OR folder = $3::varchar)
		ORDER BY received_at DESC, id DESC
		LIMIT $4 OFFSET $5`,
		tenantID.String(), mailboxID, folderParam, limit, page.Offset)
	if err != nil {
		return nil, fmt.Errorf("list voicemail messages: %w", err)
	}
	defer rows.Close()
	var out []ports.VoicemailMessageRecord
	for rows.Next() {
		rec, err := scanVoicemailRecord(rows, tenantID)
		if err != nil {
			return nil, fmt.Errorf("scan voicemail message: %w", err)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// GetMessage reads one voicemail_messages row under the caller's tenant RLS.
func (s *VoicemailMessageStore) GetMessage(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ports.VoicemailMessageRecord, error) {
	rec, err := scanVoicemailRecord(tx.QueryRow(ctx, `
		SELECT id, tenant_id, mailbox_id, folder, caller_number, caller_name,
			duration_ms, storage_key, store_ref, received_at, expires_at
		FROM voicemail_messages
		WHERE tenant_id = $1 AND id = $2`,
		tenantID.String(), id), tenantID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.VoicemailMessageRecord{}, ports.ErrNotFound
	}
	if err != nil {
		return ports.VoicemailMessageRecord{}, fmt.Errorf("get voicemail message: %w", err)
	}
	return rec, nil
}

// GetMessageForUpdate locks and reads one voicemail_messages row.
func (s *VoicemailMessageStore) GetMessageForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ports.VoicemailMessageRecord, error) {
	rec, err := scanVoicemailRecord(tx.QueryRow(ctx, `
		SELECT id, tenant_id, mailbox_id, folder, caller_number, caller_name,
			duration_ms, storage_key, store_ref, received_at, expires_at
		FROM voicemail_messages
		WHERE tenant_id = $1 AND id = $2
		FOR UPDATE`,
		tenantID.String(), id), tenantID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.VoicemailMessageRecord{}, ports.ErrNotFound
	}
	if err != nil {
		return ports.VoicemailMessageRecord{}, fmt.Errorf("lock voicemail message: %w", err)
	}
	return rec, nil
}

// UpdateMessageFolder moves a voicemail message between new and saved.
func (s *VoicemailMessageStore) UpdateMessageFolder(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID, folder domain.MessageFolder) error {
	tag, err := tx.Exec(ctx, `
		UPDATE voicemail_messages
		SET folder = $3
		WHERE tenant_id = $1 AND id = $2`,
		tenantID.String(), id, string(folder))
	if err != nil {
		return fmt.Errorf("update voicemail folder: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// DeleteMessageByID deletes one voicemail_messages row; migration 0045's
// AFTER DELETE trigger automatically queues its audio in voicemail_purge_queue.
func (s *VoicemailMessageStore) DeleteMessageByID(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `
		DELETE FROM voicemail_messages
		WHERE tenant_id = $1 AND id = $2`,
		tenantID.String(), id)
	if err != nil {
		return false, fmt.Errorf("delete voicemail message: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// HasStorageKey reports whether (storageKey, storeRef) belongs to a live
// voicemail message or greeting under the caller's tenant RLS transaction.
func (s *VoicemailMessageStore) HasStorageKey(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, storageKey, storeRef string) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM voicemail_messages WHERE tenant_id = $1 AND storage_key = $2 AND store_ref = $3
			UNION ALL
			SELECT 1 FROM voicemail_greetings WHERE tenant_id = $1 AND storage_key = $2 AND store_ref = $3
		)`,
		tenantID.String(), storageKey, storeRef).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check voicemail storage key: %w", err)
	}
	return exists, nil
}

// DeleteGreeting removes a recorded mailbox greeting of kind; migration
// 0045's AFTER DELETE trigger queues its audio in voicemail_purge_queue.
func (s *VoicemailMessageStore) DeleteGreeting(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, kind string) (bool, error) {
	tag, err := tx.Exec(ctx, `
		DELETE FROM voicemail_greetings
		WHERE tenant_id = $1 AND mailbox_id = $2 AND kind = $3`,
		tenantID.String(), mailboxID, kind)
	if err != nil {
		return false, fmt.Errorf("delete mailbox greeting: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// ReplaceGreeting saves a newly recorded greeting of kind for mailboxID.
// Deleting any existing row first fires migration 0045's AFTER DELETE
// trigger so the replaced greeting's encrypted audio is queued in
// voicemail_purge_queue (pbx-voicemail design D6, task 5.3).
func (s *VoicemailMessageStore) ReplaceGreeting(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, kind, storageKey, storeRef string, durationMS int, at time.Time) error {
	if _, err := tx.Exec(ctx, `
		DELETE FROM voicemail_greetings
		WHERE tenant_id = $1 AND mailbox_id = $2 AND kind = $3`,
		tenantID.String(), mailboxID, kind); err != nil {
		return fmt.Errorf("remove previous mailbox greeting: %w", err)
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO voicemail_greetings (tenant_id, mailbox_id, kind, storage_key, store_ref, duration_ms, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		tenantID.String(), mailboxID, kind, storageKey, storeRef, durationMS, at)
	if isCheckViolation(err) {
		return fmt.Errorf("save mailbox greeting: %w", ports.ErrInvalidInput)
	}
	if isForeignKeyViolation(err) {
		return fmt.Errorf("save mailbox greeting: %w", ports.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("save mailbox greeting: %w", err)
	}
	return nil
}

func scanVoicemailRecord(row pgx.Row, tenantID shareddomain.TenantID) (ports.VoicemailMessageRecord, error) {
	var (
		rec       ports.VoicemailMessageRecord
		rawTenant string
		rawFolder string
	)
	if err := row.Scan(
		&rec.ID, &rawTenant, &rec.MailboxID, &rawFolder, &rec.CallerNumber, &rec.CallerName,
		&rec.DurationMS, &rec.StorageKey, &rec.StoreRef, &rec.ReceivedAt, &rec.ExpiresAt,
	); err != nil {
		return ports.VoicemailMessageRecord{}, err
	}
	rec.TenantID = tenantID
	rec.Folder = domain.MessageFolder(rawFolder)
	return rec, nil
}
