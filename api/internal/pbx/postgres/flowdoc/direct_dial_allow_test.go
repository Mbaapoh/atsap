package flowdoc_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/postgres/flowdoc"
)

func TestFlowdoc_DirectDialAllowRoundTripAndOmitEmpty(t *testing.T) {
	g := domain.FlowGraph{
		SchemaVersion: flowdoc.SchemaV2,
		Entry:         "main",
		Nodes: map[domain.NodeID]domain.Node{
			"main": {
				Kind: domain.NodeMenu,
				Menu: &domain.MenuNode{
					Prompt:          "sound:welcome",
					TimeoutSeconds:  5,
					Retries:         2,
					DirectDial:      true,
					DirectDialAllow: []string{"100", "200-299"},
					Options:         map[string]domain.NodeID{"1": "bye"},
				},
			},
			"bye": {
				Kind:   domain.NodeHangup,
				Hangup: &domain.HangupNode{Reason: "normal"},
			},
		},
	}

	raw, err := flowdoc.Encode(g)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"direct_dial_allow":["100","200-299"]`)

	decoded, err := flowdoc.Decode(raw)
	require.NoError(t, err)
	assert.Equal(t, []string{"100", "200-299"}, decoded.Nodes["main"].Menu.DirectDialAllow)

	// Empty list omits the key for rollback compatibility with older binaries.
	g.Nodes["main"].Menu.DirectDialAllow = nil
	rawEmpty, err := flowdoc.Encode(g)
	require.NoError(t, err)
	assert.NotContains(t, string(rawEmpty), `"direct_dial_allow"`)

	decodedEmpty, err := flowdoc.Decode(rawEmpty)
	require.NoError(t, err)
	assert.Nil(t, decodedEmpty.Nodes["main"].Menu.DirectDialAllow)
}
