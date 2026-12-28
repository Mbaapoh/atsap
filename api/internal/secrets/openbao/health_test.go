package openbao

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func serveOnSocket(t *testing.T, status int) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "bao") // short path: socket paths are length-limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "agent.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sys/health" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"sealed":true,"cluster_id":"secret-looking-id"}`))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

func TestHealth_States(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   error
	}{
		{http.StatusOK, nil},
		{http.StatusServiceUnavailable, ErrSealed},
		{http.StatusNotImplemented, ErrUnavailable},  // not initialised
		{http.StatusTooManyRequests, ErrUnavailable}, // standby
	} {
		err := NewHealth(serveOnSocket(t, tc.status)).Check(context.Background())
		if !errors.Is(err, tc.want) {
			t.Errorf("status %d: err = %v, want %v", tc.status, err, tc.want)
		}
		if err != nil && strings.Contains(err.Error(), "secret-looking-id") {
			t.Errorf("status %d: error carries the response body", tc.status)
		}
	}
}

func TestHealth_NoAgentIsUnavailable(t *testing.T) {
	err := NewHealth(filepath.Join(t.TempDir(), "missing.sock")).Check(context.Background())
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}
