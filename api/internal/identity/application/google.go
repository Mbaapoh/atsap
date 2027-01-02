package application

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/ports"
)

// GoogleIssuer is the issuer the installation-wide Google client is
// built for. A test or a compatible provider may use another.
const GoogleIssuer = "https://accounts.google.com"

// googleStateLifetime bounds how long an authorization request may take.
const googleStateLifetime = 10 * time.Minute

// WithGoogle enables "Sign in with Google" (D-67) behind the given
// protocol adapter. Without it, discovery reports Google unavailable and
// every Google RPC refuses.
func (s *Service) WithGoogle(a ports.GoogleAuthenticator, issuer string) *Service {
	clone := *s
	clone.google = a
	clone.googleIssuer = issuer
	if clone.googleIssuer == "" {
		clone.googleIssuer = GoogleIssuer
	}
	return &clone
}

// GoogleEnabled reports whether the installation has a Google client that
// can serve now. A client whose secret is a rendered file becomes ready
// once the file appears, without a restart.
func (s *Service) GoogleEnabled() bool {
	if s.google == nil {
		return false
	}
	if r, ok := s.google.(ports.GoogleReadiness); ok {
		return r.Ready()
	}
	return true
}

// GoogleRedirect is where the browser must be sent, and the state Google
// will return. State is not secret; the verifier and nonce stay server-
// side.
type GoogleRedirect struct {
	URL   string
	State string
}

// BeginGoogleSignIn starts an installation-wide Google sign-in. When
// inviteSecret is set the callback may instead accept an invitation, but
// only if Google's verified email equals the invited email (D-67).
func (s *Service) BeginGoogleSignIn(ctx context.Context, returnTo, inviteSecret string) (GoogleRedirect, error) {
	if !s.GoogleEnabled() {
		return GoogleRedirect{}, ports.ErrNotConfigured
	}
	purpose, inviteDigest := ports.OAuthStateSignIn, ""
	if inviteSecret != "" {
		purpose, inviteDigest = ports.OAuthStateInvite, DigestSecret(inviteSecret)
	}
	return s.beginGoogle(ctx, purpose, nil, inviteDigest, returnTo)
}

// BeginGoogleLink starts linking Google to the signed-in person, after
// re-entering the current password so a stolen session cannot attach an
// attacker's account (D-67).
func (s *Service) BeginGoogleLink(ctx context.Context, tc *ports.TenantContext, currentPassword, returnTo string) (GoogleRedirect, error) {
	if !s.GoogleEnabled() {
		return GoogleRedirect{}, ports.ErrNotConfigured
	}
	if tc == nil || tc.UserID.IsZero() {
		return GoogleRedirect{}, ports.ErrPermissionDenied
	}
	user, err := s.users.GetUser(ctx, tc.UserID)
	if err != nil {
		return GoogleRedirect{}, err
	}
	if user.Status != domain.UserActive || user.Password == nil {
		return GoogleRedirect{}, ports.ErrInvalidCredentials
	}
	ok, err := s.hasher.Verify(currentPassword, user.Password.Hash)
	if err != nil || !ok {
		return GoogleRedirect{}, ports.ErrInvalidCredentials
	}
	return s.beginGoogle(ctx, ports.OAuthStateLink, &user.ID, "", returnTo)
}

func (s *Service) beginGoogle(ctx context.Context, purpose ports.OAuthStatePurpose, userID *domain.UserID, inviteDigest, returnTo string) (GoogleRedirect, error) {
	return s.beginGoogleState(ctx, ports.OAuthState{Purpose: purpose, UserID: userID, InviteDigest: inviteDigest}, returnTo)
}

// beginGoogleState stores the one-use state (purpose and its fields from
// st) with fresh secrets, and returns Google's consent URL.
func (s *Service) beginGoogleState(ctx context.Context, st ports.OAuthState, returnTo string) (GoogleRedirect, error) {
	if !s.GoogleEnabled() {
		return GoogleRedirect{}, ports.ErrNotConfigured
	}
	state, stateDigest, err := NewSecret()
	if err != nil {
		return GoogleRedirect{}, err
	}
	verifier, _, err := NewSecret()
	if err != nil {
		return GoogleRedirect{}, err
	}
	nonce, _, err := NewSecret()
	if err != nil {
		return GoogleRedirect{}, err
	}
	if returnTo == "" {
		returnTo = "/"
	}
	if !safeReturnTo(returnTo) {
		return GoogleRedirect{}, fmt.Errorf("%w: return_to must be a local path", ports.ErrInvalidInput)
	}
	now := s.now().UTC()
	st.StateDigest, st.ReturnTo = stateDigest, returnTo
	st.Verifier, st.Nonce, st.ExpiresAt = verifier, nonce, now.Add(googleStateLifetime)
	if err := s.oauth.CreateOAuthState(ctx, st); err != nil {
		return GoogleRedirect{}, err
	}
	redirect := s.google.AuthCodeURL(state, nonce, verifier, returnTo)
	if redirect == "" {
		// The client went unavailable after the check above.
		return GoogleRedirect{}, ports.ErrNotConfigured
	}
	return GoogleRedirect{URL: redirect, State: state}, nil
}

// GoogleResult is the outcome of an external sign-in. Linked reports
// whether this callback created a new link (an invitation), which the
// console can use to explain the outcome.
type GoogleResult struct {
	Session SessionResult
	Linked  bool
	// SignUpOutcome is set only when the callback completed a sign-up
	// state (D-111): a new trial tenant, or an existing linked person
	// signed in.
	SignUpOutcome SignUpOutcome
}

// CompleteGoogleSignIn validates the provider callback and either signs
// the linked person in or accepts an invitation. An unlinked account is
// refused exactly like a wrong password (D-67).
func (s *Service) CompleteGoogleSignIn(ctx context.Context, state, code string) (GoogleResult, error) {
	if !s.GoogleEnabled() {
		return GoogleResult{}, ports.ErrNotConfigured
	}
	st, err := s.oauth.ConsumeOAuthState(ctx, DigestSecret(state), s.now().UTC())
	if errors.Is(err, ports.ErrNotFound) {
		return GoogleResult{}, ports.ErrInvalidCredentials
	}
	if err != nil {
		return GoogleResult{}, err
	}
	if st.Purpose != ports.OAuthStateSignIn && st.Purpose != ports.OAuthStateInvite && st.Purpose != ports.OAuthStateSignUp {
		return GoogleResult{}, ports.ErrInvalidCredentials
	}
	assertion, err := s.google.Exchange(ctx, code, st.Verifier, st.Nonce)
	if err != nil {
		return GoogleResult{}, fmt.Errorf("%w: google exchange: %v", ports.ErrInvalidCredentials, err)
	}
	if !assertion.EmailVerified || assertion.Subject == "" {
		return GoogleResult{}, ports.ErrInvalidCredentials
	}

	switch st.Purpose {
	case ports.OAuthStateInvite:
		return s.completeGoogleInvite(ctx, st, assertion)
	case ports.OAuthStateSignUp:
		// Only a state begun as a sign-up reaches here: a sign-in state
		// never creates anything, whatever the settings say.
		return s.completeGoogleSignUp(ctx, st, assertion)
	default:
		userID, err := s.federated.UserForFederatedIdentity(ctx, assertion.Issuer, assertion.Subject)
		if errors.Is(err, ports.ErrNotFound) {
			return GoogleResult{}, ports.ErrInvalidCredentials
		}
		if err != nil {
			return GoogleResult{}, err
		}
		return s.googleSession(ctx, userID)
	}
}

func (s *Service) completeGoogleInvite(ctx context.Context, st ports.OAuthState, assertion ports.FederatedAssertion) (GoogleResult, error) {
	now := s.now().UTC()
	userID, purpose, err := s.tickets.TicketUser(ctx, st.InviteDigest, now)
	if errors.Is(err, ports.ErrNotFound) || purpose != domain.TicketInvite {
		return GoogleResult{}, ports.ErrInvalidCredentials
	}
	if err != nil {
		return GoogleResult{}, err
	}
	user, err := s.users.GetUser(ctx, userID)
	if err != nil {
		return GoogleResult{}, err
	}
	if user.Status != domain.UserActive || !strings.EqualFold(user.Email, assertion.Email) {
		return GoogleResult{}, ports.ErrInvalidCredentials
	}
	// Consume only now: a mismatched Google account must not burn the
	// invitation. The UPDATE is still atomic against a concurrent redeem.
	if _, _, err := s.tickets.ConsumeTicket(ctx, st.InviteDigest, now); err != nil {
		return GoogleResult{}, ports.ErrInvalidCredentials
	}
	if err := s.linkGoogle(ctx, user.ID, assertion); err != nil {
		return GoogleResult{}, err
	}
	s.event(ctx, &user.ID, domain.EventInvitationAccepted)
	res, err := s.googleSession(ctx, user.ID)
	if err != nil {
		return GoogleResult{}, err
	}
	res.Linked = true
	return res, nil
}

// CompleteGoogleLink attaches Google to the signed-in person. The state
// must have been issued to the same person by BeginGoogleLink.
func (s *Service) CompleteGoogleLink(ctx context.Context, tc *ports.TenantContext, state, code string) (string, error) {
	if !s.GoogleEnabled() {
		return "", ports.ErrNotConfigured
	}
	if tc == nil || tc.UserID.IsZero() {
		return "", ports.ErrPermissionDenied
	}
	st, err := s.oauth.ConsumeOAuthState(ctx, DigestSecret(state), s.now().UTC())
	if errors.Is(err, ports.ErrNotFound) {
		return "", ports.ErrInvalidCredentials
	}
	if err != nil {
		return "", err
	}
	if st.Purpose != ports.OAuthStateLink || st.UserID == nil || *st.UserID != tc.UserID {
		return "", ports.ErrInvalidCredentials
	}
	assertion, err := s.google.Exchange(ctx, code, st.Verifier, st.Nonce)
	if err != nil {
		return "", fmt.Errorf("%w: google exchange: %v", ports.ErrInvalidCredentials, err)
	}
	if !assertion.EmailVerified || assertion.Subject == "" {
		return "", ports.ErrInvalidCredentials
	}
	if err := s.linkGoogle(ctx, tc.UserID, assertion); err != nil {
		return "", err
	}
	s.event(ctx, &tc.UserID, domain.EventGoogleLinked)
	return assertion.Email, nil
}

func (s *Service) linkGoogle(ctx context.Context, user domain.UserID, assertion ports.FederatedAssertion) error {
	err := s.federated.LinkFederatedIdentity(ctx, ports.FederatedIdentity{
		Issuer: assertion.Issuer, Subject: assertion.Subject, Email: assertion.Email,
		UserID: user, LinkedAt: s.now().UTC(),
	})
	if errors.Is(err, ports.ErrAlreadyLinked) {
		return ports.ErrAlreadyLinked
	}
	return err
}

func (s *Service) googleSession(ctx context.Context, userID domain.UserID) (GoogleResult, error) {
	user, err := s.users.GetUser(ctx, userID)
	if err != nil {
		return GoogleResult{}, err
	}
	if user.Status != domain.UserActive {
		return GoogleResult{}, ports.ErrInvalidCredentials
	}
	memberships, err := s.activeMemberships(ctx, userID)
	if err != nil {
		return GoogleResult{}, err
	}
	if len(memberships) == 0 {
		if err := s.trialEndedRefusal(ctx, userID); err != nil {
			return GoogleResult{}, err
		}
		return GoogleResult{}, ports.ErrInvalidCredentials
	}
	res, err := s.startSession(ctx, user, memberships)
	if err != nil {
		return GoogleResult{}, err
	}
	return GoogleResult{Session: res}, nil
}

// GoogleLinked returns the person's linked Google email, or ErrNotFound.
func (s *Service) GoogleLinked(ctx context.Context, tc *ports.TenantContext) (string, error) {
	if tc == nil || tc.UserID.IsZero() {
		return "", ports.ErrPermissionDenied
	}
	link, err := s.federated.FederatedIdentityForUser(ctx, s.googleIssuer, tc.UserID)
	if err != nil {
		return "", err
	}
	return link.Email, nil
}

// linkIssuer is the issuer links are stored under: the configured one, or
// Google's own when the installation has no client (a link made before
// the client was removed still shows, and can still be removed).
func (s *Service) linkIssuer() string {
	if s.googleIssuer == "" {
		return GoogleIssuer
	}
	return s.googleIssuer
}

// GoogleLinkState is the signed-in person's own Google link, for the
// account screen. Email and LinkedAt are set only when Linked.
type GoogleLinkState struct {
	Linked      bool
	Email       string
	LinkedAt    time.Time
	PasswordSet bool
}

// GoogleLink reports the caller's own Google link and whether they have a
// password. It reads only tc's person: there is no way to name another.
// It answers without a Google client too, since an earlier link remains.
func (s *Service) GoogleLink(ctx context.Context, tc *ports.TenantContext) (GoogleLinkState, error) {
	if tc == nil || tc.UserID.IsZero() {
		return GoogleLinkState{}, ports.ErrPermissionDenied
	}
	user, err := s.users.GetUser(ctx, tc.UserID)
	if err != nil {
		return GoogleLinkState{}, err
	}
	out := GoogleLinkState{PasswordSet: user.Password != nil}
	link, err := s.federated.FederatedIdentityForUser(ctx, s.linkIssuer(), user.ID)
	if errors.Is(err, ports.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return GoogleLinkState{}, err
	}
	out.Linked, out.Email, out.LinkedAt = true, link.Email, link.LinkedAt.UTC()
	return out, nil
}

// UnlinkGoogle removes the caller's Google link after the current
// password is re-entered, so a stolen session cannot take it away
// (D-67). The password check is throttled like sign-in. A person with no
// password is refused first (ErrOnlySignInMethod): Google is their only
// way in. The actor is recorded in the tenant's audit trail.
func (s *Service) UnlinkGoogle(ctx context.Context, tc *ports.TenantContext, actor Actor, currentPassword string) error {
	if tc == nil || tc.UserID.IsZero() {
		return ports.ErrPermissionDenied
	}
	user, err := s.users.GetUser(ctx, tc.UserID)
	if err != nil {
		return err
	}
	if user.Status != domain.UserActive {
		return ports.ErrInvalidCredentials
	}
	if user.Password == nil {
		return ports.ErrOnlySignInMethod
	}
	checked, err := s.checkPassword(ctx, user.Email, currentPassword)
	if err != nil {
		return err
	}
	if checked.ID != user.ID {
		return ports.ErrInvalidCredentials
	}
	if err := s.federated.UnlinkFederatedIdentity(ctx, s.linkIssuer(), user.ID); err != nil {
		return err
	}
	s.event(ctx, &user.ID, domain.EventGoogleUnlinked)
	s.record(ctx, actor, tc.TenantID, "user.google.unlink", "user", user.ID.String(),
		map[string]any{"google_linked": true}, map[string]any{"google_linked": false})
	return nil
}

// safeReturnTo keeps the post-sign-in redirect inside the console: an
// absolute URL would turn the callback into an open redirect.
func safeReturnTo(s string) bool {
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	return u.Scheme == "" && u.Host == "" && strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//")
}
