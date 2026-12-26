package application_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"atsap-api/internal/identity/application"
	"atsap-api/internal/identity/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// TestSeesTenantCalls is the D-88 role rule as one table: administrators
// and supervisors see the tenant's calls, everyone else only their own
// (calls-role-scoping design D1).
func TestSeesTenantCalls(t *testing.T) {
	for _, tt := range []struct {
		name  string
		roles []string
		want  bool
	}{
		{"tenant admin", []string{"TENANT_ADMIN"}, true},
		{"platform admin", []string{"PLATFORM_ADMIN"}, true},
		{"supervisor", []string{"SUPERVISOR"}, true},
		{"agent and supervisor", []string{"AGENT", "SUPERVISOR"}, true},
		{"agent", []string{"AGENT"}, false},
		{"no roles", nil, false},
		{"unknown role", []string{"OPERATOR"}, false},
		{"case matters", []string{"tenant_admin"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tc := &ports.TenantContext{TenantID: shareddomain.NewTenantID(), PrincipalID: shareddomain.NewPrincipalID(), Roles: tt.roles}
			assert.Equal(t, tt.want, application.SeesTenantCalls(tc))
		})
	}
	assert.False(t, application.SeesTenantCalls(nil), "no identity sees nothing")
}
