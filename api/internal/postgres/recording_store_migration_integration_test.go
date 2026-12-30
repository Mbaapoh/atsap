//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/postgres"
	"atsap-api/internal/shared/domain"
)

func TestMigration0044_RecordingStoreSchemaRLSAndScanFunctions(t *testing.T) {
	databaseURL := flowGraphDatabaseURL(t)
	_ = postgres.MigrateDownAll(databaseURL, migrationsDir(t))
	t.Cleanup(func() { _ = postgres.MigrateDownAll(databaseURL, migrationsDir(t)) })

	// Migrate to 40 (matching staging baseline before 0044) then up to 44.
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 40))
	require.NoError(t, postgres.MigrateUp(databaseURL, migrationsDir(t)))

	ctx := context.Background()
	pool, err := postgres.Open(ctx, databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	assert.True(t, tableExists(t, pool, "tenant_storage_keys"))
	assert.True(t, tableExists(t, pool, "recording_handoffs"))

	// Seed two tenants with one key and one due hand-off each.
	tA := domain.NewTenantID()
	tB := domain.NewTenantID()
	for _, tid := range []domain.TenantID{tA, tB} {
		_, err := pool.Unwrap().Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`, tid.String(), "rs-"+tid.String())
		require.NoError(t, err)
	}
	hA, hB := uuid.New(), uuid.New()
	require.NoError(t, pool.WithTenant(ctx, tA, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO tenant_storage_keys (tenant_id, version, kek_id, wrapped_key) VALUES ($1, 1, 'kek-a', '\x0102')`, tA.String()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO recording_handoffs (tenant_id, id, purpose, spool_name, storage_key, store_ref, state, next_attempt_at) VALUES ($1, $2, 'voicemail', 'sp-a', $3, 'platform:local', 'finished', NOW() - interval '1 minute')`,
			tA.String(), hA, tA.String()+"/voicemail/m/1")
		return err
	}))
	require.NoError(t, pool.WithTenant(ctx, tB, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO tenant_storage_keys (tenant_id, version, kek_id, wrapped_key) VALUES ($1, 1, 'kek-b', '\x0304')`, tB.String()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO recording_handoffs (tenant_id, id, purpose, spool_name, storage_key, store_ref, state, next_attempt_at) VALUES ($1, $2, 'voicemail', 'sp-b', $3, 'platform:local', 'uploaded', NOW() - interval '1 minute')`,
			tB.String(), hB, tB.String()+"/voicemail/m/2")
		return err
	}))

	// RLS isolates tenant A from tenant B.
	var count int
	require.NoError(t, pool.WithTenant(ctx, tA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM tenant_storage_keys`).Scan(&count)
	}))
	assert.Equal(t, 1, count)
	require.NoError(t, pool.WithTenant(ctx, tA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM recording_handoffs`).Scan(&count)
	}))
	assert.Equal(t, 1, count)

	// Without tenant context, RLS hides all rows.
	require.NoError(t, pool.Unwrap().QueryRow(ctx, `SELECT count(*) FROM tenant_storage_keys`).Scan(&count))
	assert.Equal(t, 0, count)

	// All four D-101 functions return ids/counts only and clear app.recording_scan.
	tx, err := pool.Unwrap().Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()

	var dueCount int
	require.NoError(t, tx.QueryRow(ctx, `SELECT count(*) FROM recording_handoffs_due(10)`).Scan(&dueCount))
	assert.Equal(t, 2, dueCount)
	var flag string
	require.NoError(t, tx.QueryRow(ctx, `SELECT coalesce(current_setting('app.recording_scan', true), '')`).Scan(&flag))
	assert.Empty(t, flag, "recording_handoffs_due must clear app.recording_scan")

	var knownName string
	require.NoError(t, tx.QueryRow(ctx, `SELECT spool_name FROM recording_spool_known(ARRAY['sp-a', 'unknown'])`).Scan(&knownName))
	assert.Equal(t, "sp-a", knownName)
	require.NoError(t, tx.QueryRow(ctx, `SELECT coalesce(current_setting('app.recording_scan', true), '')`).Scan(&flag))
	assert.Empty(t, flag)

	var wrappedTenant string
	require.NoError(t, tx.QueryRow(ctx, `SELECT tenant_id::text FROM storage_keys_wrapped_by('kek-a', 10)`).Scan(&wrappedTenant))
	assert.Equal(t, tA.String(), wrappedTenant)
	require.NoError(t, tx.QueryRow(ctx, `SELECT coalesce(current_setting('app.recording_scan', true), '')`).Scan(&flag))
	assert.Empty(t, flag)

	var usageRows int
	require.NoError(t, tx.QueryRow(ctx, `SELECT count(*) FROM storage_kek_ids_in_use()`).Scan(&usageRows))
	assert.Equal(t, 2, usageRows)
	require.NoError(t, tx.QueryRow(ctx, `SELECT coalesce(current_setting('app.recording_scan', true), '')`).Scan(&flag))
	assert.Empty(t, flag)

	// After functions return, raw SELECT still sees zero rows without tenant context.
	require.NoError(t, tx.QueryRow(ctx, `SELECT count(*) FROM tenant_storage_keys`).Scan(&count))
	assert.Equal(t, 0, count)
	require.NoError(t, tx.Rollback(ctx))

	// Engine role has no privileges on either table.
	var hasSelect bool
	require.NoError(t, pool.Unwrap().QueryRow(ctx, `SELECT has_table_privilege('asterisk_engine', 'tenant_storage_keys', 'SELECT')`).Scan(&hasSelect))
	assert.False(t, hasSelect)
	require.NoError(t, pool.Unwrap().QueryRow(ctx, `SELECT has_table_privilege('asterisk_engine', 'recording_handoffs', 'SELECT')`).Scan(&hasSelect))
	assert.False(t, hasSelect)

	// Down migration drops both tables cleanly; up restores them.
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 40))
	assert.False(t, tableExists(t, pool, "tenant_storage_keys"))
	assert.False(t, tableExists(t, pool, "recording_handoffs"))
	require.NoError(t, postgres.MigrateUp(databaseURL, migrationsDir(t)))
	assert.True(t, tableExists(t, pool, "tenant_storage_keys"))
	assert.True(t, tableExists(t, pool, "recording_handoffs"))
}
