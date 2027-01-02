package oidc

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/identity/ports"
)

// fakeClient records the secret it was built with.
type fakeClient struct{ secret string }

func (f fakeClient) AuthCodeURL(state, _, _, _ string) string {
	return "https://accounts.example/auth?state=" + state
}

func (f fakeClient) Exchange(context.Context, string, string, string) (ports.FederatedAssertion, error) {
	return ports.FederatedAssertion{Email: "built-with-" + f.secret}, nil
}

// reloadRig is a Reloading over a temp file, with a clock the test moves
// and a builder that counts builds instead of discovering a provider.
type reloadRig struct {
	r      *Reloading
	path   string
	now    time.Time
	mtime  time.Time
	logs   *bytes.Buffer
	mu     sync.Mutex
	builds []string
	fail   error
}

func newReloadRig(t *testing.T) *reloadRig {
	t.Helper()
	g := &reloadRig{path: filepath.Join(t.TempDir(), "google_oidc_client_secret"), now: time.Unix(1_800_000_000, 0), mtime: time.Unix(1_700_000_000, 0), logs: &bytes.Buffer{}}
	g.r = NewReloading(ReloadingConfig{
		Issuer: "https://accounts.example", ClientID: "client-id", RedirectURL: "https://pbx.example/cb",
		SecretFile: g.path, CheckInterval: 5 * time.Second, RetryAfter: 30 * time.Second,
		Logger: slog.New(slog.NewJSONHandler(g.logs, nil)),
	})
	g.r.now = func() time.Time { return g.now }
	g.r.build = func(_ context.Context, c Config) (ports.GoogleAuthenticator, error) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.builds = append(g.builds, c.ClientSecret)
		if g.fail != nil {
			return nil, g.fail
		}
		return fakeClient{secret: c.ClientSecret}, nil
	}
	return g
}

// write renders the secret as the agent does, with a distinct mtime. The
// test's clock does not move.
func (g *reloadRig) write(t *testing.T, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(g.path, []byte(content), 0o600))
	g.mtime = g.mtime.Add(time.Minute)
	require.NoError(t, os.Chtimes(g.path, g.mtime, g.mtime))
}

func (g *reloadRig) advance(d time.Duration) { g.now = g.now.Add(d) }

func (g *reloadRig) exchangedWith(t *testing.T) string {
	t.Helper()
	a, err := g.r.Exchange(context.Background(), "code", "verifier", "nonce")
	require.NoError(t, err)
	return strings.TrimPrefix(a.Email, "built-with-")
}

func TestReloading_SecretAppearingAfterStartEnablesGoogle(t *testing.T) {
	g := newReloadRig(t)

	assert.False(t, g.r.Ready(), "no file yet: Google is unavailable")
	assert.Empty(t, g.r.AuthCodeURL("s", "n", "v", "/"))
	_, err := g.r.Exchange(context.Background(), "code", "verifier", "nonce")
	require.ErrorIs(t, err, ErrNotReady)

	g.write(t, "first-secret\n")
	assert.False(t, g.r.Ready(), "still cached within the check interval")
	g.advance(5 * time.Second)
	assert.True(t, g.r.Ready(), "the rendered file is picked up without a restart")
	assert.Equal(t, "first-secret", g.exchangedWith(t), "one trailing newline dropped")
	assert.Contains(t, g.r.AuthCodeURL("st", "n", "v", "/"), "state=st")
	assert.Contains(t, g.logs.String(), `"event":"google_secret_loaded"`)
	assert.NotContains(t, g.logs.String(), "first-secret", "the secret never reaches a log")
}

func TestReloading_RotatedSecretIsReloadedOnceUnchangedIsNot(t *testing.T) {
	g := newReloadRig(t)
	g.write(t, "first-secret")
	require.True(t, g.r.Ready())

	for range 3 {
		g.advance(10 * time.Second)
		require.True(t, g.r.Ready())
	}
	assert.Equal(t, []string{"first-secret"}, g.builds, "an unchanged file is never rebuilt")

	g.write(t, "rotated-secret")
	g.advance(5 * time.Second)
	assert.Equal(t, "rotated-secret", g.exchangedWith(t))
	assert.Equal(t, []string{"first-secret", "rotated-secret"}, g.builds)
	assert.Contains(t, g.logs.String(), `"event":"google_secret_reloaded"`)
}

func TestReloading_KeepsTheLastClientWhenTheFileGoesAwayOrEmpties(t *testing.T) {
	g := newReloadRig(t)
	g.write(t, "first-secret")
	require.True(t, g.r.Ready())

	g.write(t, "")
	g.advance(5 * time.Second)
	assert.True(t, g.r.Ready(), "an empty file mid-render keeps the working client")
	require.NoError(t, os.Remove(g.path))
	g.advance(10 * time.Second)
	assert.True(t, g.r.Ready(), "a missing file keeps it too")
	assert.Equal(t, "first-secret", g.exchangedWith(t))
}

func TestReloading_FailedBuildIsRetriedAfterABackoff(t *testing.T) {
	g := newReloadRig(t)
	g.fail = errors.New("discovery unreachable")
	g.write(t, "first-secret")
	assert.False(t, g.r.Ready())
	assert.Contains(t, g.logs.String(), `"event":"google_secret_load_failed"`)
	assert.NotContains(t, g.logs.String(), "first-secret")

	g.advance(10 * time.Second)
	assert.False(t, g.r.Ready())
	assert.Len(t, g.builds, 1, "an unchanged file is not rebuilt before the backoff")

	g.fail = nil
	g.advance(30 * time.Second)
	assert.True(t, g.r.Ready(), "retried after the backoff")
	assert.Len(t, g.builds, 2)
}

func TestReloading_OversizedFileIsRefused(t *testing.T) {
	g := newReloadRig(t)
	g.write(t, strings.Repeat("x", maxSecretBytes+1))
	assert.False(t, g.r.Ready())
	assert.Empty(t, g.builds, "never built from a file that is not a secret")
	assert.Contains(t, g.logs.String(), "larger than")
}

func TestReloading_ConcurrentUseIsSafe(t *testing.T) {
	g := newReloadRig(t)
	g.write(t, "first-secret")
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			_ = g.r.Ready()
			_, _ = g.r.Exchange(context.Background(), "c", "v", "n")
		})
	}
	wg.Wait()
	assert.True(t, g.r.Ready())
}
