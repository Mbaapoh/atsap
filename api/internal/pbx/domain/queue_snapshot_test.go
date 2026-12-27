package domain_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
	shareddomain "atsap-api/internal/shared/domain"
)

// Task 5.1 (design D8): BuildQueueSnapshot is the pure status of one
// queue. Holding callers (waiting or offered) are ranked as the dispatcher
// claims them, priority first, then join time; connected and ended entries
// are left out. Waits run from the injected clock; every member agent is
// counted by state, enabled or not.

func snapshotCaller(status domain.EntryStatus, priority int, entered time.Time, number string) domain.SnapshotCaller {
	return domain.SnapshotCaller{
		View:         domain.EntryView{ID: uuid.New(), Status: status, Priority: priority, EnteredAt: entered},
		CallerNumber: number,
	}
}

func snapshotMember(position int, enabled bool, state domain.AgentState, reason string) domain.SnapshotMember {
	return domain.SnapshotMember{
		Member: domain.MemberSnapshot{
			PrincipalID: shareddomain.NewPrincipalID(), Position: position, Enabled: enabled,
			Agent:      domain.AgentSnapshot{State: state, Reason: reason},
			StateSince: time.Date(2026, 12, 27, 9, 0, position, 0, time.UTC),
		},
		DisplayName: "Agent " + string(rune('A'+position)),
		ReasonLabel: "Label " + reason,
	}
}

func TestBuildQueueSnapshot_CountsPositionsWaits(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	queueID := uuid.New()
	oldLow := snapshotCaller(domain.EntryWaiting, 0, now.Add(-90*time.Second), "+237670000001")
	newHigh := snapshotCaller(domain.EntryOffered, 5, now.Add(-10*time.Second), "")
	oldHigh := snapshotCaller(domain.EntryWaiting, 5, now.Add(-40*time.Second), "+237670000002")
	connected := snapshotCaller(domain.EntryConnected, 9, now.Add(-300*time.Second), "+237670000003")
	ended := snapshotCaller(domain.EntryAbandoned, 9, now.Add(-500*time.Second), "+237670000004")
	future := snapshotCaller(domain.EntryWaiting, 0, now.Add(2*time.Second), "+237670000005") // clock skew

	members := []domain.SnapshotMember{
		snapshotMember(3, true, domain.AgentNotReady, "LUNCH"),
		snapshotMember(1, true, domain.AgentReady, ""),
		snapshotMember(2, false, domain.AgentBusy, ""),
		snapshotMember(4, true, domain.AgentReady, "stale"),
		snapshotMember(5, true, domain.AgentLoggedOut, ""),
	}
	members[3].Member.Agent.PendingState = domain.AgentNotReady

	snap := domain.BuildQueueSnapshot(queueID, "Support",
		[]domain.SnapshotCaller{oldLow, newHigh, connected, future, oldHigh, ended}, members, now)

	assert.Equal(t, queueID, snap.QueueID)
	assert.Equal(t, "Support", snap.Name)
	assert.Equal(t, now, snap.GeneratedAt)
	assert.Equal(t, 4, snap.Waiting, "waiting and offered callers hold; connected and ended do not")
	assert.Equal(t, 90*time.Second, snap.LongestWait)

	require.Len(t, snap.Entries, 4)
	want := []struct {
		id     uuid.UUID
		waited time.Duration
	}{{oldHigh.View.ID, 40 * time.Second}, {newHigh.View.ID, 10 * time.Second}, {oldLow.View.ID, 90 * time.Second}, {future.View.ID, 0}}
	for i, w := range want {
		e := snap.Entries[i]
		assert.Equal(t, w.id, e.EntryID, "position %d: priority first, then join time", i+1)
		assert.Equal(t, i+1, e.Position)
		assert.Equal(t, w.waited, e.Waited, "position %d: waits never run negative", i+1)
	}
	assert.Equal(t, domain.EntryOffered, snap.Entries[1].Status)
	assert.Equal(t, 5, snap.Entries[1].Priority)
	assert.Empty(t, snap.Entries[1].CallerNumber, "a withheld caller ID stays empty")
	assert.Equal(t, "+237670000001", snap.Entries[2].CallerNumber)

	assert.Equal(t, map[domain.AgentState]int{
		domain.AgentReady: 2, domain.AgentBusy: 1, domain.AgentNotReady: 1, domain.AgentLoggedOut: 1,
	}, snap.AgentsByState, "every member counts, the disabled one too")

	require.Len(t, snap.Agents, 5)
	for i, a := range snap.Agents {
		assert.Equal(t, members[indexOfPosition(members, i+1)].Member.PrincipalID, a.PrincipalID, "ordered by member position")
	}
	notReady := snap.Agents[2]
	assert.Equal(t, domain.AgentNotReady, notReady.State)
	assert.Equal(t, "LUNCH", notReady.ReasonCode)
	assert.Equal(t, "Label LUNCH", notReady.ReasonLabel)
	assert.Equal(t, members[0].DisplayName, notReady.DisplayName)
	assert.Equal(t, members[0].Member.StateSince, notReady.StateSince)
	assert.True(t, notReady.Enabled)
	assert.False(t, snap.Agents[1].Enabled, "the disabled membership shows as such")
	ready := snap.Agents[3]
	assert.Empty(t, ready.ReasonCode, "a reason shows only in Not ready")
	assert.Empty(t, ready.ReasonLabel)
	assert.Equal(t, domain.AgentNotReady, ready.PendingState)
}

func indexOfPosition(members []domain.SnapshotMember, position int) int {
	for i, m := range members {
		if m.Member.Position == position {
			return i
		}
	}
	return -1
}

// An empty queue is a zero snapshot, with empty (not nil-panicking) lists.
func TestBuildQueueSnapshot_EmptyQueue(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	snap := domain.BuildQueueSnapshot(uuid.New(), "Sales", nil, nil, now)
	assert.Zero(t, snap.Waiting)
	assert.Zero(t, snap.LongestWait)
	assert.Empty(t, snap.Entries)
	assert.Empty(t, snap.Agents)
	assert.Empty(t, snap.AgentsByState)
}

// Equal priority and join time fall back to the entry id, as the store's
// ORDER BY priority DESC, entered_at, id does, so positions are stable
// between two polls.
func TestBuildQueueSnapshot_TiesBreakOnEntryID(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	at := now.Add(-5 * time.Second)
	a := snapshotCaller(domain.EntryWaiting, 1, at, "")
	b := snapshotCaller(domain.EntryWaiting, 1, at, "")
	first, second := a, b
	if b.View.ID.String() < a.View.ID.String() {
		first, second = b, a
	}
	for _, order := range [][]domain.SnapshotCaller{{a, b}, {b, a}} {
		snap := domain.BuildQueueSnapshot(uuid.New(), "Q", order, nil, now)
		require.Len(t, snap.Entries, 2)
		assert.Equal(t, first.View.ID, snap.Entries[0].EntryID)
		assert.Equal(t, second.View.ID, snap.Entries[1].EntryID)
	}
}
