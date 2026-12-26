package rpc

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
)

// The queue and member RPCs (pbx-queues task 2.0c) are the frozen contract
// the console builds the Queues screen against while the backend is
// written. Each answers UNIMPLEMENTED until task 2.5 implements it over the
// queue service; the wire test in queues_contract_test.go flips with them.
var errQueuesNotYet = errors.New("not implemented yet")

func queuesNotYet() error {
	return connect.NewError(connect.CodeUnimplemented, errQueuesNotYet)
}

func (h *PbxHandler) CreateQueue(context.Context, *connect.Request[atsapbxv1.CreateQueueRequest]) (*connect.Response[atsapbxv1.CreateQueueResponse], error) {
	return nil, queuesNotYet()
}

func (h *PbxHandler) UpdateQueue(context.Context, *connect.Request[atsapbxv1.UpdateQueueRequest]) (*connect.Response[atsapbxv1.UpdateQueueResponse], error) {
	return nil, queuesNotYet()
}

func (h *PbxHandler) GetQueue(context.Context, *connect.Request[atsapbxv1.GetQueueRequest]) (*connect.Response[atsapbxv1.GetQueueResponse], error) {
	return nil, queuesNotYet()
}

func (h *PbxHandler) ListQueues(context.Context, *connect.Request[atsapbxv1.ListQueuesRequest]) (*connect.Response[atsapbxv1.ListQueuesResponse], error) {
	return nil, queuesNotYet()
}

func (h *PbxHandler) DeleteQueue(context.Context, *connect.Request[atsapbxv1.DeleteQueueRequest]) (*connect.Response[atsapbxv1.DeleteQueueResponse], error) {
	return nil, queuesNotYet()
}

func (h *PbxHandler) AddQueueMember(context.Context, *connect.Request[atsapbxv1.AddQueueMemberRequest]) (*connect.Response[atsapbxv1.AddQueueMemberResponse], error) {
	return nil, queuesNotYet()
}

func (h *PbxHandler) UpdateQueueMember(context.Context, *connect.Request[atsapbxv1.UpdateQueueMemberRequest]) (*connect.Response[atsapbxv1.UpdateQueueMemberResponse], error) {
	return nil, queuesNotYet()
}

func (h *PbxHandler) RemoveQueueMember(context.Context, *connect.Request[atsapbxv1.RemoveQueueMemberRequest]) (*connect.Response[atsapbxv1.RemoveQueueMemberResponse], error) {
	return nil, queuesNotYet()
}
