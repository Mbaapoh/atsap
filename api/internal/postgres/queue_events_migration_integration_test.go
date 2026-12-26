//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/postgres"
	"atsap-api/internal/shared/domain"
)

const eventInsert = `INSERT INTO queue_events (tenant_id, event, occurred_at) VALUES ($1, $2, COALESCE($3::timestamptz, NOW()))`

func requireSQLState(t *testing.T, err error, code, msg string) {
	t.Helper()
	var pgErr *pgconn.PgError
	require.True(t, errors.As(err, &pgErr), "%s: expected a Postgres error, got %v", msg, err)
	assert.Equal(t, code, pgErr.Code, "%s: %s", msg, pgErr.Message)
}

// Migration 0035 (pbx-queues task 3.2, design D7; LLD-03 §3.3.5):
// queue_events is range-partitioned by month with a DEFAULT partition and
// the current month plus two ahead; it is append-only for the app role
// (UPDATE, DELETE and TRUNCATE refused on the parent and on every
// partition); FORCE RLS isolates tenants on the parent and on a partition
// read directly; down drops it; up again restores it.
func TestQueueEventsMigration_UpDownUpAppendOnlyAndRLS(t *testing.T) {
	databaseURL := flowGraphDatabaseURL(t)
	_ = postgres.MigrateDownAll(databaseURL, migrationsDir(t))
	t.Cleanup(func() { _ = postgres.MigrateDownAll(databaseURL, migrationsDir(t)) })
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 34))
	f := newAgentsFixture(t, databaseURL)
	ctx := context.Background()

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 35))
	db := f.pool.Unwrap()
	var partitioned bool
	require.NoError(t, db.QueryRow(ctx, `SELECT relkind = 'p' FROM pg_class WHERE relname = 'queue_events'`).Scan(&partitioned))
	assert.True(t, partitioned, "queue_events is partitioned")

	now := time.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	partitions := []string{"queue_events_default"}
	for i := 0; i <= 2; i++ {
		partitions = append(partitions, "queue_events_"+month.AddDate(0, i, 0).Format("200601"))
	}
	for _, p := range partitions {
		var forced bool
		err := db.QueryRow(ctx, `SELECT c.relrowsecurity AND c.relforcerowsecurity FROM pg_class c
			JOIN pg_inherits i ON i.inhrelid = c.oid WHERE i.inhparent = 'queue_events'::regclass AND c.relname = $1`, p).Scan(&forced)
		require.NoError(t, err, "partition %s exists", p)
		assert.True(t, forced, "partition %s is FORCE RLS", p)
	}

	// Inserts land in their month, or in DEFAULT far outside the range.
	require.NoError(t, f.exec(t, eventInsert, f.tenant.String(), "ENTERQUEUE", nil))
	require.NoError(t, f.exec(t, eventInsert, f.tenant.String(), "AGENT_LOGIN", month.AddDate(5, 0, 0)))
	assert.Error(t, f.exec(t, eventInsert, f.tenant.String(), "SOMETHING", nil), "the event is from the LLD list")
	other := domain.NewTenantID()
	assert.Error(t, f.exec(t, eventInsert, other.String(), "ENTERQUEUE", nil), "WITH CHECK refuses another tenant's row")
	var inDefault int
	require.NoError(t, f.pool.WithTenant(ctx, f.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM queue_events_default`).Scan(&inDefault)
	}))
	assert.Equal(t, 1, inDefault, "a month with no partition lands in DEFAULT")

	// Append-only for the app role.
	for _, table := range partitions[:2] {
		ident := pgx.Identifier{table}.Sanitize()
		requireSQLState(t, f.exec(t, `UPDATE `+ident+` SET data = '{"x":1}'`), "42501", "UPDATE "+table)
		requireSQLState(t, f.exec(t, `DELETE FROM `+ident), "42501", "DELETE "+table)
		requireSQLState(t, f.exec(t, `TRUNCATE `+ident), "42501", "TRUNCATE "+table)
	}
	requireSQLState(t, f.exec(t, `UPDATE queue_events SET data = '{"x":1}'`), "42501", "UPDATE queue_events")
	requireSQLState(t, f.exec(t, `DELETE FROM queue_events`), "42501", "DELETE queue_events")
	requireSQLState(t, f.exec(t, `TRUNCATE queue_events`), "42501", "TRUNCATE queue_events")

	// Tenant isolation on the parent and on a partition read directly.
	var unscoped, otherSees, direct int
	require.NoError(t, db.QueryRow(ctx, `SELECT COUNT(*) FROM queue_events`).Scan(&unscoped))
	require.NoError(t, f.pool.WithTenant(ctx, other, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM queue_events`).Scan(&otherSees); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM `+pgx.Identifier{partitions[1]}.Sanitize()).Scan(&direct)
	}))
	assert.Zero(t, unscoped, "no tenant scope sees nothing")
	assert.Zero(t, otherSees, "another tenant sees nothing")
	assert.Zero(t, direct, "a partition read directly is tenant-scoped too")

	// Partition creation is repeatable and skips a month already in DEFAULT.
	far := month.AddDate(5, 0, 0)
	_, err := db.Exec(ctx, `SELECT queue_events_ensure_partitions($1::date, 2)`, far)
	require.NoError(t, err, "a month whose rows sit in DEFAULT is skipped, not an error")
	var farExists, nextExists bool
	require.NoError(t, db.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, "queue_events_"+far.Format("200601")).Scan(&farExists))
	require.NoError(t, db.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, "queue_events_"+far.AddDate(0, 1, 0).Format("200601")).Scan(&nextExists))
	assert.False(t, farExists, "the month in DEFAULT is not created")
	assert.True(t, nextExists, "the following months are")
	_, err = db.Exec(ctx, `SELECT queue_events_ensure_partitions($1::date, 2)`, month)
	require.NoError(t, err, "existing partitions are left alone")

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 34), "down to 34")
	var exists bool
	require.NoError(t, db.QueryRow(ctx, `SELECT to_regclass('queue_events') IS NOT NULL OR to_regclass($1) IS NOT NULL`, partitions[1]).Scan(&exists))
	assert.False(t, exists, "down drops queue_events and its partitions")
	var fn bool
	require.NoError(t, db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_proc WHERE proname = 'queue_events_ensure_partitions')`).Scan(&fn))
	assert.False(t, fn, "down drops the partition function")

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 35), "up again")
	require.NoError(t, db.QueryRow(ctx, `SELECT to_regclass('queue_events') IS NOT NULL`).Scan(&exists))
	assert.True(t, exists, "up restores queue_events")
}
