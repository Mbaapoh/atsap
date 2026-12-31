package application

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// Self sign-up (D-111, design D1). BeginGoogleSignUp checks what can be
// checked before Google; the sign-up branch of CompleteGoogleSignIn does
// the rest and creates the trial tenant in one transaction.

// SignUpReason is why a sign-up was refused. The RPC layer maps each to
// its status code and SignUpRefusalReason; the console maps it to text.
type SignUpReason string

// Sign-up refusal reasons.
const (
	SignUpUnavailable      SignUpReason = "unavailable"
	SignUpCompanyName      SignUpReason = "company_name"
	SignUpTerms            SignUpReason = "terms"
	SignUpThrottled        SignUpReason = "throttled"
	SignUpClosed           SignUpReason = "closed"
	SignUpEmailExists      SignUpReason = "email_exists"
	SignUpDomainBlocked    SignUpReason = "domain_blocked"
	SignUpDomainNotAllowed SignUpReason = "domain_not_allowed"
	SignUpAlreadyTrialled  SignUpReason = "already_trialled"
	SignUpTrialEnded       SignUpReason = "trial_ended"
)

// SignUpRefusedError is a refused sign-up. It carries no email, token,
// code, state, verifier or nonce.
type SignUpRefusedError struct {
	Reason          SignUpReason
	RetryAfter      time.Duration // SignUpThrottled only
	OperatorContact string        // SignUpTrialEnded only
}

func (e *SignUpRefusedError) Error() string { return "sign-up refused: " + string(e.Reason) }

// SignUpOutcome is what a completed sign-up state did.
type SignUpOutcome string

// Sign-up outcomes. The zero value is a callback that was not a sign-up.
const (
	SignUpTenantCreated      SignUpOutcome = "tenant_created"
	SignUpExistingSignedIn   SignUpOutcome = "existing_account_signed_in"
	signUpRefusedEventPrefix               = "signup.refused:"
)

// Auth events of sign-up (design D8). A refusal's kind carries its reason
// code: auth_events has no other column for it, and the code is not
// personal data.
const (
	EventSignUpCompleted domain.AuthEventKind = "signup.completed"
)

// Throttle buckets (design D1 steps 3 and 11).
const (
	bucketBeginHour  = "begin_h"
	bucketTrialDay   = "trial_d"
	bucketGlobalHour = "global_h"
	bucketGlobalDay  = "global_d"
)

// signUpDeps are the sign-up ports, absent until WithSignUp.
type signUpDeps struct {
	settings ports.SignUpSettingsStore
	throttle ports.SignUpThrottle
	creator  ports.TrialTenantCreator
	alerts   *globalAlerts
}

// globalAlerts logs the installation-wide limit once per window, so a
// flood does not become a flood of log lines.
type globalAlerts struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// WithSignUp enables self sign-up behind its stores. Without it, sign-up
// is unavailable whatever the settings say.
func (s *Service) WithSignUp(settings ports.SignUpSettingsStore, throttle ports.SignUpThrottle, creator ports.TrialTenantCreator) *Service {
	clone := *s
	clone.signUp = &signUpDeps{settings: settings, throttle: throttle, creator: creator,
		alerts: &globalAlerts{last: map[string]time.Time{}}}
	return &clone
}

// SignUpOptions is what the sign-in page offers.
type SignUpOptions struct {
	Enabled      bool
	TermsURL     string
	TermsVersion string
}

// SignUpOptions reports whether sign-up is offered: on in the settings,
// with Google configured.
func (s *Service) SignUpOptions(ctx context.Context) (SignUpOptions, error) {
	if s.signUp == nil || !s.GoogleEnabled() {
		return SignUpOptions{}, nil
	}
	st, err := s.signUp.settings.GetSignUpSettings(ctx)
	if err != nil {
		return SignUpOptions{}, err
	}
	if !st.Enabled {
		return SignUpOptions{}, nil
	}
	return SignUpOptions{Enabled: true, TermsURL: st.TermsURL, TermsVersion: st.TermsVersion}, nil
}

// signUpSettings returns the settings when sign-up is available, or the
// UNAVAILABLE refusal.
func (s *Service) signUpSettings(ctx context.Context) (ports.SignUpSettings, error) {
	if s.signUp == nil || !s.GoogleEnabled() {
		return ports.SignUpSettings{}, &SignUpRefusedError{Reason: SignUpUnavailable}
	}
	st, err := s.signUp.settings.GetSignUpSettings(ctx)
	if err != nil {
		return ports.SignUpSettings{}, err
	}
	if !st.Enabled {
		return ports.SignUpSettings{}, &SignUpRefusedError{Reason: SignUpUnavailable}
	}
	return st, nil
}

func policyOf(st ports.SignUpSettings) domain.SignUpPolicy {
	return domain.SignUpPolicy{TermsVersion: st.TermsVersion, Allowed: st.AllowedDomains,
		Blocked: st.BlockedDomains, Unblocked: st.UnblockedDomains}
}

// BeginGoogleSignUp checks the company name, the accepted terms, the
// per-address throttle and the licence, then returns the Google redirect
// (design D1 steps 1-5). Every refusal is an auth event.
func (s *Service) BeginGoogleSignUp(ctx context.Context, companyName, termsVersion, returnTo string) (GoogleRedirect, error) {
	redirect, err := s.beginGoogleSignUp(ctx, companyName, termsVersion, returnTo)
	s.recordSignUpRefusal(ctx, err)
	return redirect, err
}

func (s *Service) beginGoogleSignUp(ctx context.Context, companyName, termsVersion, returnTo string) (GoogleRedirect, error) {
	st, err := s.signUpSettings(ctx)
	if err != nil {
		return GoogleRedirect{}, err
	}
	policy := policyOf(st)
	name, err := policy.CompanyName(companyName)
	if err != nil {
		return GoogleRedirect{}, &SignUpRefusedError{Reason: SignUpCompanyName}
	}
	if err := policy.CheckTerms(termsVersion); err != nil {
		return GoogleRedirect{}, &SignUpRefusedError{Reason: SignUpTerms}
	}
	now := s.now().UTC()
	if err := s.signUpHit(ctx, s.signUpSourceKey(ctx), bucketBeginHour, now, time.Hour, st.PerAddressBeginsPerHour); err != nil {
		return GoogleRedirect{}, err
	}
	if err := s.signUpCapOpen(ctx); err != nil {
		return GoogleRedirect{}, err
	}
	return s.beginGoogleState(ctx, ports.OAuthState{
		Purpose: ports.OAuthStateSignUp, SignUpCompany: name, SignUpTermsVersion: st.TermsVersion,
	}, returnTo)
}

// signUpCapOpen is the advisory cap check before Google (design D1 step
// 4): no licence, or the cap reached, closes sign-up.
func (s *Service) signUpCapOpen(ctx context.Context) error {
	maxTenants, err := s.tenantCap.MaxTenants(ctx)
	if errors.Is(err, ports.ErrNotLicensed) {
		return &SignUpRefusedError{Reason: SignUpClosed}
	}
	if err != nil {
		return fmt.Errorf("read tenant cap: %w", err)
	}
	if maxTenants <= 0 {
		return nil
	}
	n, err := s.signUp.creator.TenantCount(ctx)
	if err != nil {
		return err
	}
	if n >= maxTenants {
		return &SignUpRefusedError{Reason: SignUpClosed}
	}
	return nil
}

// signUpSourceKey is the throttle digest of the caller's address. An unknown
// address shares one key, so it is throttled rather than unlimited.
func (s *Service) signUpSourceKey(ctx context.Context) string {
	return throttleKey("signup-source", sourceFrom(ctx))
}

// signUpHit counts one attempt in the window of length size that holds
// now, and refuses with the time until that window ends.
func (s *Service) signUpHit(ctx context.Context, key, bucket string, now time.Time, size time.Duration, limit int) error {
	window := now.Truncate(size)
	ok, err := s.signUp.throttle.Hit(ctx, key, bucket, window, limit)
	if err != nil {
		return err
	}
	if !ok {
		return &SignUpRefusedError{Reason: SignUpThrottled, RetryAfter: window.Add(size).Sub(now)}
	}
	return nil
}

// globalHit is signUpHit for the installation-wide limit, which also
// logs once per window when it is reached: a flood of sign-ups is the
// operator's business, not only the visitor's.
func (s *Service) globalHit(ctx context.Context, bucket string, now time.Time, size time.Duration, limit int) error {
	err := s.signUpHit(ctx, throttleKey("signup-global", "installation"), bucket, now, size, limit)
	var refused *SignUpRefusedError
	if errors.As(err, &refused) {
		window := now.Truncate(size)
		a := s.signUp.alerts
		a.mu.Lock()
		first := !a.last[bucket].Equal(window)
		a.last[bucket] = window
		a.mu.Unlock()
		if first {
			s.logger.ErrorContext(ctx, "identity: installation-wide sign-up limit reached; new trials are refused until the window ends",
				"bucket", bucket, "limit", limit, "window_ends", window.Add(size))
		}
	}
	return err
}

// recordSignUpRefusal writes the refusal's auth event (no person, no
// email) and logs it at Info.
func (s *Service) recordSignUpRefusal(ctx context.Context, err error) {
	var refused *SignUpRefusedError
	if !errors.As(err, &refused) {
		return
	}
	s.event(ctx, nil, domain.AuthEventKind(signUpRefusedEventPrefix+string(refused.Reason)))
	s.logger.InfoContext(ctx, "identity: sign-up refused", "reason", string(refused.Reason))
}

// completeGoogleSignUp is design D1 steps 6-13, after the state was
// consumed and Google's answer verified (email verified, subject set).
func (s *Service) completeGoogleSignUp(ctx context.Context, st ports.OAuthState, assertion ports.FederatedAssertion) (GoogleResult, error) {
	res, err := s.completeGoogleSignUpSteps(ctx, st, assertion)
	if err != nil {
		var refused *SignUpRefusedError
		if errors.As(err, &refused) {
			s.recordSignUpRefusal(ctx, err)
			// Every refusal after Google counts against the address
			// (design D1), so a script cannot probe for free.
			if settings, gerr := s.signUp.settings.GetSignUpSettings(ctx); gerr == nil {
				_, _ = s.signUp.throttle.Hit(ctx, s.signUpSourceKey(ctx), bucketBeginHour,
					s.now().UTC().Truncate(time.Hour), settings.PerAddressBeginsPerHour)
			}
		}
	}
	return res, err
}

func (s *Service) completeGoogleSignUpSteps(ctx context.Context, st ports.OAuthState, assertion ports.FederatedAssertion) (GoogleResult, error) {
	settings, err := s.signUpSettings(ctx)
	if err != nil {
		return GoogleResult{}, err
	}

	// 7. A linked Google account signs in; nothing is created.
	userID, err := s.federated.UserForFederatedIdentity(ctx, assertion.Issuer, assertion.Subject)
	if err == nil {
		res, err := s.googleSession(ctx, userID)
		if err != nil {
			return GoogleResult{}, err
		}
		res.SignUpOutcome = SignUpExistingSignedIn
		return res, nil
	}
	if !errors.Is(err, ports.ErrNotFound) {
		return GoogleResult{}, err
	}

	// 8. An existing person is told to sign in; nothing is linked.
	email, err := domain.NormalizeEmail(assertion.Email)
	if err != nil {
		return GoogleResult{}, ports.ErrInvalidCredentials
	}
	if _, err := s.users.GetUserByEmail(ctx, email); err == nil {
		return GoogleResult{}, &SignUpRefusedError{Reason: SignUpEmailExists}
	} else if !errors.Is(err, ports.ErrNotFound) {
		return GoogleResult{}, err
	}

	// 9. The domain lists.
	switch err := policyOf(settings).CheckDomain(email); {
	case errors.Is(err, domain.ErrSignUpDomainBlocked):
		return GoogleResult{}, &SignUpRefusedError{Reason: SignUpDomainBlocked}
	case errors.Is(err, domain.ErrSignUpDomainNotAllowed):
		return GoogleResult{}, &SignUpRefusedError{Reason: SignUpDomainNotAllowed}
	case err != nil:
		return GoogleResult{}, ports.ErrInvalidCredentials
	}
	// An address that is only a +tag has no mailbox: refuse it as Google
	// sign-in refuses an unusable account.
	mailbox, err := domain.CanonicalMailbox(email)
	if err != nil {
		return GoogleResult{}, ports.ErrInvalidCredentials
	}
	// The state carries the company name chosen before Google; check it
	// again, as anything stored is checked again before it is used.
	name, err := policyOf(settings).CompanyName(st.SignUpCompany)
	if err != nil {
		return GoogleResult{}, &SignUpRefusedError{Reason: SignUpCompanyName}
	}
	if err := policyOf(settings).CheckTerms(st.SignUpTermsVersion); err != nil {
		return GoogleResult{}, &SignUpRefusedError{Reason: SignUpTerms}
	}

	// 11. The per-address and installation-wide limits on new trials.
	now := s.now().UTC()
	if err := s.signUpHit(ctx, s.signUpSourceKey(ctx), bucketTrialDay, now, 24*time.Hour, settings.PerAddressTrialsPerDay); err != nil {
		return GoogleResult{}, err
	}
	if err := s.globalHit(ctx, bucketGlobalHour, now, time.Hour, settings.GlobalTrialsPerHour); err != nil {
		return GoogleResult{}, err
	}
	if err := s.globalHit(ctx, bucketGlobalDay, now, 24*time.Hour, settings.GlobalTrialsPerDay); err != nil {
		return GoogleResult{}, err
	}

	// 12. One transaction; the cap and both trial digests are enforced
	// there (step 10 lives in its unique keys).
	maxTenants, err := s.tenantCap.MaxTenants(ctx)
	if errors.Is(err, ports.ErrNotLicensed) {
		return GoogleResult{}, &SignUpRefusedError{Reason: SignUpClosed}
	}
	if err != nil {
		return GoogleResult{}, fmt.Errorf("read tenant cap: %w", err)
	}
	trial, err := settings.Trial.NewTrial(now)
	if err != nil {
		return GoogleResult{}, err
	}
	user := domain.User{ID: domain.NewUserID(), Email: email, Status: domain.UserActive, CreatedAt: now}
	params := ports.TrialTenantParams{
		Tenant: domain.Tenant{ID: shareddomain.NewTenantID(), Name: name, Status: domain.TenantActive,
			ResidencyZone: settings.ResidencyZone, CreatedAt: now},
		User: user, PrincipalID: shareddomain.NewPrincipalID(),
		Issuer: assertion.Issuer, Subject: assertion.Subject, Trial: trial,
		SubjectDigest: throttleKey("signup-subject", assertion.Issuer+"\x00"+assertion.Subject),
		MailboxDigest: throttleKey("signup-mailbox", mailbox),
		SourceDigest:  s.signUpSourceKey(ctx),
		EmailDomain:   domain.EmailDomain(email), TermsVersion: settings.TermsVersion,
		MaxTenants: maxTenants, Now: now,
	}
	switch err := s.signUp.creator.CreateTrialTenant(ctx, params); {
	case errors.Is(err, ports.ErrEntitlementExceeded):
		return GoogleResult{}, &SignUpRefusedError{Reason: SignUpClosed}
	case errors.Is(err, ports.ErrSignUpEmailExists):
		return GoogleResult{}, &SignUpRefusedError{Reason: SignUpEmailExists}
	case errors.Is(err, ports.ErrSignUpAlreadyTrialled):
		return GoogleResult{}, &SignUpRefusedError{Reason: SignUpAlreadyTrialled}
	case err != nil:
		return GoogleResult{}, err
	}

	// 13. The event, and a session for the new administrator.
	s.event(ctx, &user.ID, EventSignUpCompleted)
	res, err := s.googleSession(ctx, user.ID)
	if err != nil {
		return GoogleResult{}, err
	}
	res.SignUpOutcome = SignUpTenantCreated
	res.Linked = true
	return res, nil
}

// --- settings (platform administrators only, design D8) ------------------

// SignUpSettingsView is the settings with their etag.
type SignUpSettingsView struct {
	Settings ports.SignUpSettings
	Etag     string
}

func etagOf(st ports.SignUpSettings) string {
	return fmt.Sprintf("%d", st.UpdatedAt.UTC().UnixMicro())
}

// GetSignUpSettings reads the settings; system scope only.
func (s *Service) GetSignUpSettings(ctx context.Context, actor Actor, homeTenant shareddomain.TenantID) (SignUpSettingsView, error) {
	if err := s.AuthorizeSystem(ctx, shareddomain.PrincipalID(actor.ID), homeTenant, "signup.settings.read"); err != nil {
		return SignUpSettingsView{}, err
	}
	if s.signUp == nil {
		return SignUpSettingsView{}, ports.ErrNotConfigured
	}
	st, err := s.signUp.settings.GetSignUpSettings(ctx)
	if err != nil {
		return SignUpSettingsView{}, err
	}
	return SignUpSettingsView{Settings: st, Etag: etagOf(st)}, nil
}

// UpdateSignUpSettings replaces the settings when etag is current;
// system scope only. by is the person making the change (the row records
// a user; the actor is their membership). Audited in their home tenant.
func (s *Service) UpdateSignUpSettings(ctx context.Context, actor Actor, by domain.UserID, homeTenant shareddomain.TenantID, next ports.SignUpSettings, etag string) (SignUpSettingsView, error) {
	if err := s.AuthorizeSystem(ctx, shareddomain.PrincipalID(actor.ID), homeTenant, "signup.settings.write"); err != nil {
		return SignUpSettingsView{}, err
	}
	if s.signUp == nil {
		return SignUpSettingsView{}, ports.ErrNotConfigured
	}
	if etag == "" {
		return SignUpSettingsView{}, fmt.Errorf("%w: etag is required", ports.ErrInvalidInput)
	}
	if err := validateSignUpSettings(&next); err != nil {
		return SignUpSettingsView{}, err
	}
	cur, err := s.signUp.settings.GetSignUpSettings(ctx)
	if err != nil {
		return SignUpSettingsView{}, err
	}
	if etagOf(cur) != etag {
		return SignUpSettingsView{}, ports.ErrStale
	}
	next.UpdatedAt = s.now().UTC().Truncate(time.Microsecond)
	next.UpdatedBy = nil
	if !by.IsZero() {
		next.UpdatedBy = &by
	}
	if err := s.signUp.settings.UpdateSignUpSettings(ctx, next, cur.UpdatedAt); err != nil {
		return SignUpSettingsView{}, err
	}
	s.record(ctx, actor, homeTenant, "signup.settings.update", "signup_settings", "installation",
		settingsAudit(cur), settingsAudit(next))
	return SignUpSettingsView{Settings: next, Etag: etagOf(next)}, nil
}

// validateSignUpSettings checks ranges and normalises the domain lists.
func validateSignUpSettings(st *ports.SignUpSettings) error {
	if err := st.Trial.Validate(); err != nil {
		return fmt.Errorf("%w: trial length 1-90 days, extensions 1-50, concurrent calls 1-20", ports.ErrInvalidInput)
	}
	for _, v := range []int{st.PerAddressBeginsPerHour, st.PerAddressTrialsPerDay, st.GlobalTrialsPerHour, st.GlobalTrialsPerDay} {
		if v < 1 {
			return fmt.Errorf("%w: every sign-up limit must be at least 1", ports.ErrInvalidInput)
		}
	}
	if strings.TrimSpace(st.ResidencyZone) == "" {
		return fmt.Errorf("%w: residency zone is required", ports.ErrInvalidInput)
	}
	if st.Enabled && (strings.TrimSpace(st.TermsURL) == "" || strings.TrimSpace(st.TermsVersion) == "") {
		return fmt.Errorf("%w: add the terms before turning sign-up on", ports.ErrInvalidInput)
	}
	for _, list := range []*[]string{&st.AllowedDomains, &st.BlockedDomains, &st.UnblockedDomains} {
		clean, err := normalizeDomains(*list)
		if err != nil {
			return err
		}
		*list = clean
	}
	return nil
}

// normalizeDomains lower-cases and de-duplicates a domain list, refusing
// what cannot be a domain: "@x.com", "*.x.com", "x.com.", "com".
func normalizeDomains(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, d := range in {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "" || seen[d] {
			continue
		}
		if !strings.Contains(d, ".") || strings.HasPrefix(d, ".") || strings.HasSuffix(d, ".") ||
			strings.ContainsAny(d, "@*/ \t:") || strings.Contains(d, "..") || len(d) > 253 {
			return nil, fmt.Errorf("%w: %q is not a domain", ports.ErrInvalidInput, d)
		}
		seen[d] = true
		out = append(out, d)
	}
	return out, nil
}

// settingsAudit is the audited form: the lists as counts, so the audit
// does not copy whole lists on every change.
func settingsAudit(st ports.SignUpSettings) map[string]any {
	return map[string]any{
		"enabled": st.Enabled, "residency_zone": st.ResidencyZone,
		"trial_days": st.Trial.Days, "trial_max_extensions": st.Trial.MaxExtensions,
		"trial_max_concurrent_calls": st.Trial.MaxConcurrentCalls,
		"allowed_domains":            len(st.AllowedDomains), "blocked_domains": len(st.BlockedDomains),
		"unblocked_domains":           len(st.UnblockedDomains),
		"per_address_begins_per_hour": st.PerAddressBeginsPerHour, "per_address_trials_per_day": st.PerAddressTrialsPerDay,
		"global_trials_per_hour": st.GlobalTrialsPerHour, "global_trials_per_day": st.GlobalTrialsPerDay,
		"terms_url": st.TermsURL, "terms_version": st.TermsVersion,
	}
}
