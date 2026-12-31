package ports

import (
	"context"
	"time"

	"atsap-api/internal/identity/domain"
	shareddomain "atsap-api/internal/shared/domain"
)

// TrialCandidate is a trial the sweeper may have work for: ids and state
// only (D-101).
type TrialCandidate struct {
	Tenant shareddomain.TenantID
	State  domain.TrialState
}

// TrialScanner lists trial candidates across tenants through the
// flag-gated trial_tenants_scan function (migration 0053, design D4). The
// sweeper passes now plus the reminder lead, then locks and re-checks
// each trial under its own tenant (domain.DueEvents).
type TrialScanner interface {
	TrialCandidates(ctx context.Context, horizon time.Time) ([]TrialCandidate, error)
}
