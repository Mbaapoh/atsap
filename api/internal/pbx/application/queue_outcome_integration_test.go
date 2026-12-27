//go:build integration

package application_test

import (
	"context"
	"encoding/json"
	"fmt"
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

// Task 3.4: QueueService.Join behind the flow resolver, and pbx-core's
// QueueOutcome (design D5). The dispatcher is task 3.5, so offers here are
// made the way it will make them: the agents reserved with reserved_ref =
// the offer id, then the entry claimed under that offer.

// fakeQueueMedia is telephony's QueueMedia, faked at the port: it records
// the offers pbx-core cancels.
type fakeQueueMedia struct {
	mu        sync.Mutex
	cancelled []string
}

func (f *fakeQueueMedia) Hold(context.Context, telephonyports.QueueEntryID, shareddomain.CallID, telephonyports.QueueHold) error {
	return nil
}
func (f *fakeQueueMedia) Offer(context.Context, telephonyports.QueueOffer) error { return nil }
func (f *fakeQueueMedia) Cancel(_ context.Context, offer telephonyports.OfferID, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, offer.String()+":"+reason)
	return nil
}
func (f *fakeQueueMedia) Connect(context.Context, telephonyports.OfferID, shareddomain.PrincipalID) error {
	return nil
}

func (f *fakeQueueMedia) Announce(context.Context, telephonyports.QueueEntryID, []string) error {
	return nil
}
func (f *fakeQueueMedia) Leave(context.Context, telephonyports.QueueEntryID, telephonyports.IVRResolution) error {
	return nil
}
func (f *fakeQueueMedia) Refuse(context.Context, telephonyports.QueueEntryID, string) error {
	return nil
}

func (f *fakeQueueMedia) cancels() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cancelled...)
}

type outcomeHarness struct {
	*queueHarness
	agents     *application.AgentService
	agentStore *pbxpg.AgentStore
	entries    *pbxpg.QueueEntryStore
	regs       *fakeRegistrations
	roles      *roleAuthorizer
	outcomes   *application.QueueOutcomes
	media      *fakeQueueMedia
	queue      ports.QueueView
	positions  int
}

func newOutcomeHarness(t *testing.T, configure func(*domain.QueueConfig)) *outcomeHarness {
	t.Helper()
	qh := newQueueHarness(t)
	regs := &fakeRegistrations{registered: map[shareddomain.ExtensionID]bool{}}
	roles := &roleAuthorizer{roles: map[shareddomain.PrincipalID]string{}}
	agentStore := pbxpg.NewAgentStore()
	entries := pbxpg.NewQueueEntryStore()
	events := pbxpg.NewQueueEventStore()
	outbox := pbxpg.NewOutboxStore()
	agents := application.NewAgentService(qh.pool, application.AgentDeps{
		Agents: agentStore, Extensions: pbxpg.NewStore(), Assignments: pbxpg.NewAssignmentStore(),
		Registrations: regs, Principals: qh.identity, Authz: roles, Audit: qh.identity,
		Memberships: pbxpg.NewQueueStore(), Events: events,
	})
	qh.svc = qh.svc.WithQueueEntries(application.QueueEntryDeps{Entries: entries, Events: events, Outbox: outbox, Waker: agentStore,
		Members: pbxpg.NewDispatchStore()})
	media := &fakeQueueMedia{}
	outcomes := application.NewQueueOutcomes(qh.pool, application.QueueOutcomeDeps{
		Agents: agents, Entries: entries, Events: events, Queues: pbxpg.NewQueueStore(), Outbox: outbox,
		Locator: pbxpg.NewQueueEntryLocator(qh.pool), Waker: agentStore,
	})
	outcomes.SetMedia(media)
	cfg := newQueueConfig("Support")
	cfg.JoinPrompt = "sound:queue-welcome"
	// The slice-3 scenarios join callers before any agent logs in, so the
	// fixture queue admits them whoever is staffed (the join rules are
	// task 4.3's, tested in overflow_integration_test.go).
	cfg.JoinWhen = domain.JoinAlways
	if configure != nil {
		configure(&cfg)
	}
	h := &outcomeHarness{queueHarness: qh, agents: agents, agentStore: agentStore, entries: entries, regs: regs,
		roles: roles, outcomes: outcomes, media: media}
	h.queue = h.createQueue(t, cfg)
	return h
}

// readyAgent makes a member of the queue, logged in Ready at a registered
// extension of their own.
func (h *outcomeHarness) readyAgent(t *testing.T, name, number string) shareddomain.PrincipalID {
	t.Helper()
	p := h.person(t, name)
	h.roles.mu.Lock()
	h.roles.roles[p] = "AGENT"
	h.roles.mu.Unlock()
	ext := h.withExtension(t, p, number)
	h.positions++
	_, err := h.addMember(p, h.queue.ID, h.positions)
	require.NoError(t, err)
	h.regs.set(ext, true)
	pctx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: h.tenant, PrincipalID: p})
	_, err = h.agents.LoginAgent(pctx, h.tenant, "")
	require.NoError(t, err)
	require.Equal(t, domain.AgentReady, h.agentRec(t, p).Agent.State)
	return p
}

func (h *outcomeHarness) joinCmd(priority int) ports.QueueJoinCommand {
	return ports.QueueJoinCommand{TenantID: h.tenant, CallID: shareddomain.NewCallID(),
		Queue: domain.QueueRef{QueueID: h.queue.ID, Priority: priority}, CallerNumber: "+237670000001", DialledNumber: "+237222000000"}
}

func (h *outcomeHarness) join(t *testing.T) uuid.UUID {
	t.Helper()
	res, err := h.svc.JoinQueue(context.Background(), h.joinCmd(0))
	require.NoError(t, err)
	require.NotNil(t, res.Joined)
	return res.Joined.EntryID
}

// offer is the dispatcher's reserve-and-claim (task 3.5) for agents.
func (h *outcomeHarness) offer(t *testing.T, entry uuid.UUID, agents ...shareddomain.PrincipalID) telephonyports.OfferID {
	t.Helper()
	offer := uuid.New()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		for _, a := range agents {
			_, ok, err := h.agentStore.Reserve(ctx, tx, h.tenant, a, ports.AgentReservation{ID: uuid.New(), Kind: "queue", Ref: offer, TTL: 25 * time.Second})
			if err != nil {
				return err
			}
			require.True(t, ok, "agent %s is Ready", a)
		}
		_, err := h.entries.ClaimEntry(ctx, tx, h.tenant, entry, offer, agents)
		return err
	}))
	return telephonyports.OfferID(offer)
}

func (h *outcomeHarness) entryRow(t *testing.T, id uuid.UUID) ports.QueueEntry {
	t.Helper()
	var e ports.QueueEntry
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		e, err = h.entries.GetEntry(ctx, tx, h.tenant, id)
		return err
	}))
	return e
}

func (h *outcomeHarness) agentRec(t *testing.T, p shareddomain.PrincipalID) ports.AgentRecord {
	t.Helper()
	var rec ports.AgentRecord
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		rec, err = h.agentStore.GetAgent(ctx, tx, h.tenant, p)
		return err
	}))
	return rec
}

func (h *outcomeHarness) entryEvents(t *testing.T, entry uuid.UUID) []ports.QueueEvent {
	t.Helper()
	var out []ports.QueueEvent
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = pbxpg.NewQueueEventStore().ListEvents(ctx, tx, h.tenant, ports.QueueEventFilter{EntryID: entry})
		return err
	}))
	return out
}

func (h *outcomeHarness) agentEvents(t *testing.T, p shareddomain.PrincipalID) []ports.QueueEvent {
	t.Helper()
	var out []ports.QueueEvent
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = pbxpg.NewQueueEventStore().ListEvents(ctx, tx, h.tenant, ports.QueueEventFilter{PrincipalID: p})
		return err
	}))
	return out
}

// outboxPayloads returns the payloads of the entry's outbox rows of
// eventType, oldest first.
func (h *outcomeHarness) outboxPayloads(t *testing.T, eventType string, entry uuid.UUID) []map[string]any {
	t.Helper()
	var out []map[string]any
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT payload::text FROM outbox WHERE event_type = $1 AND aggregate_id = $2 ORDER BY created_at, id`,
			eventType, entry)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw string
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(raw), &m); err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	}))
	return out
}

func entryID(id uuid.UUID) telephonyports.QueueEntryID { return telephonyports.QueueEntryID(id) }

// --- Join --------------------------------------------------------------------

// Design D5 "Join": one transaction inserts the waiting entry, appends
// ENTERQUEUE and the outbox pbx.queue_entry_joined fact, and sends
// acd_wake for the queue, delivered when it commits.
func TestJoinQueue_WaitingEntryEnterQueueOutboxAndWake(t *testing.T) {
	h := newOutcomeHarness(t, nil)
	conn, err := pgx.Connect(context.Background(), testDatabaseURL(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	_, err = conn.Exec(context.Background(), `LISTEN acd_wake`)
	require.NoError(t, err)

	cmd := h.joinCmd(3)
	res, err := h.svc.JoinQueue(context.Background(), cmd)
	require.NoError(t, err)
	require.NotNil(t, res.Joined)
	assert.Nil(t, res.Next)
	assert.Empty(t, res.Refused)
	assert.Equal(t, "sound:queue-welcome", res.Joined.JoinPrompt)
	assert.Equal(t, ports.DefaultMOHClass, res.Joined.MOHClass)

	e := h.entryRow(t, res.Joined.EntryID)
	assert.Equal(t, domain.EntryWaiting, e.Status)
	assert.Equal(t, 3, e.Priority)
	assert.Equal(t, h.queue.ID, e.QueueID)
	assert.Equal(t, uuid.UUID(cmd.CallID), e.CallID)
	assert.Equal(t, "+237670000001", e.CallerNumber)
	assert.Equal(t, "+237222000000", e.DialledNumber)
	assert.Zero(t, e.RoutingHops)

	evs := h.entryEvents(t, e.ID)
	require.Len(t, evs, 1)
	assert.Equal(t, ports.EventEnterQueue, evs[0].Kind)
	assert.Equal(t, h.queue.ID, evs[0].QueueID)
	assert.Equal(t, e.CallID, evs[0].CallID)

	joined := h.outboxPayloads(t, application.OutboxQueueEntryJoined, e.ID)
	require.Len(t, joined, 1)
	assert.Equal(t, e.ID.String(), joined[0]["entry_id"])
	assert.Equal(t, h.queue.ID.String(), joined[0]["queue_id"])
	assert.Equal(t, e.CallID.String(), joined[0]["call_id"])
	assert.EqualValues(t, 3, joined[0]["priority"])

	wctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	n, err := conn.WaitForNotification(wctx)
	require.NoError(t, err, "the join wakes the queue's dispatcher")
	assert.Equal(t, h.tenant.String()+":"+h.queue.ID.String(), n.Payload, "ids only")
}

// Design D5: a second join for a call with a live entry goes to the
// queue's overflow destination; a call that has passed through five
// queues is refused queue_loop; a disabled or missing queue is a failed
// join. None of them inserts an entry.
func TestJoinQueue_LiveEntryOverflowsLoopRefusedDisabledFails(t *testing.T) {
	h := newOutcomeHarness(t, nil)
	cmd := h.joinCmd(0)
	_, err := h.svc.JoinQueue(context.Background(), cmd)
	require.NoError(t, err)

	again, err := h.svc.JoinQueue(context.Background(), cmd)
	require.NoError(t, err)
	assert.Nil(t, again.Joined)
	require.NotNil(t, again.Next, "a second live join is overflow")
	assert.Equal(t, *h.queue.Config.Overflow, *again.Next)

	loop := h.joinCmd(0)
	loop.RoutingHops = ports.MaxRoutingHops
	res, err := h.svc.JoinQueue(context.Background(), loop)
	require.NoError(t, err)
	assert.Equal(t, ports.RefusedQueueLoop, res.Refused)
	assert.Nil(t, res.Joined)

	missing := h.joinCmd(0)
	missing.Queue.QueueID = uuid.New()
	_, err = h.svc.JoinQueue(context.Background(), missing)
	require.ErrorIs(t, err, ports.ErrQueueNotFound)

	cfg := h.queue.Config
	cfg.Enabled = false
	_, err = h.svc.UpdateQueue(h.ctx, ports.UpdateQueueCommand{TenantID: h.tenant, QueueID: h.queue.ID, Config: cfg, ETag: h.queue.ETag})
	require.NoError(t, err)
	_, err = h.svc.JoinQueue(context.Background(), h.joinCmd(0))
	require.ErrorIs(t, err, ports.ErrQueueDisabled)

	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM queue_entries`), "only the first join made an entry")
}

// Scenario "A menu option enters a queue" (task 3.4): a published goto
// queue resolves at call time to the Queue branch, joining the call with
// the option's priority and the number it dialled.
func TestResolveQueueDestination_FlowOptionJoinsWithPriority(t *testing.T) {
	h := newOutcomeHarness(t, nil)
	f := h.createFlow(t, "4530")
	require.NoError(t, h.publishCandidate(t, f.ID, graphDoc("q", map[string]string{
		"q": gotoNode("queue", domain.QueueRef{QueueID: h.queue.ID, Priority: 3}.String()),
	})))
	callID := shareddomain.NewCallID()
	flow, target := h.arriveAt(t, "4530", callID)
	assert.Equal(t, "queue", target.Kind)

	res, err := flow.Resolve(context.Background(), target)
	require.NoError(t, err)
	require.NotNil(t, res.Queue, "the caller is joined and held in the entry")
	assert.Nil(t, res.Destination)
	assert.Nil(t, res.Flow)
	assert.Equal(t, "sound:queue-welcome", res.Queue.JoinPrompt)

	e := h.entryRow(t, uuid.UUID(res.Queue.EntryID))
	assert.Equal(t, domain.EntryWaiting, e.Status)
	assert.Equal(t, 3, e.Priority)
	assert.Equal(t, uuid.UUID(callID), e.CallID)
	assert.Equal(t, "4530", e.DialledNumber)
}

// --- Answered ------------------------------------------------------------------

// Scenario "Ring all rings every eligible agent and the first answer
// wins": the first Answered connects (entry connected, agent Busy, CONNECT
// and the outbox fact), the sibling is released without a miss, and a
// later answer under the same offer is rejected. A repeated answer by the
// winner is Connect again and changes nothing.
func TestAnswered_FirstWinsSecondRejectedSiblingsReady(t *testing.T) {
	h := newOutcomeHarness(t, func(c *domain.QueueConfig) { c.Strategy = domain.StrategyRingAll })
	ana := h.readyAgent(t, "Ana Ndip", "2001")
	ben := h.readyAgent(t, "Ben Tabe", "2002")
	entry := h.join(t)
	offer := h.offer(t, entry, ana, ben)

	v, err := h.outcomes.Answered(context.Background(), offer, ana)
	require.NoError(t, err)
	assert.Equal(t, telephonyports.ConnectVerdictConnect, v)

	e := h.entryRow(t, entry)
	assert.Equal(t, domain.EntryConnected, e.Status)
	assert.Equal(t, ana, e.AgentPrincipalID)
	a := h.agentRec(t, ana)
	assert.Equal(t, domain.AgentBusy, a.Agent.State)
	assert.Equal(t, 1, a.Agent.CallsSinceLogin)
	b := h.agentRec(t, ben)
	assert.Equal(t, domain.AgentReady, b.Agent.State, "the sibling is released")
	assert.Zero(t, b.Agent.MissedInRow, "a cancelled offer is not a miss")

	v, err = h.outcomes.Answered(context.Background(), offer, ben)
	require.NoError(t, err)
	assert.Equal(t, telephonyports.ConnectVerdictReject, v, "the second answer is rejected")
	assert.Equal(t, domain.AgentReady, h.agentRec(t, ben).Agent.State)

	v, err = h.outcomes.Answered(context.Background(), offer, ana)
	require.NoError(t, err)
	assert.Equal(t, telephonyports.ConnectVerdictConnect, v, "a repeated answer by the winner is still Connect")

	evs := h.entryEvents(t, entry)
	assert.Equal(t, []ports.QueueEventKind{ports.EventEnterQueue, ports.EventConnect}, eventKinds(evs))
	assert.Equal(t, ana, evs[1].PrincipalID)
	assert.Equal(t, uuid.UUID(offer).String(), evs[1].Data.OfferID)
	connected := h.outboxPayloads(t, application.OutboxQueueEntryConnected, entry)
	require.Len(t, connected, 1)
	assert.Equal(t, ana.String(), connected[0]["principal_id"])
	assert.Contains(t, connected[0], "waited_ms")
}

// Two agents of one ring-all offer answer at the same moment: exactly one
// connects (the entry row lock serializes them), the other is rejected
// and released.
func TestAnswered_ConcurrentAnswersExactlyOneConnects(t *testing.T) {
	h := newOutcomeHarness(t, func(c *domain.QueueConfig) { c.Strategy = domain.StrategyRingAll })
	for round := range 3 {
		ana := h.readyAgent(t, fmt.Sprintf("Ana %d", round), fmt.Sprintf("21%d1", round))
		ben := h.readyAgent(t, fmt.Sprintf("Ben %d", round), fmt.Sprintf("21%d2", round))
		entry := h.join(t)
		offer := h.offer(t, entry, ana, ben)

		verdicts := make([]telephonyports.ConnectVerdict, 2)
		var wg sync.WaitGroup
		for i, who := range []shareddomain.PrincipalID{ana, ben} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				v, err := h.outcomes.Answered(context.Background(), offer, who)
				assert.NoError(t, err)
				verdicts[i] = v
			}()
		}
		wg.Wait()

		winners := 0
		for _, v := range verdicts {
			if v == telephonyports.ConnectVerdictConnect {
				winners++
			}
		}
		require.Equal(t, 1, winners, "round %d", round)
		winner, loser := ana, ben
		if verdicts[1] == telephonyports.ConnectVerdictConnect {
			winner, loser = ben, ana
		}
		assert.Equal(t, winner, h.entryRow(t, entry).AgentPrincipalID)
		assert.Equal(t, domain.AgentBusy, h.agentRec(t, winner).Agent.State)
		assert.Equal(t, domain.AgentReady, h.agentRec(t, loser).Agent.State)
	}
}

// Scenario "An agent who answers after the caller left is released": the
// entry is gone (abandoned), so the answer is rejected and the agent is
// Ready, not missed. An unknown offer is rejected too, and an agent no
// longer reserved under a ringing offer cannot take it.
func TestAnswered_NoOfferedEntryReturnsRejectAgentReady(t *testing.T) {
	h := newOutcomeHarness(t, nil)
	ana := h.readyAgent(t, "Ana Ndip", "2001")
	entry := h.join(t)
	offer := h.offer(t, entry, ana)
	require.NoError(t, h.outcomes.CallerLeft(context.Background(), entryID(entry)))

	v, err := h.outcomes.Answered(context.Background(), offer, ana)
	require.NoError(t, err)
	assert.Equal(t, telephonyports.ConnectVerdictReject, v)
	a := h.agentRec(t, ana)
	assert.Equal(t, domain.AgentReady, a.Agent.State)
	assert.Zero(t, a.Agent.MissedInRow)
	assert.Equal(t, domain.EntryAbandoned, h.entryRow(t, entry).Status)

	v, err = h.outcomes.Answered(context.Background(), telephonyports.NewOfferID(), ana)
	require.NoError(t, err)
	assert.Equal(t, telephonyports.ConnectVerdictReject, v, "an unknown offer is rejected")

	// The offer still rings for Ben, but Ana's reservation is not this one.
	ben := h.readyAgent(t, "Ben Tabe", "2002")
	second := h.join(t)
	ringing := h.offer(t, second, ben)
	v, err = h.outcomes.Answered(context.Background(), ringing, ana)
	require.NoError(t, err)
	assert.Equal(t, telephonyports.ConnectVerdictReject, v, "only an agent reserved under the offer connects")
	assert.Equal(t, domain.EntryOffered, h.entryRow(t, second).Status, "the offer keeps ringing for Ben")
	assert.Equal(t, domain.AgentReserved, h.agentRec(t, ben).Agent.State)
}

// Gap row "Database outage while an offer rings, with the agent
// answering": Answered runs under a 1.5 s statement timeout, so a stalled
// database rejects within telephony's 2 s deadline and rolls back
// everything; once the database answers, the same answer connects.
func TestAnswered_StatementTimeoutRollsBackAndRejects(t *testing.T) {
	h := newOutcomeHarness(t, nil)
	ana := h.readyAgent(t, "Ana Ndip", "2001")
	entry := h.join(t)
	offer := h.offer(t, entry, ana)

	// Another transaction holds the entry's row lock.
	locked, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT 1 FROM queue_entries WHERE id = $1 FOR UPDATE`, entry); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked

	start := time.Now()
	v, err := h.outcomes.Answered(context.Background(), offer, ana)
	elapsed := time.Since(start)
	require.Error(t, err, "the stalled statement is cancelled")
	assert.Equal(t, telephonyports.ConnectVerdictReject, v)
	assert.Less(t, elapsed, telephonyports.QueueAnsweredDeadline, "inside telephony's deadline")
	assert.GreaterOrEqual(t, elapsed, 1400*time.Millisecond, "the timeout is the 1.5 s statement timeout")
	close(release)
	require.NoError(t, <-done)

	assert.Equal(t, domain.EntryOffered, h.entryRow(t, entry).Status, "nothing was applied")
	assert.Equal(t, domain.AgentReserved, h.agentRec(t, ana).Agent.State)

	v, err = h.outcomes.Answered(context.Background(), offer, ana)
	require.NoError(t, err)
	assert.Equal(t, telephonyports.ConnectVerdictConnect, v)
}

// --- Missed ------------------------------------------------------------------

// Scenario "Two missed offers pause the agent": each miss returns the
// caller to waiting (RINGNOANSWER naming the offer and cause) and counts
// against the agent; the second sets Not ready (missed) under the queue's
// autopause_after_missed.
func TestMissed_SecondMissSetsNotReadyMissed(t *testing.T) {
	h := newOutcomeHarness(t, func(c *domain.QueueConfig) { c.AutopauseAfterMissed = 2 })
	ana := h.readyAgent(t, "Ana Ndip", "2001")
	entry := h.join(t)

	first := h.offer(t, entry, ana)
	require.NoError(t, h.outcomes.Missed(context.Background(), first, ana, telephonyports.QueueMissedNoAnswer))
	a := h.agentRec(t, ana)
	assert.Equal(t, domain.AgentReady, a.Agent.State)
	assert.Equal(t, 1, a.Agent.MissedInRow)
	e := h.entryRow(t, entry)
	assert.Equal(t, domain.EntryWaiting, e.Status, "the caller waits to be offered again")
	assert.Equal(t, []shareddomain.PrincipalID{ana}, e.LastOfferedTo)

	second := h.offer(t, entry, ana)
	require.NoError(t, h.outcomes.Missed(context.Background(), second, ana, telephonyports.QueueMissedNoAnswer))
	a = h.agentRec(t, ana)
	assert.Equal(t, domain.AgentNotReady, a.Agent.State)
	assert.Equal(t, domain.ReasonMissed, a.Agent.Reason)

	evs := h.entryEvents(t, entry)
	assert.Equal(t, []ports.QueueEventKind{ports.EventEnterQueue, ports.EventRingNoAnswer, ports.EventRingNoAnswer}, eventKinds(evs))
	assert.Equal(t, uuid.UUID(first).String(), evs[1].Data.OfferID)
	assert.Equal(t, telephonyports.QueueMissedNoAnswer, evs[1].Data.Cause)
	assert.True(t, evs[1].PrincipalID.IsZero(), "the entry's row; the agent's miss is the agent's own row (design D7)")
	assert.Equal(t, []ports.QueueEventKind{ports.EventAgentLogin, ports.EventRingNoAnswer, ports.EventAgentPause},
		eventKinds(h.agentEvents(t, ana)))
}

// A ring-all offer stays offered while any of its agents still rings: one
// agent's miss releases only that agent, the last miss returns the caller
// to waiting. Every delivery repeated (telephony retries for ~30 s) is a
// no-op: no second count, no second event.
func TestMissed_RingAllWaitsForLastAgentAndRepeatsAreNoOps(t *testing.T) {
	h := newOutcomeHarness(t, func(c *domain.QueueConfig) { c.Strategy = domain.StrategyRingAll })
	ana := h.readyAgent(t, "Ana Ndip", "2001")
	ben := h.readyAgent(t, "Ben Tabe", "2002")
	entry := h.join(t)
	offer := h.offer(t, entry, ana, ben)

	for range 2 {
		require.NoError(t, h.outcomes.Missed(context.Background(), offer, ana, telephonyports.QueueMissedNoAnswer))
	}
	assert.Equal(t, domain.EntryOffered, h.entryRow(t, entry).Status, "Ben still rings")
	assert.Equal(t, 1, h.agentRec(t, ana).Agent.MissedInRow, "counted once")
	assert.Equal(t, domain.AgentReserved, h.agentRec(t, ben).Agent.State)

	for range 2 {
		require.NoError(t, h.outcomes.Missed(context.Background(), offer, ben, telephonyports.QueueMissedUnreachable))
	}
	assert.Equal(t, domain.EntryWaiting, h.entryRow(t, entry).Status, "the last miss returns the caller")
	assert.Equal(t, 1, h.agentRec(t, ben).Agent.MissedInRow)
	assert.Equal(t, []ports.QueueEventKind{ports.EventEnterQueue, ports.EventRingNoAnswer}, eventKinds(h.entryEvents(t, entry)))

	// A miss arriving after the caller was offered to someone else is
	// stale: it changes nothing.
	cara := h.readyAgent(t, "Cara Fon", "2003")
	h.offer(t, entry, cara)
	require.NoError(t, h.outcomes.Missed(context.Background(), offer, ana, telephonyports.QueueMissedNoAnswer))
	assert.Equal(t, domain.EntryOffered, h.entryRow(t, entry).Status)
	assert.Equal(t, 1, h.agentRec(t, ana).Agent.MissedInRow)
}

// Task 3.3 correction: a connect the engine could not complete arrives as
// Missed(connect_failed) for the connected entry. The caller goes back to
// waiting, the agent is released without a miss and with the answer
// undone; a repeat is a no-op.
func TestMissed_ConnectFailedReturnsEntryAndReleasesAgent(t *testing.T) {
	h := newOutcomeHarness(t, nil)
	ana := h.readyAgent(t, "Ana Ndip", "2001")
	entry := h.join(t)
	offer := h.offer(t, entry, ana)
	v, err := h.outcomes.Answered(context.Background(), offer, ana)
	require.NoError(t, err)
	require.Equal(t, telephonyports.ConnectVerdictConnect, v)

	for range 2 {
		require.NoError(t, h.outcomes.Missed(context.Background(), offer, ana, telephonyports.QueueMissedConnectFailed))
	}
	e := h.entryRow(t, entry)
	assert.Equal(t, domain.EntryWaiting, e.Status)
	assert.True(t, e.AgentPrincipalID.IsZero())
	a := h.agentRec(t, ana)
	assert.Equal(t, domain.AgentReady, a.Agent.State)
	assert.Zero(t, a.Agent.MissedInRow, "not the agent's miss")
	assert.Zero(t, a.Agent.CallsSinceLogin, "the answer is undone")

	evs := h.entryEvents(t, entry)
	assert.Equal(t, []ports.QueueEventKind{ports.EventEnterQueue, ports.EventConnect, ports.EventRingNoAnswer}, eventKinds(evs))
	assert.Equal(t, telephonyports.QueueMissedConnectFailed, evs[2].Data.Cause)
}

// --- Ended ---------------------------------------------------------------------

// Scenario "Wrap-up follows a queue call": Ended completes the entry
// (COMPLETEAGENT with the talk time, the outbox fact) and gives the agent
// WorkEnded, entering the queue's wrap-up. A repeated Ended is a no-op.
func TestEnded_CompletesEntryAndStartsWrapUp(t *testing.T) {
	h := newOutcomeHarness(t, func(c *domain.QueueConfig) { c.WrapUpSeconds = 15 })
	ana := h.readyAgent(t, "Ana Ndip", "2001")
	entry := h.join(t)
	offer := h.offer(t, entry, ana)
	_, err := h.outcomes.Answered(context.Background(), offer, ana)
	require.NoError(t, err)

	for range 2 {
		require.NoError(t, h.outcomes.Ended(context.Background(), entryID(entry), telephonyports.QueueEndedAgentLeft))
	}
	e := h.entryRow(t, entry)
	assert.Equal(t, domain.EntryCompleted, e.Status)
	assert.Equal(t, domain.EndReasonAgent, e.EndReason)
	a := h.agentRec(t, ana)
	assert.Equal(t, domain.AgentWrapUp, a.Agent.State)
	assert.WithinDuration(t, time.Now().Add(15*time.Second), a.Agent.WrapUpUntil, 5*time.Second)

	assert.Equal(t, []ports.QueueEventKind{ports.EventEnterQueue, ports.EventConnect, ports.EventCompleteAgent},
		eventKinds(h.entryEvents(t, entry)))
	completed := h.outboxPayloads(t, application.OutboxQueueEntryCompleted, entry)
	require.Len(t, completed, 1)
	assert.Equal(t, domain.EndReasonAgent, completed[0]["reason"])

	// Ended for an entry that never connected changes nothing.
	waiting := h.join(t)
	require.NoError(t, h.outcomes.Ended(context.Background(), entryID(waiting), telephonyports.QueueEndedCallEnded))
	assert.Equal(t, domain.EntryWaiting, h.entryRow(t, waiting).Status)
}

// A connected call leaves its trail (LLD-03 §3.3.5): ENTERQUEUE, CONNECT
// with the wait, COMPLETECALLER with the talk time, all naming the queue,
// the entry and the call.
func TestQueueEvents_ConnectedCallTrailWithWaitAndTalk(t *testing.T) {
	h := newOutcomeHarness(t, func(c *domain.QueueConfig) { c.WrapUpSeconds = 0 })
	ana := h.readyAgent(t, "Ana Ndip", "2001")
	entry := h.join(t)
	time.Sleep(50 * time.Millisecond)
	offer := h.offer(t, entry, ana)
	_, err := h.outcomes.Answered(context.Background(), offer, ana)
	require.NoError(t, err)
	time.Sleep(50 * time.Millisecond)
	require.NoError(t, h.outcomes.Ended(context.Background(), entryID(entry), telephonyports.QueueEndedCallerLeft))

	evs := h.entryEvents(t, entry)
	require.Equal(t, []ports.QueueEventKind{ports.EventEnterQueue, ports.EventConnect, ports.EventCompleteCaller}, eventKinds(evs))
	e := h.entryRow(t, entry)
	for _, ev := range evs {
		assert.Equal(t, h.queue.ID, ev.QueueID)
		assert.Equal(t, e.CallID, ev.CallID)
	}
	assert.GreaterOrEqual(t, evs[1].Data.WaitedMS, int64(40), "CONNECT carries the wait")
	assert.GreaterOrEqual(t, evs[2].Data.TalkMS, int64(40), "COMPLETECALLER carries the talk time")
	assert.Equal(t, ana, evs[2].PrincipalID)
	assert.Equal(t, domain.AgentReady, h.agentRec(t, ana).Agent.State, "no wrap-up configured")
}

// --- CallerLeft ------------------------------------------------------------------

// Scenario "A caller who hangs up while an agent rings is recorded as
// abandoned": the entry is abandoned (ABANDON, the outbox fact), the
// ringing agent is released Ready and not missed, and the offer is
// cancelled with caller_abandoned. A repeat is a no-op.
func TestCallerLeft_AbandonsEntryCancelsOfferAgentReadyNotMissed(t *testing.T) {
	h := newOutcomeHarness(t, nil)
	ana := h.readyAgent(t, "Ana Ndip", "2001")
	entry := h.join(t)
	offer := h.offer(t, entry, ana)

	for range 2 {
		require.NoError(t, h.outcomes.CallerLeft(context.Background(), entryID(entry)))
	}
	e := h.entryRow(t, entry)
	assert.Equal(t, domain.EntryAbandoned, e.Status)
	assert.Equal(t, domain.EndReasonAbandoned, e.EndReason)
	a := h.agentRec(t, ana)
	assert.Equal(t, domain.AgentReady, a.Agent.State)
	assert.Zero(t, a.Agent.MissedInRow)
	assert.Equal(t, []string{uuid.UUID(offer).String() + ":" + domain.CancelCallerAbandoned}, h.media.cancels(),
		"the offer is cancelled once")
	assert.Equal(t, []ports.QueueEventKind{ports.EventEnterQueue, ports.EventAbandon}, eventKinds(h.entryEvents(t, entry)))
	require.Len(t, h.outboxPayloads(t, application.OutboxQueueEntryAbandoned, entry), 1)

	// A caller who leaves while still waiting has no offer to cancel.
	waiting := h.join(t)
	require.NoError(t, h.outcomes.CallerLeft(context.Background(), entryID(waiting)))
	assert.Equal(t, domain.EntryAbandoned, h.entryRow(t, waiting).Status)
	assert.Len(t, h.media.cancels(), 1)
}

// CallerLeft and Answered race for one offer: the entry row lock orders
// them, so either the caller connects (entry connected, agent Busy; the
// abandonment arrives later as Ended) or the entry is abandoned and the
// answer rejected with the agent Ready. Never both, never neither.
func TestCallerLeft_RacesAnsweredOneOutcomeWins(t *testing.T) {
	h := newOutcomeHarness(t, nil)
	for round := range 5 {
		ana := h.readyAgent(t, fmt.Sprintf("Ana %d", round), fmt.Sprintf("22%d1", round))
		entry := h.join(t)
		offer := h.offer(t, entry, ana)

		var (
			wg      sync.WaitGroup
			verdict telephonyports.ConnectVerdict
			ansErr  error
			leftErr error
		)
		wg.Add(2)
		go func() { defer wg.Done(); verdict, ansErr = h.outcomes.Answered(context.Background(), offer, ana) }()
		go func() { defer wg.Done(); leftErr = h.outcomes.CallerLeft(context.Background(), entryID(entry)) }()
		wg.Wait()
		require.NoError(t, ansErr)
		require.NoError(t, leftErr)

		e, a := h.entryRow(t, entry), h.agentRec(t, ana)
		if verdict == telephonyports.ConnectVerdictConnect {
			assert.Equal(t, domain.EntryConnected, e.Status, "round %d", round)
			assert.Equal(t, domain.AgentBusy, a.Agent.State, "round %d", round)
		} else {
			assert.Equal(t, domain.EntryAbandoned, e.Status, "round %d", round)
			assert.Equal(t, domain.AgentReady, a.Agent.State, "round %d", round)
			assert.Zero(t, a.Agent.MissedInRow, "round %d", round)
		}
	}
}

// Outcomes for ids pbx-core has never seen (or another installation's)
// are no-ops, and an answer for them is rejected.
func TestQueueOutcome_UnknownIdsAreNoOps(t *testing.T) {
	h := newOutcomeHarness(t, nil)
	agent := shareddomain.NewPrincipalID()
	require.NoError(t, h.outcomes.Missed(context.Background(), telephonyports.NewOfferID(), agent, telephonyports.QueueMissedNoAnswer))
	require.NoError(t, h.outcomes.Ended(context.Background(), telephonyports.NewQueueEntryID(), telephonyports.QueueEndedAgentLeft))
	require.NoError(t, h.outcomes.CallerLeft(context.Background(), telephonyports.NewQueueEntryID()))
	v, err := h.outcomes.Answered(context.Background(), telephonyports.NewOfferID(), agent)
	require.NoError(t, err)
	assert.Equal(t, telephonyports.ConnectVerdictReject, v)
}
