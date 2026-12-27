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

// pid gives member n a stable, readable principal id.
func pid(n int) shareddomain.PrincipalID {
	return shareddomain.PrincipalID(uuid.MustParse(fmt.Sprintf("00000000-0000-0000-0000-%012d", n)))
}

// ready is an eligible member at position pos and penalty pen, logged in
// an hour ago and Ready for ten minutes, with no call since login.
func ready(pos, pen int) domain.MemberSnapshot {
	return domain.MemberSnapshot{
		PrincipalID: pid(pos),
		Position:    pos,
		Penalty:     pen,
		Enabled:     true,
		Registered:  true,
		StateSince:  t0.Add(-10 * time.Minute),
		Agent: domain.AgentSnapshot{
			State:       domain.AgentReady,
			ExtensionID: fmt.Sprintf("ext-%d", pos),
			LoggedInAt:  t0.Add(-time.Hour),
		},
	}
}

func pids(ns ...int) []shareddomain.PrincipalID {
	out := make([]shareddomain.PrincipalID, 0, len(ns))
	for _, n := range ns {
		out = append(out, pid(n))
	}
	return out
}

// Scenario "An agent already on a call is not offered", and every other
// eligibility rule of LLD-03 §3.3.
func TestEligible_ExcludesInUseCampaignPendingHigherWeightUnregistered(t *testing.T) {
	q := validQueue()
	cases := []struct {
		name   string
		mutate func(*domain.MemberSnapshot)
		inUse  bool // queue rings agents in use
		want   bool
	}{
		{name: "ready member", mutate: func(*domain.MemberSnapshot) {}, want: true},
		{name: "membership disabled", mutate: func(m *domain.MemberSnapshot) { m.Enabled = false }},
		{name: "logged out", mutate: func(m *domain.MemberSnapshot) { m.Agent.State = domain.AgentLoggedOut }},
		{name: "not ready", mutate: func(m *domain.MemberSnapshot) { m.Agent.State = domain.AgentNotReady }},
		{name: "reserved", mutate: func(m *domain.MemberSnapshot) { m.Agent.State = domain.AgentReserved }},
		{name: "busy", mutate: func(m *domain.MemberSnapshot) { m.Agent.State = domain.AgentBusy }},
		{name: "wrap-up", mutate: func(m *domain.MemberSnapshot) { m.Agent.State = domain.AgentWrapUp }},
		{name: "pending not ready", mutate: func(m *domain.MemberSnapshot) { m.Agent.PendingState = domain.AgentNotReady }},
		{name: "pending logout", mutate: func(m *domain.MemberSnapshot) { m.Agent.PendingState = domain.AgentLoggedOut }},
		{name: "in a campaign", mutate: func(m *domain.MemberSnapshot) { m.InCampaign = true }},
		{name: "no registered device", mutate: func(m *domain.MemberSnapshot) { m.Registered = false }},
		{name: "extension in a live call", mutate: func(m *domain.MemberSnapshot) { m.InCall = true }},
		{name: "extension in a live call, queue rings in use", mutate: func(m *domain.MemberSnapshot) { m.InCall = true }, inUse: true, want: true},
		{name: "higher-weight queue has a caller", mutate: func(m *domain.MemberSnapshot) { m.HigherWeightWaiting = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := ready(1, 0)
			tc.mutate(&m)
			cfg := q
			cfg.RingInUse = tc.inUse
			assert.Equal(t, tc.want, domain.Eligible(cfg, m))
		})
	}
}

// Scenario "Longest idle rings the agent idle longest".
func TestSelectCandidates_LongestIdle(t *testing.T) {
	a, b, c, d := ready(1, 0), ready(2, 0), ready(3, 0), ready(4, 0)
	a.Agent.LastCallEndedAt = t0.Add(-5 * time.Minute)  // ended latest
	b.Agent.LastCallEndedAt = t0.Add(-20 * time.Minute) // ended earliest
	// c and d took no call since login; the one Ready longer goes first.
	c.StateSince = t0.Add(-2 * time.Minute)
	d.StateSince = t0.Add(-30 * time.Minute)
	got := domain.SelectCandidates(domain.StrategyLongestIdle, []domain.MemberSnapshot{a, b, c, d}, 0, 1)
	assert.Equal(t, pids(4, 3, 2, 1), got)

	// A call that ended before this login counts as none since login.
	e := ready(5, 0)
	e.Agent.LastCallEndedAt = e.Agent.LoggedInAt.Add(-time.Minute)
	e.StateSince = t0.Add(-time.Minute)
	got = domain.SelectCandidates(domain.StrategyLongestIdle, []domain.MemberSnapshot{a, e}, 0, 1)
	assert.Equal(t, pids(5, 1), got)

	// Full tie: lower position first.
	got = domain.SelectCandidates(domain.StrategyLongestIdle, []domain.MemberSnapshot{ready(7, 0), ready(6, 0)}, 0, 1)
	assert.Equal(t, pids(6, 7), got)
}

// Scenario "Ring all rings every eligible agent and the first answer wins":
// every member of the lowest tier, at most 32, in position order.
func TestSelectCandidates_RingAllEveryEligibleUpTo32(t *testing.T) {
	got := domain.SelectCandidates(domain.StrategyRingAll, []domain.MemberSnapshot{ready(3, 0), ready(1, 0), ready(2, 1)}, 0, 1)
	assert.Equal(t, pids(1, 3), got)

	var many []domain.MemberSnapshot
	for i := 40; i >= 1; i-- {
		many = append(many, ready(i, 0))
	}
	got = domain.SelectCandidates(domain.StrategyRingAll, many, 0, 1)
	require.Len(t, got, domain.MaxRingAllLegs)
	assert.Equal(t, 32, domain.MaxRingAllLegs)
	assert.Equal(t, pid(1), got[0])
	assert.Equal(t, pid(32), got[31])
}

// Scenario "Round robin continues after the last agent offered".
func TestSelectCandidates_RoundRobinContinuesAndWraps(t *testing.T) {
	ms := []domain.MemberSnapshot{ready(1, 0), ready(2, 0), ready(3, 0)}
	cases := []struct {
		rrLast int
		want   []shareddomain.PrincipalID
	}{
		{rrLast: 0, want: pids(1, 2, 3)},
		{rrLast: 1, want: pids(2, 3, 1)},
		{rrLast: 2, want: pids(3, 1, 2)},
		{rrLast: 3, want: pids(1, 2, 3)},
		{rrLast: 9, want: pids(1, 2, 3)}, // the last member was removed
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("after %d", tc.rrLast), func(t *testing.T) {
			assert.Equal(t, tc.want, domain.SelectCandidates(domain.StrategyRoundRobin, ms, tc.rrLast, 1))
		})
	}
	// Gaps in positions: after 2 comes 5.
	gapped := []domain.MemberSnapshot{ready(5, 0), ready(1, 0), ready(2, 0)}
	assert.Equal(t, pids(5, 1, 2), domain.SelectCandidates(domain.StrategyRoundRobin, gapped, 2, 1))
}

// Scenario "Linear always tries the first position first".
func TestSelectCandidates_LinearLowestPositionFirst(t *testing.T) {
	a, b := ready(2, 0), ready(1, 0)
	b.Agent.LastCallEndedAt = t0.Add(-time.Second) // idleness is ignored
	b.Agent.CallsSinceLogin = 9
	for _, rr := range []int{0, 1, 2} {
		assert.Equal(t, pids(1, 2), domain.SelectCandidates(domain.StrategyLinear, []domain.MemberSnapshot{a, b}, rr, 1))
	}
}

// Scenario "Fewest calls prefers the agent with fewest calls since login".
func TestSelectCandidates_FewestCallsTieGoesToLongestIdle(t *testing.T) {
	a, b := ready(1, 0), ready(2, 0)
	a.Agent.CallsSinceLogin = 3
	b.Agent.CallsSinceLogin = 1
	assert.Equal(t, pids(2, 1), domain.SelectCandidates(domain.StrategyFewestCalls, []domain.MemberSnapshot{a, b}, 0, 1))

	// Tie on calls: the agent idle longest first.
	a.Agent.CallsSinceLogin, b.Agent.CallsSinceLogin = 2, 2
	a.Agent.LastCallEndedAt = t0.Add(-30 * time.Minute)
	b.Agent.LastCallEndedAt = t0.Add(-time.Minute)
	assert.Equal(t, pids(1, 2), domain.SelectCandidates(domain.StrategyFewestCalls, []domain.MemberSnapshot{b, a}, 0, 1))
}

// Scenario "Random order is reproducible from its seed".
func TestSelectCandidates_RandomDeterministicForSeed(t *testing.T) {
	var ms []domain.MemberSnapshot
	for i := 1; i <= 8; i++ {
		ms = append(ms, ready(i, 0))
	}
	first := domain.SelectCandidates(domain.StrategyRandom, ms, 0, 42)
	assert.ElementsMatch(t, pids(1, 2, 3, 4, 5, 6, 7, 8), first, "a shuffle of the tier")

	// The same seed gives the same order, whatever the input order.
	reversed := make([]domain.MemberSnapshot, len(ms))
	for i, m := range ms {
		reversed[len(ms)-1-i] = m
	}
	assert.Equal(t, first, domain.SelectCandidates(domain.StrategyRandom, ms, 0, 42))
	assert.Equal(t, first, domain.SelectCandidates(domain.StrategyRandom, reversed, 0, 42))

	// Different seeds give different orders (not all equal over a few).
	distinct := map[string]bool{}
	for seed := uint64(1); seed <= 10; seed++ {
		distinct[fmt.Sprint(domain.SelectCandidates(domain.StrategyRandom, ms, 0, seed))] = true
	}
	assert.Greater(t, len(distinct), 5)

	// Every position comes first for some seed: the shuffle is not biased
	// to keep the input order.
	firsts := map[shareddomain.PrincipalID]bool{}
	for seed := uint64(0); seed < 400; seed++ {
		firsts[domain.SelectCandidates(domain.StrategyRandom, ms, 0, seed)[0]] = true
	}
	assert.Len(t, firsts, 8)
}

// Scenario "A higher penalty tier is used only when the lower one has
// nobody eligible": 3 members in 2 tiers, every strategy.
func TestSelectCandidates_PenaltyTiersEveryStrategy(t *testing.T) {
	strategies := []domain.QueueStrategy{
		domain.StrategyRingAll, domain.StrategyLongestIdle, domain.StrategyRoundRobin,
		domain.StrategyFewestCalls, domain.StrategyLinear, domain.StrategyRandom,
	}
	for _, s := range strategies {
		t.Run(string(s), func(t *testing.T) {
			// Penalty 1 at position 1 must not jump ahead of the tier-0 members.
			high, low2, low3 := ready(1, 1), ready(2, 0), ready(3, 0)
			got := domain.SelectCandidates(s, []domain.MemberSnapshot{high, low2, low3}, 0, 7)
			assert.ElementsMatch(t, pids(2, 3), got, "tier 0 only")

			// Tier 0 has nobody eligible: tier 1 is used.
			got = domain.SelectCandidates(s, []domain.MemberSnapshot{high}, 0, 7)
			assert.Equal(t, pids(1), got)

			assert.Empty(t, domain.SelectCandidates(s, nil, 0, 7))
		})
	}
}

// An unknown strategy offers nobody rather than guessing.
func TestSelectCandidates_UnknownStrategyOffersNobody(t *testing.T) {
	assert.Empty(t, domain.SelectCandidates("skills", []domain.MemberSnapshot{ready(1, 0)}, 0, 1))
}
