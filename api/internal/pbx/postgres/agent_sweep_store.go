package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// AgentSweepStore implements ports.AgentSweepCandidates on
// agent_sweep_candidates (migration 0032; D-101, the 0016 pattern): the
// sweeper's one cross-tenant read, run in its own transaction with no
// tenant set, returning ids only.
type AgentSweepStore struct{ pool *corepostgres.Pool }

var _ ports.AgentSweepCandidates = AgentSweepStore{}

// NewAgentSweepStore returns an AgentSweepStore over pool.
func NewAgentSweepStore(pool *corepostgres.Pool) AgentSweepStore { return AgentSweepStore{pool: pool} }

// SweepCandidates returns every logged-in agent of every tenant.
func (s AgentSweepStore) SweepCandidates(ctx context.Context) ([]ports.AgentKey, error) {
	var out []ports.AgentKey
	err := pgx.BeginFunc(ctx, s.pool.Unwrap(), func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id::text, principal_id::text FROM agent_sweep_candidates()`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var tenant, principal string
			if err := rows.Scan(&tenant, &principal); err != nil {
				return err
			}
			var k ports.AgentKey
			if k.TenantID, err = shareddomain.ParseTenantID(tenant); err != nil {
				return err
			}
			if k.PrincipalID, err = shareddomain.ParsePrincipalID(principal); err != nil {
				return err
			}
			out = append(out, k)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("agent sweep candidates: %w", err)
	}
	return out, nil
}
