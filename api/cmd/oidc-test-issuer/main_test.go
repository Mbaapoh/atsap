package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identityoidc "atsap-api/internal/identity/acl/oidc"
)

// The stand-in must satisfy the app's real OIDC adapter end to end:
// discovery, an auto-consent authorization redirect, the code exchange
// with PKCE, and a signed ID token the adapter verifies (issuer, audience,
// nonce, expiry).

func startIssuer(t *testing.T) (*httptest.Server, *issuer) {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	t.Cleanup(srv.Close)
	iss, err := newIssuer(config{Issuer: srv.URL, ClientID: "c", ClientSecret: "s", RedirectURIs: []string{"http://console.test/auth/google"}}, time.Now)
	require.NoError(t, err)
	srv.Config.Handler = iss.handler()
	return srv, iss
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// consent follows the authorization URL, with extra test_ parameters,
// and returns the code and state from the redirect back.
func consent(t *testing.T, authURL string, extra url.Values) (code, state string) {
	t.Helper()
	u, err := url.Parse(authURL)
	require.NoError(t, err)
	q := u.Query()
	for k, v := range extra {
		q[k] = v
	}
	u.RawQuery = q.Encode()
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: noRedirect}
	resp, err := client.Get(u.String())
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	back, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(back.String(), "http://console.test/auth/google?"))
	return back.Query().Get("code"), back.Query().Get("state")
}

func TestIssuer_SatisfiesTheAppAdapter(t *testing.T) {
	srv, _ := startIssuer(t)
	ctx := context.Background()
	g, err := identityoidc.New(ctx, identityoidc.Config{Issuer: srv.URL, ClientID: "c", ClientSecret: "s", RedirectURL: "http://console.test/auth/google"})
	require.NoError(t, err)

	code, state := consent(t, g.AuthCodeURL("st", "n-1", "verifier-0123456789-0123456789-0123456789", ""),
		url.Values{"test_sub": {"sub-42"}, "test_email": {"Ana@Example.test"}, "test_name": {"Ana"}})
	assert.Equal(t, "st", state)

	a, err := g.Exchange(ctx, code, "verifier-0123456789-0123456789-0123456789", "n-1")
	require.NoError(t, err)
	assert.Equal(t, "sub-42", a.Subject)
	assert.Equal(t, "Ana@Example.test", a.Email)
	assert.True(t, a.EmailVerified)

	// One use.
	_, err = g.Exchange(ctx, code, "verifier-0123456789-0123456789-0123456789", "n-1")
	assert.Error(t, err)
}

func TestIssuer_RefusesWhatGoogleWould(t *testing.T) {
	srv, _ := startIssuer(t)
	ctx := context.Background()
	g, err := identityoidc.New(ctx, identityoidc.Config{Issuer: srv.URL, ClientID: "c", ClientSecret: "s", RedirectURL: "http://console.test/auth/google"})
	require.NoError(t, err)
	const verifier = "verifier-0123456789-0123456789-0123456789"

	t.Run("wrong PKCE verifier", func(t *testing.T) {
		code, _ := consent(t, g.AuthCodeURL("st", "n", verifier, ""), nil)
		_, err := g.Exchange(ctx, code, verifier+"x", "n")
		assert.Error(t, err)
	})
	t.Run("wrong nonce", func(t *testing.T) {
		code, _ := consent(t, g.AuthCodeURL("st", "n", verifier, ""), nil)
		_, err := g.Exchange(ctx, code, verifier, "other")
		assert.Error(t, err)
	})
	t.Run("wrong client secret", func(t *testing.T) {
		bad, err := identityoidc.New(ctx, identityoidc.Config{Issuer: srv.URL, ClientID: "c", ClientSecret: "nope", RedirectURL: "http://console.test/auth/google"})
		require.NoError(t, err)
		code, _ := consent(t, bad.AuthCodeURL("st", "n", verifier, ""), nil)
		_, err = bad.Exchange(ctx, code, verifier, "n")
		assert.Error(t, err)
	})
	t.Run("an unverified address is signed as unverified", func(t *testing.T) {
		code, _ := consent(t, g.AuthCodeURL("st", "n", verifier, ""), url.Values{"test_sub": {"u"}, "test_email_verified": {"false"}})
		a, err := g.Exchange(ctx, code, verifier, "n")
		require.NoError(t, err)
		assert.False(t, a.EmailVerified)
	})
	t.Run("an unregistered redirect_uri", func(t *testing.T) {
		evil, err := identityoidc.New(ctx, identityoidc.Config{Issuer: srv.URL, ClientID: "c", ClientSecret: "s", RedirectURL: "http://evil.test/auth/google"})
		require.NoError(t, err)
		resp, err := (&http.Client{Timeout: 5 * time.Second, CheckRedirect: noRedirect}).Get(evil.AuthCodeURL("st", "n", verifier, ""))
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})
	t.Run("unknown client at authorize", func(t *testing.T) {
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(srv.URL + "/authorize?client_id=x&response_type=code")
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	})
}

func TestIssuer_DefaultPersonAndBrowserURL(t *testing.T) {
	iss, err := newIssuer(config{Issuer: "http://oidc-test-issuer:9099", BrowserURL: "http://localhost:9099", ClientID: "c", ClientSecret: "s"}, time.Now)
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	iss.handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/openid-configuration", nil))
	assert.Contains(t, rec.Body.String(), `"authorization_endpoint":"http://localhost:9099/authorize"`)
	assert.Contains(t, rec.Body.String(), `"token_endpoint":"http://oidc-test-issuer:9099/token"`)
	assert.Contains(t, rec.Body.String(), `"issuer":"http://oidc-test-issuer:9099"`)
}
