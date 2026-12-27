package acl_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/telephony/acl"
	"atsap-api/internal/telephony/acl/ari"
	"atsap-api/internal/telephony/ports"
)

// pbx-queues task 3.7 gate: the startup sweep's engine adapter.

func newSweepAdapter(t *testing.T, handler http.HandlerFunc) *acl.EngineSweepAdapter {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return acl.NewEngineSweepAdapter(ari.New(srv.URL, "u", "p", "voip-app"))
}

func TestEngineSweepAdapter_ListsChannelsWithTheirStasisApp(t *testing.T) {
	gw := newSweepAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/channels":
			_, _ = w.Write([]byte(`[{"id":"acdo-1-0"},{"id":"1700.1","dialplan":{"app_name":"Stasis","app_data":"voip-app"}}]`))
		case "/bridges":
			_, _ = w.Write([]byte(`[{"id":"atsa-q-1"}]`))
		}
	})

	chans, err := gw.ListChannels(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []ports.EngineChannel{{ID: "acdo-1-0"}, {ID: "1700.1", StasisApp: "voip-app"}}, chans)
	bridges, err := gw.ListBridges(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []ports.BridgeID{"atsa-q-1"}, bridges)
}

func TestEngineSweepAdapter_AlreadyGoneIsSuccess(t *testing.T) {
	var mu sync.Mutex
	var reqs []string
	gw := newSweepAdapter(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "gone") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	require.NoError(t, gw.HangupChannel(context.Background(), "acdo-1-0"))
	require.NoError(t, gw.HangupChannel(context.Background(), "acdo-gone"))
	require.NoError(t, gw.DestroyBridge(context.Background(), "atsa-q-1"))
	require.NoError(t, gw.DestroyBridge(context.Background(), "atsa-q-gone"))
	assert.Equal(t, []string{
		"DELETE /channels/acdo-1-0", "DELETE /channels/acdo-gone",
		"DELETE /bridges/atsa-q-1", "DELETE /bridges/atsa-q-gone",
	}, reqs)
}

func TestEngineSweepAdapter_OtherFailuresAreErrors(t *testing.T) {
	gw := newSweepAdapter(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	assert.Error(t, gw.HangupChannel(context.Background(), "acdo-1-0"))
	assert.Error(t, gw.DestroyBridge(context.Background(), "atsa-q-1"))
	_, err := gw.ListChannels(context.Background())
	assert.Error(t, err)
}
