package ports_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/ports"
)

// flow-number-refusal 1.1 (design D2): the typed refusal still satisfies
// errors.Is(ErrInboundNumberTaken), so existing callers keep working, and
// errors.As recovers the number and its holder through wrapping.
func TestNumberTakenError_IsInboundNumberTakenAndCarriesKind(t *testing.T) {
	err := fmt.Errorf("create: %w", &ports.NumberTakenError{Number: "4420", UsedBy: ports.NumberHeldByInboundNumber})

	assert.ErrorIs(t, err, ports.ErrInboundNumberTaken)
	var taken *ports.NumberTakenError
	require.True(t, errors.As(err, &taken))
	assert.Equal(t, "4420", taken.Number)
	assert.Equal(t, ports.NumberHeldByInboundNumber, taken.UsedBy)
	assert.Contains(t, err.Error(), "inbound_number")
	assert.Equal(t, "flow", string(ports.NumberHeldByFlow))
	assert.Equal(t, "inbound_number", string(ports.NumberHeldByInboundNumber))
}
