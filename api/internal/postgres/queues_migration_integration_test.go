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

const queueInsert = `INSERT INTO queues (id, tenant_id, name, number, overflow_destination) VALUES ($1, $2, $3, $4, '{"kind":"hangup"}'::jsonb)`

// Migration 0033 (pbx-queues task 2.2, design D3): queues and
// queue_members are FORCE RLS with the LLD-03 §3.3 checks; members
// reference the queue and the agent profile by composite keys, so neither
// can be another tenant's; a queue delete cascades to its members and
// leaves the agent; down drops both tables; up again restores them.
func TestQueuesMigration_UpDownUpAndConstraints(t *testing.T) {
	databaseURL := flowGraphDatabaseURL(t)
	_ = postgres.MigrateDownAll(databaseURL, migrationsDir(t))
	t.Cleanup(func() { _ = postgres.MigrateDownAll(databaseURL, migrationsDir(t)) })
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 32))
	f := newAgentsFixture(t, databaseURL)
	ctx := context.Background()
	require.NoError(t, f.exec(t, `INSERT INTO agents (tenant_id, principal_id) VALUES ($1, $2)`, f.tenant.String(), f.principal))

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 33))
	tables := []string{"queues", "queue_members"}
	for _, table := range tables {
		var forced bool
		require.NoError(t, f.pool.Unwrap().QueryRow(ctx,
			`SELECT relrowsecurity AND relforcerowsecurity FROM pg_class WHERE relname = $1`, table).Scan(&forced))
		assert.True(t, forced, "%s is FORCE RLS", table)
	}

	// queues: defaults and the LLD-03 §3.3 checks.
	queue := uuid.NewString()
	require.NoError(t, f.exec(t, queueInsert, queue, f.tenant.String(), "Support", "600"))
	var strategy, joinWhen string
	var version int64
	require.NoError(t, f.pool.WithTenant(ctx, f.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT strategy, join_when, version FROM queues WHERE id = $1`, queue).Scan(&strategy, &joinWhen, &version)
	}))
	assert.Equal(t, "longest_idle", strategy)
	assert.Equal(t, "staffed", joinWhen)
	assert.Equal(t, int64(1), version)

	insert := func(name string, number any) error {
		return f.exec(t, queueInsert, uuid.NewString(), f.tenant.String(), name, number)
	}
	assert.Error(t, insert("Support", nil), "name is unique per tenant")
	assert.Error(t, insert("Sales", "600"), "number is unique per tenant")
	assert.Error(t, insert("", nil), "name is not empty")
	assert.Error(t, insert("Sales", "6a0"), "number is digits")
	assert.Error(t, f.exec(t, `INSERT INTO queues (id, tenant_id, name) VALUES ($1, $2, 'NoOverflow')`,
		uuid.NewString(), f.tenant.String()), "overflow destination is required")
	setting := func(column string, value any) error {
		return f.exec(t, `UPDATE queues SET `+pgx.Identifier{column}.Sanitize()+` = $2 WHERE id = $1`, queue, value)
	}
	for _, bad := range []struct {
		column string
		value  any
	}{
		{"strategy", "leastrecent"}, {"weight", 10}, {"ring_seconds", 4}, {"ring_seconds", 121},
		{"retry_seconds", 61}, {"autopause_after_missed", 11}, {"wrapup_seconds", 601},
		{"max_wait_seconds", 29}, {"max_waiting", 0}, {"max_waiting", 501}, {"join_when", "never"},
		{"leave_when", "always"}, {"leave_grace_seconds", 301}, {"announce_mode", "loud"},
		{"announce_first_seconds", 121}, {"announce_every_seconds", 20}, {"periodic_every_seconds", 601},
		{"sl_threshold_seconds", 4}, {"short_abandon_seconds", 31}, {"version", 0},
	} {
		assert.Error(t, setting(bad.column, bad.value), "%s = %v is refused", bad.column, bad.value)
	}
	require.NoError(t, setting("announce_every_seconds", 0), "0 turns the announcement off")
	require.NoError(t, setting("periodic_every_seconds", 30))

	// Another tenant's queue, with the same name: names are per tenant.
	other := domain.NewTenantID()
	_, err := f.pool.Unwrap().Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, 'other')`, other.String())
	require.NoError(t, err)
	foreignQueue := uuid.NewString()
	require.NoError(t, f.pool.WithTenant(ctx, other, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, queueInsert, foreignQueue, other.String(), "Support", "600")
		return err
	}))

	// queue_members: composite keys, checks, cascade.
	member := func(queueID, principal string, position, penalty int) error {
		return f.exec(t, `INSERT INTO queue_members (tenant_id, queue_id, principal_id, position, penalty) VALUES ($1, $2, $3, $4, $5)`,
			f.tenant.String(), queueID, principal, position, penalty)
	}
	assert.Error(t, member(foreignQueue, f.principal, 1, 0), "the queue must be the tenant's (composite FK)")
	assert.Error(t, member(queue, uuid.NewString(), 1, 0), "the member must be an agent of the tenant (composite FK)")
	assert.Error(t, member(queue, f.principal, 0, 0), "position is 1-500")
	assert.Error(t, member(queue, f.principal, 501, 0), "position is 1-500")
	assert.Error(t, member(queue, f.principal, 1, 10), "penalty is 0-9")
	require.NoError(t, member(queue, f.principal, 1, 9))
	assert.Error(t, member(queue, f.principal, 2, 0), "one membership per principal and queue")

	for _, table := range tables {
		var unscoped int
		require.NoError(t, f.pool.Unwrap().QueryRow(ctx, `SELECT COUNT(*) FROM `+pgx.Identifier{table}.Sanitize()).Scan(&unscoped))
		assert.Zero(t, unscoped, "no tenant scope sees nothing in %s", table)
	}

	require.NoError(t, f.exec(t, `DELETE FROM queues WHERE id = $1`, queue))
	var members, agents int
	require.NoError(t, f.pool.WithTenant(ctx, f.tenant, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM queue_members`).Scan(&members); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM agents`).Scan(&agents)
	}))
	assert.Zero(t, members, "a queue delete removes its memberships")
	assert.Equal(t, 1, agents, "the agent profile stays")

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 32), "down to 32")
	for _, table := range tables {
		var exists bool
		require.NoError(t, f.pool.Unwrap().QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists))
		assert.False(t, exists, "down drops %s", table)
	}

	require.NoError(t, postgres.MigrateUp(databaseURL, migrationsDir(t)), "up again")
	for _, table := range tables {
		var exists bool
		require.NoError(t, f.pool.Unwrap().QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists))
		assert.True(t, exists, "up restores %s", table)
	}
}
