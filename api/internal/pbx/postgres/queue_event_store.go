package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// QueueEventStore appends to and reads the queue event log (pbx-queues
// design D7). The table is append-only for the app role (migration 0035).
type QueueEventStore struct{}

// NewQueueEventStore returns the store.
func NewQueueEventStore() *QueueEventStore { return &QueueEventStore{} }

var _ ports.QueueEventStore = (*QueueEventStore)(nil)

func nullableUUID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

// AppendEvent inserts one event in the caller's transaction.
func (s *QueueEventStore) AppendEvent(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ev ports.QueueEvent) error {
	data, err := json.Marshal(ev.Data)
	if err != nil {
		return fmt.Errorf("encode queue event data: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO queue_events
			(tenant_id, occurred_at, queue_id, entry_id, call_id, principal_id, event, data)
		VALUES ($1, COALESCE($2, NOW()), $3, $4, $5, $6, $7, $8)`,
		tenantID.String(), nullableTime(ev.OccurredAt), nullableUUID(ev.QueueID), nullableUUID(ev.EntryID),
		nullableUUID(ev.CallID), nullableUUID(uuid.UUID(ev.PrincipalID)), string(ev.Kind), data); err != nil {
		return fmt.Errorf("append queue event: %w", err)
	}
	return nil
}

// ListEvents returns the tenant's matching events, oldest first.
func (s *QueueEventStore) ListEvents(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, f ports.QueueEventFilter) ([]ports.QueueEvent, error) {
	rows, err := tx.Query(ctx, `SELECT occurred_at, queue_id, entry_id, call_id, principal_id, event, data
		FROM queue_events
		WHERE tenant_id = $1 AND ($2::uuid IS NULL OR entry_id = $2) AND ($3::uuid IS NULL OR principal_id = $3)
		ORDER BY occurred_at, id`,
		tenantID.String(), nullableUUID(f.EntryID), nullableUUID(uuid.UUID(f.PrincipalID)))
	if err != nil {
		return nil, fmt.Errorf("list queue events: %w", err)
	}
	defer rows.Close()
	var out []ports.QueueEvent
	for rows.Next() {
		var (
			ev                            ports.QueueEvent
			queue, entry, call, principal *uuid.UUID
			kind                          string
			data                          []byte
		)
		if err := rows.Scan(&ev.OccurredAt, &queue, &entry, &call, &principal, &kind, &data); err != nil {
			return nil, fmt.Errorf("scan queue event: %w", err)
		}
		if err := json.Unmarshal(data, &ev.Data); err != nil {
			return nil, fmt.Errorf("decode queue event data: %w", err)
		}
		ev.OccurredAt = ev.OccurredAt.UTC()
		ev.Kind = ports.QueueEventKind(kind)
		ev.QueueID, ev.EntryID, ev.CallID = uuidOrNil(queue), uuidOrNil(entry), uuidOrNil(call)
		ev.PrincipalID = shareddomain.PrincipalID(uuidOrNil(principal))
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list queue events: %w", err)
	}
	return out, nil
}

// EnsureEventPartitions creates the DEFAULT partition and the monthly
// partitions from at's UTC month to QueueEventMonthsAhead after it. A
// transaction-scoped advisory lock serializes callers, so instances
// starting together (or a start-up and the sweep) cannot both try to
// create the same partition: the later one waits, then finds it.
func (s *QueueEventStore) EnsureEventPartitions(ctx context.Context, tx pgx.Tx, at time.Time) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('pbx.queue_events.partitions', 0))`); err != nil {
		return fmt.Errorf("lock queue event partitions: %w", err)
	}
	month := at.UTC().Format(time.DateOnly)
	if _, err := tx.Exec(ctx, `SELECT queue_events_ensure_partitions($1::date, $2)`, month, ports.QueueEventMonthsAhead); err != nil {
		return fmt.Errorf("ensure queue event partitions: %w", err)
	}
	return nil
}

func uuidOrNil(id *uuid.UUID) uuid.UUID {
	if id == nil {
		return uuid.Nil
	}
	return *id
}
