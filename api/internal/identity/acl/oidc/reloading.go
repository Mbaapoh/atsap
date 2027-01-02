package oidc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"atsap-api/internal/identity/ports"
)

// Defaults for a Reloading client.
const (
	// DefaultSecretCheckInterval is how long a read of the secret file is
	// trusted before the file is looked at again.
	DefaultSecretCheckInterval = 5 * time.Second
	// DefaultSecretRetryAfter is how long an unchanged secret that failed
	// to build a client (discovery down, say) waits before another try.
	DefaultSecretRetryAfter = 30 * time.Second
	// buildTimeout bounds one discovery when the secret appears or changes.
	buildTimeout = 10 * time.Second
	// maxSecretBytes bounds the read of the secret file.
	maxSecretBytes = 64 << 10
)

// ErrNotReady is returned by a Reloading client whose secret file has not
// produced a working client yet.
var ErrNotReady = errors.New("google OIDC: client secret not available yet")

// ReloadingConfig is the Google client whose secret is a file the
// deployment's secret agent renders (GOOGLE_OIDC_CLIENT_SECRET_FILE,
// prod-readiness D14.5). The file may appear after the app starts, and may
// be rewritten when the secret rotates.
type ReloadingConfig struct {
	Issuer      string
	ClientID    string
	RedirectURL string
	SecretFile  string
	// CheckInterval and RetryAfter default to DefaultSecretCheckInterval
	// and DefaultSecretRetryAfter.
	CheckInterval time.Duration
	RetryAfter    time.Duration
	Logger        *slog.Logger
}

// Reloading is a ports.GoogleAuthenticator that reads its client secret
// from a file when used, with a short cache, so a secret rendered after
// startup, or rotated, takes effect without a restart. It builds a new
// client only when the file's modification time or size changes. Until a
// client is built, Ready is false and Google is reported unavailable. A
// file that disappears or empties keeps the last working client: the
// agent rewrites files in place, and a brief gap must not sign anyone out.
type Reloading struct {
	cfg   ReloadingConfig
	now   func() time.Time
	build func(ctx context.Context, cfg Config) (ports.GoogleAuthenticator, error)

	mu        sync.Mutex
	current   ports.GoogleAuthenticator
	checkedAt time.Time
	loaded    fileStamp // the file version current was built from
	failed    fileStamp // the last file version that failed to build
	failedAt  time.Time
	building  bool
}

// fileStamp identifies one version of the secret file.
type fileStamp struct {
	mod  time.Time
	size int64
}

var (
	_ ports.GoogleAuthenticator = (*Reloading)(nil)
	_ ports.GoogleReadiness     = (*Reloading)(nil)
)

// NewReloading returns a client that is built on first use. Nothing is
// read here, so a missing file never stops the process.
func NewReloading(cfg ReloadingConfig) *Reloading {
	if cfg.CheckInterval <= 0 {
		cfg.CheckInterval = DefaultSecretCheckInterval
	}
	if cfg.RetryAfter <= 0 {
		cfg.RetryAfter = DefaultSecretRetryAfter
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &Reloading{
		cfg: cfg, now: time.Now,
		build: func(ctx context.Context, c Config) (ports.GoogleAuthenticator, error) { return New(ctx, c) },
	}
}

// Ready reports whether a client is available, reading the secret file
// first if the cache has expired. It has no caller context (discovery
// reports it as a flag), so a build runs under its own timeout.
func (r *Reloading) Ready() bool { return r.client(context.Background()) != nil }

// Warm is Ready for a caller with a context, such as start-up.
func (r *Reloading) Warm(ctx context.Context) bool { return r.client(ctx) != nil }

// AuthCodeURL builds the provider redirect, or "" when no client is
// available (callers check Ready first).
func (r *Reloading) AuthCodeURL(state, nonce, verifier, returnTo string) string {
	c := r.client(context.Background())
	if c == nil {
		return ""
	}
	return c.AuthCodeURL(state, nonce, verifier, returnTo)
}

// Exchange redeems the code with the current client.
func (r *Reloading) Exchange(ctx context.Context, code, verifier, nonce string) (ports.FederatedAssertion, error) {
	c := r.client(ctx)
	if c == nil {
		return ports.FederatedAssertion{}, ErrNotReady
	}
	return c.Exchange(ctx, code, verifier, nonce)
}

// client returns the current client after re-reading the secret file when
// the cache has expired and the file has changed. One caller builds at a
// time; the others keep using the current client meanwhile.
func (r *Reloading) client(ctx context.Context) ports.GoogleAuthenticator {
	r.mu.Lock()
	now := r.now()
	if r.building || (!r.checkedAt.IsZero() && now.Sub(r.checkedAt) < r.cfg.CheckInterval) {
		c := r.current
		r.mu.Unlock()
		return c
	}
	r.checkedAt = now
	info, err := os.Stat(r.cfg.SecretFile)
	if err != nil || info.Size() == 0 {
		c := r.current
		r.mu.Unlock()
		return c
	}
	stamp := fileStamp{mod: info.ModTime(), size: info.Size()}
	if r.current != nil && stamp == r.loaded {
		c := r.current
		r.mu.Unlock()
		return c
	}
	if stamp == r.failed && now.Sub(r.failedAt) < r.cfg.RetryAfter {
		c := r.current
		r.mu.Unlock()
		return c
	}
	r.building = true
	r.mu.Unlock()

	next, err := r.load(ctx)

	r.mu.Lock()
	defer r.mu.Unlock()
	r.building = false
	if err != nil {
		r.failed, r.failedAt = stamp, r.now()
		// The error names the file, never its content.
		r.cfg.Logger.Error("google sign-in: client secret not usable yet; will retry",
			"event", "google_secret_load_failed", "secret_file", r.cfg.SecretFile, "error", err)
		return r.current
	}
	first := r.current == nil
	r.current, r.loaded = next, stamp
	r.failed = fileStamp{}
	if first {
		r.cfg.Logger.Info("google sign-in enabled from the secret file",
			"event", "google_secret_loaded", "secret_file", r.cfg.SecretFile)
	} else {
		r.cfg.Logger.Info("google sign-in client secret reloaded",
			"event", "google_secret_reloaded", "secret_file", r.cfg.SecretFile)
	}
	return r.current
}

// load reads the secret and builds a client from it. The build is not
// cancelled with the caller, whose request only happened to trigger it.
func (r *Reloading) load(ctx context.Context) (ports.GoogleAuthenticator, error) {
	secret, err := readSecret(r.cfg.SecretFile)
	if err != nil {
		return nil, err
	}
	if secret == "" {
		return nil, fmt.Errorf("%s is empty", r.cfg.SecretFile)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), buildTimeout)
	defer cancel()
	return r.build(ctx, Config{
		Issuer: r.cfg.Issuer, ClientID: r.cfg.ClientID, ClientSecret: secret, RedirectURL: r.cfg.RedirectURL,
	})
}

// readSecret reads the file minus one trailing newline, as every *_FILE
// value is read. Errors name the path, never the content.
func readSecret(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the path is the operator's own GOOGLE_OIDC_CLIENT_SECRET_FILE setting.
	if err != nil {
		return "", fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxSecretBytes+1))
	if err != nil {
		return "", fmt.Errorf("cannot read %s", path)
	}
	if len(b) > maxSecretBytes {
		return "", fmt.Errorf("%s is larger than %d bytes", path, maxSecretBytes)
	}
	s := strings.TrimSuffix(string(b), "\n")
	return strings.TrimSuffix(s, "\r"), nil
}
