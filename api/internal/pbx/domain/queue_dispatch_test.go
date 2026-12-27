package domain_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
	shareddomain "atsap-api/internal/shared/domain"
)

func entryID(n int) uuid.UUID {
	return uuid.MustParse(fmt.Sprintf("10000000-0000-0000-0000-%012d", n))
}

func waiting(n, priority int, waited time.Duration) domain.EntryView {
	return domain.EntryView{ID: entryID(n), Status: domain.EntryWaiting, Priority: priority, EnteredAt: t0.Add(-waited)}
}

func queueWith(s domain.QueueStrategy) domain.QueueConfig {
	q := validQueue()
	q.Strategy = s
	return q
}

func offerEntries(offers []domain.QueueOffer) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(offers))
	for _, o := range offers {
		out = append(out, o.EntryID)
	}
	return out
}

// Scenario "A higher-priority caller is offered first": priority DESC,
// then entered_at ASC.
func TestPlanDispatch_PriorityThenAge(t *testing.T) {
	entries := []domain.EntryView{
		waiting(1, 0, 5*time.Minute),
		waiting(2, 5, time.Minute),
		waiting(3, 0, 2*time.Minute),
		waiting(4, 5, 3*time.Minute),
	}
	q := queueWith(domain.StrategyLinear)

	// One agent: the oldest priority-5 caller gets them.
	offers := domain.PlanDispatch(q, 0, entries, []domain.MemberSnapshot{ready(1, 0)}, t0, 1)
	require.Len(t, offers, 1)
	assert.Equal(t, entryID(4), offers[0].EntryID)
	assert.Equal(t, pids(1), offers[0].Agents)

	// Four agents: every entry, in priority-then-age order, each offered
	// first to an agent no earlier entry was planned for.
	ms := []domain.MemberSnapshot{ready(1, 0), ready(2, 0), ready(3, 0), ready(4, 0)}
	offers = domain.PlanDispatch(q, 0, entries, ms, t0, 1)
	assert.Equal(t, []uuid.UUID{entryID(4), entryID(2), entryID(1), entryID(3)}, offerEntries(offers))
	assert.Equal(t, pids(1, 2, 3, 4), offers[0].Agents)
	assert.Equal(t, pids(2, 3, 4), offers[1].Agents)
	assert.Equal(t, pids(3, 4), offers[2].Agents)
	assert.Equal(t, pids(4), offers[3].Agents)

	// Same age and priority: the entry id breaks the tie, so a plan is stable.
	a, b := waiting(8, 0, time.Minute), waiting(7, 0, time.Minute)
	offers = domain.PlanDispatch(q, 0, []domain.EntryView{a, b}, ms, t0, 1)
	assert.Equal(t, []uuid.UUID{entryID(7), entryID(8)}, offerEntries(offers))
}

// One offer per entry: an entry already offered (an offer in flight) and
// a finished entry are not planned again; ineligible members are skipped.
func TestPlanDispatch_OneOfferPerEntryEligibleOnly(t *testing.T) {
	offered := waiting(1, 9, time.Hour)
	offered.Status = domain.EntryOffered
	connected := waiting(2, 9, time.Hour)
	connected.Status = domain.EntryConnected
	abandoned := waiting(3, 9, time.Hour)
	abandoned.Status = domain.EntryAbandoned
	open := waiting(4, 0, time.Second)

	notReady := ready(1, 0)
	notReady.Agent.State = domain.AgentNotReady
	inCall := ready(2, 0)
	inCall.InCall = true
	ok := ready(3, 1)

	offers := domain.PlanDispatch(queueWith(domain.StrategyLongestIdle), 0,
		[]domain.EntryView{offered, connected, abandoned, open}, []domain.MemberSnapshot{notReady, inCall, ok}, t0, 1)
	require.Len(t, offers, 1)
	assert.Equal(t, entryID(4), offers[0].EntryID)
	assert.Equal(t, pids(3), offers[0].Agents, "tier 1, because tier 0 has nobody eligible")
	assert.False(t, offers[0].RingAll)

	// Nobody eligible: no offer.
	assert.Empty(t, domain.PlanDispatch(queueWith(domain.StrategyLinear), 0, []domain.EntryView{open}, []domain.MemberSnapshot{notReady}, t0, 1))
	// Nobody waiting: no offer.
	assert.Empty(t, domain.PlanDispatch(queueWith(domain.StrategyLinear), 0, nil, []domain.MemberSnapshot{ok}, t0, 1))
}

// Ring all: one offer with every agent of the lowest tier; the next entry
// gets the agents left, so tier 1 rings for the second caller.
func TestPlanDispatch_RingAllOneOfferSeveralAgents(t *testing.T) {
	ms := []domain.MemberSnapshot{ready(1, 0), ready(2, 0), ready(3, 1)}
	offers := domain.PlanDispatch(queueWith(domain.StrategyRingAll), 0,
		[]domain.EntryView{waiting(1, 0, time.Minute), waiting(2, 0, time.Second), waiting(3, 0, 0)}, ms, t0, 1)
	require.Len(t, offers, 2)
	assert.True(t, offers[0].RingAll)
	assert.Equal(t, pids(1, 2), offers[0].Agents)
	assert.Equal(t, pids(3), offers[1].Agents)
}

// Round robin advances inside one plan: each offer starts after the
// position the previous offer was planned for.
func TestPlanDispatch_RoundRobinAdvancesWithinPlan(t *testing.T) {
	ms := []domain.MemberSnapshot{ready(1, 0), ready(2, 0), ready(3, 0)}
	offers := domain.PlanDispatch(queueWith(domain.StrategyRoundRobin), 1,
		[]domain.EntryView{waiting(1, 0, time.Minute), waiting(2, 0, time.Second)}, ms, t0, 1)
	require.Len(t, offers, 2)
	assert.Equal(t, pids(2, 3, 1), offers[0].Agents)
	assert.Equal(t, pids(3, 1), offers[1].Agents)
}

// Scenario "Random order is reproducible from its seed": each offer
// records the seed its order came from, and replaying it gives the order.
func TestPlanDispatch_RecordsSeedOnOffer(t *testing.T) {
	var ms []domain.MemberSnapshot
	for i := 1; i <= 6; i++ {
		ms = append(ms, ready(i, 0))
	}
	entries := []domain.EntryView{waiting(1, 0, time.Minute), waiting(2, 0, time.Second)}
	q := queueWith(domain.StrategyRandom)
	offers := domain.PlanDispatch(q, 0, entries, ms, t0, 99)
	require.Len(t, offers, 2)
	assert.NotEqual(t, offers[0].Seed, offers[1].Seed, "seeded per entry")

	// Replay the first offer from its recorded seed.
	assert.Equal(t, domain.SelectCandidates(domain.StrategyRandom, ms, 0, offers[0].Seed), offers[0].Agents)
	// The second offer drew from the agents the first did not take.
	var rest []domain.MemberSnapshot
	for _, m := range ms {
		if m.PrincipalID != offers[0].Agents[0] {
			rest = append(rest, m)
		}
	}
	assert.Equal(t, domain.SelectCandidates(domain.StrategyRandom, rest, 0, offers[1].Seed), offers[1].Agents)

	// Deterministic: the same inputs give the same plan.
	assert.Equal(t, offers, domain.PlanDispatch(q, 0, entries, ms, t0, 99))
	// The per-entry seed depends on the plan seed.
	other := domain.PlanDispatch(q, 0, entries, ms, t0, 100)
	assert.NotEqual(t, offers[0].Seed, other[0].Seed)
}

// An entry back from a missed offer is re-offered at once to another
// eligible agent; the agent it was just offered to waits retry_seconds.
func TestPlanDispatch_RetryWaitsForTheAgentWhoMissed(t *testing.T) {
	q := queueWith(domain.StrategyLinear)
	q.RetrySeconds = 5
	e := waiting(1, 0, time.Minute)
	e.LastOfferAt = t0.Add(-2 * time.Second)
	e.LastOfferedTo = pids(1)

	// Another agent is eligible: offered at once, without the one who missed.
	offers := domain.PlanDispatch(q, 0, []domain.EntryView{e}, []domain.MemberSnapshot{ready(1, 0), ready(2, 0)}, t0, 1)
	require.Len(t, offers, 1)
	assert.Equal(t, pids(2), offers[0].Agents)

	// Only the agent who missed: wait.
	assert.Empty(t, domain.PlanDispatch(q, 0, []domain.EntryView{e}, []domain.MemberSnapshot{ready(1, 0)}, t0, 1))

	// After retry_seconds the agent is offered again.
	offers = domain.PlanDispatch(q, 0, []domain.EntryView{e}, []domain.MemberSnapshot{ready(1, 0)}, t0.Add(3*time.Second), 1)
	require.Len(t, offers, 1)
	assert.Equal(t, pids(1), offers[0].Agents)

	// retry_seconds 0 retries at once.
	q.RetrySeconds = 0
	offers = domain.PlanDispatch(q, 0, []domain.EntryView{e}, []domain.MemberSnapshot{ready(1, 0)}, t0, 1)
	require.Len(t, offers, 1)

	// The planner does not modify its inputs.
	assert.Equal(t, []shareddomain.PrincipalID{pid(1)}, e.LastOfferedTo)
}
