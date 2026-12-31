//go:build integration

package application_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/acl/asterisk"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
)

// An unapproved trial's outbound calling and trunks (self-signup-google
// design D5; spec pbx-core/call-placement).

// withTrial wires a trial into the placer. Trunks and routes must exist
// first: an unapproved trial cannot create a trunk.
func (p *placer) withTrial(approved bool) *trialLimitsStub {
	stub := &trialLimitsStub{}
	stub.trial.Store(true)
	stub.approved.Store(approved)
	p.svc = p.svc.WithTrialLimits(stub)
	return stub
}

func (p *placer) pricedRoute(t *testing.T, pattern string, trunk ports.TrunkView, priority int, costPerMinute int64) {
	t.Helper()
	_, err := p.svc.CreateRoute(p.ctx, ports.CreateRouteCommand{TenantID: p.tenant, PrefixPattern: pattern,
		TrunkID: trunk.ID, Priority: priority, CostPerMinute: costPerMinute})
	require.NoError(t, err)
}

func TestPlaceCall_UnapprovedTrialInternationalRefusedBeforeReserve(t *testing.T) {
	p := newPlacer(t)
	p.route(t, "+44", p.trunk(t, "Free", 5, 0), 0) // a free route: the number alone refuses it
	// The harness's caller is INTERNATIONAL, so only the trial refuses.
	p.withTrial(false)

	_, err := p.place("+447700900123")
	require.ErrorIs(t, err, ports.ErrTrialOutboundNotApproved)
	assert.Empty(t, p.calls.initiated, "the engine is never touched")
	assert.Zero(t, p.countTenantRow(t, `SELECT count(*) FROM placed_call_legs`), "no channel is reserved")
}

func TestPlaceCall_UnapprovedTrialPaidRouteRefused(t *testing.T) {
	p := newPlacer(t)
	p.pricedRoute(t, "06", p.trunk(t, "Paid", 5, 0), 0, 1500)
	p.withTrial(false)

	_, err := p.place("0612345678")
	require.ErrorIs(t, err, ports.ErrTrialOutboundNotApproved)
	assert.Empty(t, p.calls.initiated)
	assert.Zero(t, p.countTenantRow(t, `SELECT count(*) FROM placed_call_legs`))
}

// With a free route to the same number, the paid one is skipped and the
// call is placed over the free one.
func TestPlaceCall_UnapprovedTrialSkipsPaidForFreeRoute(t *testing.T) {
	p := newPlacer(t)
	paid := p.trunk(t, "Paid", 5, 0)
	free := p.trunk(t, "Free", 5, 1)
	p.pricedRoute(t, "06", paid, 0, 1500)
	p.pricedRoute(t, "06", free, 1, 0)
	p.withTrial(false)

	_, err := p.place("0612345678")
	require.NoError(t, err)
	require.Len(t, p.calls.initiated, 1)
	assert.Equal(t, asterisk.Addresser{}.TrunkAddress(free.ID, "0612345678"), p.calls.last().DestEndpointURI, "placed over the free trunk")
}

func TestPlaceCall_UnapprovedTrialInternalAndEmergencyPlaced(t *testing.T) {
	p := newPlacer(t)
	p.create(t, "1005")
	p.pricedRoute(t, "11", p.trunk(t, "Paid", 5, 0), 0, 1500)
	p.withTrial(false)

	_, err := p.place("1005")
	require.NoError(t, err, "an internal call is placed")
	_, err = p.place("112")
	require.NoError(t, err, "an emergency call is placed, even over a paid route")
	assert.True(t, p.calls.last().BypassScreening)
}

func TestCreateTrunk_UnapprovedTrialRefused(t *testing.T) {
	p := newPlacer(t)
	stub := p.withTrial(false)
	auditBefore := p.countTenantRow(t, `SELECT count(*) FROM audit_logs`)

	_, err := p.svc.CreateTrunk(p.ctx, p.trunkCmd("Carrier"))
	require.ErrorIs(t, err, ports.ErrTrialTrunkNotApproved)
	assert.Zero(t, p.countTenantRow(t, `SELECT count(*) FROM carrier_trunks`), "no trunk is written")
	assert.Equal(t, auditBefore, p.countTenantRow(t, `SELECT count(*) FROM audit_logs`), "nor audited")

	stub.approved.Store(true)
	_, err = p.svc.CreateTrunk(p.ctx, p.trunkCmd("Carrier"))
	require.NoError(t, err, "an approved trial adds a trunk")
}

func TestPlaceCall_ApprovedTrialUsesPolicyOnly(t *testing.T) {
	p := newPlacer(t)
	p.pricedRoute(t, "+44", p.trunk(t, "Paid", 5, 0), 0, 1500)
	national, err := p.svc.CreateExtension(p.ctx, ports.CreateExtensionCommand{
		TenantID: p.tenant, Number: "1010", DisplayName: "National", DeviceType: domain.DeviceSIP,
	})
	require.NoError(t, err)
	p.register(t, national.Extension.ID)
	p.withTrial(true)

	_, err = p.svc.PlaceCall(p.ctx, ports.PlaceCallCommand{TenantID: p.tenant, ExtensionID: national.Extension.ID, Destination: "+447700900123"})
	require.ErrorIs(t, err, ports.ErrOutboundForbidden, "the extension's class still applies")

	_, err = p.place("+447700900123")
	require.NoError(t, err, "an INTERNATIONAL extension reaches a paid international route once approved")
}

// An unreadable trial refuses placement and trunk creation (fail closed).
func TestTrialOutbound_ReadFailureFailsClosed(t *testing.T) {
	p := newPlacer(t)
	p.route(t, "06", p.trunk(t, "Free", 5, 0), 0)
	stub := p.withTrial(true)
	stub.err = errors.New("trial row unreadable")

	_, err := p.place("0612345678")
	require.Error(t, err)
	assert.Empty(t, p.calls.initiated)
	_, err = p.svc.CreateTrunk(p.ctx, p.trunkCmd("Carrier"))
	require.Error(t, err)
	assert.Equal(t, 1, p.countTenantRow(t, `SELECT count(*) FROM carrier_trunks`))
}
