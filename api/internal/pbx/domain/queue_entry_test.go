package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

var (
	offerA = uuid.MustParse("20000000-0000-0000-0000-00000000000a")
	offerB = uuid.MustParse("20000000-0000-0000-0000-00000000000b")
)

func atStatus(s domain.EntryStatus) domain.EntryView {
	e := domain.EntryView{ID: entryID(1), Status: s, Priority: 2, EnteredAt: t0.Add(-time.Minute)}
	if s == domain.EntryOffered {
		e.OfferID = offerA
		e.OfferedCount = 1
		e.LastOfferAt = t0.Add(-5 * time.Second)
		e.LastOfferedTo = pids(1, 2)
	}
	if s == domain.EntryConnected {
		e.AgentPrincipalID = pid(1)
		e.ConnectedAt = t0.Add(-30 * time.Second)
	}
	return e
}

// Every row of LLD-03 §3.3.1 item 4 except the callback rows, including
// scenario "A caller who hangs up while an agent rings is recorded as
// abandoned" (offered + caller hangs up).
func TestNextEntryState_AllRows(t *testing.T) {
	q := validQueue()
	now := t0
	cases := []struct {
		name    string
		from    domain.EntryStatus
		ev      domain.EntryEvent
		check   func(t *testing.T, e domain.EntryView)
		to      domain.EntryStatus
		effects []domain.EntryEffect
	}{
		{
			name: "join", from: "",
			ev: domain.EntryEvent{Kind: domain.EvEntryJoin, Priority: 5},
			to: domain.EntryWaiting, effects: []domain.EntryEffect{{Event: domain.EntryEventEnterQueue}},
			check: func(t *testing.T, e domain.EntryView) {
				assert.Equal(t, 5, e.Priority)
				assert.Equal(t, now, e.EnteredAt)
			},
		},
		{
			name: "waiting, agent reserved", from: domain.EntryWaiting,
			ev: domain.EntryEvent{Kind: domain.EvEntryOffered, OfferID: offerB, Agents: pids(3)},
			to: domain.EntryOffered, effects: []domain.EntryEffect{{Event: domain.EntryEventOffer}},
			check: func(t *testing.T, e domain.EntryView) {
				assert.Equal(t, offerB, e.OfferID)
				assert.Equal(t, 1, e.OfferedCount)
				assert.Equal(t, now, e.LastOfferAt)
				assert.Equal(t, pids(3), e.LastOfferedTo)
				assert.Equal(t, t0.Add(-time.Minute), e.EnteredAt, "the place in line is kept")
			},
		},
		{
			name: "offered, first agent answers", from: domain.EntryOffered,
			ev: domain.EntryEvent{Kind: domain.EvEntryAnswered, OfferID: offerA, Agent: pid(2)},
			to: domain.EntryConnected, effects: []domain.EntryEffect{{Event: domain.EntryEventConnect}},
			check: func(t *testing.T, e domain.EntryView) {
				assert.Equal(t, pid(2), e.AgentPrincipalID)
				assert.Equal(t, now, e.ConnectedAt)
			},
		},
		{
			name: "offered, missed", from: domain.EntryOffered,
			ev: domain.EntryEvent{Kind: domain.EvEntryMissed, OfferID: offerA},
			to: domain.EntryWaiting, effects: []domain.EntryEffect{{Event: domain.EntryEventRingNoAnswer}},
			check: func(t *testing.T, e domain.EntryView) {
				assert.Equal(t, uuid.Nil, e.OfferID)
				assert.Equal(t, pids(1, 2), e.LastOfferedTo, "kept for the retry rule")
				assert.Equal(t, 1, e.OfferedCount)
			},
		},
		{
			name: "offered, rejected", from: domain.EntryOffered,
			ev: domain.EntryEvent{Kind: domain.EvEntryRejected, OfferID: offerA},
			to: domain.EntryWaiting, effects: []domain.EntryEffect{{Event: domain.EntryEventRingNoAnswer}},
		},
		{
			name: "offered, reservation expired", from: domain.EntryOffered,
			ev: domain.EntryEvent{Kind: domain.EvEntryReservationExpired, OfferID: offerA},
			to: domain.EntryWaiting, effects: []domain.EntryEffect{{Event: domain.EntryEventReservationExpired}},
		},
		{
			name: "waiting, caller hangs up", from: domain.EntryWaiting,
			ev: domain.EntryEvent{Kind: domain.EvEntryCallerLeft},
			to: domain.EntryAbandoned, effects: []domain.EntryEffect{{Event: domain.EntryEventAbandon}},
			check: func(t *testing.T, e domain.EntryView) {
				assert.Equal(t, now, e.EndedAt)
				assert.Equal(t, domain.EndReasonAbandoned, e.EndReason)
			},
		},
		{
			name: "offered, caller hangs up", from: domain.EntryOffered,
			ev: domain.EntryEvent{Kind: domain.EvEntryCallerLeft},
			to: domain.EntryAbandoned,
			effects: []domain.EntryEffect{
				{Event: domain.EntryEventAbandon},
				{CancelOffer: offerA, CancelReason: domain.CancelCallerAbandoned},
			},
			check: func(t *testing.T, e domain.EntryView) {
				assert.Equal(t, domain.EndReasonAbandoned, e.EndReason)
				assert.Equal(t, uuid.Nil, e.OfferID)
			},
		},
		{
			name: "waiting, call lost (recovery)", from: domain.EntryWaiting,
			ev: domain.EntryEvent{Kind: domain.EvEntryCallerLeft, Reason: domain.EndReasonLost},
			to: domain.EntryAbandoned, effects: []domain.EntryEffect{{Event: domain.EntryEventAbandon}},
			check: func(t *testing.T, e domain.EntryView) { assert.Equal(t, domain.EndReasonLost, e.EndReason) },
		},
		{
			name: "waiting, max wait", from: domain.EntryWaiting,
			ev: domain.EntryEvent{Kind: domain.EvEntryOverflow, Reason: domain.EndReasonMaxWait},
			to: domain.EntryOverflowed, effects: []domain.EntryEffect{{Event: domain.EntryEventExitWithTimeout}},
			check: func(t *testing.T, e domain.EntryView) {
				assert.Equal(t, domain.EndReasonMaxWait, e.EndReason)
				assert.Equal(t, now, e.EndedAt)
			},
		},
		{
			name: "waiting, leave empty", from: domain.EntryWaiting,
			ev: domain.EntryEvent{Kind: domain.EvEntryOverflow, Reason: domain.EndReasonLeaveEmpty},
			to: domain.EntryOverflowed, effects: []domain.EntryEffect{{Event: domain.EntryEventExitEmpty}},
		},
		{
			name: "offered, leave empty cancels the offer", from: domain.EntryOffered,
			ev: domain.EntryEvent{Kind: domain.EvEntryOverflow, Reason: domain.EndReasonLeaveEmpty},
			to: domain.EntryOverflowed,
			effects: []domain.EntryEffect{
				{Event: domain.EntryEventExitEmpty},
				{CancelOffer: offerA, CancelReason: domain.CancelOverflowed},
			},
		},
		{
			name: "waiting, full at join", from: domain.EntryWaiting,
			ev: domain.EntryEvent{Kind: domain.EvEntryOverflow, Reason: domain.EndReasonFull},
			to: domain.EntryOverflowed, effects: []domain.EntryEffect{{Event: domain.EntryEventFull}},
		},
		{
			name: "waiting, empty at join", from: domain.EntryWaiting,
			ev: domain.EntryEvent{Kind: domain.EvEntryOverflow, Reason: domain.EndReasonJoinEmpty},
			to: domain.EntryOverflowed, effects: []domain.EntryEffect{{Event: domain.EntryEventJoinEmpty}},
		},
		{
			name: "connected, caller leaves", from: domain.EntryConnected,
			ev: domain.EntryEvent{Kind: domain.EvEntryEnded, Reason: domain.EndReasonCaller},
			to: domain.EntryCompleted, effects: []domain.EntryEffect{{Event: domain.EntryEventCompleteCaller}},
			check: func(t *testing.T, e domain.EntryView) {
				assert.Equal(t, domain.EndReasonCaller, e.EndReason)
				assert.Equal(t, now, e.EndedAt)
				assert.Equal(t, pid(1), e.AgentPrincipalID)
			},
		},
		{
			name: "connected, agent leaves", from: domain.EntryConnected,
			ev: domain.EntryEvent{Kind: domain.EvEntryEnded, Reason: domain.EndReasonAgent},
			to: domain.EntryCompleted, effects: []domain.EntryEffect{{Event: domain.EntryEventCompleteAgent}},
		},
		{
			name: "connected, transferred", from: domain.EntryConnected,
			ev: domain.EntryEvent{Kind: domain.EvEntryEnded, Reason: domain.EndReasonTransferred},
			to: domain.EntryCompleted, effects: []domain.EntryEffect{{Event: domain.EntryEventTransfer}},
		},
		{
			name: "connected, call lost (recovery)", from: domain.EntryConnected,
			ev: domain.EntryEvent{Kind: domain.EvEntryEnded, Reason: domain.EndReasonLost},
			to: domain.EntryCompleted, effects: []domain.EntryEffect{{Event: domain.EntryEventCompleteCaller}},
			check: func(t *testing.T, e domain.EntryView) { assert.Equal(t, domain.EndReasonLost, e.EndReason) },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cur := atStatus(tc.from)
			if tc.from == "" {
				cur = domain.EntryView{ID: entryID(1)}
			}
			got, effects, err := domain.NextEntryState(cur, tc.ev, q, now)
			require.NoError(t, err)
			assert.Equal(t, tc.to, got.Status)
			assert.Equal(t, tc.effects, effects)
			assert.Equal(t, entryID(1), got.ID)
			if tc.check != nil {
				tc.check(t, got)
			}
		})
	}
}

// Refused pairs: terminal states take nothing; an event outside its row
// is refused; a stale offer id is told apart so the caller can Reject.
func TestNextEntryState_Refusals(t *testing.T) {
	q := validQueue()
	terminal := []domain.EntryStatus{domain.EntryAbandoned, domain.EntryOverflowed, domain.EntryCompleted}
	every := []domain.EntryEvent{
		{Kind: domain.EvEntryJoin},
		{Kind: domain.EvEntryOffered, OfferID: offerB, Agents: pids(1)},
		{Kind: domain.EvEntryAnswered, OfferID: offerA, Agent: pid(1)},
		{Kind: domain.EvEntryMissed, OfferID: offerA},
		{Kind: domain.EvEntryRejected, OfferID: offerA},
		{Kind: domain.EvEntryReservationExpired, OfferID: offerA},
		{Kind: domain.EvEntryCallerLeft},
		{Kind: domain.EvEntryOverflow, Reason: domain.EndReasonLeaveEmpty},
		{Kind: domain.EvEntryEnded, Reason: domain.EndReasonCaller},
	}
	for _, s := range terminal {
		for _, ev := range every {
			cur := atStatus(s)
			got, effects, err := domain.NextEntryState(cur, ev, q, t0)
			require.ErrorIs(t, err, domain.ErrIllegalEntryTransition, "%s + %s", s, ev.Kind)
			assert.Equal(t, cur, got, "unchanged on refusal")
			assert.Nil(t, effects)
		}
	}

	refused := []struct {
		name string
		from domain.EntryStatus
		ev   domain.EntryEvent
		want error
	}{
		{"join twice", domain.EntryWaiting, domain.EntryEvent{Kind: domain.EvEntryJoin}, domain.ErrIllegalEntryTransition},
		{"offer while offered", domain.EntryOffered, domain.EntryEvent{Kind: domain.EvEntryOffered, OfferID: offerB, Agents: pids(1)}, domain.ErrIllegalEntryTransition},
		{"offer with no agent", domain.EntryWaiting, domain.EntryEvent{Kind: domain.EvEntryOffered, OfferID: offerB}, domain.ErrIllegalEntryTransition},
		{"offer with no offer id", domain.EntryWaiting, domain.EntryEvent{Kind: domain.EvEntryOffered, Agents: pids(1)}, domain.ErrIllegalEntryTransition},
		{"answer while waiting", domain.EntryWaiting, domain.EntryEvent{Kind: domain.EvEntryAnswered, OfferID: offerA, Agent: pid(1)}, domain.ErrEntryOfferMismatch},
		{"answer a stale offer", domain.EntryOffered, domain.EntryEvent{Kind: domain.EvEntryAnswered, OfferID: offerB, Agent: pid(1)}, domain.ErrEntryOfferMismatch},
		{"answer with no agent", domain.EntryOffered, domain.EntryEvent{Kind: domain.EvEntryAnswered, OfferID: offerA}, domain.ErrIllegalEntryTransition},
		{"miss while waiting", domain.EntryWaiting, domain.EntryEvent{Kind: domain.EvEntryMissed, OfferID: offerA}, domain.ErrEntryOfferMismatch},
		{"miss a stale offer", domain.EntryOffered, domain.EntryEvent{Kind: domain.EvEntryMissed, OfferID: offerB}, domain.ErrEntryOfferMismatch},
		{"expire a stale offer", domain.EntryOffered, domain.EntryEvent{Kind: domain.EvEntryReservationExpired, OfferID: offerB}, domain.ErrEntryOfferMismatch},
		{"max wait while an offer rings", domain.EntryOffered, domain.EntryEvent{Kind: domain.EvEntryOverflow, Reason: domain.EndReasonMaxWait}, domain.ErrIllegalEntryTransition},
		{"overflow without a reason", domain.EntryWaiting, domain.EntryEvent{Kind: domain.EvEntryOverflow}, domain.ErrIllegalEntryTransition},
		{"end while waiting", domain.EntryWaiting, domain.EntryEvent{Kind: domain.EvEntryEnded, Reason: domain.EndReasonCaller}, domain.ErrIllegalEntryTransition},
		{"end without a reason", domain.EntryConnected, domain.EntryEvent{Kind: domain.EvEntryEnded}, domain.ErrIllegalEntryTransition},
		{"caller left after connect", domain.EntryConnected, domain.EntryEvent{Kind: domain.EvEntryCallerLeft}, domain.ErrIllegalEntryTransition},
		{"overflow after connect", domain.EntryConnected, domain.EntryEvent{Kind: domain.EvEntryOverflow, Reason: domain.EndReasonLeaveEmpty}, domain.ErrIllegalEntryTransition},
		{"event before join", "", domain.EntryEvent{Kind: domain.EvEntryCallerLeft}, domain.ErrIllegalEntryTransition},
		{"unknown event", domain.EntryWaiting, domain.EntryEvent{Kind: "Teleport"}, domain.ErrIllegalEntryTransition},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			cur := atStatus(tc.from)
			_, effects, err := domain.NextEntryState(cur, tc.ev, q, t0)
			require.ErrorIs(t, err, tc.want)
			assert.Nil(t, effects)
		})
	}
	assert.True(t, errors.Is(domain.ErrEntryOfferMismatch, domain.ErrIllegalEntryTransition),
		"a stale offer is an illegal transition the caller can tell apart")
}

// The machine does not alias its input's slices.
func TestNextEntryState_DoesNotAliasInput(t *testing.T) {
	agents := pids(1, 2)
	got, _, err := domain.NextEntryState(atStatus(domain.EntryWaiting),
		domain.EntryEvent{Kind: domain.EvEntryOffered, OfferID: offerA, Agents: agents}, validQueue(), t0)
	require.NoError(t, err)
	agents[0] = pid(9)
	assert.Equal(t, pids(1, 2), got.LastOfferedTo)
}

// A connect the engine could not complete puts the caller back to waiting
// (pbx-queues task 3.3 correction): only for the connected entry's own
// offer and agent; RINGNOANSWER is its row.
func TestNextEntryState_ConnectFailedReturnsToWaiting(t *testing.T) {
	cur := atStatus(domain.EntryConnected)
	cur.OfferID, cur.LastOfferedTo = offerA, pids(1)
	got, effects, err := domain.NextEntryState(cur,
		domain.EntryEvent{Kind: domain.EvEntryConnectFailed, OfferID: offerA, Agent: pid(1)}, validQueue(), t0)
	require.NoError(t, err)
	assert.Equal(t, domain.EntryWaiting, got.Status)
	assert.Equal(t, uuid.Nil, got.OfferID)
	assert.True(t, got.AgentPrincipalID.IsZero())
	assert.True(t, got.ConnectedAt.IsZero())
	assert.Equal(t, pids(1), got.LastOfferedTo, "kept for the retry rule")
	assert.Equal(t, []domain.EntryEffect{{Event: domain.EntryEventRingNoAnswer}}, effects)

	for _, bad := range []struct {
		name string
		cur  domain.EntryView
		ev   domain.EntryEvent
	}{
		{"another offer", cur, domain.EntryEvent{Kind: domain.EvEntryConnectFailed, OfferID: offerB, Agent: pid(1)}},
		{"another agent", cur, domain.EntryEvent{Kind: domain.EvEntryConnectFailed, OfferID: offerA, Agent: pid(2)}},
		{"still offered", atStatus(domain.EntryOffered), domain.EntryEvent{Kind: domain.EvEntryConnectFailed, OfferID: offerA, Agent: pid(1)}},
		{"completed", atStatus(domain.EntryCompleted), domain.EntryEvent{Kind: domain.EvEntryConnectFailed, OfferID: offerA, Agent: pid(1)}},
	} {
		_, effects, err := domain.NextEntryState(bad.cur, bad.ev, validQueue(), t0)
		assert.ErrorIs(t, err, domain.ErrIllegalEntryTransition, bad.name)
		assert.Nil(t, effects, bad.name)
	}
}
