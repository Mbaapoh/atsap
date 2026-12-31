package ports_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/ports"
)

// Telephony's own suites, and a binary without identity, run with no
// tenant capped (self-signup-google design D6).
func TestNoTenantCallLimit_CapsNoTenant(t *testing.T) {
	n, err := ports.NoTenantCallLimit{}.MaxConcurrentCalls(context.Background(), shareddomain.NewTenantID())
	require.NoError(t, err)
	require.Zero(t, n)
}
