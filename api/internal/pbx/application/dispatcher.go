package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// Dispatcher timings (LLD-03 §3.3.1 items 5, 6 and 8).
const (
	// DispatchAcquireEvery is how often an instance tries the locks of the
	// enabled queues it does not hold.
	DispatchAcquireEvery = 5 * time.Second
	// DispatchTick is the safety tick that covers a lost notification and
	// the retry_seconds wait.
	DispatchTick = time.Second
	// reservationGrace is added to ring_seconds for a reservation's TTL.
	reservationGrace = 10 * time.Second
	// listenRetry is the pause before LISTEN acd_wake is opened again.
	listenRetry = time.Second
	// offerTimeout bounds QueueMedia.Offer, which runs after commit even
	// when the dispatcher is stopping.
	offerTimeout = 10 * time.Second
)

// OutboxQueueEntryOffered is the dispatcher's outbox fact (LLD-03 §3.3.1
// item 10).
const OutboxQueueEntryOffered = "pbx.queue_entry_offered"

// OfferFailedCause is the RINGNOANSWER cause of an offer no device of
// could be rung (telephony's ErrEngineUnavailable).
const OfferFailedCause = "offer_failed"

// errNoOffer abandons an offer's transaction without an error: the entry
// moved on, or no planned agent could be reserved.
var errNoOffer = errors.New("nothing to offer")

// QueueOverflowFailed ends the call of a caller who left a queue when its
// destination could not be resolved or reached (LLD-03 §3.3.2 item 9).
const QueueOverflowFailed = "overflow_failed"

// QueueExitResolver resolves where a caller leaving entry e goes, through
// the flow resolver, for QueueMedia.Leave (Service.ResolveQueueExit).
type QueueExitResolver interface {
	ResolveQueueExit(ctx context.Context, tenantID shareddomain.TenantID, e ports.QueueEntry, dest domain.FlowDestination) (telephonyports.IVRResolution, error)
}

// DispatcherDeps are the ports the dispatcher orchestrates. Outcomes is
// pbx-core's QueueOutcome implementation, whose abandon and release the
// dispatcher reuses inside its own transactions.
type DispatcherDeps struct {
	Locks         ports.DispatchLocker
	Candidates    ports.QueueDispatchCandidates
	Wakes         ports.AcdWakeListener
	Queues        ports.QueueStore
	Entries       ports.QueueEntryStore
	Events        ports.QueueEventStore
	Outbox        ports.OutboxWriter
	Agents        ports.AgentStore
	Dispatch      ports.DispatchStore
	Registrations ports.RegistrationReader
	Addresser     ports.EndpointAddresser
	LiveCalls     telephonyports.LiveCalls
	Media         telephonyports.QueueMedia
	Outcomes      *QueueOutcomes
	// Overflow resolves an exiting caller's destination through the flow
	// resolver (Service.ResolveQueueExit, design D4 item 2).
	Overflow QueueExitResolver
	Logger   *slog.Logger
	Now      func() time.Time
	// AcquireEvery and Tick default to DispatchAcquireEvery and
	// DispatchTick.
	AcquireEvery time.Duration
	Tick         time.Duration
}

// Dispatcher is one instance's dispatcher manager (LLD-03 §3.3.1 items
// 5-9, design D5). It tries every enabled queue's session advisory lock
// every AcquireEvery and runs one goroutine per lock it holds. Each
// goroutine plans on every acd_wake for its queue and on every Tick,
// writes every reservation and offer on the lock's own connection
// (natural fencing: a dispatcher that lost its connection cannot write),
// commits, and only then asks telephony to ring the agents.
type Dispatcher struct {
	d DispatcherDeps

	mu   sync.Mutex
	held map[string]*heldQueue
}

type heldQueue struct {
	q      ports.DispatchQueue
	wake   chan struct{}
	cancel context.CancelFunc
	done   chan struct{}
}

// NewDispatcher wires the dispatcher manager.
func NewDispatcher(d DispatcherDeps) *Dispatcher {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Now == nil {
		d.Now = func() time.Time { return time.Now().UTC() }
	}
	if d.AcquireEvery <= 0 {
		d.AcquireEvery = DispatchAcquireEvery
	}
	if d.Tick <= 0 {
		d.Tick = DispatchTick
	}
	return &Dispatcher{d: d, held: map[string]*heldQueue{}}
}

// Holds reports whether this instance runs q's dispatcher.
func (d *Dispatcher) Holds(q ports.DispatchQueue) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.held[q.Key()]
	return ok
}

// Run manages the locks until ctx ends, then stops every queue's
// dispatcher and releases its lock before returning.
func (d *Dispatcher) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Go(func() { d.listen(ctx) })
	for {
		d.acquire(ctx)
		select {
		case <-ctx.Done():
			d.stopAll()
			wg.Wait()
			return
		case <-time.After(d.d.AcquireEvery):
		}
	}
}

// acquire stops the dispatchers of queues no longer enabled and tries the
// lock of every enabled queue not held here.
func (d *Dispatcher) acquire(ctx context.Context) {
	candidates, err := d.d.Candidates.DispatchCandidates(ctx)
	if err != nil {
		if ctx.Err() == nil {
			d.d.Logger.Error("pbx: list queues to dispatch", "error", err)
		}
		return
	}
	want := make(map[string]bool, len(candidates))
	for _, q := range candidates {
		want[q.Key()] = true
	}
	d.mu.Lock()
	for key, h := range d.held {
		if !want[key] {
			h.cancel()
		}
	}
	d.mu.Unlock()
	for _, q := range candidates {
		if ctx.Err() != nil {
			return
		}
		if d.Holds(q) {
			continue
		}
		session, ok, err := d.d.Locks.TryLockQueue(ctx, q)
		if err != nil {
			if ctx.Err() == nil {
				d.d.Logger.Warn("pbx: try queue dispatcher lock", "tenant_id", q.TenantID, "queue_id", q.QueueID, "error", err)
			}
			continue
		}
		if ok {
			d.start(ctx, q, session)
		}
	}
}

func (d *Dispatcher) start(ctx context.Context, q ports.DispatchQueue, session ports.DispatchSession) {
	qctx, cancel := context.WithCancel(ctx)
	h := &heldQueue{q: q, wake: make(chan struct{}, 1), cancel: cancel, done: make(chan struct{})}
	d.mu.Lock()
	d.held[q.Key()] = h
	d.mu.Unlock()
	d.d.Logger.Info("pbx: queue dispatcher acquired", "tenant_id", q.TenantID, "queue_id", q.QueueID)
	go func() {
		defer close(h.done)
		defer cancel()
		d.runQueue(qctx, q, session, h.wake)
		session.Close()
		d.mu.Lock()
		if d.held[q.Key()] == h {
			delete(d.held, q.Key())
		}
		d.mu.Unlock()
		d.d.Logger.Info("pbx: queue dispatcher released", "tenant_id", q.TenantID, "queue_id", q.QueueID)
	}()
}

func (d *Dispatcher) stopAll() {
	d.mu.Lock()
	held := make([]*heldQueue, 0, len(d.held))
	for _, h := range d.held {
		held = append(held, h)
		h.cancel()
	}
	d.mu.Unlock()
	for _, h := range held {
		<-h.done
	}
}

// listen keeps a LISTEN acd_wake session open and routes each wake to the
// queues it names. While it is down the tick still dispatches.
func (d *Dispatcher) listen(ctx context.Context) {
	for ctx.Err() == nil {
		wakes, err := d.d.Wakes.ListenAcdWake(ctx)
		if err == nil {
			d.drain(ctx, wakes)
			wakes.Close()
		} else if ctx.Err() == nil {
			d.d.Logger.Warn("pbx: listen acd_wake", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(listenRetry):
		}
	}
}

func (d *Dispatcher) drain(ctx context.Context, wakes ports.AcdWakes) {
	for {
		w, err := wakes.Next(ctx)
		if err != nil {
			if ctx.Err() == nil {
				d.d.Logger.Warn("pbx: acd_wake connection lost", "error", err)
			}
			return
		}
		d.route(w)
	}
}

func (d *Dispatcher) route(w ports.AcdWake) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, h := range d.held {
		if h.q.TenantID == w.TenantID && (w.Queue == "*" || w.Queue == h.q.QueueID.String()) {
			select {
			case h.wake <- struct{}{}:
			default: // a wake is already pending
			}
		}
	}
}

// runQueue recovers q, then dispatches it at once and on every wake and
// tick, until ctx ends or the lock's connection is lost.
func (d *Dispatcher) runQueue(ctx context.Context, q ports.DispatchQueue, session ports.DispatchSession, wake <-chan struct{}) {
	tick := time.NewTicker(d.d.Tick)
	defer tick.Stop()
	recovered := false
	for {
		var err error
		if !recovered {
			// Recovery runs on acquire, before the first plan, and again on
			// each wake or tick until it succeeds (task 3.6).
			err = d.recoverQueue(ctx, q, session)
			recovered = err == nil
		}
		if err == nil {
			err = d.dispatch(ctx, q, session)
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if perr := session.Ping(ctx); perr != nil {
				d.d.Logger.Warn("pbx: queue dispatcher lost its connection", "tenant_id", q.TenantID, "queue_id", q.QueueID, "error", err)
				return
			}
			d.d.Logger.Error("pbx: queue dispatch failed", "tenant_id", q.TenantID, "queue_id", q.QueueID, "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-tick.C:
		}
	}
}

// plan is what one dispatch reads on the lock's connection.
type plan struct {
	queue   ports.QueueRecord
	entries []ports.QueueEntry
	members []domain.MemberSnapshot
	rrLast  int
}

// dispatch runs one plan (LLD-03 §3.3.1 item 7) and makes its offers.
func (d *Dispatcher) dispatch(ctx context.Context, q ports.DispatchQueue, session ports.DispatchSession) error {
	var p plan
	err := session.InTenant(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if p.queue, err = d.d.Queues.GetQueue(ctx, tx, q.TenantID, q.QueueID); err != nil {
			return err
		}
		if p.entries, err = d.d.Entries.OpenEntries(ctx, tx, q.TenantID, q.QueueID); err != nil {
			return err
		}
		if p.members, err = d.d.Dispatch.DispatchMembers(ctx, tx, q.TenantID, q.QueueID, p.queue.Config.Weight); err != nil {
			return err
		}
		p.rrLast, err = d.d.Dispatch.RoundRobinCursor(ctx, tx, q.TenantID, q.QueueID)
		return err
	})
	if errors.Is(err, ports.ErrNotFound) {
		return nil // deleted: the manager drops it on its next round
	}
	if err != nil {
		return err
	}
	if !p.queue.Config.Enabled || !anyWaiting(p.entries) {
		return nil
	}
	if len(p.members) > 0 {
		if err := d.offerAll(ctx, q, session, &p); err != nil {
			return err
		}
	}
	// The order table offers first (LLD-03 §3.3.2 row 1); the timers then
	// apply to the callers still waiting.
	return d.timers(ctx, q, session, p)
}

// offerAll makes the plan's offers, marking each claimed entry offered in
// p so the timers see it ringing.
func (d *Dispatcher) offerAll(ctx context.Context, q ports.DispatchQueue, session ports.DispatchSession, p *plan) error {
	if err := d.observe(ctx, q.TenantID, p.members); err != nil {
		return err
	}
	now := d.d.Now()
	views := make([]domain.EntryView, len(p.entries))
	for i, e := range p.entries {
		views[i] = e.EntryView
	}
	offers := domain.PlanDispatch(p.queue.Config, p.rrLast, views, p.members, now, uint64(now.UnixNano()))
	for _, o := range offers {
		claimed, err := d.offer(ctx, q, session, *p, o)
		if err != nil {
			return err
		}
		if claimed {
			for i := range p.entries {
				if p.entries[i].ID == o.EntryID {
					p.entries[i].Status = domain.EntryOffered
				}
			}
		}
	}
	return nil
}

func anyWaiting(entries []ports.QueueEntry) bool {
	for _, e := range entries {
		if e.Status == domain.EntryWaiting {
			return true
		}
	}
	return false
}

// observe fills what the members' rows do not hold: a registered device
// at the login extension, and the extension in a live call (LiveCalls,
// once per plan; design D5).
func (d *Dispatcher) observe(ctx context.Context, tenant shareddomain.TenantID, members []domain.MemberSnapshot) error {
	calls, err := d.d.LiveCalls.List(ctx, tenant)
	if err != nil {
		return fmt.Errorf("list live calls: %w", err)
	}
	inCall := map[string]bool{}
	for _, c := range calls {
		for _, p := range c.Participants {
			if p.ExtensionID != nil {
				inCall[p.ExtensionID.String()] = true
			}
		}
	}
	var ids []shareddomain.ExtensionID
	for _, m := range members {
		if m.Agent.ExtensionID == "" {
			continue
		}
		id, err := shareddomain.ParseExtensionID(m.Agent.ExtensionID)
		if err != nil {
			return err
		}
		ids = append(ids, id)
	}
	registered := map[shareddomain.ExtensionID]domain.RegistrationStatus{}
	if len(ids) > 0 {
		if registered, err = d.d.Registrations.RegistrationStatus(ctx, ids); err != nil {
			return fmt.Errorf("read registrations: %w", err)
		}
	}
	for i := range members {
		m := &members[i]
		if m.Agent.ExtensionID == "" {
			continue
		}
		id, _ := shareddomain.ParseExtensionID(m.Agent.ExtensionID)
		m.Registered = registered[id] == domain.StatusRegistered
		m.InCall = inCall[m.Agent.ExtensionID]
	}
	return nil
}

// offer makes one planned offer (LLD-03 §3.3.1 items 8-9). One transaction
// on the lock's connection locks the entry first (the outcomes' lock
// order), reserves the first agent it can (every agent it can for
// ring_all; zero rows moves to the next candidate), marks the entry
// offered with its OFFER event and outbox fact, and moves the round-robin
// cursor. After commit, telephony rings the agents.
// claimed reports that the entry was offered.
func (d *Dispatcher) offer(ctx context.Context, q ports.DispatchQueue, session ports.DispatchSession, p plan, o domain.QueueOffer) (claimed bool, err error) {
	offerID := uuid.New()
	var (
		entry    ports.QueueEntry
		reserved []shareddomain.PrincipalID
	)
	err = session.InTenant(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		entry, reserved, err = d.claim(ctx, tx, q, p, o, offerID)
		return err
	})
	if errors.Is(err, errNoOffer) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("offer entry %s: %w", o.EntryID, err)
	}
	return true, d.ring(ctx, q, session, p, entry, offerID, reserved)
}

// claim is offer's transaction; errNoOffer rolls it back quietly.
func (d *Dispatcher) claim(ctx context.Context, tx pgx.Tx, q ports.DispatchQueue, p plan, o domain.QueueOffer, offerID uuid.UUID) (ports.QueueEntry, []shareddomain.PrincipalID, error) {
	cfg := p.queue.Config
	e, err := d.d.Entries.LockEntry(ctx, tx, q.TenantID, o.EntryID)
	switch {
	case errors.Is(err, ports.ErrNotFound):
		return e, nil, errNoOffer
	case err != nil:
		return e, nil, err
	case e.Status != domain.EntryWaiting:
		return e, nil, errNoOffer
	}
	reserved, err := d.reserve(ctx, tx, q.TenantID, cfg, o, offerID)
	if err != nil {
		return e, nil, err
	}
	_, effects, err := domain.NextEntryState(e.EntryView,
		domain.EntryEvent{Kind: domain.EvEntryOffered, OfferID: offerID, Agents: reserved}, cfg, d.d.Now())
	if err != nil {
		return e, nil, err
	}
	entry, err := d.d.Entries.ClaimEntry(ctx, tx, q.TenantID, e.ID, offerID, reserved)
	if err != nil {
		return e, nil, err
	}
	if err := appendEntryEvents(ctx, d.d.Events, tx, q.TenantID, entry, shareddomain.PrincipalID{}, effects,
		ports.QueueEventData{OfferID: offerID.String()}); err != nil {
		return e, nil, err
	}
	ids := make([]string, len(reserved))
	for i, a := range reserved {
		ids[i] = a.String()
	}
	if err := d.d.Outbox.AppendOutbox(ctx, tx, q.TenantID, OutboxQueueEntryOffered, entry.ID.String(),
		queueEntryOfferedFact{EntryID: entry.ID.String(), PrincipalIDs: ids}); err != nil {
		return e, nil, err
	}
	if cfg.Strategy == domain.StrategyRoundRobin {
		if err := d.d.Dispatch.SetRoundRobinCursor(ctx, tx, q.TenantID, q.QueueID, memberPosition(p.members, reserved[0])); err != nil {
			return e, nil, err
		}
	}
	return entry, reserved, nil
}

// reserve reserves the offer's first agent it can, or every agent it can
// for ring_all, under the offer with TTL ring_seconds + 10 s (design D2:
// zero rows means another offer has the agent; try the next).
func (d *Dispatcher) reserve(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, cfg domain.QueueConfig, o domain.QueueOffer, offerID uuid.UUID) ([]shareddomain.PrincipalID, error) {
	ttl := time.Duration(cfg.RingSeconds)*time.Second + reservationGrace
	var reserved []shareddomain.PrincipalID
	for _, agent := range o.Agents {
		_, ok, err := d.d.Agents.Reserve(ctx, tx, tenant, agent, ports.AgentReservation{ID: uuid.New(), Kind: queueReservationKind, Ref: offerID, TTL: ttl})
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		reserved = append(reserved, agent)
		if !o.RingAll {
			break
		}
	}
	if len(reserved) == 0 {
		return nil, errNoOffer
	}
	return reserved, nil
}

// ring asks telephony to ring the reserved agents, after commit. A leg
// that already exists counts as rung; a caller who is gone closes the
// entry as abandoned; any other failure puts the caller back to waiting
// and releases the agents without a miss.
func (d *Dispatcher) ring(ctx context.Context, q ports.DispatchQueue, session ports.DispatchSession, p plan, entry ports.QueueEntry, offerID uuid.UUID, reserved []shareddomain.PrincipalID) error {
	offer := telephonyports.QueueOffer{
		OfferID: telephonyports.OfferID(offerID), Entry: telephonyports.QueueEntryID(entry.ID), TenantID: q.TenantID,
		CallID: shareddomain.CallID(entry.CallID), RingSeconds: p.queue.Config.RingSeconds,
		CallerID: callerID(p.queue.Config.Name, entry.CallerNumber),
	}
	for _, agent := range reserved {
		offer.Agents = append(offer.Agents, d.offeredAgent(p.members, agent))
	}
	octx, cancel := context.WithTimeout(context.WithoutCancel(ctx), offerTimeout)
	err := d.d.Media.Offer(octx, offer)
	cancel()
	if err == nil || errors.Is(err, telephonyports.ErrOfferExists) {
		return nil
	}
	// The offer is committed; settle it even if the queue's context was
	// cancelled meanwhile (queue disabled, shutdown), or the entry would
	// stay offered with its agents reserved until recovery.
	cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), offerTimeout)
	defer ccancel()
	if errors.Is(err, telephonyports.ErrCallGone) {
		return d.closeGone(cctx, q, session, entry.ID, offerID)
	}
	d.d.Logger.Warn("pbx: queue offer could not ring; the caller waits again", "entry_id", entry.ID, "offer_id", offerID, "error", err)
	return d.undoOffer(cctx, q, session, offerID)
}

func (d *Dispatcher) offeredAgent(members []domain.MemberSnapshot, agent shareddomain.PrincipalID) telephonyports.OfferedAgent {
	out := telephonyports.OfferedAgent{PrincipalID: agent}
	for _, m := range members {
		if m.PrincipalID != agent {
			continue
		}
		if ext, err := shareddomain.ParseExtensionID(m.Agent.ExtensionID); err == nil {
			out.ExtensionID = ext
			out.DeviceURIs = []string{d.d.Addresser.ExtensionAddress(ext)}
		}
	}
	return out
}

// closeGone abandons the entry whose caller left before the legs rang
// (task 3.3 correction): CallerLeft may not have arrived, or ever will.
func (d *Dispatcher) closeGone(ctx context.Context, q ports.DispatchQueue, session ports.DispatchSession, entryID, offerID uuid.UUID) error {
	return session.InTenant(ctx, func(ctx context.Context, tx pgx.Tx) error {
		e, err := d.d.Entries.LockEntry(ctx, tx, q.TenantID, entryID)
		if errors.Is(err, ports.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if e.Status != domain.EntryOffered || e.OfferID != offerID {
			return nil // CallerLeft (or another outcome) got there first
		}
		_, err = d.d.Outcomes.abandon(ctx, tx, q.TenantID, e)
		return err
	})
}

// undoOffer returns the entry of an offer nobody could be rung for to
// waiting (RINGNOANSWER, cause offer_failed) and releases its agents
// without a miss. The retry_seconds rule then spaces the next attempt.
func (d *Dispatcher) undoOffer(ctx context.Context, q ports.DispatchQueue, session ports.DispatchSession, offerID uuid.UUID) error {
	return session.InTenant(ctx, func(ctx context.Context, tx pgx.Tx) error {
		e, err := d.d.Entries.LockEntryByOffer(ctx, tx, q.TenantID, offerID)
		if errors.Is(err, ports.ErrQueueEntryMoved) {
			return nil
		}
		if err != nil {
			return err
		}
		if e.Status != domain.EntryOffered {
			return nil
		}
		rec, err := d.d.Queues.GetQueue(ctx, tx, q.TenantID, e.QueueID)
		if err != nil {
			return err
		}
		_, effects, err := domain.NextEntryState(e.EntryView, domain.EntryEvent{Kind: domain.EvEntryRejected, OfferID: offerID}, rec.Config, d.d.Now())
		if err != nil {
			return err
		}
		back, err := d.d.Entries.ReturnEntry(ctx, tx, q.TenantID, offerID)
		if err != nil {
			return err
		}
		if err := appendEntryEvents(ctx, d.d.Events, tx, q.TenantID, back, shareddomain.PrincipalID{}, effects,
			ports.QueueEventData{OfferID: offerID.String(), Cause: OfferFailedCause}); err != nil {
			return err
		}
		for _, agent := range e.LastOfferedTo {
			if err := d.d.Outcomes.cancelAgent(ctx, tx, q.TenantID, agent, offerID); err != nil {
				return err
			}
		}
		return nil
	})
}

func memberPosition(members []domain.MemberSnapshot, p shareddomain.PrincipalID) int {
	for _, m := range members {
		if m.PrincipalID == p {
			return m.Position
		}
	}
	return 0
}

// callerID is what the agent's phone shows: the queue name, then the
// caller's number.
func callerID(queue, number string) string {
	if number == "" {
		return queue
	}
	return queue + ": " + number
}

type queueEntryOfferedFact struct {
	EntryID      string   `json:"entry_id"`
	PrincipalIDs []string `json:"principal_ids"`
}
