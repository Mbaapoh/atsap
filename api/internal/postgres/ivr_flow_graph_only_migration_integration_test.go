//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/postgres"
	"atsap-api/internal/shared/domain"
)

// Migration 0029 (pbx-ivr-flow-graph task 3.3, design D5): a v2 revision
// may omit the v1 hours (a graph-only publish), a v1 row still needs them,
// and existing rows are not rewritten. Down gives a graph-only row the
// placeholder window 0-0, keeps its graph and restores NOT NULL; up again
// relaxes it. It runs on the scratch database (flowGraphDatabaseURL).
func TestIVRFlowGraphOnlyMigration_UpDownAndConstraint(t *testing.T) {
	databaseURL := flowGraphDatabaseURL(t)
	_ = postgres.MigrateDownAll(databaseURL, migrationsDir(t))
	t.Cleanup(func() { _ = postgres.MigrateDownAll(databaseURL, migrationsDir(t)) })
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 28))
	pool, err := postgres.Open(context.Background(), databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	ctx := context.Background()

	tenant := domain.NewTenantID()
	_, err = pool.Unwrap().Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, 'graphs')`, tenant.String())
	require.NoError(t, err)
	flowID, principal := domain.NewFlowID().String(), domain.NewPrincipalID().String()
	exec := func(sql string, args ...any) error {
		return pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, sql, args...)
			return err
		})
	}
	require.NoError(t, exec(`INSERT INTO ivr_flows (id, tenant_id, number, name, active_version) VALUES ($1,$2,'4450','Main',1)`, flowID, tenant.String()))
	require.NoError(t, exec(`INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_start_minute, business_end_minute, published_by)
		VALUES ($1,$2,1,480,1080,$3)`, tenant.String(), flowID, principal), "a v1 row before 0029")

	const doc = `{"schema_version":2,"entry":"a","nodes":{"a":{"kind":"hangup","hangup":{"reason":"closed"}}}}`
	graphOnly := func(version int) error {
		return exec(`INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, schema_version, graph, published_by)
			VALUES ($1,$2,$3,2,$4::jsonb,$5)`, tenant.String(), flowID, version, doc, principal)
	}
	assert.Error(t, graphOnly(2), "before 0029 the hours are NOT NULL")

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 29))
	hours := func(version int) (start, end *int) {
		require.NoError(t, pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT business_start_minute, business_end_minute FROM ivr_flow_versions WHERE flow_id=$1 AND version=$2`,
				flowID, version).Scan(&start, &end)
		}))
		return start, end
	}
	start, end := hours(1)
	require.NotNil(t, start)
	require.NotNil(t, end)
	assert.Equal(t, 480, *start, "the existing v1 row is not rewritten")
	assert.Equal(t, 1080, *end)

	require.NoError(t, graphOnly(2), "a graph-only v2 row stores no hours")
	err = exec(`INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, published_by) VALUES ($1,$2,3,$3)`, tenant.String(), flowID, principal)
	assert.Error(t, err, "a v1 row without its hours is refused")
	err = exec(`INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_end_minute, published_by) VALUES ($1,$2,3,0,$3)`, tenant.String(), flowID, principal)
	assert.Error(t, err, "a v1 row needs both hours")

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 28), "down to 28")
	start, end = hours(2)
	require.NotNil(t, start, "the graph-only row gets the placeholder window")
	require.NotNil(t, end)
	assert.Equal(t, 0, *start)
	assert.Equal(t, 0, *end)
	var graphKept bool
	require.NoError(t, pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT schema_version = 2 AND graph IS NOT NULL FROM ivr_flow_versions WHERE flow_id=$1 AND version=2`, flowID).Scan(&graphKept)
	}))
	assert.True(t, graphKept, "down keeps the row's graph")
	var forced bool
	require.NoError(t, pool.Unwrap().QueryRow(ctx,
		`SELECT relrowsecurity AND relforcerowsecurity FROM pg_class WHERE relname='ivr_flow_versions'`).Scan(&forced))
	assert.True(t, forced, "down leaves ivr_flow_versions FORCE RLS")
	assert.Error(t, graphOnly(3), "down restores NOT NULL")

	require.NoError(t, postgres.MigrateUp(databaseURL, migrationsDir(t)), "up again")
	require.NoError(t, graphOnly(3))
}
