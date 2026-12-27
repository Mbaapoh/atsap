//go:build integration

package application_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// Task 3.6: recovery when a dispatcher acquires a queue (LLD-03 §3.3.1
// item 9, design D5). Before its first plan the new holder reads
// LiveCalls: entries with no live call close with end_reason lost (an
// abandoned caller, or a completed call whose agent gets WorkEnded), and
// live offer legs no ringing or connected entry owns are hung up.

// offerLeg is a live offer leg of the agent at ext under offer.
func offerLeg(offer telephonyports.OfferID, agent shareddomain.PrincipalID, ext shareddomain.ExtensionID) telephonyports.LiveParticipant {
	return telephonyports.LiveParticipant{ParticipantID: shareddomain.NewParticipantID(), ExtensionID: &ext, PrincipalID: &agent, QueueOffer: &offer}
}

// recoverOnce runs one dispatcher instance until it holds the queue and
// done reports true, then stops it and waits for its lock to go.
func (h *dispatchHarness) recoverOnce(t *testing.T, media *dispatchMedia, done func() bool) {
	t.Helper()
	disp := application.NewDispatcher(h.deps(media, 100*time.Millisecond))
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		disp.Run(ctx)
	}()
	defer func() {
		cancel()
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
			t.Error("the dispatcher did not stop within 10 s")
		}
	}()
	h.waitHeld(t, disp)
	require.Eventually(t, done, 10*time.Second, 20*time.Millisecond, "recovery ran")
	time.Sleep(300 * time.Millisecond) // the stray cancels follow the commits
}

func (h *dispatchHarness) entryKinds(t *testing.T, entry uuid.UUID) []ports.QueueEventKind {
	t.Helper()
	var kinds []ports.QueueEventKind
	for _, ev := range h.entryEvents(t, entry) {
		kinds = append(kinds, ev.Kind)
	}
	return kinds
}

// Scenario "Entries of calls that ended during a restart are closed".
func TestRecovery_EntriesWithoutLiveCallCloseLostAgentsReleased(t *testing.T) {
	h := newDispatchHarness(t, func(c *domain.QueueConfig) { c.WrapUpSeconds = 30 })
	ctx := context.Background()
	ana, _ := h.readyAgentAt(t, "Ana", "2101")
	ben, _ := h.readyAgentAt(t, "Ben", "2102")
	dan, _ := h.readyAgentAt(t, "Dan", "2104")
	eve, eveExt := h.readyAgentAt(t, "Eve", "2105")
	fay, fayExt := h.readyAgentAt(t, "Fay", "2106")

	// Calls that ended while nobody held the queue: a waiting caller, a
	// ringing offer to Ana, and a call connected to Ben.
	waitingGone := h.outcomeHarness.join(t)
	offeredGone := h.outcomeHarness.join(t)
	offerGone := h.offer(t, offeredGone, ana)
	connectedGone := h.outcomeHarness.join(t)
	benOffer := h.offer(t, connectedGone, ben)
	v, err := h.outcomes.Answered(ctx, benOffer, ben)
	require.NoError(t, err)
	require.Equal(t, telephonyports.ConnectVerdictConnect, v)

	// Calls still up: a waiting caller with a stray leg of an offer it no
	// longer has, a call connected to Dan, and an offer ringing Eve.
	stray := telephonyports.OfferID(uuid.New())
	waitingLive := h.outcomeHarness.join(t)
	h.liveCall(t, waitingLive, offerLeg(stray, fay, fayExt))
	connectedLive := h.outcomeHarness.join(t)
	danOffer := h.offer(t, connectedLive, dan)
	v, err = h.outcomes.Answered(ctx, danOffer, dan)
	require.NoError(t, err)
	require.Equal(t, telephonyports.ConnectVerdictConnect, v)
	h.liveCall(t, connectedLive)
	offeredLive := h.outcomeHarness.join(t)
	eveOffer := h.offer(t, offeredLive, eve)
	h.liveCall(t, offeredLive, offerLeg(eveOffer, eve, eveExt))
	// After recovery the plan may offer the live waiting caller to Ana
	// (released) or Fay; that is the dispatcher's ordinary work.

	media := &dispatchMedia{}
	h.recoverOnce(t, media, func() bool {
		return h.entryRow(t, waitingGone).Status != domain.EntryWaiting &&
			h.entryRow(t, offeredGone).Status != domain.EntryOffered &&
			h.entryRow(t, connectedGone).Status != domain.EntryConnected
	})

	for _, id := range []uuid.UUID{waitingGone, offeredGone} {
		e := h.entryRow(t, id)
		assert.Equal(t, domain.EntryAbandoned, e.Status)
		assert.Equal(t, domain.EndReasonLost, e.EndReason)
		assert.Equal(t, []ports.QueueEventKind{ports.EventEnterQueue, ports.EventAbandon}, h.entryKinds(t, id))
		assert.Len(t, h.outboxPayloads(t, application.OutboxQueueEntryAbandoned, id), 1)
	}
	rec := h.agentRec(t, ana)
	// Released (the plan after recovery may reserve her again for the
	// live caller, under a new offer).
	assert.NotEqual(t, offerGone.String(), rec.Agent.ReservedRef, "Ana's reservation is released")
	assert.Zero(t, rec.Agent.MissedInRow, "not a miss")
	assert.Contains(t, media.cancels(), offerGone.String()+":"+domain.CancelCallerAbandoned)

	e := h.entryRow(t, connectedGone)
	assert.Equal(t, domain.EntryCompleted, e.Status)
	assert.Equal(t, domain.EndReasonLost, e.EndReason)
	assert.Equal(t, []ports.QueueEventKind{ports.EventEnterQueue, ports.EventConnect, ports.EventCompleteCaller}, h.entryKinds(t, connectedGone))
	completed := h.outboxPayloads(t, application.OutboxQueueEntryCompleted, connectedGone)
	require.Len(t, completed, 1)
	assert.Equal(t, domain.EndReasonLost, completed[0]["reason"])
	assert.Equal(t, domain.AgentWrapUp, h.agentRec(t, ben).Agent.State, "Ben gets WorkEnded")

	live := h.entryRow(t, waitingLive)
	assert.Empty(t, live.EndReason, "a live caller is kept")
	assert.Contains(t, []domain.EntryStatus{domain.EntryWaiting, domain.EntryOffered}, live.Status)
	assert.Equal(t, domain.EntryConnected, h.entryRow(t, connectedLive).Status)
	assert.Equal(t, domain.AgentBusy, h.agentRec(t, dan).Agent.State)
	assert.Equal(t, domain.EntryOffered, h.entryRow(t, offeredLive).Status)
	assert.Equal(t, domain.AgentReserved, h.agentRec(t, eve).Agent.State)

	assert.Contains(t, media.cancels(), stray.String()+":answered_elsewhere", "the stray leg is hung up")
	for _, c := range media.cancels() {
		assert.NotContains(t, c, eveOffer.String(), "a ringing offer is left alone")
		assert.NotContains(t, c, danOffer.String(), "a connected offer is left alone")
	}

	// Idempotent: the next holder's recovery changes nothing.
	before := map[uuid.UUID][]ports.QueueEventKind{}
	for _, id := range []uuid.UUID{waitingGone, offeredGone, connectedGone, connectedLive, offeredLive} {
		before[id] = h.entryKinds(t, id)
	}
	again := &dispatchMedia{}
	h.recoverOnce(t, again, func() bool { return true })
	for id, kinds := range before {
		assert.Equal(t, kinds, h.entryKinds(t, id), "entry %s unchanged", id)
	}
	assert.Len(t, h.outboxPayloads(t, application.OutboxQueueEntryAbandoned, waitingGone), 1)
	assert.Len(t, h.outboxPayloads(t, application.OutboxQueueEntryCompleted, connectedGone), 1)
	assert.Equal(t, domain.AgentWrapUp, h.agentRec(t, ben).Agent.State)
	assert.Equal(t, domain.AgentBusy, h.agentRec(t, dan).Agent.State)
}

// Recovery runs before the first plan: a caller whose call is gone is
// never offered by the new holder.
func TestRecovery_RunsBeforeTheFirstPlan(t *testing.T) {
	h := newDispatchHarness(t, nil)
	h.readyAgentAt(t, "Ana", "2101")
	gone := h.outcomeHarness.join(t)
	live := h.join(t)

	media := &dispatchMedia{}
	h.recoverOnce(t, media, func() bool { return len(media.forEntry(live)) == 1 })
	assert.Empty(t, media.forEntry(gone), "the lost caller is not offered")
	assert.Equal(t, domain.EntryAbandoned, h.entryRow(t, gone).Status)
	assert.Equal(t, domain.EndReasonLost, h.entryRow(t, gone).EndReason)
}
