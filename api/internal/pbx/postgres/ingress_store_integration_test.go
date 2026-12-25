//go:build integration

package postgres_test

import (
	"context"
	"io"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbxdomain "atsap-api/internal/pbx/domain"
	pbxingress "atsap-api/internal/pbx/ingress"
	pbxpostgres "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// D-77 across two tenants, through the real store and the attributor: two
// tenants' trunks recognise one carrier address; each tenant's number
// reaches that tenant's trunk; a number in both is refused.
func TestIngressStore_AttributesAcrossTenants(t *testing.T) {
	h := newStore(t)
	numbers := pbxpostgres.NewInboundNumberStore()
	extA := newExtension(h.tenantA, "1000", "Alice", pbxdomain.DeviceSIP)
	require.NoError(t, h.insert(t, extA))
	extB := newExtension(h.tenantB, "1000", "Bob", pbxdomain.DeviceSIP)
	require.NoError(t, h.insert(t, extB))

	trA := newTrunk(h.tenantA)
	trA.ResolvedAddresses = []netip.Addr{netip.MustParseAddr("203.0.113.10")}
	h.insertTrunk(t, trA)
	trB := newTrunk(h.tenantB)
	trB.InboundAddresses = []netip.Prefix{netip.MustParsePrefix("203.0.113.0/28")}
	h.insertTrunk(t, trB)

	for _, n := range []pbxdomain.InboundNumber{
		{ID: uuid.New(), TenantID: h.tenantA, Number: pbxdomain.NormalizeDialled("+442071230001"), ExtensionID: extA.ID},
		{ID: uuid.New(), TenantID: h.tenantB, Number: pbxdomain.NormalizeDialled("+442071230002"), ExtensionID: extB.ID},
		{ID: uuid.New(), TenantID: h.tenantA, Number: pbxdomain.NormalizeDialled("+442071230009"), ExtensionID: extA.ID},
		{ID: uuid.New(), TenantID: h.tenantB, Number: pbxdomain.NormalizeDialled("+442071230009"), ExtensionID: extB.ID},
	} {
		require.NoError(t, h.run(n.TenantID, func(ctx context.Context, tx pgx.Tx) error { return numbers.Insert(ctx, tx, n) }))
	}

	attributor := pbxingress.NewAttributor(pbxpostgres.NewIngressStore(h.pool), slog.New(slog.NewTextHandler(io.Discard, nil)))
	attribute := func(dialled string) telephonyports.Attribution {
		t.Helper()
		got, err := attributor.Attribute(context.Background(), telephonyports.AttributionRequest{
			SourceEndpoint: pbxdomain.CarrierIngressEndpoint, SourceAddress: "203.0.113.10:5060", Dialled: dialled,
		})
		require.NoError(t, err)
		return got
	}

	got := attribute("+442071230001")
	assert.Equal(t, h.tenantA, got.TenantID)
	assert.Equal(t, pbxdomain.TrunkEndpointIdentifier(trA.ID), got.SourceEndpoint)
	got = attribute("+442071230002")
	assert.Equal(t, h.tenantB, got.TenantID)
	assert.Equal(t, pbxdomain.TrunkEndpointIdentifier(trB.ID), got.SourceEndpoint)
	assert.True(t, attribute("+442071230009").Refused, "a number in both tenants is refused")
	assert.True(t, attribute("+442071239999").Refused, "a number in neither")
}

// Scenario (pbx-core/call-flows): "Open hours ring the open destination"
// needs the carrier's call to a flow's DID to reach the tenant at all. A
// flow's number is a DID of its tenant (CreateFlow refuses one that is
// already an inbound number), so the shared ingress (D-77) attributes it
// exactly as it does an inbound number: to the one trunk recognising the
// source whose tenant has the number as a flow, and refused when another
// tenant behind the same address has it too. Found by the slice-1 e2e
// TestIVR_CarrierCallThroughConvertedV1Flow, which was refused 404 with
// "arriving call without a tenant".
func TestIngressStore_AttributesAFlowNumber(t *testing.T) {
	h := newStore(t)
	flows := pbxpostgres.NewFlowStore()
	numbers := pbxpostgres.NewInboundNumberStore()
	extA := newExtension(h.tenantA, "1000", "Alice", pbxdomain.DeviceSIP)
	require.NoError(t, h.insert(t, extA))
	extB := newExtension(h.tenantB, "1000", "Bob", pbxdomain.DeviceSIP)
	require.NoError(t, h.insert(t, extB))

	trA := newTrunk(h.tenantA)
	trA.ResolvedAddresses = []netip.Addr{netip.MustParseAddr("203.0.113.10")}
	h.insertTrunk(t, trA)
	trB := newTrunk(h.tenantB)
	trB.InboundAddresses = []netip.Prefix{netip.MustParsePrefix("203.0.113.0/28")}
	h.insertTrunk(t, trB)

	now := time.Now().UTC()
	principal := shareddomain.NewPrincipalID()
	createFlow := func(tenant shareddomain.TenantID, number string, open shareddomain.ExtensionID) {
		t.Helper()
		flow := pbxdomain.Flow{ID: shareddomain.NewFlowID(), TenantID: tenant, Number: pbxdomain.NormalizeFlowNumber(number),
			Name: "Main", ActiveVersion: 1, CreatedAt: now, UpdatedAt: now}
		v1 := pbxdomain.FlowVersion{FlowID: flow.ID, Version: 1, PublishedAt: now, PublishedBy: principal,
			Graph: mustGraph(t, pbxdomain.FlowConfig{OpenExtensionID: &open})}
		require.NoError(t, h.run(tenant, func(ctx context.Context, tx pgx.Tx) error { return flows.Create(ctx, tx, tenant, flow, v1) }))
	}
	createFlow(h.tenantA, "+442071240001", extA.ID)
	// One number: a flow in A, an inbound number in B, both behind the
	// same carrier address.
	createFlow(h.tenantA, "+442071240009", extA.ID)
	require.NoError(t, h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		return numbers.Insert(ctx, tx, pbxdomain.InboundNumber{ID: uuid.New(), TenantID: h.tenantB,
			Number: pbxdomain.NormalizeDialled("+442071240009"), ExtensionID: extB.ID})
	}))

	attributor := pbxingress.NewAttributor(pbxpostgres.NewIngressStore(h.pool), slog.New(slog.NewTextHandler(io.Discard, nil)))
	attribute := func(dialled string) telephonyports.Attribution {
		t.Helper()
		got, err := attributor.Attribute(context.Background(), telephonyports.AttributionRequest{
			SourceEndpoint: pbxdomain.CarrierIngressEndpoint, SourceAddress: "203.0.113.10:5060", Dialled: dialled,
		})
		require.NoError(t, err)
		return got
	}

	got := attribute("+442071240001")
	assert.False(t, got.Refused, "a carrier call to a flow's DID is attributed, not refused")
	assert.Equal(t, h.tenantA, got.TenantID, "to the tenant that has the flow")
	assert.Equal(t, pbxdomain.TrunkEndpointIdentifier(trA.ID), got.SourceEndpoint, "through that tenant's trunk")
	assert.True(t, attribute("+442071240009").Refused, "a flow in one tenant and an inbound number in another is refused, never guessed")
}
