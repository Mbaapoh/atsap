//go:build integration

package application_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identityapp "atsap-api/internal/identity/application"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/acl/asterisk"
	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// Task 3.5: the dispatcher (LLD-03 §3.3.1 items 5-9, design D5). One
// session advisory lock per queue on a dedicated connection, LISTEN
// acd_wake with a tick, plan, reserve, mark the entry offered, commit,
// then QueueMedia.Offer.

// dispatchMedia is telephony's QueueMedia faked at the port: it records
// every offer, runs an optional hook inside Offer, and returns err.
type dispatchMedia struct {
	mu        sync.Mutex
	offers    []telephonyports.QueueOffer
	cancelled []string
	err       error
	onOffer   func(telephonyports.QueueOffer)
	announced map[uuid.UUID][][]string
	left      map[uuid.UUID][]telephonyports.IVRResolution
}

func (f *dispatchMedia) Hold(context.Context, telephonyports.QueueEntryID, shareddomain.CallID, telephonyports.QueueHold) error {
	return nil
}

func (f *dispatchMedia) Offer(_ context.Context, o telephonyports.QueueOffer) error {
	f.mu.Lock()
	f.offers = append(f.offers, o)
	hook, err := f.onOffer, f.err
	f.mu.Unlock()
	if hook != nil {
		hook(o)
	}
	return err
}

func (f *dispatchMedia) Cancel(_ context.Context, offer telephonyports.OfferID, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, offer.String()+":"+reason)
	return nil
}

func (f *dispatchMedia) cancels() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cancelled...)
}
func (f *dispatchMedia) Connect(context.Context, telephonyports.OfferID, shareddomain.PrincipalID) error {
	return nil
}

// Announce records the prompts played to the entry's caller.
func (f *dispatchMedia) Announce(_ context.Context, entry telephonyports.QueueEntryID, prompts []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.announced == nil {
		f.announced = map[uuid.UUID][][]string{}
	}
	f.announced[uuid.UUID(entry)] = append(f.announced[uuid.UUID(entry)], prompts)
	return nil
}

// Leave records where the entry's caller was sent.
func (f *dispatchMedia) Leave(_ context.Context, entry telephonyports.QueueEntryID, next telephonyports.IVRResolution) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.left == nil {
		f.left = map[uuid.UUID][]telephonyports.IVRResolution{}
	}
	f.left[uuid.UUID(entry)] = append(f.left[uuid.UUID(entry)], next)
	return nil
}

func (f *dispatchMedia) Refuse(context.Context, telephonyports.QueueEntryID, string) error {
	return nil
}

func (f *dispatchMedia) announcements(entry uuid.UUID) [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]string(nil), f.announced[entry]...)
}

func (f *dispatchMedia) leaves(entry uuid.UUID) []telephonyports.IVRResolution {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]telephonyports.IVRResolution(nil), f.left[entry]...)
}

func (f *dispatchMedia) all() []telephonyports.QueueOffer {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]telephonyports.QueueOffer(nil), f.offers...)
}

func (f *dispatchMedia) forEntry(entry uuid.UUID) []telephonyports.QueueOffer {
	var out []telephonyports.QueueOffer
	for _, o := range f.all() {
		if uuid.UUID(o.Entry) == entry {
			out = append(out, o)
		}
	}
	return out
}

// fakeLiveCalls is telephony's LiveCalls faked at the port.
type fakeLiveCalls struct {
	mu    sync.Mutex
	calls []telephonyports.LiveCall
}

func (f *fakeLiveCalls) List(context.Context, shareddomain.TenantID) ([]telephonyports.LiveCall, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]telephonyports.LiveCall(nil), f.calls...), nil
}

func (f *fakeLiveCalls) add(c telephonyports.LiveCall) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
}

// offsetClock is the dispatcher's clock: real time plus an offset a test
// moves forward, so a timer is reached without waiting for it.
type offsetClock struct{ offset atomic.Int64 }

func (c *offsetClock) now() time.Time { return time.Now().UTC().Add(time.Duration(c.offset.Load())) }

func (c *offsetClock) advance(d time.Duration) { c.offset.Add(int64(d)) }

type dispatchHarness struct {
	*outcomeHarness
	sessions *pbxpg.DispatchSessions
	live     *fakeLiveCalls
	clock    *offsetClock
}

func newDispatchHarness(t *testing.T, configure func(*domain.QueueConfig)) *dispatchHarness {
	t.Helper()
	oh := newOutcomeHarness(t, configure)
	return &dispatchHarness{outcomeHarness: oh, sessions: pbxpg.NewDispatchSessions(oh.pool), live: &fakeLiveCalls{}, clock: &offsetClock{}}
}

// join joins a caller whose call is live in telephony (LiveCalls), as
// every real caller's is, so recovery on acquire (task 3.6) keeps it.
func (h *dispatchHarness) join(t *testing.T) uuid.UUID {
	t.Helper()
	id := h.outcomeHarness.join(t)
	h.liveCall(t, id)
	return id
}

// liveCall reports the entry's call live in telephony, holding the
// caller in the entry.
func (h *dispatchHarness) liveCall(t *testing.T, entry uuid.UUID, legs ...telephonyports.LiveParticipant) {
	t.Helper()
	e := h.entryRow(t, entry)
	qe := telephonyports.QueueEntryID(entry)
	h.live.add(telephonyports.LiveCall{CallID: shareddomain.CallID(e.CallID), QueueEntry: &qe, Participants: legs})
}

func (h *dispatchHarness) dq() ports.DispatchQueue {
	return ports.DispatchQueue{TenantID: h.tenant, QueueID: h.queue.ID}
}

// deps is a dispatcher as production wires it, over media, trying locks
// every acquire and ticking every second.
func (h *dispatchHarness) deps(media telephonyports.QueueMedia, acquire time.Duration) application.DispatcherDeps {
	return application.DispatcherDeps{
		Locks: h.sessions, Candidates: h.sessions, Wakes: h.sessions,
		Queues: pbxpg.NewQueueStore(), Entries: h.entries, Events: pbxpg.NewQueueEventStore(), Outbox: pbxpg.NewOutboxStore(),
		Agents: h.agentStore, Dispatch: pbxpg.NewDispatchStore(), Registrations: h.regs, Addresser: asterisk.Addresser{},
		LiveCalls: h.live, Media: media, Outcomes: h.outcomes, Overflow: h.svc, Now: h.clock.now,
		AcquireEvery: acquire, Tick: time.Second,
	}
}

// start runs a dispatcher manager (one instance) until the test ends.
func (h *dispatchHarness) start(t *testing.T, d application.DispatcherDeps) *application.Dispatcher {
	t.Helper()
	disp := application.NewDispatcher(d)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		disp.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the dispatcher did not stop within 10 s")
		}
	})
	return disp
}

func (h *dispatchHarness) waitHeld(t *testing.T, d *application.Dispatcher) {
	t.Helper()
	require.Eventually(t, func() bool { return d.Holds(h.dq()) }, 10*time.Second, 50*time.Millisecond, "the dispatcher holds the queue")
}

// readyAgentAt is readyAgent returning the agent's extension too.
func (h *dispatchHarness) readyAgentAt(t *testing.T, name, number string) (shareddomain.PrincipalID, shareddomain.ExtensionID) {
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
	return p, ext
}

// lockHolders are the backends holding a session advisory lock in this
// database.
func (h *dispatchHarness) lockHolders(t *testing.T) []int32 {
	t.Helper()
	rows, err := h.pool.Unwrap().Query(context.Background(), `SELECT l.pid FROM pg_locks l
		WHERE l.locktype = 'advisory' AND l.granted
		  AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())`)
	require.NoError(t, err)
	pids, err := pgx.CollectRows(rows, pgx.RowTo[int32])
	require.NoError(t, err)
	return pids
}

func (h *dispatchHarness) killLockHolder(t *testing.T) int32 {
	t.Helper()
	pids := h.lockHolders(t)
	require.Len(t, pids, 1, "one session holds the queue lock")
	var killed bool
	require.NoError(t, h.pool.Unwrap().QueryRow(context.Background(), `SELECT pg_terminate_backend($1)`, pids[0]).Scan(&killed))
	require.True(t, killed)
	return pids[0]
}

func (h *dispatchHarness) rrLast(t *testing.T) int {
	t.Helper()
	var pos int
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT rr_last_position FROM queues WHERE id = $1`, h.queue.ID).Scan(&pos)
	}))
	return pos
}

func offerAgents(o telephonyports.QueueOffer) []shareddomain.PrincipalID {
	out := make([]shareddomain.PrincipalID, 0, len(o.Agents))
	for _, a := range o.Agents {
		out = append(out, a.PrincipalID)
	}
	return out
}

// Scenario "A caller is offered to an agent": the agent is reserved under
// the offer (reserved_kind queue, reserved_ref the offer, TTL ring + 10 s),
// the entry is offered with its OFFER event and outbox fact, all
// committed before QueueMedia.Offer is called with the agent's device.
func TestDispatcher_ReservesClaimsAndCommitsBeforeOffering(t *testing.T) {
	h := newDispatchHarness(t, nil)
	agent, ext := h.readyAgentAt(t, "Ana", "2101")

	media := &dispatchMedia{}
	var seen struct {
		sync.Mutex
		entry ports.QueueEntry
		agent ports.AgentRecord
	}
	media.onOffer = func(o telephonyports.QueueOffer) {
		// Another connection sees the offer: it was committed first.
		seen.Lock()
		defer seen.Unlock()
		seen.entry = h.entryRow(t, uuid.UUID(o.Entry))
		seen.agent = h.agentRec(t, agent)
	}
	d := h.start(t, h.deps(media, time.Second))
	h.waitHeld(t, d)
	entry := h.join(t)

	require.Eventually(t, func() bool { return len(media.forEntry(entry)) == 1 }, 5*time.Second, 20*time.Millisecond)
	o := media.forEntry(entry)[0]
	assert.Equal(t, h.tenant, o.TenantID)
	assert.Equal(t, h.queue.Config.RingSeconds, o.RingSeconds)
	assert.Equal(t, "Support: +237670000001", o.CallerID)
	require.Len(t, o.Agents, 1)
	assert.Equal(t, agent, o.Agents[0].PrincipalID)
	assert.Equal(t, ext, o.Agents[0].ExtensionID)
	assert.Equal(t, []string{asterisk.Addresser{}.ExtensionAddress(ext)}, o.Agents[0].DeviceURIs)

	seen.Lock()
	defer seen.Unlock()
	assert.Equal(t, domain.EntryOffered, seen.entry.Status, "the entry was offered and committed before Offer")
	assert.Equal(t, uuid.UUID(o.OfferID), seen.entry.OfferID)
	assert.Equal(t, []shareddomain.PrincipalID{agent}, seen.entry.LastOfferedTo)
	assert.Equal(t, uuid.UUID(o.CallID), seen.entry.CallID)
	assert.Equal(t, domain.AgentReserved, seen.agent.Agent.State)
	assert.Equal(t, "queue", seen.agent.Agent.ReservedKind)
	assert.Equal(t, o.OfferID.String(), seen.agent.Agent.ReservedRef, "reserved_ref is the offer (task 3.4 convention)")
	ttl := seen.agent.Agent.ReservedUntil.Sub(seen.agent.StateSince)
	assert.InDelta(t, float64(h.queue.Config.RingSeconds+10), ttl.Seconds(), 1, "TTL ring_seconds + 10 s")

	var kinds []ports.QueueEventKind
	for _, ev := range h.entryEvents(t, entry) {
		kinds = append(kinds, ev.Kind)
		if ev.Kind == ports.EventOffer {
			assert.Equal(t, o.OfferID.String(), ev.Data.OfferID)
		}
	}
	assert.Equal(t, []ports.QueueEventKind{ports.EventEnterQueue, ports.EventOffer}, kinds)

	payloads := h.outboxPayloads(t, application.OutboxQueueEntryOffered, entry)
	require.Len(t, payloads, 1)
	assert.Equal(t, map[string]any{"entry_id": entry.String(), "principal_ids": []any{agent.String()}}, payloads[0])
}

// Scenario "Only one dispatcher holds a queue": two instances race for
// the lock, one holds it and offers; when its connection is killed the
// other takes over within 30 s and the old one stops; no caller is ever
// offered twice.
func TestDispatcher_OneLockHolderAndTakeoverAfterConnectionKilled(t *testing.T) {
	h := newDispatchHarness(t, nil)
	first, _ := h.readyAgentAt(t, "Ana", "2101")

	mediaA, mediaB := &dispatchMedia{}, &dispatchMedia{}
	// A tries once (at start) and never again, so the takeover is B's.
	a := h.start(t, h.deps(mediaA, time.Hour))
	h.waitHeld(t, a)
	b := h.start(t, h.deps(mediaB, 200*time.Millisecond))
	time.Sleep(time.Second)
	assert.False(t, b.Holds(h.dq()), "the second instance does not hold the queue")
	assert.Len(t, h.lockHolders(t), 1, "one lock")

	entry1 := h.join(t)
	require.Eventually(t, func() bool { return len(mediaA.forEntry(entry1)) == 1 }, 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, []shareddomain.PrincipalID{first}, offerAgents(mediaA.forEntry(entry1)[0]))

	h.killLockHolder(t)
	require.Eventually(t, func() bool { return b.Holds(h.dq()) }, 30*time.Second, 50*time.Millisecond, "takeover within 30 s")
	require.Eventually(t, func() bool { return !a.Holds(h.dq()) }, 5*time.Second, 50*time.Millisecond, "the old holder stops")

	second, _ := h.readyAgentAt(t, "Ben", "2102")
	entry2 := h.join(t)
	require.Eventually(t, func() bool { return len(mediaB.forEntry(entry2)) == 1 }, 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, []shareddomain.PrincipalID{second}, offerAgents(mediaB.forEntry(entry2)[0]))

	time.Sleep(1500 * time.Millisecond) // a few ticks: nothing is offered again
	assert.Len(t, mediaA.forEntry(entry1), 1, "no double offer")
	assert.Empty(t, mediaB.forEntry(entry1), "the offered entry is not offered again by the new holder")
	assert.Empty(t, mediaA.forEntry(entry2), "the old holder writes nothing")
	assert.Len(t, mediaB.forEntry(entry2), 1)
	assert.Len(t, h.lockHolders(t), 1)
}

// Scenario "A database outage does not drop waiting callers": a holder
// whose connection is lost stops, re-acquires on a new connection, and
// then offers the caller waiting meanwhile.
func TestDispatcher_LostConnectionStopsWritingUntilReacquired(t *testing.T) {
	h := newDispatchHarness(t, nil)
	agent, _ := h.readyAgentAt(t, "Ana", "2101")
	media := &dispatchMedia{}
	d := h.start(t, h.deps(media, 200*time.Millisecond))
	h.waitHeld(t, d)

	killed := h.killLockHolder(t)
	entry := h.join(t)
	require.Eventually(t, func() bool {
		pids := h.lockHolders(t)
		return len(pids) == 1 && pids[0] != killed
	}, 10*time.Second, 50*time.Millisecond, "re-acquired on a new connection")
	require.Eventually(t, func() bool { return len(media.forEntry(entry)) == 1 }, 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, []shareddomain.PrincipalID{agent}, offerAgents(media.forEntry(entry)[0]))
	time.Sleep(1500 * time.Millisecond)
	assert.Len(t, media.forEntry(entry), 1, "offered once")
}

// LLD-03 §3.3.1 test row "LISTEN acd_wake receives the notify only after
// commit", at the listener and through the dispatcher (whose tick is too
// long to be what wakes it).
func TestDispatcher_NotifyDeliveredOnlyAfterCommit(t *testing.T) {
	h := newDispatchHarness(t, nil)
	ctx := context.Background()

	t.Run("listener", func(t *testing.T) {
		wakes, err := h.sessions.ListenAcdWake(ctx)
		require.NoError(t, err)
		defer wakes.Close()
		tx, err := h.pool.Unwrap().Begin(ctx)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback(ctx) }()
		require.NoError(t, h.agentStore.NotifyAcdWake(ctx, tx, h.tenant, []string{h.queue.ID.String()}))

		early, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		_, err = wakes.Next(early)
		cancel()
		require.Error(t, err, "nothing is delivered before commit")

		require.NoError(t, tx.Commit(ctx))
		late, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		w, err := wakes.Next(late)
		require.NoError(t, err, "the listener is still usable after a timed-out wait")
		assert.Equal(t, ports.AcdWake{TenantID: h.tenant, Queue: h.queue.ID.String()}, w)
	})

	t.Run("dispatcher", func(t *testing.T) {
		agent, _ := h.readyAgentAt(t, "Ana", "2101")
		media := &dispatchMedia{}
		deps := h.deps(media, time.Second)
		deps.Tick = time.Hour
		d := h.start(t, deps)
		h.waitHeld(t, d)
		time.Sleep(300 * time.Millisecond) // the plan on acquisition has run

		var entry ports.QueueEntry
		tx, err := h.pool.Unwrap().Begin(ctx)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback(ctx) }()
		_, err = tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, h.tenant.String())
		require.NoError(t, err)
		entry, err = h.entries.JoinEntry(ctx, tx, h.tenant, ports.QueueEntry{
			EntryView: domain.EntryView{ID: uuid.New(), Status: domain.EntryWaiting},
			QueueID:   h.queue.ID, CallID: uuid.New(), CallerNumber: "+237670000001",
		})
		require.NoError(t, err)
		require.NoError(t, h.agentStore.NotifyAcdWake(ctx, tx, h.tenant, []string{h.queue.ID.String()}))
		time.Sleep(500 * time.Millisecond)
		assert.Empty(t, media.all(), "no offer before the join commits")

		require.NoError(t, tx.Commit(ctx))
		require.Eventually(t, func() bool { return len(media.forEntry(entry.ID)) == 1 }, 3*time.Second, 20*time.Millisecond,
			"the notify, not the tick, wakes the dispatcher after commit")
		assert.Equal(t, []shareddomain.PrincipalID{agent}, offerAgents(media.forEntry(entry.ID)[0]))
	})
}

// Task 3.3 correction: Offer returning ErrCallGone means the caller left
// before the legs rang; the dispatcher closes the entry as abandoned and
// releases the agent without a miss.
func TestDispatcher_CallGoneClosesEntryAndReleasesAgent(t *testing.T) {
	h := newDispatchHarness(t, nil)
	agent, _ := h.readyAgentAt(t, "Ana", "2101")
	media := &dispatchMedia{err: telephonyports.ErrCallGone}
	d := h.start(t, h.deps(media, time.Second))
	h.waitHeld(t, d)
	entry := h.join(t)

	require.Eventually(t, func() bool { return h.entryRow(t, entry).Status == domain.EntryAbandoned }, 5*time.Second, 20*time.Millisecond)
	e := h.entryRow(t, entry)
	assert.Equal(t, domain.EndReasonAbandoned, e.EndReason)
	rec := h.agentRec(t, agent)
	assert.Equal(t, domain.AgentReady, rec.Agent.State, "released")
	assert.Zero(t, rec.Agent.MissedInRow, "not a miss")
	var kinds []ports.QueueEventKind
	for _, ev := range h.entryEvents(t, entry) {
		kinds = append(kinds, ev.Kind)
	}
	assert.Equal(t, []ports.QueueEventKind{ports.EventEnterQueue, ports.EventOffer, ports.EventAbandon}, kinds)
	time.Sleep(1500 * time.Millisecond)
	assert.Len(t, media.forEntry(entry), 1, "a closed entry is not offered again")
}

// stealingAgents reserves one agent for another offer, committed on its
// own connection, just before the dispatcher's own reservation of that
// agent: the race another dispatcher or the dialler would win.
type stealingAgents struct {
	ports.AgentStore
	h     *dispatchHarness
	steal shareddomain.PrincipalID
	once  sync.Once
	err   error
}

func (s *stealingAgents) Reserve(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, p shareddomain.PrincipalID, r ports.AgentReservation) (int64, bool, error) {
	if p == s.steal {
		s.once.Do(func() {
			s.err = s.h.pool.WithTenant(ctx, tenant, func(ctx context.Context, other pgx.Tx) error {
				_, _, err := s.AgentStore.Reserve(ctx, other, tenant, p, ports.AgentReservation{ID: uuid.New(), Kind: "queue", Ref: uuid.New(), TTL: time.Minute})
				return err
			})
		})
	}
	return s.AgentStore.Reserve(ctx, tx, tenant, p, r)
}

// Scenario "Two offers race for one agent": zero rows from the
// reservation moves to the next candidate in the same plan.
func TestDispatcher_ZeroRowsTriesNextCandidate(t *testing.T) {
	h := newDispatchHarness(t, nil) // longest_idle: Ana (Ready first) leads
	ana, _ := h.readyAgentAt(t, "Ana", "2101")
	ben, _ := h.readyAgentAt(t, "Ben", "2102")
	media := &dispatchMedia{}
	deps := h.deps(media, time.Second)
	stealer := &stealingAgents{AgentStore: h.agentStore, h: h, steal: ana}
	deps.Agents = stealer
	d := h.start(t, deps)
	h.waitHeld(t, d)
	entry := h.join(t)

	require.Eventually(t, func() bool { return len(media.forEntry(entry)) == 1 }, 5*time.Second, 20*time.Millisecond)
	require.NoError(t, stealer.err)
	assert.Equal(t, []shareddomain.PrincipalID{ben}, offerAgents(media.forEntry(entry)[0]))
	assert.Equal(t, []shareddomain.PrincipalID{ben}, h.entryRow(t, entry).LastOfferedTo)
	assert.NotEqual(t, media.forEntry(entry)[0].OfferID.String(), h.agentRec(t, ana).Agent.ReservedRef, "Ana keeps the other offer")
}

// Scenario "Round robin continues after the last agent offered": the
// position offered is stored on the queue.
func TestDispatcher_RoundRobinPersistsLastPosition(t *testing.T) {
	h := newDispatchHarness(t, func(c *domain.QueueConfig) { c.Strategy = domain.StrategyRoundRobin })
	ana, _ := h.readyAgentAt(t, "Ana", "2101") // position 1
	ben, _ := h.readyAgentAt(t, "Ben", "2102") // position 2
	media := &dispatchMedia{}
	d := h.start(t, h.deps(media, time.Second))
	h.waitHeld(t, d)

	first := h.join(t)
	require.Eventually(t, func() bool { return len(media.forEntry(first)) == 1 }, 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, []shareddomain.PrincipalID{ana}, offerAgents(media.forEntry(first)[0]))
	assert.Equal(t, 1, h.rrLast(t))

	second := h.join(t)
	require.Eventually(t, func() bool { return len(media.forEntry(second)) == 1 }, 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, []shareddomain.PrincipalID{ben}, offerAgents(media.forEntry(second)[0]))
	assert.Equal(t, 2, h.rrLast(t))
}

// Scenario "An agent already on a call is not offered": with ring_in_use
// off, an agent whose extension is in a live call (LiveCalls) is skipped.
func TestDispatcher_SkipsAgentWhoseExtensionIsInALiveCall(t *testing.T) {
	h := newDispatchHarness(t, nil)
	_, anaExt := h.readyAgentAt(t, "Ana", "2101")
	ben, _ := h.readyAgentAt(t, "Ben", "2102")
	h.live.calls = []telephonyports.LiveCall{{CallID: shareddomain.NewCallID(), Participants: []telephonyports.LiveParticipant{
		{ParticipantID: shareddomain.NewParticipantID(), ExtensionID: &anaExt},
	}}}
	media := &dispatchMedia{}
	d := h.start(t, h.deps(media, time.Second))
	h.waitHeld(t, d)
	entry := h.join(t)

	require.Eventually(t, func() bool { return len(media.forEntry(entry)) == 1 }, 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, []shareddomain.PrincipalID{ben}, offerAgents(media.forEntry(entry)[0]))
}

// LLD-03 §3.3.1 item 11: after a miss the caller is offered at once to
// another eligible agent; with nobody else it waits retry_seconds before
// the same agent rings again.
func TestDispatcher_NoAnswerReoffersOrWaitsRetrySeconds(t *testing.T) {
	t.Run("another agent at once", func(t *testing.T) {
		h := newDispatchHarness(t, nil)
		ana, _ := h.readyAgentAt(t, "Ana", "2101")
		ben, _ := h.readyAgentAt(t, "Ben", "2102")
		media := &dispatchMedia{}
		d := h.start(t, h.deps(media, time.Second))
		h.waitHeld(t, d)
		entry := h.join(t)
		require.Eventually(t, func() bool { return len(media.forEntry(entry)) == 1 }, 5*time.Second, 20*time.Millisecond)
		first := media.forEntry(entry)[0]
		require.Equal(t, []shareddomain.PrincipalID{ana}, offerAgents(first))

		require.NoError(t, h.outcomes.Missed(context.Background(), first.OfferID, ana, telephonyports.QueueMissedNoAnswer))
		require.Eventually(t, func() bool { return len(media.forEntry(entry)) == 2 }, 2*time.Second, 20*time.Millisecond)
		assert.Equal(t, []shareddomain.PrincipalID{ben}, offerAgents(media.forEntry(entry)[1]))
	})

	t.Run("the same agent after retry_seconds", func(t *testing.T) {
		h := newDispatchHarness(t, func(c *domain.QueueConfig) { c.RetrySeconds = 2 })
		ana, _ := h.readyAgentAt(t, "Ana", "2101")
		media := &dispatchMedia{}
		d := h.start(t, h.deps(media, time.Second))
		h.waitHeld(t, d)
		entry := h.join(t)
		require.Eventually(t, func() bool { return len(media.forEntry(entry)) == 1 }, 5*time.Second, 20*time.Millisecond)
		first := media.forEntry(entry)[0]

		require.NoError(t, h.outcomes.Missed(context.Background(), first.OfferID, ana, telephonyports.QueueMissedNoAnswer))
		missedAt := time.Now()
		require.Eventually(t, func() bool { return len(media.forEntry(entry)) == 2 }, 6*time.Second, 20*time.Millisecond)
		assert.GreaterOrEqual(t, time.Since(missedAt), 1500*time.Millisecond, "not before retry_seconds")
		assert.Equal(t, []shareddomain.PrincipalID{ana}, offerAgents(media.forEntry(entry)[1]))
	})
}

// A failed Offer (no device could be rung) puts the caller back to
// waiting and releases the agents without a miss, so a later plan retries.
func TestDispatcher_EngineFailureReturnsEntryToWaiting(t *testing.T) {
	h := newDispatchHarness(t, nil)
	agent, _ := h.readyAgentAt(t, "Ana", "2101")
	media := &dispatchMedia{err: telephonyports.ErrEngineUnavailable}
	d := h.start(t, h.deps(media, time.Second))
	h.waitHeld(t, d)
	entry := h.join(t)

	require.Eventually(t, func() bool { return len(media.forEntry(entry)) >= 1 }, 5*time.Second, 20*time.Millisecond)
	require.Eventually(t, func() bool {
		e := h.entryRow(t, entry)
		return e.Status == domain.EntryWaiting && h.agentRec(t, agent).Agent.State == domain.AgentReady
	}, 5*time.Second, 20*time.Millisecond)
	assert.Zero(t, h.agentRec(t, agent).Agent.MissedInRow, "not a miss")
}
