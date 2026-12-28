package application_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"atsap-api/internal/identity/application"
)

// pbx-voicemail design D9 (task 1.3): pbx.self.voicemail lets an agent or
// supervisor manage the mailbox of an extension they own; read_any and
// write are TENANT_ADMIN's, through its wildcard.
func TestDefaultPermissions_VoicemailActions(t *testing.T) {
	cases := []struct {
		role, action string
		want         bool
	}{
		{"AGENT", "pbx.self.voicemail", true},
		{"SUPERVISOR", "pbx.self.voicemail", true},
		{"AGENT", "pbx.voicemail.read_any", false},
		{"AGENT", "pbx.voicemail.write", false},
		{"SUPERVISOR", "pbx.voicemail.read_any", false},
		{"SUPERVISOR", "pbx.voicemail.write", false},
		{"TENANT_ADMIN", "pbx.self.voicemail", true},
		{"TENANT_ADMIN", "pbx.voicemail.read_any", true},
		{"TENANT_ADMIN", "pbx.voicemail.write", true},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, grants(c.role, c.action), "%s holds %s", c.role, c.action)
	}
	assert.Contains(t, application.DefaultPermissions["AGENT"], "pbx.self.voicemail", "listed verbatim, not only via a wildcard")
	assert.Contains(t, application.DefaultPermissions["SUPERVISOR"], "pbx.self.voicemail")
}
