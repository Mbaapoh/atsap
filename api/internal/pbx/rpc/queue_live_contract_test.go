package rpc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/genproto/atsapbx/v1/atsapbxv1connect"
	identityapp "atsap-api/internal/identity/application"
	identityports "atsap-api/internal/identity/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// TestQueueLiveContract_MountedAndUnimplemented is the contract wire test
// of pbx-queues task 5.0c: GetQueueLive is reachable through the generated
// client at its public procedure path, over HTTP, and answers
// UNIMPLEMENTED (never a panic or a 404) until task 5.1 serves it, even
// with the queue service wired. Task 5.1 flips it to "implemented".
func TestQueueLiveContract_MountedAndUnimplemented(t *testing.T) {
	e := newEnv(t)
	mux := http.NewServeMux()
	path, served := atsapbxv1connect.NewPbxServiceHandler(e.h.WithQueues(newFakeQueues()))
	mux.Handle(path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served.ServeHTTP(w, r.WithContext(identityapp.WithTenantContext(r.Context(),
			&identityports.TenantContext{TenantID: e.tenant, PrincipalID: shareddomain.NewPrincipalID()})))
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client := atsapbxv1connect.NewPbxServiceClient(srv.Client(), srv.URL)

	_, err := client.GetQueueLive(context.Background(), connect.NewRequest(&atsapbxv1.GetQueueLiveRequest{
		TenantId: e.tenant.String(), QueueIds: []string{"00000000-0000-4000-8000-000000000b01"},
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err))
	assert.Equal(t, "/atsapbx.v1.PbxService/GetQueueLive", atsapbxv1connect.PbxServiceGetQueueLiveProcedure)
}

// TestQueueSnapshot_CarriesNoEngineIdentifier pins design D8 and the 5.0c
// contract: no field of the snapshot, at any depth, names an engine
// identifier (channel, bridge, endpoint, Asterisk unique or linked id).
// The agent row carries principal_id (1.2c review) and the entry its pbx
// entry id, both pbx ids.
func TestQueueSnapshot_CarriesNoEngineIdentifier(t *testing.T) {
	banned := []string{"channel", "bridge", "endpoint", "asterisk", "unique", "linked", "ari", "sip", "pjsip", "call_id"}
	seen := map[protoreflect.FullName]bool{}
	var walk func(md protoreflect.MessageDescriptor)
	walk = func(md protoreflect.MessageDescriptor) {
		if seen[md.FullName()] || md.FullName().Parent() != "atsapbx.v1" {
			return
		}
		seen[md.FullName()] = true
		fields := md.Fields()
		for i := range fields.Len() {
			f := fields.Get(i)
			name := string(f.Name())
			for _, b := range banned {
				assert.False(t, name == b || strings.HasPrefix(name, b+"_") || strings.HasSuffix(name, "_"+b) || strings.Contains(name, "_"+b+"_"),
					"%s.%s looks like an engine identifier", md.FullName(), name)
			}
			if f.Message() != nil {
				walk(f.Message())
			}
		}
	}
	walk((&atsapbxv1.GetQueueLiveResponse{}).ProtoReflect().Descriptor())
	assert.True(t, seen["atsapbx.v1.QueueSnapshot"])
	assert.True(t, seen["atsapbx.v1.QueueSnapshotEntry"])
	assert.True(t, seen["atsapbx.v1.QueueSnapshotAgent"])

	agent := (&atsapbxv1.QueueSnapshotAgent{}).ProtoReflect().Descriptor().Fields()
	require.NotNil(t, agent.ByName("principal_id"), "the agent row names the principal so an admin can force it out")
	snap := (&atsapbxv1.QueueSnapshot{}).ProtoReflect().Descriptor().Fields()
	require.NotNil(t, snap.ByName("generated_at"), "the console shows how old the snapshot is")
}
