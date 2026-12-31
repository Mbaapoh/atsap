package ivrflow_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ivrflow"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// fakeRefs answers the validator's lookups from maps, as the publishing
// tenant's RLS scope would: anything absent, including another tenant's
// object, is ports.ErrNotFound.
type fakeRefs struct {
	exts      map[shareddomain.ExtensionID]bool
	schedules map[uuid.UUID]bool
	flows     map[shareddomain.FlowID]domain.FlowGraph
	queues    map[uuid.UUID]bool // queue id -> enabled
	mailboxes map[uuid.UUID]bool // mailbox id -> enabled
	blocked   []string           // external prefixes the outbound policy refuses
	fail      error              // an infrastructure failure on every lookup
	lookups   int                // ActiveFlow calls made
}

func newFakeRefs() *fakeRefs {
	return &fakeRefs{exts: map[shareddomain.ExtensionID]bool{}, schedules: map[uuid.UUID]bool{},
		flows: map[shareddomain.FlowID]domain.FlowGraph{}, queues: map[uuid.UUID]bool{}, mailboxes: map[uuid.UUID]bool{}}
}

func (f *fakeRefs) Mailbox(_ context.Context, id uuid.UUID) (bool, error) {
	if f.fail != nil {
		return false, f.fail
	}
	enabled, ok := f.mailboxes[id]
	if !ok {
		return false, ports.ErrNotFound
	}
	return enabled, nil
}

func (f *fakeRefs) Queue(_ context.Context, id uuid.UUID) (bool, error) {
	if f.fail != nil {
		return false, f.fail
	}
	enabled, ok := f.queues[id]
	if !ok {
		return false, ports.ErrNotFound
	}
	return enabled, nil
}

func (f *fakeRefs) Extension(_ context.Context, id shareddomain.ExtensionID) error {
	if f.fail != nil {
		return f.fail
	}
	if !f.exts[id] {
		return ports.ErrNotFound
	}
	return nil
}

func (f *fakeRefs) Schedule(_ context.Context, id uuid.UUID) error {
	if f.fail != nil {
		return f.fail
	}
	if !f.schedules[id] {
		return ports.ErrNotFound
	}
	return nil
}

func (f *fakeRefs) ActiveFlow(_ context.Context, id shareddomain.FlowID) (domain.FlowGraph, error) {
	f.lookups++
	if f.fail != nil {
		return domain.FlowGraph{}, f.fail
	}
	g, ok := f.flows[id]
	if !ok {
		return domain.FlowGraph{}, ports.ErrNotFound
	}
	return g, nil
}

func (f *fakeRefs) ExternalAllowed(_ context.Context, number string) (bool, error) {
	if f.fail != nil {
		return false, f.fail
	}
	for _, p := range f.blocked {
		if strings.HasPrefix(number, p) {
			return false, nil
		}
	}
	return true, nil
}

type vnodes = map[domain.NodeID]domain.Node

func vgraph(entry domain.NodeID, n vnodes) domain.FlowGraph {
	return domain.FlowGraph{SchemaVersion: 2, Entry: entry, Nodes: n}
}

func vgoto(kind domain.FlowDestinationKind, ref string) domain.Node {
	return domain.Node{Kind: domain.NodeGoto, Goto: &domain.GotoNode{Destination: domain.FlowDestination{Kind: kind, Ref: ref}}}
}

func vmenu(opts map[string]domain.NodeID) domain.Node {
	return domain.Node{Kind: domain.NodeMenu, Menu: &domain.MenuNode{Prompt: "press", TimeoutSeconds: 5, Retries: 2, Options: opts}}
}

func vhangup() domain.Node {
	return domain.Node{Kind: domain.NodeHangup, Hangup: &domain.HangupNode{Reason: "bye"}}
}

// menuChain is depth nested menus, m1 to m<depth>, the last one's option 1
// going to leaf.
func menuChain(depth int, leaf domain.Node) domain.FlowGraph {
	n := vnodes{"leaf": leaf}
	for i := 1; i <= depth; i++ {
		next := domain.NodeID("leaf")
		if i < depth {
			next = domain.NodeID(fmt.Sprintf("m%d", i+1))
		}
		n[domain.NodeID(fmt.Sprintf("m%d", i))] = vmenu(map[string]domain.NodeID{"1": next})
	}
	return vgraph("m1", n)
}

// requireRefusal asserts a publish refusal: ErrInvalidInput, the domain
// cause, and a *domain.GraphError naming node, with the node in the text.
func requireRefusal(t *testing.T, err error, cause error, node domain.NodeID) {
	t.Helper()
	require.Error(t, err)
	assert.ErrorIs(t, err, ports.ErrInvalidInput)
	assert.ErrorIs(t, err, cause)
	var ge *domain.GraphError
	require.True(t, errors.As(err, &ge), "a refusal names the node: %v", err)
	assert.Equal(t, node, ge.Node)
	assert.Contains(t, err.Error(), fmt.Sprintf("%q", node))
}

var validator = ivrflow.NewGraphValidator(domain.NewDestinationRegistry())

// Design D6: a graph naming one of each in-scope kind, a stored schedule
// and a referenced flow is accepted.
func TestGraphValidator_AcceptsEveryInScopeKind(t *testing.T) {
	refs := newFakeRefs()
	ext, sched, other := shareddomain.NewExtensionID(), uuid.New(), shareddomain.NewFlowID()
	refs.exts[ext], refs.schedules[sched] = true, true
	refs.flows[other] = menuChain(1, vhangup())
	g := vgraph("hours", vnodes{
		"hours": {Kind: domain.NodeSchedule, Schedule: &domain.ScheduleNode{ScheduleID: sched.String(), Open: "main", Closed: "bye"}},
		"main":  vmenu(map[string]domain.NodeID{"1": "ext", "2": "flow", "3": "out", "4": "hang"}),
		"ext":   vgoto(domain.FlowDestExtension, ext.String()),
		"flow":  vgoto(domain.FlowDestFlow, other.String()),
		"out":   vgoto(domain.FlowDestExternal, "+237699000000"),
		"hang":  vgoto(domain.FlowDestHangup, ""),
		"bye":   vhangup(),
	})
	require.NoError(t, validator.Validate(context.Background(), refs, shareddomain.NewFlowID(), g))
}

// The structural rules of task 1.1 refuse through the validator, mapped
// to invalid input and naming the node.
func TestGraphValidator_StructuralRefusalsNameTheNode(t *testing.T) {
	cases := []struct {
		name  string
		g     domain.FlowGraph
		cause error
		node  domain.NodeID
	}{
		{name: "unreachable", g: vgraph("a", vnodes{"a": vhangup(), "b": vhangup()}),
			cause: domain.ErrGraphNodeUnreachable, node: "b"},
		{name: "dead end", g: vgraph("p", vnodes{"p": {Kind: domain.NodePlay, Play: &domain.PlayNode{Prompt: "hi"}}}),
			cause: domain.ErrGraphDeadEnd, node: "p"},
		{name: "schedule without closed", g: vgraph("s", vnodes{
			"s": {Kind: domain.NodeSchedule, Schedule: &domain.ScheduleNode{ScheduleID: domain.V1ScheduleID(0, 0), Open: "b"}},
			"b": vhangup()}),
			cause: domain.ErrGraphDeadEnd, node: "s"},
		{name: "input-free cycle", g: vgraph("p", vnodes{
			"p": {Kind: domain.NodePlay, Play: &domain.PlayNode{Prompt: "hi", Next: "q"}},
			"q": {Kind: domain.NodePlay, Play: &domain.PlayNode{Prompt: "ho", Next: "p"}}}),
			cause: domain.ErrGraphInputFreeCycle, node: "p"},
		{name: "menu without prompt", g: func() domain.FlowGraph {
			m := vmenu(map[string]domain.NodeID{"1": "b"})
			m.Menu.Prompt = ""
			return vgraph("m", vnodes{"m": m, "b": vhangup()})
		}(), cause: domain.ErrGraphMenuPromptMissing, node: "m"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validator.Validate(context.Background(), newFakeRefs(), shareddomain.NewFlowID(), tc.g)
			requireRefusal(t, err, tc.cause, tc.node)
		})
	}
}

// Design D1: menu timeout 1-60 s and retries 0-5.
func TestGraphValidator_MenuLimits(t *testing.T) {
	for _, tc := range []struct {
		timeout, retries int
		cause            error
	}{{0, 2, domain.ErrGraphMenuTimeout}, {61, 2, domain.ErrGraphMenuTimeout}, {5, 6, domain.ErrGraphMenuRetries}} {
		m := vmenu(map[string]domain.NodeID{"1": "b"})
		m.Menu.TimeoutSeconds, m.Menu.Retries = tc.timeout, tc.retries
		err := validator.Validate(context.Background(), newFakeRefs(), shareddomain.NewFlowID(), vgraph("m", vnodes{"m": m, "b": vhangup()}))
		requireRefusal(t, err, tc.cause, "m")
	}
}

// A reserved kind is refused as not yet available, naming the goto node.
func TestGraphValidator_ReservedKindRefused(t *testing.T) {
	g := vgraph("q", vnodes{"q": vgoto(domain.FlowDestQueue, "sales")})
	err := validator.Validate(context.Background(), newFakeRefs(), shareddomain.NewFlowID(), g)
	requireRefusal(t, err, domain.ErrDestinationKindNotAvailable, "q")
}

// Scenario "A reference to another tenant's object is refused as not
// found": a missing reference, a foreign one (absent from the tenant's
// scope) and a malformed one read the same, byte for byte, and never echo
// the reference.
func TestGraphValidator_MissingReferencesAreNotFoundWithoutEchoingTheRef(t *testing.T) {
	cases := []struct {
		name  string
		node  func(ref string) domain.Node
		ref   func() string
		cause error
	}{
		{name: "extension", node: func(ref string) domain.Node { return vgoto(domain.FlowDestExtension, ref) },
			ref: func() string { return shareddomain.NewExtensionID().String() }, cause: domain.ErrGraphExtensionNotFound},
		{name: "flow", node: func(ref string) domain.Node { return vgoto(domain.FlowDestFlow, ref) },
			ref: func() string { return shareddomain.NewFlowID().String() }, cause: domain.ErrGraphFlowNotFound},
		{name: "schedule", node: func(ref string) domain.Node {
			return domain.Node{Kind: domain.NodeSchedule, Schedule: &domain.ScheduleNode{ScheduleID: ref, Open: "bye", Closed: "bye"}}
		}, ref: uuid.NewString, cause: domain.ErrGraphScheduleNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			refuse := func(ref string) error {
				g := vgraph("target", vnodes{"target": tc.node(ref), "bye": vhangup()})
				if tc.name != "schedule" {
					delete(g.Nodes, "bye")
				}
				return validator.Validate(context.Background(), newFakeRefs(), shareddomain.NewFlowID(), g)
			}
			a, b := tc.ref(), tc.ref()
			errA, errB, errBad := refuse(a), refuse(b), refuse("not-an-id")
			requireRefusal(t, errA, tc.cause, "target")
			assert.Equal(t, errA.Error(), errB.Error(), "one refusal whatever the id")
			assert.Equal(t, errA.Error(), errBad.Error(), "a malformed id reads as not found")
			assert.NotContains(t, errA.Error(), a)
		})
	}
}

// A v1 row's synthetic UTC-window schedule is not a stored schedule and
// needs no lookup.
func TestGraphValidator_V1SyntheticScheduleNeedsNoLookup(t *testing.T) {
	ext := shareddomain.NewExtensionID()
	g, err := domain.ConvertV1(domain.FlowConfig{OpenExtensionID: &ext, BusinessStartMinute: 480, BusinessEndMinute: 1080})
	require.NoError(t, err)
	refs := newFakeRefs()
	refs.exts[ext] = true
	require.NoError(t, validator.Validate(context.Background(), refs, shareddomain.NewFlowID(), g))
}

// Scenario "An external destination obeys the outbound policy".
func TestGraphValidator_ExternalScreenedByTheOutboundPolicy(t *testing.T) {
	refs := newFakeRefs()
	refs.blocked = []string{"+44"}
	err := validator.Validate(context.Background(), refs, shareddomain.NewFlowID(),
		vgraph("out", vnodes{"out": vgoto(domain.FlowDestExternal, "+442071234567")}))
	requireRefusal(t, err, domain.ErrGraphExternalRefused, "out")

	require.NoError(t, validator.Validate(context.Background(), refs, shareddomain.NewFlowID(),
		vgraph("out", vnodes{"out": vgoto(domain.FlowDestExternal, "+237699000000")})))

	err = validator.Validate(context.Background(), refs, shareddomain.NewFlowID(),
		vgraph("out", vnodes{"out": vgoto(domain.FlowDestExternal, "0207")}))
	requireRefusal(t, err, domain.ErrDestinationRefInvalid, "out")
}

// Scenario "Too deep a menu is refused", counting flow hops (design D2,
// D6): the menus on the path to a goto flow add the entered flow's depth.
func TestGraphValidator_DepthCountsFlowHops(t *testing.T) {
	refs := newFakeRefs()
	three, two, inner := shareddomain.NewFlowID(), shareddomain.NewFlowID(), shareddomain.NewFlowID()
	refs.flows[three] = menuChain(3, vhangup())
	refs.flows[inner] = menuChain(2, vhangup())
	refs.flows[two] = menuChain(1, vgoto(domain.FlowDestFlow, inner.String())) // 1 + 2 = 3 deep

	for name, ref := range map[string]shareddomain.FlowID{"direct": three, "through a nested hop": two} {
		t.Run(name, func(t *testing.T) {
			err := validator.Validate(context.Background(), refs, shareddomain.NewFlowID(), menuChain(3, vgoto(domain.FlowDestFlow, ref.String())))
			requireRefusal(t, err, domain.ErrGraphTooDeep, "leaf")
			require.NoError(t, validator.Validate(context.Background(), refs, shareddomain.NewFlowID(), menuChain(2, vgoto(domain.FlowDestFlow, ref.String()))),
				"two here and three there is five")
		})
	}
}

// Design D2: a flow destination must not form a cycle, directly or
// through another flow.
func TestGraphValidator_FlowHopCycleRefused(t *testing.T) {
	self, other := shareddomain.NewFlowID(), shareddomain.NewFlowID()
	refs := newFakeRefs()
	refs.flows[self] = vgraph("bye", vnodes{"bye": vhangup()}) // the active revision being replaced
	refs.flows[other] = vgraph("back", vnodes{"back": vgoto(domain.FlowDestFlow, self.String())})

	err := validator.Validate(context.Background(), refs, self, vgraph("hop", vnodes{"hop": vgoto(domain.FlowDestFlow, self.String())}))
	requireRefusal(t, err, domain.ErrGraphFlowCycle, "hop")

	err = validator.Validate(context.Background(), refs, self, vgraph("hop", vnodes{"hop": vgoto(domain.FlowDestFlow, other.String())}))
	requireRefusal(t, err, domain.ErrGraphFlowCycle, "hop")
}

// A lookup that fails for another reason is not the author's fault: it is
// returned as is, not as invalid input.
func TestGraphValidator_LookupFailureIsNotInvalidInput(t *testing.T) {
	refs := newFakeRefs()
	refs.fail = errors.New("connection reset")
	err := validator.Validate(context.Background(), refs, shareddomain.NewFlowID(),
		vgraph("ext", vnodes{"ext": vgoto(domain.FlowDestExtension, shareddomain.NewExtensionID().String())}))
	require.ErrorIs(t, err, refs.fail)
	assert.NotErrorIs(t, err, ports.ErrInvalidInput)
}

// fork is a menu-free flow whose schedule branches to two gotos, both into
// next: a ladder of these doubles the paths at every layer.
func fork(next shareddomain.FlowID) domain.FlowGraph {
	return vgraph("s", vnodes{
		"s":      {Kind: domain.NodeSchedule, Schedule: &domain.ScheduleNode{ScheduleID: domain.V1ScheduleID(480, 1080), Open: "open", Closed: "closed"}},
		"open":   vgoto(domain.FlowDestFlow, next.String()),
		"closed": vgoto(domain.FlowDestFlow, next.String()),
	})
}

// ladder stores layers fork flows, each entering the next, the last one
// ending in bottom, and returns the top layer.
func ladder(refs *fakeRefs, layers int, bottom domain.FlowGraph) shareddomain.FlowID {
	next := shareddomain.NewFlowID()
	refs.flows[next] = bottom
	for range layers - 1 {
		id := shareddomain.NewFlowID()
		refs.flows[id] = fork(next)
		next = id
	}
	return next
}

// A ladder of flows with two hops per layer costs one lookup per distinct
// flow, not one per path: the entered depth is memoised per flow.
func TestGraphValidator_FlowLadderIsLookedUpOncePerFlow(t *testing.T) {
	const layers = 30
	refs := newFakeRefs()
	top := ladder(refs, layers, vgraph("bye", vnodes{"bye": vhangup()}))
	require.NoError(t, validator.Validate(context.Background(), refs, shareddomain.NewFlowID(), fork(top)))
	assert.LessOrEqual(t, refs.lookups, layers, "one lookup per distinct flow")

	refs = newFakeRefs()
	top = ladder(refs, layers, menuChain(domain.MaxMenuDepth, vhangup()))
	menu := vgraph("m", vnodes{"m": vmenu(map[string]domain.NodeID{"1": "a", "2": "b"}),
		"a": vgoto(domain.FlowDestFlow, top.String()), "b": vgoto(domain.FlowDestFlow, top.String())})
	err := validator.Validate(context.Background(), refs, shareddomain.NewFlowID(), menu)
	requireRefusal(t, err, domain.ErrGraphTooDeep, "a") // one menu here, five at the bottom
	assert.LessOrEqual(t, refs.lookups, layers, "one lookup per distinct flow")
}

// A graph whose flow hops need more lookups than the budget is refused as
// too deep, naming the goto, without walking the rest.
func TestGraphValidator_FlowLookupBudgetRefusesTooDeep(t *testing.T) {
	refs := newFakeRefs()
	top := ladder(refs, ivrflow.MaxFlowLookups+10, vgraph("bye", vnodes{"bye": vhangup()}))
	err := validator.Validate(context.Background(), refs, shareddomain.NewFlowID(), vgraph("hop", vnodes{"hop": vgoto(domain.FlowDestFlow, top.String())}))
	requireRefusal(t, err, domain.ErrGraphTooDeep, "hop")
	assert.LessOrEqual(t, refs.lookups, ivrflow.MaxFlowLookups+1)
}

// pbx-queues task 2.4 (design D3): with the queue kind enabled, a goto
// into a missing (or another tenant's) queue is "not found" and a
// disabled one is refused, each naming the node; an enabled queue at any
// priority is accepted, and a lookup failure is not the author's fault.
func TestGraphValidator_QueueMissingOrDisabledRefused(t *testing.T) {
	reg := domain.NewDestinationRegistry()
	reg.Enable(domain.FlowDestQueue)
	v := ivrflow.NewGraphValidator(reg)
	refs := newFakeRefs()
	open, closed := uuid.New(), uuid.New()
	refs.queues[open], refs.queues[closed] = true, false
	into := func(id uuid.UUID, priority int) domain.FlowGraph {
		return vgraph("q", vnodes{"q": vgoto(domain.FlowDestQueue, domain.QueueRef{QueueID: id, Priority: priority}.String())})
	}
	ctx := context.Background()
	require.NoError(t, v.Validate(ctx, refs, shareddomain.NewFlowID(), into(open, 9)))
	missing := uuid.New()
	err := v.Validate(ctx, refs, shareddomain.NewFlowID(), into(missing, 0))
	requireRefusal(t, err, domain.ErrGraphQueueNotFound, "q")
	assert.NotContains(t, err.Error(), missing.String())
	requireRefusal(t, v.Validate(ctx, refs, shareddomain.NewFlowID(), into(closed, 0)), domain.ErrGraphQueueDisabled, "q")
	bad := vgraph("q", vnodes{"q": vgoto(domain.FlowDestQueue, `{"queue_id":"x"}`)})
	requireRefusal(t, v.Validate(ctx, refs, shareddomain.NewFlowID(), bad), domain.ErrDestinationRefInvalid, "q")

	refs.fail = errors.New("database down")
	err = v.Validate(ctx, refs, shareddomain.NewFlowID(), into(open, 0))
	require.Error(t, err)
	assert.NotErrorIs(t, err, ports.ErrInvalidInput)
}

// pbx-queues design D3: a queue's destination gets the goto's
// cross-aggregate checks, each refusal returned as its cause.
func TestCheckQueueDestination_SameChecksAsAGoto(t *testing.T) {
	refs := newFakeRefs()
	ext, flow, open, closed := shareddomain.NewExtensionID(), shareddomain.NewFlowID(), uuid.New(), uuid.New()
	refs.exts[ext] = true
	refs.flows[flow] = vgraph("bye", vnodes{"bye": vhangup()})
	refs.queues[open], refs.queues[closed] = true, false
	refs.blocked = []string{"+44"}
	ctx := context.Background()
	q := func(id uuid.UUID) domain.FlowDestination {
		return domain.FlowDestination{Kind: domain.FlowDestQueue, Ref: domain.QueueRef{QueueID: id}.String()}
	}
	for _, d := range []domain.FlowDestination{
		{Kind: domain.FlowDestExtension, Ref: ext.String()},
		{Kind: domain.FlowDestFlow, Ref: flow.String()},
		{Kind: domain.FlowDestExternal, Ref: "+237670000000"},
		{Kind: domain.FlowDestHangup},
		q(open),
	} {
		assert.NoError(t, ivrflow.CheckQueueDestination(ctx, refs, d), string(d.Kind))
	}
	for cause, d := range map[error]domain.FlowDestination{
		domain.ErrGraphExtensionNotFound: {Kind: domain.FlowDestExtension, Ref: shareddomain.NewExtensionID().String()},
		domain.ErrGraphFlowNotFound:      {Kind: domain.FlowDestFlow, Ref: shareddomain.NewFlowID().String()},
		domain.ErrGraphExternalRefused:   {Kind: domain.FlowDestExternal, Ref: "+442079460000"},
		domain.ErrGraphQueueNotFound:     q(uuid.New()),
		domain.ErrGraphQueueDisabled:     q(closed),
	} {
		assert.ErrorIs(t, ivrflow.CheckQueueDestination(ctx, refs, d), cause)
	}
	assert.ErrorIs(t, ivrflow.CheckQueueDestination(ctx, refs, domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: "x"}), domain.ErrGraphExtensionNotFound)
	assert.ErrorIs(t, ivrflow.CheckQueueDestination(ctx, refs, domain.FlowDestination{Kind: domain.FlowDestFlow, Ref: "x"}), domain.ErrGraphFlowNotFound)
	refs.fail = errors.New("database down")
	err := ivrflow.CheckQueueDestination(ctx, refs, q(open))
	require.Error(t, err)
	assert.NotErrorIs(t, err, domain.ErrGraphQueueNotFound)
	assert.Error(t, ivrflow.CheckQueueDestination(ctx, refs, domain.FlowDestination{Kind: domain.FlowDestExternal, Ref: "+237670000000"}))
}

// pbx-voicemail 3.4 (design D3): with the voicemail kind enabled, a goto
// or queue destination into a missing (or other tenant's) mailbox is
// refused as not found without echoing the id, and a disabled mailbox is
// refused as disabled; an enabled mailbox is accepted.
func TestGraphValidator_MailboxMissingOrDisabledRefused(t *testing.T) {
	reg := domain.NewDestinationRegistry()
	reg.Enable(domain.FlowDestVoicemail)
	v := ivrflow.NewGraphValidator(reg)
	refs := newFakeRefs()
	open, closed := uuid.New(), uuid.New()
	refs.mailboxes[open], refs.mailboxes[closed] = true, false
	into := func(id uuid.UUID) domain.FlowGraph {
		return vgraph("vm", vnodes{"vm": vgoto(domain.FlowDestVoicemail, domain.VoicemailRef{MailboxID: id}.String())})
	}
	vmDest := func(id uuid.UUID) domain.FlowDestination {
		return domain.FlowDestination{Kind: domain.FlowDestVoicemail, Ref: domain.VoicemailRef{MailboxID: id}.String()}
	}
	ctx := context.Background()
	require.NoError(t, v.Validate(ctx, refs, shareddomain.NewFlowID(), into(open)))
	require.NoError(t, ivrflow.CheckQueueDestination(ctx, refs, vmDest(open)))

	missing := uuid.New()
	err := v.Validate(ctx, refs, shareddomain.NewFlowID(), into(missing))
	requireRefusal(t, err, domain.ErrGraphMailboxNotFound, "vm")
	assert.NotContains(t, err.Error(), missing.String())
	assert.ErrorIs(t, ivrflow.CheckQueueDestination(ctx, refs, vmDest(missing)), domain.ErrGraphMailboxNotFound)

	requireRefusal(t, v.Validate(ctx, refs, shareddomain.NewFlowID(), into(closed)), domain.ErrGraphMailboxDisabled, "vm")
	assert.ErrorIs(t, ivrflow.CheckQueueDestination(ctx, refs, vmDest(closed)), domain.ErrGraphMailboxDisabled)

	bad := vgraph("vm", vnodes{"vm": vgoto(domain.FlowDestVoicemail, `{"mailbox_id":"nope"}`)})
	requireRefusal(t, v.Validate(ctx, refs, shareddomain.NewFlowID(), bad), domain.ErrDestinationRefInvalid, "vm")

	refs.fail = errors.New("database down")
	err = v.Validate(ctx, refs, shareddomain.NewFlowID(), into(open))
	require.Error(t, err)
	assert.NotErrorIs(t, err, ports.ErrInvalidInput)
}

// ivr-menu-shortcuts 1.3: GraphValidator validates direct_dial_allow even when
// direct_dial is false, naming the offending menu node.
func TestGraphValidator_DirectDialAllowValidatedEvenWhenDisabled(t *testing.T) {
	refs := newFakeRefs()
	self := shareddomain.NewFlowID()
	menuGraph := func(direct bool, allow []string) domain.FlowGraph {
		return vgraph("main", vnodes{
			"main": {Kind: domain.NodeMenu, Menu: &domain.MenuNode{
				Prompt: "sound:main", TimeoutSeconds: 5, Retries: 1,
				DirectDial: direct, DirectDialAllow: allow,
				Options: map[string]domain.NodeID{"1": "bye"},
			}},
			"bye": vhangup(),
		})
	}

	require.NoError(t, validator.Validate(context.Background(), refs, self, menuGraph(false, []string{"100", "0200-0299"})))
	require.NoError(t, validator.Validate(context.Background(), refs, self, menuGraph(true, nil)))

	for _, bad := range [][]string{
		{" 100"},
		{"300-200"},
		{"90-110"},
		{"abc"},
	} {
		err := validator.Validate(context.Background(), refs, self, menuGraph(false, bad))
		require.ErrorIs(t, err, domain.ErrGraphDirectDialAllow)
		var ge *domain.GraphError
		require.ErrorAs(t, err, &ge)
		assert.Equal(t, domain.NodeID("main"), ge.Node)
	}
}
