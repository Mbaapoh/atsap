//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/ports"
	pbxpostgres "atsap-api/internal/pbx/postgres"
)

// Design D7: an event appended in a transaction reads back with its ids
// and data, filtered by entry or principal, oldest first, and only by
// its own tenant.
func TestQueueEvents_AppendAndListByEntryAndPrincipal(t *testing.T) {
	h := newAgentHarness(t)
	events := pbxpostgres.NewQueueEventStore()
	agent := h.principal(t, h.tenantA)
	entry, queue, call := uuid.New(), uuid.New(), uuid.New()
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond) // before the zero-time event
	appended := []ports.QueueEvent{
		{Kind: ports.EventEnterQueue, OccurredAt: base, QueueID: queue, EntryID: entry, CallID: call, Data: ports.QueueEventData{Position: 1}},
		{Kind: ports.EventAgentLogin, OccurredAt: base.Add(time.Second), PrincipalID: agent},
		{Kind: ports.EventConnect, OccurredAt: base.Add(2 * time.Second), QueueID: queue, EntryID: entry, CallID: call,
			PrincipalID: agent, Data: ports.QueueEventData{WaitedMS: 2000, OfferID: uuid.NewString()}},
	}
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		for _, ev := range appended {
			if err := events.AppendEvent(ctx, tx, h.tenantA, ev); err != nil {
				return err
			}
		}
		return events.AppendEvent(ctx, tx, h.tenantA, ports.QueueEvent{Kind: ports.EventAgentReady, PrincipalID: agent})
	}))

	var byEntry, byAgent, foreign []ports.QueueEvent
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if byEntry, err = events.ListEvents(ctx, tx, h.tenantA, ports.QueueEventFilter{EntryID: entry}); err != nil {
			return err
		}
		byAgent, err = events.ListEvents(ctx, tx, h.tenantA, ports.QueueEventFilter{PrincipalID: agent})
		return err
	}))
	require.Len(t, byEntry, 2)
	assert.Equal(t, appended[0], byEntry[0])
	assert.Equal(t, appended[2], byEntry[1])
	require.Len(t, byAgent, 3)
	assert.Equal(t, ports.EventAgentLogin, byAgent[0].Kind)
	assert.Equal(t, ports.EventConnect, byAgent[1].Kind)
	assert.Equal(t, ports.EventAgentReady, byAgent[2].Kind)
	assert.WithinDuration(t, time.Now(), byAgent[2].OccurredAt, time.Minute, "a zero time is the transaction's")

	require.NoError(t, h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		foreign, err = events.ListEvents(ctx, tx, h.tenantB, ports.QueueEventFilter{})
		return err
	}))
	assert.Empty(t, foreign, "another tenant reads none of them")
}

// LLD-03 §3.3.5 I: the log is append-only for the application role.
func TestQueueEvents_UpdateAndDeleteRefusedForAppRole(t *testing.T) {
	h := newAgentHarness(t)
	events := pbxpostgres.NewQueueEventStore()
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return events.AppendEvent(ctx, tx, h.tenantA, ports.QueueEvent{Kind: ports.EventEnterQueue, QueueID: uuid.New()})
	}))
	for _, stmt := range []string{
		`UPDATE queue_events SET event = 'ABANDON'`,
		`DELETE FROM queue_events`,
		`TRUNCATE queue_events`,
	} {
		err := h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, stmt)
			return err
		})
		var pgErr *pgconn.PgError
		require.True(t, errors.As(err, &pgErr), "%s: expected a Postgres error, got %v", stmt, err)
		assert.Equal(t, "42501", pgErr.Code, "%s is refused for the app role", stmt)
	}
	var n int
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM queue_events`).Scan(&n)
	}))
	assert.Equal(t, 1, n, "the event is still there")
}

// Design D7: start-up creates partitions two months ahead, a DEFAULT
// partition exists, and creation is repeatable.
func TestQueueEvents_PartitionsTwoMonthsAheadAndDefault(t *testing.T) {
	h := newAgentHarness(t)
	events := pbxpostgres.NewQueueEventStore()
	at := time.Date(2031, time.November, 17, 9, 0, 0, 0, time.UTC)
	ctx := context.Background()
	for range 2 {
		tx, err := h.pool.Unwrap().Begin(ctx)
		require.NoError(t, err)
		require.NoError(t, events.EnsureEventPartitions(ctx, tx, at))
		require.NoError(t, tx.Commit(ctx))
	}
	for _, name := range []string{"queue_events_default", "queue_events_203111", "queue_events_203112", "queue_events_203201"} {
		var attached bool
		require.NoError(t, h.pool.Unwrap().QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
			WHERE i.inhparent = 'queue_events'::regclass AND c.relname = $1)`, name).Scan(&attached))
		assert.True(t, attached, "%s is a partition", name)
	}
	var beyond bool
	require.NoError(t, h.pool.Unwrap().QueryRow(ctx, `SELECT to_regclass('queue_events_203202') IS NOT NULL`).Scan(&beyond))
	assert.False(t, beyond, "no more than two months ahead")

	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return events.AppendEvent(ctx, tx, h.tenantA, ports.QueueEvent{Kind: ports.EventFull, OccurredAt: at})
	}))
	var partition string
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT tableoid::regclass::text FROM queue_events WHERE event = 'FULL'`).Scan(&partition)
	}))
	assert.Equal(t, "queue_events_203111", partition, "the event lands in its month")
}
