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

// Migration 0028 (pbx-ivr-flow-graph task 2.2, design D4): tenants gain a
// time zone defaulting to UTC; ivr_schedules is tenant-scoped under FORCE
// RLS with checked ranges and override; down removes both and up again
// restores them. It runs on the scratch database (flowGraphDatabaseURL).
func TestIVRSchedulesMigration_UpDownAndConstraints(t *testing.T) {
	databaseURL := flowGraphDatabaseURL(t)
	_ = postgres.MigrateDownAll(databaseURL, migrationsDir(t))
	t.Cleanup(func() { _ = postgres.MigrateDownAll(databaseURL, migrationsDir(t)) })
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 27))
	pool, err := postgres.Open(context.Background(), databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	ctx := context.Background()

	tenant := domain.NewTenantID()
	_, err = pool.Unwrap().Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, 'zones')`, tenant.String())
	require.NoError(t, err)

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 28))
	var zone string
	require.NoError(t, pool.Unwrap().QueryRow(ctx, `SELECT time_zone FROM tenants WHERE id=$1`, tenant.String()).Scan(&zone))
	assert.Equal(t, "UTC", zone, "an existing tenant is in UTC")
	_, err = pool.Unwrap().Exec(ctx, `UPDATE tenants SET time_zone='' WHERE id=$1`, tenant.String())
	assert.Error(t, err, "the zone is never empty")

	var forced bool
	require.NoError(t, pool.Unwrap().QueryRow(ctx,
		`SELECT relrowsecurity AND relforcerowsecurity FROM pg_class WHERE relname='ivr_schedules'`).Scan(&forced))
	assert.True(t, forced, "ivr_schedules is FORCE RLS")

	insert := func(zone, ranges, override string, until any) error {
		return pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO ivr_schedules (id, tenant_id, name, time_zone, ranges, override, override_until)
				VALUES (gen_random_uuid(), $1, 'Hours', $2, $3::jsonb, $4, $5)`, tenant.String(), zone, ranges, override, until)
			return err
		})
	}
	const ranges = `[{"weekday":1,"start_minute":480,"end_minute":1020}]`
	require.NoError(t, insert("Africa/Douala", ranges, "none", nil))
	require.NoError(t, insert("UTC", `[]`, "closed_until_next", "2026-12-28T08:00:00Z"))
	assert.Error(t, insert("", ranges, "none", nil), "zone is required")
	assert.Error(t, insert("UTC", `{}`, "none", nil), "ranges are an array")
	assert.Error(t, insert("UTC", ranges, "sometimes", nil), "override is one of five")
	assert.Error(t, insert("UTC", ranges, "open_until_next", nil), "until next needs its end")
	assert.Error(t, insert("UTC", ranges, "closed", "2026-12-28T08:00:00Z"), "a fixed override has no end")

	var unscoped int
	require.NoError(t, pool.Unwrap().QueryRow(ctx, `SELECT COUNT(*) FROM ivr_schedules`).Scan(&unscoped))
	assert.Zero(t, unscoped, "no tenant scope sees nothing")

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 27), "down to 27")
	var exists bool
	require.NoError(t, pool.Unwrap().QueryRow(ctx, `SELECT to_regclass('ivr_schedules') IS NOT NULL`).Scan(&exists))
	assert.False(t, exists, "down drops ivr_schedules")
	require.NoError(t, pool.Unwrap().QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name='tenants' AND column_name='time_zone')`).Scan(&exists))
	assert.False(t, exists, "down drops tenants.time_zone")
	require.NoError(t, postgres.MigrateUp(databaseURL, migrationsDir(t)), "up again")
	require.NoError(t, pool.Unwrap().QueryRow(ctx, `SELECT time_zone FROM tenants WHERE id=$1`, tenant.String()).Scan(&zone))
	assert.Equal(t, "UTC", zone)
}
