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
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// answeredStatementTimeout bounds every statement of Answered's
// transaction (design D5), inside telephony's 2 s QueueAnsweredDeadline:
// a stalled database rejects and rolls back rather than connecting late.
const answeredStatementTimeout = "1500ms"

// answeredLookupTimeout bounds Answered's tenant lookup, which runs before
// the statement timeout applies.
const answeredLookupTimeout = 1500 * time.Millisecond

// QueueOutcomeDeps are the ports QueueOutcomes orchestrates. Agents is the
// agent service whose transitions run inside the outcome's transaction.
type QueueOutcomeDeps struct {
	Agents  *AgentService
	Entries ports.QueueEntryStore
	Events  ports.QueueEventStore
	Queues  ports.QueueStore
	Outbox  ports.OutboxWriter
	Locator ports.QueueEntryLocator
	Waker   ports.AcdWaker
	Logger  *slog.Logger
	Now     func() time.Time
}

// QueueOutcomes is pbx-core's side of telephony's QueueOutcome port
// (LLD-01 §23.1, design D4/D5). Each outcome is one transaction under the
// entry's tenant that locks the entry first, then the agents, so the
// outcomes of one entry apply one at a time and in a fixed lock order.
//
// Telephony retries Missed, Ended and CallerLeft for about 30 s (task 3.3
// correction), so each is idempotent: an outcome for an entry or offer
// that has already moved on changes nothing and returns nil.
//
// Offers follow the dispatcher's convention (task 3.5): every agent of an
// offer is reserved with reserved_kind 'queue' and reserved_ref = the
// offer id, so an agent's reservation names the offer it rings for.
type QueueOutcomes struct {
	pool *corepostgres.Pool
	d    QueueOutcomeDeps

	mu    sync.RWMutex
	media telephonyports.QueueMedia
}

var _ telephonyports.QueueOutcome = (*QueueOutcomes)(nil)

// NewQueueOutcomes wires the outcome handlers.
func NewQueueOutcomes(pool *corepostgres.Pool, d QueueOutcomeDeps) *QueueOutcomes {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Now == nil {
		d.Now = func() time.Time { return time.Now().UTC() }
	}
	return &QueueOutcomes{pool: pool, d: d}
}

// SetMedia wires telephony's QueueMedia, which CallerLeft cancels the
// ringing offer through. The composition root sets it once both exist.
func (o *QueueOutcomes) SetMedia(m telephonyports.QueueMedia) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.media = m
}

func (o *QueueOutcomes) queueMedia() telephonyports.QueueMedia {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.media
}

// Answered decides an agent's answer (LLD-03 §3.3.1 item 10): the first
// agent of a ringing offer connects (entry connected, agent Busy, the
// offer's other agents released without a miss, CONNECT and the outbox
// fact); anything else is Reject, releasing the agent if it is still
// reserved under the offer. A repeated answer by the agent who won is
// Connect again. Every statement runs under a 1.5 s timeout; an error is
// returned with Reject, and nothing is applied.
func (o *QueueOutcomes) Answered(ctx context.Context, offer telephonyports.OfferID, agent shareddomain.PrincipalID) (telephonyports.ConnectVerdict, error) {
	reject := telephonyports.ConnectVerdictReject
	offerID := uuid.UUID(offer)
	// The tenant lookup runs before the transaction's statement timeout
	// is set, so bound it by the same budget.
	lookupCtx, cancel := context.WithTimeout(ctx, answeredLookupTimeout)
	tenant, ok, err := o.d.Locator.OfferTenant(lookupCtx, offerID)
	cancel()
	if err != nil || !ok {
		return reject, err
	}
	verdict := reject
	err = o.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = '`+answeredStatementTimeout+`'`); err != nil {
			return err
		}
		e, err := o.d.Entries.LockEntryByOffer(ctx, tx, tenant, offerID)
		if errors.Is(err, ports.ErrQueueEntryMoved) {
			return o.cancelAgent(ctx, tx, tenant, agent, offerID)
		}
		if err != nil {
			return err
		}
		if e.Status == domain.EntryConnected {
			if e.AgentPrincipalID == agent {
				verdict = telephonyports.ConnectVerdictConnect
				return nil
			}
			return o.cancelAgent(ctx, tx, tenant, agent, offerID)
		}
		won, err := o.connect(ctx, tx, tenant, e, offerID, agent)
		if won {
			verdict = telephonyports.ConnectVerdictConnect
		}
		return err
	})
	if err != nil {
		return reject, fmt.Errorf("queue answered %s: %w", offerID, err)
	}
	return verdict, nil
}

// connect applies the first answer of e's ringing offer. won is false when
// the agent is not reserved under the offer (its reservation expired or
// was never this one): the offer keeps ringing for the others.
func (o *QueueOutcomes) connect(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, e ports.QueueEntry, offerID uuid.UUID, agent shareddomain.PrincipalID) (bool, error) {
	q, err := o.d.Queues.GetQueue(ctx, tx, tenant, e.QueueID)
	if err != nil {
		return false, err
	}
	_, effects, err := domain.NextEntryState(e.EntryView, domain.EntryEvent{Kind: domain.EvEntryAnswered, OfferID: offerID, Agent: agent}, q.Config, o.d.Now())
	if err != nil {
		return false, err
	}
	if _, _, err := o.d.Agents.applyTx(ctx, tx, tenant, agent, domain.AgentEvent{Kind: domain.EvOfferAnswered, Ref: offerID.String()}, ApplyOptions{}); err != nil {
		if isStaleAgentOutcome(err) {
			return false, nil
		}
		return false, err
	}
	connected, err := o.d.Entries.ConnectEntry(ctx, tx, tenant, offerID, agent)
	if err != nil {
		return false, err
	}
	waited := sinceMS(connected.EnteredAt, connected.ConnectedAt)
	if err := o.appendEntryEvents(ctx, tx, tenant, connected, agent, effects, ports.QueueEventData{WaitedMS: waited, OfferID: offerID.String()}); err != nil {
		return false, err
	}
	for _, p := range e.LastOfferedTo {
		if p != agent {
			if err := o.cancelAgent(ctx, tx, tenant, p, offerID); err != nil {
				return false, err
			}
		}
	}
	return true, o.d.Outbox.AppendOutbox(ctx, tx, tenant, OutboxQueueEntryConnected, connected.ID.String(), queueEntryConnectedFact{
		EntryID: connected.ID.String(), PrincipalID: agent.String(), WaitedMS: waited,
	})
}

// Missed records an agent's unanswered leg (LLD-03 §3.3.1 item 11): the
// agent gets OfferMissed under the queue's autopause_after_missed, and
// when no other agent of the offer still rings the caller returns to
// waiting (RINGNOANSWER naming the offer and cause) and the dispatcher is
// woken. connect_failed for the connected entry undoes the connect
// instead: the caller waits again and the agent is released without a
// miss. A miss for an offer that has moved on changes nothing.
func (o *QueueOutcomes) Missed(ctx context.Context, offer telephonyports.OfferID, agent shareddomain.PrincipalID, cause string) error {
	offerID := uuid.UUID(offer)
	tenant, ok, err := o.d.Locator.OfferTenant(ctx, offerID)
	if err != nil || !ok {
		return err
	}
	err = o.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		e, err := o.d.Entries.LockEntryByOffer(ctx, tx, tenant, offerID)
		if errors.Is(err, ports.ErrQueueEntryMoved) {
			return nil
		}
		if err != nil {
			return err
		}
		if cause == telephonyports.QueueMissedConnectFailed && e.Status == domain.EntryConnected && e.AgentPrincipalID == agent {
			return o.connectFailed(ctx, tx, tenant, e, offerID, agent)
		}
		if e.Status != domain.EntryOffered {
			return nil
		}
		return o.missed(ctx, tx, tenant, e, offerID, agent, cause)
	})
	if err != nil {
		return fmt.Errorf("queue missed %s: %w", offerID, err)
	}
	return nil
}

func (o *QueueOutcomes) missed(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, e ports.QueueEntry, offerID uuid.UUID, agent shareddomain.PrincipalID, cause string) error {
	q, err := o.d.Queues.GetQueue(ctx, tx, tenant, e.QueueID)
	if err != nil {
		return err
	}
	_, _, err = o.d.Agents.applyTx(ctx, tx, tenant, agent, domain.AgentEvent{Kind: domain.EvOfferMissed, Ref: offerID.String()},
		ApplyOptions{AutopauseAfter: q.Config.AutopauseAfterMissed})
	if isStaleAgentOutcome(err) {
		return nil // a repeat: this agent's miss was already applied
	}
	if err != nil {
		return err
	}
	ringing, err := o.stillRinging(ctx, tx, tenant, e, offerID, agent)
	if err != nil || ringing {
		return err
	}
	_, effects, err := domain.NextEntryState(e.EntryView, domain.EntryEvent{Kind: domain.EvEntryMissed, OfferID: offerID}, q.Config, o.d.Now())
	if err != nil {
		return err
	}
	back, err := o.d.Entries.ReturnEntry(ctx, tx, tenant, offerID)
	if err != nil {
		return err
	}
	// The entry's row names no agent: the agent's miss is its own row
	// (RINGNOANSWER, or AGENT_PAUSE on an autopause; design D7).
	if err := o.appendEntryEvents(ctx, tx, tenant, back, shareddomain.PrincipalID{}, effects, ports.QueueEventData{OfferID: offerID.String(), Cause: cause}); err != nil {
		return err
	}
	return o.d.Waker.NotifyAcdWake(ctx, tx, tenant, []string{back.QueueID.String()})
}

// stillRinging reports whether another agent of the offer is still
// reserved under it (a ring-all offer the others have not answered or
// missed). The entry lock is held, so outcomes of the offer are ordered.
func (o *QueueOutcomes) stillRinging(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, e ports.QueueEntry, offerID uuid.UUID, agent shareddomain.PrincipalID) (bool, error) {
	for _, p := range e.LastOfferedTo {
		if p == agent {
			continue
		}
		rec, err := o.d.Agents.d.Agents.GetAgent(ctx, tx, tenant, p)
		if errors.Is(err, ports.ErrNotFound) {
			continue
		}
		if err != nil {
			return false, err
		}
		if rec.Agent.State == domain.AgentReserved && rec.Agent.ReservedRef == offerID.String() {
			return true, nil
		}
	}
	return false, nil
}

// connectFailed undoes a connect the engine could not complete.
func (o *QueueOutcomes) connectFailed(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, e ports.QueueEntry, offerID uuid.UUID, agent shareddomain.PrincipalID) error {
	q, err := o.d.Queues.GetQueue(ctx, tx, tenant, e.QueueID)
	if err != nil {
		return err
	}
	_, effects, err := domain.NextEntryState(e.EntryView, domain.EntryEvent{Kind: domain.EvEntryConnectFailed, OfferID: offerID, Agent: agent}, q.Config, o.d.Now())
	if err != nil {
		return err
	}
	if _, _, err := o.d.Agents.applyTx(ctx, tx, tenant, agent, domain.AgentEvent{Kind: domain.EvConnectFailed, Ref: offerID.String()}, ApplyOptions{}); err != nil {
		if !isStaleAgentOutcome(err) {
			return err
		}
		// The caller is back on hold in telephony whatever the agent's
		// row says; the entry still returns to waiting.
		o.d.Logger.Warn("pbx: connect failed for an agent no longer busy on the offer", "offer_id", offerID, "principal_id", agent, "error", err)
	}
	back, err := o.d.Entries.UnconnectEntry(ctx, tx, tenant, offerID, agent)
	if err != nil {
		return err
	}
	if err := o.appendEntryEvents(ctx, tx, tenant, back, agent, effects,
		ports.QueueEventData{OfferID: offerID.String(), Cause: telephonyports.QueueMissedConnectFailed}); err != nil {
		return err
	}
	return o.d.Waker.NotifyAcdWake(ctx, tx, tenant, []string{back.QueueID.String()})
}

// Ended completes a connected entry (LLD-03 §3.3.1 item 12):
// COMPLETEAGENT, COMPLETECALLER or TRANSFER with the talk time, the outbox
// fact, and WorkEnded for the agent, entering the queue's wrap-up. An
// entry that is not connected (never was, or already ended) is a no-op.
func (o *QueueOutcomes) Ended(ctx context.Context, entry telephonyports.QueueEntryID, reason string) error {
	entryID := uuid.UUID(entry)
	tenant, ok, err := o.d.Locator.EntryTenant(ctx, entryID)
	if err != nil || !ok {
		return err
	}
	err = o.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		e, err := o.d.Entries.LockEntry(ctx, tx, tenant, entryID)
		if errors.Is(err, ports.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if e.Status != domain.EntryConnected {
			return nil
		}
		return o.ended(ctx, tx, tenant, e, endReason(reason))
	})
	if err != nil {
		return fmt.Errorf("queue ended %s: %w", entryID, err)
	}
	return nil
}

func (o *QueueOutcomes) ended(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, e ports.QueueEntry, reason string) error {
	q, err := o.d.Queues.GetQueue(ctx, tx, tenant, e.QueueID)
	if err != nil {
		return err
	}
	_, effects, err := domain.NextEntryState(e.EntryView, domain.EntryEvent{Kind: domain.EvEntryEnded, Reason: reason}, q.Config, o.d.Now())
	if err != nil {
		return err
	}
	closed, err := o.d.Entries.CloseEntry(ctx, tx, tenant, e.ID, ports.QueueEntryClose{Status: domain.EntryCompleted, EndReason: reason})
	if err != nil {
		return err
	}
	talk := sinceMS(closed.ConnectedAt, closed.EndedAt)
	if err := o.appendEntryEvents(ctx, tx, tenant, closed, e.AgentPrincipalID, effects, ports.QueueEventData{TalkMS: talk}); err != nil {
		return err
	}
	if !e.AgentPrincipalID.IsZero() {
		_, _, err := o.d.Agents.applyTx(ctx, tx, tenant, e.AgentPrincipalID, domain.AgentEvent{Kind: domain.EvWorkEnded, Ref: e.OfferID.String()},
			ApplyOptions{WrapUpSeconds: q.Config.WrapUpSeconds})
		if err != nil && !isStaleAgentOutcome(err) {
			return err
		}
		if err != nil {
			o.d.Logger.Warn("pbx: queue call ended for an agent no longer busy on it", "entry_id", e.ID, "principal_id", e.AgentPrincipalID, "error", err)
		}
	}
	return o.d.Outbox.AppendOutbox(ctx, tx, tenant, OutboxQueueEntryCompleted, closed.ID.String(), queueEntryCompletedFact{
		EntryID: closed.ID.String(), TalkMS: talk, Reason: reason,
	})
}

// CallerLeft abandons a waiting or offered entry (LLD-03 §3.3.1 item 4):
// ABANDON with the wait, the outbox fact, the offer's agents released
// without a miss, the dispatcher woken, and, after commit, the ringing
// offer cancelled through QueueMedia with caller_abandoned. A connected or
// ended entry is a no-op: a connected caller's leaving arrives as Ended.
func (o *QueueOutcomes) CallerLeft(ctx context.Context, entry telephonyports.QueueEntryID) error {
	entryID := uuid.UUID(entry)
	tenant, ok, err := o.d.Locator.EntryTenant(ctx, entryID)
	if err != nil || !ok {
		return err
	}
	var cancels []domain.EntryEffect
	err = o.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		cancels = nil
		e, err := o.d.Entries.LockEntry(ctx, tx, tenant, entryID)
		if errors.Is(err, ports.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if e.Status != domain.EntryWaiting && e.Status != domain.EntryOffered {
			return nil
		}
		cancels, err = o.abandon(ctx, tx, tenant, e)
		return err
	})
	if err != nil {
		return fmt.Errorf("queue caller left %s: %w", entryID, err)
	}
	media := o.queueMedia()
	for _, c := range cancels {
		if media == nil {
			break
		}
		// Telephony already stops the legs of a caller who left; this is
		// its idempotent confirmation. A failure is logged: a retry of
		// CallerLeft finds the entry abandoned and would not cancel again.
		if err := media.Cancel(ctx, telephonyports.OfferID(c.CancelOffer), c.CancelReason); err != nil {
			o.d.Logger.Warn("pbx: cancel the abandoned caller's offer", "entry_id", entryID, "offer_id", c.CancelOffer, "error", err)
		}
	}
	return nil
}

// abandon closes e as abandoned and returns the offers to cancel.
func (o *QueueOutcomes) abandon(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, e ports.QueueEntry) ([]domain.EntryEffect, error) {
	return o.abandonAs(ctx, tx, tenant, e, "")
}

// abandonAs closes e as abandoned with reason ("" for a caller who left,
// domain.EndReasonLost for recovery) and returns the offers to cancel.
func (o *QueueOutcomes) abandonAs(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, e ports.QueueEntry, reason string) ([]domain.EntryEffect, error) {
	q, err := o.d.Queues.GetQueue(ctx, tx, tenant, e.QueueID)
	if err != nil {
		return nil, err
	}
	next, effects, err := domain.NextEntryState(e.EntryView, domain.EntryEvent{Kind: domain.EvEntryCallerLeft, Reason: reason}, q.Config, o.d.Now())
	if err != nil {
		return nil, err
	}
	closed, err := o.d.Entries.CloseEntry(ctx, tx, tenant, e.ID, ports.QueueEntryClose{Status: domain.EntryAbandoned, EndReason: next.EndReason})
	if err != nil {
		return nil, err
	}
	waited := sinceMS(closed.EnteredAt, closed.EndedAt)
	var cancels []domain.EntryEffect
	for _, eff := range effects {
		if eff.CancelOffer == uuid.Nil {
			continue
		}
		cancels = append(cancels, eff)
		for _, p := range e.LastOfferedTo {
			if err := o.cancelAgent(ctx, tx, tenant, p, eff.CancelOffer); err != nil {
				return nil, err
			}
		}
	}
	data := ports.QueueEventData{WaitedMS: waited}
	if e.Status == domain.EntryOffered {
		data.OfferID = e.OfferID.String()
	}
	if err := o.appendEntryEvents(ctx, tx, tenant, closed, shareddomain.PrincipalID{}, effects, data); err != nil {
		return nil, err
	}
	if err := o.d.Outbox.AppendOutbox(ctx, tx, tenant, OutboxQueueEntryAbandoned, closed.ID.String(), queueEntryAbandonedFact{
		EntryID: closed.ID.String(), WaitedMS: waited,
	}); err != nil {
		return nil, err
	}
	return cancels, o.d.Waker.NotifyAcdWake(ctx, tx, tenant, []string{closed.QueueID.String()})
}

// overflow closes e (waiting, or offered for a reason other than max
// wait) as overflowed for exit (LLD-03 §3.3.2): the exit's event with the
// wait, the outbox pbx.queue_entry_overflowed fact, and a ringing offer's
// agents released without a miss. The caller holds e's lock, so agents
// are locked after the entry. Telephony's Leave sends the caller on and
// sends no CallerLeft afterwards.
func (o *QueueOutcomes) overflow(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, e ports.QueueEntry, cfg domain.QueueConfig, exit domain.QueueExit) (ports.QueueEntry, error) {
	_, effects, err := domain.NextEntryState(e.EntryView, domain.EntryEvent{Kind: domain.EvEntryOverflow, Reason: exit.Reason}, cfg, o.d.Now())
	if err != nil {
		return ports.QueueEntry{}, err
	}
	closed, err := o.d.Entries.CloseEntry(ctx, tx, tenant, e.ID, ports.QueueEntryClose{
		Status: domain.EntryOverflowed, EndReason: exit.Reason, Overflow: exit.Destination,
	})
	if err != nil {
		return ports.QueueEntry{}, err
	}
	waited := sinceMS(closed.EnteredAt, closed.EndedAt)
	released := false
	for _, eff := range effects {
		if eff.CancelOffer == uuid.Nil {
			continue
		}
		for _, p := range e.LastOfferedTo {
			if err := o.cancelAgent(ctx, tx, tenant, p, eff.CancelOffer); err != nil {
				return ports.QueueEntry{}, err
			}
			released = true
		}
	}
	data := ports.QueueEventData{WaitedMS: waited}
	if e.Status == domain.EntryOffered {
		data.OfferID = e.OfferID.String()
	}
	if err := o.appendEntryEvents(ctx, tx, tenant, closed, shareddomain.PrincipalID{}, effects, data); err != nil {
		return ports.QueueEntry{}, err
	}
	kind := ""
	if exit.Destination != nil {
		kind = string(exit.Destination.Kind)
	}
	if err := o.d.Outbox.AppendOutbox(ctx, tx, tenant, OutboxQueueEntryOverflowed, closed.ID.String(), queueEntryOverflowedFact{
		EntryID: closed.ID.String(), Reason: exit.Reason, DestinationKind: kind, WaitedMS: waited,
	}); err != nil {
		return ports.QueueEntry{}, err
	}
	if released {
		return closed, o.d.Waker.NotifyAcdWake(ctx, tx, tenant, []string{closed.QueueID.String()})
	}
	return closed, nil
}

// cancelAgent releases p from the offer without a miss (OfferCancelled)
// if p is still reserved under it; otherwise it changes nothing.
func (o *QueueOutcomes) cancelAgent(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, p shareddomain.PrincipalID, offerID uuid.UUID) error {
	_, _, err := o.d.Agents.applyTx(ctx, tx, tenant, p, domain.AgentEvent{Kind: domain.EvOfferCancelled, Ref: offerID.String()}, ApplyOptions{})
	if isStaleAgentOutcome(err) {
		return nil
	}
	return err
}

// appendEntryEvents appends the queue_events rows of an entry transition,
// naming the queue, entry and call (design D7).
func (o *QueueOutcomes) appendEntryEvents(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, e ports.QueueEntry, who shareddomain.PrincipalID, effects []domain.EntryEffect, data ports.QueueEventData) error {
	return appendEntryEvents(ctx, o.d.Events, tx, tenant, e, who, effects, data)
}

func appendEntryEvents(ctx context.Context, events ports.QueueEventStore, tx pgx.Tx, tenant shareddomain.TenantID, e ports.QueueEntry, who shareddomain.PrincipalID, effects []domain.EntryEffect, data ports.QueueEventData) error {
	for _, eff := range effects {
		if eff.Event == "" {
			continue
		}
		if err := events.AppendEvent(ctx, tx, tenant, ports.QueueEvent{
			Kind: ports.QueueEventKind(eff.Event), QueueID: e.QueueID, EntryID: e.ID, CallID: e.CallID, PrincipalID: who, Data: data,
		}); err != nil {
			return err
		}
	}
	return nil
}

// isStaleAgentOutcome reports an agent event that no longer applies: the
// agent is not in the state, or not under the offer, the outcome names
// (a repeated delivery, or an offer already settled), or has no profile.
func isStaleAgentOutcome(err error) bool {
	return errors.Is(err, domain.ErrIllegalTransition) || errors.Is(err, ports.ErrNotFound)
}

// endReason maps telephony's Ended reason to the entry's end reason. A
// call ended some other way (an API hang-up) is recorded as the caller's
// end: nobody on the call transferred it and the agent did not hang up.
func endReason(reason string) string {
	switch reason {
	case telephonyports.QueueEndedAgentLeft:
		return domain.EndReasonAgent
	case domain.EndReasonTransferred:
		return domain.EndReasonTransferred
	}
	return domain.EndReasonCaller
}

// queueReservationKind is reserved_kind of a queue offer's reservations;
// reserved_ref is the offer id (task 3.4 convention).
const queueReservationKind = "queue"

// expireReservation releases an agent whose queue reservation under the
// offer ref passed its deadline (RESERVATION_EXPIRED, the agent sweeper,
// LLD-03 §3.3.1 item 9), and returns the offer's entry to waiting
// (RESERVATION_EXPIRED naming the offer, acd_wake) once no other agent of
// the offer is still reserved under it. Like every outcome it locks the
// entry before the agent, so it cannot deadlock against one. An agent
// that is no longer reserved under the offer, or whose deadline moved,
// is left alone.
func (o *QueueOutcomes) expireReservation(ctx context.Context, tenant shareddomain.TenantID, agent shareddomain.PrincipalID, ref string, now time.Time) error {
	offerID, err := uuid.Parse(ref)
	if err != nil {
		// Not an offer id: there is no entry to return.
		_, err := o.d.Agents.Apply(ctx, tenant, agent, domain.AgentEvent{Kind: domain.EvReservationExpired}, ApplyOptions{})
		return err
	}
	err = o.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		e, err := o.d.Entries.LockEntryByOffer(ctx, tx, tenant, offerID)
		moved := errors.Is(err, ports.ErrQueueEntryMoved)
		if err != nil && !moved {
			return err
		}
		rec, err := o.d.Agents.d.Agents.GetAgentForUpdate(ctx, tx, tenant, agent)
		if errors.Is(err, ports.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		a := rec.Agent
		if a.State != domain.AgentReserved || a.ReservedRef != ref || a.ReservedUntil.IsZero() || !now.After(a.ReservedUntil) {
			return nil
		}
		if _, _, err := o.d.Agents.applyTx(ctx, tx, tenant, agent, domain.AgentEvent{Kind: domain.EvReservationExpired}, ApplyOptions{}); err != nil {
			if isStaleAgentOutcome(err) {
				return nil
			}
			return err
		}
		if moved || e.Status != domain.EntryOffered {
			return nil
		}
		return o.returnExpired(ctx, tx, tenant, e, offerID, agent)
	})
	if err != nil {
		return fmt.Errorf("queue reservation expired %s: %w", offerID, err)
	}
	return nil
}

// returnExpired returns e, offered under offerID, to waiting after agent's
// reservation expired, unless another agent of the offer still rings.
func (o *QueueOutcomes) returnExpired(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, e ports.QueueEntry, offerID uuid.UUID, agent shareddomain.PrincipalID) error {
	ringing, err := o.stillRinging(ctx, tx, tenant, e, offerID, agent)
	if err != nil || ringing {
		return err
	}
	q, err := o.d.Queues.GetQueue(ctx, tx, tenant, e.QueueID)
	if err != nil {
		return err
	}
	_, effects, err := domain.NextEntryState(e.EntryView, domain.EntryEvent{Kind: domain.EvEntryReservationExpired, OfferID: offerID}, q.Config, o.d.Now())
	if err != nil {
		return err
	}
	back, err := o.d.Entries.ReturnEntry(ctx, tx, tenant, offerID)
	if err != nil {
		return err
	}
	if err := o.appendEntryEvents(ctx, tx, tenant, back, shareddomain.PrincipalID{}, effects, ports.QueueEventData{OfferID: offerID.String()}); err != nil {
		return err
	}
	return o.d.Waker.NotifyAcdWake(ctx, tx, tenant, []string{back.QueueID.String()})
}
