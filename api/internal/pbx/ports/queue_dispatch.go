package ports

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	shareddomain "atsap-api/internal/shared/domain"
)

// DispatchQueue names one tenant queue a dispatcher may hold (LLD-03
// §3.3.1 item 5, design D5).
type DispatchQueue struct {
	TenantID shareddomain.TenantID
	QueueID  uuid.UUID
}

// Key is the queue's acd_wake payload, tenant:queue.
func (q DispatchQueue) Key() string { return q.TenantID.String() + ":" + q.QueueID.String() }

// QueueDispatchCandidates lists every enabled queue of every tenant, the
// queues the dispatcher manager tries to hold. It is a flag-gated
// cross-tenant read (D-101): ids only.
type QueueDispatchCandidates interface {
	DispatchCandidates(ctx context.Context) ([]DispatchQueue, error)
}

// DispatchLocker takes a queue's dispatcher lock: a session advisory lock
// on a dedicated connection (LLD-03 §3.3.1 item 5). ok is false when
// another session holds it.
type DispatchLocker interface {
	TryLockQueue(ctx context.Context, q DispatchQueue) (s DispatchSession, ok bool, err error)
}

// DispatchSession is a held queue lock and the dedicated connection that
// holds it. Every dispatch write runs on it, so a dispatcher whose
// connection is gone cannot write (natural fencing). A session is used by
// one goroutine at a time.
type DispatchSession interface {
	// InTenant runs fn in one transaction on the session's connection with
	// the queue's tenant set for RLS, committing when fn returns nil.
	InTenant(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error
	// Ping reports whether the connection, and so the lock, is still held.
	Ping(ctx context.Context) error
	// Close releases the lock and closes the connection.
	Close()
}

// AcdWake is one acd_wake notification: Queue is a queue id, or "*" for
// every queue of the tenant.
type AcdWake struct {
	TenantID shareddomain.TenantID
	Queue    string
}

// AcdWakeListener listens on acd_wake on a dedicated connection (LLD-03
// §3.3.1 item 6). ListenAcdWake returns once LISTEN is in effect.
type AcdWakeListener interface {
	ListenAcdWake(ctx context.Context) (AcdWakes, error)
}

// AcdWakes is a LISTEN acd_wake session. Next blocks until a notification
// arrives, ctx ends (the session stays usable) or the connection fails.
type AcdWakes interface {
	Next(ctx context.Context) (AcdWake, error)
	Close()
}

// DispatchStore is what a dispatch plan reads and writes beyond entries
// and agents, in the dispatcher's tenant-scoped transaction.
type DispatchStore interface {
	// DispatchMembers returns the queue's members with their agent rows
	// (members with no agent profile are left out), and whether each is a
	// member of an enabled queue of higher weight than weight that has a
	// waiting caller. Registered and InCall are left for the caller.
	DispatchMembers(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID, weight int) ([]domain.MemberSnapshot, error)
	// RoundRobinCursor reads the queue's rr_last_position.
	RoundRobinCursor(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID) (int, error)
	// SetRoundRobinCursor stores the position of the member last offered.
	SetRoundRobinCursor(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID, position int) error
}
