package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"atsap-api/internal/pbx/domain"
)

func TestTenantTakesNewCalls(t *testing.T) {
	for status, want := range map[string]bool{
		"ACTIVE": true, "SUSPENDED": false, "DELETED": false, "": false, "active": false,
	} {
		assert.Equal(t, want, domain.TenantTakesNewCalls(status), "status %q", status)
	}
}
