//go:build integration

package application_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identityapp "atsap-api/internal/identity/application"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// Task 4.3: the end of the wait (LLD-03 §3.3.2, design D5, D6). The join
// rules (full, join-empty) refuse in JoinQueue before an entry exists; max
// wait and leave-empty are the dispatcher tick's; every exit's destination
// is resolved through the flow resolver, with routing_hops cutting a loop.

// reconfigure updates the harness queue's configuration.
func (h *outcomeHarness) reconfigure(t *testing.T, change func(*domain.QueueConfig)) {
	t.Helper()
	cfg := h.queue.Config
	change(&cfg)
	q, err := h.svc.UpdateQueue(h.ctx, ports.UpdateQueueCommand{TenantID: h.tenant, QueueID: h.queue.ID, Config: cfg, ETag: h.queue.ETag})
	require.NoError(t, err)
	h.queue = q
}

// tenantEvents is every queue_events row of the tenant of kind.
func (h *outcomeHarness) tenantEvents(t *testing.T, kind ports.QueueEventKind) []ports.QueueEvent {
	t.Helper()
	var all []ports.QueueEvent
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		all, err = pbxpg.NewQueueEventStore().ListEvents(ctx, tx, h.tenant, ports.QueueEventFilter{})
		return err
	}))
	var out []ports.QueueEvent
	for _, ev := range all {
		if ev.Kind == kind {
			out = append(out, ev)
		}
	}
	return out
}

// loggedInAgent is a member logged in at a registered extension, then
// set to state (Ready or NotReady).
func (h *outcomeHarness) loggedInAgent(t *testing.T, name, number string, notReady bool) shareddomain.PrincipalID {
	t.Helper()
	p := h.readyAgent(t, name, number)
	if notReady {
		pctx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: h.tenant, PrincipalID: p})
		_, err := h.agents.SetAgentState(pctx, ports.SetAgentStateCommand{TenantID: h.tenant, Reason: "LUNCH"})
		require.NoError(t, err)
		require.Equal(t, domain.AgentNotReady, h.agentRec(t, p).Agent.State)
	}
	return p
}

// Scenario "A full queue with no full destination gives busy": with
// max_waiting callers already waiting, a join is refused busy (queue_full,
// SIP 486 before answer) and records FULL naming the queue and the call;
// no entry is made. With a full destination the join goes there instead.
func TestJoin_FullWithoutDestinationRefusedWithFullEvent(t *testing.T) {
	h := newOutcomeHarness(t, func(c *domain.QueueConfig) { c.MaxWaiting = 1 })
	first := h.join(t)

	cmd := h.joinCmd(0)
	res, err := h.svc.JoinQueue(context.Background(), cmd)
	require.NoError(t, err)
	assert.Nil(t, res.Joined)
	assert.Nil(t, res.Next)
	assert.Equal(t, ports.RefusedQueueFull, res.Refused)
	assert.True(t, res.Busy, "a full queue with no destination refuses busy")

	full := h.tenantEvents(t, ports.EventFull)
	require.Len(t, full, 1)
	assert.Equal(t, h.queue.ID, full[0].QueueID)
	assert.Equal(t, uuid.UUID(cmd.CallID), full[0].CallID)
	assert.Equal(t, uuid.Nil, full[0].EntryID, "no entry exists for a refused join")
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM queue_entries`), "only the first caller has an entry")

	// Through the flow resolver the refusal is the busy resolution.
	f := h.createFlow(t, "4531")
	require.NoError(t, h.publishCandidate(t, f.ID, graphDoc("q", map[string]string{
		"q": gotoNode("queue", domain.QueueRef{QueueID: h.queue.ID}.String()),
	})))
	flow, target := h.arriveAt(t, "4531", shareddomain.NewCallID())
	got, err := flow.Resolve(context.Background(), target)
	require.NoError(t, err)
	assert.Equal(t, telephonyports.IVRResolution{Refused: "queue_full", Busy: true}, got)

	// A full destination takes the caller instead.
	dest := &domain.FlowDestination{Kind: domain.FlowDestHangup, Ref: "queue_busy"}
	h.reconfigure(t, func(c *domain.QueueConfig) { c.Full = dest })
	res, err = h.svc.JoinQueue(context.Background(), h.joinCmd(0))
	require.NoError(t, err)
	require.NotNil(t, res.Next)
	assert.Equal(t, *dest, *res.Next)
	assert.False(t, res.Busy)
	assert.Len(t, h.tenantEvents(t, ports.EventFull), 3)
	assert.Equal(t, domain.EntryWaiting, h.entryRow(t, first).Status)
}

// Concurrent joins are serialised per queue (review of task 4.3): N
// callers joining a queue with max_waiting 1 at once leave exactly one
// waiting; every other join is refused busy with FULL.
func TestJoin_ConcurrentJoinsNeverPassMaxWaiting(t *testing.T) {
	h := newOutcomeHarness(t, func(c *domain.QueueConfig) { c.MaxWaiting = 1 })
	const n = 8
	var (
		wg      sync.WaitGroup
		start   = make(chan struct{})
		results = make([]ports.QueueJoinResult, n)
		errs    = make([]error, n)
	)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results[i], errs[i] = h.svc.JoinQueue(context.Background(), h.joinCmd(0))
		}()
	}
	close(start)
	wg.Wait()

	joined, full := 0, 0
	for i := range n {
		require.NoError(t, errs[i])
		switch {
		case results[i].Joined != nil:
			joined++
		case results[i].Refused == ports.RefusedQueueFull && results[i].Busy:
			full++
		}
	}
	assert.Equal(t, 1, joined, "exactly one caller holds")
	assert.Equal(t, n-1, full, "every other join is refused full")
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM queue_entries`))
	assert.Len(t, h.tenantEvents(t, ports.EventFull), n-1)
}

// Scenario "A queue with nobody logged in refuses to hold the caller":
// join_when staffed with every member logged out sends the join to the
// no-agents destination, else the overflow, with JOINEMPTY; join_when
// ready refuses while the only agent is NotReady; once someone is staffed
// the caller joins.
func TestJoin_EmptyGoesToNoAgentsElseOverflowWithJoinEmpty(t *testing.T) {
	noAgents := &domain.FlowDestination{Kind: domain.FlowDestHangup, Ref: "queue_closed"}
	h := newOutcomeHarness(t, func(c *domain.QueueConfig) {
		c.JoinWhen = domain.JoinStaffed
		c.NoAgents = noAgents
	})

	cmd := h.joinCmd(0)
	res, err := h.svc.JoinQueue(context.Background(), cmd)
	require.NoError(t, err)
	assert.Nil(t, res.Joined)
	require.NotNil(t, res.Next)
	assert.Equal(t, *noAgents, *res.Next, "the no-agents destination")
	empty := h.tenantEvents(t, ports.EventJoinEmpty)
	require.Len(t, empty, 1)
	assert.Equal(t, h.queue.ID, empty[0].QueueID)
	assert.Equal(t, uuid.UUID(cmd.CallID), empty[0].CallID)

	h.reconfigure(t, func(c *domain.QueueConfig) { c.NoAgents = nil })
	res, err = h.svc.JoinQueue(context.Background(), h.joinCmd(0))
	require.NoError(t, err)
	require.NotNil(t, res.Next)
	assert.Equal(t, *h.queue.Config.Overflow, *res.Next, "else the overflow destination")

	h.loggedInAgent(t, "Ana Ndip", "2001", true)
	h.reconfigure(t, func(c *domain.QueueConfig) { c.JoinWhen = domain.JoinReady })
	res, err = h.svc.JoinQueue(context.Background(), h.joinCmd(0))
	require.NoError(t, err)
	assert.Nil(t, res.Joined, "join_when ready: a NotReady agent is nobody to wait for")
	assert.Len(t, h.tenantEvents(t, ports.EventJoinEmpty), 3)
	assert.Zero(t, h.countTenantRow(t, `SELECT count(*) FROM queue_entries`))

	h.reconfigure(t, func(c *domain.QueueConfig) { c.JoinWhen = domain.JoinStaffed })
	res, err = h.svc.JoinQueue(context.Background(), h.joinCmd(0))
	require.NoError(t, err)
	assert.NotNil(t, res.Joined, "join_when staffed: a logged-in agent admits the caller")
}

// Scenario "A loop of queue destinations is cut": a queue whose
// no-agents destination is the flow that sends callers to it bounces the
// caller; every bounce counts a routing hop, and the fifth queue join is
// refused queue_loop.
func TestJoin_FiveHopsRefusedQueueLoop(t *testing.T) {
	h := newOutcomeHarness(t, func(c *domain.QueueConfig) { c.JoinWhen = domain.JoinStaffed })
	f := h.createFlow(t, "4532")
	h.reconfigure(t, func(c *domain.QueueConfig) {
		c.NoAgents = &domain.FlowDestination{Kind: domain.FlowDestFlow, Ref: f.ID.String()}
	})
	require.NoError(t, h.publishCandidate(t, f.ID, graphDoc("q", map[string]string{
		"q": gotoNode("queue", domain.QueueRef{QueueID: h.queue.ID}.String()),
	})))

	flow, target := h.arriveAt(t, "4532", shareddomain.NewCallID())
	var got telephonyports.IVRResolution
	for range ports.MaxRoutingHops + 1 {
		var err error
		got, err = flow.Resolve(context.Background(), target)
		require.NoError(t, err)
		if got.Flow == nil {
			break
		}
		// The bounce enters the flow again; it routes to the queue again.
		flow = got.Flow
		_, _, cmds := flow.Step(flow.Entry(), 0, telephonyports.IVREvent{Kind: telephonyports.IVREventEntered}, time.Now().UTC())
		require.NotEmpty(t, cmds)
		require.Equal(t, telephonyports.IVRCommandRoute, cmds[len(cmds)-1].Kind)
		target = cmds[len(cmds)-1].Target
	}
	assert.Equal(t, telephonyports.IVRResolution{Refused: ports.RefusedQueueLoop}, got)
	assert.Len(t, h.tenantEvents(t, ports.EventJoinEmpty), ports.MaxRoutingHops, "five refused joins, then the cut")
}

// Scenario "The maximum wait sends the caller to the overflow
// destination": a waiting caller past max_wait_seconds is closed
// overflowed (max_wait, EXITWITHTIMEOUT with the wait, the outbox
// pbx.queue_entry_overflowed fact), and telephony is told to Leave with
// the overflow destination resolved through the flow resolver.
func TestTick_MaxWaitOverflowsWithEvent(t *testing.T) {
	h := newDispatchHarness(t, func(c *domain.QueueConfig) {
		c.MaxWaitSeconds = 30
		c.LeaveWhen = domain.LeaveNever
	})
	ext := h.createExtension(t, "2090").Extension.ID
	overflow := domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: ext.String()}
	h.reconfigure(t, func(c *domain.QueueConfig) { c.Overflow = &overflow })
	entry := h.join(t)
	media := &dispatchMedia{}
	d := h.start(t, h.deps(media, 100*time.Millisecond))
	h.waitHeld(t, d)

	time.Sleep(2 * time.Second)
	require.Equal(t, domain.EntryWaiting, h.entryRow(t, entry).Status, "inside the maximum wait")
	require.Empty(t, media.leaves(entry))

	h.clock.advance(31 * time.Second)
	require.Eventually(t, func() bool { return len(media.leaves(entry)) == 1 }, 5*time.Second, 50*time.Millisecond)
	left := media.leaves(entry)[0]
	require.NotNil(t, left.Destination, "the overflow extension rings")
	require.NotNil(t, left.Destination.ExtensionID)
	assert.Equal(t, ext, *left.Destination.ExtensionID)

	e := h.entryRow(t, entry)
	assert.Equal(t, domain.EntryOverflowed, e.Status)
	assert.Equal(t, domain.EndReasonMaxWait, e.EndReason)
	require.NotNil(t, e.Overflow)
	assert.Equal(t, overflow, *e.Overflow)

	evs := h.entryEvents(t, entry)
	require.NotEmpty(t, evs)
	last := evs[len(evs)-1]
	assert.Equal(t, ports.EventExitWithTimeout, last.Kind)
	assert.Positive(t, last.Data.WaitedMS)

	facts := h.outboxPayloads(t, application.OutboxQueueEntryOverflowed, entry)
	require.Len(t, facts, 1)
	assert.Equal(t, entry.String(), facts[0]["entry_id"])
	assert.Equal(t, domain.EndReasonMaxWait, facts[0]["reason"])
	assert.Equal(t, string(domain.FlowDestExtension), facts[0]["destination_kind"])

	time.Sleep(1500 * time.Millisecond)
	assert.Len(t, media.leaves(entry), 1, "an overflowed caller is sent once")
}

// Scenario "Every agent logging out moves waiting callers after the grace
// period": after the last member logs out, a waiting caller stays for
// leave_grace_seconds, then is closed overflowed (leave_empty, EXITEMPTY)
// and sent to the no-agents destination.
func TestTick_LeaveEmptyAfterGrace(t *testing.T) {
	noAgents := domain.FlowDestination{Kind: domain.FlowDestHangup, Ref: "queue_closed"}
	h := newDispatchHarness(t, func(c *domain.QueueConfig) { c.NoAgents = &noAgents })
	ana := h.readyAgent(t, "Ana Ndip", "2001")
	h.regs.set(h.agentExtension(t, ana), false) // logged in but not offered
	entry := h.join(t)
	pctx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: h.tenant, PrincipalID: ana})
	_, err := h.agents.LogoutAgent(pctx, h.tenant, shareddomain.PrincipalID{})
	require.NoError(t, err)
	require.Equal(t, domain.AgentLoggedOut, h.agentRec(t, ana).Agent.State)

	media := &dispatchMedia{}
	d := h.start(t, h.deps(media, 100*time.Millisecond))
	h.waitHeld(t, d)
	h.clock.advance(25 * time.Second)
	time.Sleep(2 * time.Second)
	require.Equal(t, domain.EntryWaiting, h.entryRow(t, entry).Status, "inside the grace")

	h.clock.advance(6 * time.Second)
	require.Eventually(t, func() bool { return len(media.leaves(entry)) == 1 }, 5*time.Second, 50*time.Millisecond)
	assert.Equal(t, telephonyports.IVRResolution{Refused: "queue_closed"}, media.leaves(entry)[0])

	e := h.entryRow(t, entry)
	assert.Equal(t, domain.EntryOverflowed, e.Status)
	assert.Equal(t, domain.EndReasonLeaveEmpty, e.EndReason)
	evs := h.entryEvents(t, entry)
	assert.Equal(t, ports.EventExitEmpty, evs[len(evs)-1].Kind)
}

// agentExtension is the extension p logged in at.
func (h *outcomeHarness) agentExtension(t *testing.T, p shareddomain.PrincipalID) shareddomain.ExtensionID {
	t.Helper()
	ext, err := shareddomain.ParseExtensionID(h.agentRec(t, p).Agent.ExtensionID)
	require.NoError(t, err)
	return ext
}

// failingLeaveMedia is dispatchMedia whose Leave records the resolution,
// then fails as the engine would for a caller still there.
type failingLeaveMedia struct {
	*dispatchMedia
}

func (f failingLeaveMedia) Leave(ctx context.Context, entry telephonyports.QueueEntryID, next telephonyports.IVRResolution) error {
	_ = f.dispatchMedia.Leave(ctx, entry, next)
	return errors.New("engine refused the redirect")
}

// overflowFailedHarness is a queue whose caller waits past max_wait with a
// logged-in agent who is never offered (phone unregistered), so the exit
// fires with an agent to check afterwards.
func overflowFailedHarness(t *testing.T) (*dispatchHarness, shareddomain.PrincipalID, shareddomain.ExtensionID) {
	t.Helper()
	h := newDispatchHarness(t, func(c *domain.QueueConfig) {
		c.MaxWaitSeconds = 30
		c.LeaveWhen = domain.LeaveNever
	})
	ext := h.createExtension(t, "2091").Extension.ID
	h.reconfigure(t, func(c *domain.QueueConfig) {
		c.Overflow = &domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: ext.String()}
	})
	ana := h.readyAgent(t, "Ana Ndip", "2001")
	h.regs.set(h.agentExtension(t, ana), false)
	return h, ana, ext
}

// assertOverflowFailedEntry checks the entry was closed overflowed by the
// maximum wait with its EXITWITHTIMEOUT event and outbox fact, and the
// agent is left Ready with no reservation.
func assertOverflowFailedEntry(t *testing.T, h *dispatchHarness, entry uuid.UUID, ana shareddomain.PrincipalID) {
	t.Helper()
	e := h.entryRow(t, entry)
	assert.Equal(t, domain.EntryOverflowed, e.Status)
	assert.Equal(t, domain.EndReasonMaxWait, e.EndReason)
	evs := h.entryEvents(t, entry)
	require.NotEmpty(t, evs)
	assert.Equal(t, ports.EventExitWithTimeout, evs[len(evs)-1].Kind)
	facts := h.outboxPayloads(t, application.OutboxQueueEntryOverflowed, entry)
	require.Len(t, facts, 1)
	assert.Equal(t, domain.EndReasonMaxWait, facts[0]["reason"])
	rec := h.agentRec(t, ana)
	assert.Equal(t, domain.AgentReady, rec.Agent.State, "no agent is left held by the failed exit")
	assert.Equal(t, uuid.Nil, rec.ReservationID)
}

// Scenario "An overflow destination that cannot be resolved ends the
// call": the overflow is a second queue switched off after the save, so
// at the exit the flow resolver fails; the entry is still closed
// overflowed with its event and fact, and telephony is told to end the
// call overflow_failed, once.
func TestTick_UnresolvableOverflowEndsCallOverflowFailed(t *testing.T) {
	h, ana, _ := overflowFailedHarness(t)
	sales := h.createQueue(t, newQueueConfig("Sales"))
	h.reconfigure(t, func(c *domain.QueueConfig) {
		c.Overflow = &domain.FlowDestination{Kind: domain.FlowDestQueue, Ref: domain.QueueRef{QueueID: sales.ID}.String()}
	})
	off := sales.Config
	off.Enabled = false
	_, err := h.svc.UpdateQueue(h.ctx, ports.UpdateQueueCommand{TenantID: h.tenant, QueueID: sales.ID, Config: off, ETag: sales.ETag})
	require.NoError(t, err)
	entry := h.join(t)
	media := &dispatchMedia{}
	d := h.start(t, h.deps(media, 100*time.Millisecond))
	h.waitHeld(t, d)

	h.clock.advance(31 * time.Second)
	require.Eventually(t, func() bool { return len(media.leaves(entry)) == 1 }, 5*time.Second, 50*time.Millisecond)
	assert.Equal(t, telephonyports.IVRResolution{Refused: application.QueueOverflowFailed}, media.leaves(entry)[0])
	assertOverflowFailedEntry(t, h, entry, ana)

	time.Sleep(1500 * time.Millisecond)
	assert.Len(t, media.leaves(entry), 1, "the call is ended once")
}

// Scenario "A Leave the engine refuses ends the call": the overflow
// resolves, but telephony refuses the Leave while the caller is still
// there; the dispatcher then ends the call overflow_failed, and when that
// Leave fails too it gives up (logged) without retrying. The entry stays
// closed overflowed with its event and fact.
func TestTick_RefusedLeaveEndsCallOverflowFailed(t *testing.T) {
	h, ana, ext := overflowFailedHarness(t)
	entry := h.join(t)
	media := failingLeaveMedia{dispatchMedia: &dispatchMedia{}}
	d := h.start(t, h.deps(media, 100*time.Millisecond))
	h.waitHeld(t, d)

	h.clock.advance(31 * time.Second)
	require.Eventually(t, func() bool { return len(media.leaves(entry)) == 2 }, 5*time.Second, 50*time.Millisecond)
	left := media.leaves(entry)
	require.NotNil(t, left[0].Destination, "first the overflow extension")
	require.NotNil(t, left[0].Destination.ExtensionID)
	assert.Equal(t, ext, *left[0].Destination.ExtensionID)
	assert.Equal(t, telephonyports.IVRResolution{Refused: application.QueueOverflowFailed}, left[1], "then the call is ended")
	assertOverflowFailedEntry(t, h, entry, ana)

	time.Sleep(1500 * time.Millisecond)
	assert.Len(t, media.leaves(entry), 2, "a failed end is not retried")
}
