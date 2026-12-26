package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// OutboxStore implements ports.OutboxWriter on the shared outbox table
// (docs/hld/01-architecture.md §3.2), which belongs to no bounded context:
// the row is inserted in the caller's tenant-scoped transaction, and the
// outbox worker publishes it after commit (at least once, D-58).
type OutboxStore struct{}

var _ ports.OutboxWriter = OutboxStore{}

// NewOutboxStore returns the store.
func NewOutboxStore() OutboxStore { return OutboxStore{} }

// AppendOutbox inserts one outbox row for eventType about aggregateID.
func (OutboxStore) AppendOutbox(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, eventType, aggregateID string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal outbox %s: %w", eventType, err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO outbox (id, tenant_id, event_type, aggregate_id, payload)
		VALUES (gen_random_uuid(), $1, $2, $3, $4)`, tenantID.String(), eventType, aggregateID, body); err != nil {
		return fmt.Errorf("insert outbox %s: %w", eventType, err)
	}
	return nil
}
