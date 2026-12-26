//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/ports"
	pbxpostgres "atsap-api/internal/pbx/postgres"
)

// The sweeper's one cross-tenant read (design D1, D-101 0016 pattern):
// ids of logged-in agents of every tenant, and nothing else. The flag is
// cleared afterwards, so the same transaction sees no agent without a
// tenant set.
func TestAgentSweepStore_CandidatesAcrossTenantsIdsOnly(t *testing.T) {
	h := newAgentHarness(t)
	a := h.principal(t, h.tenantA)
	b := h.principal(t, h.tenantB)
	idle := h.principal(t, h.tenantA)
	require.NoError(t, h.ensure(t, h.tenantA, a))
	require.NoError(t, h.ensure(t, h.tenantB, b))
	require.NoError(t, h.ensure(t, h.tenantA, idle))
	h.login(t, h.tenantA, a, h.extension(t, h.tenantA, "1001"))
	h.login(t, h.tenantB, b, h.extension(t, h.tenantB, "1001"))

	got, err := pbxpostgres.NewAgentSweepStore(h.pool).SweepCandidates(context.Background())
	require.NoError(t, err)
	assert.ElementsMatch(t, []ports.AgentKey{
		{TenantID: h.tenantA, PrincipalID: a},
		{TenantID: h.tenantB, PrincipalID: b},
	}, got, "logged-in agents of both tenants; the logged-out one is not a candidate")

	var after int
	require.NoError(t, pgx.BeginFunc(context.Background(), h.pool.Unwrap(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(context.Background(), `SELECT count(*) FROM agent_sweep_candidates()`); err != nil {
			return err
		}
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM agents`).Scan(&after)
	}))
	assert.Zero(t, after, "the flag does not outlive the function")
}
