package application_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

// pbx-queues task 3.3 review: a connect that fails half-way puts the
// caller back on music and the agent leg down; outcomes survive a
// pbx-core blip; the caller's channel carries its entry; a connect stops
// the entry's other offers.

// --- the entry tag on the caller's channel (LLD-01 §23.1 Hold) -------------

func TestQueue_HoldTagsTheCallerChannelWithItsEntry(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	assert.True(t, q.mediaGW.hasOp("setvar "+callerChan+" ATSA_QUEUE_ENTRY="+q.entry.String()))
}

func TestQueue_AFailedEntryTagDoesNotFailTheHold(t *testing.T) {
	join := ports.IVRQueueJoin{EntryID: ports.NewQueueEntryID()}
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(&queueFlow{join: join, answer: true})})
	outcome := &fakeQueueOutcome{}
	h.svc.SetQueueOutcome(outcome)
	h.mediaGW.failSetVar = errors.New("channel variable refused")
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	bridge := "atsa-q-" + join.EntryID.String()
	assert.True(t, h.mediaGW.hasOp("add "+bridge+" "+callerChan))
	assert.True(t, h.mediaGW.hasOp("moh-on "+bridge+" "))
	assert.False(t, h.mediaGW.released(callerChan))
	time.Sleep(20 * time.Millisecond)
	assert.Empty(t, outcome.lefts())
}

// --- a connect that fails half-way ------------------------------------------

// Each engine step of a connect that moves a channel can fail. (The main
// bridge itself cannot be missing: an arriving call's is made on arrival,
// and only an arriving caller is queued.) The caller ends where it
// started (the holding bridge, music on), the answered agent leg is hung
// up, pbx-core hears a connect_failed miss for that agent, and another
// agent can still take the caller.
func TestQueue_AFailedConnectPutsTheCallerBackOnMusic(t *testing.T) {
	cases := []struct {
		name   string
		answer bool // the flow answered, so the caller was in the main bridge
		fail   func(q *queueHarness, main ports.BridgeID, leg ports.OriginateRequest)
		clear  func(q *queueHarness)
		check  func(t *testing.T, q *queueHarness, main ports.BridgeID, leg ports.OriginateRequest)
	}{
		{
			name:   "the caller cannot join the main bridge",
			answer: true,
			fail: func(q *queueHarness, main ports.BridgeID, _ ports.OriginateRequest) {
				q.mediaGW.addToBridgeErr = map[string]error{fmt.Sprintf("%s %s", main, callerChan): errors.New("boom")}
			},
			clear: func(q *queueHarness) { q.mediaGW.addToBridgeErr = nil },
			check: func(t *testing.T, q *queueHarness, _ ports.BridgeID, _ ports.OriginateRequest) {
				inOrder(t, q.mediaGW.opLog(),
					"moh-off "+q.qBridge,
					"remove "+q.qBridge+" "+callerChan,
					"add "+q.qBridge+" "+callerChan,
					"moh-on "+q.qBridge+" ",
				)
			},
		},
		{
			name:   "the agent cannot join the main bridge",
			answer: true,
			fail: func(q *queueHarness, main ports.BridgeID, leg ports.OriginateRequest) {
				q.mediaGW.addToBridgeErr = map[string]error{fmt.Sprintf("%s %s", main, leg.ChannelID): errors.New("boom")}
			},
			clear: func(q *queueHarness) { q.mediaGW.addToBridgeErr = nil },
			check: func(t *testing.T, q *queueHarness, main ports.BridgeID, _ ports.OriginateRequest) {
				inOrder(t, q.mediaGW.opLog(),
					fmt.Sprintf("add %s %s", main, callerChan),
					fmt.Sprintf("remove %s %s", main, callerChan),
					"add "+q.qBridge+" "+callerChan,
					"moh-on "+q.qBridge+" ",
				)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := queuedCaller(t, ports.IVRQueueJoin{}, tc.answer)
			var main ports.BridgeID
			if tc.answer {
				main = q.mainBridge(t)
			}
			a, b := q.agent("PJSIP/1001", "PJSIP/1001-desk"), q.agent("PJSIP/1002")
			o := q.offer(t, a, b)
			leg, desk, other := q.leg(t, o, 0), q.leg(t, o, 1), q.leg(t, o, 2)
			q.mediaGW.mu.Lock()
			tc.fail(q, main, leg)
			q.mediaGW.mu.Unlock()

			q.answerLeg(t, leg)

			tc.check(t, q, main, leg)
			if q.mediaGW.hasOp("moh-off " + q.qBridge) {
				assert.Equal(t, 2, q.mediaGW.countOp("moh-on "+q.qBridge+" "), "the music restarts")
			}
			assert.True(t, q.mediaGW.hasOp("hangup "+leg.ChannelID), "the answered agent leg is hung up")
			assert.True(t, q.mediaGW.hasOp("hangup "+desk.ChannelID), "the agent's other device stops too")
			assert.False(t, q.mediaGW.hasOp("hangup "+other.ChannelID), "another agent keeps ringing")
			assert.False(t, q.mediaGW.hasOp("destroy-bridge "+q.qBridge), "the holding bridge stays")
			assert.False(t, q.mediaGW.released(callerChan))
			assert.Equal(t, domain.CallPresenting, q.callStore.get(q.call.ID).State, "the caller keeps waiting")
			eventually(t, func() bool { return len(q.outcome.misses()) == 1 }, "pbx-core hears the failed attempt")
			assert.Equal(t, missedCall{o.OfferID, a.PrincipalID, ports.QueueMissedConnectFailed}, q.outcome.misses()[0])

			// The stopped legs ending are not misses of their own.
			q.legLeft(t, leg)
			q.legLeft(t, desk)
			time.Sleep(20 * time.Millisecond)
			assert.Len(t, q.outcome.misses(), 1)

			// The engine recovers: the other agent takes the caller.
			q.mediaGW.mu.Lock()
			tc.clear(q)
			q.mediaGW.mu.Unlock()
			q.answerLeg(t, other)
			assert.True(t, q.mediaGW.hasOp("destroy-bridge "+q.qBridge))
			assert.Equal(t, domain.CallActive, q.callStore.get(q.call.ID).State)
		})
	}
}

// --- Connect stops the entry's other offers --------------------------------

func TestQueue_ConnectStopsTheEntrysOtherOffers(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	a, b := q.agent("PJSIP/1001"), q.agent("PJSIP/1002")
	o1, o2 := q.offer(t, a), q.offer(t, b)
	won, lost := q.leg(t, o1, 0), q.leg(t, o2, 0)

	q.answerLeg(t, won)

	assert.True(t, q.mediaGW.hasOp("hangup "+lost.ChannelID), "the other offer's leg stops")
	q.legLeft(t, lost)
	time.Sleep(20 * time.Millisecond)
	assert.Empty(t, q.outcome.misses(), "an offer stopped by a connect is not a miss")
	require.ErrorIs(t, q.svc.Connect(context.Background(), o2.OfferID, b.PrincipalID), ports.ErrOfferGone)
	assert.Equal(t, domain.CallActive, q.callStore.get(q.call.ID).State)
}

// --- outcome delivery survives a pbx-core blip ------------------------------

func TestQueue_CallerLeftIsRetriedUntilPbxCoreTakesIt(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	q.svc.SetQueueOutcomeRetry(time.Millisecond, 2*time.Second)
	q.outcome.failNext("caller_left", 3)

	q.callerLeft(t)

	eventually(t, func() bool { return slices.Contains(q.outcome.lefts(), q.entry) }, "CallerLeft delivered")
	assert.Equal(t, 4, q.outcome.attemptsOf("caller_left"))
	assert.Len(t, q.outcome.lefts(), 1)
}

func TestQueue_EndedIsRetriedUntilPbxCoreTakesIt(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	q.svc.SetQueueOutcomeRetry(time.Millisecond, 2*time.Second)
	o := q.offer(t, q.agent("PJSIP/1001"))
	leg := q.leg(t, o, 0)
	q.answerLeg(t, leg)
	q.outcome.failNext("ended", 2)

	q.legLeft(t, leg)

	eventually(t, func() bool { return len(q.outcome.ends()) == 1 }, "Ended delivered")
	assert.Equal(t, 3, q.outcome.attemptsOf("ended"))
}

func TestQueue_MissedIsRetriedUntilPbxCoreTakesIt(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	q.svc.SetQueueOutcomeRetry(time.Millisecond, 2*time.Second)
	o := q.offer(t, q.agent("PJSIP/1001"))
	q.outcome.failNext("missed", 2)

	q.legLeft(t, q.leg(t, o, 0))

	eventually(t, func() bool { return len(q.outcome.misses()) == 1 }, "Missed delivered")
	assert.Equal(t, 3, q.outcome.attemptsOf("missed"))
}

// Delivery gives up after its budget, logged; it does not retry forever.
func TestQueue_OutcomeDeliveryGivesUpAfterItsBudget(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	q.svc.SetQueueOutcomeRetry(time.Millisecond, 40*time.Millisecond)
	q.outcome.failNext("caller_left", 1<<30)

	q.callerLeft(t)

	time.Sleep(150 * time.Millisecond)
	n := q.outcome.attemptsOf("caller_left")
	assert.Greater(t, n, 1, "the delivery was retried")
	time.Sleep(60 * time.Millisecond)
	assert.Equal(t, n, q.outcome.attemptsOf("caller_left"), "and then abandoned")
	assert.Empty(t, q.outcome.lefts())
}

// An entry's outcomes reach pbx-core in the order they happened, even
// when the first needs retrying.
func TestQueue_AnEntrysOutcomesStayInOrderAcrossRetries(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	q.svc.SetQueueOutcomeRetry(10*time.Millisecond, 2*time.Second)
	q.outcome.failNext("missed", 3)

	o1 := q.offer(t, q.agent("PJSIP/1001"))
	q.legLeft(t, q.leg(t, o1, 0))
	o2 := q.offer(t, q.agent("PJSIP/1002"))
	leg := q.leg(t, o2, 0)
	q.answerLeg(t, leg)
	q.legLeft(t, leg)

	eventually(t, func() bool { return len(q.outcome.deliveries()) == 2 }, "both outcomes delivered")
	assert.Equal(t, []string{"missed " + ports.QueueMissedNoAnswer, "ended " + ports.QueueEndedAgentLeft}, q.outcome.deliveries())
}

// One entry's retries never hold up another entry's outcomes.
func TestQueue_ARetryingEntryDoesNotHoldUpAnother(t *testing.T) {
	e1, e2 := ports.NewQueueEntryID(), ports.NewQueueEntryID()
	flow := &queueFlow{join: ports.IVRQueueJoin{EntryID: e1}, answer: true}
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	outcome := &fakeQueueOutcome{stuck: e1}
	h.svc.SetQueueOutcome(outcome)
	h.svc.SetQueueOutcomeRetry(20*time.Millisecond, 5*time.Second)
	tenant := shareddomain.NewTenantID()
	ctx := context.Background()
	require.NoError(t, h.svc.CallArrived(ctx, tenant.String(), "e_caller", "", "2000", "+1555000111", "chan-a"))
	flow.join.EntryID = e2
	require.NoError(t, h.svc.CallArrived(ctx, tenant.String(), "e_caller", "", "2000", "+1555000222", "chan-b"))

	live, err := h.svc.List(ctx, tenant)
	require.NoError(t, err)
	require.Len(t, live, 2)
	calls := map[ports.QueueEntryID]shareddomain.CallID{}
	for _, c := range live {
		require.NotNil(t, c.QueueEntry)
		calls[*c.QueueEntry] = c.CallID
	}

	require.NoError(t, h.svc.HangupCall(ctx, calls[e1], "admin"))
	require.NoError(t, h.svc.HangupCall(ctx, calls[e2], "admin"))

	require.Eventually(t, func() bool { return slices.Contains(outcome.lefts(), e2) },
		500*time.Millisecond, 5*time.Millisecond, "the second entry is told while the first retries")
	assert.NotContains(t, outcome.lefts(), e1)
}
