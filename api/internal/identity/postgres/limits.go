package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"atsap-api/internal/identity/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

var _ ports.TenantLimitsReader = (*Store)(nil)

// TenantLimits reads tenant's trial row inside tx, which the caller must
// have scoped to that tenant (tenant_trials has only the tenant isolation
// policy); a transaction scoped otherwise is refused. No row, or a
// converted trial, is "no trial limits".
func (s *Store) TenantLimits(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID) (ports.TenantLimits, error) {
	var (
		state            string
		maxExt, maxCalls *int32
		outboundApproved bool
	)
	// tenant_trials is visible only under its own tenant, so a
	// transaction scoped to another tenant (or to none) would see no row
	// and read "no limits": refuse it instead of failing open.
	var scoped string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(current_setting('app.tenant_id', true), '')`).Scan(&scoped); err != nil {
		return ports.TenantLimits{}, fmt.Errorf("read trial limits: %w", err)
	}
	if scoped != tenant.String() {
		return ports.TenantLimits{}, errors.New("read trial limits: transaction is not scoped to the tenant")
	}
	err := tx.QueryRow(ctx, `
		SELECT state, max_extensions, max_concurrent_calls, outbound_approved_at IS NOT NULL
		  FROM tenant_trials
		 WHERE tenant_id = $1
		   FOR KEY SHARE`, tenant.String()).Scan(&state, &maxExt, &maxCalls, &outboundApproved)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.TenantLimits{OutboundApproved: true}, nil
	}
	if err != nil {
		return ports.TenantLimits{}, fmt.Errorf("read trial limits: %w", err)
	}
	if state == "CONVERTED" {
		return ports.TenantLimits{OutboundApproved: true}, nil
	}
	l := ports.TenantLimits{Trial: true, OutboundApproved: outboundApproved}
	if maxExt != nil {
		l.MaxExtensions = int(*maxExt)
	}
	if maxCalls != nil {
		l.MaxConcurrentCalls = int(*maxCalls)
	}
	return l, nil
}
