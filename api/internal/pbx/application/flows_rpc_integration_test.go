//go:build integration

package application_test

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/pbx/rpc"
)

// Carry-over from the 3.3 review (task 3.4), scenario "A refused create is
// visible in the dialog": a CreateFlow whose graph is set but empty is a
// graph refusal naming what is missing (the entry), never the v1 wording
// "invalid extension". The console sends graphs from 3.4 on, so an empty
// one must not fall back to translating an absent v1 config. Runs the
// handler over the real service, so the wording is what the wire answers.
func TestCreateFlowRPC_EmptyGraphIsAGraphRefusalNotAnExtension(t *testing.T) {
	h := newFlowHarness(t)
	api := rpc.NewPbxHandler(h.svc)

	cases := []struct {
		name  string
		graph *atsapbxv1.FlowGraph
	}{
		{name: "no entry and no nodes", graph: &atsapbxv1.FlowGraph{}},
		{name: "an entry and no nodes", graph: &atsapbxv1.FlowGraph{Entry: "start"}},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			did := []string{"5550101", "5550102"}[i]
			_, err := api.CreateFlow(h.ctx, connect.NewRequest(&atsapbxv1.CreateFlowRequest{
				TenantId: h.tenant.String(), Number: did, Name: "Empty " + did, Graph: tc.graph,
			}))
			require.Error(t, err)
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
			assert.Contains(t, err.Error(), "flow entry is missing", "an empty graph is refused as a graph")
			assert.NotContains(t, err.Error(), "extension", "not the v1 wording")

			flows, err := h.svc.ListFlows(h.ctx, h.tenant)
			require.NoError(t, err)
			for _, f := range flows {
				assert.NotEqual(t, did, f.Number, "nothing was created")
			}
		})
	}
}
