package rpc_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/genproto/atsapbx/v1/atsapbxv1connect"
	identityapp "atsap-api/internal/identity/application"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	"atsap-api/internal/pbx/rpc"
	shareddomain "atsap-api/internal/shared/domain"
)

// fakeAgents is the AgentService behind the agent RPCs: it returns view
// (or err) and records what it was asked.
type fakeAgents struct {
	view     ports.AgentView
	codes    []ports.ReasonCode
	settings ports.AgentSettings
	err      error

	tenant        shareddomain.TenantID
	extensionID   string
	target        shareddomain.PrincipalID
	cmd           ports.SetAgentStateCommand
	includeSystem bool
	upserted      ports.ReasonCode
	disabled      string
	updated       ports.AgentSettings
	called        string
}

func (f *fakeAgents) LoginAgent(_ context.Context, tenant shareddomain.TenantID, ext string) (ports.AgentView, error) {
	f.called, f.tenant, f.extensionID = "LoginAgent", tenant, ext
	return f.view, f.err
}

func (f *fakeAgents) LogoutAgent(_ context.Context, tenant shareddomain.TenantID, target shareddomain.PrincipalID) (ports.AgentView, error) {
	f.called, f.tenant, f.target = "LogoutAgent", tenant, target
	return f.view, f.err
}

func (f *fakeAgents) SetAgentState(_ context.Context, cmd ports.SetAgentStateCommand) (ports.AgentView, error) {
	f.called, f.tenant, f.cmd = "SetAgentState", cmd.TenantID, cmd
	return f.view, f.err
}

func (f *fakeAgents) FinishWrapUp(_ context.Context, tenant shareddomain.TenantID) (ports.AgentView, error) {
	f.called, f.tenant = "FinishWrapUp", tenant
	return f.view, f.err
}

func (f *fakeAgents) GetMyAgent(_ context.Context, tenant shareddomain.TenantID) (ports.AgentView, error) {
	f.called, f.tenant = "GetMyAgent", tenant
	return f.view, f.err
}

func (f *fakeAgents) ListReasonCodes(_ context.Context, tenant shareddomain.TenantID, includeSystem bool) ([]ports.ReasonCode, error) {
	f.called, f.tenant, f.includeSystem = "ListReasonCodes", tenant, includeSystem
	return f.codes, f.err
}

func (f *fakeAgents) UpsertReasonCode(_ context.Context, tenant shareddomain.TenantID, rc ports.ReasonCode) (ports.ReasonCode, error) {
	f.called, f.tenant, f.upserted = "UpsertReasonCode", tenant, rc
	rc.Enabled = true
	return rc, f.err
}

func (f *fakeAgents) DisableReasonCode(_ context.Context, tenant shareddomain.TenantID, code string) (ports.ReasonCode, error) {
	f.called, f.tenant, f.disabled = "DisableReasonCode", tenant, code
	return ports.ReasonCode{Code: code, Label: "Lunch"}, f.err
}

func (f *fakeAgents) GetAgentSettings(_ context.Context, tenant shareddomain.TenantID) (ports.AgentSettings, error) {
	f.called, f.tenant = "GetAgentSettings", tenant
	return f.settings, f.err
}

func (f *fakeAgents) UpdateAgentSettings(_ context.Context, tenant shareddomain.TenantID, s ports.AgentSettings) (ports.AgentSettings, error) {
	f.called, f.tenant, f.updated = "UpdateAgentSettings", tenant, s
	return s, f.err
}

type agentEnv struct {
	*env
	agents *fakeAgents
	client atsapbxv1connect.PbxServiceClient
	caller shareddomain.PrincipalID
}

var stateSince = time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)

func readyView() ports.AgentView {
	return ports.AgentView{
		Record: ports.AgentRecord{
			PrincipalID: shareddomain.NewPrincipalID(),
			Agent:       domain.AgentSnapshot{State: domain.AgentReady, ExtensionID: shareddomain.NewExtensionID().String(), CallsSinceLogin: 3},
			StateSince:  stateSince,
			Version:     7,
		},
		DisplayName:     "Ana Ndip",
		ExtensionNumber: "1001",
	}
}

// newAgentEnv serves the handler over HTTP with the generated client, the
// caller's tenant context injected as the auth interceptor would.
func newAgentEnv(t *testing.T) *agentEnv {
	t.Helper()
	e := newEnv(t)
	agents := &fakeAgents{view: readyView(), settings: ports.DefaultAgentSettings}
	caller := shareddomain.NewPrincipalID()
	mux := http.NewServeMux()
	path, h := atsapbxv1connect.NewPbxServiceHandler(rpc.NewPbxHandler(e.svc).WithAgents(agents))
	mux.Handle(path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := identityapp.WithTenantContext(r.Context(), &identityports.TenantContext{TenantID: e.tenant, PrincipalID: caller})
		h.ServeHTTP(w, r.WithContext(ctx))
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &agentEnv{env: e, agents: agents, client: atsapbxv1connect.NewPbxServiceClient(srv.Client(), srv.URL), caller: caller}
}

func requireRefusal(t *testing.T, err error, code connect.Code, message string) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, code, connect.CodeOf(err), "%v", err)
	var ce *connect.Error
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, message, ce.Message())
}

func (e *agentEnv) login(ext string) error {
	_, err := e.client.LoginAgent(context.Background(), connect.NewRequest(&atsapbxv1.LoginAgentRequest{TenantId: e.tenant.String(), ExtensionId: ext}))
	return err
}

func (e *agentEnv) setState(principal string, state atsapbxv1.AgentState, reason string) error {
	_, err := e.client.SetAgentState(context.Background(), connect.NewRequest(&atsapbxv1.SetAgentStateRequest{
		TenantId: e.tenant.String(), PrincipalId: principal, State: state, ReasonCode: reason,
	}))
	return err
}

// Every agent RPC of the 1.2c contract is mounted at its public path and
// reaches AgentService (task 1.5 replaces the Unimplemented stubs).
func TestAgentContract_EveryRPCReachesTheService(t *testing.T) {
	e := newAgentEnv(t)
	ctx := context.Background()
	tenant := e.tenant.String()
	calls := map[string]func() error{
		"LoginAgent": func() error { return e.login("") },
		"LogoutAgent": func() error {
			_, err := e.client.LogoutAgent(ctx, connect.NewRequest(&atsapbxv1.LogoutAgentRequest{TenantId: tenant}))
			return err
		},
		"SetAgentState": func() error { return e.setState("", atsapbxv1.AgentState_AGENT_STATE_NOT_READY, "LUNCH") },
		"FinishWrapUp": func() error {
			_, err := e.client.FinishWrapUp(ctx, connect.NewRequest(&atsapbxv1.FinishWrapUpRequest{TenantId: tenant}))
			return err
		},
		"GetMyAgent": func() error {
			_, err := e.client.GetMyAgent(ctx, connect.NewRequest(&atsapbxv1.GetMyAgentRequest{TenantId: tenant}))
			return err
		},
		"ListReasonCodes": func() error {
			_, err := e.client.ListReasonCodes(ctx, connect.NewRequest(&atsapbxv1.ListReasonCodesRequest{TenantId: tenant}))
			return err
		},
		"UpsertReasonCode": func() error {
			_, err := e.client.UpsertReasonCode(ctx, connect.NewRequest(&atsapbxv1.UpsertReasonCodeRequest{TenantId: tenant, Code: "COACHING", Label: "Coaching"}))
			return err
		},
		"DisableReasonCode": func() error {
			_, err := e.client.DisableReasonCode(ctx, connect.NewRequest(&atsapbxv1.DisableReasonCodeRequest{TenantId: tenant, Code: "LUNCH"}))
			return err
		},
		"UpdateAgentSettings": func() error {
			_, err := e.client.UpdateAgentSettings(ctx, connect.NewRequest(&atsapbxv1.UpdateAgentSettingsRequest{
				TenantId: tenant, LoginState: atsapbxv1.AgentLoginState_AGENT_LOGIN_STATE_READY, OfflineGraceSeconds: 60,
			}))
			return err
		},
		"GetAgentSettings": func() error {
			_, err := e.client.GetAgentSettings(ctx, connect.NewRequest(&atsapbxv1.GetAgentSettingsRequest{TenantId: tenant}))
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			e.agents.called = ""
			require.NoError(t, call())
			assert.Equal(t, name, e.agents.called)
			assert.Equal(t, e.tenant, e.agents.tenant)
		})
	}
	assert.Len(t, calls, 10, "the 1.2c contract has ten agent RPCs")
}

// Without an AgentService the RPCs stay Unimplemented, as before 1.5.
func TestAgentRPCs_UnimplementedWithoutAgentService(t *testing.T) {
	e := newEnv(t)
	_, err := e.h.GetMyAgent(e.ctx, connect.NewRequest(&atsapbxv1.GetMyAgentRequest{TenantId: e.tenant.String()}))
	assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err))
}

func TestAgentRPCs_RequireAuthenticationAndOwnTenant(t *testing.T) {
	e := newEnv(t)
	h := rpc.NewPbxHandler(e.svc).WithAgents(&fakeAgents{})
	_, err := h.LoginAgent(context.Background(), connect.NewRequest(&atsapbxv1.LoginAgentRequest{}))
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	_, err = h.ListReasonCodes(e.ctx, connect.NewRequest(&atsapbxv1.ListReasonCodesRequest{TenantId: shareddomain.NewTenantID().String()}))
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
}

// Scenario "Logging in makes the agent ready": the response is the Agent
// with its extension's number and no engine identifier.
func TestLoginAgent_Wire(t *testing.T) {
	e := newAgentEnv(t)
	ext := shareddomain.NewExtensionID().String()
	resp, err := e.client.LoginAgent(context.Background(), connect.NewRequest(&atsapbxv1.LoginAgentRequest{TenantId: e.tenant.String(), ExtensionId: ext}))
	require.NoError(t, err)
	assert.Equal(t, ext, e.agents.extensionID)

	a := resp.Msg.GetAgent()
	assert.Equal(t, "Ana Ndip", a.GetDisplayName())
	assert.Equal(t, atsapbxv1.AgentState_AGENT_STATE_READY, a.GetState())
	assert.Equal(t, "1001", a.GetExtensionNumber())
	assert.Equal(t, atsapbxv1.AgentState_AGENT_STATE_UNSPECIFIED, a.GetPendingState())
	assert.Equal(t, int32(3), a.GetCallsSinceLogin())
	assert.Equal(t, int64(7), a.GetVersion())
	assert.True(t, a.GetStateSince().AsTime().Equal(stateSince))
	assert.Nil(t, a.GetWrapupUntil(), "wrapup_until is set only in WRAP_UP")
	fields := a.ProtoReflect().Descriptor().Fields()
	for i := range fields.Len() {
		name := string(fields.Get(i).Name())
		assert.NotContains(t, name, "endpoint")
		assert.NotContains(t, name, "extension_id")
	}

	_, err = e.client.LoginAgent(context.Background(), connect.NewRequest(&atsapbxv1.LoginAgentRequest{TenantId: e.tenant.String(), ExtensionId: "nope"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

// Scenario "A person in no queue cannot log in".
func TestLoginAgent_NotInAnyQueueIsFailedPrecondition(t *testing.T) {
	e := newAgentEnv(t)
	e.agents.err = domain.ErrAgentNotInAnyQueue
	requireRefusal(t, e.login(""), connect.CodeFailedPrecondition, "You are not in any queue")
}

func TestAgentErrors_UnknownIsInternalAndConnectivityIsUnavailable(t *testing.T) {
	e := newAgentEnv(t)
	e.agents.err = errors.New(`pq: relation "agent_state" constraint x`)
	_, err := e.client.LoginAgent(context.Background(), connect.NewRequest(&atsapbxv1.LoginAgentRequest{TenantId: e.tenant.String()}))
	require.Equal(t, connect.CodeInternal, connect.CodeOf(err))
	assert.Equal(t, "internal: agent operation failed", err.Error())

	for _, cause := range []error{context.DeadlineExceeded, &net.OpError{Op: "dial", Err: errors.New("refused")}} {
		e.agents.err = fmt.Errorf("store: %w", cause)
		_, err = e.client.LoginAgent(context.Background(), connect.NewRequest(&atsapbxv1.LoginAgentRequest{TenantId: e.tenant.String()}))
		require.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
	}
}

// Scenario "One extension serves one logged-in agent": the refusal names
// the extension and the agent.
func TestLoginAgent_ExtensionInUseIsAlreadyExistsWithName(t *testing.T) {
	e := newAgentEnv(t)
	e.agents.err = &ports.AgentExtensionError{Err: ports.ErrAgentExtensionTaken, Number: "1001", Holder: "Ana Ndip"}
	requireRefusal(t, e.login(""), connect.CodeAlreadyExists, "Extension 1001 is in use by Ana Ndip")
}

// The other login refusals, with the LLD texts.
func TestLoginAgent_RefusalTexts(t *testing.T) {
	cases := []struct {
		err     error
		code    connect.Code
		message string
	}{
		{&ports.AgentExtensionError{Err: ports.ErrExtensionNotRegistered, Number: "1001"}, connect.CodeFailedPrecondition, "Extension 1001 has no phone connected"},
		{&ports.AgentExtensionError{Err: ports.ErrExtensionNotOwned, Number: "1003"}, connect.CodePermissionDenied, "You don't own extension 1003"},
		{&ports.AgentExtensionError{Err: ports.ErrExtensionNotOwned}, connect.CodePermissionDenied, "You don't own an extension"},
		{&ports.AgentExtensionError{Err: ports.ErrAgentExtensionTaken, Number: "1001"}, connect.CodeAlreadyExists, "Extension 1001 is in use by another agent"},
		{ports.ErrAgentChooseExtension, connect.CodeFailedPrecondition, "Choose which of your extensions to use"},
		{fmt.Errorf("agent: %w", ports.ErrNotFound), connect.CodeNotFound, "You are not an agent"},
		{fmt.Errorf("%w: membership", identityports.ErrPermissionDenied), connect.CodePermissionDenied, "not permitted"},
		{fmt.Errorf("%w: You are already logged in", domain.ErrIllegalTransition), connect.CodeFailedPrecondition, "You are already logged in"},
		{&ports.InputError{Message: "invalid extension_id"}, connect.CodeInvalidArgument, "invalid extension_id"},
		{&net.OpError{Op: "dial", Err: errors.New("connection refused")}, connect.CodeUnavailable, "Agent state can't be changed right now; calls are not affected"},
	}
	for _, c := range cases {
		t.Run(c.message, func(t *testing.T) {
			e := newAgentEnv(t)
			e.agents.err = c.err
			requireRefusal(t, e.login(""), c.code, c.message)
		})
	}
}

// Scenario "Not ready needs a reason from the list".
func TestSetAgentState_UnknownReasonIsInvalidArgument(t *testing.T) {
	e := newAgentEnv(t)
	e.agents.err = domain.ErrAgentReasonNotSelectable
	requireRefusal(t, e.setState("", atsapbxv1.AgentState_AGENT_STATE_NOT_READY, "NOPE"), connect.CodeInvalidArgument, "Choose a reason from the list")
	assert.Equal(t, "NOPE", e.agents.cmd.Reason)
	assert.False(t, e.agents.cmd.Ready)
}

// Scenario "Ready is refused during a call".
func TestSetAgentState_ReadyWhileBusyIsFailedPrecondition(t *testing.T) {
	e := newAgentEnv(t)
	e.agents.err = domain.ErrAgentOnCall
	requireRefusal(t, e.setState("", atsapbxv1.AgentState_AGENT_STATE_READY, ""), connect.CodeFailedPrecondition, "You are on a call")
	assert.True(t, e.agents.cmd.Ready)

	e.agents.err = fmt.Errorf("%w: SetReady in WrapUp", domain.ErrIllegalTransition)
	requireRefusal(t, e.setState("", atsapbxv1.AgentState_AGENT_STATE_READY, ""), connect.CodeFailedPrecondition, "You are on a call")

	e.agents.err = domain.ErrAgentLoggedOut
	requireRefusal(t, e.setState("", atsapbxv1.AgentState_AGENT_STATE_READY, ""), connect.CodeFailedPrecondition, "You are logged out")
}

// Scenario "An agent cannot change another agent".
func TestSetAgentState_OtherPrincipalByAgentIsPermissionDenied(t *testing.T) {
	e := newAgentEnv(t)
	other := shareddomain.NewPrincipalID()
	e.agents.err = ports.ErrAgentNotSupervised
	requireRefusal(t, e.setState(other.String(), atsapbxv1.AgentState_AGENT_STATE_NOT_READY, "LUNCH"), connect.CodePermissionDenied, "You don't supervise this agent")
	assert.Equal(t, other, e.agents.cmd.Target)
}

// A force is Not ready only: Ready for another agent is refused.
func TestSetAgentState_ReadyBySupervisorOrAdminIsPermissionDenied(t *testing.T) {
	e := newAgentEnv(t)
	e.agents.err = ports.ErrAgentReadyByOther
	requireRefusal(t, e.setState(shareddomain.NewPrincipalID().String(), atsapbxv1.AgentState_AGENT_STATE_READY, ""), connect.CodePermissionDenied, "A supervisor can't make an agent ready")
}

// The request's shape: only READY or NOT_READY, a well-formed principal,
// and expected_version passed through; a stale version is Aborted.
func TestSetAgentState_RequestShapeAndVersion(t *testing.T) {
	e := newAgentEnv(t)
	for _, s := range []atsapbxv1.AgentState{atsapbxv1.AgentState_AGENT_STATE_UNSPECIFIED, atsapbxv1.AgentState_AGENT_STATE_BUSY, atsapbxv1.AgentState_AGENT_STATE_LOGGED_OUT} {
		err := e.setState("", s, "")
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), s.String())
	}
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(e.setState("bad", atsapbxv1.AgentState_AGENT_STATE_READY, "")))
	assert.Empty(t, e.agents.called, "a malformed request never reaches the service")

	v := int64(4)
	e.agents.err = ports.ErrAgentStale
	_, err := e.client.SetAgentState(context.Background(), connect.NewRequest(&atsapbxv1.SetAgentStateRequest{
		TenantId: e.tenant.String(), State: atsapbxv1.AgentState_AGENT_STATE_READY, ExpectedVersion: &v,
	}))
	requireRefusal(t, err, connect.CodeAborted, "The agent's state changed; refresh")
	require.NotNil(t, e.agents.cmd.ExpectedVersion)
	assert.Equal(t, v, *e.agents.cmd.ExpectedVersion)
	assert.True(t, e.agents.cmd.Target.IsZero())

	e.agents.err = nil
	e.agents.view.Record.Agent = domain.AgentSnapshot{State: domain.AgentBusy, PendingState: domain.AgentNotReady, PendingReason: "LUNCH"}
	resp, err := e.client.SetAgentState(context.Background(), connect.NewRequest(&atsapbxv1.SetAgentStateRequest{
		TenantId: e.tenant.String(), State: atsapbxv1.AgentState_AGENT_STATE_NOT_READY, ReasonCode: "LUNCH",
	}))
	require.NoError(t, err)
	assert.Equal(t, atsapbxv1.AgentState_AGENT_STATE_BUSY, resp.Msg.GetAgent().GetState())
	assert.Equal(t, atsapbxv1.AgentState_AGENT_STATE_NOT_READY, resp.Msg.GetAgent().GetPendingState())
	assert.Equal(t, "LUNCH", resp.Msg.GetAgent().GetPendingReasonCode())
}

// Scenario "Another tenant's agent is not found".
func TestLogoutAgent_OtherTenantPrincipalIsNotFound(t *testing.T) {
	e := newAgentEnv(t)
	foreign := shareddomain.NewPrincipalID()
	e.agents.err = fmt.Errorf("agent: %w", ports.ErrNotFound)
	_, err := e.client.LogoutAgent(context.Background(), connect.NewRequest(&atsapbxv1.LogoutAgentRequest{TenantId: e.tenant.String(), PrincipalId: foreign.String()}))
	requireRefusal(t, err, connect.CodeNotFound, "No such agent")
	assert.Equal(t, foreign, e.agents.target)

	_, err = e.client.LogoutAgent(context.Background(), connect.NewRequest(&atsapbxv1.LogoutAgentRequest{TenantId: e.tenant.String(), PrincipalId: "x"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

// Logout during a call answers with pending_state LOGGED_OUT.
func TestLogoutAgent_DuringACallIsPending(t *testing.T) {
	e := newAgentEnv(t)
	e.agents.view.Record.Agent = domain.AgentSnapshot{State: domain.AgentWrapUp, PendingState: domain.AgentLoggedOut, WrapUpUntil: stateSince.Add(15 * time.Second)}
	resp, err := e.client.LogoutAgent(context.Background(), connect.NewRequest(&atsapbxv1.LogoutAgentRequest{TenantId: e.tenant.String()}))
	require.NoError(t, err)
	a := resp.Msg.GetAgent()
	assert.Equal(t, atsapbxv1.AgentState_AGENT_STATE_WRAP_UP, a.GetState())
	assert.Equal(t, atsapbxv1.AgentState_AGENT_STATE_LOGGED_OUT, a.GetPendingState())
	assert.True(t, a.GetWrapupUntil().AsTime().Equal(stateSince.Add(15*time.Second)))
	assert.True(t, e.agents.target.IsZero())
}

func TestFinishWrapUpAndGetMyAgent_Refusals(t *testing.T) {
	e := newAgentEnv(t)
	e.agents.err = ports.ErrAgentNotInWrapUp
	_, err := e.client.FinishWrapUp(context.Background(), connect.NewRequest(&atsapbxv1.FinishWrapUpRequest{TenantId: e.tenant.String()}))
	requireRefusal(t, err, connect.CodeFailedPrecondition, "You are not in wrap-up")

	e.agents.err = ports.ErrNotFound
	_, err = e.client.GetMyAgent(context.Background(), connect.NewRequest(&atsapbxv1.GetMyAgentRequest{TenantId: e.tenant.String()}))
	requireRefusal(t, err, connect.CodeNotFound, "You are not an agent")

	e.agents.err = nil
	e.agents.view.Record.Agent = domain.AgentSnapshot{State: domain.AgentNotReady, Reason: domain.ReasonMissed}
	e.agents.view.ReasonLabel = "Missed calls"
	resp, err := e.client.GetMyAgent(context.Background(), connect.NewRequest(&atsapbxv1.GetMyAgentRequest{TenantId: e.tenant.String()}))
	require.NoError(t, err)
	assert.Equal(t, atsapbxv1.AgentState_AGENT_STATE_NOT_READY, resp.Msg.GetAgent().GetState())
	assert.Equal(t, "missed", resp.Msg.GetAgent().GetReasonCode())
	assert.Equal(t, "Missed calls", resp.Msg.GetAgent().GetReasonLabel())
}

// Each of the six states and "no pending state" maps onto the wire enum.
func TestAgentStates_MapOntoTheWire(t *testing.T) {
	e := newAgentEnv(t)
	want := map[domain.AgentState]atsapbxv1.AgentState{
		domain.AgentLoggedOut: atsapbxv1.AgentState_AGENT_STATE_LOGGED_OUT,
		domain.AgentReady:     atsapbxv1.AgentState_AGENT_STATE_READY,
		domain.AgentReserved:  atsapbxv1.AgentState_AGENT_STATE_RESERVED,
		domain.AgentBusy:      atsapbxv1.AgentState_AGENT_STATE_BUSY,
		domain.AgentWrapUp:    atsapbxv1.AgentState_AGENT_STATE_WRAP_UP,
		domain.AgentNotReady:  atsapbxv1.AgentState_AGENT_STATE_NOT_READY,
		"":                    atsapbxv1.AgentState_AGENT_STATE_UNSPECIFIED,
	}
	for s, w := range want {
		e.agents.view.Record.Agent = domain.AgentSnapshot{State: s}
		resp, err := e.client.GetMyAgent(context.Background(), connect.NewRequest(&atsapbxv1.GetMyAgentRequest{TenantId: e.tenant.String()}))
		require.NoError(t, err)
		assert.Equal(t, w, resp.Msg.GetAgent().GetState(), string(s))
	}
}

func TestReasonCodes_Wire(t *testing.T) {
	e := newAgentEnv(t)
	e.agents.codes = []ports.ReasonCode{
		{Code: "LUNCH", Label: "Lunch", PhoneDigits: "2", Productive: true, AlertAfterMinutes: 60, IsDefault: true, Enabled: true},
		{Code: "missed", Label: "Missed calls", Enabled: true, System: true},
	}
	resp, err := e.client.ListReasonCodes(context.Background(), connect.NewRequest(&atsapbxv1.ListReasonCodesRequest{TenantId: e.tenant.String(), IncludeSystem: true}))
	require.NoError(t, err)
	assert.True(t, e.agents.includeSystem)
	require.Len(t, resp.Msg.GetReasonCodes(), 2)
	lunch := resp.Msg.GetReasonCodes()[0]
	assert.Equal(t, "LUNCH", lunch.GetCode())
	assert.Equal(t, "Lunch", lunch.GetLabel())
	assert.Equal(t, "2", lunch.GetPhoneDigits())
	assert.True(t, lunch.GetProductive())
	assert.Equal(t, int32(60), lunch.GetAlertAfterMinutes())
	assert.True(t, lunch.GetIsDefault())
	assert.True(t, lunch.GetEnabled())
	assert.False(t, lunch.GetSystem())
	assert.True(t, resp.Msg.GetReasonCodes()[1].GetSystem())

	up, err := e.client.UpsertReasonCode(context.Background(), connect.NewRequest(&atsapbxv1.UpsertReasonCodeRequest{
		TenantId: e.tenant.String(), Code: "COACHING", Label: "Coaching", PhoneDigits: "6", Productive: true, AlertAfterMinutes: 30, IsDefault: true,
	}))
	require.NoError(t, err)
	assert.Equal(t, ports.ReasonCode{Code: "COACHING", Label: "Coaching", PhoneDigits: "6", Productive: true, AlertAfterMinutes: 30, IsDefault: true}, e.agents.upserted)
	assert.True(t, up.Msg.GetReasonCode().GetEnabled())

	dis, err := e.client.DisableReasonCode(context.Background(), connect.NewRequest(&atsapbxv1.DisableReasonCodeRequest{TenantId: e.tenant.String(), Code: "LUNCH"}))
	require.NoError(t, err)
	assert.Equal(t, "LUNCH", e.agents.disabled)
	assert.False(t, dis.Msg.GetReasonCode().GetEnabled())
}

func TestUpsertReasonCode_RefusalTexts(t *testing.T) {
	cases := []struct {
		err     error
		code    connect.Code
		message string
	}{
		{&ports.InputError{Message: "Use capital letters, digits and _"}, connect.CodeInvalidArgument, "Use capital letters, digits and _"},
		{&ports.ReasonDigitsTakenError{Digits: "2", Code: "LUNCH"}, connect.CodeAlreadyExists, "Digits 2 are used by LUNCH"},
		{ports.ErrReasonDigitsTaken, connect.CodeAlreadyExists, "These digits are used by another reason"},
		{ports.ErrReasonCodeLimit, connect.CodeResourceExhausted, "A tenant can have 30 reason codes"},
		{ports.ErrSystemReason, connect.CodeFailedPrecondition, "System reasons can't be changed"},
		{ports.ErrReasonDefaultConflict, connect.CodeAborted, "The default reason changed at the same time; try again"},
		{ports.ErrInvalidInput, connect.CodeInvalidArgument, "invalid request"},
		{identityports.ErrPermissionDenied, connect.CodePermissionDenied, "not permitted"},
	}
	for _, c := range cases {
		t.Run(c.message, func(t *testing.T) {
			e := newAgentEnv(t)
			e.agents.err = c.err
			_, err := e.client.UpsertReasonCode(context.Background(), connect.NewRequest(&atsapbxv1.UpsertReasonCodeRequest{TenantId: e.tenant.String(), Code: "LUNCH2", Label: "x"}))
			requireRefusal(t, err, c.code, c.message)
		})
	}
	e := newAgentEnv(t)
	e.agents.err = ports.ErrNotFound
	_, err := e.client.DisableReasonCode(context.Background(), connect.NewRequest(&atsapbxv1.DisableReasonCodeRequest{TenantId: e.tenant.String(), Code: "NOPE"}))
	requireRefusal(t, err, connect.CodeNotFound, "No such reason code")
}

func TestAgentSettings_Wire(t *testing.T) {
	e := newAgentEnv(t)
	got, err := e.client.GetAgentSettings(context.Background(), connect.NewRequest(&atsapbxv1.GetAgentSettingsRequest{TenantId: e.tenant.String()}))
	require.NoError(t, err)
	assert.Equal(t, atsapbxv1.AgentLoginState_AGENT_LOGIN_STATE_READY, got.Msg.GetSettings().GetLoginState(), "the defaults until a row exists")
	assert.Equal(t, int32(60), got.Msg.GetSettings().GetOfflineGraceSeconds())

	up, err := e.client.UpdateAgentSettings(context.Background(), connect.NewRequest(&atsapbxv1.UpdateAgentSettingsRequest{
		TenantId: e.tenant.String(), LoginState: atsapbxv1.AgentLoginState_AGENT_LOGIN_STATE_NOT_READY, OfflineGraceSeconds: 120,
	}))
	require.NoError(t, err)
	assert.Equal(t, ports.AgentSettings{LoginNotReady: true, OfflineGraceSeconds: 120}, e.agents.updated)
	assert.Equal(t, atsapbxv1.AgentLoginState_AGENT_LOGIN_STATE_NOT_READY, up.Msg.GetSettings().GetLoginState())
	assert.Equal(t, int32(120), up.Msg.GetSettings().GetOfflineGraceSeconds())

	e.agents.called = ""
	_, err = e.client.UpdateAgentSettings(context.Background(), connect.NewRequest(&atsapbxv1.UpdateAgentSettingsRequest{TenantId: e.tenant.String(), OfflineGraceSeconds: 60}))
	requireRefusal(t, err, connect.CodeInvalidArgument, "login_state must be READY or NOT_READY")
	assert.Empty(t, e.agents.called)

	e.agents.err = &ports.InputError{Message: "offline_grace_seconds must be 15 to 600"}
	_, err = e.client.UpdateAgentSettings(context.Background(), connect.NewRequest(&atsapbxv1.UpdateAgentSettingsRequest{
		TenantId: e.tenant.String(), LoginState: atsapbxv1.AgentLoginState_AGENT_LOGIN_STATE_READY, OfflineGraceSeconds: 5,
	}))
	requireRefusal(t, err, connect.CodeInvalidArgument, "offline_grace_seconds must be 15 to 600")
	assert.True(t, strings.HasPrefix(e.agents.called, "Update"))
}

// GetMyAgentResponse.queues (field 2, the 2.0c contract) lists the agent's
// member queues by name with the callers waiting in each and whether the
// membership is enabled, on the wire (task 2.5).
func TestGetMyAgent_ListsMemberQueuesOnTheWire(t *testing.T) {
	e := newAgentEnv(t)
	q1, q2 := uuid.New(), uuid.New()
	e.agents.view.Queues = []ports.AgentQueueView{
		{QueueID: q1, Name: "Sales", Waiting: 0, Enabled: false},
		{QueueID: q2, Name: "Support", Waiting: 3, Enabled: true},
	}
	resp, err := e.client.GetMyAgent(context.Background(), connect.NewRequest(&atsapbxv1.GetMyAgentRequest{TenantId: e.tenant.String()}))
	require.NoError(t, err)
	got := resp.Msg.GetQueues()
	require.Len(t, got, 2)
	assert.Equal(t, q1.String(), got[0].GetQueueId())
	assert.Equal(t, "Sales", got[0].GetName())
	assert.False(t, got[0].GetEnabled())
	assert.Equal(t, "Support", got[1].GetName())
	assert.Equal(t, int32(3), got[1].GetWaiting())
	assert.True(t, got[1].GetEnabled())
}
