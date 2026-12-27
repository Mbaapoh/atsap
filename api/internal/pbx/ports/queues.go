package ports

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	shareddomain "atsap-api/internal/shared/domain"
)

// Queue refusals (pbx-queues design D3, D9; the 2.0c contract). The texts
// are the console's; the RPC layer maps each to its Connect code.
var (
	// ErrQueueStale is an update whose etag is no longer the queue's.
	ErrQueueStale = errors.New("Someone else changed this queue; reload") //nolint:staticcheck // user-facing refusal text
	// ErrQueueLimit is a tenant at MaxQueuesPerTenant.
	ErrQueueLimit = errors.New("A tenant can have 200 queues") //nolint:staticcheck // user-facing refusal text
	// ErrQueueMemberLimit is a queue at MaxMembersPerQueue.
	ErrQueueMemberLimit = errors.New("A queue can have 500 members") //nolint:staticcheck // user-facing refusal text
	// ErrQueueInUse is a delete refused while the queue is used, reported
	// as a *QueueInUseError.
	ErrQueueInUse = errors.New("queue is in use")
	// ErrQueueNameTaken and ErrQueueNumberTaken are a name or number
	// another queue of the tenant has, reported as a *QueueTakenError.
	ErrQueueNameTaken   = errors.New("queue name is taken")
	ErrQueueNumberTaken = errors.New("queue number is taken")
	// ErrQueueMemberExists is a principal already in the queue, and
	// ErrQueuePositionTaken a position another member holds.
	ErrQueueMemberExists  = errors.New("already a member of this queue")
	ErrQueuePositionTaken = errors.New("queue position is taken")
	// ErrQueueMemberNoExtension is a member who owns no extension.
	ErrQueueMemberNoExtension = errors.New("member owns no extension")
	// ErrQueueNotFound, ErrQueueUserNotFound and ErrQueueMemberNotFound
	// are the three not-found cases the member RPCs tell apart. Each wraps
	// ErrNotFound: another tenant's object reads the same (INV-10).
	ErrQueueNotFound       = fmt.Errorf("queue: %w", ErrNotFound)
	ErrQueueUserNotFound   = fmt.Errorf("queue member principal: %w", ErrNotFound)
	ErrQueueMemberNotFound = fmt.Errorf("queue member: %w", ErrNotFound)
)

// QueueTakenError names the name or number another queue already holds.
// Err is ErrQueueNameTaken or ErrQueueNumberTaken.
type QueueTakenError struct {
	Err   error
	Value string
}

func (e *QueueTakenError) Error() string { return fmt.Sprintf("%v: %s", e.Err, e.Value) }
func (e *QueueTakenError) Unwrap() error { return e.Err }

// QueueMemberError is a member refusal naming the person. Err is
// ErrQueueMemberNoExtension or ErrQueueMemberExists.
type QueueMemberError struct {
	Err  error
	Name string
}

func (e *QueueMemberError) Error() string { return fmt.Sprintf("%s: %v", e.Name, e.Err) }
func (e *QueueMemberError) Unwrap() error { return e.Err }

// QueuePositionTakenError names the position another member holds.
type QueuePositionTakenError struct{ Position int }

func (e *QueuePositionTakenError) Error() string {
	return fmt.Sprintf("%v: %d", ErrQueuePositionTaken, e.Position)
}
func (e *QueuePositionTakenError) Unwrap() error { return ErrQueuePositionTaken }

// QueueDestinationError refuses a queue destination that names something
// missing, disabled or refused by the outbound policy. Slot is the console
// label of the destination; Err the cause (a domain.ErrGraph* error).
type QueueDestinationError struct {
	Field string
	Slot  string
	Err   error
}

func (e *QueueDestinationError) Error() string { return fmt.Sprintf("%s: %v", e.Slot, e.Err) }
func (e *QueueDestinationError) Unwrap() error { return e.Err }

// QueueInUseError refuses a queue delete (design D3, 2.0c QueueInUse):
// the active flows that enter it, the callers waiting in it, and the
// tenant's other queues whose destinations name it; each list sorted.
type QueueInUseError struct {
	Flows   []string
	Waiting int
	Queues  []string
}

func (e *QueueInUseError) Error() string {
	return fmt.Sprintf("%v: flows [%s], %d waiting, queues [%s]", ErrQueueInUse,
		strings.Join(e.Flows, ", "), e.Waiting, strings.Join(e.Queues, ", "))
}
func (e *QueueInUseError) Unwrap() error { return ErrQueueInUse }

// QueueRecord is one stored queue. Version is the optimistic version the
// etag carries; MemberCount is filled by reads.
type QueueRecord struct {
	ID          uuid.UUID
	Config      domain.QueueConfig
	Version     int64
	MemberCount int
}

// QueueMemberRecord is one queue_members row.
type QueueMemberRecord struct {
	PrincipalID shareddomain.PrincipalID
	Position    int
	Penalty     int
	Enabled     bool
}

// QueueStore persists queues and their members under RLS on the caller's
// tenant-scoped transaction. A queue or member the tenant cannot see is
// ErrNotFound (INV-10).
type QueueStore interface {
	// CreateQueue inserts q at version 1: a *QueueTakenError when the name
	// or number is the tenant's already.
	CreateQueue(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, q QueueRecord) error
	GetQueue(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (QueueRecord, error)
	// GetQueueForUpdate reads like GetQueue and locks the row (updates and
	// the delete guard).
	GetQueueForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (QueueRecord, error)
	// GetQueueForKeyShare reads like GetQueue and holds a key-share lock,
	// so a concurrent delete waits for the referring write to commit.
	GetQueueForKeyShare(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (QueueRecord, error)
	// LockQueueCount holds a transaction-scoped advisory lock on the
	// tenant's queue count until tx ends. CreateQueue takes it before
	// counting against MaxQueuesPerTenant, so two concurrent creates cannot
	// both pass the count.
	LockQueueCount(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) error
	// ListQueues returns the tenant's queues ordered by name.
	ListQueues(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) ([]QueueRecord, error)
	// UpdateQueue replaces the settings when the row is still at expected
	// and returns the new version: ErrQueueStale when it moved,
	// ErrNotFound when it is gone, a *QueueTakenError on a name or number.
	UpdateQueue(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID, cfg domain.QueueConfig, expected int64) (int64, error)
	// DeleteQueue removes the queue and, by cascade, its members.
	DeleteQueue(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) error

	// AddMember inserts a member: ErrQueueMemberExists when the principal is
	// in the queue, a *QueuePositionTakenError when the position is held,
	// ErrNotFound when the queue or the agent profile is not the tenant's.
	AddMember(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID, m QueueMemberRecord) error
	// UpdateMember replaces position, penalty and enabled: ErrNotFound, or
	// a *QueuePositionTakenError.
	UpdateMember(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID, m QueueMemberRecord) error
	RemoveMember(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID, principal shareddomain.PrincipalID) error
	GetMember(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID, principal shareddomain.PrincipalID) (QueueMemberRecord, error)
	// ListMembers returns the queue's members ordered by position.
	ListMembers(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID) ([]QueueMemberRecord, error)
	// WaitingCallers counts the queue's non-terminal entries.
	WaitingCallers(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID) (int, error)

	AgentMemberships
	QueueLiveReader
}

// MaxQueueLiveIDs bounds GetQueueLive's queue_ids (the queue cap).
const MaxQueueLiveIDs = domain.MaxQueuesPerTenant

// QueueLiveMember is one membership with its agent row, for a status
// snapshot.
type QueueLiveMember struct {
	QueueID uuid.UUID
	domain.MemberSnapshot
}

// QueueLiveReader reads what GetQueueLive builds its snapshots from
// (pbx-queues design D8), under RLS on the caller's tenant-scoped
// transaction.
type QueueLiveReader interface {
	// LiveClock is the database clock: the snapshots' generated_at and the
	// instant their waits run to, on the clock entered_at was set by.
	LiveClock(ctx context.Context, tx pgx.Tx) (time.Time, error)
	// HoldingEntries lists the waiting and offered entries of the queues in
	// dispatch order (priority, then age, then id).
	HoldingEntries(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueIDs []uuid.UUID) ([]QueueEntry, error)
	// LiveMembers lists the queues' members, enabled or not, with their
	// agent rows (Position, Enabled, Agent, StateSince), by queue and
	// position. A member with no agent profile is left out.
	LiveMembers(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueIDs []uuid.UUID) ([]QueueLiveMember, error)
}

// CreateQueueCommand creates a queue from complete settings.
type CreateQueueCommand struct {
	TenantID shareddomain.TenantID
	Config   domain.QueueConfig
}

// UpdateQueueCommand replaces a queue's settings when ETag is current.
type UpdateQueueCommand struct {
	TenantID shareddomain.TenantID
	QueueID  uuid.UUID
	Config   domain.QueueConfig
	ETag     string
}

// QueueView is a queue as a caller reads it.
type QueueView struct {
	ID          uuid.UUID
	Config      domain.QueueConfig
	MemberCount int
	ETag        string
}

// QueueMemberView is a member with the name the console shows.
type QueueMemberView struct {
	QueueMemberRecord
	DisplayName string
}

// QueueMemberCommand adds or changes a member.
type QueueMemberCommand struct {
	TenantID    shareddomain.TenantID
	QueueID     uuid.UUID
	PrincipalID shareddomain.PrincipalID
	Position    int
	Penalty     int
	Enabled     bool
}

// QueueService is the queue RPCs' application surface (design D3, D9).
// Every method authorizes the caller in ctx.
type QueueService interface {
	CreateQueue(ctx context.Context, cmd CreateQueueCommand) (QueueView, error)
	UpdateQueue(ctx context.Context, cmd UpdateQueueCommand) (QueueView, error)
	GetQueue(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) (QueueView, []QueueMemberView, error)
	ListQueues(ctx context.Context, tenantID shareddomain.TenantID) ([]QueueView, error)
	DeleteQueue(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) error
	AddQueueMember(ctx context.Context, cmd QueueMemberCommand) (QueueMemberView, error)
	UpdateQueueMember(ctx context.Context, cmd QueueMemberCommand) (QueueMemberView, error)
	RemoveQueueMember(ctx context.Context, tenantID shareddomain.TenantID, queueID uuid.UUID, principal shareddomain.PrincipalID) error
	// GetQueueLive builds a status snapshot of each queue in ids (design
	// D8), ordered by name; empty ids means every queue of the tenant. Any
	// id the tenant has no queue for is ErrQueueNotFound for the whole
	// call. Needs pbx.queue.read (or pbx.queue.write).
	GetQueueLive(ctx context.Context, tenantID shareddomain.TenantID, ids []uuid.UUID) ([]domain.QueueSnapshot, error)
}
