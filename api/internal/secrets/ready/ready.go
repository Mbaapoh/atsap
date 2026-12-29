// Package ready waits for the app's OpenBao Agent to render its secret
// files before the app reads its configuration (prod-readiness 2.8).
package ready

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"time"
)

// Wait blocks until readyFile exists (prod-readiness 2.8, design
// D14.8). Under OpenBao the app's Agent writes every secret file and then
// `.ready`; when OpenBao is sealed or down at start, nothing is written.
// Rather than exit (and depend on someone to start it again after the
// unseal), the process waits: it answers /healthz 200 and /readyz 503 on
// addr meanwhile, and goes on as soon as the Agent has rendered. An empty
// readyFile (no OpenBao) returns at once. It returns ctx.Err() when ctx
// ends first.
func Wait(ctx context.Context, readyFile, addr string, poll, logEvery time.Duration) error {
	if readyFile == "" || exists(readyFile) {
		return nil
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"status":"not-ready","checks":{"secrets":"waiting"}}`))
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		// Keep waiting without the placeholder: the real server reports
		// the bind problem once the secrets are there.
		_, _ = os.Stderr.WriteString("waiting for secrets: no placeholder server on " + addr + ": " + err.Error() + "\n")
	} else {
		go func() { _ = srv.Serve(ln) }()
		defer func() {
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(sctx)
		}()
	}
	// The logger needs config, which needs the secrets: plain stderr.
	_, _ = os.Stderr.WriteString("waiting for secrets: " + readyFile + " (OpenBao sealed or its Agent not rendered yet)\n")
	tick := time.NewTicker(poll)
	defer tick.Stop()
	lastLog := time.Now()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			if exists(readyFile) {
				_, _ = os.Stderr.WriteString("secrets rendered, starting\n")
				return nil
			}
			if time.Since(lastLog) >= logEvery {
				_, _ = os.Stderr.WriteString("still waiting for secrets: " + readyFile + "\n")
				lastLog = time.Now()
			}
		}
	}
}

func exists(path string) bool {
	_, err := os.Stat(path) // #nosec G703 -- path is the operator's ATSAPBX_SECRETS_READY_PATH
	return err == nil || !errors.Is(err, os.ErrNotExist)
}
