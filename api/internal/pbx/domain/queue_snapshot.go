package domain

import (
	"cmp"
	"slices"
	"time"

	"github.com/google/uuid"

	shareddomain "atsap-api/internal/shared/domain"
)

// SnapshotCaller is an open queue entry as the status snapshot reads it:
// the entry's view and the caller ID as received (empty when withheld).
type SnapshotCaller struct {
	View         EntryView
	CallerNumber string
}

// SnapshotMember is a queue member with its agent row (Member) and the
// names the console shows: the person's display name and the label of the
// agent's reason, both resolved by the caller.
type SnapshotMember struct {
	Member      MemberSnapshot
	DisplayName string
	ReasonLabel string
}

// QueueSnapshotEntry is one holding caller: Position 1 is offered next.
type QueueSnapshotEntry struct {
	EntryID      uuid.UUID
	Position     int
	Waited       time.Duration
	CallerNumber string
	Status       EntryStatus
	Priority     int
}

// QueueSnapshotAgent is one member agent's state as the queue sees it.
// ReasonCode and ReasonLabel are set only in NotReady.
type QueueSnapshotAgent struct {
	PrincipalID  shareddomain.PrincipalID
	DisplayName  string
	State        AgentState
	ReasonCode   string
	ReasonLabel  string
	StateSince   time.Time
	PendingState AgentState
	Enabled      bool
}

// QueueSnapshot is one queue's status at GeneratedAt (pbx-queues design
// D8): derived, never stored, with no "today" figures and no engine
// identifier.
type QueueSnapshot struct {
	QueueID       uuid.UUID
	Name          string
	GeneratedAt   time.Time
	Waiting       int
	LongestWait   time.Duration
	AgentsByState map[AgentState]int
	Entries       []QueueSnapshotEntry
	Agents        []QueueSnapshotAgent
}

// BuildQueueSnapshot is the status of one queue at now (design D8, LLD-03
// §3.3.4 subset). The holding callers (waiting or offered; connected
// callers show as their agent's Busy) are ranked as the dispatcher claims
// them: priority first (higher first), then join time, then entry id, the
// store's dispatch order. A wait runs from the caller's join to now and
// never below zero. Every member agent is counted by state, enabled or
// not, and listed by member position.
func BuildQueueSnapshot(queueID uuid.UUID, name string, callers []SnapshotCaller, members []SnapshotMember, now time.Time) QueueSnapshot {
	snap := QueueSnapshot{
		QueueID: queueID, Name: name, GeneratedAt: now,
		AgentsByState: map[AgentState]int{},
		Entries:       []QueueSnapshotEntry{},
		Agents:        []QueueSnapshotAgent{},
	}
	holding := make([]SnapshotCaller, 0, len(callers))
	for _, c := range callers {
		if c.View.Status == EntryWaiting || c.View.Status == EntryOffered {
			holding = append(holding, c)
		}
	}
	slices.SortStableFunc(holding, dispatchOrder)
	for i, c := range holding {
		waited := max(now.Sub(c.View.EnteredAt), 0)
		snap.LongestWait = max(snap.LongestWait, waited)
		snap.Entries = append(snap.Entries, QueueSnapshotEntry{
			EntryID: c.View.ID, Position: i + 1, Waited: waited, CallerNumber: c.CallerNumber,
			Status: c.View.Status, Priority: c.View.Priority,
		})
	}
	snap.Waiting = len(snap.Entries)

	ordered := slices.Clone(members)
	slices.SortStableFunc(ordered, func(a, b SnapshotMember) int { return cmp.Compare(a.Member.Position, b.Member.Position) })
	for _, m := range ordered {
		a := m.Member.Agent
		snap.AgentsByState[a.State]++
		row := QueueSnapshotAgent{
			PrincipalID: m.Member.PrincipalID, DisplayName: m.DisplayName, State: a.State,
			StateSince: m.Member.StateSince, PendingState: a.PendingState, Enabled: m.Member.Enabled,
		}
		if a.State == AgentNotReady {
			row.ReasonCode, row.ReasonLabel = a.Reason, m.ReasonLabel
		}
		snap.Agents = append(snap.Agents, row)
	}
	return snap
}

// dispatchOrder ranks two holding callers: higher priority, then earlier
// join, then entry id (ORDER BY priority DESC, entered_at, id).
func dispatchOrder(a, b SnapshotCaller) int {
	if c := cmp.Compare(b.View.Priority, a.View.Priority); c != 0 {
		return c
	}
	if c := a.View.EnteredAt.Compare(b.View.EnteredAt); c != 0 {
		return c
	}
	return cmp.Compare(a.View.ID.String(), b.View.ID.String())
}
