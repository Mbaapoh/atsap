package acl_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/telephony/acl"
	"atsap-api/internal/telephony/acl/ari"
	"atsap-api/internal/telephony/ports"
)

func newTestGateway(t *testing.T, handler http.HandlerFunc) *acl.MediaGatewayAdapter {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client := ari.New(srv.URL, "u", "p", "voip-app")
	return acl.NewMediaGatewayAdapter(client)
}

func TestMediaGatewayAdapter_Originate(t *testing.T) {
	var gotEndpoint, gotChannelID string
	gw := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		gotEndpoint = r.URL.Query().Get("endpoint")
		gotChannelID = r.URL.Query().Get("channelId")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"chan1"}`))
	})

	ref, err := gw.Originate(context.Background(), ports.OriginateRequest{
		EndpointURI: "PJSIP/1000", ChannelID: "atsa-part-1",
	})
	require.NoError(t, err)
	assert.Equal(t, ports.ChannelRef("chan1"), ref)
	assert.Equal(t, "PJSIP/1000", gotEndpoint)
	assert.Equal(t, "atsa-part-1", gotChannelID)
}

func TestMediaGatewayAdapter_Originate_Error(t *testing.T) {
	gw := newTestGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	_, err := gw.Originate(context.Background(), ports.OriginateRequest{EndpointURI: "PJSIP/1000"})
	assert.Error(t, err)
}

func TestMediaGatewayAdapter_CreateBridge(t *testing.T) {
	gw := newTestGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"bridge1"}`))
	})
	id, err := gw.CreateBridge(context.Background(), "mixing")
	require.NoError(t, err)
	assert.Equal(t, ports.BridgeID("bridge1"), id)
}

func TestMediaGatewayAdapter_CreateBridge_Error(t *testing.T) {
	gw := newTestGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	_, err := gw.CreateBridge(context.Background(), "mixing")
	assert.Error(t, err)
}

func TestMediaGatewayAdapter_AddChannelToBridge(t *testing.T) {
	var gotPath string
	gw := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	})
	err := gw.AddChannelToBridge(context.Background(), "bridge1", "chan1")
	require.NoError(t, err)
	assert.Equal(t, "/bridges/bridge1/addChannel", gotPath)
}

func TestMediaGatewayAdapter_AddChannelToBridge_Error(t *testing.T) {
	gw := newTestGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	err := gw.AddChannelToBridge(context.Background(), "bridge1", "chan1")
	assert.Error(t, err)
}

func TestMediaGatewayAdapter_DestroyBridge(t *testing.T) {
	var gotMethod string
	gw := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		w.WriteHeader(http.StatusNoContent)
	})
	err := gw.DestroyBridge(context.Background(), "bridge1")
	require.NoError(t, err)
	assert.Equal(t, http.MethodDelete, gotMethod)
}

func TestMediaGatewayAdapter_DestroyBridge_Error(t *testing.T) {
	gw := newTestGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	err := gw.DestroyBridge(context.Background(), "bridge1")
	assert.Error(t, err)
}

func TestMediaGatewayAdapter_StartPlayback(t *testing.T) {
	var gotMedia string
	gw := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		gotMedia = r.URL.Query().Get("media")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"pb1"}`))
	})
	_, err := gw.StartPlayback(context.Background(), "chan1", "sound:hello")
	require.NoError(t, err)
	assert.Equal(t, "sound:hello", gotMedia)
}

// ivr-caller-feedback D1: an announcement and a prompt are one playback,
// the media listed in play order.
func TestMediaGatewayAdapter_StartPlayback_SeveralMedia(t *testing.T) {
	var gotMedia []string
	gw := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		gotMedia = r.URL.Query()["media"]
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"pb1"}`))
	})
	id, err := gw.StartPlayback(context.Background(), "chan1", "sound:pm-invalid-option", "sound:hello")
	require.NoError(t, err)
	assert.Equal(t, "pb1", id)
	assert.Equal(t, []string{"sound:pm-invalid-option,sound:hello"}, gotMedia)
}

func TestMediaGatewayAdapter_StartPlayback_Error(t *testing.T) {
	gw := newTestGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	_, err := gw.StartPlayback(context.Background(), "chan1", "sound:hello")
	assert.Error(t, err)
}

func TestMediaGatewayAdapter_StartSnoop_NotImplemented(t *testing.T) {
	gw := newTestGateway(t, func(_ http.ResponseWriter, _ *http.Request) {
		t.Fatal("StartSnoop must not make an ARI call in this change")
	})
	_, err := gw.StartSnoop(context.Background(), "chan1", ports.SnoopRequest{})
	assert.Error(t, err)
}

func TestMediaGatewayAdapter_DestroyChannel(t *testing.T) {
	var gotMethod, gotPath string
	gw := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusNoContent)
	})
	err := gw.DestroyChannel(context.Background(), "chan1")
	require.NoError(t, err)
	assert.Equal(t, http.MethodDelete, gotMethod)
	assert.Equal(t, "/channels/chan1", gotPath)
}

func TestMediaGatewayAdapter_DestroyChannel_Error(t *testing.T) {
	gw := newTestGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	err := gw.DestroyChannel(context.Background(), "chan1")
	assert.Error(t, err)
}

// TestMediaGatewayAdapter_RejectChannel_MapsCause covers the arriving-call
// refusal contract (PRD §12.4, design D3): every refusal is a standard SIP
// response, never silence.
func TestMediaGatewayAdapter_RejectChannel_MapsCause(t *testing.T) {
	for _, tc := range []struct {
		cause  ports.RefusalCause
		reason string
	}{
		{ports.RefusalNotFound, "unallocated"},
		{ports.RefusalUnavailable, "congestion"},
		{ports.RefusalUnreachable, "no_answer"}, // SIP 480: an unreachable destination
		{ports.RefusalForbidden, "rejected"},
		{ports.RefusalBusy, "busy"}, // SIP 486, Q.850 17: a full queue (pbx-queues D6)
	} {
		t.Run(string(tc.cause), func(t *testing.T) {
			var gotMethod, gotReason string
			gw := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				gotReason = r.URL.Query().Get("reason")
				w.WriteHeader(http.StatusNoContent)
			})
			err := gw.RejectChannel(context.Background(), "chan1", tc.cause)
			require.NoError(t, err)
			assert.Equal(t, http.MethodDelete, gotMethod)
			assert.Equal(t, tc.reason, gotReason)
		})
	}
}

func TestMediaGatewayAdapter_RejectChannel_RefusalNoneIsAnError(t *testing.T) {
	gw := newTestGateway(t, func(_ http.ResponseWriter, _ *http.Request) {
		t.Fatal("a refusal that refuses nothing must not reach the engine")
	})
	assert.Error(t, gw.RejectChannel(context.Background(), "chan1", ports.RefusalNone))
}

func TestMediaGatewayAdapter_RingAndAnswerChannel(t *testing.T) {
	var gotPaths []string
	gw := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	})
	require.NoError(t, gw.RingChannel(context.Background(), "chan1"))
	require.NoError(t, gw.AnswerChannel(context.Background(), "chan1"))
	assert.Equal(t, []string{"POST /channels/chan1/ring", "POST /channels/chan1/answer"}, gotPaths)
}
