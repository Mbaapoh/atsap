package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

var _ ports.TrialStore = (*Store)(nil)

// TrialCandidates calls trial_tenants_scan (D-101), the only cross-tenant
// read of tenant_trials. The function sets and clears its flag within
// this statement's own transaction.
func (s *Store) TrialCandidates(ctx context.Context, horizon time.Time) ([]ports.TrialCandidate, error) {
	rows, err := s.pool.Unwrap().Query(ctx, `SELECT tenant_id, state FROM trial_tenants_scan($1)`, horizon)
	if err != nil {
		return nil, fmt.Errorf("scan trials: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ports.TrialCandidate, error) {
		var (
			id    uuid.UUID
			state string
		)
		if err := r.Scan(&id, &state); err != nil {
			return ports.TrialCandidate{}, err
		}
		return ports.TrialCandidate{Tenant: shareddomain.TenantID(id), State: domain.TrialState(state)}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan trials: %w", err)
	}
	return out, nil
}

const trialColumns = `tenant_id, admin_user_id, version, state, started_at, ends_at, expired_at, purge_due_at,
	converted_at, max_extensions, max_concurrent_calls, outbound_approved_at, outbound_approved_by,
	reminded_at, expiry_notified_at`

func scanTrial(row pgx.Row) (ports.TrialRecord, error) {
	var (
		r                ports.TrialRecord
		tenant, admin    uuid.UUID
		state            string
		maxExt, maxCalls *int
		approvedBy       *uuid.UUID
	)
	t := &r.TrialLifecycle
	if err := row.Scan(&tenant, &admin, &r.Version, &state, &t.StartedAt, &t.EndsAt, &t.ExpiredAt, &t.PurgeDueAt,
		&t.ConvertedAt, &maxExt, &maxCalls, &t.OutboundApprovedAt, &approvedBy,
		&t.RemindedAt, &t.ExpiryNotifiedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ports.TrialRecord{}, ports.ErrNotFound
		}
		return ports.TrialRecord{}, err
	}
	r.Tenant, r.AdminUserID = shareddomain.TenantID(tenant), domain.UserID(admin)
	t.State = domain.TrialState(state)
	t.MaxExtensions, t.MaxConcurrentCalls = maxExt, maxCalls
	t.OutboundApproved = t.OutboundApprovedAt != nil
	if approvedBy != nil {
		by := domain.UserID(*approvedBy)
		t.OutboundApprovedBy = &by
	}
	return r, nil
}

// GetTrial reads tenant's trial under its own RLS.
func (s *Store) GetTrial(ctx context.Context, tenant shareddomain.TenantID) (ports.TrialRecord, error) {
	var r ports.TrialRecord
	err := s.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		r, err = scanTrial(tx.QueryRow(ctx, `SELECT `+trialColumns+` FROM tenant_trials WHERE tenant_id = $1`, tenant.String()))
		return err
	})
	if err != nil {
		return ports.TrialRecord{}, fmt.Errorf("get trial: %w", err)
	}
	return r, nil
}

// UpdateTrial locks the trial row and writes fn's change, the tenant
// status and the audit entry in one transaction (design D4).
func (s *Store) UpdateTrial(ctx context.Context, tenant shareddomain.TenantID,
	fn func(cur ports.TrialRecord) (*ports.TrialChange, error)) (ports.TrialRecord, error) {
	var out ports.TrialRecord
	err := s.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		cur, err := scanTrial(tx.QueryRow(ctx,
			`SELECT `+trialColumns+` FROM tenant_trials WHERE tenant_id = $1 FOR UPDATE`, tenant.String()))
		if err != nil {
			return err
		}
		change, err := fn(cur)
		if err != nil || change == nil {
			out = cur
			return err
		}
		n := change.Next
		var approvedBy *string
		if n.OutboundApprovedBy != nil {
			v := n.OutboundApprovedBy.String()
			approvedBy = &v
		}
		out, err = scanTrial(tx.QueryRow(ctx, `
			UPDATE tenant_trials SET state = $2, ends_at = $3, expired_at = $4, purge_due_at = $5,
			       converted_at = $6, max_extensions = $7, max_concurrent_calls = $8,
			       outbound_approved_at = $9, outbound_approved_by = $10, reminded_at = $11,
			       expiry_notified_at = $12, version = version + 1
			 WHERE tenant_id = $1
			RETURNING `+trialColumns, tenant.String(), string(n.State), n.EndsAt.UTC(), utcPtr(n.ExpiredAt),
			utcPtr(n.PurgeDueAt), utcPtr(n.ConvertedAt), n.MaxExtensions, n.MaxConcurrentCalls,
			utcPtr(n.OutboundApprovedAt), approvedBy, utcPtr(n.RemindedAt), utcPtr(n.ExpiryNotifiedAt)))
		if err != nil {
			return fmt.Errorf("write trial: %w", err)
		}
		if change.TenantStatus != "" {
			// tenants has no RLS (it is the root of tenancy); this is the
			// same single-column write as SetTenantStatus.
			if _, err := tx.Exec(ctx, `UPDATE tenants SET status = $2, updated_at = NOW() WHERE id = $1`,
				tenant.String(), string(change.TenantStatus)); err != nil {
				return fmt.Errorf("set tenant status: %w", err)
			}
		}
		if change.Audit != nil {
			return s.AppendAuditTx(ctx, tx, *change.Audit)
		}
		return nil
	})
	if err != nil {
		return ports.TrialRecord{}, fmt.Errorf("update trial: %w", err)
	}
	return out, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// EndedTrialMember looks, under the self-only policy, for the person's
// active memberships of tenants that are not active, then reads each
// one's trial under that tenant's RLS.
func (s *Store) EndedTrialMember(ctx context.Context, user domain.UserID) (bool, error) {
	ended := false
	err := s.withUser(ctx, user, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT p.tenant_id FROM principals p JOIN tenants t ON t.id = p.tenant_id
			 WHERE p.user_id = $1 AND p.status = 'ACTIVE' AND t.status <> 'ACTIVE'`, user.String())
		if err != nil {
			return err
		}
		tenants, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range tenants {
			if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, id.String()); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenant_trials
				WHERE tenant_id = $1 AND state IN ('EXPIRED', 'PURGE_DUE'))`, id.String()).Scan(&ended); err != nil {
				return err
			}
			if ended {
				break
			}
		}
		_, err = tx.Exec(ctx, `SELECT set_config('app.tenant_id', '', true)`)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("ended trial membership: %w", err)
	}
	return ended, nil
}

// DeleteSignUpThrottleBefore deletes throttle windows that started before
// cutoff (design D3, risk "throttle table growth").
func (s *Store) DeleteSignUpThrottleBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	tag, err := s.pool.Unwrap().Exec(ctx, `DELETE FROM signup_throttle WHERE window_start < $1`, cutoff.UTC())
	if err != nil {
		return 0, fmt.Errorf("delete sign-up throttle windows: %w", err)
	}
	return tag.RowsAffected(), nil
}
