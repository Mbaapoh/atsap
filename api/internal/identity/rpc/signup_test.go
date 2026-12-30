package rpc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/genproto/atsapbx/v1/atsapbxv1connect"
	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/memstore"
	"atsap-api/internal/identity/ports"
	"atsap-api/internal/identity/rpc"
)

// Wire tests for self sign-up (self-signup-google task 1.4): the handlers
// behind real Connect clients over HTTP.

type signUpWire struct {
	*authEnv
	su       *memstore.SignUp
	g        *rpcFakeGoogle
	auth     atsapbxv1connect.AuthServiceClient
	identity *rpc.IdentityHandler
}

func newSignUpWire(t *testing.T) *signUpWire {
	t.Helper()
	e := newAuthEnv(t)
	su := memstore.NewSignUp(e.st)
	st, err := su.GetSignUpSettings(context.Background())
	require.NoError(t, err)
	st.Enabled, st.TermsURL, st.TermsVersion = true, "https://example.test/terms", "2026-12"
	st.PerAddressBeginsPerHour = 3
	su.SetSignUpSettings(st)
	g := &rpcFakeGoogle{assertion: ports.FederatedAssertion{
		Issuer: "https://accounts.example.test", Subject: "sub-new", Email: "ana@newco.example", EmailVerified: true,
	}}
	svc := e.svc.WithGoogle(g, "https://accounts.example.test").WithSignUp(su, su, su)
	e.svc = svc
	mux := http.NewServeMux()
	mux.Handle(atsapbxv1connect.NewAuthServiceHandler(rpc.NewAuthHandler(svc, rpc.SourceResolver{}, false)))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &signUpWire{authEnv: e, su: su, g: g,
		auth: atsapbxv1connect.NewAuthServiceClient(srv.Client(), srv.URL), identity: rpc.NewIdentityHandler(svc)}
}

func (w *signUpWire) begin(t *testing.T, company, terms string) (*connect.Response[atsapbxv1.BeginGoogleSignUpResponse], error) {
	t.Helper()
	return w.auth.BeginGoogleSignUp(context.Background(), connect.NewRequest(&atsapbxv1.BeginGoogleSignUpRequest{
		CompanyName: company, TermsVersion: terms, ReturnTo: "/"}))
}

func (w *signUpWire) complete(t *testing.T, redirect string) (*connect.Response[atsapbxv1.SignInResponse], error) {
	t.Helper()
	return w.auth.CompleteGoogleSignIn(context.Background(), connect.NewRequest(&atsapbxv1.CompleteGoogleSignInRequest{
		Code: "c", State: googleState(t, redirect)}))
}

// refusalOf returns the SignUpRefusal detail of a Connect error.
func refusalOf(t *testing.T, err error, code connect.Code) *atsapbxv1.SignUpRefusal {
	t.Helper()
	requireCode(t, err, code)
	var cerr *connect.Error
	require.ErrorAs(t, err, &cerr)
	for _, d := range cerr.Details() {
		v, derr := d.Value()
		require.NoError(t, derr)
		if r, ok := v.(*atsapbxv1.SignUpRefusal); ok {
			return r
		}
	}
	t.Fatalf("no SignUpRefusal detail on %v", err)
	return nil
}

func TestSignUpWire_OptionsCarryTheFlags(t *testing.T) {
	w := newSignUpWire(t)
	opts, err := w.auth.GetSignInOptions(context.Background(), connect.NewRequest(&atsapbxv1.GetSignInOptionsRequest{}))
	require.NoError(t, err)
	assert.True(t, opts.Msg.GetGoogleEnabled())
	assert.True(t, opts.Msg.GetSignupEnabled())
	assert.Equal(t, "https://example.test/terms", opts.Msg.GetSignupTermsUrl())
	assert.Equal(t, "2026-12", opts.Msg.GetSignupTermsVersion())
}

func TestSignUpWire_NewTenantOutcomeAndTrialMembership(t *testing.T) {
	w := newSignUpWire(t)
	begin, err := w.begin(t, "NewCo", "2026-12")
	require.NoError(t, err)
	res, err := w.complete(t, begin.Msg.GetRedirectUrl())
	require.NoError(t, err)
	assert.Equal(t, atsapbxv1.SignUpOutcome_SIGN_UP_OUTCOME_TENANT_CREATED, res.Msg.GetSignupOutcome())
	assert.Equal(t, rpc.RefreshCookie, cookieFrom(t, res.Header()).Name, "the normal session cookie")
	require.Len(t, res.Msg.GetMemberships(), 1)
	m := res.Msg.GetMemberships()[0]
	assert.Equal(t, "NewCo", m.GetTenantName())
	assert.True(t, m.GetTrial())
	assert.Equal(t, atsapbxv1.TrialState_TRIAL_STATE_ACTIVE, m.GetTrialState())
	assert.Equal(t, w.now.Add(14*24*3600e9).Unix(), m.GetTrialEndsAt().AsTime().Unix())
	assert.False(t, m.GetTrialOutboundApproved())

	// Refresh carries the same trial fields.
	refreshed, err := w.auth.RefreshSession(context.Background(), withCookie(&atsapbxv1.RefreshSessionRequest{}, cookieFrom(t, res.Header())))
	require.NoError(t, err)
	require.Len(t, refreshed.Msg.GetMemberships(), 1)
	assert.True(t, refreshed.Msg.GetMemberships()[0].GetTrial())

	body, err := protojson.Marshal(res.Msg)
	require.NoError(t, err)
	assert.NotContains(t, string(body), googleState(t, begin.Msg.GetRedirectUrl()))
}

func TestSignUpWire_LinkedPersonOutcome(t *testing.T) {
	w := newSignUpWire(t)
	tenant := w.seedTenant(t, "Acme")
	ana := w.seedUser(t, tenant, "ana", "correct horse battery", "AGENT", "")
	require.NoError(t, w.st.LinkFederatedIdentity(context.Background(), ports.FederatedIdentity{
		Issuer: "https://accounts.example.test", Subject: "sub-new", Email: "ana@example.test", UserID: ana.principal.UserID,
	}))
	begin, err := w.begin(t, "NewCo", "2026-12")
	require.NoError(t, err)
	res, err := w.complete(t, begin.Msg.GetRedirectUrl())
	require.NoError(t, err)
	assert.Equal(t, atsapbxv1.SignUpOutcome_SIGN_UP_OUTCOME_EXISTING_ACCOUNT_SIGNED_IN, res.Msg.GetSignupOutcome())
	require.Len(t, res.Msg.GetMemberships(), 1)
	assert.False(t, res.Msg.GetMemberships()[0].GetTrial(), "an ordinary tenant is not a trial")
}

func TestSignUpWire_RefusalsCarryCodeAndReason(t *testing.T) {
	w := newSignUpWire(t)
	_, err := w.begin(t, "", "2026-12")
	assert.Equal(t, atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_COMPANY_NAME, refusalOf(t, err, connect.CodeInvalidArgument).GetReason())
	_, err = w.begin(t, "NewCo", "2020-01")
	assert.Equal(t, atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_TERMS, refusalOf(t, err, connect.CodeInvalidArgument).GetReason())

	// The begin limit is 3 an hour. A bad name or terms is refused before
	// the limit counts (only refusals after Google count, design D1).
	for range 3 {
		_, err = w.begin(t, "NewCo", "2026-12")
		require.NoError(t, err)
	}
	_, err = w.begin(t, "NewCo", "2026-12")
	r := refusalOf(t, err, connect.CodeResourceExhausted)
	assert.Equal(t, atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_THROTTLED, r.GetReason())
	assert.Positive(t, r.GetRetryAfterSeconds())
	assert.LessOrEqual(t, r.GetRetryAfterSeconds(), int32(3600))
}

func TestSignUpWire_CallbackRefusalAndUnverifiedEmail(t *testing.T) {
	w := newSignUpWire(t)
	tenant := w.seedTenant(t, "Acme")
	w.seedUser(t, tenant, "ana", "correct horse battery", "AGENT", "")
	w.g.assertion.Email = "ana@example.test"
	begin, err := w.begin(t, "NewCo", "2026-12")
	require.NoError(t, err)
	_, err = w.complete(t, begin.Msg.GetRedirectUrl())
	assert.Equal(t, atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_EMAIL_EXISTS, refusalOf(t, err, connect.CodeFailedPrecondition).GetReason())

	w.g.assertion = ports.FederatedAssertion{Issuer: "https://accounts.example.test", Subject: "sub-2", Email: "bo@newco.example", EmailVerified: false}
	begin, err = w.begin(t, "NewCo", "2026-12")
	require.NoError(t, err)
	_, err = w.complete(t, begin.Msg.GetRedirectUrl())
	requireCode(t, err, connect.CodeUnauthenticated)
	var cerr *connect.Error
	require.ErrorAs(t, err, &cerr)
	assert.Empty(t, cerr.Details(), "an unverified email carries no reason: it is a refused Google sign-in")
}

func TestSignUpWire_ClosedWhenUnlicensed(t *testing.T) {
	w := newSignUpWire(t)
	w.st.TenantCapErr = ports.ErrNotLicensed
	_, err := w.begin(t, "NewCo", "2026-12")
	assert.Equal(t, atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_CLOSED, refusalOf(t, err, connect.CodeFailedPrecondition).GetReason())
}

func TestSignUpWire_SettingsPlatformOnlyEtagAndFieldErrors(t *testing.T) {
	w := newSignUpWire(t)
	tenant := w.seedTenant(t, "Acme")
	admin := w.seedUser(t, tenant, "admin", "admin-password-1", "TENANT_ADMIN", domain.ScopeTenant)
	op := w.seedUser(t, tenant, "op", "op-password-123", "PLATFORM_ADMIN", domain.ScopeSystem)

	_, err := w.identity.GetSignUpSettings(admin.ctx, connect.NewRequest(&atsapbxv1.GetSignUpSettingsRequest{}))
	requireCode(t, err, connect.CodePermissionDenied)

	got, err := w.identity.GetSignUpSettings(op.ctx, connect.NewRequest(&atsapbxv1.GetSignUpSettingsRequest{}))
	require.NoError(t, err)
	assert.True(t, got.Msg.GetSettings().GetEnabled())
	assert.Equal(t, int32(14), got.Msg.GetSettings().GetTrialDays())
	require.NotEmpty(t, got.Msg.GetEtag())

	update := func(s *atsapbxv1.SignUpSettings, etag string) error {
		_, err := w.identity.UpdateSignUpSettings(op.ctx, connect.NewRequest(&atsapbxv1.UpdateSignUpSettingsRequest{Settings: s, Etag: etag}))
		return err
	}
	bad := got.Msg.GetSettings()
	bad.TrialDays = 91
	err = update(bad, got.Msg.GetEtag())
	requireCode(t, err, connect.CodeInvalidArgument)
	assert.Contains(t, err.Error(), "1-90 days", "the error names the field's range")

	next := got.Msg.GetSettings()
	next.TrialDays = 30
	w.now = w.now.Add(60e9)
	updated, err := w.identity.UpdateSignUpSettings(op.ctx, connect.NewRequest(&atsapbxv1.UpdateSignUpSettingsRequest{Settings: next, Etag: got.Msg.GetEtag()}))
	require.NoError(t, err)
	assert.Equal(t, int32(30), updated.Msg.GetSettings().GetTrialDays())
	assert.NotEqual(t, got.Msg.GetEtag(), updated.Msg.GetEtag())

	err = update(next, got.Msg.GetEtag())
	requireCode(t, err, connect.CodeAborted)
	assert.Contains(t, err.Error(), "reload")
	_, err = w.identity.UpdateSignUpSettings(admin.ctx, connect.NewRequest(&atsapbxv1.UpdateSignUpSettingsRequest{Settings: next, Etag: updated.Msg.GetEtag()}))
	requireCode(t, err, connect.CodePermissionDenied)
}
