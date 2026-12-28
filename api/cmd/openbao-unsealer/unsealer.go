package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// Config is the sidecar's configuration (see the package comment).
type Config struct {
	Addr     string
	CACert   string
	KeyFile  string
	Interval time.Duration
}

// Result is what one check did.
type Result int

// The outcomes of one check.
const (
	// Unsealed: the server was already unsealed; nothing was sent.
	Unsealed Result = iota
	// Uninitialised: the server is not initialised yet (bao-init.sh has not
	// run); nothing was sent.
	Uninitialised
	// DidUnseal: the server was sealed and the key unsealed it.
	DidUnseal
)

// maxKeyFile bounds the key file read: an unseal key is well under 1 KiB.
const maxKeyFile = 4096

// Unsealer checks one OpenBao server's seal status and unseals it.
type Unsealer struct {
	base    *url.URL
	keyFile string
	every   time.Duration
	client  *http.Client
}

// New validates cfg and builds an Unsealer whose client trusts only the
// stack's CA (TLS 1.2+).
func New(cfg Config) (*Unsealer, error) {
	base, err := url.Parse(cfg.Addr)
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return nil, fmt.Errorf("BAO_ADDR %q: want an https:// URL", cfg.Addr)
	}
	pem, err := os.ReadFile(cfg.CACert)
	if err != nil {
		return nil, fmt.Errorf("BAO_CACERT %s: %w", cfg.CACert, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("BAO_CACERT %s: no PEM certificate", cfg.CACert)
	}
	return &Unsealer{
		base:    base,
		keyFile: cfg.KeyFile,
		every:   cfg.Interval,
		client: &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
			},
		},
	}, nil
}

type sealStatus struct {
	Initialized bool `json:"initialized"`
	Sealed      bool `json:"sealed"`
}

// Check reads the seal status and, if the server is initialised and
// sealed, sends the key from the key file. Errors never carry the key.
func (u *Unsealer) Check(ctx context.Context) (Result, error) {
	st, err := u.status(ctx)
	if err != nil {
		return 0, err
	}
	switch {
	case !st.Initialized:
		return Uninitialised, nil
	case !st.Sealed:
		return Unsealed, nil
	}
	key, err := u.readKey()
	if err != nil {
		return 0, err
	}
	body, err := json.Marshal(map[string]string{"key": key})
	if err != nil {
		return 0, fmt.Errorf("encode unseal request: %w", err)
	}
	var after sealStatus
	if err := u.do(ctx, http.MethodPut, "/v1/sys/unseal", body, &after); err != nil {
		return 0, err
	}
	if after.Sealed {
		return 0, errors.New("still sealed after the key was accepted: the key file does not hold the only share (threshold 1)")
	}
	return DidUnseal, nil
}

// Run checks every interval until ctx ends, logging changes only.
func (u *Unsealer) Run(ctx context.Context, logger *slog.Logger) {
	var last string
	for {
		r, err := u.Check(ctx)
		if ctx.Err() != nil {
			return
		}
		msg := ""
		switch {
		case err != nil:
			msg = "error: " + err.Error()
		case r == DidUnseal:
			msg = "unsealed"
		case r == Uninitialised:
			msg = "not initialised (run bao-init.sh)"
		default:
			msg = "unsealed (no action)"
		}
		if r == DidUnseal || msg != last {
			if err != nil {
				logger.Warn("openbao-unsealer", "state", msg)
			} else {
				logger.Info("openbao-unsealer", "state", msg)
			}
		}
		last = msg
		select {
		case <-ctx.Done():
			return
		case <-time.After(u.every):
		}
	}
}

func (u *Unsealer) readKey() (string, error) {
	f, err := os.Open(u.keyFile)
	if err != nil {
		return "", fmt.Errorf("unseal key file %s: %w", u.keyFile, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxKeyFile+1))
	if err != nil {
		return "", fmt.Errorf("unseal key file %s: read failed", u.keyFile)
	}
	if len(b) > maxKeyFile {
		return "", fmt.Errorf("unseal key file %s: larger than %d bytes", u.keyFile, maxKeyFile)
	}
	key := strings.TrimSpace(string(b))
	if key == "" {
		return "", fmt.Errorf("unseal key file %s: empty", u.keyFile)
	}
	return key, nil
}

func (u *Unsealer) status(ctx context.Context) (sealStatus, error) {
	var st sealStatus
	err := u.do(ctx, http.MethodGet, "/v1/sys/seal-status", nil, &st)
	return st, err
}

// do sends one request and decodes a 200 JSON answer into out. On another
// status the error names the path and status only: OpenBao's error text
// for sys/unseal never echoes the key, but nothing of the body is kept.
func (u *Unsealer) do(ctx context.Context, method, path string, body []byte, out any) error {
	ref := *u.base
	ref.Path = strings.TrimSuffix(ref.Path, "/") + path
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, ref.String(), rd)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return fmt.Errorf("%s %s: HTTP %d", method, path, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(out); err != nil {
		return fmt.Errorf("%s %s: decode: %w", method, path, err)
	}
	return nil
}
