//go:build integration

package application_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identityapp "atsap-api/internal/identity/application"
	identitydomain "atsap-api/internal/identity/domain"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// Task 4.2, design D8: a direct-dialled number is resolved at call time,
// under the calling tenant's RLS scope, as an extension_number target. The
// tenant's own extension rings; an unknown number, and another tenant's
// number, are not found alike, so the session steps RouteFailed and the
// menu takes invalid input.
func TestResolveDirectDial_DialledNumberResolvesUnderTenantScope(t *testing.T) {
	h := newFlowHarness(t)
	ours := h.createExtension(t, "1301")
	main := h.createFlow(t, "4530")
	require.NoError(t, h.publishCandidate(t, main.ID, graphDoc("main", map[string]string{
		"main": `{"kind":"menu","menu":{"prompt":"sound:press","timeout_s":5,"retries":0,"direct_dial":true,"options":{"9":"op"}}}`,
		"op":   gotoNode("extension", ours.Extension.ID.String()),
	})))

	other := identitydomain.Tenant{ID: shareddomain.NewTenantID(), Name: "Globex", Status: identitydomain.TenantActive, ResidencyZone: "EU"}
	require.NoError(t, h.identity.CreateTenant(context.Background(), other, 0))
	otherCtx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: other.ID, PrincipalID: shareddomain.NewPrincipalID()})
	_, err := h.svc.CreateExtension(otherCtx, ports.CreateExtensionCommand{TenantID: other.ID, Number: "1777", DisplayName: "Globex desk", DeviceType: domain.DeviceSIP})
	require.NoError(t, err)

	decision, err := h.svc.ResolveInbound(h.ctx, telephonyports.InboundRequest{
		TenantID: h.tenant, CallID: shareddomain.NewCallID(),
		SourceEndpoint: domain.TrunkEndpointIdentifier(shareddomain.NewTrunkID()), Dialled: "4530",
	})
	require.NoError(t, err)
	require.NotNil(t, decision.Flow, "the number enters the direct-dial flow")
	dial := func(number string) (telephonyports.IVRResolution, error) {
		return decision.Flow.Resolve(h.ctx, telephonyports.IVRTarget{Kind: "extension_number", Ref: number})
	}

	t.Run("the tenant's own number rings its extension", func(t *testing.T) {
		res, err := dial("1301")
		require.NoError(t, err)
		require.NotNil(t, res.Destination)
		require.NotNil(t, res.Destination.ExtensionID)
		assert.Equal(t, ours.Extension.ID, *res.Destination.ExtensionID)
		assert.NotEmpty(t, res.Destination.EndpointURI)
		assert.Nil(t, res.Flow)
		assert.Empty(t, res.Refused)
	})
	t.Run("an unknown number and another tenant's number are not found alike", func(t *testing.T) {
		_, absentErr := dial("1999")
		require.Error(t, absentErr)
		res, foreignErr := dial("1777")
		require.Error(t, foreignErr, "another tenant's extension is invisible under RLS")
		assert.Nil(t, res.Destination)
		assert.NotContains(t, foreignErr.Error(), "Globex")
		assert.ErrorIs(t, absentErr, ports.ErrNotFound)
		assert.ErrorIs(t, foreignErr, ports.ErrNotFound)
	})
}
