package rpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// The agent RPCs (pbx-queues design D9, LLD-03 §3.1.1 item 7) implement
// the frozen 1.2c contract over ports.AgentService. Refusals carry the
// console's fixed texts; nothing in a response or an error names an
// engine object or another tenant's data.

// The texts a missing agent answers with: the caller's own profile, or a
// named agent (unknown, foreign or not an agent alike, INV-10).
const (
	msgNotAnAgent  = "You are not an agent"
	msgNoSuchAgent = "No such agent"
	msgOnCall      = "You are on a call"
	msgLoggedIn    = "You are already logged in"
	msgUnavailable = "Agent state can't be changed right now; calls are not affected"
)

// WithAgents returns a copy of the handler serving the agent RPCs over a.
// Without it they answer UNIMPLEMENTED.
func (h *PbxHandler) WithAgents(a ports.AgentService) *PbxHandler {
	clone := *h
	clone.agents = a
	return &clone
}

func (h *PbxHandler) agentTenant(ctx context.Context, requested string) (shareddomain.TenantID, error) {
	if h.agents == nil {
		return shareddomain.TenantID{}, connect.NewError(connect.CodeUnimplemented, errors.New("agents are not configured"))
	}
	return h.tenantOf(ctx, requested)
}

// parseTarget reads an optional principal_id: empty is the caller.
func parseTarget(raw string) (shareddomain.PrincipalID, error) {
	if raw == "" {
		return shareddomain.PrincipalID{}, nil
	}
	id, err := shareddomain.ParsePrincipalID(raw)
	if err != nil {
		return shareddomain.PrincipalID{}, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid principal_id"))
	}
	return id, nil
}

func notFoundText(target string) string {
	if target == "" {
		return msgNotAnAgent
	}
	return msgNoSuchAgent
}

func (h *PbxHandler) LoginAgent(ctx context.Context, req *connect.Request[atsapbxv1.LoginAgentRequest]) (*connect.Response[atsapbxv1.LoginAgentResponse], error) {
	tenantID, err := h.agentTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	if ext := req.Msg.GetExtensionId(); ext != "" {
		if _, err := parseExtensionID(ext); err != nil {
			return nil, err
		}
	}
	view, err := h.agents.LoginAgent(ctx, tenantID, req.Msg.GetExtensionId())
	if err != nil {
		return nil, mapAgentErr(err, msgNotAnAgent, msgLoggedIn)
	}
	return connect.NewResponse(&atsapbxv1.LoginAgentResponse{Agent: toProtoAgent(view)}), nil
}

func (h *PbxHandler) LogoutAgent(ctx context.Context, req *connect.Request[atsapbxv1.LogoutAgentRequest]) (*connect.Response[atsapbxv1.LogoutAgentResponse], error) {
	tenantID, err := h.agentTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	target, err := parseTarget(req.Msg.GetPrincipalId())
	if err != nil {
		return nil, err
	}
	view, err := h.agents.LogoutAgent(ctx, tenantID, target)
	if err != nil {
		return nil, mapAgentErr(err, notFoundText(req.Msg.GetPrincipalId()), msgOnCall)
	}
	return connect.NewResponse(&atsapbxv1.LogoutAgentResponse{Agent: toProtoAgent(view)}), nil
}

func (h *PbxHandler) SetAgentState(ctx context.Context, req *connect.Request[atsapbxv1.SetAgentStateRequest]) (*connect.Response[atsapbxv1.SetAgentStateResponse], error) {
	tenantID, err := h.agentTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	target, err := parseTarget(req.Msg.GetPrincipalId())
	if err != nil {
		return nil, err
	}
	var ready bool
	switch req.Msg.GetState() {
	case atsapbxv1.AgentState_AGENT_STATE_READY:
		ready = true
	case atsapbxv1.AgentState_AGENT_STATE_NOT_READY:
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("state must be READY or NOT_READY"))
	}
	cmd := ports.SetAgentStateCommand{TenantID: tenantID, Target: target, Ready: ready}
	if !ready {
		cmd.Reason = req.Msg.GetReasonCode()
	}
	if req.Msg.ExpectedVersion != nil {
		v := req.Msg.GetExpectedVersion()
		cmd.ExpectedVersion = &v
	}
	view, err := h.agents.SetAgentState(ctx, cmd)
	if err != nil {
		return nil, mapAgentErr(err, notFoundText(req.Msg.GetPrincipalId()), msgOnCall)
	}
	return connect.NewResponse(&atsapbxv1.SetAgentStateResponse{Agent: toProtoAgent(view)}), nil
}

func (h *PbxHandler) FinishWrapUp(ctx context.Context, req *connect.Request[atsapbxv1.FinishWrapUpRequest]) (*connect.Response[atsapbxv1.FinishWrapUpResponse], error) {
	tenantID, err := h.agentTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	view, err := h.agents.FinishWrapUp(ctx, tenantID)
	if err != nil {
		return nil, mapAgentErr(err, msgNotAnAgent, ports.ErrAgentNotInWrapUp.Error())
	}
	return connect.NewResponse(&atsapbxv1.FinishWrapUpResponse{Agent: toProtoAgent(view)}), nil
}

func (h *PbxHandler) GetMyAgent(ctx context.Context, req *connect.Request[atsapbxv1.GetMyAgentRequest]) (*connect.Response[atsapbxv1.GetMyAgentResponse], error) {
	tenantID, err := h.agentTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	view, err := h.agents.GetMyAgent(ctx, tenantID)
	if err != nil {
		return nil, mapAgentErr(err, msgNotAnAgent, msgOnCall)
	}
	queues := make([]*atsapbxv1.AgentQueue, 0, len(view.Queues))
	for _, q := range view.Queues {
		queues = append(queues, &atsapbxv1.AgentQueue{QueueId: q.QueueID.String(), Name: q.Name, Waiting: i32(q.Waiting), Enabled: q.Enabled})
	}
	return connect.NewResponse(&atsapbxv1.GetMyAgentResponse{Agent: toProtoAgent(view), Queues: queues}), nil
}

func (h *PbxHandler) ListReasonCodes(ctx context.Context, req *connect.Request[atsapbxv1.ListReasonCodesRequest]) (*connect.Response[atsapbxv1.ListReasonCodesResponse], error) {
	tenantID, err := h.agentTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	codes, err := h.agents.ListReasonCodes(ctx, tenantID, req.Msg.GetIncludeSystem())
	if err != nil {
		return nil, mapAgentErr(err, msgNoSuchReason, msgOnCall)
	}
	out := make([]*atsapbxv1.ReasonCode, 0, len(codes))
	for _, c := range codes {
		out = append(out, toProtoReasonCode(c))
	}
	return connect.NewResponse(&atsapbxv1.ListReasonCodesResponse{ReasonCodes: out}), nil
}

const msgNoSuchReason = "No such reason code"

func (h *PbxHandler) UpsertReasonCode(ctx context.Context, req *connect.Request[atsapbxv1.UpsertReasonCodeRequest]) (*connect.Response[atsapbxv1.UpsertReasonCodeResponse], error) {
	tenantID, err := h.agentTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	saved, err := h.agents.UpsertReasonCode(ctx, tenantID, ports.ReasonCode{
		Code:              req.Msg.GetCode(),
		Label:             req.Msg.GetLabel(),
		PhoneDigits:       req.Msg.GetPhoneDigits(),
		Productive:        req.Msg.GetProductive(),
		AlertAfterMinutes: int(req.Msg.GetAlertAfterMinutes()),
		IsDefault:         req.Msg.GetIsDefault(),
	})
	if err != nil {
		return nil, mapAgentErr(err, msgNoSuchReason, msgOnCall)
	}
	return connect.NewResponse(&atsapbxv1.UpsertReasonCodeResponse{ReasonCode: toProtoReasonCode(saved)}), nil
}

func (h *PbxHandler) DisableReasonCode(ctx context.Context, req *connect.Request[atsapbxv1.DisableReasonCodeRequest]) (*connect.Response[atsapbxv1.DisableReasonCodeResponse], error) {
	tenantID, err := h.agentTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	rc, err := h.agents.DisableReasonCode(ctx, tenantID, req.Msg.GetCode())
	if err != nil {
		return nil, mapAgentErr(err, msgNoSuchReason, msgOnCall)
	}
	return connect.NewResponse(&atsapbxv1.DisableReasonCodeResponse{ReasonCode: toProtoReasonCode(rc)}), nil
}

func (h *PbxHandler) UpdateAgentSettings(ctx context.Context, req *connect.Request[atsapbxv1.UpdateAgentSettingsRequest]) (*connect.Response[atsapbxv1.UpdateAgentSettingsResponse], error) {
	tenantID, err := h.agentTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	var notReady bool
	switch req.Msg.GetLoginState() {
	case atsapbxv1.AgentLoginState_AGENT_LOGIN_STATE_READY:
	case atsapbxv1.AgentLoginState_AGENT_LOGIN_STATE_NOT_READY:
		notReady = true
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("login_state must be READY or NOT_READY"))
	}
	saved, err := h.agents.UpdateAgentSettings(ctx, tenantID, ports.AgentSettings{
		LoginNotReady: notReady, OfflineGraceSeconds: int(req.Msg.GetOfflineGraceSeconds()),
	})
	if err != nil {
		return nil, mapAgentErr(err, msgNotAnAgent, msgOnCall)
	}
	return connect.NewResponse(&atsapbxv1.UpdateAgentSettingsResponse{Settings: toProtoAgentSettings(saved)}), nil
}

func (h *PbxHandler) GetAgentSettings(ctx context.Context, req *connect.Request[atsapbxv1.GetAgentSettingsRequest]) (*connect.Response[atsapbxv1.GetAgentSettingsResponse], error) {
	tenantID, err := h.agentTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	set, err := h.agents.GetAgentSettings(ctx, tenantID)
	if err != nil {
		return nil, mapAgentErr(err, msgNotAnAgent, msgOnCall)
	}
	return connect.NewResponse(&atsapbxv1.GetAgentSettingsResponse{Settings: toProtoAgentSettings(set)}), nil
}

// mapAgentErr translates an agent refusal to its Connect code and console
// text. notFound is the RPC's missing-agent text and illegal its text for
// a transition the state machine refuses without a more specific error.
// A connectivity failure is the state store being unavailable (calls are
// never affected, INV-03); anything else unrecognised is Internal. The
// wrapped text is never passed on.
func mapAgentErr(err error, notFound, illegal string) error {
	var (
		extErr *ports.AgentExtensionError
		input  *ports.InputError
		digits *ports.ReasonDigitsTakenError
	)
	refuse := func(code connect.Code, msg string) error { return connect.NewError(code, errors.New(msg)) }
	switch {
	case errors.As(err, &extErr):
		return extensionRefusal(extErr)
	case errors.Is(err, ports.ErrAgentNotSupervised):
		return refuse(connect.CodePermissionDenied, "You don't supervise this agent")
	case errors.Is(err, ports.ErrAgentReadyByOther):
		return refuse(connect.CodePermissionDenied, "A supervisor can't make an agent ready")
	case errors.Is(err, identityports.ErrPermissionDenied):
		return refuse(connect.CodePermissionDenied, "not permitted")
	case errors.Is(err, ports.ErrNotFound):
		return refuse(connect.CodeNotFound, notFound)
	case errors.Is(err, ports.ErrAgentStale):
		return refuse(connect.CodeAborted, "The agent's state changed; refresh")
	case errors.Is(err, domain.ErrAgentNotInAnyQueue), errors.Is(err, ports.ErrAgentChooseExtension),
		errors.Is(err, ports.ErrAgentNotInWrapUp), errors.Is(err, ports.ErrSystemReason):
		return refuse(connect.CodeFailedPrecondition, rootText(err))
	case errors.Is(err, domain.ErrAgentReasonNotSelectable):
		return refuse(connect.CodeInvalidArgument, domain.ErrAgentReasonNotSelectable.Error())
	case errors.Is(err, domain.ErrAgentLoggedOut):
		return refuse(connect.CodeFailedPrecondition, "You are logged out")
	case errors.Is(err, domain.ErrAgentOnCall):
		return refuse(connect.CodeFailedPrecondition, msgOnCall)
	case errors.Is(err, domain.ErrIllegalTransition):
		return refuse(connect.CodeFailedPrecondition, illegal)
	case errors.As(err, &input):
		return refuse(connect.CodeInvalidArgument, input.Message)
	case errors.Is(err, ports.ErrInvalidInput):
		return refuse(connect.CodeInvalidArgument, "invalid request")
	case errors.As(err, &digits):
		return refuse(connect.CodeAlreadyExists, fmt.Sprintf("Digits %s are used by %s", digits.Digits, digits.Code))
	case errors.Is(err, ports.ErrReasonDigitsTaken):
		return refuse(connect.CodeAlreadyExists, "These digits are used by another reason")
	case errors.Is(err, ports.ErrReasonCodeLimit):
		return refuse(connect.CodeResourceExhausted, ports.ErrReasonCodeLimit.Error())
	case errors.Is(err, ports.ErrReasonDefaultConflict):
		return refuse(connect.CodeAborted, "The default reason changed at the same time; try again")
	case unreachable(err):
		return refuse(connect.CodeUnavailable, msgUnavailable)
	default:
		// Deliberately does not wrap err: its text can name a table or
		// a constraint (PRD principle 4).
		slog.Error("agent request failed", "error", err)
		return connect.NewError(connect.CodeInternal, errors.New("agent operation failed"))
	}
}

// unreachable reports a genuine connectivity failure or timeout of the
// state store, the only errors that are UNAVAILABLE.
func unreachable(err error) bool {
	var (
		netErr  net.Error
		connErr *pgconn.ConnectError
	)
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) ||
		errors.As(err, &connErr) || pgconn.SafeToRetry(err)
}

// rootText is the fixed text of the one sentinel among the
// precondition refusals err wraps.
func rootText(err error) string {
	for _, s := range []error{domain.ErrAgentNotInAnyQueue, ports.ErrAgentChooseExtension, ports.ErrAgentNotInWrapUp, ports.ErrSystemReason} {
		if errors.Is(err, s) {
			return s.Error()
		}
	}
	return ""
}

func extensionRefusal(e *ports.AgentExtensionError) error {
	switch {
	case errors.Is(e.Err, ports.ErrExtensionNotRegistered):
		if e.Number == "" {
			return connect.NewError(connect.CodeFailedPrecondition, errors.New("Your extension has no phone connected")) //nolint:staticcheck // user-facing refusal text
		}
		return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("Extension %s has no phone connected", e.Number)) //nolint:staticcheck // user-facing refusal text
	case errors.Is(e.Err, ports.ErrAgentExtensionTaken):
		holder := e.Holder
		if holder == "" {
			holder = "another agent"
		}
		return connect.NewError(connect.CodeAlreadyExists, fmt.Errorf("Extension %s is in use by %s", e.Number, holder)) //nolint:staticcheck // user-facing refusal text
	default:
		if e.Number == "" {
			return connect.NewError(connect.CodePermissionDenied, errors.New("You don't own an extension")) //nolint:staticcheck // user-facing refusal text
		}
		return connect.NewError(connect.CodePermissionDenied, fmt.Errorf("You don't own extension %s", e.Number)) //nolint:staticcheck // user-facing refusal text
	}
}

func agentStateToProto(s domain.AgentState) atsapbxv1.AgentState {
	switch s {
	case domain.AgentLoggedOut:
		return atsapbxv1.AgentState_AGENT_STATE_LOGGED_OUT
	case domain.AgentReady:
		return atsapbxv1.AgentState_AGENT_STATE_READY
	case domain.AgentReserved:
		return atsapbxv1.AgentState_AGENT_STATE_RESERVED
	case domain.AgentBusy:
		return atsapbxv1.AgentState_AGENT_STATE_BUSY
	case domain.AgentWrapUp:
		return atsapbxv1.AgentState_AGENT_STATE_WRAP_UP
	case domain.AgentNotReady:
		return atsapbxv1.AgentState_AGENT_STATE_NOT_READY
	default:
		return atsapbxv1.AgentState_AGENT_STATE_UNSPECIFIED
	}
}

func toProtoAgent(v ports.AgentView) *atsapbxv1.Agent {
	a := v.Record.Agent
	out := &atsapbxv1.Agent{
		PrincipalId:       v.Record.PrincipalID.String(),
		DisplayName:       v.DisplayName,
		State:             agentStateToProto(a.State),
		ReasonCode:        a.Reason,
		ReasonLabel:       v.ReasonLabel,
		PendingState:      agentStateToProto(a.PendingState),
		PendingReasonCode: a.PendingReason,
		ExtensionNumber:   v.ExtensionNumber,
		CallsSinceLogin:   int32(min(a.CallsSinceLogin, math.MaxInt32)), //nolint:gosec // bounded above
		Version:           v.Record.Version,
	}
	if !v.Record.StateSince.IsZero() {
		out.StateSince = timestamppb.New(v.Record.StateSince)
	}
	if a.State == domain.AgentWrapUp && !a.WrapUpUntil.IsZero() {
		out.WrapupUntil = timestamppb.New(a.WrapUpUntil)
	}
	return out
}

func toProtoReasonCode(c ports.ReasonCode) *atsapbxv1.ReasonCode {
	return &atsapbxv1.ReasonCode{
		Code:              c.Code,
		Label:             c.Label,
		PhoneDigits:       c.PhoneDigits,
		Productive:        c.Productive,
		AlertAfterMinutes: int32(min(max(c.AlertAfterMinutes, 0), 480)),
		IsDefault:         c.IsDefault,
		Enabled:           c.Enabled,
		System:            c.System,
	}
}

func toProtoAgentSettings(s ports.AgentSettings) *atsapbxv1.AgentSettings {
	login := atsapbxv1.AgentLoginState_AGENT_LOGIN_STATE_READY
	if s.LoginNotReady {
		login = atsapbxv1.AgentLoginState_AGENT_LOGIN_STATE_NOT_READY
	}
	return &atsapbxv1.AgentSettings{
		LoginState:          login,
		OfflineGraceSeconds: int32(min(max(s.OfflineGraceSeconds, 0), 600)),
	}
}
