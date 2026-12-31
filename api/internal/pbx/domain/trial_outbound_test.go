package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"atsap-api/internal/pbx/domain"
)

// An unapproved trial's outbound routing (self-signup-google design D5).

func trunkRes(costs ...int64) domain.Resolution {
	res := domain.Resolution{Destination: domain.Destination{Kind: domain.DestinationTrunk}}
	for _, c := range costs {
		res.Candidates = append(res.Candidates, domain.TrunkRoute{Route: domain.CarrierRoute{CostPerMinute: c}})
	}
	return res
}

func TestTrialOutbound_InternationalRefused(t *testing.T) {
	got, refused := domain.TrialOutboundCandidates(trunkRes(0), "+447700900123")
	assert.True(t, refused, "an international number is refused even over a free route")
	assert.Empty(t, got)
}

func TestTrialOutbound_PaidRouteRefused(t *testing.T) {
	_, refused := domain.TrialOutboundCandidates(trunkRes(1500), "0612345678")
	assert.True(t, refused)
}

func TestTrialOutbound_FreeRouteKeptPaidSkipped(t *testing.T) {
	got, refused := domain.TrialOutboundCandidates(trunkRes(1500, 0, 20, 0), "0612345678")
	assert.False(t, refused)
	assert.Len(t, got, 2, "only the free routes remain, best first")
	for _, c := range got {
		assert.Zero(t, c.Route.CostPerMinute)
	}
}

func TestTrialOutbound_InternalAndEmergencyExempt(t *testing.T) {
	internal := domain.Resolution{Destination: domain.Destination{Kind: domain.DestinationExtension}}
	_, refused := domain.TrialOutboundCandidates(internal, "+447700900123")
	assert.False(t, refused, "an extension is never refused")

	emergency := trunkRes(1500)
	emergency.Emergency = true
	got, refused := domain.TrialOutboundCandidates(emergency, "+44999")
	assert.False(t, refused, "emergency is never refused (AC-08.3)")
	assert.Equal(t, emergency.Candidates, got, "and keeps every route, paid ones included")
}
