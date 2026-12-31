package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/handoff"
	shareddomain "atsap-api/internal/shared/domain"
)

// PGJournal bridges recordingstore/postgres and recordingstore/handoff,
// implementing both handoff.Journal and handoff.RecordingRecoveryStore
// against PostgreSQL under tenant RLS (pbx-voicemail design D12, task 3.6).
type PGJournal struct {
	pool *corepostgres.Pool
	hs   *HandoffStore
	now  func() time.Time
}

var (
	_ handoff.Journal                = (*PGJournal)(nil)
	_ handoff.RecordingRecoveryStore = (*PGJournal)(nil)
)

// NewPGJournal returns a PGJournal using pool and hs.
func NewPGJournal(pool *corepostgres.Pool, hs *HandoffStore, now func() time.Time) *PGJournal {
	if hs == nil {
		hs = NewHandoffStore()
	}
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &PGJournal{pool: pool, hs: hs, now: now}
}

// Due returns up to limit hand-off rows ready for processing via the D-101
// function recording_handoffs_due.
func (j *PGJournal) Due(ctx context.Context, limit int) ([]handoff.DueRef, error) {
	refs, err := DueHandoffs(ctx, j.pool, limit)
	if err != nil {
		return nil, err
	}
	out := make([]handoff.DueRef, len(refs))
	for i, r := range refs {
		out[i] = handoff.DueRef{TenantID: r.TenantID, ID: r.ID}
	}
	return out, nil
}

// ProcessRow claims ref with FOR UPDATE SKIP LOCKED inside ref.TenantID's RLS
// transaction and invokes fn.
func (j *PGJournal) ProcessRow(ctx context.Context, ref handoff.DueRef, fn func(ctx context.Context, row handoff.Row, ops handoff.RowOps) error) (bool, error) {
	claimed := false
	err := j.pool.WithTenant(ctx, ref.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		row, ok, err := lockHandoffSkipLocked(ctx, tx, ref.TenantID, ref.ID)
		if err != nil || !ok {
			return err
		}
		claimed = true
		return fn(ctx, row, &pgJournalRowOps{tx: tx, hs: j.hs, tenant: ref.TenantID, id: ref.ID, now: j.now})
	})
	return claimed, err
}

// StaleRecordings scans every tenant under its RLS for recording-state
// hand-offs of purpose created at or before createdBefore (zero means all,
// for startup recovery after FL-04 ends live calls).
func (j *PGJournal) StaleRecordings(ctx context.Context, purpose string, createdBefore time.Time) ([]handoff.DueRef, error) {
	rows, err := j.pool.Unwrap().Query(ctx, `SELECT id FROM tenants ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list tenants for handoff recovery: %w", err)
	}
	var tenants []shareddomain.TenantID
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan tenant for handoff recovery: %w", err)
		}
		tid, err := shareddomain.ParseTenantID(raw)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("parse tenant id for handoff recovery: %w", err)
		}
		tenants = append(tenants, tid)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("list tenants for handoff recovery: %w", err)
	}
	rows.Close()

	var before *time.Time
	if !createdBefore.IsZero() {
		t := createdBefore.UTC()
		before = &t
	}
	var out []handoff.DueRef
	for _, tid := range tenants {
		if err := j.pool.WithTenant(ctx, tid, func(ctx context.Context, tx pgx.Tx) error {
			r, err := tx.Query(ctx, `
				SELECT id
				FROM recording_handoffs
				WHERE tenant_id = $1
				  AND purpose = $2
				  AND state = 'recording'
				  AND ($3::timestamptz IS NULL OR created_at <= $3)
				ORDER BY created_at, id`,
				tid.String(), purpose, before)
			if err != nil {
				return fmt.Errorf("list stale recording handoffs: %w", err)
			}
			defer r.Close()
			for r.Next() {
				var id uuid.UUID
				if err := r.Scan(&id); err != nil {
					return fmt.Errorf("scan stale recording handoff: %w", err)
				}
				out = append(out, handoff.DueRef{TenantID: tid, ID: id})
			}
			return r.Err()
		}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// RecoverRow locks one recording hand-off row with FOR UPDATE SKIP LOCKED
// inside its tenant's RLS transaction and passes RecoveryOps to fn.
func (j *PGJournal) RecoverRow(ctx context.Context, ref handoff.DueRef, fn func(ctx context.Context, row handoff.Row, ops handoff.RecoveryOps) error) (bool, error) {
	claimed := false
	err := j.pool.WithTenant(ctx, ref.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		row, ok, err := lockHandoffSkipLocked(ctx, tx, ref.TenantID, ref.ID)
		if err != nil || !ok {
			return err
		}
		claimed = true
		return fn(ctx, row, &pgJournalRecoveryOps{tx: tx, hs: j.hs, tenant: ref.TenantID, id: ref.ID, now: j.now})
	})
	return claimed, err
}

func lockHandoffSkipLocked(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, id uuid.UUID) (handoff.Row, bool, error) {
	var (
		row       handoff.Row
		rawTenant string
		rawRef    string
	)
	err := tx.QueryRow(ctx, `
		SELECT tenant_id, id, purpose, spool_name, storage_key, store_ref, meta,
			state, duration_ms, attempts, next_attempt_at, created_at, updated_at
		FROM recording_handoffs
		WHERE tenant_id = $1 AND id = $2
		FOR UPDATE SKIP LOCKED`,
		tenant.String(), id).Scan(
		&rawTenant, &row.ID, &row.Purpose, &row.SpoolName, &row.StorageKey, &rawRef, &row.Meta,
		&row.State, &row.DurationMS, &row.Attempts, &row.NextAttemptAt, &row.CreatedAt, &row.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return handoff.Row{}, false, nil
	}
	if err != nil {
		return handoff.Row{}, false, fmt.Errorf("lock handoff row: %w", err)
	}
	row.TenantID = tenant
	row.StoreRef = recordingstore.StoreRef(rawRef)
	return row, true, nil
}

type pgJournalRowOps struct {
	tx     pgx.Tx
	hs     *HandoffStore
	tenant shareddomain.TenantID
	id     uuid.UUID
	now    func() time.Time
}

func (o *pgJournalRowOps) MarkUploaded(ctx context.Context, ref recordingstore.StoreRef) error {
	tag, err := o.tx.Exec(ctx, `
		UPDATE recording_handoffs
		SET state = 'uploaded', store_ref = $3, last_error = '', updated_at = $4
		WHERE tenant_id = $1 AND id = $2`,
		o.tenant.String(), o.id, ref.String(), o.now())
	if err != nil {
		return fmt.Errorf("mark handoff uploaded: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return recordingstore.ErrNotFound
	}
	return nil
}

func (o *pgJournalRowOps) MarkCommitted(ctx context.Context) error {
	return o.hs.MarkCommitted(ctx, o.tx, o.tenant, o.id, o.now())
}

func (o *pgJournalRowOps) MarkRetry(ctx context.Context, nextAttemptAt, _ time.Time, lastErr string) error {
	return o.hs.MarkRetry(ctx, o.tx, o.tenant, o.id, lastErr, nextAttemptAt, o.now())
}

func (o *pgJournalRowOps) MarkAlerted(context.Context, time.Time) error { return nil }

func (o *pgJournalRowOps) DeleteRow(ctx context.Context) error {
	_, err := o.tx.Exec(ctx, `DELETE FROM recording_handoffs WHERE tenant_id = $1 AND id = $2`,
		o.tenant.String(), o.id)
	return err
}

type pgJournalRecoveryOps struct {
	tx     pgx.Tx
	hs     *HandoffStore
	tenant shareddomain.TenantID
	id     uuid.UUID
	now    func() time.Time
}

func (o *pgJournalRecoveryOps) MarkFinished(ctx context.Context, durationMS int) error {
	return o.hs.MarkFinished(ctx, o.tx, o.tenant, o.id, durationMS, o.now())
}

func (o *pgJournalRecoveryOps) DeleteRow(ctx context.Context) error {
	_, err := o.tx.Exec(ctx, `DELETE FROM recording_handoffs WHERE tenant_id = $1 AND id = $2`,
		o.tenant.String(), o.id)
	return err
}
