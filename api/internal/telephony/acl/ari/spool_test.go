package ari

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStoredRecording_OpenDeleteList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/ari/recordings/stored":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"name":"vm-abc","format":"wav"},{"name":"rec-xyz","format":"wav"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/ari/recordings/stored/vm-abc/file":
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write([]byte("RIFFdata"))
		case r.Method == http.MethodGet && r.URL.Path == "/ari/recordings/stored/missing/file":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"Recording not found"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/ari/recordings/stored/vm-abc":
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := New(srv.URL+"/ari", "user", "pass", "atsapbx")
	ctx := context.Background()

	// List
	list, err := c.ListStoredRecordings(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "vm-abc", list[0].Name)

	// Open success
	rc, size, err := c.OpenStoredRecording(ctx, "vm-abc")
	require.NoError(t, err)
	data, err := io.ReadAll(rc)
	require.NoError(t, rc.Close())
	require.NoError(t, err)
	assert.Equal(t, int64(8), size)
	assert.Equal(t, "RIFFdata", string(data))

	// Open 404 returns *StatusError
	_, _, err = c.OpenStoredRecording(ctx, "missing")
	var se *StatusError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, http.StatusNotFound, se.Code)

	// Path traversal refused before HTTP call
	_, _, err = c.OpenStoredRecording(ctx, "../secret")
	require.Error(t, err)
	require.Error(t, c.DeleteStoredRecording(ctx, "a/b"))
	require.Error(t, c.DeleteStoredRecording(ctx, ""))

	// Delete success
	require.NoError(t, c.DeleteStoredRecording(ctx, "vm-abc"))
}
