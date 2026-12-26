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
)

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
	// GetEntry reads one entry: ErrNotFound when the tenant has none.
	GetEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, entryID uuid.UUID) (QueueEntry, error)
	// OpenEntries lists the queue's non-terminal entries by priority, then
	// age (the dispatch order).
	OpenEntries(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID) ([]QueueEntry, error)
}
