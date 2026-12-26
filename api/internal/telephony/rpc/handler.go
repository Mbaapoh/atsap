// Package rpc implements telephony-core's public ConnectRPC API
// (docs/hld/01-architecture.md §3.1). Reads go through
// application.CallQueries, not CallService: a query reads the durable
// store, not the orchestrator's transient in-flight working set (D-31),
// and CallQueries is where the D-88 role rule is applied
// (calls-role-scoping design D2). The handler keeps validation and wire
// mapping only.
package rpc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"atsap-api/internal/shared/wire"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/genproto/atsapbx/v1/atsapbxv1connect"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/application"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

// TelephonyHandler implements atsapbxv1connect.TelephonyServiceHandler.
type TelephonyHandler struct {
	queries *application.CallQueries
}

var _ atsapbxv1connect.TelephonyServiceHandler = (*TelephonyHandler)(nil)

// NewTelephonyHandler returns a handler reading calls through queries.
func NewTelephonyHandler(queries *application.CallQueries) *TelephonyHandler {
	return &TelephonyHandler{queries: queries}
}

// errUnauthenticated answers a request that reached the handler without
// an identity; the interceptor normally refuses it first. A fresh error
// each time, since connect errors carry mutable metadata.
func errUnauthenticated() error {
	return connect.NewError(connect.CodeUnauthenticated, errors.New("authentication required"))
}

// maxCallPage caps a ListCalls page; 50 when the caller names none.
const maxCallPage = 200

// ListCalls returns the tenant's calls, newest first (console-apis-phase-a
// design D5). The interceptor authenticates and refuses a body tenant
// that is not the token's; CallQueries narrows a caller without an
// administrator or supervisor role to the calls they took part in (D-88).
// No request field names a participant, so nothing on the wire can widen
// it. CallSummary has no participant or endpoint field, so no engine
// identifier can be listed.
func (h *TelephonyHandler) ListCalls(ctx context.Context, req *connect.Request[atsapbxv1.ListCallsRequest]) (*connect.Response[atsapbxv1.ListCallsResponse], error) {
	tenantID, err := shareddomain.ParseTenantID(req.Msg.GetTenantId())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid tenant_id"))
	}
	filter := ports.CallFilter{State: domain.CallState(req.Msg.GetState()), Direction: domain.Direction(req.Msg.GetDirection())}
	if filter.State != "" && !validCallState(filter.State) {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid state"))
	}
	if filter.Direction != "" && filter.Direction != domain.Inbound && filter.Direction != domain.Outbound && filter.Direction != domain.Internal {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid direction"))
	}
	if ts := req.Msg.GetStartedFrom(); ts != nil {
		filter.From = ts.AsTime()
	}
	if ts := req.Msg.GetStartedTo(); ts != nil {
		filter.To = ts.AsTime()
	}
	limit := int(req.Msg.GetLimit())
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, maxCallPage)

	calls, err := h.queries.ListCalls(ctx, tenantID, filter, limit, max(int(req.Msg.GetOffset()), 0))
	if errors.Is(err, application.ErrNoPrincipal) {
		return nil, errUnauthenticated()
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("call listing failed"))
	}
	out := make([]*atsapbxv1.CallSummary, 0, len(calls))
	for _, c := range calls {
		out = append(out, toCallSummary(c))
	}
	return connect.NewResponse(&atsapbxv1.ListCallsResponse{Calls: out}), nil
}

func validCallState(s domain.CallState) bool {
	switch s {
	case domain.CallInitiated, domain.CallScreening, domain.CallRouting, domain.CallPresenting,
		domain.CallActive, domain.CallDegraded, domain.CallTerminating, domain.CallTerminated:
		return true
	}
	return false
}

func toCallSummary(c ports.CallSummary) *atsapbxv1.CallSummary {
	out := &atsapbxv1.CallSummary{
		CallId: c.ID.String(), Direction: string(c.Direction), State: string(c.State),
		SourceNumber: c.SourceNumber, DestNumber: c.DestNumber,
		StartedAt: timestamppb.New(c.StartedAt), TerminationReason: c.TerminationReason,
	}
	if c.AnsweredAt != nil {
		out.AnsweredAt = timestamppb.New(*c.AnsweredAt)
	}
	if c.EndedAt != nil {
		out.EndedAt = timestamppb.New(*c.EndedAt)
	}
	if c.AnsweredAt != nil && c.EndedAt != nil && c.EndedAt.After(*c.AnsweredAt) {
		out.DurationSeconds = wire.Int32(int64(c.EndedAt.Sub(*c.AnsweredAt) / time.Second))
	}
	return out
}

// GetCall returns a Call's current state and participants. The
// response never contains an Asterisk channel identifier or engine
// endpoint (docs/hld/01-architecture.md §6.2) — proven by
// TestGetCallResponse_NoChannelFieldsInSchema and
// TestGetCall_NoChannelIDInResponseContent here, and by the walking
// skeleton's scan of the body on the wire.
func (h *TelephonyHandler) GetCall(ctx context.Context, req *connect.Request[atsapbxv1.GetCallRequest]) (*connect.Response[atsapbxv1.GetCallResponse], error) {
	tenantID, err := shareddomain.ParseTenantID(req.Msg.GetTenantId())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid tenant_id: %w", err))
	}
	callID, err := shareddomain.ParseCallID(req.Msg.GetCallId())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid call_id: %w", err))
	}

	call, err := h.queries.GetCall(ctx, tenantID, callID)
	switch {
	case errors.Is(err, application.ErrNoPrincipal):
		return nil, errUnauthenticated()
	case errors.Is(err, ports.ErrCallNotFound):
		// One fixed answer for an unknown id, another tenant's id and a
		// call the caller may not read; the store's text is never echoed
		// (calls-role-scoping design D3).
		return nil, connect.NewError(connect.CodeNotFound, errors.New("call not found"))
	case err != nil:
		return nil, connect.NewError(connect.CodeInternal, errors.New("call lookup failed"))
	}

	resp := &atsapbxv1.GetCallResponse{
		CallId:            call.ID.String(),
		TenantId:          call.TenantID.String(),
		State:             string(call.State),
		Direction:         string(call.Direction),
		SourceNumber:      call.SourceNumber,
		DestNumber:        call.DestNumber,
		StartedAt:         timestamppb.New(call.StartedAt),
		TerminationReason: call.TerminationReason,
	}
	if call.AnsweredAt != nil {
		resp.AnsweredAt = timestamppb.New(*call.AnsweredAt)
	}
	if call.EndedAt != nil {
		resp.EndedAt = timestamppb.New(*call.EndedAt)
	}
	for _, p := range call.Participants {
		out := &atsapbxv1.Participant{
			ParticipantId: p.ID.String(),
			Role:          string(p.Role),
			// endpoint_uri is deprecated and never filled: a participant's
			// engine endpoint is an engine identifier (phase-a-hardening D3).
			State:           string(p.State),
			BillableSeconds: wire.Int32(p.BillableSeconds),
		}
		if p.ExtensionID != nil {
			out.ExtensionId = p.ExtensionID.String()
		}
		if p.PrincipalID != nil {
			out.PrincipalId = p.PrincipalID.String()
		}
		resp.Participants = append(resp.Participants, out)
	}
	return connect.NewResponse(resp), nil
}

// TenantID extracts the tenant_id a request body names, for the
// AuthInterceptor's body-vs-token tenant rule. It lives here, next to the
// generated types, so the interceptor never has to import the proto
// package — the same arrangement identity/rpc.TenantID uses.
//
// Before the auth cutover this service was mounted without the
// interceptor and GetCall took whatever tenant the caller supplied, which
// meant anyone reaching the port could read any tenant's call. The
// interceptor now refuses a body tenant that is not the token's, and this
// is what tells it which field to compare.
func TenantID(request any) (string, bool) {
	switch r := request.(type) {
	case *atsapbxv1.GetCallRequest:
		return r.GetTenantId(), r.GetTenantId() != ""
	case *atsapbxv1.ListCallsRequest:
		return r.GetTenantId(), r.GetTenantId() != ""
	default:
		return "", false
	}
}
