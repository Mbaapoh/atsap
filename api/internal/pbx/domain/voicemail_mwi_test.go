package domain_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"atsap-api/internal/pbx/domain"
)

func TestMailboxMWIName_OpaqueHexFormat(t *testing.T) {
	id := uuid.MustParse("01234567-89ab-cdef-0123-456789abcdef")
	got := domain.MailboxMWIName(id)
	assert.Equal(t, "vm_0123456789abcdef0123456789abcdef", got)
	assert.True(t, strings.HasPrefix(got, "vm_"))
	assert.NotContains(t, got, "-")
	assert.Len(t, got, 3+32)
}
