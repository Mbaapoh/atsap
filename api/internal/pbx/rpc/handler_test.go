package rpc_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	identityapp "atsap-api/internal/identity/application"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	"atsap-api/internal/pbx/rpc"
	shareddomain "atsap-api/internal/shared/domain"
)

// fakeService stands in for the application layer. The handler's job is
// tenant matching, translation and error mapping, so the service is
// faked to isolate exactly that.
type fakeService struct {
	err       error
	created   ports.CreatedExtension
	view      ports.ExtensionView
	views     []ports.ExtensionView
	lastPage  ports.Page
	lastTenID shareddomain.TenantID
	// Inbound-and-emergency surface (Group 4 stubs return these).
	createdInbound ports.InboundNumberView
	inboundViews   []ports.InboundNumberView
	profile        ports.EmergencyProfile
	emergencyViews []ports.EmergencyNumberView
	registrar      ports.SipRegistrar
	// Trunks (pbx-carrier-addresses wire tests).
	trunkView       ports.TrunkView
	lastCreateTrunk ports.CreateTrunkCommand
	lastUpdateTrunk ports.UpdateTrunkCommand
	trunkViews      []ports.TrunkView
	lastTrunkID     shareddomain.TrunkID
	routeView       ports.RouteView
	routeViews      []ports.RouteView
	lastCreateRoute ports.CreateRouteCommand
	lastRouteID     shareddomain.RouteID
	placed          ports.PlacedCall
	lastPlaceCall   ports.PlaceCallCommand
	lastCallID      shareddomain.CallID
	outboundPolicy  ports.OutboundPolicyView
	lastOutbound    ports.SetOutboundPolicyCommand
	lastAssign      ports.AssignExtensionCommand
	flowView        ports.FlowView
	flowViews       []ports.FlowView
	flowVersions    []ports.FlowVersionView
	holidays        map[string]string
	lastFlow        ports.CreateFlowCommand
	lastPublished   domain.FlowGraph
	lastPublishedV1 *domain.FlowConfig
	schedules       scheduleFake
}

func (f *fakeService) CreateFlow(_ context.Context, cmd ports.CreateFlowCommand) (ports.FlowView, error) {
	f.lastFlow = cmd
	return f.flowView, f.err
}
func (f *fakeService) GetFlow(context.Context, shareddomain.TenantID, shareddomain.FlowID) (ports.FlowView, error) {
	return f.flowView, f.err
}
func (f *fakeService) ListFlows(context.Context, shareddomain.TenantID) ([]ports.FlowView, error) {
	return f.flowViews, f.err
}

// PublishFlow takes a v2 graph (task 3.3): the handler translates a v1
// request into its graph before the service sees it. The fake applies the
// structural rules and the destination registry the way the application's
// GraphValidator does, so a refusal reaches the wire as the service would
// raise it, and a publish becomes the active revision GetFlow returns. A
// v1 request's config is kept with it, as the store keeps its v1 columns.
func (f *fakeService) PublishFlow(_ context.Context, _ shareddomain.TenantID, _ shareddomain.FlowID, g domain.FlowGraph, v1 *domain.FlowConfig) (ports.FlowView, error) {
	f.lastPublished, f.lastPublishedV1 = g, v1
	if f.err != nil {
		return ports.FlowView{}, f.err
	}
	if err := fakeValidateGraph(g); err != nil {
		return ports.FlowView{}, err
	}
	f.flowView.ActiveVersion++
	f.flowView.Graph = g
	f.flowView.Config = domain.FlowConfig{}
	if v1 != nil {
		f.flowView.Config = *v1
	}
	return f.flowView, nil
}

func fakeValidateGraph(g domain.FlowGraph) error {
	err := g.ValidateStructure()
	if err == nil {
		registry := domain.NewDestinationRegistry()
		for _, id := range slices.Sorted(maps.Keys(g.Nodes)) {
			if n := g.Nodes[id]; n.Kind == domain.NodeGoto && n.Goto != nil {
				if cerr := registry.Check(n.Goto.Destination); cerr != nil {
					err = domain.RefuseNode(id, cerr)
					break
				}
			}
		}
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ports.ErrInvalidInput, err)
	}
	return nil
}
func (f *fakeService) RollbackFlow(context.Context, shareddomain.TenantID, shareddomain.FlowID, int) (ports.FlowView, error) {
	return f.flowView, f.err
}
func (f *fakeService) DeleteFlow(context.Context, shareddomain.TenantID, shareddomain.FlowID) error {
	return f.err
}
func (f *fakeService) ListFlowVersions(context.Context, shareddomain.TenantID, shareddomain.FlowID) ([]ports.FlowVersionView, error) {
	return f.flowVersions, f.err
}
func (f *fakeService) ListHolidays(context.Context, shareddomain.TenantID) (map[string]string, error) {
	return f.holidays, f.err
}
func (f *fakeService) AddHoliday(context.Context, shareddomain.TenantID, string, string) error {
	return f.err
}
func (f *fakeService) DeleteHoliday(context.Context, shareddomain.TenantID, string) error {
	return f.err
}

func (f *fakeService) AssignExtension(_ context.Context, cmd ports.AssignExtensionCommand) error {
	f.lastTenID, f.lastAssign = cmd.TenantID, cmd
	return f.err
}
func (f *fakeService) UnassignExtension(_ context.Context, tenantID shareddomain.TenantID, _ shareddomain.ExtensionID) error {
	f.lastTenID = tenantID
	return f.err
}

func (f *fakeService) GetOutboundPolicy(context.Context, shareddomain.TenantID) (ports.OutboundPolicyView, error) {
	return f.outboundPolicy, f.err
}
func (f *fakeService) SetOutboundPolicy(_ context.Context, cmd ports.SetOutboundPolicyCommand) error {
	f.lastOutbound = cmd
	return f.err
}
func (f *fakeService) ResumeOutbound(context.Context, shareddomain.TenantID) error { return f.err }

func (f *fakeService) SipRegistrar(_ context.Context, tenantID shareddomain.TenantID) (ports.SipRegistrar, error) {
	f.lastTenID = tenantID
	return f.registrar, f.err
}

func (f *fakeService) CreateExtension(_ context.Context, cmd ports.CreateExtensionCommand) (ports.CreatedExtension, error) {
	f.lastTenID = cmd.TenantID
	return f.created, f.err
}

func (f *fakeService) UpdateExtension(_ context.Context, cmd ports.UpdateExtensionCommand) error {
	f.lastTenID = cmd.TenantID
	return f.err
}

func (f *fakeService) DeleteExtension(_ context.Context, tenantID shareddomain.TenantID, _ shareddomain.ExtensionID) error {
	f.lastTenID = tenantID
	return f.err
}

func (f *fakeService) ListExtensions(_ context.Context, tenantID shareddomain.TenantID, page ports.Page) ([]ports.ExtensionView, error) {
	f.lastTenID, f.lastPage = tenantID, page
	return f.views, f.err
}

func (f *fakeService) GetExtension(_ context.Context, tenantID shareddomain.TenantID, _ shareddomain.ExtensionID) (ports.ExtensionView, error) {
	f.lastTenID = tenantID
	return f.view, f.err
}

func (f *fakeService) RegenerateSecret(_ context.Context, tenantID shareddomain.TenantID, _ shareddomain.ExtensionID) (ports.CreatedExtension, error) {
	f.lastTenID = tenantID
	return f.created, f.err
}

// Trunk and route operations are exercised in trunks_test.go through
// their own fake; these satisfy the interface for the extension tests.
func (f *fakeService) CreateTrunk(_ context.Context, cmd ports.CreateTrunkCommand) (ports.TrunkView, error) {
	f.lastCreateTrunk = cmd
	return f.trunkView, f.err
}

func (f *fakeService) UpdateTrunk(_ context.Context, cmd ports.UpdateTrunkCommand) (ports.TrunkView, error) {
	f.lastUpdateTrunk = cmd
	return f.trunkView, f.err
}

func (f *fakeService) DeleteTrunk(_ context.Context, _ shareddomain.TenantID, id shareddomain.TrunkID) error {
	f.lastTrunkID = id
	return f.err
}

func (f *fakeService) ListTrunks(_ context.Context, _ shareddomain.TenantID, page ports.Page) ([]ports.TrunkView, error) {
	f.lastPage = page
	return f.trunkViews, f.err
}

func (f *fakeService) CreateRoute(_ context.Context, cmd ports.CreateRouteCommand) (ports.RouteView, error) {
	f.lastCreateRoute = cmd
	return f.routeView, f.err
}

func (f *fakeService) DeleteRoute(_ context.Context, _ shareddomain.TenantID, id shareddomain.RouteID) error {
	f.lastRouteID = id
	return f.err
}

func (f *fakeService) PlaceCall(_ context.Context, cmd ports.PlaceCallCommand) (ports.PlacedCall, error) {
	f.lastPlaceCall = cmd
	return f.placed, f.err
}

func (f *fakeService) HangupCall(_ context.Context, _ shareddomain.TenantID, id shareddomain.CallID) error {
	f.lastCallID = id
	return f.err
}

func (f *fakeService) ListRoutes(_ context.Context, _ shareddomain.TenantID, page ports.Page) ([]ports.RouteView, error) {
	f.lastPage = page
	return f.routeViews, f.err
}

// Stubs for the inbound-and-emergency surface: the handlers land in
// Group 4, but the interface already carries them so the fake must too.
func (f *fakeService) CreateInboundNumber(context.Context, ports.CreateInboundNumberCommand) (ports.InboundNumberView, error) {
	return f.createdInbound, f.err
}

func (f *fakeService) ListInboundNumbers(context.Context, shareddomain.TenantID) ([]ports.InboundNumberView, error) {
	return f.inboundViews, f.err
}

func (f *fakeService) DeleteInboundNumber(context.Context, shareddomain.TenantID, uuid.UUID) error {
	return f.err
}

func (f *fakeService) SetEmergencyProfile(context.Context, shareddomain.TenantID, string) error {
	return f.err
}

func (f *fakeService) GetEmergencyProfile(context.Context, shareddomain.TenantID) (ports.EmergencyProfile, error) {
	return f.profile, f.err
}

func (f *fakeService) CreateEmergencyNumber(context.Context, shareddomain.TenantID, string) error {
	return f.err
}

func (f *fakeService) ListEmergencyNumbers(context.Context, shareddomain.TenantID) ([]ports.EmergencyNumberView, error) {
	return f.emergencyViews, f.err
}

func (f *fakeService) DeleteEmergencyNumber(context.Context, shareddomain.TenantID, string) error {
	return f.err
}

func sampleView() ports.ExtensionView {
	id := shareddomain.NewExtensionID()
	return ports.ExtensionView{
		ID:           id,
		Number:       "1000",
		DisplayName:  "Reception",
		AuthUsername: domain.EndpointIdentifier(id),
		DeviceType:   domain.DeviceSIP,
		Registration: domain.StatusNotRegistered,
	}
}

type env struct {
	h      *rpc.PbxHandler
	svc    *fakeService
	tenant shareddomain.TenantID
	ctx    context.Context
}

func newEnv(t *testing.T) *env {
	t.Helper()
	svc := &fakeService{view: sampleView()}
	svc.created = ports.CreatedExtension{Extension: svc.view, Secret: "GENERATEDSECRETVALUE0000000000AB"}
	tenant := shareddomain.NewTenantID()
	ctx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{
		TenantID:    tenant,
		PrincipalID: shareddomain.NewPrincipalID(),
	})
	return &env{h: rpc.NewPbxHandler(svc), svc: svc, tenant: tenant, ctx: ctx}
}

// --- 6.2: authorization and tenancy ----------------------------------

func TestCreateExtension_Success(t *testing.T) {
	e := newEnv(t)
	resp, err := e.h.CreateExtension(e.ctx, connect.NewRequest(&atsapbxv1.CreateExtensionRequest{
		TenantId: e.tenant.String(), Number: "1000", DisplayName: "Reception",
		DeviceType: atsapbxv1.DeviceType_DEVICE_TYPE_SIP,
	}))
	require.NoError(t, err)
	assert.Equal(t, "1000", resp.Msg.GetExtension().GetNumber())
	assert.NotEmpty(t, resp.Msg.GetSecret(), "the generated secret is returned exactly once, here")
	assert.Equal(t, e.tenant, e.svc.lastTenID)
}

func TestEveryMethod_RequiresAuthentication(t *testing.T) {
	e := newEnv(t)
	anon := context.Background() // no TenantContext attached

	calls := map[string]func() error{
		"CreateExtension": func() error {
			_, err := e.h.CreateExtension(anon, connect.NewRequest(&atsapbxv1.CreateExtensionRequest{}))
			return err
		},
		"GetExtension": func() error {
			_, err := e.h.GetExtension(anon, connect.NewRequest(&atsapbxv1.GetExtensionRequest{}))
			return err
		},
		"ListExtensions": func() error {
			_, err := e.h.ListExtensions(anon, connect.NewRequest(&atsapbxv1.ListExtensionsRequest{}))
			return err
		},
		"UpdateExtension": func() error {
			_, err := e.h.UpdateExtension(anon, connect.NewRequest(&atsapbxv1.UpdateExtensionRequest{}))
			return err
		},
		"DeleteExtension": func() error {
			_, err := e.h.DeleteExtension(anon, connect.NewRequest(&atsapbxv1.DeleteExtensionRequest{}))
			return err
		},
		"RegenerateSecret": func() error {
			_, err := e.h.RegenerateSecret(anon, connect.NewRequest(&atsapbxv1.RegenerateSecretRequest{}))
			return err
		},
	}

	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			err := call()
			require.Error(t, err)
			assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err),
				"%s must refuse an unauthenticated caller", name)
		})
	}
}

// A caller naming a tenant that is not their own is refused before the
// application layer is reached — proven by the service never being
// called.
func TestCrossTenantRequest_IsRefusedBeforeReachingTheService(t *testing.T) {
	e := newEnv(t)
	other := shareddomain.NewTenantID()

	_, err := e.h.CreateExtension(e.ctx, connect.NewRequest(&atsapbxv1.CreateExtensionRequest{
		TenantId: other.String(), Number: "1000", DisplayName: "Theirs",
		DeviceType: atsapbxv1.DeviceType_DEVICE_TYPE_SIP,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	assert.True(t, e.svc.lastTenID.IsZero(),
		"the service must never see a request for another tenant")
}

// An extension in another tenant and one that exists nowhere must be
// indistinguishable to the caller (INV-10) — same code, same message.
func TestNotFound_IsIdenticalForForeignAndNonexistent(t *testing.T) {
	e := newEnv(t)
	e.svc.err = ports.ErrNotFound

	_, err1 := e.h.GetExtension(e.ctx, connect.NewRequest(&atsapbxv1.GetExtensionRequest{
		TenantId: e.tenant.String(), ExtensionId: shareddomain.NewExtensionID().String(),
	}))
	_, err2 := e.h.GetExtension(e.ctx, connect.NewRequest(&atsapbxv1.GetExtensionRequest{
		TenantId: e.tenant.String(), ExtensionId: shareddomain.NewExtensionID().String(),
	}))

	require.Error(t, err1)
	require.Error(t, err2)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err1))
	assert.Equal(t, err1.Error(), err2.Error(),
		"a foreign extension and a nonexistent one must produce byte-identical errors")

	// Scenario "A reference to another tenant's object is refused as not
	// found" (W, task 3.3): a graph publish to a flow the caller cannot see.
	publish := func() error {
		_, err := e.h.PublishFlow(e.ctx, connect.NewRequest(&atsapbxv1.PublishFlowRequest{
			TenantId: e.tenant.String(), FlowId: shareddomain.NewFlowID().String(),
			Graph: &atsapbxv1.FlowGraph{Entry: "bye", Nodes: map[string]*atsapbxv1.FlowNode{
				"bye": {Kind: &atsapbxv1.FlowNode_Hangup{Hangup: &atsapbxv1.FlowHangupNode{Reason: "bye"}}}}},
		}))
		return err
	}
	pub1, pub2 := publish(), publish()
	require.Error(t, pub1)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(pub1))
	assert.Equal(t, pub1.Error(), pub2.Error(), "a foreign flow and a nonexistent one publish to byte-identical errors")
}

func TestErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want connect.Code
	}{
		{"permission denied", identityports.ErrPermissionDenied, connect.CodePermissionDenied},
		{"not found", ports.ErrNotFound, connect.CodeNotFound},
		{"duplicate number", ports.ErrNumberTaken, connect.CodeAlreadyExists},
		{"invalid input", ports.ErrInvalidInput, connect.CodeInvalidArgument},
		{"entitlement exceeded", fmt.Errorf("extension cap 10 reached: %w", ports.ErrEntitlementExceeded), connect.CodeFailedPrecondition},
		{"not licensed", fmt.Errorf("read extension cap: %w", ports.ErrNotLicensed), connect.CodeFailedPrecondition},
		{"unexpected", errors.New("connection reset by peer"), connect.CodeInternal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.svc.err = tc.err
			_, err := e.h.CreateExtension(e.ctx, connect.NewRequest(&atsapbxv1.CreateExtensionRequest{
				TenantId: e.tenant.String(), Number: "1000", DisplayName: "X",
				DeviceType: atsapbxv1.DeviceType_DEVICE_TYPE_SIP,
			}))
			require.Error(t, err)
			assert.Equal(t, tc.want, connect.CodeOf(err))
		})
	}
}

// pbx-ivr-flow-graph 5.1 (design D7): an extension an active flow
// revision still routes to is refused with FAILED_PRECONDITION. The flow
// names travel in an ExtensionInUse error detail; the message is fixed
// text that names nothing.
func TestDeleteExtension_InUseIsFailedPreconditionNamingFlows(t *testing.T) {
	e := newEnv(t)
	e.svc.err = &ports.ExtensionInUseError{Flows: []string{"Main menu", `Sales, "after hours"`}}

	_, err := e.h.DeleteExtension(e.ctx, connect.NewRequest(&atsapbxv1.DeleteExtensionRequest{
		TenantId: e.tenant.String(), ExtensionId: shareddomain.NewExtensionID().String(),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	var ce *connect.Error
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, "extension is used by an active IVR flow", ce.Message())
	assert.NotContains(t, ce.Message(), "Main menu", "names travel only in the detail")
	require.Len(t, ce.Details(), 1)
	v, derr := ce.Details()[0].Value()
	require.NoError(t, derr)
	inUse, ok := v.(*atsapbxv1.ExtensionInUse)
	require.True(t, ok, "the detail is an ExtensionInUse, got %T", v)
	assert.Equal(t, []string{"Main menu", `Sales, "after hours"`}, inUse.GetFlowNames())
}

// pbx-ivr-flow-graph 5.2 (design D7): a flow another flow's active
// revision enters is refused with FAILED_PRECONDITION. The referring flow
// names travel in a FlowInUse error detail; the message names nothing.
func TestDeleteFlow_InUseIsFailedPreconditionNamingFlows(t *testing.T) {
	e := newEnv(t)
	e.svc.err = &ports.FlowInUseError{Flows: []string{"Main menu", `Sales, "after hours"`}}

	_, err := e.h.DeleteFlow(e.ctx, connect.NewRequest(&atsapbxv1.DeleteFlowRequest{
		TenantId: e.tenant.String(), FlowId: shareddomain.NewFlowID().String(),
	}))
	inUse := requireInUseDetail[*atsapbxv1.FlowInUse](t, err, "flow is entered by another active IVR flow")
	assert.Equal(t, []string{"Main menu", `Sales, "after hours"`}, inUse.GetFlowNames())
}

// pbx-ivr-flow-graph 5.2 (design D7): a schedule an active revision uses is
// refused the same way, with a ScheduleInUse error detail.
func TestDeleteSchedule_InUseIsFailedPreconditionNamingFlows(t *testing.T) {
	e := newEnv(t)
	e.svc.schedules.deleteErr = &ports.ScheduleInUseError{Flows: []string{"Main menu"}}

	_, err := e.h.DeleteSchedule(e.ctx, connect.NewRequest(&atsapbxv1.DeleteScheduleRequest{
		TenantId: e.tenant.String(), ScheduleId: uuid.NewString(),
	}))
	inUse := requireInUseDetail[*atsapbxv1.ScheduleInUse](t, err, "schedule is used by an active IVR flow")
	assert.Equal(t, []string{"Main menu"}, inUse.GetFlowNames())
}

// pbx-queues review: a queue whose overflow, no-agents or full destination
// is the extension or flow also refuses its delete. The queue names travel
// in the same detail's queue_names; with no flow involved the message says
// a queue uses it, naming nothing.
func TestDeleteExtensionAndFlow_UsedByQueuesNameThemInTheDetail(t *testing.T) {
	e := newEnv(t)
	e.svc.err = &ports.ExtensionInUseError{Flows: []string{"Main menu"}, Queues: []string{"Billing", "Sales"}}
	_, err := e.h.DeleteExtension(e.ctx, connect.NewRequest(&atsapbxv1.DeleteExtensionRequest{
		TenantId: e.tenant.String(), ExtensionId: shareddomain.NewExtensionID().String(),
	}))
	ext := requireInUseDetail[*atsapbxv1.ExtensionInUse](t, err, "extension is used by an active IVR flow")
	assert.Equal(t, []string{"Main menu"}, ext.GetFlowNames())
	assert.Equal(t, []string{"Billing", "Sales"}, ext.GetQueueNames())

	e.svc.err = &ports.ExtensionInUseError{Queues: []string{"Sales"}}
	_, err = e.h.DeleteExtension(e.ctx, connect.NewRequest(&atsapbxv1.DeleteExtensionRequest{
		TenantId: e.tenant.String(), ExtensionId: shareddomain.NewExtensionID().String(),
	}))
	ext = requireInUseDetail[*atsapbxv1.ExtensionInUse](t, err, "extension is used by a queue")
	assert.Empty(t, ext.GetFlowNames())
	assert.Equal(t, []string{"Sales"}, ext.GetQueueNames())
}

// pbx-voicemail 3.4 (coverage.md, "Deleting an extension whose mailbox a flow uses", W):
// MailboxInUse is mapped to FAILED_PRECONDITION with the ExtensionInUse detail
// listing the referring flows and queues.
func TestDeleteExtension_MailboxInUseDetailNamesFlow(t *testing.T) {
	e := newEnv(t)
	e.svc.err = &ports.MailboxInUseError{Flows: []string{"Main menu"}, Queues: []string{"Support"}}
	_, err := e.h.DeleteExtension(e.ctx, connect.NewRequest(&atsapbxv1.DeleteExtensionRequest{
		TenantId: e.tenant.String(), ExtensionId: shareddomain.NewExtensionID().String(),
	}))
	detail := requireInUseDetail[*atsapbxv1.ExtensionInUse](t, err, "extension's mailbox is used by an active IVR flow")
	assert.Equal(t, []string{"Main menu"}, detail.GetFlowNames())
	assert.Equal(t, []string{"Support"}, detail.GetQueueNames())

	e.svc.err = &ports.MailboxInUseError{Queues: []string{"Support"}}
	_, err = e.h.DeleteExtension(e.ctx, connect.NewRequest(&atsapbxv1.DeleteExtensionRequest{
		TenantId: e.tenant.String(), ExtensionId: shareddomain.NewExtensionID().String(),
	}))
	detail = requireInUseDetail[*atsapbxv1.ExtensionInUse](t, err, "extension's mailbox is used by a queue")
	assert.Empty(t, detail.GetFlowNames())
	assert.Equal(t, []string{"Support"}, detail.GetQueueNames())
}

func TestDeleteFlow_UsedByQueuesNameThemInTheDetail(t *testing.T) {
	e := newEnv(t)

	e.svc.err = &ports.FlowInUseError{Queues: []string{"Sales"}}
	_, err := e.h.DeleteFlow(e.ctx, connect.NewRequest(&atsapbxv1.DeleteFlowRequest{
		TenantId: e.tenant.String(), FlowId: shareddomain.NewFlowID().String(),
	}))
	flow := requireInUseDetail[*atsapbxv1.FlowInUse](t, err, "flow is entered by a queue")
	assert.Empty(t, flow.GetFlowNames())
	assert.Equal(t, []string{"Sales"}, flow.GetQueueNames())

	e.svc.err = &ports.FlowInUseError{Flows: []string{"Main menu"}, Queues: []string{"Sales"}}
	_, err = e.h.DeleteFlow(e.ctx, connect.NewRequest(&atsapbxv1.DeleteFlowRequest{
		TenantId: e.tenant.String(), FlowId: shareddomain.NewFlowID().String(),
	}))
	flow = requireInUseDetail[*atsapbxv1.FlowInUse](t, err, "flow is entered by another active IVR flow")
	assert.Equal(t, []string{"Sales"}, flow.GetQueueNames())
}

// requireInUseDetail asserts a FAILED_PRECONDITION with the fixed message,
// naming no flow, and exactly one error detail of type D, which it returns.
func requireInUseDetail[D proto.Message](t *testing.T, err error, message string) D {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	var ce *connect.Error
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, message, ce.Message())
	assert.NotContains(t, ce.Message(), "Main menu", "names travel only in the detail")
	require.Len(t, ce.Details(), 1)
	v, derr := ce.Details()[0].Value()
	require.NoError(t, derr)
	d, ok := v.(D)
	require.True(t, ok, "the detail is a %T, got %T", d, v)
	return d
}

// An internal failure must not leak the underlying error text, which can
// name a table, a constraint, or an engine object.
func TestInternalError_DoesNotLeakTheUnderlyingMessage(t *testing.T) {
	e := newEnv(t)
	e.svc.err = errors.New(`insert ps_endpoints: duplicate key value violates constraint "ps_endpoints_pkey"`)

	_, err := e.h.CreateExtension(e.ctx, connect.NewRequest(&atsapbxv1.CreateExtensionRequest{
		TenantId: e.tenant.String(), Number: "1000", DisplayName: "X",
		DeviceType: atsapbxv1.DeviceType_DEVICE_TYPE_SIP,
	}))
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "ps_endpoints")
	assert.NotContains(t, err.Error(), "constraint")
}

func TestListExtensions_BoundsThePage(t *testing.T) {
	e := newEnv(t)

	_, err := e.h.ListExtensions(e.ctx, connect.NewRequest(&atsapbxv1.ListExtensionsRequest{
		TenantId: e.tenant.String(), Limit: 0,
	}))
	require.NoError(t, err)
	assert.Equal(t, 50, e.svc.lastPage.Limit, "an unset limit takes the default")

	_, err = e.h.ListExtensions(e.ctx, connect.NewRequest(&atsapbxv1.ListExtensionsRequest{
		TenantId: e.tenant.String(), Limit: 100000,
	}))
	require.NoError(t, err)
	assert.Equal(t, 200, e.svc.lastPage.Limit, "one call must not be able to demand every extension")

	_, err = e.h.ListExtensions(e.ctx, connect.NewRequest(&atsapbxv1.ListExtensionsRequest{
		TenantId: e.tenant.String(), Offset: -5,
	}))
	require.NoError(t, err)
	assert.Zero(t, e.svc.lastPage.Offset, "a negative offset is clamped, not passed to SQL")
}

// --- 6.3: no engine identifier crosses the wire ----------------------

// engineMarkers are the things that must never appear in a response: the
// projected identifier prefix, the engine's table names, its dialplan
// context, and its transport names.
var engineMarkers = []string{
	"e_", "ps_endpoints", "ps_auths", "ps_aors", "ps_contacts",
	"stasis-in", "transport-udp", "transport-wss", "pjsip",
}

// walkStrings visits every string field of a proto message, however
// nested, so the assertion covers the whole response rather than the
// fields someone remembered to check.
func walkStrings(m proto.Message, visit func(path, value string)) {
	var walk func(prefix string, msg protoreflect.Message)
	walk = func(prefix string, msg protoreflect.Message) {
		msg.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
			name := prefix + string(fd.Name())
			switch {
			case fd.IsList():
				list := v.List()
				for i := range list.Len() {
					if fd.Kind() == protoreflect.MessageKind {
						walk(name+".", list.Get(i).Message())
					} else if fd.Kind() == protoreflect.StringKind {
						visit(name, list.Get(i).String())
					}
				}
			case fd.Kind() == protoreflect.MessageKind:
				walk(name+".", v.Message())
			case fd.Kind() == protoreflect.StringKind:
				visit(name, v.String())
			}
			return true
		})
	}
	walk("", m.ProtoReflect())
}

// TestNoEngineIdentifierCrossesTheWire is task 6.3, and the reason
// auth_username is the one field that needs thinking about: it IS the
// projected identifier, deliberately (design D2), because Asterisk
// matches a REGISTER by From-user against the endpoint id. It is
// provisioning material returned like the secret, not a resource
// identifier — so it is excluded from this sweep by name, and every
// other field must be clean.
func TestNoEngineIdentifierCrossesTheWire(t *testing.T) {
	e := newEnv(t)

	resp, err := e.h.CreateExtension(e.ctx, connect.NewRequest(&atsapbxv1.CreateExtensionRequest{
		TenantId: e.tenant.String(), Number: "1000", DisplayName: "Reception",
		DeviceType: atsapbxv1.DeviceType_DEVICE_TYPE_SIP,
	}))
	require.NoError(t, err)

	checked := 0
	walkStrings(resp.Msg, func(path, value string) {
		if strings.HasSuffix(path, "auth_username") {
			return // the SIP credential, by design — see the doc comment
		}
		checked++
		for _, marker := range engineMarkers {
			assert.NotContains(t, strings.ToLower(value), marker,
				"field %q leaks engine vocabulary %q: %q", path, marker, value)
		}
	})
	assert.Positive(t, checked, "the sweep must actually have inspected fields")
}

func TestListResponse_CarriesNoEngineVocabulary(t *testing.T) {
	e := newEnv(t)
	e.svc.views = []ports.ExtensionView{sampleView(), sampleView()}

	resp, err := e.h.ListExtensions(e.ctx, connect.NewRequest(&atsapbxv1.ListExtensionsRequest{
		TenantId: e.tenant.String(),
	}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.GetExtensions(), 2)

	walkStrings(resp.Msg, func(path, value string) {
		if strings.HasSuffix(path, "auth_username") {
			return
		}
		for _, marker := range engineMarkers {
			assert.NotContains(t, strings.ToLower(value), marker,
				"field %q leaks engine vocabulary %q", path, marker)
		}
	})
}

// An unspecified device type must reach the domain as invalid rather
// than being silently defaulted here — a caller who omits it should be
// told, not quietly given WebRTC.
func TestUnspecifiedDeviceType_IsNotDefaultedSilently(t *testing.T) {
	e := newEnv(t)
	e.svc.err = ports.ErrInvalidInput

	_, err := e.h.CreateExtension(e.ctx, connect.NewRequest(&atsapbxv1.CreateExtensionRequest{
		TenantId: e.tenant.String(), Number: "1000", DisplayName: "X",
		DeviceType: atsapbxv1.DeviceType_DEVICE_TYPE_UNSPECIFIED,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

// --- structural guarantees, asserted rather than assumed --------------
//
// Three spec scenarios are satisfied by the shape of the API rather than
// by logic: a caller cannot supply a secret, cannot write registration
// state, and cannot read a secret back. "Impossible by construction" is
// only true while the construction holds, so these assert the shape.

func fieldNames(m proto.Message) []string {
	fields := m.ProtoReflect().Descriptor().Fields()
	names := make([]string, 0, fields.Len())
	for i := range fields.Len() {
		names = append(names, string(fields.Get(i).Name()))
	}
	return names
}

// "A caller-supplied secret is not honoured": the request has nowhere to
// put one. The platform generates it, because a chosen secret would be
// the weak link in a digest that is offline-crackable.
func TestRequests_CannotCarryASecret(t *testing.T) {
	for _, m := range []proto.Message{
		&atsapbxv1.CreateExtensionRequest{},
		&atsapbxv1.UpdateExtensionRequest{},
		&atsapbxv1.RegenerateSecretRequest{},
	} {
		names := fieldNames(m)
		for _, n := range names {
			assert.NotContains(t, strings.ToLower(n), "secret",
				"%T must have no secret field — the platform generates credentials, callers never supply them",
				m)
			assert.NotContains(t, strings.ToLower(n), "password", "%T must have no password field", m)
			assert.NotContains(t, strings.ToLower(n), "digest", "%T must have no digest field", m)
		}
	}
}

// "Registration state cannot be written": no request carries it. It
// describes what a device is doing, and is observed, never set.
func TestRequests_CannotSetRegistrationState(t *testing.T) {
	for _, m := range []proto.Message{
		&atsapbxv1.CreateExtensionRequest{},
		&atsapbxv1.UpdateExtensionRequest{},
	} {
		for _, n := range fieldNames(m) {
			assert.NotContains(t, strings.ToLower(n), "registration",
				"%T must not let a caller assert registration state", m)
		}
	}
}

// "Secret is returned once at creation": only the two responses that mint
// one carry it. A read path that could return a secret would make "shown
// once" a convention rather than a guarantee.
func TestOnlyMintingResponsesCarryTheSecret(t *testing.T) {
	carries := func(m proto.Message) bool {
		for _, n := range fieldNames(m) {
			if strings.Contains(strings.ToLower(n), "secret") {
				return true
			}
		}
		return false
	}

	assert.True(t, carries(&atsapbxv1.CreateExtensionResponse{}), "creation returns the generated secret")
	assert.True(t, carries(&atsapbxv1.RegenerateSecretResponse{}), "rotation returns the new secret")

	for _, m := range []proto.Message{
		&atsapbxv1.GetExtensionResponse{},
		&atsapbxv1.ListExtensionsResponse{},
		&atsapbxv1.UpdateExtensionResponse{},
		&atsapbxv1.Extension{},
	} {
		assert.False(t, carries(m), "%T must not carry a secret: it is shown once, at minting, and never read back", m)
	}
}

// --- pbx-sip-registrar-settings 2.2 -----------------------------------

func TestGetSipRegistrar_MapsEveryField(t *testing.T) {
	e := newEnv(t)
	e.svc.registrar = ports.SipRegistrar{Configured: true, Host: "pbx.example.com", Port: 5080, Transport: "tls", WebRTCURL: "wss://pbx.example.com/ws"}
	resp, err := e.h.GetSipRegistrar(e.ctx, connect.NewRequest(&atsapbxv1.GetSipRegistrarRequest{TenantId: e.tenant.String()}))
	require.NoError(t, err)
	assert.True(t, resp.Msg.GetConfigured())
	assert.Equal(t, "pbx.example.com", resp.Msg.GetHost())
	assert.EqualValues(t, 5080, resp.Msg.GetPort())
	assert.Equal(t, "tls", resp.Msg.GetTransport())
	assert.Equal(t, "wss://pbx.example.com/ws", resp.Msg.GetWebrtcUrl())
	assert.Equal(t, e.tenant, e.svc.lastTenID)
}

func TestGetSipRegistrar_NotConfigured(t *testing.T) {
	e := newEnv(t)
	resp, err := e.h.GetSipRegistrar(e.ctx, connect.NewRequest(&atsapbxv1.GetSipRegistrarRequest{}))
	require.NoError(t, err)
	assert.False(t, resp.Msg.GetConfigured())
	assert.Empty(t, resp.Msg.GetHost())
	assert.Equal(t, e.tenant, e.svc.lastTenID, "an omitted tenant is the caller's own")
}

func TestGetSipRegistrar_RefusesAnotherTenantAndUnauthenticated(t *testing.T) {
	e := newEnv(t)
	_, err := e.h.GetSipRegistrar(e.ctx, connect.NewRequest(&atsapbxv1.GetSipRegistrarRequest{TenantId: shareddomain.NewTenantID().String()}))
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	_, err = e.h.GetSipRegistrar(context.Background(), connect.NewRequest(&atsapbxv1.GetSipRegistrarRequest{}))
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestGetSipRegistrar_PermissionRefusalMaps(t *testing.T) {
	e := newEnv(t)
	e.svc.err = identityports.ErrPermissionDenied
	_, err := e.h.GetSipRegistrar(e.ctx, connect.NewRequest(&atsapbxv1.GetSipRegistrarRequest{}))
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
}

func TestGetSipRegistrar_ReportsICEServers(t *testing.T) {
	e := newEnv(t)
	e.svc.registrar = ports.SipRegistrar{
		Configured: true, Host: "pbx.example.test", Port: 5060, Transport: "udp",
		ICEServers: []ports.ICEServer{{URLs: []string{"turn:turn.example.test:3478"}, Username: "browser", Credential: "secret"}},
	}
	got, err := e.h.GetSipRegistrar(e.ctx, connect.NewRequest(&atsapbxv1.GetSipRegistrarRequest{TenantId: e.tenant.String()}))
	require.NoError(t, err)
	require.Len(t, got.Msg.GetIceServers(), 1)
	assert.Equal(t, []string{"turn:turn.example.test:3478"}, got.Msg.GetIceServers()[0].GetUrls())
	assert.Equal(t, "browser", got.Msg.GetIceServers()[0].GetUsername())
}

func TestOutboundPolicy_RoundTrip(t *testing.T) {
	e := newEnv(t)
	e.svc.outboundPolicy = ports.OutboundPolicyView{
		DailySpendCapMicros: 500, BlockedPrefixes: []string{"+1900"},
		AnomalyCallThreshold: 20, AnomalyWindow: 10 * time.Minute,
		BusinessStartMinute: 480, BusinessEndMinute: 1080,
	}
	got, err := e.h.GetOutboundPolicy(e.ctx, connect.NewRequest(&atsapbxv1.GetOutboundPolicyRequest{TenantId: e.tenant.String()}))
	require.NoError(t, err)
	assert.Equal(t, int64(500), got.Msg.GetPolicy().GetDailySpendCapMicros())
	assert.Equal(t, []string{"+1900"}, got.Msg.GetPolicy().GetBlockedPrefixes())

	_, err = e.h.UpdateOutboundPolicy(e.ctx, connect.NewRequest(&atsapbxv1.UpdateOutboundPolicyRequest{
		TenantId: e.tenant.String(), DailySpendCapMicros: 9000, MonthlySpendCapMicros: 10000,
		BlockedPrefixes: []string{"+239"}, AnomalyCallThreshold: 5, AnomalyWindowSeconds: 300,
		BusinessStartMinute: 60, BusinessEndMinute: 120,
	}))
	require.NoError(t, err)
	assert.Equal(t, int64(9000), e.svc.lastOutbound.Policy.DailySpendCapMicros)
	assert.Equal(t, 5*time.Minute, e.svc.lastOutbound.Policy.AnomalyWindow)

	_, err = e.h.ResumeOutbound(e.ctx, connect.NewRequest(&atsapbxv1.ResumeOutboundRequest{TenantId: e.tenant.String()}))
	require.NoError(t, err)
}

func TestAssignExtension_Wire(t *testing.T) {
	e := newEnv(t)
	extID, principalID := shareddomain.NewExtensionID(), shareddomain.NewPrincipalID()
	e.svc.view = ports.ExtensionView{ID: extID, Number: "1001"}
	_, err := e.h.AssignExtension(e.ctx, connect.NewRequest(&atsapbxv1.AssignExtensionRequest{
		TenantId: e.tenant.String(), ExtensionId: extID.String(), PrincipalId: principalID.String(),
	}))
	require.NoError(t, err)
	assert.Equal(t, principalID, e.svc.lastAssign.PrincipalID)

	_, err = e.h.UnassignExtension(e.ctx, connect.NewRequest(&atsapbxv1.UnassignExtensionRequest{
		TenantId: e.tenant.String(), ExtensionId: extID.String(),
	}))
	require.NoError(t, err)

	_, err = e.h.AssignExtension(e.ctx, connect.NewRequest(&atsapbxv1.AssignExtensionRequest{
		TenantId: e.tenant.String(), ExtensionId: extID.String(), PrincipalId: "not-a-uuid",
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestFlows_Wire(t *testing.T) {
	e := newEnv(t)
	flowID, extID := shareddomain.NewFlowID(), shareddomain.NewExtensionID()
	e.svc.flowView = ports.FlowView{ID: flowID, Number: "4420", Name: "Main", ActiveVersion: 2,
		Config: domain.FlowConfig{OpenExtensionID: &extID, BusinessStartMinute: 480, BusinessEndMinute: 1080,
			Prompt: "sound:welcome", Menu: map[string]shareddomain.ExtensionID{"1": extID}, MenuTimeoutSeconds: 7}}
	e.svc.flowViews = []ports.FlowView{e.svc.flowView}
	e.svc.flowVersions = []ports.FlowVersionView{{Version: 2, Config: e.svc.flowView.Config, PublishedAt: time.Now(), PublishedBy: shareddomain.NewPrincipalID()}}
	e.svc.holidays = map[string]string{"2026-12-25": "Christmas"}

	created, err := e.h.CreateFlow(e.ctx, connect.NewRequest(&atsapbxv1.CreateFlowRequest{
		TenantId: e.tenant.String(), Number: "4420", Name: "Main",
		Config: &atsapbxv1.FlowConfig{OpenExtensionId: extID.String(), BusinessStartMinute: 480, BusinessEndMinute: 1080,
			Prompt: "sound:welcome", Menu: map[string]string{"1": extID.String()}, MenuTimeoutSeconds: 7},
	}))
	require.NoError(t, err)
	assert.Equal(t, "4420", created.Msg.GetFlow().GetNumber())
	assert.Equal(t, "sound:welcome", created.Msg.GetFlow().GetConfig().GetPrompt())
	assert.Equal(t, extID.String(), created.Msg.GetFlow().GetConfig().GetMenu()["1"])
	assert.Equal(t, extID.String(), e.svc.lastFlow.Config.OpenExtensionID.String())

	got, err := e.h.GetFlow(e.ctx, connect.NewRequest(&atsapbxv1.GetFlowRequest{TenantId: e.tenant.String(), FlowId: flowID.String()}))
	require.NoError(t, err)
	assert.Equal(t, int32(2), got.Msg.GetFlow().GetActiveVersion())

	listed, err := e.h.ListFlows(e.ctx, connect.NewRequest(&atsapbxv1.ListFlowsRequest{TenantId: e.tenant.String()}))
	require.NoError(t, err)
	require.Len(t, listed.Msg.GetFlows(), 1)

	_, err = e.h.PublishFlow(e.ctx, connect.NewRequest(&atsapbxv1.PublishFlowRequest{
		TenantId: e.tenant.String(), FlowId: flowID.String(), Config: &atsapbxv1.FlowConfig{
			OpenExtensionId: extID.String(), Prompt: "sound:welcome", Menu: map[string]string{"1": extID.String()},
			NoInputExtensionId: extID.String(), InvalidExtensionId: extID.String(), MenuTimeoutSeconds: 5,
		},
	}))
	require.NoError(t, err)

	_, err = e.h.RollbackFlow(e.ctx, connect.NewRequest(&atsapbxv1.RollbackFlowRequest{TenantId: e.tenant.String(), FlowId: flowID.String(), Version: 1}))
	require.NoError(t, err)

	versions, err := e.h.ListFlowVersions(e.ctx, connect.NewRequest(&atsapbxv1.ListFlowVersionsRequest{TenantId: e.tenant.String(), FlowId: flowID.String()}))
	require.NoError(t, err)
	require.Len(t, versions.Msg.GetVersions(), 1)

	holidays, err := e.h.ListHolidays(e.ctx, connect.NewRequest(&atsapbxv1.ListHolidaysRequest{TenantId: e.tenant.String()}))
	require.NoError(t, err)
	require.Len(t, holidays.Msg.GetHolidays(), 1)
	_, err = e.h.AddHoliday(e.ctx, connect.NewRequest(&atsapbxv1.AddHolidayRequest{TenantId: e.tenant.String(), Day: "2026-12-25", Name: "Christmas"}))
	require.NoError(t, err)
	_, err = e.h.DeleteHoliday(e.ctx, connect.NewRequest(&atsapbxv1.DeleteHolidayRequest{TenantId: e.tenant.String(), Day: "2026-12-25"}))
	require.NoError(t, err)

	_, err = e.h.DeleteFlow(e.ctx, connect.NewRequest(&atsapbxv1.DeleteFlowRequest{TenantId: e.tenant.String(), FlowId: flowID.String()}))
	require.NoError(t, err)

	_, err = e.h.GetFlow(e.ctx, connect.NewRequest(&atsapbxv1.GetFlowRequest{TenantId: e.tenant.String(), FlowId: "bad"}))
	require.Error(t, err)
	_, err = e.h.CreateFlow(e.ctx, connect.NewRequest(&atsapbxv1.CreateFlowRequest{TenantId: e.tenant.String(), Config: &atsapbxv1.FlowConfig{OpenExtensionId: "bad"}}))
	require.Error(t, err)
	_, err = e.h.CreateFlow(e.ctx, connect.NewRequest(&atsapbxv1.CreateFlowRequest{TenantId: e.tenant.String(), Config: &atsapbxv1.FlowConfig{
		OpenExtensionId: extID.String(), Menu: map[string]string{"1": "bad"}}}))
	require.Error(t, err)
	_, err = e.h.CreateFlow(e.ctx, connect.NewRequest(&atsapbxv1.CreateFlowRequest{TenantId: e.tenant.String(), Config: &atsapbxv1.FlowConfig{
		OpenExtensionId: extID.String(), NoInputExtensionId: "bad"}}))
	require.Error(t, err)
	_, err = e.h.CreateFlow(e.ctx, connect.NewRequest(&atsapbxv1.CreateFlowRequest{TenantId: e.tenant.String(), Config: &atsapbxv1.FlowConfig{
		OpenExtensionId: extID.String(), InvalidExtensionId: "bad"}}))
	require.Error(t, err)

	// Scenario "A bad destination is refused" (W, task 3.3): a refusal is
	// InvalidArgument and its message names the node, in the form
	// `invalid input: node "<id>": <cause>`. A v1 menu without a prompt
	// converts to the "menu" node, which the structural rules refuse.
	_, err = e.h.PublishFlow(e.ctx, connect.NewRequest(&atsapbxv1.PublishFlowRequest{
		TenantId: e.tenant.String(), FlowId: flowID.String(), Config: &atsapbxv1.FlowConfig{
			OpenExtensionId: extID.String(), Menu: map[string]string{"1": extID.String()},
		},
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.Contains(t, err.Error(), `node "menu": menu needs a prompt`)
}

// --- pbx-ivr-flow-graph 3.3: the graph on the wire ---------------------

// twoLevelGraph is a v2 graph using every node kind and every in-scope
// destination kind: a schedule over a stored schedule, a top menu with
// star and hash options and direct dial, a second-level menu, a play, a
// hangup, and gotos to an extension, another flow, an external number and
// hang-up.
func twoLevelGraph(scheduleID, extID, otherFlowID string) *atsapbxv1.FlowGraph {
	gotoNode := func(kind, ref string) *atsapbxv1.FlowNode {
		return &atsapbxv1.FlowNode{Kind: &atsapbxv1.FlowNode_Goto{Goto: &atsapbxv1.FlowGotoNode{
			Destination: &atsapbxv1.FlowDestination{Kind: kind, Ref: ref}}}}
	}
	return &atsapbxv1.FlowGraph{
		Entry: "hours",
		Nodes: map[string]*atsapbxv1.FlowNode{
			"hours": {Kind: &atsapbxv1.FlowNode_Schedule{Schedule: &atsapbxv1.FlowScheduleNode{
				ScheduleId: scheduleID, Open: "main", Closed: "closed", Holiday: "closed"}}},
			"main": {Kind: &atsapbxv1.FlowNode_Menu{Menu: &atsapbxv1.FlowMenuNode{
				Prompt: "sound:welcome", TimeoutSeconds: 7, Retries: 2, DirectDial: true,
				DirectDialAllow: []string{"100", "200-299"},
				Options:         map[string]string{"1": "sales", "*": "sub", "#": "bye"},
				NoInput:         "bye", Invalid: "sorry"}}},
			"sub": {Kind: &atsapbxv1.FlowNode_Menu{Menu: &atsapbxv1.FlowMenuNode{
				Prompt: "sound:sub", TimeoutSeconds: 5, Retries: 1,
				Options: map[string]string{"1": "other-flow", "2": "out"}}}},
			"sorry":      {Kind: &atsapbxv1.FlowNode_Play{Play: &atsapbxv1.FlowPlayNode{Prompt: "sound:sorry", Next: "bye"}}},
			"bye":        {Kind: &atsapbxv1.FlowNode_Hangup{Hangup: &atsapbxv1.FlowHangupNode{Reason: "caller_done"}}},
			"sales":      gotoNode("extension", extID),
			"other-flow": gotoNode("flow", otherFlowID),
			"out":        gotoNode("external", "+237699000000"),
			"closed":     gotoNode("hangup", ""),
		},
	}
}

// Scenarios "Republishing a multi-level flow keeps every level" and "A
// menu option enters a second-level flow" (W); "A reserved destination
// kind is refused" and "An unreachable node is refused" (W).
func TestFlows_GraphWire(t *testing.T) {
	t.Run("a two-level graph round-trips Publish and Get", func(t *testing.T) {
		e := newEnv(t)
		flowID, extID, otherFlowID := shareddomain.NewFlowID(), shareddomain.NewExtensionID(), shareddomain.NewFlowID()
		e.svc.flowView = ports.FlowView{ID: flowID, Number: "4420", Name: "Main", ActiveVersion: 1}
		sent := twoLevelGraph(uuid.NewString(), extID.String(), otherFlowID.String())

		published, err := e.h.PublishFlow(e.ctx, connect.NewRequest(&atsapbxv1.PublishFlowRequest{
			TenantId: e.tenant.String(), FlowId: flowID.String(), Graph: sent,
		}))
		require.NoError(t, err)
		assert.Equal(t, int32(2), published.Msg.GetFlow().GetActiveVersion())
		assert.True(t, proto.Equal(sent, published.Msg.GetFlow().GetGraph()),
			"publish answers with the graph it stored: got %v", published.Msg.GetFlow().GetGraph())

		got, err := e.h.GetFlow(e.ctx, connect.NewRequest(&atsapbxv1.GetFlowRequest{TenantId: e.tenant.String(), FlowId: flowID.String()}))
		require.NoError(t, err)
		assert.True(t, proto.Equal(sent, got.Msg.GetFlow().GetGraph()),
			"get reads back the same graph: got %v", got.Msg.GetFlow().GetGraph())

		// The service saw the graph itself, not a v1 config.
		stored := e.svc.lastPublished
		assert.Equal(t, 2, stored.SchemaVersion)
		assert.Equal(t, domain.NodeID("hours"), stored.Entry)
		require.Len(t, stored.Nodes, 9)
		assert.Equal(t, domain.NodeID("sub"), stored.Nodes["main"].Menu.Options["*"])
		assert.Equal(t, domain.NodeID("bye"), stored.Nodes["main"].Menu.Options["#"])
		assert.True(t, stored.Nodes["main"].Menu.DirectDial)
		assert.Equal(t, []string{"100", "200-299"}, stored.Nodes["main"].Menu.DirectDialAllow)
		assert.Empty(t, stored.Nodes["sub"].Menu.DirectDialAllow)
		assert.Equal(t, 2, stored.Nodes["main"].Menu.Retries)
		assert.Equal(t, domain.FlowDestination{Kind: domain.FlowDestFlow, Ref: otherFlowID.String()},
			stored.Nodes["other-flow"].Goto.Destination)
		assert.Equal(t, domain.FlowDestination{Kind: domain.FlowDestExternal, Ref: "+237699000000"},
			stored.Nodes["out"].Goto.Destination)
		assert.Equal(t, domain.FlowDestination{Kind: domain.FlowDestHangup}, stored.Nodes["closed"].Goto.Destination)
	})

	refused := func(t *testing.T, g *atsapbxv1.FlowGraph, want string) {
		t.Helper()
		e := newEnv(t)
		_, err := e.h.PublishFlow(e.ctx, connect.NewRequest(&atsapbxv1.PublishFlowRequest{
			TenantId: e.tenant.String(), FlowId: shareddomain.NewFlowID().String(), Graph: g,
		}))
		require.Error(t, err)
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
		assert.Contains(t, err.Error(), want)
	}
	single := func(id string, n *atsapbxv1.FlowNode) *atsapbxv1.FlowGraph {
		return &atsapbxv1.FlowGraph{Entry: id, Nodes: map[string]*atsapbxv1.FlowNode{id: n}}
	}
	gotoKind := func(kind, ref string) *atsapbxv1.FlowNode {
		return &atsapbxv1.FlowNode{Kind: &atsapbxv1.FlowNode_Goto{Goto: &atsapbxv1.FlowGotoNode{
			Destination: &atsapbxv1.FlowDestination{Kind: kind, Ref: ref}}}}
	}

	t.Run("queue destination is InvalidArgument", func(t *testing.T) {
		refused(t, single("q", gotoKind("queue", "sales-queue")),
			`invalid input: node "q": destination kind is not yet available: "queue"`)
	})

	t.Run("unknown destination kind is InvalidArgument", func(t *testing.T) {
		refused(t, single("f", gotoKind("fax", "x")),
			`invalid input: node "f": destination kind is unknown: "fax"`)
	})

	t.Run("unreachable node is InvalidArgument naming the node", func(t *testing.T) {
		bye := &atsapbxv1.FlowNode{Kind: &atsapbxv1.FlowNode_Hangup{Hangup: &atsapbxv1.FlowHangupNode{Reason: "bye"}}}
		refused(t, &atsapbxv1.FlowGraph{Entry: "start", Nodes: map[string]*atsapbxv1.FlowNode{"start": bye, "orphan": bye}},
			`invalid input: node "orphan": node is unreachable from the entry`)
	})

	t.Run("a play step without a prompt is InvalidArgument naming the node", func(t *testing.T) {
		bye := &atsapbxv1.FlowNode{Kind: &atsapbxv1.FlowNode_Hangup{Hangup: &atsapbxv1.FlowHangupNode{Reason: "bye"}}}
		refused(t, &atsapbxv1.FlowGraph{Entry: "sorry", Nodes: map[string]*atsapbxv1.FlowNode{
			"sorry": {Kind: &atsapbxv1.FlowNode_Play{Play: &atsapbxv1.FlowPlayNode{Next: "bye"}}}, "bye": bye}},
			`invalid input: node "sorry": play needs a prompt`)
	})

	t.Run("a node with no kind is InvalidArgument naming the node", func(t *testing.T) {
		refused(t, single("blank", &atsapbxv1.FlowNode{}), `node "blank"`)
	})

	t.Run("neither a graph nor a config is InvalidArgument", func(t *testing.T) {
		e := newEnv(t)
		_, err := e.h.PublishFlow(e.ctx, connect.NewRequest(&atsapbxv1.PublishFlowRequest{
			TenantId: e.tenant.String(), FlowId: shareddomain.NewFlowID().String(),
		}))
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	})
}

// Carry-over from the 3.3 review (task 3.4), scenario "A refused create is
// visible in the dialog" and "A refused publish is visible in the dialog"
// (W): CreateFlow and PublishFlow take a graph or the deprecated v1 config,
// exactly one. Both set is refused as "set graph or config, not both";
// neither is refused as "graph is required". Either refusal is
// InvalidArgument and the service is never reached.
func TestFlows_GraphOrConfigExactlyOne(t *testing.T) {
	hangup := &atsapbxv1.FlowGraph{Entry: "bye", Nodes: map[string]*atsapbxv1.FlowNode{
		"bye": {Kind: &atsapbxv1.FlowNode_Hangup{Hangup: &atsapbxv1.FlowHangupNode{Reason: "bye"}}}}}
	extID := shareddomain.NewExtensionID().String()
	config := &atsapbxv1.FlowConfig{OpenExtensionId: extID, BusinessStartMinute: 480, BusinessEndMinute: 1080}

	cases := []struct {
		name   string
		graph  *atsapbxv1.FlowGraph
		config *atsapbxv1.FlowConfig
		want   string
	}{
		{name: "set graph or config, not both", graph: hangup, config: config, want: "set graph or config, not both"},
		{name: "graph is required", want: "graph is required"},
	}
	for _, tc := range cases {
		t.Run("CreateFlow: "+tc.name, func(t *testing.T) {
			e := newEnv(t)
			_, err := e.h.CreateFlow(e.ctx, connect.NewRequest(&atsapbxv1.CreateFlowRequest{
				TenantId: e.tenant.String(), Number: "4420", Name: "Main", Graph: tc.graph, Config: tc.config,
			}))
			require.Error(t, err)
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
			assert.Contains(t, err.Error(), tc.want)
			assert.NotContains(t, err.Error(), "extension", "the refusal is about the request's shape, not an extension")
			assert.Equal(t, ports.CreateFlowCommand{}, e.svc.lastFlow, "the service is not reached")
		})
		t.Run("PublishFlow: "+tc.name, func(t *testing.T) {
			e := newEnv(t)
			_, err := e.h.PublishFlow(e.ctx, connect.NewRequest(&atsapbxv1.PublishFlowRequest{
				TenantId: e.tenant.String(), FlowId: shareddomain.NewFlowID().String(), Graph: tc.graph, Config: tc.config,
			}))
			require.Error(t, err)
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
			assert.Contains(t, err.Error(), tc.want)
			assert.NotContains(t, err.Error(), "extension", "the refusal is about the request's shape, not an extension")
			assert.Nil(t, e.svc.lastPublished.Nodes, "the service is not reached")
			assert.Nil(t, e.svc.lastPublishedV1)
		})
	}
}

// Scenario "Rolling back to an old revision" (revisions written before the
// graph keep routing identically), W: the deprecated v1 request fields are
// still accepted for one release and translated into the graph a v1 row
// converts to (design D5), and Get answers a v1 row with its converted
// graph alongside the deprecated config.
func TestFlows_V1RequestTranslatedToGraph(t *testing.T) {
	flowID, openID, closedID := shareddomain.NewFlowID(), shareddomain.NewExtensionID(), shareddomain.NewExtensionID()
	v1 := domain.FlowConfig{OpenExtensionID: &openID, ClosedExtensionID: &closedID,
		BusinessStartMinute: 480, BusinessEndMinute: 1080, Prompt: "sound:welcome",
		Menu: map[string]shareddomain.ExtensionID{"1": openID}, MenuTimeoutSeconds: 7, NoInputExtensionID: &closedID}
	want, err := domain.ConvertV1(v1)
	require.NoError(t, err)

	t.Run("a v1 publish reaches the service as its converted graph", func(t *testing.T) {
		e := newEnv(t)
		e.svc.flowView = ports.FlowView{ID: flowID, Number: "4420", Name: "Main", ActiveVersion: 1}
		_, err := e.h.PublishFlow(e.ctx, connect.NewRequest(&atsapbxv1.PublishFlowRequest{
			TenantId: e.tenant.String(), FlowId: flowID.String(), Config: &atsapbxv1.FlowConfig{
				OpenExtensionId: openID.String(), ClosedExtensionId: closedID.String(),
				BusinessStartMinute: 480, BusinessEndMinute: 1080, Prompt: "sound:welcome",
				Menu: map[string]string{"1": openID.String()}, MenuTimeoutSeconds: 7,
				NoInputExtensionId: closedID.String(),
			},
		}))
		require.NoError(t, err)
		assert.Equal(t, want, e.svc.lastPublished, "the v1 fields translate exactly as a v1 row converts")
	})

	// Until the console publishes graphs (task 3.4), a v1 publish keeps its
	// config: it is passed down with the graph, stored, and answered, so
	// the console's republish keeps the menu.
	t.Run("a v1 publish answers its config", func(t *testing.T) {
		e := newEnv(t)
		e.svc.flowView = ports.FlowView{ID: flowID, Number: "4420", Name: "Main", ActiveVersion: 1}
		got, err := e.h.PublishFlow(e.ctx, connect.NewRequest(&atsapbxv1.PublishFlowRequest{
			TenantId: e.tenant.String(), FlowId: flowID.String(), Config: &atsapbxv1.FlowConfig{
				OpenExtensionId: openID.String(), ClosedExtensionId: closedID.String(),
				BusinessStartMinute: 480, BusinessEndMinute: 1080, Prompt: "sound:welcome",
				Menu: map[string]string{"1": openID.String()}, MenuTimeoutSeconds: 7,
				NoInputExtensionId: closedID.String(),
			},
		}))
		require.NoError(t, err)
		require.NotNil(t, e.svc.lastPublishedV1, "the v1 config is passed down with its graph")
		assert.Equal(t, v1, *e.svc.lastPublishedV1)
		cfg := got.Msg.GetFlow().GetConfig()
		require.NotNil(t, cfg, "a v1 publish answers its config")
		assert.Equal(t, openID.String(), cfg.GetOpenExtensionId())
		assert.Equal(t, closedID.String(), cfg.GetClosedExtensionId())
		assert.Equal(t, int32(480), cfg.GetBusinessStartMinute())
		assert.Equal(t, int32(1080), cfg.GetBusinessEndMinute())
		assert.Equal(t, "sound:welcome", cfg.GetPrompt())
		assert.Equal(t, map[string]string{"1": openID.String()}, cfg.GetMenu())
		assert.Equal(t, int32(7), cfg.GetMenuTimeoutSeconds())
		assert.Equal(t, closedID.String(), cfg.GetNoInputExtensionId())
		assert.NotNil(t, got.Msg.GetFlow().GetGraph(), "and its graph")
	})

	t.Run("a graph publish answers no config", func(t *testing.T) {
		e := newEnv(t)
		e.svc.flowView = ports.FlowView{ID: flowID, Number: "4420", Name: "Main", ActiveVersion: 1, Config: v1}
		got, err := e.h.PublishFlow(e.ctx, connect.NewRequest(&atsapbxv1.PublishFlowRequest{
			TenantId: e.tenant.String(), FlowId: flowID.String(),
			Graph: &atsapbxv1.FlowGraph{Entry: "bye", Nodes: map[string]*atsapbxv1.FlowNode{
				"bye": {Kind: &atsapbxv1.FlowNode_Hangup{Hangup: &atsapbxv1.FlowHangupNode{Reason: "bye"}}}}},
		}))
		require.NoError(t, err)
		assert.Nil(t, e.svc.lastPublishedV1)
		assert.Nil(t, got.Msg.GetFlow().GetConfig())
	})

	t.Run("get returns the converted graph for a v1 row", func(t *testing.T) {
		e := newEnv(t)
		// As the store answers a v1 row: the 0025 columns and the graph
		// converted on read.
		e.svc.flowView = ports.FlowView{ID: flowID, Number: "4420", Name: "Main", ActiveVersion: 1, Config: v1, Graph: want}
		got, err := e.h.GetFlow(e.ctx, connect.NewRequest(&atsapbxv1.GetFlowRequest{TenantId: e.tenant.String(), FlowId: flowID.String()}))
		require.NoError(t, err)
		g := got.Msg.GetFlow().GetGraph()
		require.NotNil(t, g, "a v1 row is answered with its graph")
		assert.Equal(t, "hours", g.GetEntry())
		require.Len(t, g.GetNodes(), len(want.Nodes))
		hours := g.GetNodes()["hours"].GetSchedule()
		require.NotNil(t, hours)
		assert.Equal(t, domain.V1ScheduleID(480, 1080), hours.GetScheduleId())
		assert.Equal(t, "menu", hours.GetOpen())
		assert.Equal(t, "ext-"+closedID.String(), hours.GetClosed())
		menu := g.GetNodes()["menu"].GetMenu()
		require.NotNil(t, menu)
		assert.Equal(t, "sound:welcome", menu.GetPrompt())
		assert.Equal(t, int32(7), menu.GetTimeoutSeconds())
		assert.Equal(t, "ext-"+openID.String(), menu.GetOptions()["1"])
		assert.Equal(t, "ext-"+closedID.String(), menu.GetNoInput())
		dest := g.GetNodes()["ext-"+openID.String()].GetGoto().GetDestination()
		assert.Equal(t, "extension", dest.GetKind())
		assert.Equal(t, openID.String(), dest.GetRef())
		// The deprecated config is still answered for one release.
		assert.Equal(t, openID.String(), got.Msg.GetFlow().GetConfig().GetOpenExtensionId())
	})
}

// scheduleKey keys the fake's schedules by tenant, as RLS does.
type scheduleKey struct {
	tenant shareddomain.TenantID
	id     uuid.UUID
}

// scheduleFake is the schedule half of the application, faked with just
// enough behaviour to prove the wire: zone validation as the use case
// does it, tenant-keyed lookups (a foreign id is absent), and a refusal
// for a caller without the flow permission.
type scheduleFake struct {
	rows map[scheduleKey]ports.ScheduleView
	deny bool
	// deleteErr, when set, is what DeleteSchedule refuses with.
	deleteErr error
}

func (f *fakeService) scheduleRows() map[scheduleKey]ports.ScheduleView {
	if f.schedules.rows == nil {
		f.schedules.rows = map[scheduleKey]ports.ScheduleView{}
	}
	return f.schedules.rows
}

func (f *fakeService) scheduleFromCmd(cmd ports.ScheduleCommand) (domain.Schedule, error) {
	if f.schedules.deny {
		return domain.Schedule{}, identityports.ErrPermissionDenied
	}
	zone := cmd.Zone
	if zone == "" {
		zone = "UTC" // the tenant's zone, in the real use case
	}
	sched, err := domain.NewSchedule(zone, cmd.Ranges)
	if err != nil {
		return domain.Schedule{}, fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	return sched, nil
}

func (f *fakeService) CreateSchedule(_ context.Context, cmd ports.ScheduleCommand) (ports.ScheduleView, error) {
	sched, err := f.scheduleFromCmd(cmd)
	if err != nil {
		return ports.ScheduleView{}, err
	}
	v := ports.ScheduleView{ID: uuid.New(), Name: cmd.Name, Zone: sched.Zone(), Ranges: sched.Ranges(), Override: domain.OverrideNone}
	f.scheduleRows()[scheduleKey{cmd.TenantID, v.ID}] = v
	return v, nil
}

func (f *fakeService) GetSchedule(_ context.Context, tenantID shareddomain.TenantID, id uuid.UUID) (ports.ScheduleView, error) {
	if f.schedules.deny {
		return ports.ScheduleView{}, identityports.ErrPermissionDenied
	}
	v, ok := f.scheduleRows()[scheduleKey{tenantID, id}]
	if !ok {
		return ports.ScheduleView{}, fmt.Errorf("schedule %s: %w", id, ports.ErrNotFound)
	}
	return v, nil
}

func (f *fakeService) ListSchedules(_ context.Context, tenantID shareddomain.TenantID) ([]ports.ScheduleView, error) {
	if f.schedules.deny {
		return nil, identityports.ErrPermissionDenied
	}
	var out []ports.ScheduleView
	for k, v := range f.scheduleRows() {
		if k.tenant == tenantID {
			out = append(out, v)
		}
	}
	return out, nil
}

func (f *fakeService) UpdateSchedule(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID, cmd ports.ScheduleCommand) (ports.ScheduleView, error) {
	sched, err := f.scheduleFromCmd(cmd)
	if err != nil {
		return ports.ScheduleView{}, err
	}
	v, err := f.GetSchedule(ctx, tenantID, id)
	if err != nil {
		return ports.ScheduleView{}, err
	}
	v.Name, v.Zone, v.Ranges = cmd.Name, sched.Zone(), sched.Ranges()
	f.scheduleRows()[scheduleKey{tenantID, id}] = v
	return v, nil
}

func (f *fakeService) DeleteSchedule(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) error {
	if f.schedules.deleteErr != nil {
		return f.schedules.deleteErr
	}
	if _, err := f.GetSchedule(ctx, tenantID, id); err != nil {
		return err
	}
	delete(f.scheduleRows(), scheduleKey{tenantID, id})
	return nil
}

func (f *fakeService) SetScheduleOverride(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID, o domain.ScheduleOverride) (ports.ScheduleView, error) {
	v, err := f.GetSchedule(ctx, tenantID, id)
	if err != nil {
		return ports.ScheduleView{}, err
	}
	v.Override, v.OverrideUntil = o, nil
	if o == domain.OverrideClosedUntilNext || o == domain.OverrideOpenUntilNext {
		until := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
		v.OverrideUntil = &until
	}
	f.scheduleRows()[scheduleKey{tenantID, id}] = v
	return v, nil
}

func TestSchedules_Wire(t *testing.T) {
	weekdays := []*atsapbxv1.ScheduleRange{
		{Weekday: 1, StartMinute: 480, EndMinute: 1020},
		{Weekday: 5, StartMinute: 1320, EndMinute: 120}, // crosses midnight
	}

	t.Run("zone round-trips", func(t *testing.T) {
		e := newEnv(t)
		created, err := e.h.CreateSchedule(e.ctx, connect.NewRequest(&atsapbxv1.CreateScheduleRequest{
			TenantId: e.tenant.String(), Name: "Office", TimeZone: "Africa/Douala", Ranges: weekdays,
		}))
		require.NoError(t, err)
		s := created.Msg.GetSchedule()
		assert.Equal(t, "Africa/Douala", s.GetTimeZone())
		assert.Equal(t, "Office", s.GetName())
		require.Len(t, s.GetRanges(), 2)
		assert.Equal(t, int32(5), s.GetRanges()[1].GetWeekday())
		assert.Equal(t, int32(1320), s.GetRanges()[1].GetStartMinute())
		assert.Equal(t, int32(120), s.GetRanges()[1].GetEndMinute())
		assert.Equal(t, atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_NONE, s.GetOverride())
		assert.Nil(t, s.GetOverrideUntil())

		got, err := e.h.GetSchedule(e.ctx, connect.NewRequest(&atsapbxv1.GetScheduleRequest{
			TenantId: e.tenant.String(), ScheduleId: s.GetScheduleId(),
		}))
		require.NoError(t, err)
		assert.Equal(t, "Africa/Douala", got.Msg.GetSchedule().GetTimeZone())

		updated, err := e.h.UpdateSchedule(e.ctx, connect.NewRequest(&atsapbxv1.UpdateScheduleRequest{
			TenantId: e.tenant.String(), ScheduleId: s.GetScheduleId(), Name: "Paris office", TimeZone: "Europe/Paris", Ranges: weekdays[:1],
		}))
		require.NoError(t, err)
		assert.Equal(t, "Europe/Paris", updated.Msg.GetSchedule().GetTimeZone())
		require.Len(t, updated.Msg.GetSchedule().GetRanges(), 1)

		listed, err := e.h.ListSchedules(e.ctx, connect.NewRequest(&atsapbxv1.ListSchedulesRequest{TenantId: e.tenant.String()}))
		require.NoError(t, err)
		require.Len(t, listed.Msg.GetSchedules(), 1)
		assert.Equal(t, "Paris office", listed.Msg.GetSchedules()[0].GetName())

		_, err = e.h.DeleteSchedule(e.ctx, connect.NewRequest(&atsapbxv1.DeleteScheduleRequest{
			TenantId: e.tenant.String(), ScheduleId: s.GetScheduleId(),
		}))
		require.NoError(t, err)
		_, err = e.h.GetSchedule(e.ctx, connect.NewRequest(&atsapbxv1.GetScheduleRequest{
			TenantId: e.tenant.String(), ScheduleId: s.GetScheduleId(),
		}))
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	})

	t.Run("an empty zone takes the tenant zone", func(t *testing.T) {
		e := newEnv(t)
		created, err := e.h.CreateSchedule(e.ctx, connect.NewRequest(&atsapbxv1.CreateScheduleRequest{
			TenantId: e.tenant.String(), Name: "Office", Ranges: weekdays,
		}))
		require.NoError(t, err)
		assert.Equal(t, "UTC", created.Msg.GetSchedule().GetTimeZone())
	})

	t.Run("an invalid IANA name is InvalidArgument", func(t *testing.T) {
		e := newEnv(t)
		for _, zone := range []string{"Mars/Olympus_Mons", "Local"} {
			_, err := e.h.CreateSchedule(e.ctx, connect.NewRequest(&atsapbxv1.CreateScheduleRequest{
				TenantId: e.tenant.String(), Name: "Office", TimeZone: zone, Ranges: weekdays,
			}))
			require.Error(t, err, zone)
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), zone)
			assert.Contains(t, err.Error(), "time zone", "the reason names the field, not a table")
		}
	})

	t.Run("a malformed id is InvalidArgument", func(t *testing.T) {
		e := newEnv(t)
		_, err := e.h.GetSchedule(e.ctx, connect.NewRequest(&atsapbxv1.GetScheduleRequest{
			TenantId: e.tenant.String(), ScheduleId: "not-a-uuid",
		}))
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	})

	t.Run("foreign id is NotFound, identical to a nonexistent id", func(t *testing.T) {
		e := newEnv(t)
		other := shareddomain.NewTenantID()
		theirs, err := e.svc.CreateSchedule(context.Background(), ports.ScheduleCommand{TenantID: other, Name: "Theirs", Zone: "UTC"})
		require.NoError(t, err)

		calls := map[string]func(id string) error{
			"Get": func(id string) error {
				_, err := e.h.GetSchedule(e.ctx, connect.NewRequest(&atsapbxv1.GetScheduleRequest{TenantId: e.tenant.String(), ScheduleId: id}))
				return err
			},
			"Update": func(id string) error {
				_, err := e.h.UpdateSchedule(e.ctx, connect.NewRequest(&atsapbxv1.UpdateScheduleRequest{TenantId: e.tenant.String(), ScheduleId: id, Name: "Mine", TimeZone: "UTC"}))
				return err
			},
			"Delete": func(id string) error {
				_, err := e.h.DeleteSchedule(e.ctx, connect.NewRequest(&atsapbxv1.DeleteScheduleRequest{TenantId: e.tenant.String(), ScheduleId: id}))
				return err
			},
			"SetOverride": func(id string) error {
				_, err := e.h.SetScheduleOverride(e.ctx, connect.NewRequest(&atsapbxv1.SetScheduleOverrideRequest{
					TenantId: e.tenant.String(), ScheduleId: id, Override: atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_CLOSED,
				}))
				return err
			},
		}
		for name, call := range calls {
			foreign, missing := call(theirs.ID.String()), call(uuid.NewString())
			require.Error(t, foreign, name)
			assert.Equal(t, connect.CodeNotFound, connect.CodeOf(foreign), name)
			assert.Equal(t, missing.Error(), foreign.Error(), "%s: a foreign id answers exactly as a nonexistent one", name)
		}

		listed, err := e.h.ListSchedules(e.ctx, connect.NewRequest(&atsapbxv1.ListSchedulesRequest{TenantId: e.tenant.String()}))
		require.NoError(t, err)
		assert.Empty(t, listed.Msg.GetSchedules())
	})

	t.Run("another tenant in the body is refused before the service", func(t *testing.T) {
		e := newEnv(t)
		_, err := e.h.ListSchedules(e.ctx, connect.NewRequest(&atsapbxv1.ListSchedulesRequest{TenantId: shareddomain.NewTenantID().String()}))
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
		_, err = e.h.ListSchedules(context.Background(), connect.NewRequest(&atsapbxv1.ListSchedulesRequest{}))
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
	})

	t.Run("override set and clear", func(t *testing.T) {
		e := newEnv(t)
		created, err := e.h.CreateSchedule(e.ctx, connect.NewRequest(&atsapbxv1.CreateScheduleRequest{
			TenantId: e.tenant.String(), Name: "Office", TimeZone: "Africa/Douala", Ranges: weekdays,
		}))
		require.NoError(t, err)
		id := created.Msg.GetSchedule().GetScheduleId()

		set, err := e.h.SetScheduleOverride(e.ctx, connect.NewRequest(&atsapbxv1.SetScheduleOverrideRequest{
			TenantId: e.tenant.String(), ScheduleId: id, Override: atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_CLOSED_UNTIL_NEXT,
		}))
		require.NoError(t, err)
		assert.Equal(t, atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_CLOSED_UNTIL_NEXT, set.Msg.GetSchedule().GetOverride())
		require.NotNil(t, set.Msg.GetSchedule().GetOverrideUntil(), "an until-next override says when it ends")
		assert.Equal(t, time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC), set.Msg.GetSchedule().GetOverrideUntil().AsTime())

		cleared, err := e.h.SetScheduleOverride(e.ctx, connect.NewRequest(&atsapbxv1.SetScheduleOverrideRequest{
			TenantId: e.tenant.String(), ScheduleId: id, Override: atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_NONE,
		}))
		require.NoError(t, err)
		assert.Equal(t, atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_NONE, cleared.Msg.GetSchedule().GetOverride())
		assert.Nil(t, cleared.Msg.GetSchedule().GetOverrideUntil())

		_, err = e.h.SetScheduleOverride(e.ctx, connect.NewRequest(&atsapbxv1.SetScheduleOverrideRequest{
			TenantId: e.tenant.String(), ScheduleId: id,
		}))
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "an unspecified override is not silently none")
	})

	t.Run("a non-admin is PermissionDenied", func(t *testing.T) {
		e := newEnv(t)
		created, err := e.h.CreateSchedule(e.ctx, connect.NewRequest(&atsapbxv1.CreateScheduleRequest{
			TenantId: e.tenant.String(), Name: "Office", TimeZone: "UTC",
		}))
		require.NoError(t, err)
		e.svc.schedules.deny = true
		_, err = e.h.SetScheduleOverride(e.ctx, connect.NewRequest(&atsapbxv1.SetScheduleOverrideRequest{
			TenantId: e.tenant.String(), ScheduleId: created.Msg.GetSchedule().GetScheduleId(),
			Override: atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_OPEN,
		}))
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
		_, err = e.h.CreateSchedule(e.ctx, connect.NewRequest(&atsapbxv1.CreateScheduleRequest{
			TenantId: e.tenant.String(), Name: "Office", TimeZone: "UTC",
		}))
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	})
}

// flow-number-refusal 1.1 (design D1): a flow on a number the tenant
// already uses is ALREADY_EXISTS with a fixed message and a NumberTaken
// detail naming the number and what holds it.
func TestCreateFlow_NumberTakenDetail(t *testing.T) {
	for _, holder := range []ports.NumberHolder{ports.NumberHeldByFlow, ports.NumberHeldByInboundNumber} {
		t.Run(string(holder), func(t *testing.T) {
			e := newEnv(t)
			e.svc.err = &ports.NumberTakenError{Number: "4420", UsedBy: holder}

			_, err := e.h.CreateFlow(e.ctx, connect.NewRequest(&atsapbxv1.CreateFlowRequest{
				TenantId: e.tenant.String(), Number: "4420", Name: "Main",
				Config: &atsapbxv1.FlowConfig{OpenExtensionId: shareddomain.NewExtensionID().String()},
			}))
			taken := requireNumberTakenDetail(t, err)
			assert.Equal(t, "4420", taken.GetNumber())
			assert.Equal(t, string(holder), taken.GetUsedByKind())
		})
	}
}

// flow-number-refusal 1.1: an inbound number on one of the tenant's flow
// numbers is refused with the same detail, naming a flow as the holder.
func TestCreateInboundNumber_NumberTakenDetail(t *testing.T) {
	e := newEnv(t)
	e.svc.err = &ports.NumberTakenError{Number: "442071234567", UsedBy: ports.NumberHeldByFlow}

	_, err := e.h.CreateInboundNumber(e.ctx, connect.NewRequest(&atsapbxv1.CreateInboundNumberRequest{
		TenantId: e.tenant.String(), Number: "+442071234567", ExtensionId: shareddomain.NewExtensionID().String(),
	}))
	taken := requireNumberTakenDetail(t, err)
	assert.Equal(t, "442071234567", taken.GetNumber())
	assert.Equal(t, "flow", taken.GetUsedByKind())
}

// flow-number-refusal 1.1 (design D2): the message is fixed text and the
// detail carries only the number and the kind, whatever the wrapped
// error says, so nothing about another tenant (an id, a name) can travel.
func TestNumberTaken_NeverNamesAnotherTenant(t *testing.T) {
	e := newEnv(t)
	other := shareddomain.NewTenantID().String()
	e.svc.err = fmt.Errorf("tenant %s flow %q: %w", other, "Globex main",
		&ports.NumberTakenError{Number: "4420", UsedBy: ports.NumberHeldByFlow})

	_, err := e.h.CreateFlow(e.ctx, connect.NewRequest(&atsapbxv1.CreateFlowRequest{
		TenantId: e.tenant.String(), Number: "4420", Name: "Main",
		Config: &atsapbxv1.FlowConfig{OpenExtensionId: shareddomain.NewExtensionID().String()},
	}))
	taken := requireNumberTakenDetail(t, err)
	var ce *connect.Error
	require.True(t, errors.As(err, &ce))
	for _, secret := range []string{other, "Globex"} {
		assert.NotContains(t, ce.Message(), secret)
		assert.NotContains(t, taken.String(), secret)
	}
	assert.Equal(t, "4420", taken.GetNumber())
	assert.Equal(t, "flow", taken.GetUsedByKind())
}

// requireNumberTakenDetail asserts ALREADY_EXISTS, the fixed message and
// exactly one NumberTaken detail, which it returns.
func requireNumberTakenDetail(t *testing.T, err error) *atsapbxv1.NumberTaken {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err))
	var ce *connect.Error
	require.True(t, errors.As(err, &ce))
	assert.Equal(t, "number is already in use", ce.Message())
	require.Len(t, ce.Details(), 1)
	v, derr := ce.Details()[0].Value()
	require.NoError(t, derr)
	taken, ok := v.(*atsapbxv1.NumberTaken)
	require.True(t, ok, "the detail is a NumberTaken, got %T", v)
	return taken
}

// Scenario "A missing or disabled queue is refused" (W, pbx-queues task
// 2.5): a publish into a disabled queue is INVALID_ARGUMENT naming the
// node, in the canonical refusal form; the queue ref travels as the goto's
// ref string.
func TestPublishFlow_DisabledQueueIsInvalidArgumentNamingNode(t *testing.T) {
	e := newEnv(t)
	e.svc.err = fmt.Errorf("%w: %w", ports.ErrInvalidInput, domain.RefuseNode("q", domain.ErrGraphQueueDisabled))
	ref := `{"queue_id":"00000000-0000-4000-8000-000000000b01","priority":3}`
	_, err := e.h.PublishFlow(e.ctx, connect.NewRequest(&atsapbxv1.PublishFlowRequest{
		TenantId: e.tenant.String(), FlowId: shareddomain.NewFlowID().String(),
		Graph: &atsapbxv1.FlowGraph{Entry: "q", Nodes: map[string]*atsapbxv1.FlowNode{
			"q": {Kind: &atsapbxv1.FlowNode_Goto{Goto: &atsapbxv1.FlowGotoNode{Destination: &atsapbxv1.FlowDestination{Kind: "queue", Ref: ref}}}}}},
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.Contains(t, err.Error(), `node "q": queue is disabled`)
	assert.Equal(t, domain.FlowDestination{Kind: domain.FlowDestQueue, Ref: ref}, e.svc.lastPublished.Nodes["q"].Goto.Destination)
}

// A trial's own extension limit is named; the licence cap keeps its
// wording (self-signup-google design D5).
func TestCreateExtension_TrialLimitNamesTheLimit(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"trial", fmt.Errorf("create: %w", &ports.TrialExtensionLimitError{Max: 5}), "Your trial allows 5 extensions"},
		{"trial of one", fmt.Errorf("create: %w", &ports.TrialExtensionLimitError{Max: 1}), "Your trial allows 1 extension"},
		{"licence", fmt.Errorf("extension cap 10 reached: %w", ports.ErrEntitlementExceeded), "licence entitlement exceeded: extension limit reached"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.svc.err = tc.err
			_, err := e.h.CreateExtension(e.ctx, connect.NewRequest(&atsapbxv1.CreateExtensionRequest{
				TenantId: e.tenant.String(), Number: "1000", DisplayName: "X",
			}))
			var ce *connect.Error
			require.ErrorAs(t, err, &ce)
			require.Equal(t, connect.CodeFailedPrecondition, ce.Code())
			require.Equal(t, tc.want, ce.Message())
		})
	}
}
