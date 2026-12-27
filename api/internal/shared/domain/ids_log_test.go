package domain_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/shared/domain"
)

// pbx-queues task 3.7 gate: the JSON log handler printed a TenantID as a
// byte array ("tenant_id":[189,85,...]) because slog's JSON handler
// marshals a [16]byte rather than calling String. Every shared ID logs
// its canonical string form.
func TestIDs_LogAsTheirCanonicalString(t *testing.T) {
	u := uuid.MustParse("bd55a1e2-0000-4000-8000-000000000001")
	ids := map[string]any{
		"tenant_id":      domain.TenantID(u),
		"call_id":        domain.CallID(u),
		"participant_id": domain.ParticipantID(u),
		"principal_id":   domain.PrincipalID(u),
		"api_key_id":     domain.APIKeyID(u),
		"extension_id":   domain.ExtensionID(u),
		"trunk_id":       domain.TrunkID(u),
		"route_id":       domain.RouteID(u),
		"flow_id":        domain.FlowID(u),
	}
	for key, id := range ids {
		var buf bytes.Buffer
		slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", key, id)
		var line map[string]any
		require.NoError(t, json.Unmarshal(buf.Bytes(), &line))
		assert.Equal(t, u.String(), line[key], "%s logs as a string: %s", key, buf.String())
	}
}
