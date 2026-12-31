package application_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/identity/application"
	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/memstore"
	"atsap-api/internal/identity/ports"
)

// Self sign-up (D-111, design D1), over memstore and a fake Google.

const googleIssuer = "https://accounts.example.test"

type signUpRig struct {
	*acct
	su  *memstore.SignUp
	g   *fakeGoogle
	svc *application.Service
}

func newSignUpRig(t *testing.T) *signUpRig {
	t.Helper()
	a := newAcct(t)
	su := memstore.NewSignUp(a.st)
	st, err := su.GetSignUpSettings(context.Background())
	require.NoError(t, err)
	st.Enabled, st.TermsURL, st.TermsVersion = true, "https://example.test/terms", "2026-12"
	su.SetSignUpSettings(st)
	g := &fakeGoogle{assertion: ports.FederatedAssertion{
		Issuer: googleIssuer, Subject: "sub-new", Email: "ana@newco.example", EmailVerified: true,
	}}
	return &signUpRig{acct: a, su: su, g: g, svc: a.svc.WithGoogle(g, googleIssuer).WithSignUp(su, su, su)}
}

func (r *signUpRig) settings(t *testing.T, edit func(*ports.SignUpSettings)) {
	t.Helper()
	st, err := r.su.GetSignUpSettings(context.Background())
	require.NoError(t, err)
	edit(&st)
	r.su.SetSignUpSettings(st)
}

func srcCtx(addr string) context.Context {
	return application.WithSource(context.Background(), addr)
}

// signUp runs begin and the callback from addr, as Google answers now.
func (r *signUpRig) signUp(t *testing.T, addr, company string) (application.GoogleResult, error) {
	t.Helper()
	ctx := srcCtx(addr)
	begin, err := r.svc.BeginGoogleSignUp(ctx, company, "2026-12", "/")
	if err != nil {
		return application.GoogleResult{}, err
	}
	return r.svc.CompleteGoogleSignIn(ctx, begin.State, "code")
}

func refusal(t *testing.T, err error) application.SignUpReason {
	t.Helper()
	var r *application.SignUpRefusedError
	require.True(t, errors.As(err, &r), "want a sign-up refusal, got %v", err)
	return r.Reason
}

func (r *signUpRig) eventKinds() []string {
	out := []string{}
	for _, e := range r.st.Events {
		out = append(out, string(e.Kind))
	}
	return out
}

func TestSignUp_EnabledWithGoogleIsOffered(t *testing.T) {
	r := newSignUpRig(t)
	opts, err := r.svc.SignUpOptions(context.Background())
	require.NoError(t, err)
	assert.Equal(t, application.SignUpOptions{Enabled: true, TermsURL: "https://example.test/terms", TermsVersion: "2026-12"}, opts)

	r.settings(t, func(s *ports.SignUpSettings) { s.Enabled = false })
	opts, err = r.svc.SignUpOptions(context.Background())
	require.NoError(t, err)
	assert.False(t, opts.Enabled, "off in the settings is not offered")
	_, err = r.svc.BeginGoogleSignUp(srcCtx("192.0.2.1"), "NewCo", "2026-12", "/")
	assert.Equal(t, application.SignUpUnavailable, refusal(t, err))
}

func TestSignUp_EnabledWithoutGoogleIsUnavailable(t *testing.T) {
	r := newSignUpRig(t)
	noGoogle := r.acct.svc.WithSignUp(r.su, r.su, r.su)
	opts, err := noGoogle.SignUpOptions(context.Background())
	require.NoError(t, err)
	assert.False(t, opts.Enabled)
	_, err = noGoogle.BeginGoogleSignUp(srcCtx("192.0.2.1"), "NewCo", "2026-12", "/")
	assert.Equal(t, application.SignUpUnavailable, refusal(t, err))

	noStores, err := r.acct.svc.WithGoogle(r.g, googleIssuer).SignUpOptions(context.Background())
	require.NoError(t, err)
	assert.False(t, noStores.Enabled, "without the sign-up stores, sign-up is never offered")
}

func TestSignUp_NewSubjectCreatesTrialTenant(t *testing.T) {
	r := newSignUpRig(t)
	before := len(r.st.Audit)
	res, err := r.signUp(t, "192.0.2.1", "  NewCo  ")
	require.NoError(t, err)
	assert.Equal(t, application.SignUpTenantCreated, res.SignUpOutcome)
	require.NotNil(t, res.Session.Access, "the new administrator is signed in")
	require.Len(t, res.Session.Memberships, 1)
	m := res.Session.Memberships[0]
	assert.Equal(t, "NewCo", m.TenantName, "the company name is trimmed")
	assert.Equal(t, []string{"TENANT_ADMIN"}, m.Roles)

	require.Len(t, r.su.Trials, 1)
	for _, p := range r.su.Trials {
		assert.Equal(t, domain.TrialActive, p.Trial.State)
		assert.Equal(t, r.now.Add(14*24*time.Hour), p.Trial.EndsAt)
		assert.Equal(t, "newco.example", p.EmailDomain)
		assert.Equal(t, "2026-12", p.TermsVersion)
		assert.Equal(t, googleIssuer, p.Issuer)
		assert.Equal(t, "sub-new", p.Subject)
	}
	user, err := r.st.UserForFederatedIdentity(context.Background(), googleIssuer, "sub-new")
	require.NoError(t, err, "the Google account is linked")
	assert.False(t, user.IsZero())
	require.Len(t, r.st.Audit, before+1)
	assert.Equal(t, "tenant.signup", r.st.Audit[before].Action)
	assert.Contains(t, r.eventKinds(), "signup.completed")
}

func TestSignUp_UnverifiedEmailRefused(t *testing.T) {
	r := newSignUpRig(t)
	r.g.assertion.EmailVerified = false
	_, err := r.signUp(t, "192.0.2.1", "NewCo")
	assert.ErrorIs(t, err, ports.ErrInvalidCredentials, "answered like a refused Google sign-in")
	assert.Empty(t, r.su.Trials)
}

func TestSignUp_ReplayedStateRefused(t *testing.T) {
	r := newSignUpRig(t)
	ctx := srcCtx("192.0.2.1")
	begin, err := r.svc.BeginGoogleSignUp(ctx, "NewCo", "2026-12", "/")
	require.NoError(t, err)
	_, err = r.svc.CompleteGoogleSignIn(ctx, begin.State, "code")
	require.NoError(t, err)
	_, err = r.svc.CompleteGoogleSignIn(ctx, begin.State, "code")
	assert.ErrorIs(t, err, ports.ErrInvalidCredentials)
	assert.Len(t, r.su.Trials, 1, "the replay creates nothing")
}

func TestSignUp_LinkedSubjectSignsIn(t *testing.T) {
	r := newSignUpRig(t)
	r.member(t, r.tenant, "ana@newco.example", "anas-own-password", "AGENT")
	user, err := r.st.GetUserByEmail(context.Background(), "ana@newco.example")
	require.NoError(t, err)
	require.NoError(t, r.st.LinkFederatedIdentity(context.Background(), ports.FederatedIdentity{
		Issuer: googleIssuer, Subject: "sub-new", Email: "ana@newco.example", UserID: user.ID, LinkedAt: r.now,
	}))
	res, err := r.signUp(t, "192.0.2.1", "NewCo")
	require.NoError(t, err)
	assert.Equal(t, application.SignUpExistingSignedIn, res.SignUpOutcome)
	assert.NotNil(t, res.Session.Access)
	assert.Empty(t, r.su.Trials, "no tenant is created")
}

func TestSignUp_ExistingEmailRefusedWithoutLink(t *testing.T) {
	r := newSignUpRig(t)
	r.member(t, r.tenant, "ana@newco.example", "anas-own-password", "AGENT")
	_, err := r.signUp(t, "192.0.2.1", "NewCo")
	assert.Equal(t, application.SignUpEmailExists, refusal(t, err))
	_, err = r.st.UserForFederatedIdentity(context.Background(), googleIssuer, "sub-new")
	assert.ErrorIs(t, err, ports.ErrNotFound, "no federated identity is linked")
	assert.Empty(t, r.su.Trials)
}

func TestSignUp_SameMailboxSecondSubjectRefused(t *testing.T) {
	r := newSignUpRig(t)
	r.g.assertion.Email = "ana@gmail.com"
	_, err := r.signUp(t, "192.0.2.1", "NewCo")
	require.NoError(t, err)
	// The same mailbox, another Google account and a different spelling.
	r.g.assertion = ports.FederatedAssertion{Issuer: googleIssuer, Subject: "sub-2", Email: "a.n.a+x@googlemail.com", EmailVerified: true}
	_, err = r.signUp(t, "192.0.2.2", "NewCo Two")
	assert.Equal(t, application.SignUpAlreadyTrialled, refusal(t, err))
	assert.Len(t, r.su.Trials, 1)
}

func TestSignUp_DomainListsApplyAfterGoogle(t *testing.T) {
	r := newSignUpRig(t)
	r.g.assertion.Email = "x@eu.mailinator.com"
	_, err := r.signUp(t, "192.0.2.1", "NewCo")
	assert.Equal(t, application.SignUpDomainBlocked, refusal(t, err))

	r.settings(t, func(s *ports.SignUpSettings) { s.AllowedDomains = []string{"partner.example"} })
	r.g.assertion.Email = "x@newco.example"
	_, err = r.signUp(t, "192.0.2.1", "NewCo")
	assert.Equal(t, application.SignUpDomainNotAllowed, refusal(t, err))
	assert.Empty(t, r.su.Trials)
}

func TestSignUp_BeginChecksNameAndTerms(t *testing.T) {
	r := newSignUpRig(t)
	_, err := r.svc.BeginGoogleSignUp(srcCtx("192.0.2.1"), "   ", "2026-12", "/")
	assert.Equal(t, application.SignUpCompanyName, refusal(t, err))
	_, err = r.svc.BeginGoogleSignUp(srcCtx("192.0.2.1"), "NewCo", "2026-01", "/")
	assert.Equal(t, application.SignUpTerms, refusal(t, err), "an old terms version is not acceptance of the current one")
	_, err = r.svc.BeginGoogleSignUp(srcCtx("192.0.2.1"), "NewCo", "2026-12", "https://evil.example/")
	assert.ErrorIs(t, err, ports.ErrInvalidInput)
}

func TestSignUp_TermsChangedDuringGoogleRefused(t *testing.T) {
	r := newSignUpRig(t)
	ctx := srcCtx("192.0.2.1")
	begin, err := r.svc.BeginGoogleSignUp(ctx, "NewCo", "2026-12", "/")
	require.NoError(t, err)
	r.settings(t, func(s *ports.SignUpSettings) { s.TermsVersion = "2027-01" })
	_, err = r.svc.CompleteGoogleSignIn(ctx, begin.State, "code")
	assert.Equal(t, application.SignUpTerms, refusal(t, err))
	assert.Empty(t, r.su.Trials)
}

func TestSignUp_TenantCapClosed(t *testing.T) {
	r := newSignUpRig(t)
	r.st.TenantCap = 1 // Acme already holds the one tenant
	_, err := r.svc.BeginGoogleSignUp(srcCtx("192.0.2.1"), "NewCo", "2026-12", "/")
	assert.Equal(t, application.SignUpClosed, refusal(t, err))

	// The cap is reached between begin and callback: the transaction refuses.
	r.st.TenantCap = 2
	ctx := srcCtx("192.0.2.1")
	begin, err := r.svc.BeginGoogleSignUp(ctx, "NewCo", "2026-12", "/")
	require.NoError(t, err)
	r.newTenant(t, "Other")
	_, err = r.svc.CompleteGoogleSignIn(ctx, begin.State, "code")
	assert.Equal(t, application.SignUpClosed, refusal(t, err))
	assert.Empty(t, r.su.Trials)
}

func TestSignUp_SetupStateClosed(t *testing.T) {
	r := newSignUpRig(t)
	r.st.TenantCapErr = ports.ErrNotLicensed
	_, err := r.svc.BeginGoogleSignUp(srcCtx("192.0.2.1"), "NewCo", "2026-12", "/")
	assert.Equal(t, application.SignUpClosed, refusal(t, err))
}

func TestSignUp_PerAddressBeginLimit(t *testing.T) {
	r := newSignUpRig(t)
	r.settings(t, func(s *ports.SignUpSettings) { s.PerAddressBeginsPerHour = 2 })
	r.now = time.Date(2026, 12, 30, 10, 15, 0, 0, time.UTC)
	for range 2 {
		_, err := r.svc.BeginGoogleSignUp(srcCtx("192.0.2.1"), "NewCo", "2026-12", "/")
		require.NoError(t, err)
	}
	_, err := r.svc.BeginGoogleSignUp(srcCtx("192.0.2.1"), "NewCo", "2026-12", "/")
	var refused *application.SignUpRefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, application.SignUpThrottled, refused.Reason)
	assert.Equal(t, 45*time.Minute, refused.RetryAfter, "until the hour window ends")
	_, err = r.svc.BeginGoogleSignUp(srcCtx("192.0.2.9"), "NewCo", "2026-12", "/")
	assert.NoError(t, err, "another address has its own limit")
	r.now = r.now.Add(46 * time.Minute)
	_, err = r.svc.BeginGoogleSignUp(srcCtx("192.0.2.1"), "NewCo", "2026-12", "/")
	assert.NoError(t, err, "the next window starts afresh")
}

func TestSignUp_PerAddressTrialLimit(t *testing.T) {
	r := newSignUpRig(t)
	r.settings(t, func(s *ports.SignUpSettings) { s.PerAddressTrialsPerDay = 1 })
	_, err := r.signUp(t, "192.0.2.1", "NewCo")
	require.NoError(t, err)
	r.g.assertion = ports.FederatedAssertion{Issuer: googleIssuer, Subject: "sub-2", Email: "bo@other.example", EmailVerified: true}
	_, err = r.signUp(t, "192.0.2.1", "Other")
	assert.Equal(t, application.SignUpThrottled, refusal(t, err))
}

func TestSignUp_GlobalHourlyLimitAlertsOnce(t *testing.T) {
	r := newSignUpRig(t)
	r.settings(t, func(s *ports.SignUpSettings) { s.GlobalTrialsPerHour = 1 })
	_, err := r.signUp(t, "192.0.2.1", "NewCo")
	require.NoError(t, err)
	for i, sub := range []string{"sub-2", "sub-3"} {
		r.g.assertion = ports.FederatedAssertion{Issuer: googleIssuer, Subject: sub, Email: sub + "@other.example", EmailVerified: true}
		_, err = r.signUp(t, "198.51.100."+string(rune('1'+i)), "Other")
		assert.Equal(t, application.SignUpThrottled, refusal(t, err), "the installation-wide limit holds across addresses")
	}
	assert.Equal(t, 1, strings.Count(r.logs.String(), "installation-wide sign-up limit reached"), "one alert per window")
	assert.Len(t, r.su.Trials, 1)
}

func TestSignUp_AuditCarriesNoSecrets(t *testing.T) {
	r := newSignUpRig(t)
	ctx := srcCtx("203.0.113.7")
	begin, err := r.svc.BeginGoogleSignUp(ctx, "NewCo", "2026-12", "/")
	require.NoError(t, err)
	_, err = r.svc.CompleteGoogleSignIn(ctx, begin.State, "code")
	require.NoError(t, err)
	entry := r.st.Audit[len(r.st.Audit)-1]
	require.Equal(t, "tenant.signup", entry.Action)
	for k, v := range entry.AfterState {
		s, _ := v.(string)
		for _, secret := range []string{"ana@newco.example", "203.0.113.7", begin.State, "sub-new"} {
			assert.NotContains(t, s, secret, "audit field %s", k)
		}
	}
	assert.NotContains(t, r.logs.String(), begin.State)
	assert.NotContains(t, r.logs.String(), "ana@newco.example")
}

func TestSignUp_RefusalWritesAuthEventWithoutEmail(t *testing.T) {
	r := newSignUpRig(t)
	r.member(t, r.tenant, "ana@newco.example", "anas-own-password", "AGENT")
	events := len(r.st.Events)
	_, err := r.signUp(t, "192.0.2.1", "NewCo")
	require.Error(t, err)
	require.Len(t, r.st.Events, events+1)
	e := r.st.Events[events]
	assert.Equal(t, domain.AuthEventKind("signup.refused:email_exists"), e.Kind)
	assert.Nil(t, e.UserID, "a refusal names no person")
	assert.NotContains(t, r.logs.String(), "ana@newco.example")
}

func TestCompleteGoogleSignIn_UnlinkedWithSignUpOnStillRefused(t *testing.T) {
	r := newSignUpRig(t)
	begin, err := r.svc.BeginGoogleSignIn(srcCtx("192.0.2.1"), "/", "")
	require.NoError(t, err)
	_, err = r.svc.CompleteGoogleSignIn(srcCtx("192.0.2.1"), begin.State, "code")
	assert.ErrorIs(t, err, ports.ErrInvalidCredentials, "sign-up being on changes nothing for sign-in (D-67)")
	assert.Empty(t, r.su.Trials)
}

func TestCompleteGoogleSignIn_SignInStateNeverSignsUp(t *testing.T) {
	r := newSignUpRig(t)
	begin, err := r.svc.BeginGoogleSignIn(srcCtx("192.0.2.1"), "/", "")
	require.NoError(t, err)
	res, err := r.svc.CompleteGoogleSignIn(srcCtx("192.0.2.1"), begin.State, "code")
	require.Error(t, err)
	assert.Empty(t, res.SignUpOutcome)
	_, err = r.st.GetUserByEmail(context.Background(), "ana@newco.example")
	assert.ErrorIs(t, err, ports.ErrNotFound, "no person is created")
	assert.NotContains(t, r.eventKinds(), "signup.completed")
}

func TestSignUp_StoreFailureIsNotARefusal(t *testing.T) {
	r := newSignUpRig(t)
	r.su.FailCreate = errors.New("database down")
	_, err := r.signUp(t, "192.0.2.1", "NewCo")
	require.Error(t, err)
	var refused *application.SignUpRefusedError
	assert.False(t, errors.As(err, &refused), "an outage is an error, not a refusal")
}

// --- settings -------------------------------------------------------------

func (r *signUpRig) platformAdmin(t *testing.T) (application.Actor, domain.UserID) {
	t.Helper()
	p := r.member(t, r.tenant, "root@example.com", "correct horse battery", "PLATFORM_ADMIN")
	require.NoError(t, r.svc.GrantRole(context.Background(), application.SystemActor(), r.tenant.ID, p.ID, "PLATFORM_ADMIN", domain.ScopeSystem))
	return application.PrincipalActor(p.ID, nil), p.UserID
}

func TestSignUpSettings_SystemScopeOnly(t *testing.T) {
	r := newSignUpRig(t)
	admin := r.member(t, r.tenant, "boss@example.com", "correct horse battery", "TENANT_ADMIN")
	actor := application.PrincipalActor(admin.ID, nil)
	_, err := r.svc.GetSignUpSettings(context.Background(), actor, r.tenant.ID)
	assert.ErrorIs(t, err, ports.ErrPermissionDenied, "the TENANT_ADMIN wildcard never reaches sign-up settings")
	_, err = r.svc.UpdateSignUpSettings(context.Background(), actor, admin.UserID, r.tenant.ID, ports.SignUpSettings{}, "1")
	assert.ErrorIs(t, err, ports.ErrPermissionDenied)

	root, _ := r.platformAdmin(t)
	view, err := r.svc.GetSignUpSettings(context.Background(), root, r.tenant.ID)
	require.NoError(t, err)
	assert.True(t, view.Settings.Enabled)
	assert.NotEmpty(t, view.Etag)
}

func TestSignUpSettings_UpdateValidatesAuditsAndChecksEtag(t *testing.T) {
	r := newSignUpRig(t)
	root, rootUser := r.platformAdmin(t)
	ctx := context.Background()
	view, err := r.svc.GetSignUpSettings(ctx, root, r.tenant.ID)
	require.NoError(t, err)

	next := view.Settings
	next.TermsURL = ""
	_, err = r.svc.UpdateSignUpSettings(ctx, root, rootUser, r.tenant.ID, next, view.Etag)
	assert.ErrorIs(t, err, ports.ErrInvalidInput, "enabled with an empty terms URL is refused")

	next = view.Settings
	next.BlockedDomains = []string{"*.spam.example"}
	_, err = r.svc.UpdateSignUpSettings(ctx, root, rootUser, r.tenant.ID, next, view.Etag)
	assert.ErrorIs(t, err, ports.ErrInvalidInput, "a pattern is not a domain")

	next = view.Settings
	next.BlockedDomains = []string{" Spam.Example ", "spam.example"}
	next.Trial.Days = 30
	_, err = r.svc.UpdateSignUpSettings(ctx, root, rootUser, r.tenant.ID, next, "")
	assert.ErrorIs(t, err, ports.ErrInvalidInput, "an etag is required")

	audits := len(r.st.Audit)
	r.now = r.now.Add(time.Minute)
	updated, err := r.svc.UpdateSignUpSettings(ctx, root, rootUser, r.tenant.ID, next, view.Etag)
	require.NoError(t, err)
	assert.Equal(t, []string{"spam.example"}, updated.Settings.BlockedDomains, "lower-cased and de-duplicated")
	assert.Equal(t, 30, updated.Settings.Trial.Days)
	require.NotNil(t, updated.Settings.UpdatedBy)
	assert.Equal(t, rootUser, *updated.Settings.UpdatedBy)
	assert.NotEqual(t, view.Etag, updated.Etag)
	require.Len(t, r.st.Audit, audits+1)
	entry := r.st.Audit[audits]
	assert.Equal(t, "signup.settings.update", entry.Action)
	assert.Equal(t, r.tenant.ID, entry.TenantID, "audited in the administrator's home tenant")
	assert.Equal(t, 1, entry.AfterState["blocked_domains"], "lists are audited as counts")

	_, err = r.svc.UpdateSignUpSettings(ctx, root, rootUser, r.tenant.ID, next, view.Etag)
	assert.ErrorIs(t, err, ports.ErrStale, "a second change from the old view is refused")
}
