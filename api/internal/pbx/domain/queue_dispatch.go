package domain

import (
	"cmp"
	"encoding/binary"
	"slices"
	"time"

	"github.com/google/uuid"

	shareddomain "atsap-api/internal/shared/domain"
)

// MaxRingAllLegs caps a ring_all offer (LLD-03 §3.3 configuration summary).
const MaxRingAllLegs = 32

// MemberSnapshot is one queue member as the dispatcher sees it at plan
// time: the membership, the agent row, and the facts the loader gathers
// from elsewhere (registration, live calls, other queues).
type MemberSnapshot struct {
	PrincipalID shareddomain.PrincipalID
	Position    int
	Penalty     int
	Enabled     bool // the queue_members row
	Agent       AgentSnapshot
	StateSince  time.Time
	// InCampaign is a non-null agents.campaign_id (the dialler's agent).
	InCampaign bool
	// Registered is a registered device at the login extension.
	Registered bool
	// InCall is the login extension in a live call, busy or ringing
	// (LiveCalls.List until the presence hub, design D5).
	InCall bool
	// HigherWeightWaiting is membership of a higher-weight queue that has
	// a waiting entry.
	HigherWeightWaiting bool
}

// Eligible reports whether m may be offered a caller of q (LLD-03 §3.3):
// membership enabled; agent Ready with no pending state and no campaign;
// a registered device; not in a call unless the queue rings agents in
// use; not wanted by a higher-weight queue with a caller waiting.
func Eligible(q QueueConfig, m MemberSnapshot) bool {
	switch {
	case !m.Enabled, m.Agent.State != AgentReady, m.Agent.PendingState != "", m.InCampaign:
		return false
	case !m.Registered, m.InCall && !q.RingInUse, m.HigherWeightWaiting:
		return false
	}
	return true
}

// SelectCandidates orders the lowest penalty tier of members, who must
// already be eligible, by strategy s (LLD-03 §3.3). A higher tier is
// returned only when no lower tier has a member. ring_all returns the
// whole tier (at most MaxRingAllLegs) to ring at once; every other
// strategy returns the order to try one at a time. rrLast is the queue's
// rr_last_position; seed orders random. An unknown strategy offers nobody.
func SelectCandidates(s QueueStrategy, members []MemberSnapshot, rrLast int, seed uint64) []shareddomain.PrincipalID {
	if len(members) == 0 {
		return nil
	}
	low := slices.MinFunc(members, func(a, b MemberSnapshot) int { return cmp.Compare(a.Penalty, b.Penalty) }).Penalty
	tier := make([]MemberSnapshot, 0, len(members))
	for _, m := range members {
		if m.Penalty == low {
			tier = append(tier, m)
		}
	}
	slices.SortFunc(tier, byPosition)
	switch s {
	case StrategyRingAll:
		tier = tier[:min(len(tier), MaxRingAllLegs)]
	case StrategyLinear:
	case StrategyLongestIdle:
		slices.SortStableFunc(tier, byIdle)
	case StrategyFewestCalls:
		slices.SortStableFunc(tier, func(a, b MemberSnapshot) int {
			return cmp.Or(cmp.Compare(a.Agent.CallsSinceLogin, b.Agent.CallsSinceLogin), byIdle(a, b))
		})
	case StrategyRoundRobin:
		next, _ := slices.BinarySearchFunc(tier, rrLast+1, func(m MemberSnapshot, p int) int { return cmp.Compare(m.Position, p) })
		tier = append(tier[next:len(tier):len(tier)], tier[:next]...)
	case StrategyRandom:
		shuffle(tier, seed)
	default:
		return nil
	}
	out := make([]shareddomain.PrincipalID, len(tier))
	for i, m := range tier {
		out[i] = m.PrincipalID
	}
	return out
}

func byPosition(a, b MemberSnapshot) int {
	return cmp.Or(cmp.Compare(a.Position, b.Position), compareIDs(a.PrincipalID, b.PrincipalID))
}

// byIdle puts first the agent idle longest: no call since login before a
// call, then the earlier last call end, then the earlier state_since.
func byIdle(a, b MemberSnapshot) int {
	ia, ib := idleSince(a), idleSince(b)
	return cmp.Or(ia.Compare(ib), a.StateSince.Compare(b.StateSince))
}

// idleSince is the end of the agent's last call this login, or the zero
// time when there was none.
func idleSince(m MemberSnapshot) time.Time {
	if m.Agent.LastCallEndedAt.Before(m.Agent.LoggedInAt) {
		return time.Time{}
	}
	return m.Agent.LastCallEndedAt
}

func compareIDs(a, b shareddomain.PrincipalID) int {
	return slices.Compare(a[:], b[:])
}

// shuffle is a Fisher-Yates shuffle driven by splitmix64, so the order
// depends on the seed alone (recorded with the offer, replayable).
func shuffle(ms []MemberSnapshot, seed uint64) {
	state := seed
	for i := len(ms) - 1; i > 0; i-- {
		j := int(splitmix64(&state) % uint64(i+1)) //nolint:gosec // i+1 is a small slice length
		ms[i], ms[j] = ms[j], ms[i]
	}
}

func splitmix64(state *uint64) uint64 {
	*state += 0x9e3779b97f4a7c15
	z := *state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// entrySeed derives an entry's seed from the plan's, so each entry's
// random order is its own and replayable from the recorded value.
func entrySeed(seed uint64, id uuid.UUID) uint64 {
	state := seed ^ binary.BigEndian.Uint64(id[:8]) ^ binary.BigEndian.Uint64(id[8:])
	return splitmix64(&state)
}

// QueueOffer is one planned offer: the entry and the agents to reserve.
// RingAll offers ring every agent at once; otherwise the dispatcher
// reserves the first agent it can, in order (a lost race moves to the
// next). Seed is the entry's seed, recorded with the offer.
type QueueOffer struct {
	EntryID uuid.UUID
	Agents  []shareddomain.PrincipalID
	RingAll bool
	Seed    uint64
}

// PlanDispatch plans at most one offer per waiting entry of q (LLD-03
// §3.3.1 item 7). Entries go in priority DESC, entered_at ASC order (the
// id breaks a tie); an entry already offered has its offer in flight and
// is skipped. Members are filtered by Eligible, and an agent planned for
// one entry (every ringing agent for ring_all, the first choice
// otherwise) is not offered to a later one. An entry back from an offer
// within retry_seconds of it is not re-offered to the agents of that
// offer. rrLast is the queue's rr_last_position; round robin advances it
// to each offer's first choice within the plan.
func PlanDispatch(q QueueConfig, rrLast int, entries []EntryView, members []MemberSnapshot, now time.Time, seed uint64) []QueueOffer {
	pool := make([]MemberSnapshot, 0, len(members))
	for _, m := range members {
		if Eligible(q, m) {
			pool = append(pool, m)
		}
	}
	queue := make([]EntryView, 0, len(entries))
	for _, e := range entries {
		if e.Status == EntryWaiting {
			queue = append(queue, e)
		}
	}
	slices.SortFunc(queue, func(a, b EntryView) int {
		return cmp.Or(cmp.Compare(b.Priority, a.Priority), a.EnteredAt.Compare(b.EnteredAt), slices.Compare(a.ID[:], b.ID[:]))
	})
	retry := time.Duration(q.RetrySeconds) * time.Second
	var offers []QueueOffer
	for _, e := range queue {
		if len(pool) == 0 {
			break
		}
		candidates := pool
		if !e.LastOfferAt.IsZero() && now.Before(e.LastOfferAt.Add(retry)) {
			candidates = slices.DeleteFunc(slices.Clone(pool), func(m MemberSnapshot) bool {
				return slices.Contains(e.LastOfferedTo, m.PrincipalID)
			})
		}
		s := entrySeed(seed, e.ID)
		agents := SelectCandidates(q.Strategy, candidates, rrLast, s)
		if len(agents) == 0 {
			continue
		}
		ringAll := q.Strategy == StrategyRingAll
		offers = append(offers, QueueOffer{EntryID: e.ID, Agents: agents, RingAll: ringAll, Seed: s})
		taken := agents[:1]
		if ringAll {
			taken = agents
		}
		pool = slices.DeleteFunc(pool, func(m MemberSnapshot) bool {
			if m.PrincipalID == agents[0] {
				rrLast = m.Position
			}
			return slices.Contains(taken, m.PrincipalID)
		})
	}
	return offers
}
