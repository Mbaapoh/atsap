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
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// Message folder values matching voicemail_messages.folder (migration 0045).
const (
	VoicemailFolderNew   = "new"
	VoicemailFolderSaved = "saved"
)

// Deposit refusals returned by VoicemailMessageStore.Deposit.
var (
	ErrVoicemailMailboxFull = errors.New("voicemail mailbox is full")
	ErrVoicemailTooShort    = errors.New("voicemail message is shorter than minimum duration")
)

// VoicemailMessage is one row of voicemail_messages (migration 0045).
type VoicemailMessage = ports.VoicemailMessage

// VoicemailScanRef identifies one tenant-scoped row returned by the D-101
// voicemail scan functions.
type VoicemailScanRef = ports.VoicemailScanRef

// VoicemailMessageStore persists voicemail_messages and implements the
// voicemail KeyOwner check over messages, greetings, and the purge queue
// (pbx-voicemail task 3.2, design D2, D7, D11, D12).
type VoicemailMessageStore struct{}

var (
	_ ports.VoicemailNoticeStore    = (*VoicemailMessageStore)(nil)
	_ ports.VoicemailRetentionStore = (*VoicemailMessageStore)(nil)
)

// NewVoicemailMessageStore returns a VoicemailMessageStore.
func NewVoicemailMessageStore() *VoicemailMessageStore { return &VoicemailMessageStore{} }

// Deposit inserts msg in the caller's tenant transaction under a mailbox
// FOR UPDATE lock, enforcing max_messages and the 2 s minimum. Idempotent
// on (tenant_id, storage_key): replaying the same storage key returns the
// existing row with created=false.
func (s *VoicemailMessageStore) Deposit(ctx context.Context, tx pgx.Tx, msg VoicemailMessage) (VoicemailMessage, bool, error) {
	if !domain.IsDepositLongEnough(msg.DurationMS) {
		return VoicemailMessage{}, false, ErrVoicemailTooShort
	}

	existing, found, err := s.getByStorageKey(ctx, tx, msg.TenantID, msg.StorageKey)
	if err != nil {
		return VoicemailMessage{}, false, err
	}
	if found {
		return existing, false, nil
	}

	var maxMessages int
	err = tx.QueryRow(ctx, `
		SELECT max_messages FROM voicemail_mailboxes
		WHERE tenant_id = $1 AND id = $2
		FOR UPDATE`,
		msg.TenantID.String(), msg.MailboxID).Scan(&maxMessages)
	if errors.Is(err, pgx.ErrNoRows) {
		return VoicemailMessage{}, false, ports.ErrNotFound
	}
	if err != nil {
		return VoicemailMessage{}, false, fmt.Errorf("lock mailbox for deposit: %w", err)
	}

	var count int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM voicemail_messages
		WHERE tenant_id = $1 AND mailbox_id = $2`,
		msg.TenantID.String(), msg.MailboxID).Scan(&count); err != nil {
		return VoicemailMessage{}, false, fmt.Errorf("count mailbox messages: %w", err)
	}
	if count >= maxMessages {
		return VoicemailMessage{}, false, ErrVoicemailMailboxFull
	}

	if msg.Folder == "" {
		msg.Folder = VoicemailFolderNew
	}
	if msg.ReceivedAt.IsZero() {
		msg.ReceivedAt = time.Now().UTC()
	}
	if msg.NextNotifyAt.IsZero() {
		msg.NextNotifyAt = msg.ReceivedAt
	}

	tag, err := tx.Exec(ctx, `
		INSERT INTO voicemail_messages
			(id, tenant_id, mailbox_id, folder, caller_number, caller_name,
			 duration_ms, storage_key, store_ref, received_at, expires_at, next_notify_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (tenant_id, storage_key) DO NOTHING`,
		msg.ID, msg.TenantID.String(), msg.MailboxID, msg.Folder, msg.CallerNumber, msg.CallerName,
		msg.DurationMS, msg.StorageKey, msg.StoreRef, msg.ReceivedAt, msg.ExpiresAt, msg.NextNotifyAt)
	if err != nil {
		return VoicemailMessage{}, false, fmt.Errorf("insert voicemail message: %w", err)
	}
	if tag.RowsAffected() == 0 {
		existing, _, err := s.getByStorageKey(ctx, tx, msg.TenantID, msg.StorageKey)
		if err != nil {
			return VoicemailMessage{}, false, err
		}
		return existing, false, nil
	}
	return msg, true, nil
}

func (s *VoicemailMessageStore) getByStorageKey(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, storageKey string) (VoicemailMessage, bool, error) {
	var (
		m         VoicemailMessage
		rawTenant string
	)
	err := tx.QueryRow(ctx, `
		SELECT id, tenant_id, mailbox_id, folder, caller_number, caller_name,
			duration_ms, storage_key, store_ref, received_at, expires_at,
			notified_at, notify_failed, notify_attempts, next_notify_at
		FROM voicemail_messages
		WHERE tenant_id = $1 AND storage_key = $2`,
		tenantID.String(), storageKey).Scan(
		&m.ID, &rawTenant, &m.MailboxID, &m.Folder, &m.CallerNumber, &m.CallerName,
		&m.DurationMS, &m.StorageKey, &m.StoreRef, &m.ReceivedAt, &m.ExpiresAt,
		&m.NotifiedAt, &m.NotifyFailed, &m.NotifyAttempts, &m.NextNotifyAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return VoicemailMessage{}, false, nil
	}
	if err != nil {
		return VoicemailMessage{}, false, fmt.Errorf("read voicemail message by storage key: %w", err)
	}
	m.TenantID = tenantID
	return m, true, nil
}

// CountByMailbox returns the new and saved message counts for mailboxID.
func (s *VoicemailMessageStore) CountByMailbox(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID) (int, int, error) {
	var newCount, savedCount int
	err := tx.QueryRow(ctx, `
		SELECT
			COALESCE(COUNT(*) FILTER (WHERE folder = 'new'), 0),
			COALESCE(COUNT(*) FILTER (WHERE folder = 'saved'), 0)
		FROM voicemail_messages
		WHERE tenant_id = $1 AND mailbox_id = $2`,
		tenantID.String(), mailboxID).Scan(&newCount, &savedCount)
	if err != nil {
		return 0, 0, fmt.Errorf("count voicemail messages by folder: %w", err)
	}
	return newCount, savedCount, nil
}

// OwnedKeys implements recordingstore.KeyOwner for the voicemail namespace
// under tenant's RLS: a key is owned if referenced by voicemail_messages,
// voicemail_greetings, or voicemail_purge_queue.
func (s *VoicemailMessageStore) OwnedKeys(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, keys []string) (map[string]bool, error) {
	owned := make(map[string]bool)
	if len(keys) == 0 {
		return owned, nil
	}
	rows, err := tx.Query(ctx, `
		SELECT storage_key FROM voicemail_messages WHERE tenant_id = $1 AND storage_key = ANY($2)
		UNION
		SELECT storage_key FROM voicemail_greetings WHERE tenant_id = $1 AND storage_key = ANY($2)
		UNION
		SELECT storage_key FROM voicemail_purge_queue WHERE tenant_id = $1 AND storage_key = ANY($2)`,
		tenant.String(), keys)
	if err != nil {
		return nil, fmt.Errorf("query owned voicemail keys: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, fmt.Errorf("scan owned voicemail key: %w", err)
		}
		owned[k] = true
	}
	return owned, rows.Err()
}

// LockMessageForNotify locks one voicemail_messages row with
// FOR UPDATE SKIP LOCKED inside the caller's tenant transaction.
func (s *VoicemailMessageStore) LockMessageForNotify(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ports.VoicemailMessage, bool, error) {
	var (
		m         ports.VoicemailMessage
		rawTenant string
	)
	err := tx.QueryRow(ctx, `
		SELECT id, tenant_id, mailbox_id, folder, caller_number, caller_name,
			duration_ms, storage_key, store_ref, received_at, expires_at,
			notified_at, notify_failed, notify_attempts, next_notify_at
		FROM voicemail_messages
		WHERE tenant_id = $1 AND id = $2
		FOR UPDATE SKIP LOCKED`,
		tenantID.String(), id).Scan(
		&m.ID, &rawTenant, &m.MailboxID, &m.Folder, &m.CallerNumber, &m.CallerName,
		&m.DurationMS, &m.StorageKey, &m.StoreRef, &m.ReceivedAt, &m.ExpiresAt,
		&m.NotifiedAt, &m.NotifyFailed, &m.NotifyAttempts, &m.NextNotifyAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.VoicemailMessage{}, false, nil
	}
	if err != nil {
		return ports.VoicemailMessage{}, false, fmt.Errorf("lock voicemail message for notify: %w", err)
	}
	m.TenantID = tenantID
	return m, true, nil
}

// MarkNotified records the timestamp when a message's email notice was sent.
func (s *VoicemailMessageStore) MarkNotified(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `
		UPDATE voicemail_messages
		SET notified_at = $3
		WHERE tenant_id = $1 AND id = $2`,
		tenantID.String(), id, at.UTC())
	if err != nil {
		return fmt.Errorf("mark voicemail notified: %w", err)
	}
	return nil
}

// RecordNotifyRetry increments notify_attempts and schedules next_notify_at.
func (s *VoicemailMessageStore) RecordNotifyRetry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID, attempts int, nextAt time.Time) error {
	_, err := tx.Exec(ctx, `
		UPDATE voicemail_messages
		SET notify_attempts = $3, next_notify_at = $4
		WHERE tenant_id = $1 AND id = $2`,
		tenantID.String(), id, attempts, nextAt.UTC())
	if err != nil {
		return fmt.Errorf("record voicemail notify retry: %w", err)
	}
	return nil
}

// MarkNotifyFailed marks a message's notice permanently failed after retries
// are exhausted or when no recipient exists.
func (s *VoicemailMessageStore) MarkNotifyFailed(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID, attempts int) error {
	_, err := tx.Exec(ctx, `
		UPDATE voicemail_messages
		SET notify_failed = TRUE, notify_attempts = $3
		WHERE tenant_id = $1 AND id = $2`,
		tenantID.String(), id, attempts)
	if err != nil {
		return fmt.Errorf("mark voicemail notify failed: %w", err)
	}
	return nil
}

// ClaimMailboxFullNotice atomically updates full_notified_on to tenantDate
// (YYYY-MM-DD) if not already set to that date (LLD-03 §3.4 item 2, D7).
func (s *VoicemailMessageStore) ClaimMailboxFullNotice(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID, tenantDate string) (bool, error) {
	var claimed uuid.UUID
	err := tx.QueryRow(ctx, `
		UPDATE voicemail_mailboxes
		SET full_notified_on = $3::date
		WHERE tenant_id = $1 AND id = $2
		  AND full_notified_on IS DISTINCT FROM $3::date
		RETURNING id`,
		tenantID.String(), mailboxID, tenantDate).Scan(&claimed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim mailbox full notice: %w", err)
	}
	return true, nil
}

// LockMessageForExpiry locks one voicemail_messages row with
// FOR UPDATE SKIP LOCKED for retention expiry.
func (s *VoicemailMessageStore) LockMessageForExpiry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ports.VoicemailMessage, bool, error) {
	return s.LockMessageForNotify(ctx, tx, tenantID, id)
}

// DeleteMessage removes one voicemail_messages row under the caller's
// tenant transaction. Migration 0045's AFTER DELETE trigger enqueues its
// storage_key and store_ref in voicemail_purge_queue automatically.
func (s *VoicemailMessageStore) DeleteMessage(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `
		DELETE FROM voicemail_messages
		WHERE tenant_id = $1 AND id = $2`,
		tenantID.String(), id)
	if err != nil {
		return false, fmt.Errorf("delete voicemail message: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// LockPurgeItem locks one voicemail_purge_queue row with
// FOR UPDATE SKIP LOCKED inside the caller's tenant transaction.
func (s *VoicemailMessageStore) LockPurgeItem(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ports.VoicemailPurgeItem, bool, error) {
	var (
		item      ports.VoicemailPurgeItem
		rawTenant string
	)
	err := tx.QueryRow(ctx, `
		SELECT id, tenant_id, storage_key, store_ref, reason, enqueued_at
		FROM voicemail_purge_queue
		WHERE tenant_id = $1 AND id = $2
		FOR UPDATE SKIP LOCKED`,
		tenantID.String(), id).Scan(
		&item.ID, &rawTenant, &item.StorageKey, &item.StoreRef, &item.Reason, &item.EnqueuedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.VoicemailPurgeItem{}, false, nil
	}
	if err != nil {
		return ports.VoicemailPurgeItem{}, false, fmt.Errorf("lock voicemail purge item: %w", err)
	}
	item.TenantID = tenantID
	return item, true, nil
}

// DeletePurgeItem removes one processed voicemail_purge_queue row.
func (s *VoicemailMessageStore) DeletePurgeItem(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		DELETE FROM voicemail_purge_queue
		WHERE tenant_id = $1 AND id = $2`,
		tenantID.String(), id)
	if err != nil {
		return fmt.Errorf("delete voicemail purge item: %w", err)
	}
	return nil
}

// VoicemailScanStore wraps the pool to expose the D-101 cross-tenant
// voicemail scan functions behind pbx/ports interfaces.
type VoicemailScanStore struct {
	pool *corepostgres.Pool
}

// NewVoicemailScanStore returns a VoicemailScanStore backed by pool.
func NewVoicemailScanStore(pool *corepostgres.Pool) *VoicemailScanStore {
	return &VoicemailScanStore{pool: pool}
}

var (
	_ ports.VoicemailNoticeScanner    = (*VoicemailScanStore)(nil)
	_ ports.VoicemailRetentionScanner = (*VoicemailScanStore)(nil)
)

// DueNotices calls the D-101 function voicemail_due_notices.
func (s *VoicemailScanStore) DueNotices(ctx context.Context, limit int) ([]ports.VoicemailScanRef, error) {
	return VoicemailDueNotices(ctx, s.pool, limit)
}

// ExpiredMessages calls the D-101 function voicemail_expired.
func (s *VoicemailScanStore) ExpiredMessages(ctx context.Context, limit int) ([]ports.VoicemailScanRef, error) {
	return VoicemailExpired(ctx, s.pool, limit)
}

// PurgeDue calls the D-101 function voicemail_purge_due.
func (s *VoicemailScanStore) PurgeDue(ctx context.Context, limit int) ([]ports.VoicemailScanRef, error) {
	return VoicemailPurgeDue(ctx, s.pool, limit)
}

// VoicemailDueNotices calls the D-101 function voicemail_due_notices.
func VoicemailDueNotices(ctx context.Context, pool *corepostgres.Pool, limit int) ([]VoicemailScanRef, error) {
	return queryVoicemailScan(ctx, pool, `SELECT tenant_id, id FROM voicemail_due_notices($1)`, limit)
}

// VoicemailExpired calls the D-101 function voicemail_expired.
func VoicemailExpired(ctx context.Context, pool *corepostgres.Pool, limit int) ([]VoicemailScanRef, error) {
	return queryVoicemailScan(ctx, pool, `SELECT tenant_id, id FROM voicemail_expired($1)`, limit)
}

// VoicemailPurgeDue calls the D-101 function voicemail_purge_due.
func VoicemailPurgeDue(ctx context.Context, pool *corepostgres.Pool, limit int) ([]VoicemailScanRef, error) {
	return queryVoicemailScan(ctx, pool, `SELECT tenant_id, id FROM voicemail_purge_due($1)`, limit)
}

// VoicemailMWIChanged calls the D-101 function voicemail_mwi_changed.
func VoicemailMWIChanged(ctx context.Context, pool *corepostgres.Pool, since time.Time) ([]VoicemailScanRef, error) {
	rows, err := pool.Unwrap().Query(ctx, `SELECT tenant_id, mailbox_id FROM voicemail_mwi_changed($1)`, since)
	if err != nil {
		return nil, fmt.Errorf("query voicemail_mwi_changed: %w", err)
	}
	defer rows.Close()
	return scanVoicemailRefs(rows)
}

func queryVoicemailScan(ctx context.Context, pool *corepostgres.Pool, query string, limit int) ([]VoicemailScanRef, error) {
	rows, err := pool.Unwrap().Query(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("query voicemail scan: %w", err)
	}
	defer rows.Close()
	return scanVoicemailRefs(rows)
}

func scanVoicemailRefs(rows pgx.Rows) ([]VoicemailScanRef, error) {
	var out []VoicemailScanRef
	for rows.Next() {
		var (
			rawTenant string
			id        uuid.UUID
		)
		if err := rows.Scan(&rawTenant, &id); err != nil {
			return nil, fmt.Errorf("scan voicemail ref: %w", err)
		}
		tid, err := shareddomain.ParseTenantID(rawTenant)
		if err != nil {
			return nil, fmt.Errorf("parse voicemail tenant id: %w", err)
		}
		out = append(out, VoicemailScanRef{TenantID: tid, ID: id})
	}
	return out, rows.Err()
}
