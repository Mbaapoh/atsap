//go:build integration

package application_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// A desk phone dialling out is screened like click-to-call (2.4
// follow-up, owner-approved): its extension's outbound class, the
// tenant's fraud guard, and the spend its trunk leg costs.

func withDeskPhoneFraudGuard(h *inboundHarness) {
	h.svc = h.svc.WithFraudGuard(pbxpg.NewOutboundPolicyStore(), pbxpg.NewSpendStore(), pbxpg.NewAttemptStore(), nil)
}

func routeDeskPhone(t *testing.T, h *inboundHarness, ext shareddomain.ExtensionID, dialled string, callID shareddomain.CallID) telephonyports.InboundDecision {
	t.Helper()
	phone := extSource(ext)
	decision, err := h.svc.ResolveInbound(context.Background(), telephonyports.InboundRequest{
		TenantID: h.tenant, CallID: callID, SourceEndpoint: phone, Dialled: dialled, CallerNumber: phone,
	})
	require.NoError(t, err)
	return decision
}

func TestRouter_DeskPhoneOutboundClassRefused(t *testing.T) {
	h := newInboundHarness(t)
	national, err := h.svc.CreateExtension(h.ctx, ports.CreateExtensionCommand{
		TenantID: h.tenant, Number: "1010", DisplayName: "National", DeviceType: domain.DeviceSIP,
	})
	require.NoError(t, err)
	trunk := h.createTrunk(t, "carrier", "203.0.113.10", 30)
	h.createRoute(t, "+44", trunk.ID, 1)
	h.createRoute(t, "44", trunk.ID, 1)

	refused := routeDeskPhone(t, h, national.Extension.ID, "+442071234567", shareddomain.NewCallID())
	assert.Equal(t, telephonyports.RefusalForbidden, refused.Refuse, "a NATIONAL phone cannot dial international form")
	assert.Zero(t, liveTrialLegs(t, h.harness), "no channel is reserved")

	allowed := routeDeskPhone(t, h, national.Extension.ID, "442071234567", shareddomain.NewCallID())
	assert.Equal(t, telephonyports.RefusalNone, allowed.Refuse, "national form is within its class")
}

func TestRouter_DeskPhoneFraudGuardRefuses(t *testing.T) {
	h := newInboundHarness(t)
	withDeskPhoneFraudGuard(h)
	alice := h.createExtension(t, "1001")
	trunk := h.createTrunk(t, "carrier", "203.0.113.10", 30)
	h.createRoute(t, "+44", trunk.ID, 1)
	h.createRoute(t, "11", trunk.ID, 1)
	setPolicy := func(p domain.OutboundPolicy) {
		require.NoError(t, h.svc.SetOutboundPolicy(h.ctx, ports.SetOutboundPolicyCommand{TenantID: h.tenant, Policy: p}))
	}

	blocked := domain.DefaultOutboundPolicy()
	blocked.BlockedPrefixes = []string{"+44"}
	setPolicy(blocked)
	decision := routeDeskPhone(t, h, alice.Extension.ID, "+442071234567", shareddomain.NewCallID())
	assert.Equal(t, telephonyports.RefusalForbidden, decision.Refuse, "a blocked prefix is refused")

	setPolicy(domain.DefaultOutboundPolicy())
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tenant_outbound_policies SET suspended=true, suspended_at=now(), suspended_reason='manual' WHERE tenant_id=$1`, h.tenant.String())
		return err
	}))
	decision = routeDeskPhone(t, h, alice.Extension.ID, "+442071234567", shareddomain.NewCallID())
	assert.Equal(t, telephonyports.RefusalForbidden, decision.Refuse, "a suspended tenant is refused")
	assert.Zero(t, liveTrialLegs(t, h.harness), "no channel is reserved for a refusal")

	emergency := routeDeskPhone(t, h, alice.Extension.ID, "112", shareddomain.NewCallID())
	assert.Equal(t, telephonyports.RefusalNone, emergency.Refuse, "emergency is placed while suspended (AC-08.3)")
	assert.True(t, emergency.BypassScreening)
}

func TestRouter_DeskPhoneSpendIsRecorded(t *testing.T) {
	h := newInboundHarness(t)
	withDeskPhoneFraudGuard(h)
	alice := h.createExtension(t, "1001")
	trunk := h.createTrunk(t, "carrier", "203.0.113.10", 30)
	_, err := h.svc.CreateRoute(h.ctx, ports.CreateRouteCommand{
		TenantID: h.tenant, PrefixPattern: "+44", TrunkID: trunk.ID, Priority: 1, CostPerMinute: 60_000,
	})
	require.NoError(t, err)

	callID := shareddomain.NewCallID()
	decision := routeDeskPhone(t, h, alice.Extension.ID, "+442071234567", callID)
	require.Equal(t, telephonyports.RefusalNone, decision.Refuse)

	end := time.Now().UTC()
	started, legAnswered := end.Add(-3*time.Minute), end.Add(-time.Minute)
	h.calls.set(callID, func(o *ports.CallOutcome) {
		o.StartedAt, o.AnsweredAt, o.EndedAt, o.Ended = started, &legAnswered, &end, true
		o.Legs = []ports.LegOutcome{
			{EndpointURI: "PJSIP/" + extSource(alice.Extension.ID), AnsweredAt: &started, LeftAt: &end},
			{EndpointURI: decision.DestinationURI, AnsweredAt: &legAnswered, LeftAt: &end},
		}
	})

	var cost int64
	require.Eventually(t, func() bool {
		err := h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT COALESCE(SUM(cost_micros), 0) FROM tenant_spend_ledger`).Scan(&cost)
		})
		return err == nil && cost > 0
	}, 3*time.Second, 10*time.Millisecond, "a desk phone's carrier call is rated when it ends")
	assert.Equal(t, int64(60_000), cost, "one minute from the trunk leg's answer")
}
