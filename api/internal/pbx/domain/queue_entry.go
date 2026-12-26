package domain

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	shareddomain "atsap-api/internal/shared/domain"
)

// EntryStatus is a queue entry's status (LLD-03 §3.3.1 item 4). The
// callback statuses come with pbx-queue-callback.
type EntryStatus string

// The entry statuses of this change.
const (
	EntryWaiting    EntryStatus = "waiting"
	EntryOffered    EntryStatus = "offered"
	EntryConnected  EntryStatus = "connected"
	EntryAbandoned  EntryStatus = "abandoned"
	EntryOverflowed EntryStatus = "overflowed"
	EntryCompleted  EntryStatus = "completed"
)

// Entry refusals. ErrEntryOfferMismatch (an event for an offer the entry
// no longer has) wraps ErrIllegalEntryTransition; Answered maps it to
// Reject.
var (
	ErrIllegalEntryTransition = errors.New("illegal queue entry transition")
	ErrEntryOfferMismatch     = fmt.Errorf("%w: the offer is no longer the entry's", ErrIllegalEntryTransition)
)

// EntryView is the part of a queue_entries row the planner and the
// machine read and write. LastOfferedTo is the agents of the latest offer
// (the retry rule in PlanDispatch).
type EntryView struct {
	ID               uuid.UUID
	Status           EntryStatus
	Priority         int
	EnteredAt        time.Time
	OfferID          uuid.UUID
	OfferedCount     int
	LastOfferAt      time.Time
	LastOfferedTo    []shareddomain.PrincipalID
	AgentPrincipalID shareddomain.PrincipalID
	ConnectedAt      time.Time
	EndedAt          time.Time
	EndReason        string
}

// EntryEventKind names an input to NextEntryState.
type EntryEventKind string

// The inputs NextEntryState accepts.
const (
	EvEntryJoin               EntryEventKind = "Join"
	EvEntryOffered            EntryEventKind = "Offered"
	EvEntryAnswered           EntryEventKind = "Answered"
	EvEntryMissed             EntryEventKind = "Missed"
	EvEntryRejected           EntryEventKind = "Rejected"
	EvEntryReservationExpired EntryEventKind = "ReservationExpired"
	EvEntryCallerLeft         EntryEventKind = "CallerLeft"
	EvEntryOverflow           EntryEventKind = "Overflow"
	EvEntryEnded              EntryEventKind = "Ended"
	// EvEntryConnectFailed: the engine could not bridge the caller to the
	// agent who answered (pbx-queues task 3.3 correction); the caller
	// waits again.
	EvEntryConnectFailed EntryEventKind = "ConnectFailed"
)

// End reasons (queue_entries.end_reason). Overflow takes max_wait,
// leave_empty, full or join_empty; Ended takes caller, agent, transferred
// or lost; CallerLeft takes "" (abandoned) or lost.
const (
	EndReasonAbandoned   = "abandoned"
	EndReasonLost        = "lost"
	EndReasonMaxWait     = "max_wait"
	EndReasonLeaveEmpty  = "leave_empty"
	EndReasonFull        = "full"
	EndReasonJoinEmpty   = "join_empty"
	EndReasonCaller      = "caller"
	EndReasonAgent       = "agent"
	EndReasonTransferred = "transferred"
)

// The queue_events rows entry transitions append (LLD-03 §3.3.5).
const (
	EntryEventEnterQueue         = "ENTERQUEUE"
	EntryEventOffer              = "OFFER"
	EntryEventConnect            = "CONNECT"
	EntryEventRingNoAnswer       = EffectRingNoAnswer
	EntryEventReservationExpired = EffectReservationExpired
	EntryEventAbandon            = "ABANDON"
	EntryEventExitWithTimeout    = "EXITWITHTIMEOUT"
	EntryEventExitEmpty          = "EXITEMPTY"
	EntryEventFull               = "FULL"
	EntryEventJoinEmpty          = "JOINEMPTY"
	EntryEventCompleteCaller     = "COMPLETECALLER"
	EntryEventCompleteAgent      = "COMPLETEAGENT"
	EntryEventTransfer           = "TRANSFER"
)

// Offer cancel reasons.
const (
	CancelCallerAbandoned = "caller_abandoned"
	CancelOverflowed      = "overflowed"
)

// EntryEvent is one input. Only the fields its Kind uses are read.
type EntryEvent struct {
	Kind     EntryEventKind
	Priority int                        // Join
	OfferID  uuid.UUID                  // Offered, Answered, Missed, Rejected, ReservationExpired, ConnectFailed
	Agents   []shareddomain.PrincipalID // Offered
	Agent    shareddomain.PrincipalID   // Answered, ConnectFailed
	Reason   string                     // Overflow, Ended, CallerLeft
}

// EntryEffect is one consequence for the caller to carry out: a
// queue_events row (Event), or an offer to cancel (CancelOffer with
// CancelReason).
type EntryEffect struct {
	Event        string
	CancelOffer  uuid.UUID
	CancelReason string
}

var (
	overflowEvents = map[string]string{
		EndReasonMaxWait: EntryEventExitWithTimeout, EndReasonLeaveEmpty: EntryEventExitEmpty,
		EndReasonFull: EntryEventFull, EndReasonJoinEmpty: EntryEventJoinEmpty,
	}
	endedEvents = map[string]string{
		EndReasonCaller: EntryEventCompleteCaller, EndReasonAgent: EntryEventCompleteAgent,
		EndReasonTransferred: EntryEventTransfer, EndReasonLost: EntryEventCompleteCaller,
	}
)

// NextEntryState applies ev to cur at now: every row of LLD-03 §3.3.1
// item 4 except the callback rows. The join rules (§3.3.2) are checked
// before Join; the one guard here is that max wait never ends an entry
// whose offer is still ringing. On refusal cur comes back unchanged with
// no effects. q is for the rows that grow queue-dependent guards.
func NextEntryState(cur EntryView, ev EntryEvent, _ QueueConfig, now time.Time) (EntryView, []EntryEffect, error) {
	next := cur
	next.LastOfferedTo = slices.Clone(cur.LastOfferedTo)
	var effects []EntryEffect
	switch {
	case ev.Kind == EvEntryJoin && cur.Status == "":
		next.Status, next.Priority, next.EnteredAt = EntryWaiting, ev.Priority, now
		effects = []EntryEffect{{Event: EntryEventEnterQueue}}
	case ev.Kind == EvEntryOffered && cur.Status == EntryWaiting && ev.OfferID != uuid.Nil && len(ev.Agents) > 0:
		next.Status, next.OfferID, next.LastOfferAt = EntryOffered, ev.OfferID, now
		next.OfferedCount++
		next.LastOfferedTo = slices.Clone(ev.Agents)
		effects = []EntryEffect{{Event: EntryEventOffer}}
	case ev.Kind == EvEntryAnswered || ev.Kind == EvEntryMissed || ev.Kind == EvEntryRejected || ev.Kind == EvEntryReservationExpired:
		return offerOutcome(cur, next, ev, now)
	case ev.Kind == EvEntryCallerLeft && (cur.Status == EntryWaiting || cur.Status == EntryOffered) &&
		(ev.Reason == "" || ev.Reason == EndReasonLost):
		effects = leave(&next, EntryAbandoned, orDefault(ev.Reason, EndReasonAbandoned), EntryEventAbandon, CancelCallerAbandoned, now)
	case ev.Kind == EvEntryOverflow && overflowEvents[ev.Reason] != "" &&
		(cur.Status == EntryWaiting || (cur.Status == EntryOffered && ev.Reason != EndReasonMaxWait)):
		effects = leave(&next, EntryOverflowed, ev.Reason, overflowEvents[ev.Reason], CancelOverflowed, now)
	case ev.Kind == EvEntryConnectFailed && cur.Status == EntryConnected && ev.OfferID == cur.OfferID &&
		ev.OfferID != uuid.Nil && ev.Agent == cur.AgentPrincipalID:
		next.Status, next.OfferID, next.AgentPrincipalID, next.ConnectedAt = EntryWaiting, uuid.Nil, shareddomain.PrincipalID{}, time.Time{}
		effects = []EntryEffect{{Event: EntryEventRingNoAnswer}}
	case ev.Kind == EvEntryEnded && cur.Status == EntryConnected && endedEvents[ev.Reason] != "":
		next.Status, next.EndedAt, next.EndReason = EntryCompleted, now, ev.Reason
		effects = []EntryEffect{{Event: endedEvents[ev.Reason]}}
	default:
		return cur, nil, illegalEntry(cur, ev)
	}
	return next, effects, nil
}

// offerOutcome is the offered rows: the first answer connects, a miss,
// rejection or expired reservation puts the caller back to waiting.
func offerOutcome(cur, next EntryView, ev EntryEvent, now time.Time) (EntryView, []EntryEffect, error) {
	if cur.Status != EntryOffered || ev.OfferID != cur.OfferID {
		if isTerminal(cur.Status) {
			return cur, nil, illegalEntry(cur, ev)
		}
		return cur, nil, fmt.Errorf("%w: %s for offer %s", ErrEntryOfferMismatch, ev.Kind, ev.OfferID)
	}
	if ev.Kind == EvEntryAnswered {
		if ev.Agent.IsZero() {
			return cur, nil, illegalEntry(cur, ev)
		}
		next.Status, next.AgentPrincipalID, next.ConnectedAt = EntryConnected, ev.Agent, now
		return next, []EntryEffect{{Event: EntryEventConnect}}, nil
	}
	next.Status, next.OfferID = EntryWaiting, uuid.Nil
	event := EntryEventRingNoAnswer
	if ev.Kind == EvEntryReservationExpired {
		event = EntryEventReservationExpired
	}
	return next, []EntryEffect{{Event: event}}, nil
}

// leave ends a waiting or offered entry, cancelling a ringing offer.
func leave(next *EntryView, to EntryStatus, reason, event, cancel string, now time.Time) []EntryEffect {
	effects := []EntryEffect{{Event: event}}
	if next.Status == EntryOffered {
		effects = append(effects, EntryEffect{CancelOffer: next.OfferID, CancelReason: cancel})
	}
	next.Status, next.EndedAt, next.EndReason, next.OfferID = to, now, reason, uuid.Nil
	return effects
}

func orDefault(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func isTerminal(s EntryStatus) bool {
	return s == EntryAbandoned || s == EntryOverflowed || s == EntryCompleted
}

func illegalEntry(cur EntryView, ev EntryEvent) error {
	from := cur.Status
	if from == "" {
		from = "new"
	}
	return fmt.Errorf("%w: %s on %s", ErrIllegalEntryTransition, ev.Kind, from)
}
