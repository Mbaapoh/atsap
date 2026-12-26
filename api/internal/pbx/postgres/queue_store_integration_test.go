//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbxdomain "atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpostgres "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// queueHarness adds the queue store to the agent harness: members are
// agent profiles (queue_members references agents).
type queueHarness struct {
	agentHarness
	queues *pbxpostgres.QueueStore
}

func newQueueHarness(t *testing.T) queueHarness {
	t.Helper()
	return queueHarness{agentHarness: newAgentHarness(t), queues: pbxpostgres.NewQueueStore()}
}

func queueConfig(name string) pbxdomain.QueueConfig {
	c := pbxdomain.DefaultQueueConfig()
	c.Name = name
	c.Overflow = &pbxdomain.FlowDestination{Kind: pbxdomain.FlowDestHangup}
	return c
}

func (h queueHarness) createQueue(t *testing.T, tenant shareddomain.TenantID, cfg pbxdomain.QueueConfig) uuid.UUID {
	t.Helper()
	id := uuid.New()
	require.NoError(t, h.run(tenant, func(ctx context.Context, tx pgx.Tx) error {
		return h.queues.CreateQueue(ctx, tx, tenant, ports.QueueRecord{ID: id, Config: cfg})
	}))
	return id
}

func (h queueHarness) getQueue(t *testing.T, tenant shareddomain.TenantID, id uuid.UUID) (ports.QueueRecord, error) {
	t.Helper()
	var q ports.QueueRecord
	err := h.run(tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		q, err = h.queues.GetQueue(ctx, tx, tenant, id)
		return err
	})
	return q, err
}

func (h queueHarness) member(t *testing.T, tenant shareddomain.TenantID) shareddomain.PrincipalID {
	t.Helper()
	p := h.principal(t, tenant)
	require.NoError(t, h.ensure(t, tenant, p))
	return p
}

func (h queueHarness) addMember(t *testing.T, tenant shareddomain.TenantID, q uuid.UUID, m ports.QueueMemberRecord) error {
	t.Helper()
	return h.run(tenant, func(ctx context.Context, tx pgx.Tx) error {
		return h.queues.AddMember(ctx, tx, tenant, q, m)
	})
}

// Design D3: every kept column, the three destinations and the members
// round-trip; reads carry the member count.
func TestQueueStore_RoundTrip(t *testing.T) {
	h := newQueueHarness(t)
	other := uuid.New()
	cfg := queueConfig("Support")
	cfg.Number = "600"
	cfg.Strategy = pbxdomain.StrategyRoundRobin
	cfg.Weight, cfg.RingSeconds, cfg.RetrySeconds, cfg.RingInUse = 3, 20, 7, true
	cfg.AutopauseAfterMissed, cfg.WrapUpSeconds, cfg.MaxWaitSeconds, cfg.MaxWaiting = 4, 30, 900, 10
	cfg.JoinWhen, cfg.LeaveWhen, cfg.LeaveGraceSeconds = pbxdomain.JoinReady, pbxdomain.LeaveNever, 45
	cfg.NoAgents = &pbxdomain.FlowDestination{Kind: pbxdomain.FlowDestQueue, Ref: pbxdomain.QueueRef{QueueID: other, Priority: 2}.String()}
	cfg.Full = &pbxdomain.FlowDestination{Kind: pbxdomain.FlowDestExternal, Ref: "+237670000000"}
	cfg.JoinPrompt, cfg.PeriodicPrompt, cfg.AgentAnnouncePrompt = "sound:welcome", "sound:periodic", "sound:agent"
	cfg.AnnounceMode, cfg.AnnounceFirstSeconds, cfg.AnnounceEverySeconds, cfg.PeriodicEverySeconds = pbxdomain.AnnouncePosition, 10, 0, 90
	cfg.SLThresholdSeconds, cfg.ShortAbandonSeconds, cfg.Enabled = 30, 8, false
	id := h.createQueue(t, h.tenantA, cfg)

	got, err := h.getQueue(t, h.tenantA, id)
	require.NoError(t, err)
	assert.Equal(t, id, got.ID)
	assert.Equal(t, cfg, got.Config)
	assert.EqualValues(t, 1, got.Version)
	assert.Zero(t, got.MemberCount)

	a, b := h.member(t, h.tenantA), h.member(t, h.tenantA)
	require.NoError(t, h.addMember(t, h.tenantA, id, ports.QueueMemberRecord{PrincipalID: a, Position: 2, Penalty: 1, Enabled: true}))
	require.NoError(t, h.addMember(t, h.tenantA, id, ports.QueueMemberRecord{PrincipalID: b, Position: 1, Penalty: 0}))
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		members, err := h.queues.ListMembers(ctx, tx, h.tenantA, id)
		require.NoError(t, err)
		assert.Equal(t, []ports.QueueMemberRecord{
			{PrincipalID: b, Position: 1, Penalty: 0},
			{PrincipalID: a, Position: 2, Penalty: 1, Enabled: true},
		}, members, "ordered by position")
		list, err := h.queues.ListQueues(ctx, tx, h.tenantA)
		require.NoError(t, err)
		require.Len(t, list, 1)
		assert.Equal(t, 2, list[0].MemberCount)
		m, err := h.queues.GetMember(ctx, tx, h.tenantA, id, a)
		require.NoError(t, err)
		assert.Equal(t, 2, m.Position)
		queues, err := h.queues.MemberQueues(ctx, tx, h.tenantA, a)
		require.NoError(t, err)
		assert.Equal(t, []string{id.String()}, queues)
		waiting, err := h.queues.WaitingCallers(ctx, tx, h.tenantA, id)
		require.NoError(t, err)
		assert.Zero(t, waiting, "no entries before task 3.2")

		require.NoError(t, h.queues.UpdateMember(ctx, tx, h.tenantA, id, ports.QueueMemberRecord{PrincipalID: a, Position: 3, Penalty: 9}))
		m, err = h.queues.GetMember(ctx, tx, h.tenantA, id, a)
		require.NoError(t, err)
		assert.Equal(t, ports.QueueMemberRecord{PrincipalID: a, Position: 3, Penalty: 9}, m)
		require.NoError(t, h.queues.RemoveMember(ctx, tx, h.tenantA, id, a))
		_, err = h.queues.GetMember(ctx, tx, h.tenantA, id, a)
		assert.ErrorIs(t, err, ports.ErrNotFound)
		assert.ErrorIs(t, h.queues.RemoveMember(ctx, tx, h.tenantA, id, a), ports.ErrNotFound)
		queues, err = h.queues.MemberQueues(ctx, tx, h.tenantA, a)
		require.NoError(t, err)
		assert.Empty(t, queues)
		return nil
	}))

	// Delete cascades to members; the agent profile stays.
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.queues.DeleteQueue(ctx, tx, h.tenantA, id)
	}))
	_, err = h.getQueue(t, h.tenantA, id)
	assert.ErrorIs(t, err, ports.ErrNotFound)
	_, err = h.get(t, h.tenantA, b)
	assert.NoError(t, err, "the agent profile outlives the queue")
	assert.ErrorIs(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.queues.DeleteQueue(ctx, tx, h.tenantA, id)
	}), ports.ErrNotFound)
}

// Scenario "Concurrent edits are detected": an update at a stale version
// changes nothing and is ErrQueueStale; the current one bumps the version.
func TestQueueStore_StaleEtagAborted(t *testing.T) {
	h := newQueueHarness(t)
	id := h.createQueue(t, h.tenantA, queueConfig("Support"))

	first := queueConfig("Support desk")
	var v int64
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		v, err = h.queues.UpdateQueue(ctx, tx, h.tenantA, id, first, 1)
		return err
	}))
	assert.EqualValues(t, 2, v)

	err := h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := h.queues.UpdateQueue(ctx, tx, h.tenantA, id, queueConfig("Late"), 1)
		return err
	})
	assert.ErrorIs(t, err, ports.ErrQueueStale)
	got, err := h.getQueue(t, h.tenantA, id)
	require.NoError(t, err)
	assert.Equal(t, "Support desk", got.Config.Name, "the stale save changed nothing")
	assert.EqualValues(t, 2, got.Version)

	err = h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := h.queues.UpdateQueue(ctx, tx, h.tenantA, uuid.New(), first, 1)
		return err
	})
	assert.ErrorIs(t, err, ports.ErrNotFound, "a missing queue is not found, not stale")
}

// Names and numbers are unique per tenant, not globally.
func TestQueueStore_NameAndNumberUniquePerTenant(t *testing.T) {
	h := newQueueHarness(t)
	cfg := queueConfig("Support")
	cfg.Number = "600"
	h.createQueue(t, h.tenantA, cfg)

	for name, c := range map[string]pbxdomain.QueueConfig{
		"name":   func() pbxdomain.QueueConfig { c := queueConfig("Support"); return c }(),
		"number": func() pbxdomain.QueueConfig { c := queueConfig("Sales"); c.Number = "600"; return c }(),
	} {
		err := h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			return h.queues.CreateQueue(ctx, tx, h.tenantA, ports.QueueRecord{ID: uuid.New(), Config: c})
		})
		var taken *ports.QueueTakenError
		require.True(t, errors.As(err, &taken), "%s: %v", name, err)
		if name == "name" {
			assert.ErrorIs(t, err, ports.ErrQueueNameTaken)
			assert.Equal(t, "Support", taken.Value)
		} else {
			assert.ErrorIs(t, err, ports.ErrQueueNumberTaken)
			assert.Equal(t, "600", taken.Value)
		}
	}
	// Two queues without a number are fine; another tenant may reuse both.
	h.createQueue(t, h.tenantA, queueConfig("Sales"))
	h.createQueue(t, h.tenantA, queueConfig("Billing"))
	h.createQueue(t, h.tenantB, cfg)

	// An update onto another queue's name is refused the same way.
	sales := h.createQueue(t, h.tenantA, queueConfig("Returns"))
	err := h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := h.queues.UpdateQueue(ctx, tx, h.tenantA, sales, queueConfig("Support"), 1)
		return err
	})
	assert.ErrorIs(t, err, ports.ErrQueueNameTaken)
}

// One position per queue, one membership per principal, and the composite
// keys: a member must be the tenant's agent profile.
func TestQueueStore_OnePositionPerQueue(t *testing.T) {
	h := newQueueHarness(t)
	q := h.createQueue(t, h.tenantA, queueConfig("Support"))
	q2 := h.createQueue(t, h.tenantA, queueConfig("Sales"))
	a, b := h.member(t, h.tenantA), h.member(t, h.tenantA)
	require.NoError(t, h.addMember(t, h.tenantA, q, ports.QueueMemberRecord{PrincipalID: a, Position: 2, Enabled: true}))

	err := h.addMember(t, h.tenantA, q, ports.QueueMemberRecord{PrincipalID: b, Position: 2})
	var pos *ports.QueuePositionTakenError
	require.True(t, errors.As(err, &pos), "%v", err)
	assert.Equal(t, 2, pos.Position)

	assert.ErrorIs(t, h.addMember(t, h.tenantA, q, ports.QueueMemberRecord{PrincipalID: a, Position: 3}), ports.ErrQueueMemberExists)
	require.NoError(t, h.addMember(t, h.tenantA, q2, ports.QueueMemberRecord{PrincipalID: b, Position: 2}), "the same position in another queue")
	require.NoError(t, h.addMember(t, h.tenantA, q, ports.QueueMemberRecord{PrincipalID: b, Position: 1}))
	err = h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.queues.UpdateMember(ctx, tx, h.tenantA, q, ports.QueueMemberRecord{PrincipalID: b, Position: 2})
	})
	assert.ErrorIs(t, err, ports.ErrQueuePositionTaken)

	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		queues, err := h.queues.MemberQueues(ctx, tx, h.tenantA, b)
		assert.ElementsMatch(t, []string{q.String(), q2.String()}, queues)
		return err
	}))

	// A principal with no agent profile, and another tenant's agent, are
	// not found.
	noProfile := h.principal(t, h.tenantA)
	assert.ErrorIs(t, h.addMember(t, h.tenantA, q, ports.QueueMemberRecord{PrincipalID: noProfile, Position: 5}), ports.ErrNotFound)
	foreign := h.member(t, h.tenantB)
	assert.ErrorIs(t, h.addMember(t, h.tenantA, q, ports.QueueMemberRecord{PrincipalID: foreign, Position: 6}), ports.ErrNotFound)
	// Another tenant's queue is not found either.
	assert.ErrorIs(t, h.addMember(t, h.tenantB, q, ports.QueueMemberRecord{PrincipalID: foreign, Position: 7}), ports.ErrNotFound)
}

// Scenario "Queues are isolated per tenant": tenant B lists, reads,
// updates and deletes nothing of tenant A's, members included.
func TestQueueStore_RLSIsolatesTenants(t *testing.T) {
	h := newQueueHarness(t)
	q := h.createQueue(t, h.tenantA, queueConfig("Support"))
	a := h.member(t, h.tenantA)
	require.NoError(t, h.addMember(t, h.tenantA, q, ports.QueueMemberRecord{PrincipalID: a, Position: 1, Enabled: true}))

	require.NoError(t, h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		list, err := h.queues.ListQueues(ctx, tx, h.tenantB)
		require.NoError(t, err)
		assert.Empty(t, list, "list")
		_, err = h.queues.GetQueue(ctx, tx, h.tenantB, q)
		assert.ErrorIs(t, err, ports.ErrNotFound, "get")
		_, err = h.queues.GetQueueForUpdate(ctx, tx, h.tenantB, q)
		assert.ErrorIs(t, err, ports.ErrNotFound, "get for update")
		_, err = h.queues.GetQueueForKeyShare(ctx, tx, h.tenantB, q)
		assert.ErrorIs(t, err, ports.ErrNotFound, "get for key share")
		_, err = h.queues.UpdateQueue(ctx, tx, h.tenantB, q, queueConfig("Hijack"), 1)
		assert.ErrorIs(t, err, ports.ErrNotFound, "update")
		assert.ErrorIs(t, h.queues.DeleteQueue(ctx, tx, h.tenantB, q), ports.ErrNotFound, "delete")
		members, err := h.queues.ListMembers(ctx, tx, h.tenantB, q)
		require.NoError(t, err)
		assert.Empty(t, members, "members")
		_, err = h.queues.GetMember(ctx, tx, h.tenantB, q, a)
		assert.ErrorIs(t, err, ports.ErrNotFound, "member")
		assert.ErrorIs(t, h.queues.UpdateMember(ctx, tx, h.tenantB, q, ports.QueueMemberRecord{PrincipalID: a, Position: 2}), ports.ErrNotFound, "update member")
		assert.ErrorIs(t, h.queues.RemoveMember(ctx, tx, h.tenantB, q, a), ports.ErrNotFound, "remove member")
		queues, err := h.queues.MemberQueues(ctx, tx, h.tenantB, a)
		require.NoError(t, err)
		assert.Empty(t, queues, "memberships")
		return nil
	}))

	got, err := h.getQueue(t, h.tenantA, q)
	require.NoError(t, err)
	assert.Equal(t, "Support", got.Config.Name)
	assert.Equal(t, 1, got.MemberCount, "tenant A's queue and member are untouched")

	// FORCE RLS: even a raw statement on the app role outside a tenant
	// scope sees nothing.
	var n int
	require.NoError(t, h.pool.Unwrap().QueryRow(context.Background(), `SELECT count(*) FROM queues`).Scan(&n))
	assert.Zero(t, n)
	require.NoError(t, h.pool.Unwrap().QueryRow(context.Background(), `SELECT count(*) FROM queue_members`).Scan(&n))
	assert.Zero(t, n)
}
