package wiring

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	identityports "atsap-api/internal/identity/ports"
	pbxports "atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

type fakeLimits struct {
	limits identityports.TenantLimits
	err    error
	tenant shareddomain.TenantID
}

func (f *fakeLimits) TenantLimits(_ context.Context, _ pgx.Tx, tenant shareddomain.TenantID) (identityports.TenantLimits, error) {
	f.tenant = tenant
	return f.limits, f.err
}

func TestPBXTrialLimits_CarriesTheTrialFields(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	reader := &fakeLimits{limits: identityports.TenantLimits{Trial: true, MaxExtensions: 5, MaxConcurrentCalls: 2}}
	got, err := PBXTrialLimits{Reader: reader}.TrialLimits(context.Background(), nil, tenant)
	require.NoError(t, err)
	require.Equal(t, pbxports.TrialLimits{Trial: true, MaxExtensions: 5, OutboundApproved: false}, got)
	require.Equal(t, tenant, reader.tenant, "the tenant is passed through")
}

func TestPBXTrialLimits_NoTrialIsApproved(t *testing.T) {
	reader := &fakeLimits{limits: identityports.TenantLimits{OutboundApproved: true}}
	got, err := PBXTrialLimits{Reader: reader}.TrialLimits(context.Background(), nil, shareddomain.NewTenantID())
	require.NoError(t, err)
	require.Equal(t, pbxports.TrialLimits{OutboundApproved: true}, got)
}

func TestPBXTrialLimits_ErrorFailsClosed(t *testing.T) {
	boom := errors.New("boom")
	reader := &fakeLimits{limits: identityports.TenantLimits{OutboundApproved: true}, err: boom}
	got, err := PBXTrialLimits{Reader: reader}.TrialLimits(context.Background(), nil, shareddomain.NewTenantID())
	require.ErrorIs(t, err, boom)
	require.Equal(t, pbxports.TrialLimits{}, got, "an error returns no approval")
}

// A read that fails returns an error, never 0 ("no cap"), so the call
// setup fails closed.
func TestTelephonyCallLimit_ErrorFailsClosed(t *testing.T) {
	reader := &fakeLimits{limits: identityports.TenantLimits{Trial: true, MaxConcurrentCalls: 2}}
	n, err := TelephonyCallLimit{Pool: &corepostgres.Pool{}, Reader: reader}.MaxConcurrentCalls(context.Background(), shareddomain.TenantID{})
	require.Error(t, err)
	require.Zero(t, n)
}
