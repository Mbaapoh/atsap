package acl

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/telephony/acl/ari"
)

func TestEngineSpoolAdapter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/ari/recordings/stored":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"name":"vm-1","format":"wav"},{"name":"vm-2","format":"wav"},{"name":"other-3","format":"wav"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/ari/recordings/stored/vm-1/file":
			_, _ = w.Write([]byte("audio-bytes"))
		case r.Method == http.MethodDelete && r.URL.Path == "/ari/recordings/stored/vm-1":
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && r.URL.Path == "/ari/recordings/stored/gone":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	adapter := NewEngineSpoolAdapter(ari.New(srv.URL+"/ari", "u", "p", "atsapbx"))
	ctx := context.Background()

	entries, err := adapter.List(ctx, "vm-", time.Time{})
	require.NoError(t, err)
	require.Len(t, entries, 2)
	assert.Equal(t, "vm-1", entries[0].Name)
	assert.Equal(t, "vm-2", entries[1].Name)

	rc, size, err := adapter.Open(ctx, "vm-1")
	require.NoError(t, err)
	got, err := io.ReadAll(rc)
	require.NoError(t, rc.Close())
	require.NoError(t, err)
	assert.Equal(t, int64(11), size)
	assert.Equal(t, "audio-bytes", string(got))

	require.NoError(t, adapter.Delete(ctx, "vm-1"))
	require.NoError(t, adapter.Delete(ctx, "gone"))
}
