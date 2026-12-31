package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/ports"
)

var _ ports.CallAdmissions = (*CallStore)(nil)

// errCallNotStored is a call that is not in the tenant's calls: it was
// never saved, or belongs to another tenant.
var errCallNotStored = errors.New("call to admit is not stored for this tenant")

// AdmitUnderLimit admits callID under its tenant's live-call cap
// (self-signup-google design D6). The advisory lock orders every setup of
// one tenant, so the count and the stamp cannot be split by a concurrent
// setup: of two setups racing for the last slot, exactly one is admitted.
// A call refused here is never stamped. A stamped call stops counting
// once it is terminated, once its admission is released, or once this
// process run ends (only this run's admissions are counted).
func (s *CallStore) AdmitUnderLimit(ctx context.Context, tenantID shareddomain.TenantID, callID shareddomain.CallID, limit int) (bool, error) {
	if limit <= 0 {
		return false, fmt.Errorf("admit under limit: limit must be positive, got %d", limit)
	}
	admitted := false
	err := s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('telephony.tenant_calls:' || $1, 0))`,
			tenantID.String()); err != nil {
			return fmt.Errorf("lock tenant calls: %w", err)
		}
		var live int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM calls
			 WHERE tenant_id = $1 AND limit_admitted_boot = $3 AND state <> 'Terminated'
			   AND id <> $2`, tenantID.String(), callID.String(), s.boot).Scan(&live); err != nil {
			return fmt.Errorf("count live calls: %w", err)
		}
		if live >= limit {
			return nil
		}
		tag, err := tx.Exec(ctx, `UPDATE calls SET limit_admitted_at = NOW(), limit_admitted_boot = $3 WHERE id = $1 AND tenant_id = $2`,
			callID.String(), tenantID.String(), s.boot)
		if err != nil {
			return fmt.Errorf("admit call: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return errCallNotStored
		}
		admitted = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return admitted, nil
}

// ReleaseAdmission gives back callID's slot: a call whose setup failed
// after it was admitted would otherwise hold the slot until it is closed
// or the process restarts. Releasing a call that was never admitted is a
// no-op.
func (s *CallStore) ReleaseAdmission(ctx context.Context, tenantID shareddomain.TenantID, callID shareddomain.CallID) error {
	return s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE calls SET limit_admitted_at = NULL, limit_admitted_boot = NULL WHERE id = $1 AND tenant_id = $2`,
			callID.String(), tenantID.String()); err != nil {
			return fmt.Errorf("release admission: %w", err)
		}
		return nil
	})
}
