//go:build integration

package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identityapp "atsap-api/internal/identity/application"
	identitydomain "atsap-api/internal/identity/domain"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/acl/asterisk"
	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// self-signup-google 3.3a, design D7: "Suspension SHALL block new calls".
// A suspended tenant's DID, whether it enters an IVR flow or rings an
// extension with a mailbox behind it, is refused NotFound at the router,
// so nothing is bridged and no IVR, queue or voicemail is reached. Once
// the tenant is ACTIVE again its numbers route, and another active
// tenant's numbers route throughout.
func TestResolveInbound_SuspendedTenantDIDCallsAreRefused(t *testing.T) {
	h := newFlowHarness(t)
	ext := h.createExtension(t, "1001")
	_, err := h.svc.CreateInboundNumber(h.ctx, ports.CreateInboundNumberCommand{
		TenantID: h.tenant, Number: "442071234567", ExtensionID: ext.Extension.ID,
	})
	require.NoError(t, err)
	h.createFlow(t, "4530")
	trunk := h.createTrunk(t, "carrier", "203.0.113.31", 30)

	other := identitydomain.Tenant{ID: shareddomain.NewTenantID(), Name: "Globex", Status: identitydomain.TenantActive, ResidencyZone: "EU"}
	require.NoError(t, h.identity.CreateTenant(context.Background(), other, 0))
	otherCtx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: other.ID, PrincipalID: shareddomain.NewPrincipalID()})
	otherExt, err := h.svc.CreateExtension(otherCtx, ports.CreateExtensionCommand{TenantID: other.ID, Number: "1777", DisplayName: "Globex desk", DeviceType: domain.DeviceSIP})
	require.NoError(t, err)
	_, err = h.svc.CreateInboundNumber(otherCtx, ports.CreateInboundNumberCommand{
		TenantID: other.ID, Number: "442079990000", ExtensionID: otherExt.Extension.ID,
	})
	require.NoError(t, err)

	routeFor := func(tenant shareddomain.TenantID, dialled string) telephonyports.InboundDecision {
		t.Helper()
		d, err := h.svc.ResolveInbound(context.Background(), telephonyports.InboundRequest{
			TenantID: tenant, CallID: shareddomain.NewCallID(),
			SourceEndpoint: trunkSource(trunk.ID), Dialled: dialled, CallerNumber: "+15550001111",
		})
		require.NoError(t, err)
		return d
	}
	refused := telephonyports.InboundDecision{Refuse: telephonyports.RefusalNotFound}
	setStatus := func(s identitydomain.TenantStatus) {
		t.Helper()
		require.NoError(t, h.identity.SetTenantStatus(context.Background(), h.tenant, s))
	}

	// Active: the DID rings its extension (voicemail behind it), the flow
	// number enters the IVR.
	did := routeFor(h.tenant, "+442071234567")
	require.Equal(t, telephonyports.RefusalNone, did.Refuse)
	require.NotNil(t, did.NoAnswer, "the mailbox is the no-answer fallback while active")
	require.NotNil(t, routeFor(h.tenant, "4530").Flow)

	setStatus(identitydomain.TenantSuspended)
	assert.Equal(t, refused, routeFor(h.tenant, "+442071234567"), "no extension, no voicemail fallback")
	assert.Equal(t, refused, routeFor(h.tenant, "4530"), "no IVR flow")
	otherDecision := routeFor(other.ID, "+442079990000")
	assert.Equal(t, telephonyports.RefusalNone, otherDecision.Refuse, "another active tenant still routes")
	require.NotNil(t, otherDecision.DestinationExtensionID)
	assert.Equal(t, otherExt.Extension.ID, *otherDecision.DestinationExtensionID)

	setStatus(identitydomain.TenantActive)
	back := routeFor(h.tenant, "+442071234567")
	assert.Equal(t, telephonyports.RefusalNone, back.Refuse, "routes again once ACTIVE")
	require.NotNil(t, back.DestinationExtensionID)
	assert.Equal(t, ext.Extension.ID, *back.DestinationExtensionID)
	assert.NotNil(t, routeFor(h.tenant, "4530").Flow)
}

type failingTenantStatus struct{}

func (failingTenantStatus) TenantStatus(context.Context, shareddomain.TenantID) (string, error) {
	return "", errors.New("tenant status unavailable")
}

// An unreadable tenant status fails closed: the router errors, which
// telephony turns into an Unavailable refusal, rather than routing the
// call unchecked.
func TestResolveInbound_UnreadableTenantStatusFailsClosed(t *testing.T) {
	h := newInboundHarness(t)
	ext := h.createExtension(t, "1001")
	_, err := h.svc.CreateInboundNumber(h.ctx, ports.CreateInboundNumberCommand{
		TenantID: h.tenant, Number: "442071234567", ExtensionID: ext.Extension.ID,
	})
	require.NoError(t, err)
	svc := h.svc.WithInbound(application.Inbound{
		Addresser: asterisk.Addresser{}, Numbers: pbxpg.NewInboundNumberStore(), Emergency: pbxpg.NewEmergencyStore(),
		Legs: pbxpg.NewCallLegStore(), Status: h.status, Tenants: failingTenantStatus{},
	})
	d, err := svc.ResolveInbound(context.Background(), telephonyports.InboundRequest{
		TenantID: h.tenant, CallID: shareddomain.NewCallID(),
		SourceEndpoint: domain.TrunkEndpointIdentifier(shareddomain.NewTrunkID()), Dialled: "+442071234567",
	})
	require.Error(t, err)
	assert.Equal(t, telephonyports.InboundDecision{}, d, "nothing is routed")
}
