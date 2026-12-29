package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"atsap-api/internal/secrets/ready"
)

// awaitSecrets runs ready.Wait with the process's environment and
// signals when serving (subcommands run in a live container and never
// wait). It returns false when the process was stopped while waiting.
func awaitSecrets() bool {
	if len(os.Args) >= 2 {
		return true
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	return ready.Wait(ctx, os.Getenv("ATSAPBX_SECRETS_READY_PATH"), addr, time.Second, 30*time.Second) == nil
}
