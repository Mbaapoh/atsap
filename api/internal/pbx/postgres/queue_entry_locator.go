package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// QueueEntryLocator implements ports.QueueEntryLocator on
// queue_entry_tenant (migration 0034; D-101, the 0016 pattern): one
// cross-tenant read in its own transaction with no tenant set, returning
// a tenant id only.
type QueueEntryLocator struct{ pool *corepostgres.Pool }

var _ ports.QueueEntryLocator = QueueEntryLocator{}

// NewQueueEntryLocator returns a QueueEntryLocator over pool.
func NewQueueEntryLocator(pool *corepostgres.Pool) QueueEntryLocator {
	return QueueEntryLocator{pool: pool}
}

// EntryTenant finds the tenant of the entry, whatever its state.
func (l QueueEntryLocator) EntryTenant(ctx context.Context, entryID uuid.UUID) (shareddomain.TenantID, bool, error) {
	return l.locate(ctx, &entryID, nil)
}

// OfferTenant finds the tenant of the entry whose offer is still ringing
// or connected.
func (l QueueEntryLocator) OfferTenant(ctx context.Context, offerID uuid.UUID) (shareddomain.TenantID, bool, error) {
	return l.locate(ctx, nil, &offerID)
}

func (l QueueEntryLocator) locate(ctx context.Context, entry, offer *uuid.UUID) (shareddomain.TenantID, bool, error) {
	var tenant *string
	err := pgx.BeginFunc(ctx, l.pool.Unwrap(), func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT queue_entry_tenant($1, $2)::text`, entry, offer).Scan(&tenant)
	})
	if err != nil {
		return shareddomain.TenantID{}, false, fmt.Errorf("locate queue entry: %w", err)
	}
	if tenant == nil {
		return shareddomain.TenantID{}, false, nil
	}
	id, err := shareddomain.ParseTenantID(*tenant)
	if err != nil {
		return shareddomain.TenantID{}, false, fmt.Errorf("locate queue entry: %w", err)
	}
	return id, true, nil
}
