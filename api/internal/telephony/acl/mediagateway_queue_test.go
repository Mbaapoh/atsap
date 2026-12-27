package acl_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/telephony/ports"
)

// pbx-queues task 3.3, design D4 item 5: the MediaGateway operations a
// queue needs, over a fake ARI.

type ariRequest struct {
	method string
	path   string
	query  url.Values
}

type ariRecorder struct {
	mu   sync.Mutex
	reqs []ariRequest
}

func (r *ariRecorder) handler(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.reqs = append(r.reqs, ariRequest{req.Method, req.URL.Path, req.URL.Query()})
		r.mu.Unlock()
		w.WriteHeader(status)
		if body != "" {
			_, _ = w.Write([]byte(body))
		}
	}
}

func (r *ariRecorder) last(t *testing.T) ariRequest {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	require.NotEmpty(t, r.reqs)
	return r.reqs[len(r.reqs)-1]
}

func TestMediaGatewayAdapter_CreateBridgeWithID(t *testing.T) {
	rec := &ariRecorder{}
	gw := newTestGateway(t, rec.handler(http.StatusOK, `{"id":"atsa-q-1"}`))

	require.NoError(t, gw.CreateBridgeWithID(context.Background(), "atsa-q-1", "holding"))
	got := rec.last(t)
	assert.Equal(t, http.MethodPost, got.method)
	assert.Equal(t, "/bridges", got.path)
	assert.Equal(t, "atsa-q-1", got.query.Get("bridgeId"))
	assert.Equal(t, "holding", got.query.Get("type"))
}

func TestMediaGatewayAdapter_RemoveChannelFromBridge(t *testing.T) {
	rec := &ariRecorder{}
	gw := newTestGateway(t, rec.handler(http.StatusNoContent, ""))

	require.NoError(t, gw.RemoveChannelFromBridge(context.Background(), "bridge-1", "chan-1"))
	got := rec.last(t)
	assert.Equal(t, http.MethodPost, got.method)
	assert.Equal(t, "/bridges/bridge-1/removeChannel", got.path)
	assert.Equal(t, "chan-1", got.query.Get("channel"))
}

func TestMediaGatewayAdapter_BridgeMOH(t *testing.T) {
	t.Run("start with a class", func(t *testing.T) {
		rec := &ariRecorder{}
		gw := newTestGateway(t, rec.handler(http.StatusNoContent, ""))
		require.NoError(t, gw.StartBridgeMOH(context.Background(), "atsa-q-1", "jazz"))
		got := rec.last(t)
		assert.Equal(t, http.MethodPost, got.method)
		assert.Equal(t, "/bridges/atsa-q-1/moh", got.path)
		assert.Equal(t, "jazz", got.query.Get("mohClass"))
	})
	t.Run("start with the default class", func(t *testing.T) {
		rec := &ariRecorder{}
		gw := newTestGateway(t, rec.handler(http.StatusNoContent, ""))
		require.NoError(t, gw.StartBridgeMOH(context.Background(), "atsa-q-1", ""))
		assert.False(t, rec.last(t).query.Has("mohClass"), "no class leaves the engine's default")
	})
	t.Run("stop", func(t *testing.T) {
		rec := &ariRecorder{}
		gw := newTestGateway(t, rec.handler(http.StatusNoContent, ""))
		require.NoError(t, gw.StopBridgeMOH(context.Background(), "atsa-q-1"))
		got := rec.last(t)
		assert.Equal(t, http.MethodDelete, got.method)
		assert.Equal(t, "/bridges/atsa-q-1/moh", got.path)
	})
	t.Run("failures propagate", func(t *testing.T) {
		rec := &ariRecorder{}
		gw := newTestGateway(t, rec.handler(http.StatusInternalServerError, `{"message":"boom"}`))
		assert.Error(t, gw.StartBridgeMOH(context.Background(), "atsa-q-1", ""))
		assert.Error(t, gw.StopBridgeMOH(context.Background(), "atsa-q-1"))
		assert.Error(t, gw.RemoveChannelFromBridge(context.Background(), "b", "c"))
		assert.Error(t, gw.CreateBridgeWithID(context.Background(), "b", "holding"))
	})
}

func TestMediaGatewayAdapter_OriginateWithID(t *testing.T) {
	req := ports.OriginateRequest{
		EndpointURI: "PJSIP/1001", ChannelID: "acdo-offer-1", TimeoutSeconds: 15,
		Variables: map[string]string{"ATSA_QUEUE_OFFER": "offer"},
	}

	t.Run("the explicit id reaches the engine", func(t *testing.T) {
		rec := &ariRecorder{}
		gw := newTestGateway(t, rec.handler(http.StatusOK, `{"id":"acdo-offer-1"}`))
		ref, err := gw.OriginateWithID(context.Background(), req)
		require.NoError(t, err)
		assert.Equal(t, ports.ChannelRef("acdo-offer-1"), ref)
		got := rec.last(t)
		assert.Equal(t, "acdo-offer-1", got.query.Get("channelId"))
		assert.Equal(t, "15", got.query.Get("timeout"))
	})

	// SPIKE-Q3: a reused channel id returns 409 while the first lives.
	t.Run("409 is ErrOfferExists", func(t *testing.T) {
		rec := &ariRecorder{}
		gw := newTestGateway(t, rec.handler(http.StatusConflict, `{"message":"Channel with given unique ID already exists"}`))
		ref, err := gw.OriginateWithID(context.Background(), req)
		require.ErrorIs(t, err, ports.ErrOfferExists)
		assert.Empty(t, ref)
	})

	t.Run("another failure is not ErrOfferExists", func(t *testing.T) {
		rec := &ariRecorder{}
		gw := newTestGateway(t, rec.handler(http.StatusInternalServerError, `{"message":"boom"}`))
		_, err := gw.OriginateWithID(context.Background(), req)
		require.Error(t, err)
		assert.False(t, errors.Is(err, ports.ErrOfferExists))
	})

	t.Run("an empty id is refused before the engine", func(t *testing.T) {
		rec := &ariRecorder{}
		gw := newTestGateway(t, rec.handler(http.StatusOK, `{"id":"x"}`))
		_, err := gw.OriginateWithID(context.Background(), ports.OriginateRequest{EndpointURI: "PJSIP/1001"})
		require.Error(t, err)
		rec.mu.Lock()
		defer rec.mu.Unlock()
		assert.Empty(t, rec.reqs)
	})
}

// LLD-01 §23.1 Hold: the caller's channel carries its entry.
func TestMediaGatewayAdapter_SetChannelVariable(t *testing.T) {
	t.Run("the variable reaches the channel", func(t *testing.T) {
		rec := &ariRecorder{}
		gw := newTestGateway(t, rec.handler(http.StatusNoContent, ""))
		require.NoError(t, gw.SetChannelVariable(context.Background(), "chan-1", "ATSA_QUEUE_ENTRY", "entry-1"))
		got := rec.last(t)
		assert.Equal(t, http.MethodPost, got.method)
		assert.Equal(t, "/channels/chan-1/variable", got.path)
		assert.Equal(t, "ATSA_QUEUE_ENTRY", got.query.Get("variable"))
		assert.Equal(t, "entry-1", got.query.Get("value"))
	})
	t.Run("a failure propagates", func(t *testing.T) {
		rec := &ariRecorder{}
		gw := newTestGateway(t, rec.handler(http.StatusNotFound, `{"message":"Channel not found"}`))
		assert.Error(t, gw.SetChannelVariable(context.Background(), "chan-1", "ATSA_QUEUE_ENTRY", "entry-1"))
	})
}
