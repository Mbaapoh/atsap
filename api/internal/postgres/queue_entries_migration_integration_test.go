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

const entryInsert = `INSERT INTO queue_entries (id, tenant_id, queue_id, call_id, status) VALUES ($1, $2, $3, $4, $5)`

// Migration 0034 (pbx-queues task 3.2, design D5; LLD-03 §3.3.1 item 5):
// queue_entries is FORCE RLS with the entry checks; the queue and the
// agent are composite keys, so neither can be another tenant's; one live
// entry per call; a queue delete removes its entries; down drops the
// table; up again restores it.
func TestQueueEntriesMigration_UpDownUpAndConstraints(t *testing.T) {
	databaseURL := flowGraphDatabaseURL(t)
	_ = postgres.MigrateDownAll(databaseURL, migrationsDir(t))
	t.Cleanup(func() { _ = postgres.MigrateDownAll(databaseURL, migrationsDir(t)) })
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 33))
	f := newAgentsFixture(t, databaseURL)
	ctx := context.Background()
	require.NoError(t, f.exec(t, `INSERT INTO agents (tenant_id, principal_id) VALUES ($1, $2)`, f.tenant.String(), f.principal))
	queue := uuid.NewString()
	require.NoError(t, f.exec(t, queueInsert, queue, f.tenant.String(), "Support", "600"))

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 34))
	var forced bool
	require.NoError(t, f.pool.Unwrap().QueryRow(ctx,
		`SELECT relrowsecurity AND relforcerowsecurity FROM pg_class WHERE relname = 'queue_entries'`).Scan(&forced))
	assert.True(t, forced, "queue_entries is FORCE RLS")
	for _, index := range []string{"queue_entries_live_call", "queue_entries_dispatch"} {
		var exists bool
		require.NoError(t, f.pool.Unwrap().QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, index).Scan(&exists))
		assert.True(t, exists, "index %s exists", index)
	}
	var dispatchDef string
	require.NoError(t, f.pool.Unwrap().QueryRow(ctx, `SELECT pg_get_indexdef('queue_entries_dispatch'::regclass)`).Scan(&dispatchDef))
	assert.Contains(t, dispatchDef, "(status)::text = ANY ((ARRAY['waiting'::character varying, 'offered'::character varying, 'connected'::character varying])::text[])",
		"the dispatch index covers OpenEntries' predicate: every non-terminal entry")

	// Defaults.
	entry, call := uuid.NewString(), uuid.NewString()
	require.NoError(t, f.exec(t, entryInsert, entry, f.tenant.String(), queue, call, "waiting"))
	var priority, hops, offered, lastOffered int
	var version int64
	require.NoError(t, f.pool.WithTenant(ctx, f.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT priority, routing_hops, offered_count, cardinality(last_offered_to), version
			FROM queue_entries WHERE id = $1`, entry).Scan(&priority, &hops, &offered, &lastOffered, &version)
	}))
	assert.Zero(t, lastOffered, "no offer yet")
	assert.Zero(t, priority)
	assert.Zero(t, hops)
	assert.Zero(t, offered)
	assert.Zero(t, version)

	// One live entry per call; a terminal entry frees the call.
	assert.Error(t, f.exec(t, entryInsert, uuid.NewString(), f.tenant.String(), queue, call, "waiting"),
		"a call has one live entry")
	require.NoError(t, f.exec(t, `UPDATE queue_entries SET status = 'abandoned', ended_at = NOW(), end_reason = 'abandoned' WHERE id = $1`, entry))
	require.NoError(t, f.exec(t, entryInsert, uuid.NewString(), f.tenant.String(), queue, call, "waiting"),
		"an ended entry does not hold the call")

	// Checks.
	set := func(column string, value any) error {
		id := uuid.NewString()
		if err := f.exec(t, entryInsert, id, f.tenant.String(), queue, uuid.NewString(), "waiting"); err != nil {
			return err
		}
		return f.exec(t, `UPDATE queue_entries SET `+pgx.Identifier{column}.Sanitize()+` = $2 WHERE id = $1`, id, value)
	}
	for _, bad := range []struct {
		column string
		value  any
	}{
		{"status", "ringing"}, {"status", "callback_pending"}, {"priority", 10}, {"priority", -1},
		{"routing_hops", 5}, {"routing_hops", -1}, {"offered_count", -1}, {"version", -1},
		{"status", "offered"},   // an offer needs its offer id
		{"status", "connected"}, // and a connection its time
		{"status", "completed"}, // a terminal state needs its end
		{"ended_at", "2026-12-26T10:00:00Z"},
		{"last_offered_to", []*string{nil}}, // no NULL agent
	} {
		assert.Error(t, set(bad.column, bad.value), "%s = %v is refused", bad.column, bad.value)
	}
	assert.Error(t, f.exec(t, `INSERT INTO queue_entries (id, tenant_id, queue_id, status) VALUES ($1, $2, $3, 'waiting')`,
		uuid.NewString(), f.tenant.String(), queue), "an entry has a call")

	// Composite keys: another tenant's queue or agent is refused.
	other := domain.NewTenantID()
	_, err := f.pool.Unwrap().Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, 'other')`, other.String())
	require.NoError(t, err)
	foreignQueue := uuid.NewString()
	require.NoError(t, f.pool.WithTenant(ctx, other, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, queueInsert, foreignQueue, other.String(), "Support", "600")
		return err
	}))
	assert.Error(t, f.exec(t, entryInsert, uuid.NewString(), f.tenant.String(), foreignQueue, uuid.NewString(), "waiting"),
		"the queue must be the tenant's (composite FK)")
	assert.Error(t, set("agent_principal_id", uuid.NewString()), "the agent must be the tenant's (composite FK)")
	require.NoError(t, set("agent_principal_id", f.principal))

	var unscoped int
	require.NoError(t, f.pool.Unwrap().QueryRow(ctx, `SELECT COUNT(*) FROM queue_entries`).Scan(&unscoped))
	assert.Zero(t, unscoped, "no tenant scope sees nothing")
	var foreign int
	require.NoError(t, f.pool.WithTenant(ctx, other, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM queue_entries`).Scan(&foreign)
	}))
	assert.Zero(t, foreign, "another tenant sees none of them")

	// The agent profile going clears the entry's agent; the queue going
	// removes its entries.
	require.NoError(t, f.exec(t, `DELETE FROM agents WHERE principal_id = $1`, f.principal))
	var withAgent int
	require.NoError(t, f.pool.WithTenant(ctx, f.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM queue_entries WHERE agent_principal_id IS NOT NULL`).Scan(&withAgent)
	}))
	assert.Zero(t, withAgent, "an agent profile delete clears the entry's agent")
	require.NoError(t, f.exec(t, `DELETE FROM queues WHERE id = $1`, queue))
	var left int
	require.NoError(t, f.pool.WithTenant(ctx, f.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM queue_entries`).Scan(&left)
	}))
	assert.Zero(t, left, "a queue delete removes its entries")

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 33), "down to 33")
	var exists bool
	require.NoError(t, f.pool.Unwrap().QueryRow(ctx, `SELECT to_regclass('queue_entries') IS NOT NULL`).Scan(&exists))
	assert.False(t, exists, "down drops queue_entries")
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 34), "up again")
	require.NoError(t, f.pool.Unwrap().QueryRow(ctx, `SELECT to_regclass('queue_entries') IS NOT NULL`).Scan(&exists))
	assert.True(t, exists, "up restores queue_entries")
}
