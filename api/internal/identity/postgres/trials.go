package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

var _ ports.TrialScanner = (*Store)(nil)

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
