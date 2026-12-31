package wiring

import (
	"context"

	"github.com/jackc/pgx/v5"

	identityports "atsap-api/internal/identity/ports"
	pbxports "atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// The trial limits identity holds reach pbx-core and telephony-core
// through ports each of them owns, adapted here, so neither imports
// identity nor reads its tables (self-signup-google design D5, D-20).

// PBXTrialLimits satisfies pbx-core's TrialLimitsReader inside pbx's own
// tenant transaction, so the limit and the count it guards share one
// snapshot and the trial row's lock.
type PBXTrialLimits struct {
	Reader identityports.TenantLimitsReader
}

var _ pbxports.TrialLimitsReader = PBXTrialLimits{}

// TrialLimits reads the tenant's trial limits for pbx-core.
func (a PBXTrialLimits) TrialLimits(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID) (pbxports.TrialLimits, error) {
	l, err := a.Reader.TenantLimits(ctx, tx, tenant)
	if err != nil {
		return pbxports.TrialLimits{}, err
	}
	return pbxports.TrialLimits{
		Trial:            l.Trial,
		MaxExtensions:    l.MaxExtensions,
		OutboundApproved: l.OutboundApproved,
	}, nil
}

// TelephonyCallLimit satisfies telephony-core's TenantCallLimit, which
// carries no transaction: it reads the cap in its own short tenant
// transaction (see the port's comment for why that is enough).
type TelephonyCallLimit struct {
	Pool   TenantTransactor
	Reader identityports.TenantLimitsReader
}

// TenantTransactor runs fn in a transaction scoped to one tenant;
// *corepostgres.Pool is the production one.
type TenantTransactor interface {
	WithTenant(ctx context.Context, tenant shareddomain.TenantID, fn func(ctx context.Context, tx pgx.Tx) error) error
}

var _ TenantTransactor = (*corepostgres.Pool)(nil)

var _ telephonyports.TenantCallLimit = TelephonyCallLimit{}

// MaxConcurrentCalls reads the tenant's live-call cap for telephony-core.
func (a TelephonyCallLimit) MaxConcurrentCalls(ctx context.Context, tenant shareddomain.TenantID) (int, error) {
	var n int
	err := a.Pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		l, err := a.Reader.TenantLimits(ctx, tx, tenant)
		n = l.MaxConcurrentCalls
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}
