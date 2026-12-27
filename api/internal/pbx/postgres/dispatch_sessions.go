package postgres

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// Keepalives of a dispatcher's dedicated connections (LLD-03 §3.3.1 item
// 5): idle 10 s, interval 5 s, count 3, on both ends, so a dead holder's
// lock is released within about 25 s and a dead server is noticed as
// soon.
const (
	keepaliveIdle     = 10 * time.Second
	keepaliveInterval = 5 * time.Second
	keepaliveCount    = 3
	dialTimeout       = 5 * time.Second
)

// acdWakeChannel is the LISTEN channel of the dispatchers (design D2).
const acdWakeChannel = "acd_wake"

// DispatchSessions opens the dispatcher's dedicated connections, outside
// the pool, with the pool's settings: one per held queue lock and one for
// LISTEN acd_wake (design D5, Risks). It also lists the queues to try.
type DispatchSessions struct{ pool *corepostgres.Pool }

var (
	_ ports.DispatchLocker          = (*DispatchSessions)(nil)
	_ ports.AcdWakeListener         = (*DispatchSessions)(nil)
	_ ports.QueueDispatchCandidates = (*DispatchSessions)(nil)
)

// NewDispatchSessions returns the dispatcher's connection source.
func NewDispatchSessions(pool *corepostgres.Pool) *DispatchSessions {
	return &DispatchSessions{pool: pool}
}

// connect opens one dedicated connection with TCP keepalives on the
// client and asks the server for the same on its end.
func (s *DispatchSessions) connect(ctx context.Context) (*pgx.Conn, error) {
	cfg := s.pool.Unwrap().Config().ConnConfig.Copy()
	dialer := &net.Dialer{Timeout: dialTimeout, KeepAliveConfig: net.KeepAliveConfig{
		Enable: true, Idle: keepaliveIdle, Interval: keepaliveInterval, Count: keepaliveCount,
	}}
	cfg.DialFunc = dialer.DialContext
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = map[string]string{}
	}
	cfg.RuntimeParams["tcp_keepalives_idle"] = fmt.Sprint(int(keepaliveIdle.Seconds()))
	cfg.RuntimeParams["tcp_keepalives_interval"] = fmt.Sprint(int(keepaliveInterval.Seconds()))
	cfg.RuntimeParams["tcp_keepalives_count"] = fmt.Sprint(keepaliveCount)
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open dispatcher connection: %w", err)
	}
	return conn, nil
}

// DispatchCandidates lists every enabled queue through
// queue_dispatch_candidates (migration 0034; D-101), in its own
// transaction with no tenant set.
func (s *DispatchSessions) DispatchCandidates(ctx context.Context) ([]ports.DispatchQueue, error) {
	var out []ports.DispatchQueue
	err := pgx.BeginFunc(ctx, s.pool.Unwrap(), func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id::text, queue_id FROM queue_dispatch_candidates()`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				tenant string
				q      ports.DispatchQueue
			)
			if err := rows.Scan(&tenant, &q.QueueID); err != nil {
				return err
			}
			if q.TenantID, err = shareddomain.ParseTenantID(tenant); err != nil {
				return err
			}
			out = append(out, q)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("queue dispatch candidates: %w", err)
	}
	return out, nil
}

// TryLockQueue opens a dedicated connection and tries the queue's session
// advisory lock, pg_try_advisory_lock(hashtextextended('acd:'||tenant||
// ':'||queue, 0)). Without the lock the connection is closed at once.
func (s *DispatchSessions) TryLockQueue(ctx context.Context, q ports.DispatchQueue) (ports.DispatchSession, bool, error) {
	conn, err := s.connect(ctx)
	if err != nil {
		return nil, false, err
	}
	var ok bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, lockKey(q)).Scan(&ok); err != nil {
		_ = conn.Close(context.WithoutCancel(ctx))
		return nil, false, fmt.Errorf("try queue dispatcher lock: %w", err)
	}
	if !ok {
		_ = conn.Close(context.WithoutCancel(ctx))
		return nil, false, nil
	}
	return &dispatchSession{conn: conn, q: q}, true, nil
}

func lockKey(q ports.DispatchQueue) string {
	return "acd:" + q.TenantID.String() + ":" + q.QueueID.String()
}

// dispatchSession is one held queue lock on its connection.
type dispatchSession struct {
	conn *pgx.Conn
	q    ports.DispatchQueue
}

// InTenant runs fn in a transaction on the lock's connection with the
// queue's tenant set for RLS (SET LOCAL's parameterized form).
func (s *dispatchSession) InTenant(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", s.q.TenantID.String()); err != nil {
			return fmt.Errorf("set tenant context: %w", err)
		}
		return fn(ctx, tx)
	})
}

func (s *dispatchSession) Ping(ctx context.Context) error { return s.conn.Ping(ctx) }

// Close releases the lock (closing the connection would too) and closes
// the connection; a dead connection has released it already.
func (s *dispatchSession) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if !s.conn.IsClosed() {
		_, _ = s.conn.Exec(ctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, lockKey(s.q))
	}
	_ = s.conn.Close(ctx)
}

// ListenAcdWake opens a dedicated connection and LISTENs on acd_wake.
func (s *DispatchSessions) ListenAcdWake(ctx context.Context) (ports.AcdWakes, error) {
	conn, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, "LISTEN "+acdWakeChannel); err != nil {
		_ = conn.Close(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("listen acd_wake: %w", err)
	}
	return &acdWakes{conn: conn}, nil
}

type acdWakes struct{ conn *pgx.Conn }

// Next waits for the next well-formed notification; a payload that is not
// tenant:queue is skipped. A cancelled ctx leaves the connection usable.
func (w *acdWakes) Next(ctx context.Context) (ports.AcdWake, error) {
	for {
		n, err := w.conn.WaitForNotification(ctx)
		if err != nil {
			return ports.AcdWake{}, err
		}
		if wake, ok := parseAcdWake(n.Payload); ok {
			return wake, nil
		}
	}
}

func (w *acdWakes) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = w.conn.Close(ctx)
}

// parseAcdWake reads tenant:queue, where queue is a UUID or "*".
func parseAcdWake(payload string) (ports.AcdWake, bool) {
	tenant, queue, ok := strings.Cut(payload, ":")
	if !ok {
		return ports.AcdWake{}, false
	}
	id, err := shareddomain.ParseTenantID(tenant)
	if err != nil {
		return ports.AcdWake{}, false
	}
	if queue != "*" {
		if _, err := uuid.Parse(queue); err != nil {
			return ports.AcdWake{}, false
		}
	}
	return ports.AcdWake{TenantID: id, Queue: queue}, true
}
