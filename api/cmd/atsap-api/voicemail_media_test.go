//go:build integration

// Tagged integration (like alerts_test.go) even though this test needs no
// database: cmd/atsap-api imports every postgres/application package, so an
// untagged test here would pull all integration-only packages into the unit
// coverage denominator (scripts/coverage-go.sh).
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/config"
	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	pbxrpc "atsap-api/internal/pbx/rpc"
	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/recordingstore"
)

func TestWireVoicemailMessages(t *testing.T) {
	validKEK := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x11}, 32))
	validMediaKey := hex.EncodeToString(bytes.Repeat([]byte{0x22}, 32))
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("no KEK leaves handler and routes unchanged", func(t *testing.T) {
		t.Setenv("ATSAPBX_STORAGE_KEK", "")
		t.Setenv("ATSAPBX_STORAGE_KEK_ID", "")

		base := pbxrpc.NewPbxHandler(nil)
		handlers := map[string]http.Handler{}
		got, err := wireVoicemailMessages(config.Config{}, &corepostgres.Pool{}, nil, nil, base, handlers, nil, discard)
		require.NoError(t, err)
		assert.Same(t, base, got)
		_, mounted := handlers[recordingstore.MediaRoutePrefix]
		assert.False(t, mounted, "/media/rec/ must not be mounted when KEK is unset")

		_, rpcErr := got.ListVoicemails(context.Background(), connect.NewRequest(&atsapbxv1.ListVoicemailsRequest{}))
		require.Error(t, rpcErr)
		assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(rpcErr))
	})

	t.Run("KEK set with missing media signing key fails hard", func(t *testing.T) {
		t.Setenv("ATSAPBX_STORAGE_KEK", validKEK)
		t.Setenv("ATSAPBX_STORAGE_KEK_ID", "kek-unit-1")

		base := pbxrpc.NewPbxHandler(nil)
		handlers := map[string]http.Handler{}
		_, err := wireVoicemailMessages(config.Config{
			RecordingLocalDir: t.TempDir(),
		}, &corepostgres.Pool{}, nil, nil, base, handlers, nil, discard)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "voicemail media signing key")
		_, mounted := handlers[recordingstore.MediaRoutePrefix]
		assert.False(t, mounted)
	})

	t.Run("KEK set with invalid media signing key fails hard", func(t *testing.T) {
		t.Setenv("ATSAPBX_STORAGE_KEK", validKEK)
		t.Setenv("ATSAPBX_STORAGE_KEK_ID", "kek-unit-1")

		for _, bad := range []string{
			"not-hex",
			"01020304",
			"ccccccccccccccccccccccccccccccccccccccccccccccccccccccccdddddddd", // dev literal without CookieInsecure
		} {
			base := pbxrpc.NewPbxHandler(nil)
			handlers := map[string]http.Handler{}
			_, err := wireVoicemailMessages(config.Config{
				RecordingLocalDir:  t.TempDir(),
				MediaSigningKeyHex: bad,
			}, &corepostgres.Pool{}, nil, nil, base, handlers, nil, discard)
			require.Error(t, err, "bad key %q must fail startup", bad)
			assert.Contains(t, err.Error(), "voicemail media signing key")
			_, mounted := handlers[recordingstore.MediaRoutePrefix]
			assert.False(t, mounted)
		}
	})

	t.Run("KEK set with valid key mounts media route and wires RPCs", func(t *testing.T) {
		t.Setenv("ATSAPBX_STORAGE_KEK", validKEK)
		t.Setenv("ATSAPBX_STORAGE_KEK_ID", "kek-unit-1")

		base := pbxrpc.NewPbxHandler(nil)
		handlers := map[string]http.Handler{}
		got, err := wireVoicemailMessages(config.Config{
			RecordingLocalDir:  t.TempDir(),
			MediaSigningKeyHex: validMediaKey,
		}, &corepostgres.Pool{}, nil, nil, base, handlers, nil, discard)
		require.NoError(t, err)
		require.NotNil(t, got)

		mediaHandler, mounted := handlers[recordingstore.MediaRoutePrefix]
		require.True(t, mounted, "handlers[/media/rec/] must be mounted")
		require.NotNil(t, mediaHandler)

		// Verify the mounted media route responds with media headers.
		rec := httptest.NewRecorder()
		mediaHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, recordingstore.MediaRoutePrefix+"invalid-token", nil))
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
		assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))

		// Verify the slice-4 RPCs are wired (answers UNAUTHENTICATED, not UNIMPLEMENTED).
		_, rpcErr := got.ListVoicemails(context.Background(), connect.NewRequest(&atsapbxv1.ListVoicemailsRequest{}))
		require.Error(t, rpcErr)
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(rpcErr))
	})
}
