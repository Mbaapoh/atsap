//go:build integration

package postgres_test

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/postgres"
	"atsap-api/internal/shared/domain"
)

// flowGraphDatabaseURL defaults to the scratch database, never the rig's
// live one: this test migrates the schema down.
func flowGraphDatabaseURL(t *testing.T) string {
	t.Helper()
	if v := os.Getenv("DATABASE_URL"); v != "" {
		return v
	}
	return "postgres://atsapbx_app:devpassword123@localhost:15432/atsapbx_test?sslmode=disable"
}

// Migration 0026 (pbx-ivr-flow-graph task 1.4, design D5): an existing
// revision becomes schema_version 1 with no graph and is not rewritten; a
// v2 row must carry a JSON object graph and a v1 row must not; down then
// up keeps the v1 row.
func TestIVRFlowGraphMigration_ExistingRowsStayV1(t *testing.T) {
	databaseURL := flowGraphDatabaseURL(t)
	_ = postgres.MigrateDownAll(databaseURL, migrationsDir(t))
	t.Cleanup(func() { _ = postgres.MigrateDownAll(databaseURL, migrationsDir(t)) })
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 25))
	pool, err := postgres.Open(context.Background(), databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	ctx := context.Background()

	tenant := domain.NewTenantID()
	_, err = pool.Unwrap().Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, 'flows')`, tenant.String())
	require.NoError(t, err)
	flowID, principal := domain.NewFlowID().String(), domain.NewPrincipalID().String()
	require.NoError(t, pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO ivr_flows (id, tenant_id, number, name, active_version) VALUES ($1,$2,'4440','Main',1)`,
			flowID, tenant.String()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_start_minute, business_end_minute, prompt, menu, published_by)
			VALUES ($1,$2,1,480,1080,'sound:welcome','{"1":"00000000-0000-0000-0000-000000000001"}',$3)`, tenant.String(), flowID, principal)
		return err
	}))

	require.NoError(t, postgres.MigrateUp(databaseURL, migrationsDir(t)))
	var schemaVersion int
	var graphNull bool
	var menu string
	require.NoError(t, pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT schema_version, graph IS NULL, menu->>'1' FROM ivr_flow_versions WHERE flow_id=$1 AND version=1`, flowID).
			Scan(&schemaVersion, &graphNull, &menu)
	}))
	assert.Equal(t, 1, schemaVersion, "an existing revision is v1")
	assert.True(t, graphNull, "an existing revision has no graph")
	assert.Equal(t, "00000000-0000-0000-0000-000000000001", menu, "the v1 columns are untouched")

	insert := func(version int, schemaVersion int, graph any) error {
		return pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_start_minute, business_end_minute, schema_version, graph, published_by)
				VALUES ($1,$2,$3,0,0,$4,$5::jsonb,$6)`, tenant.String(), flowID, version, schemaVersion, graph, principal)
			return err
		})
	}
	const doc = `{"schema_version":2,"entry":"a","nodes":{"a":{"kind":"hangup","hangup":{"reason":"closed"}}}}`
	assert.Error(t, insert(2, 2, nil), "a v2 row needs a graph")
	assert.Error(t, insert(2, 1, doc), "a v1 row has no graph")
	assert.Error(t, insert(2, 0, nil), "schema versions start at 1")
	assert.Error(t, insert(2, 2, `[]`), "a graph is a JSON object")
	require.NoError(t, insert(2, 2, doc), "a v2 row with its graph is stored")

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 25), "down to 25")
	require.NoError(t, postgres.MigrateUp(databaseURL, migrationsDir(t)), "up again")
	require.NoError(t, pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT schema_version, graph IS NULL FROM ivr_flow_versions WHERE flow_id=$1 AND version=1`, flowID).
			Scan(&schemaVersion, &graphNull)
	}))
	assert.Equal(t, 1, schemaVersion)
	assert.True(t, graphNull)
}
