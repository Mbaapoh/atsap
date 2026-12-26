package rpc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	identityapp "atsap-api/internal/identity/application"
	identityports "atsap-api/internal/identity/ports"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/shared/event"
	"atsap-api/internal/telephony/application"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
	"atsap-api/internal/telephony/rpc"
)

type fakeCallStore struct {
	calls  map[string]*domain.Call
	getErr error
	listed []ports.CallFilter
}

var _ ports.CallStore = (*fakeCallStore)(nil)

func newFakeCallStore() *fakeCallStore {
	return &fakeCallStore{calls: make(map[string]*domain.Call)}
}

func (f *fakeCallStore) SaveCall(_ context.Context, call *domain.Call, _ []event.DomainEvent) error {
	f.calls[call.ID.String()] = call
	return nil
}

func (f *fakeCallStore) GetCall(_ context.Context, tenantID shareddomain.TenantID, id shareddomain.CallID) (*domain.Call, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	c, ok := f.calls[id.String()]
	if !ok || c.TenantID != tenantID {
		// The real store's wording, so a test can see it is not echoed.
		return nil, fmt.Errorf("query call %s: no rows in result set: %w", id, ports.ErrCallNotFound)
	}
	return c, nil
}

func (f *fakeCallStore) ListCalls(_ context.Context, _ shareddomain.TenantID, filter ports.CallFilter, _, _ int) ([]ports.CallSummary, error) {
	f.listed = append(f.listed, filter)
	return nil, nil
}

func handlerOver(store *fakeCallStore) *rpc.TelephonyHandler {
	return rpc.NewTelephonyHandler(application.NewCallQueries(store, store))
}

// asRole is a context carrying an authenticated identity, as the auth
// interceptor attaches it.
func asRole(tenant shareddomain.TenantID, principal shareddomain.PrincipalID, roles ...string) context.Context {
	return identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: tenant, PrincipalID: principal, Roles: roles})
}

func asAdmin(tenant shareddomain.TenantID) context.Context {
	return asRole(tenant, shareddomain.NewPrincipalID(), "TENANT_ADMIN")
}

func (f *fakeCallStore) AddChannelHistory(context.Context, shareddomain.TenantID, shareddomain.ParticipantID, ports.ChannelRef, ports.BridgeID, string) error {
	return nil
}

func (f *fakeCallStore) RecordUsageTicks(context.Context, []domain.UsageTick) error { return nil }

// engineEndpoint is the shape of a real participant's engine endpoint: the
// identifier pbx-core derives for an extension (D-65).
const engineEndpoint = "e_0123456789abcdef0123456789abcdef"

func testCall(t *testing.T) (*domain.Call, shareddomain.TenantID) {
	t.Helper()
	tenantID := shareddomain.NewTenantID()
	call := domain.NewCall(shareddomain.NewCallID(), tenantID, domain.Outbound, "1000", "1001", time.Now().UTC())
	caller := &domain.CallParticipant{
		ID: shareddomain.NewParticipantID(), CallID: call.ID, TenantID: tenantID,
		Role: domain.RoleCaller, EndpointURI: "PJSIP/" + engineEndpoint, State: domain.ParticipantConnected, BillableSeconds: 42,
	}
	require.NoError(t, call.AddParticipant(caller))
	call.State = domain.CallActive
	return call, tenantID
}

func TestGetCall_Success(t *testing.T) {
	store := newFakeCallStore()
	call, tenantID := testCall(t)
	store.calls[call.ID.String()] = call

	handler := handlerOver(store)
	resp, err := handler.GetCall(asAdmin(tenantID), connect.NewRequest(&atsapbxv1.GetCallRequest{
		CallId: call.ID.String(), TenantId: tenantID.String(),
	}))
	require.NoError(t, err)

	assert.Equal(t, call.ID.String(), resp.Msg.GetCallId())
	assert.Equal(t, tenantID.String(), resp.Msg.GetTenantId())
	assert.Equal(t, "Active", resp.Msg.GetState())
	assert.Equal(t, "1000", resp.Msg.GetSourceNumber())
	assert.Equal(t, call.StartedAt, resp.Msg.GetStartedAt().AsTime(), "the start time is always reported")
	assert.Nil(t, resp.Msg.GetAnsweredAt(), "an Active fixture without an AnsweredAt leaves the field unset")
	assert.Nil(t, resp.Msg.GetEndedAt())
	assert.Empty(t, resp.Msg.GetTerminationReason())
	require.Len(t, resp.Msg.GetParticipants(), 1)
	assert.Empty(t, resp.Msg.GetParticipants()[0].GetEndpointUri(), "the deprecated endpoint field is never filled (phase-a-hardening task 2.1)")
	assert.Equal(t, int32(42), resp.Msg.GetParticipants()[0].GetBillableSeconds())
}

func TestGetCall_TerminatedReportsTimesAndReason(t *testing.T) {
	store := newFakeCallStore()
	call, tenantID := testCall(t)
	answered := call.StartedAt.Add(5 * time.Second)
	ended := answered.Add(42 * time.Second)
	call.AnsweredAt = &answered
	call.EndedAt = &ended
	call.TerminationReason = "caller_no_answer"
	call.State = domain.CallTerminated
	store.calls[call.ID.String()] = call

	handler := handlerOver(store)
	resp, err := handler.GetCall(asAdmin(tenantID), connect.NewRequest(&atsapbxv1.GetCallRequest{
		CallId: call.ID.String(), TenantId: tenantID.String(),
	}))
	require.NoError(t, err)

	assert.Equal(t, "Terminated", resp.Msg.GetState())
	assert.Equal(t, call.StartedAt, resp.Msg.GetStartedAt().AsTime())
	assert.Equal(t, answered, resp.Msg.GetAnsweredAt().AsTime())
	assert.Equal(t, ended, resp.Msg.GetEndedAt().AsTime())
	assert.Equal(t, "caller_no_answer", resp.Msg.GetTerminationReason())
}

func TestGetCall_NotFound(t *testing.T) {
	handler := handlerOver(newFakeCallStore())
	tenant := shareddomain.NewTenantID()
	_, err := handler.GetCall(asAdmin(tenant), connect.NewRequest(&atsapbxv1.GetCallRequest{
		CallId: shareddomain.NewCallID().String(), TenantId: tenant.String(),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

func TestGetCall_InvalidTenantID(t *testing.T) {
	handler := handlerOver(newFakeCallStore())
	_, err := handler.GetCall(context.Background(), connect.NewRequest(&atsapbxv1.GetCallRequest{
		CallId: shareddomain.NewCallID().String(), TenantId: "not-a-uuid",
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestGetCall_InvalidCallID(t *testing.T) {
	handler := handlerOver(newFakeCallStore())
	_, err := handler.GetCall(context.Background(), connect.NewRequest(&atsapbxv1.GetCallRequest{
		CallId: "not-a-uuid", TenantId: shareddomain.NewTenantID().String(),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

// TestGetCallResponse_NoChannelFieldsInSchema is the schema-level half
// of the "no infrastructure channel identifier is ever exposed" gate
// (docs/hld/01-architecture.md §6.2): walks GetCallResponse's proto
// field descriptors, recursively into nested messages, and fails if any
// field name references a channel. This catches a future regression
// (someone adding a channel_id field) even without new test content —
// a content-based test alone could not.
func TestGetCallResponse_NoChannelFieldsInSchema(t *testing.T) {
	msg := &atsapbxv1.GetCallResponse{}
	assertNoChannelFields(t, msg.ProtoReflect().Descriptor(), nil)
}

func assertNoChannelFields(t *testing.T, md protoreflect.MessageDescriptor, seen map[protoreflect.FullName]bool) {
	t.Helper()
	if seen == nil {
		seen = make(map[protoreflect.FullName]bool)
	}
	if seen[md.FullName()] {
		return // guard against infinite recursion on self-referential messages
	}
	seen[md.FullName()] = true

	fields := md.Fields()
	for i := range fields.Len() {
		f := fields.Get(i)
		name := strings.ToLower(string(f.Name()))
		assert.NotContains(t, name, "channel", "field %s.%s must not reference a channel", md.FullName(), f.Name())
		if f.Kind() == protoreflect.MessageKind && !f.IsMap() {
			assertNoChannelFields(t, f.Message(), seen)
		}
	}
}

// TestGetCall_NoChannelIDInResponseContent is the content-level half:
// marshals an actual response (with a participant reached at a real
// engine endpoint) to JSON and asserts no channel-shaped substring and no
// engine endpoint appears anywhere in it.
func TestGetCall_NoChannelIDInResponseContent(t *testing.T) {
	store := newFakeCallStore()
	call, tenantID := testCall(t)
	store.calls[call.ID.String()] = call

	handler := handlerOver(store)
	resp, err := handler.GetCall(asAdmin(tenantID), connect.NewRequest(&atsapbxv1.GetCallRequest{
		CallId: call.ID.String(), TenantId: tenantID.String(),
	}))
	require.NoError(t, err)

	raw, err := protojson.Marshal(resp.Msg)
	require.NoError(t, err)

	var asMap map[string]any
	require.NoError(t, json.Unmarshal(raw, &asMap))
	assert.NotContains(t, strings.ToLower(string(raw)), "channel")
	assert.NotContains(t, strings.ToLower(string(raw)), "pjsip")
	assert.NotRegexp(t, `[et]_[0-9a-f]{32}`, string(raw), "no engine endpoint id (phase-a-hardening task 2.1)")
}

// TestTenantID covers the matcher the auth interceptor uses to enforce
// the body-vs-token tenant rule. If it fails to report a tenant the
// request does carry, the interceptor has nothing to compare and a
// mismatched tenant passes silently — which is the hole the cutover
// closes, reopened by omission.
func TestTenantID(t *testing.T) {
	want := shareddomain.NewTenantID().String()

	got, ok := rpc.TenantID(&atsapbxv1.GetCallRequest{TenantId: want, CallId: "x"})
	assert.True(t, ok, "a GetCall request naming a tenant must report it")
	assert.Equal(t, want, got)

	_, ok = rpc.TenantID(&atsapbxv1.GetCallRequest{})
	assert.False(t, ok, "a request naming no tenant reports absent, so the interceptor skips the comparison rather than comparing against empty")

	_, ok = rpc.TenantID(&atsapbxv1.AuthenticateUserRequest{TenantId: want})
	assert.False(t, ok, "this matcher answers only for telephony requests; identity has its own")
}

// The interceptor refuses a body tenant that is not the token's only for
// request types the matcher knows; ListCalls must be one of them, or a
// caller could list another tenant's calls by naming it.
func TestTenantID_CoversListCalls(t *testing.T) {
	id, ok := rpc.TenantID(&atsapbxv1.ListCallsRequest{TenantId: "t-1"})
	assert.True(t, ok)
	assert.Equal(t, "t-1", id)
}

// TestGetCall_NotFoundIsIdentical: an unknown id, another tenant's id and
// a call the narrowed caller was not on answer the same code and the same
// fixed message, with no store text (calls-role-scoping design D3).
func TestGetCall_NotFoundIsIdentical(t *testing.T) {
	store := newFakeCallStore()
	tenant, agent, colleague := shareddomain.NewTenantID(), shareddomain.NewPrincipalID(), shareddomain.NewPrincipalID()
	theirs, _ := testCall(t)
	theirs.TenantID = tenant
	theirs.Participants[0].PrincipalID = &colleague
	store.calls[theirs.ID.String()] = theirs
	foreign, _ := testCall(t)
	store.calls[foreign.ID.String()] = foreign

	h := handlerOver(store)
	get := func(id shareddomain.CallID) error {
		_, err := h.GetCall(asRole(tenant, agent, "AGENT"), connect.NewRequest(&atsapbxv1.GetCallRequest{
			CallId: id.String(), TenantId: tenant.String(),
		}))
		return err
	}
	unknown, foreignErr, notOn := get(shareddomain.NewCallID()), get(foreign.ID), get(theirs.ID)
	for name, err := range map[string]error{"unknown": unknown, "foreign": foreignErr, "not a participant": notOn} {
		require.Error(t, err, name)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err), name)
		var ce *connect.Error
		require.ErrorAs(t, err, &ce, name)
		assert.Equal(t, "call not found", ce.Message(), name)
		assert.NotContains(t, err.Error(), "no rows", name)
		assert.NotContains(t, err.Error(), "query", name)
	}
	assert.Equal(t, unknown.Error(), notOn.Error(), "not-a-participant reads exactly like a miss")
	assert.Equal(t, unknown.Error(), foreignErr.Error())
}

func TestGetCall_OtherStoreErrorIsInternal(t *testing.T) {
	store := newFakeCallStore()
	store.getErr = errors.New("dial tcp 10.0.0.5:5432: connection refused")
	tenant := shareddomain.NewTenantID()
	_, err := handlerOver(store).GetCall(asAdmin(tenant), connect.NewRequest(&atsapbxv1.GetCallRequest{
		CallId: shareddomain.NewCallID().String(), TenantId: tenant.String(),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
	var ce *connect.Error
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, "call lookup failed", ce.Message())
	assert.NotContains(t, err.Error(), "10.0.0.5", "no store text")
}

func TestGetCall_AgentReadsOwnCall(t *testing.T) {
	store := newFakeCallStore()
	call, tenant := testCall(t)
	agent := shareddomain.NewPrincipalID()
	call.Participants[0].PrincipalID = &agent
	store.calls[call.ID.String()] = call
	resp, err := handlerOver(store).GetCall(asRole(tenant, agent, "AGENT"), connect.NewRequest(&atsapbxv1.GetCallRequest{
		CallId: call.ID.String(), TenantId: tenant.String(),
	}))
	require.NoError(t, err)
	assert.Equal(t, agent.String(), resp.Msg.GetParticipants()[0].GetPrincipalId())
}

func TestCalls_NoPrincipalIsUnauthenticated(t *testing.T) {
	h := handlerOver(newFakeCallStore())
	tenant := shareddomain.NewTenantID().String()
	_, err := h.GetCall(context.Background(), connect.NewRequest(&atsapbxv1.GetCallRequest{
		CallId: shareddomain.NewCallID().String(), TenantId: tenant,
	}))
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	_, err = h.ListCalls(context.Background(), connect.NewRequest(&atsapbxv1.ListCallsRequest{TenantId: tenant}))
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

// ListCalls carries the caller's scope to the store: an agent is narrowed
// to their own principal, a supervisor is not.
func TestListCalls_ScopeReachesTheStore(t *testing.T) {
	store := newFakeCallStore()
	tenant, agent := shareddomain.NewTenantID(), shareddomain.NewPrincipalID()
	h := handlerOver(store)
	_, err := h.ListCalls(asRole(tenant, agent, "AGENT"), connect.NewRequest(&atsapbxv1.ListCallsRequest{TenantId: tenant.String()}))
	require.NoError(t, err)
	_, err = h.ListCalls(asRole(tenant, shareddomain.NewPrincipalID(), "SUPERVISOR"), connect.NewRequest(&atsapbxv1.ListCallsRequest{TenantId: tenant.String()}))
	require.NoError(t, err)
	require.Len(t, store.listed, 2)
	require.NotNil(t, store.listed[0].Participant)
	assert.Equal(t, agent, *store.listed[0].Participant)
	assert.Nil(t, store.listed[1].Participant)
}
