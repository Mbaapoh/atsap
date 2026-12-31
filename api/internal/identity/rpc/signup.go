package rpc

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/identity/application"
	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/ports"
)

// Self sign-up (D-111, design D10): the public BeginGoogleSignUp, the
// sign-up refusal detail, and the platform administrator's settings.

func (h *AuthHandler) BeginGoogleSignUp(ctx context.Context, req *connect.Request[atsapbxv1.BeginGoogleSignUpRequest]) (*connect.Response[atsapbxv1.BeginGoogleSignUpResponse], error) {
	r, err := h.svc.BeginGoogleSignUp(h.withSource(ctx, req),
		req.Msg.GetCompanyName(), req.Msg.GetTermsVersion(), req.Msg.GetReturnTo())
	if err != nil {
		return nil, mapSignUpErr(err)
	}
	return connect.NewResponse(&atsapbxv1.BeginGoogleSignUpResponse{RedirectUrl: r.URL}), nil
}

// refusalReasons maps each application reason to its proto reason and
// status code (auth.proto BeginGoogleSignUp, SignUpRefusal).
var refusalReasons = map[application.SignUpReason]struct {
	reason atsapbxv1.SignUpRefusalReason
	code   connect.Code
	text   string
}{
	application.SignUpUnavailable:      {atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_UNAVAILABLE, connect.CodeFailedPrecondition, "Sign-up is not available"},
	application.SignUpCompanyName:      {atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_COMPANY_NAME, connect.CodeInvalidArgument, "Enter your company name (up to 100 characters)"},
	application.SignUpTerms:            {atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_TERMS, connect.CodeInvalidArgument, "Accept the terms to continue"},
	application.SignUpThrottled:        {atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_THROTTLED, connect.CodeResourceExhausted, "Too many sign-up attempts. Try again later"},
	application.SignUpClosed:           {atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_CLOSED, connect.CodeFailedPrecondition, "Sign-up is closed right now"},
	application.SignUpEmailExists:      {atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_EMAIL_EXISTS, connect.CodeFailedPrecondition, "You already have an account. Sign in instead"},
	application.SignUpDomainBlocked:    {atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_DOMAIN_BLOCKED, connect.CodeFailedPrecondition, "Use a work or personal email that isn't temporary"},
	application.SignUpDomainNotAllowed: {atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_DOMAIN_NOT_ALLOWED, connect.CodeFailedPrecondition, "Sign-up isn't open to this email domain"},
	application.SignUpAlreadyTrialled:  {atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_ALREADY_TRIALLED, connect.CodeFailedPrecondition, "This email has already had a trial"},
	application.SignUpTrialEnded:       {atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_TRIAL_ENDED, connect.CodeFailedPrecondition, "Your trial has ended"},
}

// mapSignUpErr maps a sign-up refusal to its code with a SignUpRefusal
// detail; anything else goes through mapErr. The detail carries no email,
// token, code, state, verifier or nonce.
func mapSignUpErr(err error) error {
	var refused *application.SignUpRefusedError
	if !errors.As(err, &refused) {
		return mapErr(err)
	}
	m, ok := refusalReasons[refused.Reason]
	if !ok {
		return mapErr(err)
	}
	cerr := connect.NewError(m.code, errors.New(m.text))
	detail := &atsapbxv1.SignUpRefusal{Reason: m.reason, OperatorContact: refused.OperatorContact}
	if refused.RetryAfter > 0 {
		secs := int32((refused.RetryAfter.Seconds()) + 0.999)
		detail.RetryAfterSeconds = secs
	}
	if d, derr := connect.NewErrorDetail(detail); derr == nil {
		cerr.AddDetail(d)
	}
	return cerr
}

func toProtoSignUpOutcome(o application.SignUpOutcome) atsapbxv1.SignUpOutcome {
	switch o {
	case application.SignUpTenantCreated:
		return atsapbxv1.SignUpOutcome_SIGN_UP_OUTCOME_TENANT_CREATED
	case application.SignUpExistingSignedIn:
		return atsapbxv1.SignUpOutcome_SIGN_UP_OUTCOME_EXISTING_ACCOUNT_SIGNED_IN
	default:
		return atsapbxv1.SignUpOutcome_SIGN_UP_OUTCOME_UNSPECIFIED
	}
}

func toProtoTrialState(s domain.TrialState) atsapbxv1.TrialState {
	switch s {
	case domain.TrialActive:
		return atsapbxv1.TrialState_TRIAL_STATE_ACTIVE
	case domain.TrialExpired:
		return atsapbxv1.TrialState_TRIAL_STATE_EXPIRED
	case domain.TrialPurgeDue:
		return atsapbxv1.TrialState_TRIAL_STATE_PURGE_DUE
	case domain.TrialConverted:
		return atsapbxv1.TrialState_TRIAL_STATE_CONVERTED
	default:
		return atsapbxv1.TrialState_TRIAL_STATE_UNSPECIFIED
	}
}

// --- settings (platform administrators) -----------------------------------

func (h *IdentityHandler) GetSignUpSettings(ctx context.Context, req *connect.Request[atsapbxv1.GetSignUpSettingsRequest]) (*connect.Response[atsapbxv1.GetSignUpSettingsResponse], error) {
	tc, err := requireContext(ctx)
	if err != nil {
		return nil, err
	}
	view, err := h.svc.GetSignUpSettings(ctx, h.actor(tc, req), tc.TenantID)
	if err != nil {
		return nil, mapSettingsErr(err)
	}
	return connect.NewResponse(&atsapbxv1.GetSignUpSettingsResponse{
		Settings: toProtoSignUpSettings(view.Settings), Etag: view.Etag,
		UpdatedAt: timestamppb.New(view.Settings.UpdatedAt),
	}), nil
}

func (h *IdentityHandler) UpdateSignUpSettings(ctx context.Context, req *connect.Request[atsapbxv1.UpdateSignUpSettingsRequest]) (*connect.Response[atsapbxv1.UpdateSignUpSettingsResponse], error) {
	tc, err := requireContext(ctx)
	if err != nil {
		return nil, err
	}
	in := req.Msg.GetSettings()
	if in == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("settings are required"))
	}
	view, err := h.svc.UpdateSignUpSettings(ctx, h.actor(tc, req), tc.UserID, tc.TenantID,
		fromProtoSignUpSettings(in), req.Msg.GetEtag())
	if err != nil {
		return nil, mapSettingsErr(err)
	}
	return connect.NewResponse(&atsapbxv1.UpdateSignUpSettingsResponse{
		Settings: toProtoSignUpSettings(view.Settings), Etag: view.Etag,
		UpdatedAt: timestamppb.New(view.Settings.UpdatedAt),
	}), nil
}

// mapSettingsErr names the field for a validation error: the message is
// the application's own fixed text (plus, for a malformed domain, the
// domain the administrator typed), never internal detail.
func mapSettingsErr(err error) error {
	switch {
	case errors.Is(err, ports.ErrStale):
		return connect.NewError(connect.CodeAborted, errors.New("someone else changed these settings; reload"))
	case errors.Is(err, ports.ErrInvalidInput):
		msg := strings.TrimPrefix(err.Error(), ports.ErrInvalidInput.Error()+": ")
		if msg == err.Error() {
			msg = "invalid input"
		}
		return connect.NewError(connect.CodeInvalidArgument, errors.New(msg))
	case errors.Is(err, ports.ErrNotConfigured):
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("self sign-up is not available on this installation"))
	default:
		return mapErr(err)
	}
}

func toProtoSignUpSettings(s ports.SignUpSettings) *atsapbxv1.SignUpSettings {
	return &atsapbxv1.SignUpSettings{
		Enabled: s.Enabled, ResidencyZone: s.ResidencyZone,
		TrialDays: int32(s.Trial.Days), TrialMaxExtensions: int32(s.Trial.MaxExtensions), //nolint:gosec // bounded by Validate and the table CHECKs
		TrialMaxConcurrentCalls: int32(s.Trial.MaxConcurrentCalls), //nolint:gosec // bounded
		AllowedDomains:          s.AllowedDomains, BlockedDomains: s.BlockedDomains, UnblockedDomains: s.UnblockedDomains,
		PerAddressBeginsPerHour: int32(s.PerAddressBeginsPerHour), PerAddressTrialsPerDay: int32(s.PerAddressTrialsPerDay), //nolint:gosec // bounded
		GlobalTrialsPerHour: int32(s.GlobalTrialsPerHour), GlobalTrialsPerDay: int32(s.GlobalTrialsPerDay), //nolint:gosec // bounded
		TermsUrl: s.TermsURL, TermsVersion: s.TermsVersion, OperatorContact: s.OperatorContact,
	}
}

func fromProtoSignUpSettings(p *atsapbxv1.SignUpSettings) ports.SignUpSettings {
	return ports.SignUpSettings{
		Enabled: p.GetEnabled(), ResidencyZone: p.GetResidencyZone(),
		Trial: domain.TrialTerms{Days: int(p.GetTrialDays()), MaxExtensions: int(p.GetTrialMaxExtensions()),
			MaxConcurrentCalls: int(p.GetTrialMaxConcurrentCalls())},
		AllowedDomains: p.GetAllowedDomains(), BlockedDomains: p.GetBlockedDomains(), UnblockedDomains: p.GetUnblockedDomains(),
		PerAddressBeginsPerHour: int(p.GetPerAddressBeginsPerHour()), PerAddressTrialsPerDay: int(p.GetPerAddressTrialsPerDay()),
		GlobalTrialsPerHour: int(p.GetGlobalTrialsPerHour()), GlobalTrialsPerDay: int(p.GetGlobalTrialsPerDay()),
		TermsURL: p.GetTermsUrl(), TermsVersion: p.GetTermsVersion(), OperatorContact: p.GetOperatorContact(),
	}
}
