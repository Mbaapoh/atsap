package ports

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	shareddomain "atsap-api/internal/shared/domain"
)

// QueueEventKind is a queue_events.event (LLD-03 §3.3.5), the equivalent
// of Asterisk's queue_log verbs.
type QueueEventKind string

// The event kinds this change appends; the callback and monitor kinds the
// table also accepts belong to pbx-queue-callback and pbx-supervision.
const (
	EventEnterQueue         QueueEventKind = "ENTERQUEUE"
	EventOffer              QueueEventKind = "OFFER"
	EventRingNoAnswer       QueueEventKind = "RINGNOANSWER"
	EventConnect            QueueEventKind = "CONNECT"
	EventCompleteCaller     QueueEventKind = "COMPLETECALLER"
	EventCompleteAgent      QueueEventKind = "COMPLETEAGENT"
	EventTransfer           QueueEventKind = "TRANSFER"
	EventAbandon            QueueEventKind = "ABANDON"
	EventExitWithTimeout    QueueEventKind = "EXITWITHTIMEOUT"
	EventExitEmpty          QueueEventKind = "EXITEMPTY"
	EventJoinEmpty          QueueEventKind = "JOINEMPTY"
	EventFull               QueueEventKind = "FULL"
	EventAgentLogin         QueueEventKind = "AGENT_LOGIN"
	EventAgentLogout        QueueEventKind = "AGENT_LOGOUT"
	EventAgentPause         QueueEventKind = "AGENT_PAUSE"
	EventAgentReady         QueueEventKind = "AGENT_READY"
	EventAgentWrapUp        QueueEventKind = "AGENT_WRAPUP"
	EventReservationExpired QueueEventKind = "RESERVATION_EXPIRED"
)

// QueueEventData is the event's data document; zero fields are omitted.
type QueueEventData struct {
	WaitedMS   int64  `json:"waited_ms,omitempty"`
	TalkMS     int64  `json:"talk_ms,omitempty"`
	Position   int    `json:"position,omitempty"`
	ReasonCode string `json:"reason_code,omitempty"`
	Cause      string `json:"cause,omitempty"`
	OfferID    string `json:"offer_id,omitempty"`
}

// QueueEvent is one queue_events row. Zero ids are NULL; a zero
// OccurredAt is the transaction's time.
type QueueEvent struct {
	Kind        QueueEventKind
	OccurredAt  time.Time
	QueueID     uuid.UUID
	EntryID     uuid.UUID
	CallID      uuid.UUID
	PrincipalID shareddomain.PrincipalID
	Data        QueueEventData
}

// QueueEventFilter selects events by entry or by principal; zero fields
// do not filter.
type QueueEventFilter struct {
	EntryID     uuid.UUID
	PrincipalID shareddomain.PrincipalID
}

// QueueEventStore appends to the queue event log (design D7). The log is
// append-only: the application role may only read and insert.
type QueueEventStore interface {
	// AppendEvent inserts ev in the caller's tenant-scoped transaction, so
	// the event commits with the transition it records.
	AppendEvent(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ev QueueEvent) error
	// ListEvents returns the tenant's matching events, oldest first.
	ListEvents(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, f QueueEventFilter) ([]QueueEvent, error)
	// EnsureEventPartitions creates the monthly partitions from the month
	// of at to QueueEventMonthsAhead months after it (start-up and the
	// daily sweep). A month whose rows already sit in the DEFAULT
	// partition is skipped; it needs no tenant scope. Callers are
	// serialized by a transaction-scoped advisory lock, so concurrent
	// runs all succeed.
	EnsureEventPartitions(ctx context.Context, tx pgx.Tx, at time.Time) error
}

// QueueEventMonthsAhead is how many months past the current one have a
// queue_events partition (LLD-03 §3.3.5).
const QueueEventMonthsAhead = 2
