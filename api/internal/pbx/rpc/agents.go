package rpc

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
)

// The agent RPCs (pbx-queues task 1.2c) are the frozen contract the
// console builds against while the backend is written. Each answers
// UNIMPLEMENTED until task 1.5 implements it over AgentService; the wire
// test in queues_handler_test.go flips with them.
var errAgentsNotYet = errors.New("not implemented yet")

func agentsNotYet() error {
	return connect.NewError(connect.CodeUnimplemented, errAgentsNotYet)
}

func (h *PbxHandler) LoginAgent(context.Context, *connect.Request[atsapbxv1.LoginAgentRequest]) (*connect.Response[atsapbxv1.LoginAgentResponse], error) {
	return nil, agentsNotYet()
}

func (h *PbxHandler) LogoutAgent(context.Context, *connect.Request[atsapbxv1.LogoutAgentRequest]) (*connect.Response[atsapbxv1.LogoutAgentResponse], error) {
	return nil, agentsNotYet()
}

func (h *PbxHandler) SetAgentState(context.Context, *connect.Request[atsapbxv1.SetAgentStateRequest]) (*connect.Response[atsapbxv1.SetAgentStateResponse], error) {
	return nil, agentsNotYet()
}

func (h *PbxHandler) FinishWrapUp(context.Context, *connect.Request[atsapbxv1.FinishWrapUpRequest]) (*connect.Response[atsapbxv1.FinishWrapUpResponse], error) {
	return nil, agentsNotYet()
}

func (h *PbxHandler) GetMyAgent(context.Context, *connect.Request[atsapbxv1.GetMyAgentRequest]) (*connect.Response[atsapbxv1.GetMyAgentResponse], error) {
	return nil, agentsNotYet()
}

func (h *PbxHandler) ListReasonCodes(context.Context, *connect.Request[atsapbxv1.ListReasonCodesRequest]) (*connect.Response[atsapbxv1.ListReasonCodesResponse], error) {
	return nil, agentsNotYet()
}

func (h *PbxHandler) UpsertReasonCode(context.Context, *connect.Request[atsapbxv1.UpsertReasonCodeRequest]) (*connect.Response[atsapbxv1.UpsertReasonCodeResponse], error) {
	return nil, agentsNotYet()
}

func (h *PbxHandler) DisableReasonCode(context.Context, *connect.Request[atsapbxv1.DisableReasonCodeRequest]) (*connect.Response[atsapbxv1.DisableReasonCodeResponse], error) {
	return nil, agentsNotYet()
}

func (h *PbxHandler) UpdateAgentSettings(context.Context, *connect.Request[atsapbxv1.UpdateAgentSettingsRequest]) (*connect.Response[atsapbxv1.UpdateAgentSettingsResponse], error) {
	return nil, agentsNotYet()
}

func (h *PbxHandler) GetAgentSettings(context.Context, *connect.Request[atsapbxv1.GetAgentSettingsRequest]) (*connect.Response[atsapbxv1.GetAgentSettingsResponse], error) {
	return nil, agentsNotYet()
}
