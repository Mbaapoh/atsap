package application_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"atsap-api/internal/identity/application"
	"atsap-api/internal/identity/domain"
)

// grants reports whether role holds action through the default table,
// verbatim or through the wildcard.
func grants(role, action string) bool {
	for _, perm := range application.DefaultPermissions[role] {
		if perm == action || perm == domain.Wildcard {
			return true
		}
	}
	return false
}

// pbx-queues design D10: the agent and queue actions and their default
// roles. TENANT_ADMIN holds queue write and agent manage through its
// wildcard; SUPERVISOR has no force (that comes with pbx-supervision).
func TestDefaultPermissions_AgentAndQueueActions(t *testing.T) {
	cases := []struct {
		role, action string
		want         bool
	}{
		{"AGENT", "pbx.agent.self", true},
		{"SUPERVISOR", "pbx.agent.self", true},
		{"SUPERVISOR", "pbx.queue.read", true},
		{"AGENT", "pbx.queue.read", false},
		{"AGENT", "pbx.queue.write", false},
		{"AGENT", "pbx.agent.manage", false},
		{"SUPERVISOR", "pbx.queue.write", false},
		{"SUPERVISOR", "pbx.agent.manage", false},
		{"TENANT_ADMIN", "pbx.queue.write", true},
		{"TENANT_ADMIN", "pbx.agent.manage", true},
		{"TENANT_ADMIN", "pbx.queue.read", true},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, grants(c.role, c.action), "%s holds %s", c.role, c.action)
	}
	assert.Contains(t, application.DefaultPermissions["AGENT"], "pbx.agent.self", "listed verbatim, not only via a wildcard")
	assert.Contains(t, application.DefaultPermissions["SUPERVISOR"], "pbx.queue.read")
}
