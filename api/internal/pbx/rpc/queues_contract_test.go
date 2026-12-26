package rpc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/genproto/atsapbx/v1/atsapbxv1connect"
)

// TestQueueContract_EveryRPCIsMountedAndUnimplemented is the contract-shape
// wire test of pbx-queues task 2.0c: each queue and member RPC is reachable
// through the generated client at its public procedure path, over HTTP,
// and answers UNIMPLEMENTED (not NOT_FOUND for an unknown route) until task
// 2.5 implements it. Task 2.5 replaces each case with its real behaviour.
func TestQueueContract_EveryRPCIsMountedAndUnimplemented(t *testing.T) {
	e := newEnv(t)
	mux := http.NewServeMux()
	mux.Handle(atsapbxv1connect.NewPbxServiceHandler(e.h))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client := atsapbxv1connect.NewPbxServiceClient(srv.Client(), srv.URL)
	ctx := context.Background()
	tenant := e.tenant.String()
	const queueID = "00000000-0000-4000-8000-000000000b01"
	const principalID = "00000000-0000-4000-8000-0000000000a1"
	settings := &atsapbxv1.QueueSettings{
		Name:                 "Support",
		Strategy:             atsapbxv1.QueueStrategy_QUEUE_STRATEGY_LONGEST_IDLE,
		RingSeconds:          15,
		RetrySeconds:         5,
		AutopauseAfterMissed: 2,
		WrapupSeconds:        15,
		MaxWaitSeconds:       600,
		MaxWaiting:           50,
		JoinWhen:             atsapbxv1.QueueJoinWhen_QUEUE_JOIN_WHEN_STAFFED,
		LeaveWhen:            atsapbxv1.QueueLeaveWhen_QUEUE_LEAVE_WHEN_UNSTAFFED,
		LeaveGraceSeconds:    30,
		OverflowDestination:  &atsapbxv1.FlowDestination{Kind: "hangup"},
		AnnounceMode:         atsapbxv1.QueueAnnounceMode_QUEUE_ANNOUNCE_MODE_BOTH,
		AnnounceFirstSeconds: 15,
		AnnounceEverySeconds: 60,
		SlThresholdSeconds:   20,
		ShortAbandonSeconds:  5,
		Enabled:              true,
	}

	calls := map[string]func() error{
		"CreateQueue": func() error {
			_, err := client.CreateQueue(ctx, connect.NewRequest(&atsapbxv1.CreateQueueRequest{TenantId: tenant, Settings: settings}))
			return err
		},
		"UpdateQueue": func() error {
			_, err := client.UpdateQueue(ctx, connect.NewRequest(&atsapbxv1.UpdateQueueRequest{
				TenantId: tenant, QueueId: queueID, Settings: settings, Etag: "1",
			}))
			return err
		},
		"GetQueue": func() error {
			_, err := client.GetQueue(ctx, connect.NewRequest(&atsapbxv1.GetQueueRequest{TenantId: tenant, QueueId: queueID}))
			return err
		},
		"ListQueues": func() error {
			_, err := client.ListQueues(ctx, connect.NewRequest(&atsapbxv1.ListQueuesRequest{TenantId: tenant}))
			return err
		},
		"DeleteQueue": func() error {
			_, err := client.DeleteQueue(ctx, connect.NewRequest(&atsapbxv1.DeleteQueueRequest{TenantId: tenant, QueueId: queueID}))
			return err
		},
		"AddQueueMember": func() error {
			_, err := client.AddQueueMember(ctx, connect.NewRequest(&atsapbxv1.AddQueueMemberRequest{
				TenantId: tenant, QueueId: queueID, PrincipalId: principalID, Position: 1, Penalty: 0, Enabled: true,
			}))
			return err
		},
		"UpdateQueueMember": func() error {
			_, err := client.UpdateQueueMember(ctx, connect.NewRequest(&atsapbxv1.UpdateQueueMemberRequest{
				TenantId: tenant, QueueId: queueID, PrincipalId: principalID, Position: 2, Penalty: 1,
			}))
			return err
		},
		"RemoveQueueMember": func() error {
			_, err := client.RemoveQueueMember(ctx, connect.NewRequest(&atsapbxv1.RemoveQueueMemberRequest{
				TenantId: tenant, QueueId: queueID, PrincipalId: principalID,
			}))
			return err
		},
	}

	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			err := call()
			require.Error(t, err)
			assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err),
				"%s must be mounted and answer UNIMPLEMENTED until task 2.5", name)
		})
	}
	assert.Len(t, calls, 8, "the 2.0c contract has eight queue and member RPCs")
}

// TestGetMyAgentResponse_CarriesMemberQueues pins the additive field 2 the
// 1.2c review reserved: the agent's member queues with waiting counts.
func TestGetMyAgentResponse_CarriesMemberQueues(t *testing.T) {
	resp := &atsapbxv1.GetMyAgentResponse{Queues: []*atsapbxv1.AgentQueue{{QueueId: "q", Name: "Support", Waiting: 3, Enabled: true}}}
	fd := resp.ProtoReflect().Descriptor().Fields().ByName("queues")
	require.NotNil(t, fd)
	assert.EqualValues(t, 2, fd.Number())
	assert.Equal(t, int32(3), resp.GetQueues()[0].GetWaiting())
}
