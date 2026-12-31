//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/config"
	pbxapp "atsap-api/internal/pbx/application"
	corepostgres "atsap-api/internal/postgres"
)

// TestWireVoicemailRuntime_AudioForTheRetentionSweeper pins the #40
// review fix: the recording store the runtime builds is handed to the
// retention sweeper, so purged voicemail audio is really deleted
// (pbx-voicemail 6.3, design D2). With no storage KEK there is no store,
// and the deleter must be a nil interface (not a nil pointer inside one),
// so the sweeper skips the purge step instead of calling a nil store.
func TestWireVoicemailRuntime_AudioForTheRetentionSweeper(t *testing.T) {
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		databaseURL = "postgres://atsapbx_app:devpassword123@localhost:15432/atsapbx_test?sslmode=disable"
	}
	pool, err := corepostgres.Open(context.Background(), databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	// A cancelled context: the handoff worker's first poll fails at once
	// and Run returns, so nothing keeps running after the test.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	t.Setenv("ATSAPBX_MEDIA_PLAY_DIR", "")

	t.Run("no KEK: no deleter", func(t *testing.T) {
		t.Setenv("ATSAPBX_STORAGE_KEK", "")
		t.Setenv("ATSAPBX_STORAGE_KEK_ID", "")
		_, audio, cleanup, err := wireVoicemailRuntime(ctx, config.Config{}, pool, nil, nil, nil, &pbxapp.Service{}, discard)
		require.NoError(t, err)
		t.Cleanup(cleanup)
		assert.Nil(t, audio)
		assert.True(t, audio == nil, "a nil interface, so the sweeper's nil check skips the purge")
	})

	t.Run("KEK set: the recording store is the deleter", func(t *testing.T) {
		t.Setenv("ATSAPBX_STORAGE_KEK", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x11}, 32)))
		t.Setenv("ATSAPBX_STORAGE_KEK_ID", "kek-unit-1")
		_, audio, cleanup, err := wireVoicemailRuntime(ctx, config.Config{RecordingLocalDir: t.TempDir()}, pool, nil, nil, nil, &pbxapp.Service{}, discard)
		require.NoError(t, err)
		t.Cleanup(cleanup)
		require.NotNil(t, audio, "without it the sweeper never deletes purged audio")
	})
}
