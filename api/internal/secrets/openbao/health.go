// Package openbao talks to OpenBao through the app's own Agent: its API
// proxy listens on a Unix socket in the secrets volume and adds the
// Agent's token (prod-readiness design D14.5). The app is not on the
// secrets network and holds no OpenBao token itself.
package openbao

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

// Errors a health check reports. Neither carries anything from OpenBao's
// answer.
var (
	ErrSealed      = errors.New("openbao: sealed")
	ErrUnavailable = errors.New("openbao: unavailable")
)

// Health checks OpenBao's state through the Agent's socket.
type Health struct {
	client *http.Client
}

// NewHealth returns a checker for the Agent API proxy at socketPath.
func NewHealth(socketPath string) *Health {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	return &Health{client: &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", socketPath)
			},
			DisableKeepAlives: true,
		},
	}}
}

// Check returns nil when OpenBao is initialised, unsealed and active,
// ErrSealed when it is sealed, ErrUnavailable otherwise (the Agent or the
// server unreachable, or not initialised). sys/health needs no token.
func (h *Health) Check(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://openbao/v1/sys/health?standbyok=true&perfstandbyok=true", nil)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusServiceUnavailable:
		return ErrSealed
	default:
		return ErrUnavailable
	}
}
