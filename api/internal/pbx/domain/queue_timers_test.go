package domain_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

// Task 4.3: the dispatcher tick's timers, pure. PlanWaitTimers applies the
// tick rows of the LLD-03 §3.3.2 order table (max wait, leave-empty), then
// the announcements, to each waiting caller.

func timerQueue() domain.QueueConfig {
	q := domain.DefaultQueueConfig()
	q.Name = "Support"
	q.Overflow = &domain.FlowDestination{Kind: domain.FlowDestHangup}
	q.JoinWhen = domain.JoinAlways
	return q
}

func timedEntry(status domain.EntryStatus, entered time.Time) domain.TimedEntry {
	return domain.TimedEntry{View: domain.EntryView{ID: uuid.New(), Status: status, EnteredAt: entered}}
}

func memberIn(state domain.AgentState) domain.MemberSnapshot {
	return domain.MemberSnapshot{Enabled: true, Agent: domain.AgentSnapshot{State: state}}
}

// Staffed is the members logged in and not NotReady (LLD-03 EWT); a
// disabled membership counts for nobody.
func TestStaffedMembers_LoggedInNotNotReadyEnabledOnly(t *testing.T) {
	disabled := memberIn(domain.AgentReady)
	disabled.Enabled = false
	members := []domain.MemberSnapshot{
		memberIn(domain.AgentReady), memberIn(domain.AgentBusy), memberIn(domain.AgentWrapUp), memberIn(domain.AgentReserved),
		memberIn(domain.AgentNotReady), memberIn(domain.AgentLoggedOut), disabled,
	}
	assert.Equal(t, 4, domain.StaffedMembers(members))
	assert.Zero(t, domain.StaffedMembers(nil))
}

// The position and EWT announcement uses the caller's rank among the
// callers still holding (waiting or ringing, in dispatch order) and the
// estimate from the handling samples and the staffed members.
func TestPlanWaitTimers_AnnouncesPositionAndEstimate(t *testing.T) {
	q := timerQueue()
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	connected := timedEntry(domain.EntryConnected, now.Add(-5*time.Minute))
	ringing := timedEntry(domain.EntryOffered, now.Add(-time.Minute))
	first := timedEntry(domain.EntryWaiting, now.Add(-30*time.Second))
	second := timedEntry(domain.EntryWaiting, now.Add(-5*time.Second)) // not yet due
	members := []domain.MemberSnapshot{memberIn(domain.AgentBusy), memberIn(domain.AgentBusy)}

	got := domain.PlanWaitTimers(q, []domain.TimedEntry{connected, ringing, first, second}, members, samplesOf(5, secs(120)), now)
	require.Len(t, got, 1, "only the entry past announce_first_seconds hears one")
	assert.Equal(t, first.View.ID, got[0].EntryID)
	assert.Nil(t, got[0].Exit)
	require.NotNil(t, got[0].Announcement)
	assert.Equal(t, domain.AnnouncementPositionWait, got[0].Announcement.Kind)
	// Position 2 (the ringing caller is ahead); EWT ceil(2 × 120 s / 2) = 2 min.
	assert.Equal(t, "You are caller number 2. Your expected wait is about 2 minutes", got[0].Announcement.Text)
}

// Too few samples, or nobody staffed, leave the estimate unknown: the
// position alone is spoken.
func TestPlanWaitTimers_UnknownEstimateSpeaksPositionOnly(t *testing.T) {
	q := timerQueue()
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	e := timedEntry(domain.EntryWaiting, now.Add(-20*time.Second))
	got := domain.PlanWaitTimers(q, []domain.TimedEntry{e}, []domain.MemberSnapshot{memberIn(domain.AgentReady)}, samplesOf(4, secs(60)), now)
	require.Len(t, got, 1)
	assert.Equal(t, "You are caller number 1", got[0].Announcement.Text)

	got = domain.PlanWaitTimers(q, []domain.TimedEntry{e}, []domain.MemberSnapshot{memberIn(domain.AgentNotReady)}, samplesOf(5, secs(60)), now)
	require.Len(t, got, 1)
	assert.Equal(t, "You are caller number 1", got[0].Announcement.Text, "nobody staffed")
}

// The last announcement times come from the entry: one played 20 s ago
// with a 60 s repeat is not due again.
func TestPlanWaitTimers_HistorySpacesRepeats(t *testing.T) {
	q := timerQueue()
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	q.LeaveWhen = domain.LeaveNever
	e := timedEntry(domain.EntryWaiting, now.Add(-40*time.Second))
	e.History.LastAnnouncedAt = now.Add(-20 * time.Second)
	assert.Empty(t, domain.PlanWaitTimers(q, []domain.TimedEntry{e}, nil, nil, now))
	e.History.LastAnnouncedAt = now.Add(-61 * time.Second)
	assert.Len(t, domain.PlanWaitTimers(q, []domain.TimedEntry{e}, nil, nil, now), 1)
}

// Order table: an exit beats an announcement, and the exiting caller no
// longer counts in the others' positions. Max wait goes to the overflow
// destination; an offered entry is never exited mid-ring.
func TestPlanWaitTimers_ExitBeatsAnnouncementAndLeavesTheRanking(t *testing.T) {
	q := timerQueue()
	q.MaxWaitSeconds = 60
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	ringingLong := timedEntry(domain.EntryOffered, now.Add(-2*time.Minute))
	expired := timedEntry(domain.EntryWaiting, now.Add(-61*time.Second))
	waiting := timedEntry(domain.EntryWaiting, now.Add(-20*time.Second))
	members := []domain.MemberSnapshot{memberIn(domain.AgentBusy)}

	got := domain.PlanWaitTimers(q, []domain.TimedEntry{ringingLong, expired, waiting}, members, nil, now)
	require.Len(t, got, 2)
	assert.Equal(t, expired.View.ID, got[0].EntryID)
	require.NotNil(t, got[0].Exit)
	assert.Nil(t, got[0].Announcement)
	assert.Equal(t, domain.EndReasonMaxWait, got[0].Exit.Reason)
	assert.Equal(t, domain.EntryEventExitWithTimeout, got[0].Exit.Event)
	assert.Equal(t, q.Overflow, got[0].Exit.Destination)

	assert.Equal(t, waiting.View.ID, got[1].EntryID)
	require.NotNil(t, got[1].Announcement)
	assert.Equal(t, "You are caller number 2", got[1].Announcement.Text, "behind the ringing caller only")
}

// Leave-empty: with every member logged out the caller leaves for the
// no-agents destination once the grace has run from the later of the
// last logout and the caller's entry.
func TestPlanWaitTimers_LeaveEmptyAfterGraceFromLastLogout(t *testing.T) {
	q := timerQueue()
	q.NoAgents = &domain.FlowDestination{Kind: domain.FlowDestHangup, Ref: "closed"}
	now := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	e := timedEntry(domain.EntryWaiting, now.Add(-5*time.Minute))
	e.History.LastAnnouncedAt = now.Add(-5 * time.Second) // keeps announcements out of the way
	out := memberIn(domain.AgentLoggedOut)
	out.StateSince = now.Add(-29 * time.Second)

	assert.Empty(t, domain.PlanWaitTimers(q, []domain.TimedEntry{e}, []domain.MemberSnapshot{out}, nil, now), "inside the grace")
	out.StateSince = now.Add(-30 * time.Second)
	got := domain.PlanWaitTimers(q, []domain.TimedEntry{e}, []domain.MemberSnapshot{out}, nil, now)
	require.Len(t, got, 1)
	require.NotNil(t, got[0].Exit)
	assert.Equal(t, domain.EndReasonLeaveEmpty, got[0].Exit.Reason)
	assert.Equal(t, domain.EntryEventExitEmpty, got[0].Exit.Event)
	assert.Equal(t, q.NoAgents, got[0].Exit.Destination)
}

// Announcement handling samples are talk time plus the queue's wrap-up
// (design D6).
func TestHandlingTimes_TalkPlusWrapUp(t *testing.T) {
	assert.Equal(t, []time.Duration{secs(75), secs(135)}, domain.HandlingTimes([]time.Duration{secs(60), secs(120)}, 15))
	assert.Empty(t, domain.HandlingTimes(nil, 15))
}
