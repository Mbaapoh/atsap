//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/postgres"
)

func TestResetTestDB_RefusesNonTestDatabase(t *testing.T) {
	err := postgres.ResetTestDB("postgres://user:pass@localhost:15432/prod_db?sslmode=disable", migrationsDir(t))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "non-test")
}

func TestResetTestDB_TruncatesRestoresSeedAndKeepsQueueEventsAppendOnly(t *testing.T) {
	url := testDatabaseURL(t)
	dir := migrationsDir(t)
	ctx := context.Background()

	require.NoError(t, postgres.ResetTestDB(url, dir))

	pool, err := postgres.Open(ctx, url)
	require.NoError(t, err)
	defer pool.Close()

	tenantID := uuid.NewString()
	_, err = pool.Unwrap().Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, 'Reset Acme')`, tenantID)
	require.NoError(t, err)

	tx, err := pool.Unwrap().Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantID)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `INSERT INTO queue_events (tenant_id, event) VALUES ($1, 'ENTERQUEUE')`, tenantID)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(ctx))

	_, err = pool.Unwrap().Exec(ctx,
		`UPDATE installation_signup_settings SET enabled = TRUE, terms_url = 'https://example.test/terms', terms_version = 'v1' WHERE id = TRUE`)
	require.NoError(t, err)

	require.NoError(t, postgres.ResetTestDB(url, dir))

	var tenantCount int
	require.NoError(t, pool.Unwrap().QueryRow(ctx, `SELECT count(*) FROM tenants`).Scan(&tenantCount))
	assert.Equal(t, 0, tenantCount)

	// queue_events is RLS-scoped, so verify under the tenant scope that inserted the row.
	tx, err = pool.Unwrap().Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, tenantID)
	require.NoError(t, err)
	var eventCount int
	require.NoError(t, tx.QueryRow(ctx, `SELECT count(*) FROM queue_events`).Scan(&eventCount))
	require.NoError(t, tx.Rollback(ctx))
	assert.Equal(t, 0, eventCount)

	var settingsCount int
	var enabled bool
	require.NoError(t, pool.Unwrap().QueryRow(ctx,
		`SELECT count(*), bool_or(enabled) FROM installation_signup_settings`).Scan(&settingsCount, &enabled))
	assert.Equal(t, 1, settingsCount)
	assert.False(t, enabled)

	_, err = pool.Unwrap().Exec(ctx, `TRUNCATE TABLE queue_events`)
	require.Error(t, err, "atsapbx_app must still not have TRUNCATE privilege on queue_events after reset")
}

func TestResetTestDB_RecoversFromDirtySchema(t *testing.T) {
	url := testDatabaseURL(t)
	dir := migrationsDir(t)
	ctx := context.Background()

	require.NoError(t, postgres.ResetTestDB(url, dir))

	pool, err := postgres.Open(ctx, url)
	require.NoError(t, err)
	defer pool.Close()

	_, err = pool.Unwrap().Exec(ctx, `UPDATE schema_migrations SET dirty = true`)
	require.NoError(t, err)

	require.NoError(t, postgres.ResetTestDB(url, dir))

	var dirty bool
	require.NoError(t, pool.Unwrap().QueryRow(ctx, `SELECT dirty FROM schema_migrations LIMIT 1`).Scan(&dirty))
	assert.False(t, dirty)
}
