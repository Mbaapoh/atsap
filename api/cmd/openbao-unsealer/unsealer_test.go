package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const testKey = "c2VjcmV0LXVuc2VhbC1rZXktZm9yLXRlc3Rz" // gitleaks:allow (base64 of "secret-unseal-key-for-tests")

// fakeBao is a TLS OpenBao stand-in: seal-status and unseal only.
type fakeBao struct {
	mu          sync.Mutex
	initialized bool
	sealed      bool
	acceptKey   string // the key that unseals; "" never unseals
	unsealCalls int
	gotKeys     []string
	statusCode  int // non-zero: every request answers this
}

func (f *fakeBao) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.statusCode != 0 {
		http.Error(w, `{"errors":["boom"]}`, f.statusCode)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/sys/seal-status":
	case r.Method == http.MethodPut && r.URL.Path == "/v1/sys/unseal":
		f.unsealCalls++
		var body struct {
			Key string `json:"key"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		f.gotKeys = append(f.gotKeys, body.Key)
		if f.acceptKey != "" && body.Key == f.acceptKey {
			f.sealed = false
		}
	default:
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]bool{"initialized": f.initialized, "sealed": f.sealed})
}

// setup starts a fake server and returns an Unsealer trusting its CA, with
// the key file holding key (written as the host has it, with a newline).
func setup(t *testing.T, f *fakeBao, key string) (*Unsealer, string) {
	t.Helper()
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.crt")
	writeFile(t, ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	keyFile := filepath.Join(dir, "unseal.key")
	writeFile(t, keyFile, []byte(key+"\n"))
	u, err := New(Config{Addr: srv.URL, CACert: ca, KeyFile: keyFile, Interval: time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return u, keyFile
}

func writeFile(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCheck_SealedServerIsUnsealedWithTheFileKey(t *testing.T) {
	f := &fakeBao{initialized: true, sealed: true, acceptKey: testKey}
	u, _ := setup(t, f, testKey)
	r, err := u.Check(context.Background())
	if err != nil || r != DidUnseal {
		t.Fatalf("Check = %v, %v; want DidUnseal", r, err)
	}
	if f.sealed || len(f.gotKeys) != 1 || f.gotKeys[0] != testKey {
		t.Fatalf("sealed=%v keys=%q: want one unseal with the trimmed key", f.sealed, f.gotKeys)
	}
}

func TestCheck_UnsealedOrUninitialisedSendsNothing(t *testing.T) {
	for name, f := range map[string]*fakeBao{
		"unsealed":      {initialized: true, sealed: false},
		"uninitialised": {initialized: false, sealed: true},
	} {
		t.Run(name, func(t *testing.T) {
			u, _ := setup(t, f, testKey)
			r, err := u.Check(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			want := Unsealed
			if name == "uninitialised" {
				want = Uninitialised
			}
			if r != want || f.unsealCalls != 0 {
				t.Fatalf("Check = %v with %d unseal calls; want %v and none", r, f.unsealCalls, want)
			}
		})
	}
}

func TestCheck_WrongKeyLeavesItSealedAndErrorsWithoutTheKey(t *testing.T) {
	f := &fakeBao{initialized: true, sealed: true, acceptKey: "another-key"}
	u, _ := setup(t, f, testKey)
	_, err := u.Check(context.Background())
	if err == nil || !strings.Contains(err.Error(), "still sealed") {
		t.Fatalf("err = %v; want still sealed", err)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatal("the error carries the key")
	}
}

func TestCheck_HTTPErrorNamesStatusOnly(t *testing.T) {
	f := &fakeBao{statusCode: http.StatusServiceUnavailable}
	u, _ := setup(t, f, testKey)
	_, err := u.Check(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 503") || strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v; want the status only", err)
	}
}

func TestCheck_KeyFileProblemsNamePathNeverContent(t *testing.T) {
	cases := map[string]func(t *testing.T, path string){
		"missing": func(_ *testing.T, path string) { _ = os.Remove(path) },
		"empty":   func(t *testing.T, path string) { writeFile(t, path, []byte("\n")) },
		"too large": func(t *testing.T, path string) {
			writeFile(t, path, bytes.Repeat([]byte("k"), maxKeyFile+1))
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := &fakeBao{initialized: true, sealed: true, acceptKey: testKey}
			u, keyFile := setup(t, f, testKey)
			mutate(t, keyFile)
			_, err := u.Check(context.Background())
			if err == nil || !strings.Contains(err.Error(), keyFile) {
				t.Fatalf("err = %v; want one naming %s", err, keyFile)
			}
			if f.unsealCalls != 0 {
				t.Fatal("an unseal request was sent")
			}
		})
	}
}

func TestCheck_UntrustedCertificateRefused(t *testing.T) {
	f := &fakeBao{initialized: true, sealed: true, acceptKey: testKey}
	srv := httptest.NewTLSServer(f)
	defer srv.Close()
	// A CA file holding another certificate than the server's.
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "other-ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.crt")
	writeFile(t, ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyFile := filepath.Join(dir, "unseal.key")
	writeFile(t, keyFile, []byte(testKey))
	u, err := New(Config{Addr: srv.URL, CACert: ca, KeyFile: keyFile, Interval: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.Check(context.Background()); err == nil {
		t.Fatal("a server outside the CA was trusted")
	}
	if f.unsealCalls != 0 {
		t.Fatal("the key went to an untrusted server")
	}
}

func TestNew_RefusesBadSettings(t *testing.T) {
	dir := t.TempDir()
	notPEM := filepath.Join(dir, "x.crt")
	writeFile(t, notPEM, []byte("not a certificate"))
	for name, cfg := range map[string]Config{
		"http":       {Addr: "http://openbao.internal:8200", CACert: notPEM},
		"no host":    {Addr: "https://", CACert: notPEM},
		"missing CA": {Addr: "https://openbao.internal:8200", CACert: filepath.Join(dir, "none")},
		"not PEM":    {Addr: "https://openbao.internal:8200", CACert: notPEM},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: New accepted %+v", name, cfg)
		}
	}
}

func TestConfigFromEnv(t *testing.T) {
	env := map[string]string{
		"BAO_ADDR": "https://openbao.internal:8200", "BAO_CACERT": "/ca", "BAO_UNSEAL_KEY_FILE": "/key",
	}
	get := func(k string) string { return env[k] }
	cfg, err := configFromEnv(get)
	if err != nil || cfg.Interval != 10*time.Second || cfg.KeyFile != "/key" {
		t.Fatalf("cfg = %+v, %v", cfg, err)
	}
	env["UNSEAL_INTERVAL"] = "30s"
	if cfg, _ = configFromEnv(get); cfg.Interval != 30*time.Second {
		t.Fatalf("interval = %v", cfg.Interval)
	}
	for _, bad := range []string{"soon", "10ms"} {
		env["UNSEAL_INTERVAL"] = bad
		if _, err := configFromEnv(get); err == nil {
			t.Errorf("UNSEAL_INTERVAL=%s accepted", bad)
		}
	}
	env["UNSEAL_INTERVAL"] = ""
	delete(env, "BAO_UNSEAL_KEY_FILE")
	if _, err := configFromEnv(get); err == nil || !strings.Contains(err.Error(), "BAO_UNSEAL_KEY_FILE") {
		t.Fatalf("err = %v; want the missing variable named", err)
	}
}

func TestRun_UnsealsThenStopsAndNeverLogsTheKey(t *testing.T) {
	f := &fakeBao{initialized: true, sealed: true, acceptKey: testKey}
	u, _ := setup(t, f, testKey)
	u.every = 10 * time.Millisecond
	var buf syncBuffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	u.Run(ctx, logger)
	out := buf.String()
	if !strings.Contains(out, `"state":"unsealed"`) {
		t.Fatalf("log = %s; want an unsealed line", out)
	}
	if strings.Contains(out, testKey) {
		t.Fatal("the log carries the key")
	}
	if f.unsealCalls != 1 {
		t.Fatalf("%d unseal calls; want 1 (then it stays unsealed)", f.unsealCalls)
	}
	if n := strings.Count(out, "\n"); n != 2 {
		t.Fatalf("%d log lines; want 2 (unsealed, then one unchanged state):\n%s", n, out)
	}
}

func TestRun_LogsErrorsAsWarnings(t *testing.T) {
	f := &fakeBao{statusCode: http.StatusInternalServerError}
	u, _ := setup(t, f, testKey)
	u.every = 10 * time.Millisecond
	var buf syncBuffer
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	u.Run(ctx, slog.New(slog.NewJSONHandler(&buf, nil)))
	if out := buf.String(); !strings.Contains(out, `"level":"WARN"`) || strings.Count(out, "\n") != 1 {
		t.Fatalf("log = %s; want one warning, not repeated", out)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
