package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// DispatchStore implements ports.DispatchStore: the member snapshots a
// plan reads in one query, and the round-robin cursor (LLD-03 §3.3.1 item
// 7), under RLS on the dispatcher's transaction.
type DispatchStore struct{}

// NewDispatchStore returns the store.
func NewDispatchStore() *DispatchStore { return &DispatchStore{} }

var _ ports.DispatchStore = (*DispatchStore)(nil)

// DispatchMembers reads every member with its agent row, whether the
// agent is in a campaign, and whether it is a member of an enabled queue
// of higher weight with a waiting caller.
func (s *DispatchStore) DispatchMembers(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID, weight int) ([]domain.MemberSnapshot, error) {
	rows, err := tx.Query(ctx, `SELECT m.position, m.penalty, m.enabled, a.*,
			EXISTS (SELECT 1 FROM queue_members o
				JOIN queues q ON q.tenant_id = o.tenant_id AND q.id = o.queue_id
			   WHERE o.tenant_id = m.tenant_id AND o.principal_id = m.principal_id AND o.enabled
			     AND q.enabled AND q.weight > $3
			     AND EXISTS (SELECT 1 FROM queue_entries e
			                  WHERE e.tenant_id = q.tenant_id AND e.queue_id = q.id AND e.status = 'waiting'))
		  FROM queue_members m
		  JOIN LATERAL (SELECT `+agentColumns+`, campaign_id IS NOT NULL FROM agents
		                 WHERE agents.tenant_id = m.tenant_id AND agents.principal_id = m.principal_id) a ON TRUE
		 WHERE m.tenant_id = $1 AND m.queue_id = $2
		 ORDER BY m.position`, tenantID.String(), queueID, weight)
	if err != nil {
		return nil, fmt.Errorf("dispatch members: %w", err)
	}
	defer rows.Close()
	var out []domain.MemberSnapshot
	for rows.Next() {
		var m domain.MemberSnapshot
		rec, err := scanAgent(wrappedRow{row: rows,
			pre:  []any{&m.Position, &m.Penalty, &m.Enabled},
			post: []any{&m.InCampaign, &m.HigherWeightWaiting}})
		if err != nil {
			return nil, fmt.Errorf("scan dispatch member: %w", err)
		}
		m.PrincipalID, m.Agent, m.StateSince = rec.PrincipalID, rec.Agent, rec.StateSince
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("dispatch members: %w", err)
	}
	return out, nil
}

// wrappedRow scans pre, then the caller's destinations, then post, so a
// shared scanner reads the middle of a wider row.
type wrappedRow struct {
	row       pgx.Row
	pre, post []any
}

func (r wrappedRow) Scan(dest ...any) error {
	all := make([]any, 0, len(r.pre)+len(dest)+len(r.post))
	all = append(append(append(all, r.pre...), dest...), r.post...)
	return r.row.Scan(all...)
}

// RoundRobinCursor reads rr_last_position.
func (s *DispatchStore) RoundRobinCursor(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID) (int, error) {
	var pos int
	err := tx.QueryRow(ctx, `SELECT rr_last_position FROM queues WHERE tenant_id = $1 AND id = $2`, tenantID.String(), queueID).Scan(&pos)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ports.ErrQueueNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("read round-robin cursor: %w", err)
	}
	return pos, nil
}

// SetRoundRobinCursor stores rr_last_position. It does not bump the
// queue's version: the cursor is the dispatcher's, not configuration, so
// an editor's etag stays valid.
func (s *DispatchStore) SetRoundRobinCursor(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID, position int) error {
	tag, err := tx.Exec(ctx, `UPDATE queues SET rr_last_position = $3 WHERE tenant_id = $1 AND id = $2`, tenantID.String(), queueID, position)
	if err != nil {
		return fmt.Errorf("store round-robin cursor: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ports.ErrQueueNotFound
	}
	return nil
}
