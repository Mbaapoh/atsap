package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func policy() domain.AgentPolicy {
	return domain.AgentPolicy{
		AutopauseAfter: 2, WrapUpSeconds: 0, OfflineGraceSeconds: 60,
		Reasons: []domain.AgentReason{
			{Code: "LUNCH", Enabled: true},
			{Code: "OLD", Enabled: false},
			{Code: "missed", Enabled: true, System: true},
		},
	}
}

func snap(s domain.AgentState) domain.AgentSnapshot {
	a := domain.AgentSnapshot{State: s}
	switch s {
	case domain.AgentReserved:
		a.ReservedRef = "r1"
		a.ReservedUntil = t0.Add(20 * time.Second)
	case domain.AgentBusy:
		a.ReservedRef = "r1"
	case domain.AgentNotReady:
		a.Reason = "LUNCH"
	}
	return a
}

func step(t *testing.T, cur domain.AgentSnapshot, ev domain.AgentEvent, p domain.AgentPolicy) domain.AgentTransition {
	t.Helper()
	tr, err := domain.NextAgentState(cur, ev, p, t0)
	require.NoError(t, err)
	return tr
}

func TestAgentState_LoginGoesReadyAndResetsCounters(t *testing.T) {
	cur := domain.AgentSnapshot{State: domain.AgentLoggedOut, MissedInRow: 3, CallsSinceLogin: 9}
	tr := step(t, cur, domain.AgentEvent{Kind: domain.EvLogin, ExtensionID: "e1", Memberships: 1}, policy())
	assert.Equal(t, domain.AgentReady, tr.Next.State)
	assert.Zero(t, tr.Next.MissedInRow)
	assert.Zero(t, tr.Next.CallsSinceLogin)
	assert.Equal(t, "e1", tr.Next.ExtensionID)
	assert.Equal(t, t0, tr.Next.LoggedInAt)
	assert.Equal(t, domain.EffectLogin, tr.Effect)

	p := policy()
	p.LoginNotReady = true
	tr = step(t, cur, domain.AgentEvent{Kind: domain.EvLogin, ExtensionID: "e1", Memberships: 1}, p)
	assert.Equal(t, domain.AgentNotReady, tr.Next.State)
	assert.Equal(t, "login", tr.Next.Reason)
}

func TestAgentState_LoginRefusedWithoutMembership(t *testing.T) {
	_, err := domain.NextAgentState(snap(domain.AgentLoggedOut),
		domain.AgentEvent{Kind: domain.EvLogin, ExtensionID: "e1"}, policy(), t0)
	assert.ErrorIs(t, err, domain.ErrAgentNotInAnyQueue)
	_, err = domain.NextAgentState(snap(domain.AgentLoggedOut),
		domain.AgentEvent{Kind: domain.EvLogin, Memberships: 1}, policy(), t0)
	assert.ErrorIs(t, err, domain.ErrIllegalTransition, "an extension is required")
}

func TestAgentState_LoginWhileLoggedInRefused(t *testing.T) {
	for _, s := range []domain.AgentState{domain.AgentReady, domain.AgentNotReady, domain.AgentReserved, domain.AgentBusy, domain.AgentWrapUp} {
		_, err := domain.NextAgentState(snap(s), domain.AgentEvent{Kind: domain.EvLogin, ExtensionID: "e", Memberships: 1}, policy(), t0)
		assert.ErrorIs(t, err, domain.ErrIllegalTransition, string(s))
	}
}

func TestAgentState_SetReady(t *testing.T) {
	tr := step(t, snap(domain.AgentReady), domain.AgentEvent{Kind: domain.EvSetReady}, policy())
	assert.Equal(t, domain.AgentReady, tr.Next.State)
	assert.False(t, tr.Changed, "no-op, no event")
	assert.Empty(t, tr.Effect)

	nr := snap(domain.AgentNotReady)
	nr.MissedInRow = 2
	tr = step(t, nr, domain.AgentEvent{Kind: domain.EvSetReady}, policy())
	assert.Equal(t, domain.AgentReady, tr.Next.State)
	assert.Empty(t, tr.Next.Reason)
	assert.Zero(t, tr.Next.MissedInRow)
	assert.True(t, tr.Changed)
}

func TestAgentState_SetNotReadyFromIdle(t *testing.T) {
	for _, s := range []domain.AgentState{domain.AgentReady, domain.AgentNotReady} {
		tr := step(t, snap(s), domain.AgentEvent{Kind: domain.EvSetNotReady, Reason: "LUNCH"}, policy())
		assert.Equal(t, domain.AgentNotReady, tr.Next.State, string(s))
		assert.Equal(t, "LUNCH", tr.Next.Reason)
		assert.Equal(t, domain.EffectPause, tr.Effect)
	}
}

func TestAgentState_NotReadyRequiresSelectableReason(t *testing.T) {
	for _, r := range []string{"", "NOPE", "OLD", "missed"} {
		for _, s := range []domain.AgentState{domain.AgentReady, domain.AgentBusy} {
			_, err := domain.NextAgentState(snap(s), domain.AgentEvent{Kind: domain.EvSetNotReady, Reason: r}, policy(), t0)
			assert.ErrorIs(t, err, domain.ErrAgentReasonNotSelectable, r+"/"+string(s))
		}
	}
}

func TestAgentState_SetNotReadyDuringWorkIsPending(t *testing.T) {
	for _, s := range []domain.AgentState{domain.AgentReserved, domain.AgentBusy, domain.AgentWrapUp} {
		tr := step(t, snap(s), domain.AgentEvent{Kind: domain.EvSetNotReady, Reason: "LUNCH"}, policy())
		assert.Equal(t, s, tr.Next.State)
		assert.Equal(t, domain.AgentNotReady, tr.Next.PendingState)
		assert.Equal(t, "LUNCH", tr.Next.PendingReason)
	}
}

func TestAgentState_PendingLogoutIsNotOverwrittenByNotReady(t *testing.T) {
	cur := snap(domain.AgentBusy)
	cur.PendingState = domain.AgentLoggedOut
	tr := step(t, cur, domain.AgentEvent{Kind: domain.EvSetNotReady, Reason: "LUNCH"}, policy())
	assert.Equal(t, domain.AgentLoggedOut, tr.Next.PendingState)
}

func TestAgentState_Reserve(t *testing.T) {
	until := t0.Add(20 * time.Second)
	tr := step(t, snap(domain.AgentReady), domain.AgentEvent{Kind: domain.EvReserve, Ref: "q1", RefKind: "queue", Until: until}, policy())
	assert.Equal(t, domain.AgentReserved, tr.Next.State)
	assert.Equal(t, "q1", tr.Next.ReservedRef)
	assert.Equal(t, "queue", tr.Next.ReservedKind)
	assert.Equal(t, until, tr.Next.ReservedUntil)
}

func TestAgentState_OfferAnswered(t *testing.T) {
	cur := snap(domain.AgentReserved)
	cur.MissedInRow = 1
	cur.CallsSinceLogin = 4
	tr := step(t, cur, domain.AgentEvent{Kind: domain.EvOfferAnswered, Ref: "r1"}, policy())
	assert.Equal(t, domain.AgentBusy, tr.Next.State)
	assert.Equal(t, 5, tr.Next.CallsSinceLogin)
	assert.Zero(t, tr.Next.MissedInRow)
	assert.Equal(t, "r1", tr.Next.ReservedRef)
}

func TestAgentState_OfferMissedBelowThresholdReturnsReady(t *testing.T) {
	tr := step(t, snap(domain.AgentReserved), domain.AgentEvent{Kind: domain.EvOfferMissed, Ref: "r1"}, policy())
	assert.Equal(t, domain.AgentReady, tr.Next.State)
	assert.Equal(t, 1, tr.Next.MissedInRow)
	assert.Equal(t, domain.EffectRingNoAnswer, tr.Effect)
	assert.Empty(t, tr.Next.ReservedRef)
}

func TestAgentState_AutopauseAfterTwoMisses(t *testing.T) {
	cur := snap(domain.AgentReserved)
	cur.MissedInRow = 1
	tr := step(t, cur, domain.AgentEvent{Kind: domain.EvOfferMissed, Ref: "r1"}, policy())
	assert.Equal(t, domain.AgentNotReady, tr.Next.State)
	assert.Equal(t, "missed", tr.Next.Reason)
	assert.Equal(t, 2, tr.Next.MissedInRow)
	assert.Equal(t, domain.EffectPause, tr.Effect)
	assert.True(t, tr.Autopaused)

	off := policy()
	off.AutopauseAfter = 0
	cur.MissedInRow = 5
	tr = step(t, cur, domain.AgentEvent{Kind: domain.EvOfferMissed, Ref: "r1"}, off)
	assert.Equal(t, domain.AgentReady, tr.Next.State, "0 = off")
	assert.Equal(t, 6, tr.Next.MissedInRow)
	assert.False(t, tr.Autopaused)

	// an answered offer resets the run
	cur = snap(domain.AgentReserved)
	cur.MissedInRow = 1
	busy := step(t, cur, domain.AgentEvent{Kind: domain.EvOfferAnswered, Ref: "r1"}, policy())
	assert.Zero(t, busy.Next.MissedInRow)
}

func TestAgentState_OfferCancelledReturnsReadyWithoutCounting(t *testing.T) {
	cur := snap(domain.AgentReserved)
	cur.MissedInRow = 1
	tr := step(t, cur, domain.AgentEvent{Kind: domain.EvOfferCancelled, Ref: "r1"}, policy())
	assert.Equal(t, domain.AgentReady, tr.Next.State)
	assert.Equal(t, 1, tr.Next.MissedInRow)
	assert.False(t, tr.Autopaused)
}

func TestAgentState_ReservationExpiredReturnsReady(t *testing.T) {
	tr := step(t, snap(domain.AgentReserved), domain.AgentEvent{Kind: domain.EvReservationExpired}, policy())
	assert.Equal(t, domain.AgentReady, tr.Next.State)
	assert.Equal(t, domain.EffectReservationExpired, tr.Effect)
	assert.Empty(t, tr.Next.ReservedRef)
}

func TestAgentState_StaleRefIsRefused(t *testing.T) {
	for _, k := range []domain.AgentEventKind{domain.EvOfferAnswered, domain.EvOfferMissed, domain.EvOfferCancelled} {
		_, err := domain.NextAgentState(snap(domain.AgentReserved), domain.AgentEvent{Kind: k, Ref: "other"}, policy(), t0)
		assert.ErrorIs(t, err, domain.ErrIllegalTransition, string(k))
	}
	_, err := domain.NextAgentState(snap(domain.AgentBusy), domain.AgentEvent{Kind: domain.EvWorkEnded, Ref: "other"}, policy(), t0)
	assert.ErrorIs(t, err, domain.ErrIllegalTransition)
}

func TestAgentState_WorkEndedEntersWrapUpThenReady(t *testing.T) {
	p := policy()
	p.WrapUpSeconds = 15
	tr := step(t, snap(domain.AgentBusy), domain.AgentEvent{Kind: domain.EvWorkEnded, Ref: "r1"}, p)
	assert.Equal(t, domain.AgentWrapUp, tr.Next.State)
	assert.Equal(t, t0.Add(15*time.Second), tr.Next.WrapUpUntil)
	assert.Equal(t, t0, tr.Next.LastCallEndedAt)

	tr = step(t, tr.Next, domain.AgentEvent{Kind: domain.EvWrapUpExpired}, p)
	assert.Equal(t, domain.AgentReady, tr.Next.State)
	assert.True(t, tr.Next.WrapUpUntil.IsZero())

	tr = step(t, snap(domain.AgentBusy), domain.AgentEvent{Kind: domain.EvWorkEnded, Ref: "r1"}, policy())
	assert.Equal(t, domain.AgentReady, tr.Next.State, "wrap-up 0")
	assert.Equal(t, t0, tr.Next.LastCallEndedAt)
	assert.Empty(t, tr.Next.ReservedRef)
}

func TestAgentState_FinishWrapUpEarly(t *testing.T) {
	cur := snap(domain.AgentWrapUp)
	cur.WrapUpUntil = t0.Add(10 * time.Second)
	tr := step(t, cur, domain.AgentEvent{Kind: domain.EvWrapUpEnded}, policy())
	assert.Equal(t, domain.AgentReady, tr.Next.State)
	assert.True(t, tr.Next.WrapUpUntil.IsZero())
}

func TestAgentState_LogoutFromIdle(t *testing.T) {
	for _, s := range []domain.AgentState{domain.AgentReady, domain.AgentNotReady} {
		cur := snap(s)
		cur.ExtensionID = "e1"
		tr := step(t, cur, domain.AgentEvent{Kind: domain.EvLogout}, policy())
		assert.Equal(t, domain.AgentLoggedOut, tr.Next.State, string(s))
		assert.Empty(t, tr.Next.ExtensionID)
		assert.Equal(t, domain.EffectLogout, tr.Effect)
	}
}

func TestAgentState_LogoutWhileBusyIsPendingThenAppliedAfterWork(t *testing.T) {
	for _, s := range []domain.AgentState{domain.AgentReserved, domain.AgentBusy, domain.AgentWrapUp} {
		tr := step(t, snap(s), domain.AgentEvent{Kind: domain.EvLogout}, policy())
		assert.Equal(t, s, tr.Next.State)
		assert.Equal(t, domain.AgentLoggedOut, tr.Next.PendingState, string(s))
	}
	// wrap-up 0: applied when work ends
	cur := step(t, snap(domain.AgentBusy), domain.AgentEvent{Kind: domain.EvLogout}, policy()).Next
	tr := step(t, cur, domain.AgentEvent{Kind: domain.EvWorkEnded, Ref: "r1"}, policy())
	assert.Equal(t, domain.AgentLoggedOut, tr.Next.State)
	assert.Equal(t, domain.EffectLogout, tr.Effect)
	assert.Empty(t, tr.Next.PendingState)

	// wrap-up 15: only after WrapUpExpired
	p := policy()
	p.WrapUpSeconds = 15
	tr = step(t, cur, domain.AgentEvent{Kind: domain.EvWorkEnded, Ref: "r1"}, p)
	assert.Equal(t, domain.AgentWrapUp, tr.Next.State)
	assert.Equal(t, domain.AgentLoggedOut, tr.Next.PendingState)
	tr = step(t, tr.Next, domain.AgentEvent{Kind: domain.EvWrapUpExpired}, p)
	assert.Equal(t, domain.AgentLoggedOut, tr.Next.State)
}

func TestAgentState_PendingNotReadyAppliesWhenWorkEnds(t *testing.T) {
	cur := step(t, snap(domain.AgentReserved), domain.AgentEvent{Kind: domain.EvSetNotReady, Reason: "LUNCH"}, policy()).Next
	for _, k := range []domain.AgentEventKind{domain.EvOfferCancelled, domain.EvOfferMissed} {
		tr := step(t, cur, domain.AgentEvent{Kind: k, Ref: "r1"}, policy())
		assert.Equal(t, domain.AgentNotReady, tr.Next.State, string(k))
		assert.Equal(t, "LUNCH", tr.Next.Reason)
		assert.Empty(t, tr.Next.PendingState)
	}
	tr := step(t, cur, domain.AgentEvent{Kind: domain.EvReservationExpired}, policy())
	assert.Equal(t, "LUNCH", tr.Next.Reason)

	busy := snap(domain.AgentBusy)
	busy.PendingState, busy.PendingReason = domain.AgentNotReady, "LUNCH"
	tr = step(t, busy, domain.AgentEvent{Kind: domain.EvWorkEnded, Ref: "r1"}, policy())
	assert.Equal(t, domain.AgentNotReady, tr.Next.State)
	wrap := snap(domain.AgentWrapUp)
	wrap.PendingState, wrap.PendingReason = domain.AgentNotReady, "LUNCH"
	tr = step(t, wrap, domain.AgentEvent{Kind: domain.EvWrapUpEnded}, policy())
	assert.Equal(t, domain.AgentNotReady, tr.Next.State)
	assert.Equal(t, "LUNCH", tr.Next.Reason)
}

func TestAgentState_ForcedLogoutCauses(t *testing.T) {
	for _, k := range []domain.AgentEventKind{domain.EvExtensionDeleted, domain.EvMembershipEnded} {
		tr := step(t, snap(domain.AgentReady), domain.AgentEvent{Kind: k}, policy())
		assert.Equal(t, domain.AgentLoggedOut, tr.Next.State, string(k))
		tr = step(t, snap(domain.AgentBusy), domain.AgentEvent{Kind: k}, policy())
		assert.Equal(t, domain.AgentBusy, tr.Next.State)
		assert.Equal(t, domain.AgentLoggedOut, tr.Next.PendingState)
	}
}

func TestAgentState_DeviceUnregisteredAfterGraceIsNotReadyOffline(t *testing.T) {
	ev := func(ago time.Duration) domain.AgentEvent {
		return domain.AgentEvent{Kind: domain.EvDeviceUnregistered, Since: t0.Add(-ago)}
	}
	tr := step(t, snap(domain.AgentReady), ev(60*time.Second), policy())
	assert.Equal(t, domain.AgentNotReady, tr.Next.State)
	assert.Equal(t, "offline", tr.Next.Reason)
	assert.Equal(t, domain.EffectPause, tr.Effect)

	tr = step(t, snap(domain.AgentReady), ev(59*time.Second), policy())
	assert.Equal(t, domain.AgentReady, tr.Next.State, "inside the grace")
	assert.False(t, tr.Changed)

	for _, s := range []domain.AgentState{domain.AgentNotReady, domain.AgentReserved, domain.AgentBusy, domain.AgentWrapUp} {
		tr = step(t, snap(s), ev(time.Hour), policy())
		assert.Equal(t, s, tr.Next.State, string(s))
		assert.False(t, tr.Changed)
	}
}

func TestAgentState_DeviceRegisteredDoesNotRestoreReady(t *testing.T) {
	cur := snap(domain.AgentNotReady)
	cur.Reason = "offline"
	tr := step(t, cur, domain.AgentEvent{Kind: domain.EvDeviceRegistered}, policy())
	assert.Equal(t, domain.AgentNotReady, tr.Next.State)
	assert.Equal(t, "offline", tr.Next.Reason)
}

func TestAgentState_RefusedPairs(t *testing.T) {
	type pair struct {
		s  domain.AgentState
		ev domain.AgentEvent
	}
	var refused []pair
	for _, k := range []domain.AgentEventKind{
		domain.EvSetReady, domain.EvSetNotReady, domain.EvReserve, domain.EvOfferAnswered,
		domain.EvOfferMissed, domain.EvOfferCancelled, domain.EvReservationExpired, domain.EvWorkEnded,
		domain.EvWrapUpEnded, domain.EvWrapUpExpired, domain.EvLogout, domain.EvDeviceUnregistered,
		domain.EvDeviceRegistered, domain.EvExtensionDeleted, domain.EvMembershipEnded,
	} {
		refused = append(refused, pair{domain.AgentLoggedOut, domain.AgentEvent{Kind: k, Ref: "r1", Reason: "LUNCH"}})
	}
	refused = append(refused,
		pair{domain.AgentBusy, domain.AgentEvent{Kind: domain.EvSetReady}},
		pair{domain.AgentReserved, domain.AgentEvent{Kind: domain.EvSetReady}},
		pair{domain.AgentWrapUp, domain.AgentEvent{Kind: domain.EvSetReady}},
	)
	for _, s := range []domain.AgentState{domain.AgentReserved, domain.AgentBusy, domain.AgentWrapUp, domain.AgentNotReady} {
		refused = append(refused, pair{s, domain.AgentEvent{Kind: domain.EvReserve, Ref: "q"}})
	}
	for _, s := range []domain.AgentState{domain.AgentReady, domain.AgentNotReady, domain.AgentBusy, domain.AgentWrapUp} {
		refused = append(refused, pair{s, domain.AgentEvent{Kind: domain.EvOfferAnswered, Ref: "r1"}})
	}
	for _, s := range []domain.AgentState{domain.AgentReady, domain.AgentNotReady, domain.AgentReserved, domain.AgentWrapUp} {
		refused = append(refused, pair{s, domain.AgentEvent{Kind: domain.EvWorkEnded, Ref: "r1"}})
	}
	for _, s := range []domain.AgentState{domain.AgentReady, domain.AgentNotReady, domain.AgentReserved, domain.AgentBusy} {
		refused = append(refused,
			pair{s, domain.AgentEvent{Kind: domain.EvWrapUpEnded}},
			pair{s, domain.AgentEvent{Kind: domain.EvWrapUpExpired}})
	}
	for _, s := range []domain.AgentState{domain.AgentReady, domain.AgentNotReady, domain.AgentBusy, domain.AgentWrapUp} {
		refused = append(refused,
			pair{s, domain.AgentEvent{Kind: domain.EvOfferMissed, Ref: "r1"}},
			pair{s, domain.AgentEvent{Kind: domain.EvOfferCancelled, Ref: "r1"}},
			pair{s, domain.AgentEvent{Kind: domain.EvReservationExpired}})
	}
	refused = append(refused, pair{domain.AgentReady, domain.AgentEvent{Kind: "bogus"}})

	for _, c := range refused {
		_, err := domain.NextAgentState(snap(c.s), c.ev, policy(), t0)
		assert.ErrorIs(t, err, domain.ErrIllegalTransition, string(c.s)+"+"+string(c.ev.Kind))
	}
}

func TestAgentState_RefusalTexts(t *testing.T) {
	_, err := domain.NextAgentState(snap(domain.AgentLoggedOut), domain.AgentEvent{Kind: domain.EvSetReady}, policy(), t0)
	assert.ErrorIs(t, err, domain.ErrAgentLoggedOut)
	assert.Contains(t, err.Error(), "You are logged out")
	for _, s := range []domain.AgentState{domain.AgentReserved, domain.AgentBusy} {
		_, err = domain.NextAgentState(snap(s), domain.AgentEvent{Kind: domain.EvSetReady}, policy(), t0)
		assert.ErrorIs(t, err, domain.ErrAgentOnCall)
		assert.Contains(t, err.Error(), "You are on a call")
	}
	assert.True(t, errors.Is(domain.ErrAgentOnCall, domain.ErrIllegalTransition))
}

func TestAgentState_DoesNotMutateInput(t *testing.T) {
	cur := snap(domain.AgentBusy)
	before := cur
	step(t, cur, domain.AgentEvent{Kind: domain.EvLogout}, policy())
	assert.Equal(t, before, cur)
}

// A connect the engine could not complete (telephony's connect_failed
// Missed, pbx-queues task 3.3 correction): the Busy agent is released
// under the same reference, the answer is undone and no miss is counted,
// because the agent did answer.
func TestAgentState_ConnectFailedReleasesWithoutMiss(t *testing.T) {
	cur := snap(domain.AgentBusy)
	cur.CallsSinceLogin, cur.MissedInRow = 3, 1
	tr := step(t, cur, domain.AgentEvent{Kind: domain.EvConnectFailed, Ref: "r1"}, policy())
	assert.Equal(t, domain.AgentReady, tr.Next.State)
	assert.Equal(t, 2, tr.Next.CallsSinceLogin, "the answer is undone")
	assert.Equal(t, 1, tr.Next.MissedInRow, "not a miss")
	assert.Empty(t, tr.Next.ReservedRef)
	assert.False(t, tr.Autopaused)
	assert.Empty(t, tr.Effect)

	pending := snap(domain.AgentBusy)
	pending.PendingState, pending.PendingReason = domain.AgentNotReady, "LUNCH"
	tr = step(t, pending, domain.AgentEvent{Kind: domain.EvConnectFailed, Ref: "r1"}, policy())
	assert.Equal(t, domain.AgentNotReady, tr.Next.State, "a pending request wins")

	for _, bad := range []struct {
		cur domain.AgentSnapshot
		ref string
	}{{snap(domain.AgentBusy), "r2"}, {snap(domain.AgentReserved), "r1"}, {snap(domain.AgentReady), "r1"}} {
		_, err := domain.NextAgentState(bad.cur, domain.AgentEvent{Kind: domain.EvConnectFailed, Ref: bad.ref}, policy(), t0)
		assert.ErrorIs(t, err, domain.ErrIllegalTransition, "%s with %s", bad.cur.State, bad.ref)
	}
}
