package ports

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	shareddomain "atsap-api/internal/shared/domain"
)

// MaxRoutingHops is the design D5 loop guard: a join whose call has
// already been routed through this many queues is refused (queue_loop),
// so a stored entry carries at most MaxRoutingHops-1.
const MaxRoutingHops = 5

var (
	// ErrQueueEntryLive is a join for a call that already has a live entry
	// (the queue_entries_live_call index); the caller treats it as overflow.
	ErrQueueEntryLive = errors.New("the call already has a live queue entry")
	// ErrQueueEntryMoved is a conditional entry change that matched nothing:
	// the entry is not in a state the change applies to, or the offer is no
	// longer its offer.
	ErrQueueEntryMoved = errors.New("queue entry is no longer in that state")
	// ErrQueueDisabled is a join to a queue that is switched off; the flow
	// resolver treats it as a failed route (RouteFailed).
	ErrQueueDisabled = errors.New("queue is disabled")
)

// RefusedQueueLoop is the hang-up reason of a join refused by the loop
// guard (design D5).
const RefusedQueueLoop = "queue_loop"

// RefusedQueueFull is the busy refusal of a join to a full queue with no
// full destination (LLD-03 §3.3.2 row 2, design D6).
const RefusedQueueFull = "queue_full"

// The expected-wait samples (LLD-03 §3.3.1 EWT, design D6): the last
// AHTSampleLimit completed entries that ended within AHTSampleWindow.
const (
	AHTSampleLimit  = 20
	AHTSampleWindow = 60 * time.Minute
)

// DefaultMOHClass is the music-on-hold class every queue uses until
// pbx-moh-classes adds a per-queue one (design D3).
const DefaultMOHClass = "default"

// QueueJoinCommand joins a call to a queue (QueueService.Join, design D5).
// RoutingHops is how many queues the call passed through before this one
// (0 from a flow).
type QueueJoinCommand struct {
	TenantID      shareddomain.TenantID
	CallID        shareddomain.CallID
	Queue         domain.QueueRef
	CallerNumber  string
	DialledNumber string
	RoutingHops   int
}

// QueueJoined is a caller waiting in a new entry: what telephony's Hold
// needs.
type QueueJoined struct {
	EntryID    uuid.UUID
	JoinPrompt string
	MOHClass   string
}

// QueueJoinResult is exactly one of: Joined (the caller waits), Next (the
// join is sent to a destination instead, resolved like any flow goto) or
// Refused (the call ends with that reason; Busy refuses busy, SIP 486
// before answer).
type QueueJoinResult struct {
	Joined  *QueueJoined
	Next    *domain.FlowDestination
	Refused string
	Busy    bool
}

// QueueEntry is one queue_entries row: the domain's view (status, offer,
// LastOfferedTo for the retry rule, agent, end) plus what only the store
// and telephony need. Zero times and ids mean NULL.
type QueueEntry struct {
	domain.EntryView
	QueueID       uuid.UUID
	CallID        uuid.UUID
	CallerNumber  string
	DialledNumber string
	// RoutingHops counts the queues the call passed through before this
	// entry (design D4 item 2, D5).
	RoutingHops     int
	Overflow        *domain.FlowDestination
	LastAnnouncedAt time.Time
	LastPeriodicAt  time.Time
	Version         int64
}

// QueueEntryClose ends an entry. Status is domain.EntryAbandoned or
// domain.EntryOverflowed (from waiting or offered) or
// domain.EntryCompleted (from connected); EndReason is one of the domain's
// EndReason* values; Overflow names where an overflowed caller went.
type QueueEntryClose struct {
	Status    domain.EntryStatus
	EndReason string
	Overflow  *domain.FlowDestination
}

// QueueEntryStore persists queue entries (design D5) under RLS on the
// caller's tenant-scoped transaction. Every change is conditional on the
// entry's current state, so two writers cannot both move it.
type QueueEntryStore interface {
	// JoinEntry inserts e as waiting and returns the stored row:
	// ErrQueueEntryLive when the call has a live entry, ErrQueueNotFound
	// when the queue is not the tenant's.
	JoinEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, e QueueEntry) (QueueEntry, error)
	// ClaimEntry moves a waiting entry to offered under offerID to agents,
	// counting the offer and recording agents as LastOfferedTo:
	// ErrQueueEntryMoved when it is not waiting.
	ClaimEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, entryID, offerID uuid.UUID, agents []shareddomain.PrincipalID) (QueueEntry, error)
	// ConnectEntry moves the entry offered under offerID to connected with
	// agent: ErrQueueEntryMoved when no entry is offered under it.
	ConnectEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, offerID uuid.UUID, agent shareddomain.PrincipalID) (QueueEntry, error)
	// ReturnEntry moves the entry offered under offerID back to waiting
	// (missed, rejected or expired), keeping LastOfferedTo:
	// ErrQueueEntryMoved otherwise.
	ReturnEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, offerID uuid.UUID) (QueueEntry, error)
	// CloseEntry ends the entry as c says: ErrQueueEntryMoved when its
	// current state cannot end that way.
	CloseEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, entryID uuid.UUID, c QueueEntryClose) (QueueEntry, error)
	// UnconnectEntry returns the entry connected under offerID to agent to
	// waiting, clearing the offer and the agent (a connect the engine could
	// not complete): ErrQueueEntryMoved otherwise.
	UnconnectEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, offerID uuid.UUID, agent shareddomain.PrincipalID) (QueueEntry, error)
	// LockEntry reads one entry and locks it until tx ends, so the
	// outcomes of one entry apply one at a time: ErrNotFound when the
	// tenant has none.
	LockEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, entryID uuid.UUID) (QueueEntry, error)
	// LockEntryByOffer locks the entry whose offer is offerID and is still
	// ringing or connected: ErrQueueEntryMoved when none is.
	LockEntryByOffer(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, offerID uuid.UUID) (QueueEntry, error)
	// GetEntry reads one entry: ErrNotFound when the tenant has none.
	GetEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, entryID uuid.UUID) (QueueEntry, error)
	// OpenEntries lists the queue's non-terminal entries by priority, then
	// age (the dispatch order).
	OpenEntries(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID) ([]QueueEntry, error)
	// LockJoins serialises the joins of one queue until tx ends, so the
	// full rule's count cannot be raced by a concurrent join. Only joins
	// take it.
	LockJoins(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID) error
	// CountHolding counts the queue's callers still holding: waiting or
	// ringing (the full rule, LLD-03 §3.3.2 row 2).
	CountHolding(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID) (int, error)
	// MarkAnnounced records that a waiting entry's announcement of kind
	// started at at (last_announced_at or last_periodic_at):
	// ErrQueueEntryMoved when it is no longer waiting.
	MarkAnnounced(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, entryID uuid.UUID, kind domain.AnnouncementKind, at time.Time) error
	// RecentTalkTimes returns the talk times (connected to ended) of the
	// queue's last limit completed entries that ended after since, newest
	// first.
	RecentTalkTimes(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID, since time.Time, limit int) ([]time.Duration, error)
}

// QueueEntryLocator finds the tenant of an entry, or of an offer still
// ringing or connected, for the QueueOutcome calls, which name no tenant
// (LLD-01 §23.1). It is the flag-gated cross-tenant read of migration
// 0034 (D-101): ids in, a tenant id out, nothing else.
type QueueEntryLocator interface {
	EntryTenant(ctx context.Context, entryID uuid.UUID) (shareddomain.TenantID, bool, error)
	OfferTenant(ctx context.Context, offerID uuid.UUID) (shareddomain.TenantID, bool, error)
}

// OutboxWriter appends one fact to the shared transactional outbox in the
// caller's tenant-scoped transaction, so it commits with the change it
// reports (design D5). payload is marshalled to JSON.
type OutboxWriter interface {
	AppendOutbox(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, eventType, aggregateID string, payload any) error
}
