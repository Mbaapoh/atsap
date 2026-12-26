package rpc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/genproto/atsapbx/v1/atsapbxv1connect"
	identityapp "atsap-api/internal/identity/application"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

func (f *fakeQueues) GetQueueLive(_ context.Context, tenant shareddomain.TenantID, ids []uuid.UUID) ([]domain.QueueSnapshot, error) {
	f.called, f.tenant, f.liveIDs = "GetQueueLive", tenant, ids
	if f.err != nil {
		return nil, f.err
	}
	return f.live, nil
}

// liveClient serves the queue RPCs over HTTP through the generated client,
// with the caller's tenant context attached as the auth interceptor does.
func liveClient(t *testing.T, e *env, q *fakeQueues) atsapbxv1connect.PbxServiceClient {
	t.Helper()
	mux := http.NewServeMux()
	path, served := atsapbxv1connect.NewPbxServiceHandler(e.h.WithQueues(q))
	mux.Handle(path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served.ServeHTTP(w, r.WithContext(identityapp.WithTenantContext(r.Context(),
			&identityports.TenantContext{TenantID: e.tenant, PrincipalID: shareddomain.NewPrincipalID()})))
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return atsapbxv1connect.NewPbxServiceClient(srv.Client(), srv.URL)
}

// Scenario "A supervisor reads a queue's status" (W, task 5.1; flipped
// from the 5.0c UNIMPLEMENTED check): GetQueueLive answers through the
// generated client at its public path with the service's snapshots mapped
// field by field, a repeated id passed once, and nothing on the wire that
// names an engine object (the descriptor walk below pins the schema; this
// pins the values).
func TestGetQueueLive_NoEngineIdentifiers(t *testing.T) {
	e := newEnv(t)
	q := newFakeQueues()
	client := liveClient(t, e, q)
	queueID, entryID, agent := uuid.New(), uuid.New(), shareddomain.NewPrincipalID()
	at := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	q.live = []domain.QueueSnapshot{{
		QueueID: queueID, Name: "Support", GeneratedAt: at, Waiting: 1, LongestWait: 42500 * time.Millisecond,
		AgentsByState: map[domain.AgentState]int{domain.AgentReady: 2, domain.AgentNotReady: 1, domain.AgentWrapUp: 3,
			domain.AgentBusy: 4, domain.AgentReserved: 5, domain.AgentLoggedOut: 6},
		Entries: []domain.QueueSnapshotEntry{{EntryID: entryID, Position: 1, Waited: 42500 * time.Millisecond,
			CallerNumber: "+237670000001", Status: domain.EntryOffered, Priority: 5}},
		Agents: []domain.QueueSnapshotAgent{{PrincipalID: agent, DisplayName: "Ana Ndip", State: domain.AgentNotReady,
			ReasonCode: "LUNCH", ReasonLabel: "Lunch", StateSince: at.Add(-time.Minute), PendingState: domain.AgentLoggedOut, Enabled: true}},
	}}

	resp, err := client.GetQueueLive(context.Background(), connect.NewRequest(&atsapbxv1.GetQueueLiveRequest{
		TenantId: e.tenant.String(), QueueIds: []string{queueID.String(), queueID.String()},
	}))
	require.NoError(t, err)
	assert.Equal(t, "/atsapbx.v1.PbxService/GetQueueLive", atsapbxv1connect.PbxServiceGetQueueLiveProcedure)
	assert.Equal(t, "GetQueueLive", q.called)
	assert.Equal(t, e.tenant, q.tenant)
	assert.Equal(t, []uuid.UUID{queueID}, q.liveIDs, "a repeated id is asked once")

	require.Len(t, resp.Msg.GetSnapshots(), 1)
	s := resp.Msg.GetSnapshots()[0]
	assert.Equal(t, queueID.String(), s.GetQueueId())
	assert.Equal(t, "Support", s.GetName())
	assert.Equal(t, at, s.GetGeneratedAt().AsTime())
	assert.Equal(t, int32(1), s.GetWaiting())
	assert.Equal(t, int64(42500), s.GetLongestWaitMs())
	c := s.GetAgentsByState()
	assert.Equal(t, []int32{6, 2, 5, 4, 3, 1}, []int32{c.GetLoggedOut(), c.GetReady(), c.GetReserved(), c.GetBusy(), c.GetWrapUp(), c.GetNotReady()})
	require.Len(t, s.GetEntries(), 1)
	en := s.GetEntries()[0]
	assert.Equal(t, entryID.String(), en.GetEntryId())
	assert.Equal(t, int32(1), en.GetPosition())
	assert.Equal(t, int64(42500), en.GetWaitedMs())
	assert.Equal(t, "+237670000001", en.GetCallerNumber())
	assert.Equal(t, atsapbxv1.QueueEntryStatus_QUEUE_ENTRY_STATUS_OFFERED, en.GetStatus())
	assert.Equal(t, int32(5), en.GetPriority())
	require.Len(t, s.GetAgents(), 1)
	a := s.GetAgents()[0]
	assert.Equal(t, agent.String(), a.GetPrincipalId())
	assert.Equal(t, "Ana Ndip", a.GetDisplayName())
	assert.Equal(t, atsapbxv1.AgentState_AGENT_STATE_NOT_READY, a.GetState())
	assert.Equal(t, "LUNCH", a.GetReasonCode())
	assert.Equal(t, "Lunch", a.GetReasonLabel())
	assert.Equal(t, at.Add(-time.Minute), a.GetStateSince().AsTime())
	assert.Equal(t, atsapbxv1.AgentState_AGENT_STATE_LOGGED_OUT, a.GetPendingState())
	assert.True(t, a.GetEnabled())

	// Every value on the wire is a pbx id, a name, a number or a count.
	wire, err := protojson.Marshal(resp.Msg)
	require.NoError(t, err)
	for _, banned := range []string{"PJSIP/", "SIP/", "channel", "bridge", "endpoint", "asterisk"} {
		assert.NotContains(t, strings.ToLower(string(wire)), strings.ToLower(banned))
	}

	// Empty ids read every queue; the empty list reaches the service.
	_, err = client.GetQueueLive(context.Background(), connect.NewRequest(&atsapbxv1.GetQueueLiveRequest{TenantId: e.tenant.String()}))
	require.NoError(t, err)
	assert.Empty(t, q.liveIDs)
}

// Scenario "An agent cannot read queue status" (W): the service's
// permission refusal is PERMISSION_DENIED; a missing or foreign queue is
// NOT_FOUND "No such queue" alike; a malformed id or more than 200 ids is
// INVALID_ARGUMENT before the service is asked; without the queue service
// wired the RPC is UNIMPLEMENTED.
func TestGetQueueLive_AgentRoleIsPermissionDenied(t *testing.T) {
	e := newEnv(t)
	q := newFakeQueues()
	client := liveClient(t, e, q)
	ask := func(ids ...string) error {
		_, err := client.GetQueueLive(context.Background(), connect.NewRequest(&atsapbxv1.GetQueueLiveRequest{TenantId: e.tenant.String(), QueueIds: ids}))
		return err
	}

	q.err = identityports.ErrPermissionDenied
	requireCode(t, ask(), connect.CodePermissionDenied, "not permitted")
	q.err = ports.ErrQueueNotFound
	errMissing := ask(uuid.NewString())
	q.err = ports.ErrNotFound
	errForeign := ask(uuid.NewString())
	requireCode(t, errMissing, connect.CodeNotFound, "No such queue")
	assert.Equal(t, errMissing.Error(), errForeign.Error())

	q.err, q.called = nil, ""
	requireCode(t, ask("q-1"), connect.CodeInvalidArgument, "invalid queue_id")
	many := make([]string, 201)
	for i := range many {
		many[i] = uuid.NewString()
	}
	requireCode(t, ask(many...), connect.CodeInvalidArgument, "at most 200 queue_ids")
	assert.Empty(t, q.called, "refused before the service is asked")
	require.NoError(t, ask(many[:200]...))

	_, err := e.h.GetQueueLive(e.ctx, connect.NewRequest(&atsapbxv1.GetQueueLiveRequest{TenantId: e.tenant.String()}))
	assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err), "without the queue service wired")
	_, err = e.h.WithQueues(q).GetQueueLive(context.Background(), connect.NewRequest(&atsapbxv1.GetQueueLiveRequest{}))
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	_, err = e.h.WithQueues(q).GetQueueLive(e.ctx, connect.NewRequest(&atsapbxv1.GetQueueLiveRequest{TenantId: shareddomain.NewTenantID().String()}))
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), "another tenant in the request")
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
