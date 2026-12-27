package rpc

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
)

// GetQueueLive serves the frozen 5.0c contract (pbx-queues task 5.1,
// design D8): a point-in-time snapshot per asked queue. Ids are checked
// and de-duplicated here, before the service is asked; nothing in the
// answer names an engine object.
func (h *PbxHandler) GetQueueLive(ctx context.Context, req *connect.Request[atsapbxv1.GetQueueLiveRequest]) (*connect.Response[atsapbxv1.GetQueueLiveResponse], error) {
	tenantID, err := h.queueTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	raw := req.Msg.GetQueueIds()
	if len(raw) > ports.MaxQueueLiveIDs {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("at most 200 queue_ids"))
	}
	ids := make([]uuid.UUID, 0, len(raw))
	seen := make(map[uuid.UUID]bool, len(raw))
	for _, r := range raw {
		id, err := parseQueueID(r)
		if err != nil {
			return nil, err
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	snaps, err := h.queues.GetQueueLive(ctx, tenantID, ids)
	if err != nil {
		return nil, mapQueueErr(err, msgNoSuchQueue)
	}
	out := make([]*atsapbxv1.QueueSnapshot, 0, len(snaps))
	for _, s := range snaps {
		out = append(out, toProtoQueueSnapshot(s))
	}
	return connect.NewResponse(&atsapbxv1.GetQueueLiveResponse{Snapshots: out}), nil
}

func toProtoQueueSnapshot(s domain.QueueSnapshot) *atsapbxv1.QueueSnapshot {
	c := s.AgentsByState
	out := &atsapbxv1.QueueSnapshot{
		QueueId:       s.QueueID.String(),
		Name:          s.Name,
		GeneratedAt:   timestamppb.New(s.GeneratedAt),
		Waiting:       i32(s.Waiting),
		LongestWaitMs: s.LongestWait.Milliseconds(),
		AgentsByState: &atsapbxv1.QueueAgentCounts{
			LoggedOut: i32(c[domain.AgentLoggedOut]),
			Ready:     i32(c[domain.AgentReady]),
			Reserved:  i32(c[domain.AgentReserved]),
			Busy:      i32(c[domain.AgentBusy]),
			WrapUp:    i32(c[domain.AgentWrapUp]),
			NotReady:  i32(c[domain.AgentNotReady]),
		},
		Entries: make([]*atsapbxv1.QueueSnapshotEntry, 0, len(s.Entries)),
		Agents:  make([]*atsapbxv1.QueueSnapshotAgent, 0, len(s.Agents)),
	}
	for _, e := range s.Entries {
		out.Entries = append(out.Entries, &atsapbxv1.QueueSnapshotEntry{
			EntryId:      e.EntryID.String(),
			Position:     i32(e.Position),
			WaitedMs:     e.Waited.Milliseconds(),
			CallerNumber: e.CallerNumber,
			Status:       entryStatusToProto(e.Status),
			Priority:     i32(e.Priority),
		})
	}
	for _, a := range s.Agents {
		row := &atsapbxv1.QueueSnapshotAgent{
			PrincipalId:  a.PrincipalID.String(),
			DisplayName:  a.DisplayName,
			State:        agentStateToProto(a.State),
			ReasonCode:   a.ReasonCode,
			ReasonLabel:  a.ReasonLabel,
			PendingState: agentStateToProto(a.PendingState),
			Enabled:      a.Enabled,
		}
		if !a.StateSince.IsZero() {
			row.StateSince = timestamppb.New(a.StateSince)
		}
		out.Agents = append(out.Agents, row)
	}
	return out
}

func entryStatusToProto(s domain.EntryStatus) atsapbxv1.QueueEntryStatus {
	switch s {
	case domain.EntryWaiting:
		return atsapbxv1.QueueEntryStatus_QUEUE_ENTRY_STATUS_WAITING
	case domain.EntryOffered:
		return atsapbxv1.QueueEntryStatus_QUEUE_ENTRY_STATUS_OFFERED
	default:
		return atsapbxv1.QueueEntryStatus_QUEUE_ENTRY_STATUS_UNSPECIFIED
	}
}
