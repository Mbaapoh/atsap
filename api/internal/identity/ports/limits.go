package ports

import (
	"context"

	"github.com/jackc/pgx/v5"

	shareddomain "atsap-api/internal/shared/domain"
)

// TenantLimits is what a tenant's trial allows (self-signup-google
// design D5). Other contexts read it through their own narrow interfaces,
// adapted at the composition root, never identity's tables (D-20).
//
// A tenant that never had a trial, or whose trial is converted, has the
// zero limits and OutboundApproved true: nothing changes for it.
type TenantLimits struct {
	// Trial is true while the tenant's trial is not converted (TRIAL,
	// EXPIRED or PURGE_DUE).
	Trial bool
	// MaxExtensions is the trial's extension cap; 0 means none from the
	// trial (the installation's licence cap still applies).
	MaxExtensions int
	// MaxConcurrentCalls is the trial's live-call cap; 0 means none.
	MaxConcurrentCalls int
	// OutboundApproved is true for every non-trial tenant, and for a
	// trial once a platform administrator has approved outbound calls.
	OutboundApproved bool
}

// TenantLimitsReader reads a tenant's trial limits inside the caller's
// tenant transaction, so the limit and the count it guards are read in
// one snapshot under RLS.
//
// The read takes FOR KEY SHARE on the trial row. A lifecycle writer
// (conversion, outbound approval, the sweeper) takes SELECT … FOR UPDATE
// on the same row first (design D7), which waits for the reader's
// transaction to end, so a creation that read the old limits commits
// before the limits change. A writer that updated the row without
// FOR UPDATE would not be ordered: keep that lock in every writer.
type TenantLimitsReader interface {
	TenantLimits(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID) (TenantLimits, error)
}
