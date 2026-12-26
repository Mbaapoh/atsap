//go:build integration

package application_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
)

// Reason codes and agent settings behind the 1.5 RPCs: pbx.queue.write to
// change (audited), any member to list, the defaults until a settings row
// exists, and the LLD refusals.
func TestAgentAdmin_ReasonCodesAndSettings(t *testing.T) {
	h := newAgentHarness(t)
	_, adminCtx := h.member(t, "Admin", "TENANT_ADMIN")
	_, supCtx := h.member(t, "Sue", "SUPERVISOR")
	ana, anaCtx := h.member(t, "Ana Ndip", "AGENT")

	set, err := h.agents.GetAgentSettings(adminCtx, h.tenant)
	require.NoError(t, err)
	assert.Equal(t, ports.DefaultAgentSettings, set, "the defaults until a row exists")
	_, err = h.agents.GetAgentSettings(supCtx, h.tenant)
	require.NoError(t, err, "pbx.queue.read reads the settings")
	_, err = h.agents.GetAgentSettings(anaCtx, h.tenant)
	require.ErrorIs(t, err, identityports.ErrPermissionDenied)

	_, err = h.agents.UpdateAgentSettings(adminCtx, h.tenant, ports.AgentSettings{OfflineGraceSeconds: 5})
	var input *ports.InputError
	require.ErrorAs(t, err, &input)
	_, err = h.agents.UpdateAgentSettings(supCtx, h.tenant, ports.AgentSettings{OfflineGraceSeconds: 90})
	require.ErrorIs(t, err, identityports.ErrPermissionDenied)
	saved, err := h.agents.UpdateAgentSettings(adminCtx, h.tenant, ports.AgentSettings{LoginNotReady: true, OfflineGraceSeconds: 90})
	require.NoError(t, err)
	got, err := h.agents.GetAgentSettings(adminCtx, h.tenant)
	require.NoError(t, err)
	assert.Equal(t, saved, got)
	assert.Equal(t, 1, h.auditCount(t, "agent.settings_updated"))

	h.agent(t, ana) // seeds the five codes
	rc, err := h.agents.UpsertReasonCode(adminCtx, h.tenant, ports.ReasonCode{Code: "COACHING", Label: "Coaching", PhoneDigits: "6", IsDefault: true})
	require.NoError(t, err)
	assert.True(t, rc.Enabled)
	_, err = h.agents.UpsertReasonCode(adminCtx, h.tenant, ports.ReasonCode{Code: "BRIEFING", Label: "Briefing", PhoneDigits: "2"})
	var digits *ports.ReasonDigitsTakenError
	require.ErrorAs(t, err, &digits)
	assert.Equal(t, "LUNCH", digits.Code)
	_, err = h.agents.UpsertReasonCode(adminCtx, h.tenant, ports.ReasonCode{Code: domain.ReasonMissed, Label: "x"})
	require.ErrorIs(t, err, ports.ErrSystemReason)
	_, err = h.agents.UpsertReasonCode(adminCtx, h.tenant, ports.ReasonCode{Code: "lower", Label: "x"})
	require.ErrorAs(t, err, &input)
	assert.Equal(t, "Use capital letters, digits and _", input.Message)
	_, err = h.agents.UpsertReasonCode(anaCtx, h.tenant, ports.ReasonCode{Code: "MINE", Label: "x"})
	require.ErrorIs(t, err, identityports.ErrPermissionDenied)

	dis, err := h.agents.DisableReasonCode(adminCtx, h.tenant, "LUNCH")
	require.NoError(t, err)
	assert.False(t, dis.Enabled)
	_, err = h.agents.DisableReasonCode(adminCtx, h.tenant, "NOPE")
	require.ErrorIs(t, err, ports.ErrNotFound)
	_, err = h.agents.DisableReasonCode(adminCtx, h.tenant, domain.ReasonOffline)
	require.ErrorIs(t, err, ports.ErrSystemReason)
	assert.Equal(t, 1, h.auditCount(t, "agent.reason_code_saved"))
	assert.Equal(t, 1, h.auditCount(t, "agent.reason_code_disabled"))

	codes, err := h.agents.ListReasonCodes(anaCtx, h.tenant, true)
	require.NoError(t, err, "any member lists the codes")
	byCode := map[string]ports.ReasonCode{}
	for _, c := range codes {
		byCode[c.Code] = c
	}
	assert.False(t, byCode["LUNCH"].Enabled)
	assert.True(t, byCode["COACHING"].IsDefault)
	assert.False(t, byCode["BREAK"].IsDefault, "the default moved")
	assert.True(t, byCode[domain.ReasonMissed].System)

	for i := len(byCode) - len(domain.SystemReasons); i < domain.MaxReasonCodes; i++ {
		_, err := h.agents.UpsertReasonCode(adminCtx, h.tenant, ports.ReasonCode{Code: fmt.Sprintf("C%02d", i), Label: "x"})
		require.NoError(t, err)
	}
	_, err = h.agents.UpsertReasonCode(adminCtx, h.tenant, ports.ReasonCode{Code: "ONEMORE", Label: "x"})
	require.ErrorIs(t, err, ports.ErrReasonCodeLimit)
	_, err = h.agents.UpsertReasonCode(adminCtx, h.tenant, ports.ReasonCode{Code: "COACHING", Label: "Coaching 2"})
	require.NoError(t, err, "replacing an existing code is not a new one")
}
