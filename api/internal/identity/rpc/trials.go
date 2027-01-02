package rpc

import (
	"context"
	"errors"
	"strconv"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/identity/application"
	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// The trial RPCs (self-signup-google task 3.4, design D4 and D10): platform
// administrators only, through AuthorizeSystem, so the TENANT_ADMIN
// wildcard never matches them and a trial's own administrator is
// PERMISSION_DENIED with the trial unchanged. Authorization runs before
// any argument is read, so a refused caller learns nothing about which
// tenants have trials.

const (
	actionTrialRead   = "tenant.trial.read"
	actionTrialManage = "tenant.trial.manage"
)

// The refusal texts of the 3.0c contract (identity.proto comments); the
// console shows them as they are.
const (
	trialTextExtendBounds    = "Extend by 1 to 30 days"
	trialTextConverted       = "This trial has been converted"
	trialTextAlreadyEnded    = "This trial has already ended"
	trialTextPurgeDueApprove = "Extend this trial before approving outbound calls"
	trialTextNotFound        = "No trial for this tenant"
	trialTextStale           = "Someone else changed this trial; reload"
	trialTextRefused         = "This trial cannot change that way now"
)

// trialRefusal is a refusal carrying the contract's text as it is: the
// console matches it, so it keeps its capital and wording.
func trialRefusal(code connect.Code, text string) error {
	return connect.NewError(code, errors.New(text))
}

// authorizeSystem requires a system-scope binding for action and returns
// the caller's context and audit actor.
func (h *IdentityHandler) authorizeSystem(ctx context.Context, action string, req connect.AnyRequest) (*ports.TenantContext, application.Actor, error) {
	tc, err := requireContext(ctx)
	if err != nil {
		return nil, application.Actor{}, err
	}
	if err := h.svc.AuthorizeSystem(ctx, tc.PrincipalID, tc.TenantID, action); err != nil {
		return nil, application.Actor{}, mapErr(err)
	}
	return tc, h.actor(tc, req), nil
}

func (h *IdentityHandler) ListTrials(ctx context.Context, req *connect.Request[atsapbxv1.ListTrialsRequest]) (*connect.Response[atsapbxv1.ListTrialsResponse], error) {
	if _, _, err := h.authorizeSystem(ctx, actionTrialRead, req); err != nil {
		return nil, err
	}
	var state domain.TrialState
	if s := req.Msg.GetState(); s != atsapbxv1.TrialState_TRIAL_STATE_UNSPECIFIED {
		var ok bool
		if state, ok = trialStateFromProto(s); !ok {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("unknown trial state"))
		}
	}
	page, err := h.svc.ListTrials(ctx, application.TrialFilter{
		State: state, Limit: int(req.Msg.GetLimit()), Offset: int(req.Msg.GetOffset()),
	})
	if err != nil {
		return nil, mapTrialErr(err)
	}
	out := &atsapbxv1.ListTrialsResponse{
		Trials:        make([]*atsapbxv1.Trial, 0, len(page.Trials)),
		PurgeDueCount: int32(page.PurgeDueCount), //nolint:gosec // bounded by the licence's tenant count
	}
	for _, v := range page.Trials {
		out.Trials = append(out.Trials, toProtoTrial(v))
	}
	return connect.NewResponse(out), nil
}

// trialMutation is what the four mutations share: authorization, the
// tenant id and etag, the operation and the answer with the new etag.
// days is for Extend only, and is checked (1-30) after authorization.
func (h *IdentityHandler) trialMutation(ctx context.Context, req connect.AnyRequest, tenantRaw, etag string, days int32,
	op func(context.Context, application.TrialRequest) (ports.TrialRecord, error)) (*atsapbxv1.Trial, error) {
	tc, actor, err := h.authorizeSystem(ctx, actionTrialManage, req)
	if err != nil {
		return nil, err
	}
	if _, ok := req.Any().(*atsapbxv1.ExtendTrialRequest); ok && (days < domain.MinTrialExtendDays || days > domain.MaxTrialExtendDays) {
		return nil, trialRefusal(connect.CodeInvalidArgument, trialTextExtendBounds)
	}
	tenant, err := shareddomain.ParseTenantID(tenantRaw)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid tenant_id"))
	}
	if etag == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("etag is required"))
	}
	version, err := strconv.ParseInt(etag, 10, 64)
	if err != nil {
		// Not an etag this server issued: it cannot be current.
		return nil, trialRefusal(connect.CodeAborted, trialTextStale)
	}
	if _, err := op(ctx, application.TrialRequest{
		Actor: actor, By: tc.UserID, Tenant: tenant, IfVersion: version, Days: int(days),
	}); err != nil {
		return nil, mapTrialErr(err)
	}
	v, err := h.svc.TrialViewOf(ctx, tenant)
	if err != nil {
		return nil, mapTrialErr(err)
	}
	return toProtoTrial(v), nil
}

func (h *IdentityHandler) ApproveTrialOutbound(ctx context.Context, req *connect.Request[atsapbxv1.ApproveTrialOutboundRequest]) (*connect.Response[atsapbxv1.ApproveTrialOutboundResponse], error) {
	t, err := h.trialMutation(ctx, req, req.Msg.GetTenantId(), req.Msg.GetEtag(), 0, h.svc.ApproveTrialOutbound)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&atsapbxv1.ApproveTrialOutboundResponse{Trial: t, Etag: t.GetEtag()}), nil
}

func (h *IdentityHandler) ExtendTrial(ctx context.Context, req *connect.Request[atsapbxv1.ExtendTrialRequest]) (*connect.Response[atsapbxv1.ExtendTrialResponse], error) {
	t, err := h.trialMutation(ctx, req, req.Msg.GetTenantId(), req.Msg.GetEtag(), req.Msg.GetDays(), h.svc.ExtendTrial)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&atsapbxv1.ExtendTrialResponse{Trial: t, Etag: t.GetEtag()}), nil
}

func (h *IdentityHandler) EndTrial(ctx context.Context, req *connect.Request[atsapbxv1.EndTrialRequest]) (*connect.Response[atsapbxv1.EndTrialResponse], error) {
	t, err := h.trialMutation(ctx, req, req.Msg.GetTenantId(), req.Msg.GetEtag(), 0, h.svc.EndTrial)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&atsapbxv1.EndTrialResponse{Trial: t, Etag: t.GetEtag()}), nil
}

func (h *IdentityHandler) ConvertTrial(ctx context.Context, req *connect.Request[atsapbxv1.ConvertTrialRequest]) (*connect.Response[atsapbxv1.ConvertTrialResponse], error) {
	t, err := h.trialMutation(ctx, req, req.Msg.GetTenantId(), req.Msg.GetEtag(), 0, h.svc.ConvertTrial)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&atsapbxv1.ConvertTrialResponse{Trial: t, Etag: t.GetEtag()}), nil
}

// mapTrialErr maps the domain's trial refusals to the contract's codes
// and texts; anything else goes through mapErr.
func mapTrialErr(err error) error {
	switch {
	case errors.Is(err, ports.ErrStale):
		return trialRefusal(connect.CodeAborted, trialTextStale)
	case errors.Is(err, ports.ErrNotFound):
		return trialRefusal(connect.CodeNotFound, trialTextNotFound)
	case errors.Is(err, domain.ErrTrialConverted):
		return trialRefusal(connect.CodeFailedPrecondition, trialTextConverted)
	case errors.Is(err, domain.ErrTrialAlreadyEnded):
		return trialRefusal(connect.CodeFailedPrecondition, trialTextAlreadyEnded)
	case errors.Is(err, domain.ErrTrialApprovePurgeDue):
		return trialRefusal(connect.CodeFailedPrecondition, trialTextPurgeDueApprove)
	case errors.Is(err, domain.ErrTrialExtendOutOfRange):
		return trialRefusal(connect.CodeInvalidArgument, trialTextExtendBounds)
	case errors.Is(err, domain.ErrTrialTransitionRefused), errors.Is(err, domain.ErrTrialEventNotDue):
		return trialRefusal(connect.CodeFailedPrecondition, trialTextRefused)
	case errors.Is(err, ports.ErrInvalidInput):
		return mapSettingsErr(err)
	default:
		return mapErr(err)
	}
}

func trialStateFromProto(s atsapbxv1.TrialState) (domain.TrialState, bool) {
	switch s {
	case atsapbxv1.TrialState_TRIAL_STATE_ACTIVE:
		return domain.TrialActive, true
	case atsapbxv1.TrialState_TRIAL_STATE_EXPIRED:
		return domain.TrialExpired, true
	case atsapbxv1.TrialState_TRIAL_STATE_PURGE_DUE:
		return domain.TrialPurgeDue, true
	case atsapbxv1.TrialState_TRIAL_STATE_CONVERTED:
		return domain.TrialConverted, true
	default:
		return "", false
	}
}

func optTime(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func toProtoTrial(v application.TrialView) *atsapbxv1.Trial {
	t := v.TrialLifecycle
	out := &atsapbxv1.Trial{
		TenantId: v.Tenant.String(), TenantName: v.TenantName, State: toProtoTrialState(t.State),
		StartedAt: timestamppb.New(t.StartedAt), ExpiredAt: optTime(t.ExpiredAt),
		PurgeDueAt: optTime(t.PurgeDueAt), ConvertedAt: optTime(t.ConvertedAt),
		ExtensionsUsed:     int32(v.ExtensionsUsed), //nolint:gosec // bounded by the licence's extension cap
		OutboundApprovedAt: optTime(t.OutboundApprovedAt),
		AdminEmail:         v.AdminEmail, Etag: strconv.FormatInt(v.Version, 10),
	}
	if t.State != domain.TrialConverted {
		out.EndsAt = timestamppb.New(t.EndsAt)
	}
	if t.MaxExtensions != nil {
		out.MaxExtensions = int32(*t.MaxExtensions) //nolint:gosec // bounded by the table CHECK (1-50)
	}
	if t.MaxConcurrentCalls != nil {
		out.MaxConcurrentCalls = int32(*t.MaxConcurrentCalls) //nolint:gosec // bounded by the table CHECK (1-20)
	}
	return out
}
