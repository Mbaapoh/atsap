//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbxdomain "atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpostgres "atsap-api/internal/pbx/postgres"
)

// Task 3.5: the dispatcher manager's one cross-tenant read (D-101, the
// 0016 pattern): the enabled queues of every tenant, ids only. The flag is
// cleared afterwards, so the same transaction sees no queue without a
// tenant set.
func TestDispatchSessions_CandidatesEnabledQueuesAcrossTenantsIdsOnly(t *testing.T) {
	h := newQueueHarness(t)
	a := h.createQueue(t, h.tenantA, queueConfig("Sales"))
	b := h.createQueue(t, h.tenantB, queueConfig("Support"))
	off := queueConfig("Closed")
	off.Enabled = false
	h.createQueue(t, h.tenantA, off)

	got, err := pbxpostgres.NewDispatchSessions(h.pool).DispatchCandidates(context.Background())
	require.NoError(t, err)
	assert.ElementsMatch(t, []ports.DispatchQueue{{TenantID: h.tenantA, QueueID: a}, {TenantID: h.tenantB, QueueID: b}}, got,
		"enabled queues of both tenants; a disabled queue is not dispatched")

	var after int
	require.NoError(t, pgx.BeginFunc(context.Background(), h.pool.Unwrap(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(context.Background(), `SELECT count(*) FROM queue_dispatch_candidates()`); err != nil {
			return err
		}
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM queues`).Scan(&after)
	}))
	assert.Zero(t, after, "the flag does not outlive the function")
}

// LLD-03 §3.3.1 item 5: one session holds a queue's lock; it is free
// again once that session closes. A session's transactions run under the
// queue's tenant.
func TestDispatchSessions_OneLockPerQueueReleasedOnClose(t *testing.T) {
	h := newQueueHarness(t)
	ctx := context.Background()
	q := ports.DispatchQueue{TenantID: h.tenantA, QueueID: h.createQueue(t, h.tenantA, queueConfig("Sales"))}
	other := ports.DispatchQueue{TenantID: h.tenantB, QueueID: h.createQueue(t, h.tenantB, queueConfig("Sales"))}
	sessions := pbxpostgres.NewDispatchSessions(h.pool)

	first, ok, err := sessions.TryLockQueue(ctx, q)
	require.NoError(t, err)
	require.True(t, ok)
	_, ok, err = sessions.TryLockQueue(ctx, q)
	require.NoError(t, err)
	assert.False(t, ok, "a second session does not get the lock")
	third, ok, err := sessions.TryLockQueue(ctx, other)
	require.NoError(t, err)
	assert.True(t, ok, "another queue's lock is its own")
	third.Close()

	var seen int
	require.NoError(t, first.InTenant(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM queues`).Scan(&seen)
	}))
	assert.Equal(t, 1, seen, "the session's transaction sees its tenant's queue only")
	require.NoError(t, first.Ping(ctx))

	first.Close()
	again, ok, err := sessions.TryLockQueue(ctx, q)
	require.NoError(t, err)
	assert.True(t, ok, "released on close")
	again.Close()
}

// The plan's member read: each member with its agent row, and whether it
// belongs to an enabled higher-weight queue with a waiting caller; the
// round-robin cursor round-trips without moving the queue's etag.
func TestDispatchStore_MembersAndRoundRobinCursor(t *testing.T) {
	h := newQueueHarness(t)
	low := queueConfig("Low")
	q := h.createQueue(t, h.tenantA, low)
	high := queueConfig("High")
	high.Weight = 5
	hq := h.createQueue(t, h.tenantA, high)

	ana, ben := h.member(t, h.tenantA), h.member(t, h.tenantA)
	require.NoError(t, h.addMember(t, h.tenantA, q, ports.QueueMemberRecord{PrincipalID: ana, Position: 1, Penalty: 2, Enabled: true}))
	require.NoError(t, h.addMember(t, h.tenantA, q, ports.QueueMemberRecord{PrincipalID: ben, Position: 2, Enabled: false}))
	require.NoError(t, h.addMember(t, h.tenantA, hq, ports.QueueMemberRecord{PrincipalID: ana, Position: 1, Enabled: true}))
	ext := h.extension(t, h.tenantA, "1001")
	h.login(t, h.tenantA, ana, ext)
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := pbxpostgres.NewQueueEntryStore().JoinEntry(ctx, tx, h.tenantA, ports.QueueEntry{
			EntryView: pbxdomain.EntryView{ID: uuid.New()}, QueueID: hq, CallID: uuid.New()})
		return err
	}))

	store := pbxpostgres.NewDispatchStore()
	var members []pbxdomain.MemberSnapshot
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		members, err = store.DispatchMembers(ctx, tx, h.tenantA, q, low.Weight)
		return err
	}))
	require.Len(t, members, 2)
	assert.Equal(t, ana, members[0].PrincipalID)
	assert.Equal(t, 1, members[0].Position)
	assert.Equal(t, 2, members[0].Penalty)
	assert.True(t, members[0].Enabled)
	assert.Equal(t, pbxdomain.AgentReady, members[0].Agent.State)
	assert.Equal(t, ext, members[0].Agent.ExtensionID)
	assert.False(t, members[0].StateSince.IsZero())
	assert.False(t, members[0].InCampaign)
	assert.True(t, members[0].HigherWeightWaiting, "a member of a heavier queue with a caller waiting")
	assert.Equal(t, ben, members[1].PrincipalID)
	assert.False(t, members[1].Enabled)
	assert.False(t, members[1].HigherWeightWaiting)

	before, err := h.getQueue(t, h.tenantA, q)
	require.NoError(t, err)
	var pos int
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		if err := store.SetRoundRobinCursor(ctx, tx, h.tenantA, q, 2); err != nil {
			return err
		}
		var err error
		pos, err = store.RoundRobinCursor(ctx, tx, h.tenantA, q)
		return err
	}))
	assert.Equal(t, 2, pos)
	after, err := h.getQueue(t, h.tenantA, q)
	require.NoError(t, err)
	assert.Equal(t, before.Version, after.Version, "the cursor is not configuration: the etag stays valid")

	require.ErrorIs(t, h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		return store.SetRoundRobinCursor(ctx, tx, h.tenantB, q, 1)
	}), ports.ErrNotFound, "another tenant's queue is not found")
}
