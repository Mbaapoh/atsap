package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// The status snapshot's reads (pbx-queues task 5.1, design D8). Each runs
// on the caller's tenant-scoped transaction under FORCE RLS and also
// filters on tenant_id; none reads another context's table.

var _ ports.QueueLiveReader = (*QueueStore)(nil)

// LiveClock reads the database clock.
func (s *QueueStore) LiveClock(ctx context.Context, tx pgx.Tx) (time.Time, error) {
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT statement_timestamp()`).Scan(&now); err != nil {
		return time.Time{}, fmt.Errorf("live clock: %w", err)
	}
	return now.UTC(), nil
}

// HoldingEntries lists the queues' waiting and offered entries in dispatch
// order.
func (s *QueueStore) HoldingEntries(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueIDs []uuid.UUID) ([]ports.QueueEntry, error) {
	rows, err := tx.Query(ctx, `SELECT `+entryColumns+` FROM queue_entries
		WHERE tenant_id = $1 AND queue_id = ANY($2) AND status IN ('waiting', 'offered')
		ORDER BY queue_id, priority DESC, entered_at, id`, tenantID.String(), queueIDs)
	if err != nil {
		return nil, fmt.Errorf("holding queue entries: %w", err)
	}
	defer rows.Close()
	var out []ports.QueueEntry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, fmt.Errorf("scan queue entry: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("holding queue entries: %w", err)
	}
	return out, nil
}

// LiveMembers lists the queues' members with their agent rows, by queue
// and position.
func (s *QueueStore) LiveMembers(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueIDs []uuid.UUID) ([]ports.QueueLiveMember, error) {
	rows, err := tx.Query(ctx, `SELECT m.queue_id, m.position, m.penalty, m.enabled, a.*
		  FROM queue_members m
		  JOIN LATERAL (SELECT `+agentColumns+` FROM agents
		                 WHERE agents.tenant_id = m.tenant_id AND agents.principal_id = m.principal_id) a ON TRUE
		 WHERE m.tenant_id = $1 AND m.queue_id = ANY($2)
		 ORDER BY m.queue_id, m.position`, tenantID.String(), queueIDs)
	if err != nil {
		return nil, fmt.Errorf("live queue members: %w", err)
	}
	defer rows.Close()
	var out []ports.QueueLiveMember
	for rows.Next() {
		var m ports.QueueLiveMember
		rec, err := scanAgent(wrappedRow{row: rows, pre: []any{&m.QueueID, &m.Position, &m.Penalty, &m.Enabled}})
		if err != nil {
			return nil, fmt.Errorf("scan live queue member: %w", err)
		}
		m.PrincipalID, m.Agent, m.StateSince = rec.PrincipalID, rec.Agent, rec.StateSince
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("live queue members: %w", err)
	}
	return out, nil
}
