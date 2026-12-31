package rpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// The queue and member RPCs (pbx-queues design D3, D9) implement the
// frozen 2.0c contract over ports.QueueService. Refusals carry the
// console's fixed texts; nothing in a response or an error names an
// engine object or another tenant's data.

const (
	msgNoSuchQueue       = "No such queue"
	msgNoSuchMember      = "No such member"
	msgNoSuchUser        = "No such user"
	msgQueuesUnavailable = "Queues can't be changed right now; calls are not affected"
)

// WithQueues returns a copy of the handler serving the queue RPCs over q.
// Without it they answer UNIMPLEMENTED.
func (h *PbxHandler) WithQueues(q ports.QueueService) *PbxHandler {
	clone := *h
	clone.queues = q
	return &clone
}

func (h *PbxHandler) queueTenant(ctx context.Context, requested string) (shareddomain.TenantID, error) {
	if h.queues == nil {
		return shareddomain.TenantID{}, connect.NewError(connect.CodeUnimplemented, errors.New("queues are not configured"))
	}
	return h.tenantOf(ctx, requested)
}

func parseQueueID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.UUID{}, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid queue_id"))
	}
	return id, nil
}

func parsePrincipalID(raw string) (shareddomain.PrincipalID, error) {
	id, err := shareddomain.ParsePrincipalID(raw)
	if err != nil {
		return shareddomain.PrincipalID{}, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid principal_id"))
	}
	return id, nil
}

func (h *PbxHandler) CreateQueue(ctx context.Context, req *connect.Request[atsapbxv1.CreateQueueRequest]) (*connect.Response[atsapbxv1.CreateQueueResponse], error) {
	tenantID, err := h.queueTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	q, err := h.queues.CreateQueue(ctx, ports.CreateQueueCommand{TenantID: tenantID, Config: queueConfigFromProto(req.Msg.GetSettings())})
	if err != nil {
		return nil, mapQueueErr(err, msgNoSuchQueue)
	}
	return connect.NewResponse(&atsapbxv1.CreateQueueResponse{Queue: toProtoQueue(q)}), nil
}

func (h *PbxHandler) UpdateQueue(ctx context.Context, req *connect.Request[atsapbxv1.UpdateQueueRequest]) (*connect.Response[atsapbxv1.UpdateQueueResponse], error) {
	tenantID, err := h.queueTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	id, err := parseQueueID(req.Msg.GetQueueId())
	if err != nil {
		return nil, err
	}
	if req.Msg.GetEtag() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("etag is required"))
	}
	q, err := h.queues.UpdateQueue(ctx, ports.UpdateQueueCommand{
		TenantID: tenantID, QueueID: id, Config: queueConfigFromProto(req.Msg.GetSettings()), ETag: req.Msg.GetEtag(),
	})
	if err != nil {
		return nil, mapQueueErr(err, msgNoSuchQueue)
	}
	return connect.NewResponse(&atsapbxv1.UpdateQueueResponse{Queue: toProtoQueue(q)}), nil
}

func (h *PbxHandler) GetQueue(ctx context.Context, req *connect.Request[atsapbxv1.GetQueueRequest]) (*connect.Response[atsapbxv1.GetQueueResponse], error) {
	tenantID, err := h.queueTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	id, err := parseQueueID(req.Msg.GetQueueId())
	if err != nil {
		return nil, err
	}
	q, members, err := h.queues.GetQueue(ctx, tenantID, id)
	if err != nil {
		return nil, mapQueueErr(err, msgNoSuchQueue)
	}
	out := make([]*atsapbxv1.QueueMember, 0, len(members))
	for _, m := range members {
		out = append(out, toProtoQueueMember(m))
	}
	return connect.NewResponse(&atsapbxv1.GetQueueResponse{Queue: toProtoQueue(q), Members: out}), nil
}

func (h *PbxHandler) ListQueues(ctx context.Context, req *connect.Request[atsapbxv1.ListQueuesRequest]) (*connect.Response[atsapbxv1.ListQueuesResponse], error) {
	tenantID, err := h.queueTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	queues, err := h.queues.ListQueues(ctx, tenantID)
	if err != nil {
		return nil, mapQueueErr(err, msgNoSuchQueue)
	}
	out := make([]*atsapbxv1.Queue, 0, len(queues))
	for _, q := range queues {
		out = append(out, toProtoQueue(q))
	}
	return connect.NewResponse(&atsapbxv1.ListQueuesResponse{Queues: out}), nil
}

func (h *PbxHandler) DeleteQueue(ctx context.Context, req *connect.Request[atsapbxv1.DeleteQueueRequest]) (*connect.Response[atsapbxv1.DeleteQueueResponse], error) {
	tenantID, err := h.queueTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	id, err := parseQueueID(req.Msg.GetQueueId())
	if err != nil {
		return nil, err
	}
	if err := h.queues.DeleteQueue(ctx, tenantID, id); err != nil {
		return nil, mapQueueErr(err, msgNoSuchQueue)
	}
	return connect.NewResponse(&atsapbxv1.DeleteQueueResponse{}), nil
}

// memberCommand reads the queue and principal ids of a member request.
func (h *PbxHandler) memberCommand(ctx context.Context, tenant, queue, principal string) (ports.QueueMemberCommand, error) {
	tenantID, err := h.queueTenant(ctx, tenant)
	if err != nil {
		return ports.QueueMemberCommand{}, err
	}
	queueID, err := parseQueueID(queue)
	if err != nil {
		return ports.QueueMemberCommand{}, err
	}
	p, err := parsePrincipalID(principal)
	if err != nil {
		return ports.QueueMemberCommand{}, err
	}
	return ports.QueueMemberCommand{TenantID: tenantID, QueueID: queueID, PrincipalID: p}, nil
}

func (h *PbxHandler) AddQueueMember(ctx context.Context, req *connect.Request[atsapbxv1.AddQueueMemberRequest]) (*connect.Response[atsapbxv1.AddQueueMemberResponse], error) {
	cmd, err := h.memberCommand(ctx, req.Msg.GetTenantId(), req.Msg.GetQueueId(), req.Msg.GetPrincipalId())
	if err != nil {
		return nil, err
	}
	cmd.Position, cmd.Penalty, cmd.Enabled = int(req.Msg.GetPosition()), int(req.Msg.GetPenalty()), req.Msg.GetEnabled()
	m, err := h.queues.AddQueueMember(ctx, cmd)
	if err != nil {
		return nil, mapQueueErr(err, msgNoSuchQueue)
	}
	return connect.NewResponse(&atsapbxv1.AddQueueMemberResponse{Member: toProtoQueueMember(m)}), nil
}

func (h *PbxHandler) UpdateQueueMember(ctx context.Context, req *connect.Request[atsapbxv1.UpdateQueueMemberRequest]) (*connect.Response[atsapbxv1.UpdateQueueMemberResponse], error) {
	cmd, err := h.memberCommand(ctx, req.Msg.GetTenantId(), req.Msg.GetQueueId(), req.Msg.GetPrincipalId())
	if err != nil {
		return nil, err
	}
	cmd.Position, cmd.Penalty, cmd.Enabled = int(req.Msg.GetPosition()), int(req.Msg.GetPenalty()), req.Msg.GetEnabled()
	m, err := h.queues.UpdateQueueMember(ctx, cmd)
	if err != nil {
		return nil, mapQueueErr(err, msgNoSuchMember)
	}
	return connect.NewResponse(&atsapbxv1.UpdateQueueMemberResponse{Member: toProtoQueueMember(m)}), nil
}

func (h *PbxHandler) RemoveQueueMember(ctx context.Context, req *connect.Request[atsapbxv1.RemoveQueueMemberRequest]) (*connect.Response[atsapbxv1.RemoveQueueMemberResponse], error) {
	cmd, err := h.memberCommand(ctx, req.Msg.GetTenantId(), req.Msg.GetQueueId(), req.Msg.GetPrincipalId())
	if err != nil {
		return nil, err
	}
	if err := h.queues.RemoveQueueMember(ctx, cmd.TenantID, cmd.QueueID, cmd.PrincipalID); err != nil {
		return nil, mapQueueErr(err, msgNoSuchMember)
	}
	return connect.NewResponse(&atsapbxv1.RemoveQueueMemberResponse{}), nil
}

// mapQueueErr translates a queue refusal to its Connect code and console
// text; notFound is the RPC's text for a generic not-found. A
// connectivity failure is UNAVAILABLE; anything unrecognised is INTERNAL
// with a fixed text, the cause logged and never passed on.
func mapQueueErr(err error, notFound string) error {
	var (
		field  *domain.QueueFieldError
		input  *ports.InputError
		dest   *ports.QueueDestinationError
		taken  *ports.QueueTakenError
		member *ports.QueueMemberError
		pos    *ports.QueuePositionTakenError
		inUse  *ports.QueueInUseError
	)
	refuse := func(code connect.Code, msg string) error { return connect.NewError(code, errors.New(msg)) }
	switch {
	case errors.Is(err, identityports.ErrPermissionDenied):
		return refuse(connect.CodePermissionDenied, "not permitted")
	case errors.Is(err, ports.ErrQueueUserNotFound):
		return refuse(connect.CodeNotFound, msgNoSuchUser)
	case errors.Is(err, ports.ErrQueueMemberNotFound):
		return refuse(connect.CodeNotFound, msgNoSuchMember)
	case errors.Is(err, ports.ErrQueueNotFound):
		return refuse(connect.CodeNotFound, msgNoSuchQueue)
	case errors.Is(err, ports.ErrNotFound):
		return refuse(connect.CodeNotFound, notFound)
	case errors.As(err, &field):
		return refuse(connect.CodeInvalidArgument, field.Message)
	case errors.Is(err, domain.ErrQueueOverflowRequired):
		return refuse(connect.CodeInvalidArgument, domain.ErrQueueOverflowRequired.Error())
	case errors.As(err, &input):
		return refuse(connect.CodeInvalidArgument, input.Message)
	case errors.Is(err, ports.ErrInvalidInput):
		return refuse(connect.CodeInvalidArgument, "invalid request")
	case errors.Is(err, domain.ErrQueueSelfOverflow), errors.Is(err, domain.ErrQueueOverflowCycle):
		return refuse(connect.CodeFailedPrecondition, overflowText(err))
	case errors.As(err, &dest):
		return refuse(connect.CodeFailedPrecondition, dest.Slot+": "+destinationCauseText(dest.Err))
	case errors.Is(err, ports.ErrQueueStale):
		return refuse(connect.CodeAborted, ports.ErrQueueStale.Error())
	case errors.As(err, &taken):
		if errors.Is(taken.Err, ports.ErrQueueNumberTaken) {
			return refuse(connect.CodeAlreadyExists, fmt.Sprintf("Number %s is used by another queue", taken.Value))
		}
		return refuse(connect.CodeAlreadyExists, fmt.Sprintf("A queue called %s exists", taken.Value))
	case errors.Is(err, ports.ErrQueueLimit):
		return refuse(connect.CodeResourceExhausted, ports.ErrQueueLimit.Error())
	case errors.Is(err, ports.ErrQueueMemberLimit):
		return refuse(connect.CodeResourceExhausted, ports.ErrQueueMemberLimit.Error())
	case errors.As(err, &member):
		if errors.Is(member.Err, ports.ErrQueueMemberExists) {
			return refuse(connect.CodeAlreadyExists, member.Name+" is already in this queue")
		}
		return refuse(connect.CodeFailedPrecondition, member.Name+" has no extension")
	case errors.As(err, &pos):
		return refuse(connect.CodeAlreadyExists, fmt.Sprintf("Position %d is taken", pos.Position))
	case errors.As(err, &inUse):
		return queueInUse(inUse)
	case unreachable(err):
		return refuse(connect.CodeUnavailable, msgQueuesUnavailable)
	default:
		// Deliberately does not wrap err: its text can name a table or
		// a constraint (PRD principle 4).
		slog.Error("queue request failed", "error", err)
		return connect.NewError(connect.CodeInternal, errors.New("queue operation failed"))
	}
}

func overflowText(err error) string {
	if errors.Is(err, domain.ErrQueueSelfOverflow) {
		return domain.ErrQueueSelfOverflow.Error()
	}
	return domain.ErrQueueOverflowCycle.Error()
}

// destinationCauseText words a destination refusal for the console. It
// names no object: the reference is the caller's own input.
func destinationCauseText(cause error) string {
	switch {
	case errors.Is(cause, domain.ErrGraphQueueDisabled):
		return "the queue is disabled"
	case errors.Is(cause, domain.ErrGraphQueueNotFound):
		return "no such queue"
	case errors.Is(cause, domain.ErrGraphMailboxDisabled):
		return "the mailbox is disabled"
	case errors.Is(cause, domain.ErrGraphMailboxNotFound):
		return "no such mailbox"
	case errors.Is(cause, domain.ErrGraphExtensionNotFound):
		return "no such extension"
	case errors.Is(cause, domain.ErrGraphFlowNotFound):
		return "no such flow"
	case errors.Is(cause, domain.ErrGraphExternalRefused):
		return "the outbound policy refuses this number"
	default:
		return "not available"
	}
}

// queueInUse refuses a delete with the 2.0c QueueInUse detail. The message
// is fixed and names nothing: flows first, then waiting callers, then
// other queues; the detail carries all three.
func queueInUse(e *ports.QueueInUseError) error {
	msg := "Other queues send callers here"
	switch {
	case len(e.Flows) > 0:
		msg = "queue is entered by an active IVR flow"
	case e.Waiting == 1:
		msg = "1 caller is waiting"
	case e.Waiting > 1:
		msg = fmt.Sprintf("%d callers are waiting", e.Waiting)
	}
	waiting := int32(min(max(e.Waiting, 0), 1<<20))
	return inUseRefusal(msg, &atsapbxv1.QueueInUse{FlowNames: e.Flows, WaitingCallers: waiting, QueueNames: e.Queues})
}

func strategyFromProto(s atsapbxv1.QueueStrategy) domain.QueueStrategy {
	switch s {
	case atsapbxv1.QueueStrategy_QUEUE_STRATEGY_RING_ALL:
		return domain.StrategyRingAll
	case atsapbxv1.QueueStrategy_QUEUE_STRATEGY_LONGEST_IDLE:
		return domain.StrategyLongestIdle
	case atsapbxv1.QueueStrategy_QUEUE_STRATEGY_ROUND_ROBIN:
		return domain.StrategyRoundRobin
	case atsapbxv1.QueueStrategy_QUEUE_STRATEGY_FEWEST_CALLS:
		return domain.StrategyFewestCalls
	case atsapbxv1.QueueStrategy_QUEUE_STRATEGY_LINEAR:
		return domain.StrategyLinear
	case atsapbxv1.QueueStrategy_QUEUE_STRATEGY_RANDOM:
		return domain.StrategyRandom
	default:
		return "" // refused by the domain, never read as a default
	}
}

func strategyToProto(s domain.QueueStrategy) atsapbxv1.QueueStrategy {
	for p := range atsapbxv1.QueueStrategy_name {
		if strategyFromProto(atsapbxv1.QueueStrategy(p)) == s && s != "" {
			return atsapbxv1.QueueStrategy(p)
		}
	}
	return atsapbxv1.QueueStrategy_QUEUE_STRATEGY_UNSPECIFIED
}

func joinWhenFromProto(j atsapbxv1.QueueJoinWhen) domain.QueueJoinWhen {
	switch j {
	case atsapbxv1.QueueJoinWhen_QUEUE_JOIN_WHEN_ALWAYS:
		return domain.JoinAlways
	case atsapbxv1.QueueJoinWhen_QUEUE_JOIN_WHEN_STAFFED:
		return domain.JoinStaffed
	case atsapbxv1.QueueJoinWhen_QUEUE_JOIN_WHEN_READY:
		return domain.JoinReady
	default:
		return ""
	}
}

func joinWhenToProto(j domain.QueueJoinWhen) atsapbxv1.QueueJoinWhen {
	for p := range atsapbxv1.QueueJoinWhen_name {
		if joinWhenFromProto(atsapbxv1.QueueJoinWhen(p)) == j && j != "" {
			return atsapbxv1.QueueJoinWhen(p)
		}
	}
	return atsapbxv1.QueueJoinWhen_QUEUE_JOIN_WHEN_UNSPECIFIED
}

func leaveWhenFromProto(l atsapbxv1.QueueLeaveWhen) domain.QueueLeaveWhen {
	switch l {
	case atsapbxv1.QueueLeaveWhen_QUEUE_LEAVE_WHEN_NEVER:
		return domain.LeaveNever
	case atsapbxv1.QueueLeaveWhen_QUEUE_LEAVE_WHEN_UNSTAFFED:
		return domain.LeaveUnstaffed
	default:
		return ""
	}
}

func leaveWhenToProto(l domain.QueueLeaveWhen) atsapbxv1.QueueLeaveWhen {
	for p := range atsapbxv1.QueueLeaveWhen_name {
		if leaveWhenFromProto(atsapbxv1.QueueLeaveWhen(p)) == l && l != "" {
			return atsapbxv1.QueueLeaveWhen(p)
		}
	}
	return atsapbxv1.QueueLeaveWhen_QUEUE_LEAVE_WHEN_UNSPECIFIED
}

func announceFromProto(m atsapbxv1.QueueAnnounceMode) domain.QueueAnnounceMode {
	switch m {
	case atsapbxv1.QueueAnnounceMode_QUEUE_ANNOUNCE_MODE_NONE:
		return domain.AnnounceNone
	case atsapbxv1.QueueAnnounceMode_QUEUE_ANNOUNCE_MODE_POSITION:
		return domain.AnnouncePosition
	case atsapbxv1.QueueAnnounceMode_QUEUE_ANNOUNCE_MODE_EWT:
		return domain.AnnounceEWT
	case atsapbxv1.QueueAnnounceMode_QUEUE_ANNOUNCE_MODE_BOTH:
		return domain.AnnounceBoth
	default:
		return ""
	}
}

func announceToProto(m domain.QueueAnnounceMode) atsapbxv1.QueueAnnounceMode {
	for p := range atsapbxv1.QueueAnnounceMode_name {
		if announceFromProto(atsapbxv1.QueueAnnounceMode(p)) == m && m != "" {
			return atsapbxv1.QueueAnnounceMode(p)
		}
	}
	return atsapbxv1.QueueAnnounceMode_QUEUE_ANNOUNCE_MODE_UNSPECIFIED
}

func destinationFromProto(d *atsapbxv1.FlowDestination) *domain.FlowDestination {
	if d == nil {
		return nil
	}
	return &domain.FlowDestination{Kind: domain.FlowDestinationKind(d.GetKind()), Ref: d.GetRef()}
}

func destinationToProto(d *domain.FlowDestination) *atsapbxv1.FlowDestination {
	if d == nil {
		return nil
	}
	return &atsapbxv1.FlowDestination{Kind: string(d.Kind), Ref: d.Ref}
}

// queueConfigFromProto maps wire settings onto the domain. Nil settings
// map to an empty config the domain refuses; an UNSPECIFIED enum maps to
// an empty name the domain refuses, naming the field.
func queueConfigFromProto(s *atsapbxv1.QueueSettings) domain.QueueConfig {
	return domain.QueueConfig{
		Name:                 s.GetName(),
		Number:               s.GetNumber(),
		Strategy:             strategyFromProto(s.GetStrategy()),
		Weight:               int(s.GetWeight()),
		RingSeconds:          int(s.GetRingSeconds()),
		RetrySeconds:         int(s.GetRetrySeconds()),
		RingInUse:            s.GetRingInUse(),
		AutopauseAfterMissed: int(s.GetAutopauseAfterMissed()),
		WrapUpSeconds:        int(s.GetWrapupSeconds()),
		MaxWaitSeconds:       int(s.GetMaxWaitSeconds()),
		MaxWaiting:           int(s.GetMaxWaiting()),
		JoinWhen:             joinWhenFromProto(s.GetJoinWhen()),
		LeaveWhen:            leaveWhenFromProto(s.GetLeaveWhen()),
		LeaveGraceSeconds:    int(s.GetLeaveGraceSeconds()),
		Overflow:             destinationFromProto(s.GetOverflowDestination()),
		NoAgents:             destinationFromProto(s.GetNoAgentsDestination()),
		Full:                 destinationFromProto(s.GetFullDestination()),
		JoinPrompt:           s.GetJoinPrompt(),
		AnnounceMode:         announceFromProto(s.GetAnnounceMode()),
		AnnounceFirstSeconds: int(s.GetAnnounceFirstSeconds()),
		AnnounceEverySeconds: int(s.GetAnnounceEverySeconds()),
		PeriodicPrompt:       s.GetPeriodicPrompt(),
		PeriodicEverySeconds: int(s.GetPeriodicEverySeconds()),
		AgentAnnouncePrompt:  s.GetAgentAnnouncePrompt(),
		SLThresholdSeconds:   int(s.GetSlThresholdSeconds()),
		ShortAbandonSeconds:  int(s.GetShortAbandonSeconds()),
		Enabled:              s.GetEnabled(),
	}
}

// i32 narrows a validated setting (every range fits in int32).
func i32(v int) int32 {
	return int32(min(max(v, -1<<31), 1<<31-1))
}

func queueSettingsToProto(c domain.QueueConfig) *atsapbxv1.QueueSettings {
	return &atsapbxv1.QueueSettings{
		Name:                 c.Name,
		Number:               c.Number,
		Strategy:             strategyToProto(c.Strategy),
		Weight:               i32(c.Weight),
		RingSeconds:          i32(c.RingSeconds),
		RetrySeconds:         i32(c.RetrySeconds),
		RingInUse:            c.RingInUse,
		AutopauseAfterMissed: i32(c.AutopauseAfterMissed),
		WrapupSeconds:        i32(c.WrapUpSeconds),
		MaxWaitSeconds:       i32(c.MaxWaitSeconds),
		MaxWaiting:           i32(c.MaxWaiting),
		JoinWhen:             joinWhenToProto(c.JoinWhen),
		LeaveWhen:            leaveWhenToProto(c.LeaveWhen),
		LeaveGraceSeconds:    i32(c.LeaveGraceSeconds),
		OverflowDestination:  destinationToProto(c.Overflow),
		NoAgentsDestination:  destinationToProto(c.NoAgents),
		FullDestination:      destinationToProto(c.Full),
		JoinPrompt:           c.JoinPrompt,
		AnnounceMode:         announceToProto(c.AnnounceMode),
		AnnounceFirstSeconds: i32(c.AnnounceFirstSeconds),
		AnnounceEverySeconds: i32(c.AnnounceEverySeconds),
		PeriodicPrompt:       c.PeriodicPrompt,
		PeriodicEverySeconds: i32(c.PeriodicEverySeconds),
		AgentAnnouncePrompt:  c.AgentAnnouncePrompt,
		SlThresholdSeconds:   i32(c.SLThresholdSeconds),
		ShortAbandonSeconds:  i32(c.ShortAbandonSeconds),
		Enabled:              c.Enabled,
	}
}

func toProtoQueue(q ports.QueueView) *atsapbxv1.Queue {
	return &atsapbxv1.Queue{
		QueueId:     q.ID.String(),
		Settings:    queueSettingsToProto(q.Config),
		MemberCount: i32(q.MemberCount),
		Etag:        q.ETag,
	}
}

func toProtoQueueMember(m ports.QueueMemberView) *atsapbxv1.QueueMember {
	return &atsapbxv1.QueueMember{
		PrincipalId: m.PrincipalID.String(),
		DisplayName: m.DisplayName,
		Position:    i32(m.Position),
		Penalty:     i32(m.Penalty),
		Enabled:     m.Enabled,
	}
}
