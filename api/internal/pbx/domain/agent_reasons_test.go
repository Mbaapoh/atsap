package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"atsap-api/internal/pbx/domain"
)

// The system reasons this change sets are listed with a label, and are
// never selectable by a person (LLD-03 §3.1.1 catalogue).
func TestSystemReasons_LabelledAndNeverSelectable(t *testing.T) {
	codes := map[string]bool{}
	for _, r := range domain.SystemReasons {
		codes[r.Code] = true
		assert.NotEmpty(t, r.Label, r.Code)
		label, ok := domain.SystemReasonLabel(r.Code)
		assert.True(t, ok)
		assert.Equal(t, r.Label, label)
		assert.True(t, domain.IsSystemReason(r.Code))
	}
	assert.Equal(t, map[string]bool{domain.ReasonLogin: true, domain.ReasonMissed: true, domain.ReasonOffline: true}, codes)

	_, ok := domain.SystemReasonLabel("LUNCH")
	assert.False(t, ok)
	assert.False(t, domain.IsSystemReason("LUNCH"))
}

// The policy the service hands NextAgentState marks the system reasons as
// such, so a person can never pick one even if a tenant code collided.
func TestAgentPolicyReasons_TenantCodesThenSystem(t *testing.T) {
	got := domain.PolicyReasons([]domain.AgentReason{{Code: "LUNCH", Enabled: true}, {Code: "OLD"}})
	assert.Contains(t, got, domain.AgentReason{Code: "LUNCH", Enabled: true})
	assert.Contains(t, got, domain.AgentReason{Code: "OLD"})
	for _, r := range domain.SystemReasons {
		assert.Contains(t, got, domain.AgentReason{Code: r.Code, Enabled: true, System: true})
	}
}
