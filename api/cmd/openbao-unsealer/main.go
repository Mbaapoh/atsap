// Command openbao-unsealer is staging's OpenBao unseal sidecar
// (prod-readiness task 2.2, OQ-12b, D-109). Staging's OpenBao is
// initialised with one unseal key (1 share, threshold 1) kept on the host
// in a root-only file; this sidecar reads that file and unseals the server
// whenever it finds it initialised and sealed (after every start of the
// server, a host reboot or an OOM kill), so staging comes back unattended.
// Production never runs it: its OpenBao uses Shamir shares held by the
// owner (OQ-12).
//
// It ships in the app image (distroless, no shell) rather than the OpenBao
// image, so changing it never restarts, and so never seals, the server.
//
// Configuration (environment):
//
//	BAO_ADDR             https://openbao.internal:8200
//	BAO_CACERT           the stack's internal CA certificate (PEM)
//	BAO_UNSEAL_KEY_FILE  the unseal key file (read on each unseal, never logged)
//	UNSEAL_INTERVAL      how often to check the seal status (default 10s)
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := configFromEnv(os.Getenv)
	if err != nil {
		logger.Error("openbao-unsealer: configuration", "error", err.Error())
		os.Exit(2)
	}
	u, err := New(cfg)
	if err != nil {
		logger.Error("openbao-unsealer: configuration", "error", err.Error())
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	logger.Info("openbao-unsealer: watching", "addr", cfg.Addr, "interval", cfg.Interval.String())
	u.Run(ctx, logger)
}

// configFromEnv reads the sidecar's settings; getenv is os.Getenv in main.
func configFromEnv(getenv func(string) string) (Config, error) {
	cfg := Config{
		Addr:     getenv("BAO_ADDR"),
		CACert:   getenv("BAO_CACERT"),
		KeyFile:  getenv("BAO_UNSEAL_KEY_FILE"),
		Interval: 10 * time.Second,
	}
	if v := getenv("UNSEAL_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Second {
			return Config{}, fmt.Errorf("UNSEAL_INTERVAL %q: want a duration of at least 1s", v)
		}
		cfg.Interval = d
	}
	for name, v := range map[string]string{"BAO_ADDR": cfg.Addr, "BAO_CACERT": cfg.CACert, "BAO_UNSEAL_KEY_FILE": cfg.KeyFile} {
		if v == "" {
			return Config{}, fmt.Errorf("%s is required", name)
		}
	}
	return cfg, nil
}
