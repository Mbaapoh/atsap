package domain_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/identity/domain"
)

// pbx-queues task 3.7 gate (the companion of shared/domain's
// TestIDs_LogAsTheirCanonicalString): slog's JSON handler marshals a
// [16]byte ID as an array, so every identity ID logs its canonical string
// form through LogValue.
func TestIdentityIDs_LogAsTheirCanonicalString(t *testing.T) {
	u := uuid.MustParse("bd55a1e2-0000-4000-8000-000000000002")
	ids := map[string]any{
		"user_id":              domain.UserID(u),
		"session_id":           domain.SessionID(u),
		"identity_provider_id": domain.IdentityProviderID(u),
	}
	for key, id := range ids {
		var buf bytes.Buffer
		slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", key, id)
		var line map[string]any
		require.NoError(t, json.Unmarshal(buf.Bytes(), &line))
		assert.Equal(t, u.String(), line[key], "%s logs as a string: %s", key, buf.String())
	}
}
