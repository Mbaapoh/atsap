package ready

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestWait_NoFileConfiguredOrPresentReturnsAtOnce(t *testing.T) {
	if err := Wait(context.Background(), "", ":0", time.Millisecond, time.Hour); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), ".ready")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Wait(context.Background(), f, ":0", time.Millisecond, time.Hour); err != nil {
		t.Fatal(err)
	}
}

// While waiting the process is alive but not ready; once the Agent writes
// .ready it goes on and the placeholder server is gone.
func TestWait_ServesNotReadyThenContinues(t *testing.T) {
	f := filepath.Join(t.TempDir(), ".ready")
	addr := freeAddr(t)
	done := make(chan error, 1)
	go func() { done <- Wait(context.Background(), f, addr, 10*time.Millisecond, time.Hour) }()

	client := &http.Client{Timeout: 2 * time.Second}
	var ready, healthy int
	for i := 0; i < 100; i++ {
		if r, err := client.Get("http://" + addr + "/readyz"); err == nil {
			ready = r.StatusCode
			_ = r.Body.Close()
			if h, err := client.Get("http://" + addr + "/healthz"); err == nil {
				healthy = h.StatusCode
				_ = h.Body.Close()
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ready != http.StatusServiceUnavailable || healthy != http.StatusOK {
		t.Fatalf("readyz = %d healthz = %d, want 503 and 200", ready, healthy)
	}
	select {
	case err := <-done:
		t.Fatalf("returned before .ready existed: %v", err)
	default:
	}

	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not continue after .ready appeared")
	}
	// The port is free again for the real server.
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("placeholder server still holds %s: %v", addr, err)
	}
	_ = ln.Close()
}

func TestWait_StopsOnSignal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Wait(ctx, filepath.Join(t.TempDir(), ".ready"), freeAddr(t), 10*time.Millisecond, time.Hour)
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not stop")
	}
}
