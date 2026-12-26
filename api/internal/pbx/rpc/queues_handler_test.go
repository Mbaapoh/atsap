package rpc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/genproto/atsapbx/v1/atsapbxv1connect"
)

// TestAgentContract_EveryRPCIsMountedAndUnimplemented is the contract-shape
// wire test of pbx-queues task 1.2c: each agent RPC is reachable through
// the generated client at its public procedure path, over HTTP, and
// answers UNIMPLEMENTED (not NOT_FOUND for an unknown route) until task
// 1.5 implements it. Task 1.5 replaces each case with its real behaviour.
func TestAgentContract_EveryRPCIsMountedAndUnimplemented(t *testing.T) {
	e := newEnv(t)
	mux := http.NewServeMux()
	mux.Handle(atsapbxv1connect.NewPbxServiceHandler(e.h))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client := atsapbxv1connect.NewPbxServiceClient(srv.Client(), srv.URL)
	ctx := context.Background()
	tenant := e.tenant.String()

	calls := map[string]func() error{
		"LoginAgent": func() error {
			_, err := client.LoginAgent(ctx, connect.NewRequest(&atsapbxv1.LoginAgentRequest{TenantId: tenant}))
			return err
		},
		"LogoutAgent": func() error {
			_, err := client.LogoutAgent(ctx, connect.NewRequest(&atsapbxv1.LogoutAgentRequest{TenantId: tenant}))
			return err
		},
		"SetAgentState": func() error {
			v := int64(3)
			_, err := client.SetAgentState(ctx, connect.NewRequest(&atsapbxv1.SetAgentStateRequest{
				TenantId: tenant, State: atsapbxv1.AgentState_AGENT_STATE_NOT_READY, ReasonCode: "LUNCH", ExpectedVersion: &v,
			}))
			return err
		},
		"FinishWrapUp": func() error {
			_, err := client.FinishWrapUp(ctx, connect.NewRequest(&atsapbxv1.FinishWrapUpRequest{TenantId: tenant}))
			return err
		},
		"GetMyAgent": func() error {
			_, err := client.GetMyAgent(ctx, connect.NewRequest(&atsapbxv1.GetMyAgentRequest{TenantId: tenant}))
			return err
		},
		"ListReasonCodes": func() error {
			_, err := client.ListReasonCodes(ctx, connect.NewRequest(&atsapbxv1.ListReasonCodesRequest{TenantId: tenant, IncludeSystem: true}))
			return err
		},
		"UpsertReasonCode": func() error {
			_, err := client.UpsertReasonCode(ctx, connect.NewRequest(&atsapbxv1.UpsertReasonCodeRequest{
				TenantId: tenant, Code: "COACHING", Label: "Coaching", PhoneDigits: "6",
			}))
			return err
		},
		"DisableReasonCode": func() error {
			_, err := client.DisableReasonCode(ctx, connect.NewRequest(&atsapbxv1.DisableReasonCodeRequest{TenantId: tenant, Code: "LUNCH"}))
			return err
		},
		"UpdateAgentSettings": func() error {
			_, err := client.UpdateAgentSettings(ctx, connect.NewRequest(&atsapbxv1.UpdateAgentSettingsRequest{
				TenantId: tenant, LoginState: atsapbxv1.AgentLoginState_AGENT_LOGIN_STATE_READY, OfflineGraceSeconds: 60,
			}))
			return err
		},
		"GetAgentSettings": func() error {
			_, err := client.GetAgentSettings(ctx, connect.NewRequest(&atsapbxv1.GetAgentSettingsRequest{TenantId: tenant}))
			return err
		},
	}

	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			err := call()
			require.Error(t, err)
			assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err),
				"%s must be mounted and answer UNIMPLEMENTED until task 1.5", name)
		})
	}
	assert.Len(t, calls, 10, "the 1.2c contract has ten agent RPCs")
}
