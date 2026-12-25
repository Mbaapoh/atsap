package postgres

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

// everyNodeKind is a v2 graph using every node kind and every optional
// field, so the round trip proves no field is dropped.
func everyNodeKind() domain.FlowGraph {
	return domain.FlowGraph{SchemaVersion: 2, Entry: "hours", Nodes: map[domain.NodeID]domain.Node{
		"hours": {Kind: domain.NodeSchedule, Schedule: &domain.ScheduleNode{ScheduleID: "sch-1", Open: "menu", Closed: "bye", Holiday: "closed-msg"}},
		"menu": {Kind: domain.NodeMenu, Menu: &domain.MenuNode{Prompt: "sound:welcome", TimeoutSeconds: 9, Retries: 3,
			Options: map[string]domain.NodeID{"1": "sales", "*": "hours", "#": "bye"}, DirectDial: true, NoInput: "bye", Invalid: "closed-msg"}},
		"closed-msg": {Kind: domain.NodePlay, Play: &domain.PlayNode{Prompt: "sound:closed", Next: "bye"}},
		"sales":      {Kind: domain.NodeGoto, Goto: &domain.GotoNode{Destination: domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: "e-1"}}},
		"bye":        {Kind: domain.NodeHangup, Hangup: &domain.HangupNode{Reason: "closed"}},
	}}
}

func TestFlowGraphJSON_RoundTripsEveryNodeKind(t *testing.T) {
	g := everyNodeKind()
	raw, err := encodeFlowGraph(g)
	require.NoError(t, err)
	got, err := decodeFlowGraph(raw)
	require.NoError(t, err)
	assert.Equal(t, g, got)

	again, err := encodeFlowGraph(got)
	require.NoError(t, err)
	assert.Equal(t, string(raw), string(again), "the encoding is stable")
}

func TestFlowGraphJSON_ExplicitFieldNames(t *testing.T) {
	raw, err := encodeFlowGraph(everyNodeKind())
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))
	assert.EqualValues(t, 2, doc["schema_version"])
	assert.Equal(t, "hours", doc["entry"])
	nodes := doc["nodes"].(map[string]any)
	menu := nodes["menu"].(map[string]any)
	assert.Equal(t, "menu", menu["kind"])
	assert.Equal(t, map[string]any{
		"prompt": "sound:welcome", "timeout_s": 9.0, "retries": 3.0,
		"options":     map[string]any{"1": "sales", "*": "hours", "#": "bye"},
		"direct_dial": true, "no_input": "bye", "invalid": "closed-msg",
	}, menu["menu"])
	assert.Equal(t, map[string]any{"schedule_id": "sch-1", "open": "menu", "closed": "bye", "holiday": "closed-msg"},
		nodes["hours"].(map[string]any)["schedule"])
	assert.Equal(t, map[string]any{"prompt": "sound:closed", "next": "bye"}, nodes["closed-msg"].(map[string]any)["play"])
	assert.Equal(t, map[string]any{"destination": map[string]any{"kind": "extension", "ref": "e-1"}},
		nodes["sales"].(map[string]any)["goto"])
	assert.Equal(t, map[string]any{"reason": "closed"}, nodes["bye"].(map[string]any)["hangup"])
}

func TestFlowGraphJSON_DecodeRefusals(t *testing.T) {
	for name, raw := range map[string]string{
		"unknown document version": `{"schema_version":3,"entry":"a","nodes":{"a":{"kind":"hangup","hangup":{"reason":"x"}}}}`,
		"missing document version": `{"entry":"a","nodes":{"a":{"kind":"hangup","hangup":{"reason":"x"}}}}`,
		"unknown field":            `{"schema_version":2,"entry":"a","colour":"red","nodes":{"a":{"kind":"hangup","hangup":{"reason":"x"}}}}`,
		"kind without payload":     `{"schema_version":2,"entry":"a","nodes":{"a":{"kind":"menu"}}}`,
		"payload of another kind":  `{"schema_version":2,"entry":"a","nodes":{"a":{"kind":"hangup","hangup":{"reason":"x"},"play":{"prompt":"p","next":"a"}}}}`,
		"unknown kind":             `{"schema_version":2,"entry":"a","nodes":{"a":{"kind":"script"}}}`,
		"not an object":            `[]`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := decodeFlowGraph([]byte(raw))
			assert.Error(t, err)
		})
	}
}

func TestFlowGraphJSON_EncodeRefusesAnotherVersion(t *testing.T) {
	g := everyNodeKind()
	g.SchemaVersion = 3
	_, err := encodeFlowGraph(g)
	assert.Error(t, err)
}

func TestRevisionGraph_RefusesUnknownSchemaVersion(t *testing.T) {
	_, err := revisionGraph(3, []byte(`{"schema_version":3}`), domain.FlowConfig{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "schema version 3")
}
