// Command oidc-test-issuer is the dev rig's stand-in for Google (D-83:
// "testable without Google credentials"; self-signup-google task 1.6).
// It is an OpenID Connect issuer with automatic consent, for the dev rig
// and its E and R tiers only. It is built into its own image
// (api/Dockerfile.oidc-test-issuer), never into the production image, and
// it signs whatever identity a caller asks for: it must never be reachable
// from anywhere but a developer's machine.
//
// Endpoints:
//
//	/.well-known/openid-configuration  discovery
//	/jwks                              the signing key
//	/authorize                         auto-consent: redirects straight back
//	/token                             exchanges a code for a signed ID token
//
// /authorize takes the identity to sign from extra query parameters a test
// appends to the authorization URL the app produced: test_sub,
// test_email, test_name, and test_email_verified=false to sign an
// unverified address. Without test_sub it signs a fixed default person,
// so a person clicking through the console on the rig still gets in.
//
// Two base URLs, because the app fetches discovery, keys and tokens from
// inside the compose network while the browser follows the authorization
// redirect from the host:
//
//	OIDC_ISSUER        the issuer and back-channel base, e.g. http://oidc-test-issuer:9099
//	OIDC_BROWSER_URL   the browser-facing base, e.g. http://localhost:9099
//	OIDC_LISTEN        the listen address (default :9099)
//	OIDC_CLIENT_ID     the only client accepted
//	OIDC_CLIENT_SECRET its secret
package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-jose/go-jose/v4"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(logger); err != nil {
		logger.Error("oidc test issuer", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg := config{
		Issuer:       env("OIDC_ISSUER", "http://localhost:9099"),
		BrowserURL:   env("OIDC_BROWSER_URL", ""),
		ClientID:     env("OIDC_CLIENT_ID", "rig-client"),
		ClientSecret: env("OIDC_CLIENT_SECRET", "rig-secret"),
		RedirectURIs: strings.Fields(strings.ReplaceAll(env("OIDC_REDIRECT_URIS", "http://localhost:5173/auth/google"), ",", " ")),
	}
	iss, err := newIssuer(cfg, time.Now)
	if err != nil {
		return err
	}
	srv := &http.Server{Addr: env("OIDC_LISTEN", ":9099"), Handler: iss.handler(), ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	logger.Info("oidc test issuer listening", "addr", srv.Addr, "issuer", cfg.Issuer)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

type config struct {
	Issuer, BrowserURL, ClientID, ClientSecret string
	// RedirectURIs are the only redirect URIs accepted, compared exactly,
	// as Google compares a client's registered URIs.
	RedirectURIs []string
}

// grant is what /authorize issued a code for.
type grant struct {
	clientID, redirectURI, nonce, challenge string
	sub, email, name                        string
	emailVerified                           bool
	expires                                 time.Time
}

type issuer struct {
	cfg    config
	now    func() time.Time
	key    *rsa.PrivateKey
	signer jose.Signer

	mu     sync.Mutex
	grants map[string]grant
}

const keyID = "rig-1"

func newIssuer(cfg config, now func() time.Time) (*issuer, error) {
	if cfg.BrowserURL == "" {
		cfg.BrowserURL = cfg.Issuer
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generate key: %w", err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", keyID))
	if err != nil {
		return nil, fmt.Errorf("signer: %w", err)
	}
	return &issuer{cfg: cfg, now: now, key: key, signer: signer, grants: map[string]grant{}}, nil
}

func (i *issuer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", i.discovery)
	mux.HandleFunc("GET /jwks", i.jwks)
	mux.HandleFunc("GET /authorize", i.authorize)
	mux.HandleFunc("POST /token", i.token)
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (i *issuer) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                i.cfg.Issuer,
		"authorization_endpoint":                i.cfg.BrowserURL + "/authorize",
		"token_endpoint":                        i.cfg.Issuer + "/token",
		"jwks_uri":                              i.cfg.Issuer + "/jwks",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
		"scopes_supported":                      []string{"openid", "email", "profile"},
	})
}

func (i *issuer) jwks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: &i.key.PublicKey, KeyID: keyID, Algorithm: string(jose.RS256), Use: "sig"},
	}})
}

func randomToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (i *issuer) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != i.cfg.ClientID || q.Get("response_type") != "code" {
		http.Error(w, "unknown client or response type", http.StatusBadRequest)
		return
	}
	redirect, ok := i.registeredRedirect(q.Get("redirect_uri"))
	if !ok {
		http.Error(w, "redirect_uri is not registered", http.StatusBadRequest)
		return
	}
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		http.Error(w, "PKCE S256 required", http.StatusBadRequest)
		return
	}
	g := grant{
		clientID: i.cfg.ClientID, redirectURI: redirect.String(), nonce: q.Get("nonce"),
		challenge: q.Get("code_challenge"),
		sub:       q.Get("test_sub"), email: q.Get("test_email"), name: q.Get("test_name"),
		emailVerified: q.Get("test_email_verified") != "false",
		expires:       i.now().Add(5 * time.Minute),
	}
	if g.sub == "" {
		g.sub, g.email, g.name = "rig-default-subject", "rig.person@example.test", "Rig Person"
	}
	if g.email == "" {
		g.email = g.sub + "@example.test"
	}
	code := randomToken()
	i.mu.Lock()
	i.grants[code] = g
	i.mu.Unlock()

	back := redirect.Query()
	back.Set("code", code)
	back.Set("state", q.Get("state"))
	redirect.RawQuery = back.Encode()
	http.Redirect(w, r, redirect.String(), http.StatusFound)
}

// registeredRedirect returns a fresh parse of the registered URI equal to
// raw. The redirect is built from the registered value, never from the
// request, so nothing a caller sends can steer it elsewhere.
func (i *issuer) registeredRedirect(raw string) (*url.URL, bool) {
	for _, registered := range i.cfg.RedirectURIs {
		if raw == registered {
			u, err := url.Parse(registered)
			return u, err == nil && u.Scheme != "" && u.Host != ""
		}
	}
	return nil, false
}

func (i *issuer) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != i.cfg.ClientID || secret != i.cfg.ClientSecret {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	code := r.PostForm.Get("code")
	i.mu.Lock()
	g, found := i.grants[code]
	delete(i.grants, code) // one use
	i.mu.Unlock()
	if !found || i.now().After(g.expires) || r.PostForm.Get("redirect_uri") != g.redirectURI {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": "PKCE"})
		return
	}
	idToken, err := i.sign(g)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": randomToken(), "token_type": "Bearer", "expires_in": 300, "id_token": idToken,
	})
}

func (i *issuer) sign(g grant) (string, error) {
	now := i.now()
	claims := map[string]any{
		"iss": i.cfg.Issuer, "aud": g.clientID, "sub": g.sub,
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"email": g.email, "email_verified": g.emailVerified,
	}
	if g.nonce != "" {
		claims["nonce"] = g.nonce
	}
	if g.name != "" {
		claims["name"] = g.name
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	jws, err := i.signer.Sign(payload)
	if err != nil {
		return "", err
	}
	return jws.CompactSerialize()
}
