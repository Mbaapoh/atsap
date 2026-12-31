//go:build integration

package application_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// The unapproved-trial outbound rule on every path that reaches a trunk,
// not only click-to-call (self-signup-google design D5; PR #69 review
// note 1): a desk phone dialling out and a flow's external destination.
// A trunk is put into the trial directly, as slice 3 could (a platform
// administrator's trunk, or an approval withdrawn): CreateTrunk alone
// must not be the control.

func liveTrialLegs(t *testing.T, h *harness) int {
	t.Helper()
	var n int
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM placed_call_legs WHERE released_at IS NULL`).Scan(&n)
	}))
	return n
}

// unapprovedTrial is a trial stub; each harness wires it into its own
// service (every harness layer keeps its own).
func unapprovedTrial() *trialLimitsStub {
	stub := &trialLimitsStub{}
	stub.trial.Store(true)
	return stub
}

func pricedRouteFor(t *testing.T, h *harness, prefix string, trunkID shareddomain.TrunkID, costPerMinute int64) {
	t.Helper()
	_, err := h.svc.CreateRoute(h.ctx, ports.CreateRouteCommand{
		TenantID: h.tenant, PrefixPattern: prefix, TrunkID: trunkID, Priority: 1, CostPerMinute: costPerMinute,
	})
	require.NoError(t, err)
}

func TestRouter_DeskPhoneUnapprovedTrialRefusedBeforeReserve(t *testing.T) {
	h := newInboundHarness(t)
	alice := h.createExtension(t, "1001")
	h.createExtension(t, "1002")
	free := h.createTrunk(t, "free", "203.0.113.10", 30)
	paid := h.createTrunk(t, "paid", "203.0.113.11", 30)
	h.createRoute(t, "+44", free.ID, 1)
	pricedRouteFor(t, h.harness, "06", paid.ID, 1500)
	h.svc = h.svc.WithTrialLimits(unapprovedTrial())
	phone := extSource(alice.Extension.ID)

	international := h.route(t, phone, "+442071234567", phone)
	assert.Equal(t, telephonyports.RefusalForbidden, international.Refuse, "an international number is refused, even over a free route")
	paidCall := h.route(t, phone, "0612345678", phone)
	assert.Equal(t, telephonyports.RefusalForbidden, paidCall.Refuse, "a paid route is refused")
	assert.Zero(t, liveTrialLegs(t, h.harness), "no channel is reserved")

	internal := h.route(t, phone, "1002", phone)
	assert.Equal(t, telephonyports.RefusalNone, internal.Refuse, "an internal call is placed")
}

func TestRouter_DeskPhoneUnapprovedTrialEmergencyPlaced(t *testing.T) {
	h := newInboundHarness(t)
	alice := h.createExtension(t, "1001")
	paid := h.createTrunk(t, "paid", "203.0.113.11", 30)
	pricedRouteFor(t, h.harness, "11", paid.ID, 1500)
	h.svc = h.svc.WithTrialLimits(unapprovedTrial())
	phone := extSource(alice.Extension.ID)

	emergency := h.route(t, phone, "112", phone)
	assert.Equal(t, telephonyports.RefusalNone, emergency.Refuse, "an emergency call is placed, even over a paid route")
	assert.True(t, emergency.BypassScreening)
}

func TestRouter_DeskPhoneApprovedTrialPlaced(t *testing.T) {
	h := newInboundHarness(t)
	alice := h.createExtension(t, "1001")
	paid := h.createTrunk(t, "paid", "203.0.113.11", 30)
	pricedRouteFor(t, h.harness, "06", paid.ID, 1500)
	approved := unapprovedTrial()
	approved.approved.Store(true)
	h.svc = h.svc.WithTrialLimits(approved)
	phone := extSource(alice.Extension.ID)

	decision := h.route(t, phone, "0612345678", phone)
	assert.Equal(t, telephonyports.RefusalNone, decision.Refuse, "approval opens paid routes")
}

func TestPlaceCall_FlowExternalUnapprovedTrialRefused(t *testing.T) {
	h := newFlowHarness(t)
	trunk := h.createTrunk(t, "Carrier", "carrier.example.test", 5)
	h.createRoute(t, "+237", trunk.ID, 0)
	const number = "+237699000000"
	f := h.createFlow(t, "4530")
	require.NoError(t, h.publishCandidate(t, f.ID, graphDoc("go", map[string]string{"go": gotoNode("external", number)})))
	h.svc = h.svc.WithTrialLimits(unapprovedTrial())

	flow, target := h.arriveAt(t, "4530", shareddomain.NewCallID())
	res, err := flow.Resolve(h.ctx, target)
	require.NoError(t, err, "a refusal is a stated outcome")
	assert.Nil(t, res.Destination, "nothing is dialled")
	assert.Equal(t, domain.ReasonIVRExternalRefused, res.Refused)
	assert.Zero(t, liveTrialLegs(t, h.harness), "no channel is reserved")
}

// The trial rule runs before the outbound class (PR #69 review note 2): a
// NATIONAL extension of an unapproved trial dialling an international
// number is told about the trial, the condition it can act on.
func TestPlaceCall_UnapprovedTrialRuleRunsBeforeTheClass(t *testing.T) {
	p := newPlacer(t)
	p.route(t, "+44", p.trunk(t, "Free", 5, 0), 0)
	national, err := p.svc.CreateExtension(p.ctx, ports.CreateExtensionCommand{
		TenantID: p.tenant, Number: "1010", DisplayName: "National", DeviceType: domain.DeviceSIP,
	})
	require.NoError(t, err)
	p.register(t, national.Extension.ID)
	p.withTrial(false)

	_, err = p.svc.PlaceCall(p.ctx, ports.PlaceCallCommand{TenantID: p.tenant, ExtensionID: national.Extension.ID, Destination: "+442071234567"})
	assert.ErrorIs(t, err, ports.ErrTrialOutboundNotApproved)
	assert.NotErrorIs(t, err, ports.ErrOutboundForbidden)
}
