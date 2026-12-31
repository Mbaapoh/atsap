//go:build integration

package application_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// An unreadable trial row never refuses an emergency call or an internal
// one: the trial is read only for a non-emergency trunk destination
// (AC-08.3; self-signup-google design D5). Found by the #72 review.

func unreadableTrial() *trialLimitsStub {
	return &trialLimitsStub{err: errors.New("trial row unreadable")}
}

func TestRouter_DeskPhoneEmergencyPlacedWhenTrialUnreadable(t *testing.T) {
	h := newInboundHarness(t)
	alice := h.createExtension(t, "1001")
	h.createExtension(t, "1002")
	trunk := h.createTrunk(t, "carrier", "203.0.113.10", 30)
	h.createRoute(t, "11", trunk.ID, 1)
	h.createRoute(t, "06", trunk.ID, 1)
	stub := unreadableTrial()
	h.svc = h.svc.WithTrialLimits(stub)
	phone := extSource(alice.Extension.ID)

	emergency := h.route(t, phone, "112", phone)
	assert.Equal(t, telephonyports.RefusalNone, emergency.Refuse, "112 is placed though the trial row can't be read")
	assert.True(t, emergency.BypassScreening)

	internal := h.route(t, phone, "1002", phone)
	assert.Equal(t, telephonyports.RefusalNone, internal.Refuse, "an internal call never reads the trial")
	assert.Zero(t, stub.reads.Load(), "neither call read the trial row")

	_, err := h.svc.ResolveInbound(h.ctx, telephonyports.InboundRequest{
		TenantID: h.tenant, CallID: shareddomain.NewCallID(), SourceEndpoint: phone, Dialled: "0612345678", CallerNumber: phone,
	})
	require.Error(t, err, "an ordinary trunk call still fails closed on an unreadable trial")
}

func TestPlaceCall_EmergencyPlacedWhenTrialUnreadable(t *testing.T) {
	p := newPlacer(t)
	p.create(t, "1005")
	p.pricedRoute(t, "11", p.trunk(t, "Carrier", 5, 0), 0, 0)
	stub := unreadableTrial()
	p.svc = p.svc.WithTrialLimits(stub)

	_, err := p.place("112")
	require.NoError(t, err, "112 is placed though the trial row can't be read")
	assert.True(t, p.calls.last().BypassScreening)
	_, err = p.place("1005")
	require.NoError(t, err, "an internal call never reads the trial")
	assert.Zero(t, stub.reads.Load())
}
