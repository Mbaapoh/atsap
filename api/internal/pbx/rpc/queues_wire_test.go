package rpc_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	"atsap-api/internal/pbx/rpc"
	shareddomain "atsap-api/internal/shared/domain"
)

// fakeQueues is the QueueService behind the queue RPCs. It applies the
// domain's QueueConfig and member rules as the application does, returns
// err when set, and records what it was asked.
type fakeQueues struct {
	err     error
	members []ports.QueueMemberView

	called  string
	tenant  shareddomain.TenantID
	queueID uuid.UUID
	config  domain.QueueConfig
	etag    string
	member  ports.QueueMemberCommand
	// live is what GetQueueLive answers; liveIDs records the ids asked.
	live    []domain.QueueSnapshot
	liveIDs []uuid.UUID
}

func newFakeQueues() *fakeQueues { return &fakeQueues{} }

func (f *fakeQueues) view(id uuid.UUID, cfg domain.QueueConfig) ports.QueueView {
	return ports.QueueView{ID: id, Config: cfg, MemberCount: len(f.members), ETag: "7"}
}

func (f *fakeQueues) CreateQueue(_ context.Context, cmd ports.CreateQueueCommand) (ports.QueueView, error) {
	f.called, f.tenant, f.config = "CreateQueue", cmd.TenantID, cmd.Config
	if err := cmd.Config.Validate(); err != nil {
		return ports.QueueView{}, fmt.Errorf("%w: %w", ports.ErrInvalidInput, err)
	}
	if f.err != nil {
		return ports.QueueView{}, f.err
	}
	return f.view(uuid.New(), cmd.Config), nil
}

func (f *fakeQueues) UpdateQueue(_ context.Context, cmd ports.UpdateQueueCommand) (ports.QueueView, error) {
	f.called, f.tenant, f.queueID, f.config, f.etag = "UpdateQueue", cmd.TenantID, cmd.QueueID, cmd.Config, cmd.ETag
	if err := cmd.Config.Validate(); err != nil {
		return ports.QueueView{}, fmt.Errorf("%w: %w", ports.ErrInvalidInput, err)
	}
	if f.err != nil {
		return ports.QueueView{}, f.err
	}
	return f.view(cmd.QueueID, cmd.Config), nil
}

func (f *fakeQueues) GetQueue(_ context.Context, tenant shareddomain.TenantID, id uuid.UUID) (ports.QueueView, []ports.QueueMemberView, error) {
	f.called, f.tenant, f.queueID = "GetQueue", tenant, id
	if f.err != nil {
		return ports.QueueView{}, nil, f.err
	}
	cfg := domain.DefaultQueueConfig()
	cfg.Name, cfg.Overflow = "Support", &domain.FlowDestination{Kind: domain.FlowDestHangup}
	return f.view(id, cfg), f.members, nil
}

func (f *fakeQueues) ListQueues(_ context.Context, tenant shareddomain.TenantID) ([]ports.QueueView, error) {
	f.called, f.tenant = "ListQueues", tenant
	if f.err != nil {
		return nil, f.err
	}
	cfg := domain.DefaultQueueConfig()
	cfg.Name, cfg.Overflow = "Support", &domain.FlowDestination{Kind: domain.FlowDestHangup}
	return []ports.QueueView{f.view(uuid.New(), cfg)}, nil
}

func (f *fakeQueues) DeleteQueue(_ context.Context, tenant shareddomain.TenantID, id uuid.UUID) error {
	f.called, f.tenant, f.queueID = "DeleteQueue", tenant, id
	return f.err
}

func (f *fakeQueues) AddQueueMember(_ context.Context, cmd ports.QueueMemberCommand) (ports.QueueMemberView, error) {
	f.called, f.tenant, f.member = "AddQueueMember", cmd.TenantID, cmd
	return f.memberView(cmd)
}

func (f *fakeQueues) UpdateQueueMember(_ context.Context, cmd ports.QueueMemberCommand) (ports.QueueMemberView, error) {
	f.called, f.tenant, f.member = "UpdateQueueMember", cmd.TenantID, cmd
	return f.memberView(cmd)
}

func (f *fakeQueues) memberView(cmd ports.QueueMemberCommand) (ports.QueueMemberView, error) {
	if err := domain.ValidateQueueMember(cmd.Position, cmd.Penalty); err != nil {
		return ports.QueueMemberView{}, fmt.Errorf("%w: %w", ports.ErrInvalidInput, err)
	}
	if f.err != nil {
		return ports.QueueMemberView{}, f.err
	}
	return ports.QueueMemberView{DisplayName: "Ana Ndip", QueueMemberRecord: ports.QueueMemberRecord{
		PrincipalID: cmd.PrincipalID, Position: cmd.Position, Penalty: cmd.Penalty, Enabled: cmd.Enabled}}, nil
}

func (f *fakeQueues) RemoveQueueMember(_ context.Context, tenant shareddomain.TenantID, id uuid.UUID, p shareddomain.PrincipalID) error {
	f.called, f.tenant, f.queueID, f.member.PrincipalID = "RemoveQueueMember", tenant, id, p
	return f.err
}

type queueEnv struct {
	*env
	q *fakeQueues
	h *rpc.PbxHandler
}

func newQueueEnv(t *testing.T) queueEnv {
	t.Helper()
	e := newEnv(t)
	q := newFakeQueues()
	return queueEnv{env: e, q: q, h: e.h.WithQueues(q)}
}

func wireSettings() *atsapbxv1.QueueSettings {
	return &atsapbxv1.QueueSettings{
		Name:                 "Support",
		Number:               "600",
		Strategy:             atsapbxv1.QueueStrategy_QUEUE_STRATEGY_ROUND_ROBIN,
		Weight:               2,
		RingSeconds:          15,
		RetrySeconds:         5,
		RingInUse:            true,
		AutopauseAfterMissed: 2,
		WrapupSeconds:        15,
		MaxWaitSeconds:       600,
		MaxWaiting:           50,
		JoinWhen:             atsapbxv1.QueueJoinWhen_QUEUE_JOIN_WHEN_READY,
		LeaveWhen:            atsapbxv1.QueueLeaveWhen_QUEUE_LEAVE_WHEN_NEVER,
		LeaveGraceSeconds:    30,
		OverflowDestination:  &atsapbxv1.FlowDestination{Kind: "hangup"},
		NoAgentsDestination:  &atsapbxv1.FlowDestination{Kind: "queue", Ref: `{"queue_id":"00000000-0000-4000-8000-000000000b02","priority":4}`},
		FullDestination:      &atsapbxv1.FlowDestination{Kind: "external", Ref: "+237670000000"},
		JoinPrompt:           "sound:welcome",
		AnnounceMode:         atsapbxv1.QueueAnnounceMode_QUEUE_ANNOUNCE_MODE_EWT,
		AnnounceFirstSeconds: 15,
		AnnounceEverySeconds: 60,
		PeriodicPrompt:       "sound:periodic",
		PeriodicEverySeconds: 90,
		AgentAnnouncePrompt:  "sound:agent",
		SlThresholdSeconds:   20,
		ShortAbandonSeconds:  5,
		Enabled:              true,
	}
}

func requireCode(t *testing.T, err error, code connect.Code, msg string) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, code, connect.CodeOf(err), "%v", err)
	var cerr *connect.Error
	require.True(t, errors.As(err, &cerr))
	assert.Equal(t, msg, cerr.Message())
}

// Every setting survives the wire both ways; the etag is opaque.
func TestCreateQueue_SettingsRoundTripOnTheWire(t *testing.T) {
	e := newQueueEnv(t)
	in := wireSettings()
	resp, err := e.h.CreateQueue(e.ctx, connect.NewRequest(&atsapbxv1.CreateQueueRequest{TenantId: e.tenant.String(), Settings: in}))
	require.NoError(t, err)
	assert.Equal(t, e.tenant, e.q.tenant)
	assert.Equal(t, domain.StrategyRoundRobin, e.q.config.Strategy)
	assert.Equal(t, domain.JoinReady, e.q.config.JoinWhen)
	assert.Equal(t, domain.LeaveNever, e.q.config.LeaveWhen)
	assert.Equal(t, domain.AnnounceEWT, e.q.config.AnnounceMode)
	out := resp.Msg.GetQueue()
	assert.Equal(t, "7", out.GetEtag())
	assert.NotEmpty(t, out.GetQueueId())
	assert.Equal(t, in.String(), out.GetSettings().String(), "every field round-trips")

	for s, want := range map[atsapbxv1.QueueStrategy]domain.QueueStrategy{
		atsapbxv1.QueueStrategy_QUEUE_STRATEGY_RING_ALL: domain.StrategyRingAll, atsapbxv1.QueueStrategy_QUEUE_STRATEGY_LONGEST_IDLE: domain.StrategyLongestIdle,
		atsapbxv1.QueueStrategy_QUEUE_STRATEGY_FEWEST_CALLS: domain.StrategyFewestCalls, atsapbxv1.QueueStrategy_QUEUE_STRATEGY_LINEAR: domain.StrategyLinear,
		atsapbxv1.QueueStrategy_QUEUE_STRATEGY_RANDOM: domain.StrategyRandom,
	} {
		in := wireSettings()
		in.Strategy = s
		in.JoinWhen, in.LeaveWhen = atsapbxv1.QueueJoinWhen_QUEUE_JOIN_WHEN_ALWAYS, atsapbxv1.QueueLeaveWhen_QUEUE_LEAVE_WHEN_UNSTAFFED
		in.AnnounceMode = atsapbxv1.QueueAnnounceMode_QUEUE_ANNOUNCE_MODE_NONE
		resp, err := e.h.CreateQueue(e.ctx, connect.NewRequest(&atsapbxv1.CreateQueueRequest{Settings: in}))
		require.NoError(t, err)
		assert.Equal(t, want, e.q.config.Strategy)
		assert.Equal(t, in.String(), resp.Msg.GetQueue().GetSettings().String())
	}
	for _, m := range []atsapbxv1.QueueAnnounceMode{atsapbxv1.QueueAnnounceMode_QUEUE_ANNOUNCE_MODE_POSITION, atsapbxv1.QueueAnnounceMode_QUEUE_ANNOUNCE_MODE_BOTH} {
		in := wireSettings()
		in.AnnounceMode, in.JoinWhen = m, atsapbxv1.QueueJoinWhen_QUEUE_JOIN_WHEN_STAFFED
		resp, err := e.h.CreateQueue(e.ctx, connect.NewRequest(&atsapbxv1.CreateQueueRequest{Settings: in}))
		require.NoError(t, err)
		assert.Equal(t, in.String(), resp.Msg.GetQueue().GetSettings().String())
	}
}

// Scenario "A queue without an overflow destination is refused" (W).
func TestCreateQueue_NoOverflowIsInvalidArgumentWithText(t *testing.T) {
	e := newQueueEnv(t)
	in := wireSettings()
	in.OverflowDestination = nil
	_, err := e.h.CreateQueue(e.ctx, connect.NewRequest(&atsapbxv1.CreateQueueRequest{TenantId: e.tenant.String(), Settings: in}))
	requireCode(t, err, connect.CodeInvalidArgument, "Choose where calls go after the maximum wait")

	// No settings at all, and an UNSPECIFIED strategy, are refused too.
	_, err = e.h.CreateQueue(e.ctx, connect.NewRequest(&atsapbxv1.CreateQueueRequest{TenantId: e.tenant.String()}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	in = wireSettings()
	in.Strategy = atsapbxv1.QueueStrategy_QUEUE_STRATEGY_UNSPECIFIED
	_, err = e.h.CreateQueue(e.ctx, connect.NewRequest(&atsapbxv1.CreateQueueRequest{TenantId: e.tenant.String(), Settings: in}))
	requireCode(t, err, connect.CodeInvalidArgument, "Choose a strategy")
}

// Scenario "A value outside its range is refused" (W): the refusal names
// the field and its range.
func TestCreateQueue_AnnounceEvery20sNamesFieldAndRange(t *testing.T) {
	e := newQueueEnv(t)
	in := wireSettings()
	in.AnnounceEverySeconds = 20
	_, err := e.h.CreateQueue(e.ctx, connect.NewRequest(&atsapbxv1.CreateQueueRequest{TenantId: e.tenant.String(), Settings: in}))
	requireCode(t, err, connect.CodeInvalidArgument, "Announcements every 20 s are too frequent (30-600)")
}

// Scenario "A queue cannot overflow to itself" (W).
func TestUpdateQueue_SelfOverflowIsFailedPrecondition(t *testing.T) {
	e := newQueueEnv(t)
	id := uuid.New()
	e.q.err = domain.ErrQueueSelfOverflow
	_, err := e.h.UpdateQueue(e.ctx, connect.NewRequest(&atsapbxv1.UpdateQueueRequest{
		TenantId: e.tenant.String(), QueueId: id.String(), Settings: wireSettings(), Etag: "3"}))
	requireCode(t, err, connect.CodeFailedPrecondition, "A queue can't overflow to itself")
	assert.Equal(t, id, e.q.queueID)
	assert.Equal(t, "3", e.q.etag)

	e.q.err = domain.ErrQueueOverflowCycle
	_, err = e.h.UpdateQueue(e.ctx, connect.NewRequest(&atsapbxv1.UpdateQueueRequest{
		TenantId: e.tenant.String(), QueueId: id.String(), Settings: wireSettings(), Etag: "3"}))
	requireCode(t, err, connect.CodeFailedPrecondition, "These queues overflow into each other")
}

// Scenario "Concurrent edits are detected" (W); an empty etag is invalid.
func TestUpdateQueue_StaleEtagIsAborted(t *testing.T) {
	e := newQueueEnv(t)
	e.q.err = ports.ErrQueueStale
	req := &atsapbxv1.UpdateQueueRequest{TenantId: e.tenant.String(), QueueId: uuid.NewString(), Settings: wireSettings(), Etag: "1"}
	_, err := e.h.UpdateQueue(e.ctx, connect.NewRequest(req))
	requireCode(t, err, connect.CodeAborted, "Someone else changed this queue; reload")

	e.q.err = nil
	req.Etag = ""
	_, err = e.h.UpdateQueue(e.ctx, connect.NewRequest(req))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	resp, err := e.h.UpdateQueue(e.ctx, connect.NewRequest(&atsapbxv1.UpdateQueueRequest{TenantId: e.tenant.String(), QueueId: uuid.NewString(), Settings: wireSettings(), Etag: "1"}))
	require.NoError(t, err)
	assert.Equal(t, "7", resp.Msg.GetQueue().GetEtag())
}

// Scenario "A queue with waiting callers cannot be deleted" (W).
func TestDeleteQueue_WaitingCallersIsFailedPrecondition(t *testing.T) {
	e := newQueueEnv(t)
	e.q.err = &ports.QueueInUseError{Waiting: 3}
	_, err := e.h.DeleteQueue(e.ctx, connect.NewRequest(&atsapbxv1.DeleteQueueRequest{TenantId: e.tenant.String(), QueueId: uuid.NewString()}))
	requireCode(t, err, connect.CodeFailedPrecondition, "3 callers are waiting")
	assert.Equal(t, int32(3), queueInUseDetail(t, err).GetWaitingCallers())

	e.q.err = &ports.QueueInUseError{Waiting: 1}
	_, err = e.h.DeleteQueue(e.ctx, connect.NewRequest(&atsapbxv1.DeleteQueueRequest{TenantId: e.tenant.String(), QueueId: uuid.NewString()}))
	requireCode(t, err, connect.CodeFailedPrecondition, "1 caller is waiting")
}

func queueInUseDetail(t *testing.T, err error) *atsapbxv1.QueueInUse {
	t.Helper()
	var cerr *connect.Error
	require.True(t, errors.As(err, &cerr))
	for _, d := range cerr.Details() {
		v, derr := d.Value()
		require.NoError(t, derr)
		if q, ok := v.(*atsapbxv1.QueueInUse); ok {
			return q
		}
	}
	require.Fail(t, "no QueueInUse detail")
	return nil
}

// Scenario "Deleting a queue a flow uses" (W): the flows travel in the
// QueueInUse detail, the message names none; another queue sending
// callers here is its own refusal.
func TestDeleteQueue_InUseIsFailedPreconditionWithFlowNames(t *testing.T) {
	e := newQueueEnv(t)
	e.q.err = &ports.QueueInUseError{Flows: []string{"Main menu", "Night"}, Queues: []string{"Sales"}}
	_, err := e.h.DeleteQueue(e.ctx, connect.NewRequest(&atsapbxv1.DeleteQueueRequest{TenantId: e.tenant.String(), QueueId: uuid.NewString()}))
	requireCode(t, err, connect.CodeFailedPrecondition, "queue is entered by an active IVR flow")
	d := queueInUseDetail(t, err)
	assert.Equal(t, []string{"Main menu", "Night"}, d.GetFlowNames())
	assert.Equal(t, []string{"Sales"}, d.GetQueueNames())

	e.q.err = &ports.QueueInUseError{Queues: []string{"Billing", "Sales"}}
	_, err = e.h.DeleteQueue(e.ctx, connect.NewRequest(&atsapbxv1.DeleteQueueRequest{TenantId: e.tenant.String(), QueueId: uuid.NewString()}))
	requireCode(t, err, connect.CodeFailedPrecondition, "Other queues send callers here")
	assert.Equal(t, []string{"Billing", "Sales"}, queueInUseDetail(t, err).GetQueueNames())

	e.q.err = nil
	_, err = e.h.DeleteQueue(e.ctx, connect.NewRequest(&atsapbxv1.DeleteQueueRequest{TenantId: e.tenant.String(), QueueId: uuid.NewString()}))
	require.NoError(t, err)
}

// Scenario "Adding a member creates their agent profile" (W): the member
// comes back with name, position, penalty and enabled; the refusals carry
// the contract's texts.
func TestAddQueueMember_Wire(t *testing.T) {
	e := newQueueEnv(t)
	q, p := uuid.New(), shareddomain.NewPrincipalID()
	req := &atsapbxv1.AddQueueMemberRequest{TenantId: e.tenant.String(), QueueId: q.String(), PrincipalId: p.String(), Position: 2, Penalty: 1, Enabled: true}
	resp, err := e.h.AddQueueMember(e.ctx, connect.NewRequest(req))
	require.NoError(t, err)
	m := resp.Msg.GetMember()
	assert.Equal(t, p.String(), m.GetPrincipalId())
	assert.Equal(t, "Ana Ndip", m.GetDisplayName())
	assert.Equal(t, int32(2), m.GetPosition())
	assert.Equal(t, int32(1), m.GetPenalty())
	assert.True(t, m.GetEnabled())
	assert.Equal(t, ports.QueueMemberCommand{TenantID: e.tenant, QueueID: q, PrincipalID: p, Position: 2, Penalty: 1, Enabled: true}, e.q.member)

	for _, tc := range []struct {
		err  error
		code connect.Code
		msg  string
	}{
		{&ports.QueueMemberError{Err: ports.ErrQueueMemberNoExtension, Name: "Ana Ndip"}, connect.CodeFailedPrecondition, "Ana Ndip has no extension"},
		{&ports.QueueMemberError{Err: ports.ErrQueueMemberExists, Name: "Ana Ndip"}, connect.CodeAlreadyExists, "Ana Ndip is already in this queue"},
		{&ports.QueuePositionTakenError{Position: 2}, connect.CodeAlreadyExists, "Position 2 is taken"},
		{ports.ErrQueueMemberLimit, connect.CodeResourceExhausted, "A queue can have 500 members"},
		{ports.ErrQueueUserNotFound, connect.CodeNotFound, "No such user"},
		{ports.ErrQueueNotFound, connect.CodeNotFound, "No such queue"},
	} {
		e.q.err = tc.err
		_, err := e.h.AddQueueMember(e.ctx, connect.NewRequest(req))
		requireCode(t, err, tc.code, tc.msg)
	}
	e.q.err = nil
	bad := &atsapbxv1.AddQueueMemberRequest{TenantId: e.tenant.String(), QueueId: q.String(), PrincipalId: p.String(), Position: 0}
	_, err = e.h.AddQueueMember(e.ctx, connect.NewRequest(bad))
	requireCode(t, err, connect.CodeInvalidArgument, "Position must be 1-500")
	bad.Position, bad.Penalty = 1, 10
	_, err = e.h.AddQueueMember(e.ctx, connect.NewRequest(bad))
	requireCode(t, err, connect.CodeInvalidArgument, "Penalty must be 0-9")
	bad.PrincipalId = "nope"
	_, err = e.h.AddQueueMember(e.ctx, connect.NewRequest(bad))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

// The member update and removal RPCs: not found reads "No such member".
func TestQueueMember_UpdateAndRemoveWire(t *testing.T) {
	e := newQueueEnv(t)
	q, p := uuid.New(), shareddomain.NewPrincipalID()
	resp, err := e.h.UpdateQueueMember(e.ctx, connect.NewRequest(&atsapbxv1.UpdateQueueMemberRequest{
		TenantId: e.tenant.String(), QueueId: q.String(), PrincipalId: p.String(), Position: 3, Penalty: 2}))
	require.NoError(t, err)
	assert.Equal(t, int32(3), resp.Msg.GetMember().GetPosition())
	assert.False(t, resp.Msg.GetMember().GetEnabled())
	_, err = e.h.RemoveQueueMember(e.ctx, connect.NewRequest(&atsapbxv1.RemoveQueueMemberRequest{TenantId: e.tenant.String(), QueueId: q.String(), PrincipalId: p.String()}))
	require.NoError(t, err)
	assert.Equal(t, p, e.q.member.PrincipalID)

	e.q.err = ports.ErrQueueMemberNotFound
	_, err = e.h.UpdateQueueMember(e.ctx, connect.NewRequest(&atsapbxv1.UpdateQueueMemberRequest{
		TenantId: e.tenant.String(), QueueId: q.String(), PrincipalId: p.String(), Position: 3}))
	requireCode(t, err, connect.CodeNotFound, "No such member")
	_, err = e.h.RemoveQueueMember(e.ctx, connect.NewRequest(&atsapbxv1.RemoveQueueMemberRequest{TenantId: e.tenant.String(), QueueId: q.String(), PrincipalId: p.String()}))
	requireCode(t, err, connect.CodeNotFound, "No such member")
	e.q.err = &ports.QueuePositionTakenError{Position: 3}
	_, err = e.h.UpdateQueueMember(e.ctx, connect.NewRequest(&atsapbxv1.UpdateQueueMemberRequest{
		TenantId: e.tenant.String(), QueueId: q.String(), PrincipalId: p.String(), Position: 3}))
	requireCode(t, err, connect.CodeAlreadyExists, "Position 3 is taken")
}

// Scenario "Queues are isolated per tenant" (W): another tenant's queue is
// NOT_FOUND "No such queue", byte-identical to a nonexistent one; another
// tenant in the request is PERMISSION_DENIED; a malformed id is invalid.
func TestGetQueue_OtherTenantIsNotFound(t *testing.T) {
	e := newQueueEnv(t)
	e.q.err = ports.ErrQueueNotFound
	_, err1 := e.h.GetQueue(e.ctx, connect.NewRequest(&atsapbxv1.GetQueueRequest{TenantId: e.tenant.String(), QueueId: uuid.NewString()}))
	e.q.err = ports.ErrNotFound
	_, err2 := e.h.GetQueue(e.ctx, connect.NewRequest(&atsapbxv1.GetQueueRequest{TenantId: e.tenant.String(), QueueId: uuid.NewString()}))
	requireCode(t, err1, connect.CodeNotFound, "No such queue")
	assert.Equal(t, err1.Error(), err2.Error())

	_, err := e.h.GetQueue(e.ctx, connect.NewRequest(&atsapbxv1.GetQueueRequest{TenantId: shareddomain.NewTenantID().String(), QueueId: uuid.NewString()}))
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = e.h.GetQueue(e.ctx, connect.NewRequest(&atsapbxv1.GetQueueRequest{TenantId: e.tenant.String(), QueueId: "q-1"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = e.h.GetQueue(context.Background(), connect.NewRequest(&atsapbxv1.GetQueueRequest{QueueId: uuid.NewString()}))
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))

	e.q.err = nil
	e.q.members = []ports.QueueMemberView{
		{DisplayName: "Ben Tabe", QueueMemberRecord: ports.QueueMemberRecord{PrincipalID: shareddomain.NewPrincipalID(), Position: 1}},
		{DisplayName: "Ana Ndip", QueueMemberRecord: ports.QueueMemberRecord{PrincipalID: shareddomain.NewPrincipalID(), Position: 2, Penalty: 4, Enabled: true}},
	}
	resp, err := e.h.GetQueue(e.ctx, connect.NewRequest(&atsapbxv1.GetQueueRequest{TenantId: e.tenant.String(), QueueId: uuid.NewString()}))
	require.NoError(t, err)
	assert.Equal(t, int32(2), resp.Msg.GetQueue().GetMemberCount())
	require.Len(t, resp.Msg.GetMembers(), 2)
	assert.Equal(t, "Ana Ndip", resp.Msg.GetMembers()[1].GetDisplayName())
	assert.Equal(t, int32(4), resp.Msg.GetMembers()[1].GetPenalty())
	list, err := e.h.ListQueues(e.ctx, connect.NewRequest(&atsapbxv1.ListQueuesRequest{TenantId: e.tenant.String()}))
	require.NoError(t, err)
	require.Len(t, list.Msg.GetQueues(), 1)
	assert.Equal(t, "Support", list.Msg.GetQueues()[0].GetSettings().GetName())
}

type netTimeout struct{}

func (netTimeout) Error() string   { return "i/o timeout" }
func (netTimeout) Timeout() bool   { return true }
func (netTimeout) Temporary() bool { return true }

var _ net.Error = netTimeout{}

// Every other refusal maps to its code with a fixed text; only a
// connectivity failure is UNAVAILABLE, and anything unknown is INTERNAL
// with a text that names nothing (the agents.go rule).
func TestQueueErrorMapping(t *testing.T) {
	e := newQueueEnv(t)
	for _, tc := range []struct {
		err  error
		code connect.Code
		msg  string
	}{
		{identityports.ErrPermissionDenied, connect.CodePermissionDenied, "not permitted"},
		{&ports.QueueTakenError{Err: ports.ErrQueueNameTaken, Value: "Support"}, connect.CodeAlreadyExists, "A queue called Support exists"},
		{&ports.QueueTakenError{Err: ports.ErrQueueNumberTaken, Value: "600"}, connect.CodeAlreadyExists, "Number 600 is used by another queue"},
		{ports.ErrQueueLimit, connect.CodeResourceExhausted, "A tenant can have 200 queues"},
		{&ports.QueueDestinationError{Field: "no_agents_destination", Slot: "No-agents destination", Err: domain.ErrGraphQueueDisabled}, connect.CodeFailedPrecondition, "No-agents destination: the queue is disabled"},
		{&ports.QueueDestinationError{Field: "overflow_destination", Slot: "Overflow destination", Err: domain.ErrGraphQueueNotFound}, connect.CodeFailedPrecondition, "Overflow destination: no such queue"},
		{&ports.QueueDestinationError{Field: "overflow_destination", Slot: "Overflow destination", Err: domain.ErrGraphExtensionNotFound}, connect.CodeFailedPrecondition, "Overflow destination: no such extension"},
		{&ports.QueueDestinationError{Field: "overflow_destination", Slot: "Overflow destination", Err: domain.ErrGraphFlowNotFound}, connect.CodeFailedPrecondition, "Overflow destination: no such flow"},
		{&ports.QueueDestinationError{Field: "full_destination", Slot: "Full-queue destination", Err: domain.ErrGraphExternalRefused}, connect.CodeFailedPrecondition, "Full-queue destination: the outbound policy refuses this number"},
		{&ports.InputError{Message: "etag is required"}, connect.CodeInvalidArgument, "etag is required"},
		{ports.ErrInvalidInput, connect.CodeInvalidArgument, "invalid request"},
		{netTimeout{}, connect.CodeUnavailable, "Queues can't be changed right now; calls are not affected"},
		{context.DeadlineExceeded, connect.CodeUnavailable, "Queues can't be changed right now; calls are not affected"},
		{errors.New(`relation "queues" violates constraint queues_pkey`), connect.CodeInternal, "queue operation failed"},
	} {
		e.q.err = tc.err
		_, err := e.h.CreateQueue(e.ctx, connect.NewRequest(&atsapbxv1.CreateQueueRequest{TenantId: e.tenant.String(), Settings: wireSettings()}))
		requireCode(t, err, tc.code, tc.msg)
	}
	for i := 2; i < 4; i++ {
		e.q.err = &ports.QueueInUseError{Waiting: i}
		_, err := e.h.DeleteQueue(e.ctx, connect.NewRequest(&atsapbxv1.DeleteQueueRequest{QueueId: uuid.NewString()}))
		requireCode(t, err, connect.CodeFailedPrecondition, strconv.Itoa(i)+" callers are waiting")
	}
}
