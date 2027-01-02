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

// TrialRecord is a tenant's trial row with its optimistic-concurrency
// version (the contract's etag).
type TrialRecord struct {
	Tenant      shareddomain.TenantID
	AdminUserID domain.UserID
	Version     int64
	domain.TrialLifecycle
}

// TrialChange is what one locked trial update writes, in the same
// transaction as the row: the next lifecycle, the tenant's status when it
// changes ("" leaves it) and at most one audit entry.
type TrialChange struct {
	Next         domain.TrialLifecycle
	TenantStatus domain.TenantStatus
	Audit        *domain.AuditEntry
}

// TrialListing is one trial as the platform administrator's Trials view
// shows it: the row with its tenant's name and the email of the
// administrator the sign-up created.
type TrialListing struct {
	TrialRecord
	TenantName string
	AdminEmail string
}

// TrialStore reads and changes trials (design D4).
type TrialStore interface {
	TrialScanner
	// TrialListings reads the trials of the given tenants, or of every
	// tenant when none is given, each under its own tenant's RLS (no
	// cross-tenant policy is involved), in one read-only transaction.
	// A tenant without a trial is left out. Order is unspecified.
	TrialListings(ctx context.Context, tenants ...shareddomain.TenantID) ([]TrialListing, error)
	// GetTrial reads tenant's trial; ErrNotFound when it has none.
	GetTrial(ctx context.Context, tenant shareddomain.TenantID) (TrialRecord, error)
	// UpdateTrial locks tenant's trial row (SELECT … FOR UPDATE, under the
	// tenant's RLS), passes it to fn and writes fn's change in the same
	// transaction, bumping the version. fn runs while the lock is held, so
	// a concurrent caller waits and then sees what fn wrote: a side effect
	// fn performs (a mail) is not repeated. fn's error rolls everything
	// back; a nil change writes nothing. ErrNotFound when there is no
	// trial. It returns the row as committed.
	UpdateTrial(ctx context.Context, tenant shareddomain.TenantID, fn func(cur TrialRecord) (*TrialChange, error)) (TrialRecord, error)
	// EndedTrialMember reports whether one of the person's active
	// memberships is in a tenant whose trial has ended (EXPIRED or
	// PURGE_DUE).
	EndedTrialMember(ctx context.Context, user domain.UserID) (bool, error)
	// DeleteSignUpThrottleBefore deletes sign-up throttle windows that
	// started before cutoff and returns how many it deleted.
	DeleteSignUpThrottleBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

// TenantStatusObserver is told after a tenant's status changes, so
// another context can follow it: pbx re-projects the tenant's endpoints,
// disabled while it is suspended (design D7).
type TenantStatusObserver interface {
	TenantStatusChanged(ctx context.Context, tenant shareddomain.TenantID, status domain.TenantStatus) error
}

// TenantStatusObserverFunc adapts a function to TenantStatusObserver.
type TenantStatusObserverFunc func(ctx context.Context, tenant shareddomain.TenantID, status domain.TenantStatus) error

// TenantStatusChanged calls f.
func (f TenantStatusObserverFunc) TenantStatusChanged(ctx context.Context, tenant shareddomain.TenantID, status domain.TenantStatus) error {
	return f(ctx, tenant, status)
}

// ExtensionCounter counts a tenant's extensions, for the Trials view's
// "used out of the limit". pbx owns extensions and satisfies it at the
// composition root (D-20).
type ExtensionCounter interface {
	CountExtensions(ctx context.Context, tenant shareddomain.TenantID) (int, error)
}

// ExtensionCounterFunc adapts a function to ExtensionCounter.
type ExtensionCounterFunc func(ctx context.Context, tenant shareddomain.TenantID) (int, error)

// CountExtensions calls f.
func (f ExtensionCounterFunc) CountExtensions(ctx context.Context, tenant shareddomain.TenantID) (int, error) {
	return f(ctx, tenant)
}
