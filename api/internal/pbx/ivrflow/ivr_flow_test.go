package ivrflow_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ivrflow"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// The pbx side of the IVR session seam (design D3, task 1.5). Telephony
// cannot import pbx-core (HLD 04 §10.1), so a pinned revision reaches the
// session as telephonyports.IVRFlow: pbx wraps the revision's graph, its
// calendar and a call-time resolver, and steps domain.Step in the session's
// terms. These tests pin that translation; the telephony tests drive the
// session over the same port with a scripted flow.

var ivrNow = time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC) // inside 08:00-18:00 UTC

func v1MenuFlow(t *testing.T, resolve ivrflow.IVRResolver) (telephonyports.IVRFlow, shareddomain.ExtensionID, shareddomain.ExtensionID) {
	t.Helper()
	open, noInput := shareddomain.NewExtensionID(), shareddomain.NewExtensionID()
	g, err := domain.ConvertV1(domain.FlowConfig{
		OpenExtensionID: &open, BusinessStartMinute: 480, BusinessEndMinute: 1080,
		Prompt: "sound:welcome", Menu: map[string]shareddomain.ExtensionID{"1": open},
		MenuTimeoutSeconds: 7, NoInputExtensionID: &noInput,
	})
	require.NoError(t, err)
	cal := domain.FlowCalendar{IsHoliday: func(time.Time) bool { return false }}
	return ivrflow.NewIVRFlow(g, domain.FlowLookups{Calendar: cal}, resolve), open, noInput
}

// Scenario "Open hours ring the open destination" / "A digit routes the
// caller": a converted v1 menu, stepped through the adapter, gives the
// session the same commands domain.Step gives, in telephony's vocabulary.
func TestIVRFlow_StepsTheInterpreterInTheSessionsTerms(t *testing.T) {
	flow, open, noInput := v1MenuFlow(t, nil)

	node, _, cmds := flow.Step(flow.Entry(), 0, telephonyports.IVREvent{Kind: telephonyports.IVREventEntered}, ivrNow)
	assert.Equal(t, []telephonyports.IVRCommand{
		{Kind: telephonyports.IVRCommandAnswer},
		{Kind: telephonyports.IVRCommandPlay, Prompt: "sound:welcome"},
	}, cmds, "a menu answers and plays")
	menu := node

	_, _, cmds = flow.Step(menu, 0, telephonyports.IVREvent{Kind: telephonyports.IVREventPlaybackFinished}, ivrNow)
	assert.Equal(t, []telephonyports.IVRCommand{
		{Kind: telephonyports.IVRCommandStartTimer, Timeout: 7 * time.Second},
	}, cmds, "the menu's timer starts when its prompt finishes")

	_, _, cmds = flow.Step(menu, 0, telephonyports.IVREvent{Kind: telephonyports.IVREventDigit, Digit: "1"}, ivrNow)
	assert.Equal(t, []telephonyports.IVRCommand{
		{Kind: telephonyports.IVRCommandStopPlayback},
		{Kind: telephonyports.IVRCommandRoute, Target: telephonyports.IVRTarget{Kind: string(domain.FlowDestExtension), Ref: open.String()}},
	}, cmds)

	_, _, cmds = flow.Step(menu, 0, telephonyports.IVREvent{Kind: telephonyports.IVREventTimeout}, ivrNow)
	assert.Equal(t, []telephonyports.IVRCommand{
		{Kind: telephonyports.IVRCommandStopPlayback},
		{Kind: telephonyports.IVRCommandRoute, Target: telephonyports.IVRTarget{Kind: string(domain.FlowDestExtension), Ref: noInput.String()}},
	}, cmds, "no input takes the no-input fallback")

	_, _, cmds = flow.Step(menu, 0, telephonyports.IVREvent{Kind: telephonyports.IVREventDigit, Digit: "9"}, ivrNow)
	assert.Equal(t, []telephonyports.IVRCommand{
		{Kind: telephonyports.IVRCommandStopPlayback},
		{Kind: telephonyports.IVRCommandHangup, Reason: domain.ReasonIVRInvalidInput},
	}, cmds, "an invalid key without a fallback ends the call with its reason")

	_, _, cmds = flow.Step(menu, 0, telephonyports.IVREvent{Kind: telephonyports.IVREventPlaybackFailed}, ivrNow)
	assert.Equal(t, []telephonyports.IVRCommand{{Kind: telephonyports.IVRCommandHangup, Reason: domain.ReasonIVRPromptFailed}}, cmds)
}

// Scenario "A branch that cannot be routed at call time ends the call with
// a reason": the session reports a failed resolution as RouteFailed and the
// adapter answers ivr_unroutable.
func TestIVRFlow_RouteFailedHangsUpUnroutable(t *testing.T) {
	flow, open, _ := v1MenuFlow(t, nil)
	node, _, _ := flow.Step(flow.Entry(), 0, telephonyports.IVREvent{Kind: telephonyports.IVREventEntered}, ivrNow)
	gotoNode, _, _ := flow.Step(node, 0, telephonyports.IVREvent{Kind: telephonyports.IVREventDigit, Digit: "1"}, ivrNow)
	require.NotEqual(t, node, gotoNode, "the call is at the goto node for %s", open)

	_, _, cmds := flow.Step(gotoNode, 0, telephonyports.IVREvent{Kind: telephonyports.IVREventRouteFailed}, ivrNow)
	assert.Equal(t, []telephonyports.IVRCommand{{Kind: telephonyports.IVRCommandHangup, Reason: domain.ReasonIVRUnroutable}}, cmds)
}

// Scenario "A closed flow with no destination refuses" (D3 as built): a v1
// row with no closed extension, entered outside hours, hangs up
// ivr_unroutable in the session rather than being refused by the router.
func TestIVRFlow_ClosedWithoutDestinationHangsUpUnroutable(t *testing.T) {
	open := shareddomain.NewExtensionID()
	g, err := domain.ConvertV1(domain.FlowConfig{OpenExtensionID: &open, BusinessStartMinute: 480, BusinessEndMinute: 1080})
	require.NoError(t, err)
	flow := ivrflow.NewIVRFlow(g, domain.FlowLookups{Calendar: domain.FlowCalendar{}}, nil)
	closedHours := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)

	_, _, cmds := flow.Step(flow.Entry(), 0, telephonyports.IVREvent{Kind: telephonyports.IVREventEntered}, closedHours)
	assert.Equal(t, []telephonyports.IVRCommand{{Kind: telephonyports.IVRCommandHangup, Reason: domain.ReasonIVRUnroutable}}, cmds)
}

// Resolve hands the route target back to pbx as the domain destination it
// came from, at call time, so a target deleted after publish fails here.
func TestIVRFlow_ResolveTranslatesTheTargetAtCallTime(t *testing.T) {
	ext := shareddomain.NewExtensionID()
	var asked []domain.FlowDestination
	want := telephonyports.IVRResolution{Destination: &telephonyports.IVRDestination{EndpointURI: "PJSIP/e_x", ExtensionID: &ext}}
	gone := errors.New("extension deleted")
	flow, _, _ := v1MenuFlow(t, func(_ context.Context, d domain.FlowDestination) (telephonyports.IVRResolution, error) {
		asked = append(asked, d)
		if d.Ref == ext.String() {
			return want, nil
		}
		return telephonyports.IVRResolution{}, gone
	})

	got, err := flow.Resolve(context.Background(), telephonyports.IVRTarget{Kind: "extension", Ref: ext.String()})
	require.NoError(t, err)
	assert.Equal(t, want, got)
	_, err = flow.Resolve(context.Background(), telephonyports.IVRTarget{Kind: "extension", Ref: "missing"})
	require.ErrorIs(t, err, gone)
	assert.Equal(t, []domain.FlowDestination{
		{Kind: domain.FlowDestExtension, Ref: ext.String()},
		{Kind: domain.FlowDestExtension, Ref: "missing"},
	}, asked)
}

// Task 4.1, scenario "The menu re-prompts before falling back": the adapter
// hands the session's attempts count to domain.Step and returns the new one,
// so the session can hold it (design D3) without knowing the menu.
func TestIVRFlow_StepThreadsTheAttemptsCount(t *testing.T) {
	g := domain.FlowGraph{SchemaVersion: 2, Entry: "main", Nodes: map[domain.NodeID]domain.Node{
		"main": {Kind: domain.NodeMenu, Menu: &domain.MenuNode{
			Prompt: "sound:welcome", TimeoutSeconds: 4, Retries: 1, NoInput: "op"}},
		"op": {Kind: domain.NodeGoto, Goto: &domain.GotoNode{
			Destination: domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: "e-op"}}},
	}}
	flow := ivrflow.NewIVRFlow(g, domain.FlowLookups{Calendar: domain.FlowCalendar{IsHoliday: func(time.Time) bool { return false }}}, nil)
	timeout := telephonyports.IVREvent{Kind: telephonyports.IVREventTimeout}

	node, attempts, cmds := flow.Step("main", 0, timeout, ivrNow)
	assert.Equal(t, "main", node)
	assert.Equal(t, 1, attempts)
	assert.Equal(t, []telephonyports.IVRCommand{
		{Kind: telephonyports.IVRCommandStopPlayback},
		{Kind: telephonyports.IVRCommandPlay, Prompt: "sound:welcome"},
	}, cmds, "a timeout with a retry left replays the prompt (its timer restarts when it finishes)")

	node, attempts, cmds = flow.Step(node, attempts, timeout, ivrNow)
	assert.Equal(t, "op", node)
	assert.Equal(t, 0, attempts)
	assert.Equal(t, []telephonyports.IVRCommand{
		{Kind: telephonyports.IVRCommandStopPlayback},
		{Kind: telephonyports.IVRCommandRoute, Target: telephonyports.IVRTarget{Kind: string(domain.FlowDestExtension), Ref: "e-op"}},
	}, cmds, "the last retry used, no input takes its fallback")
}

// ivr-caller-feedback 1.1, design D1: an invalid-key re-prompt reaches the
// session as one Play carrying the announcement, so the session plays it
// before the prompt in the same playback.
func TestIVRFlow_InvalidKeyRepromptCarriesTheAnnouncement(t *testing.T) {
	g := domain.FlowGraph{SchemaVersion: 2, Entry: "main", Nodes: map[domain.NodeID]domain.Node{
		"main": {Kind: domain.NodeMenu, Menu: &domain.MenuNode{
			Prompt: "sound:welcome", TimeoutSeconds: 4, Retries: 1, Options: map[string]domain.NodeID{"1": "op"}}},
		"op": {Kind: domain.NodeGoto, Goto: &domain.GotoNode{
			Destination: domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: "e-op"}}},
	}}
	flow := ivrflow.NewIVRFlow(g, domain.FlowLookups{Calendar: domain.FlowCalendar{}}, nil)

	_, attempts, cmds := flow.Step("main", 0, telephonyports.IVREvent{Kind: telephonyports.IVREventDigit, Digit: "9"}, ivrNow)
	assert.Equal(t, 1, attempts)
	assert.Equal(t, []telephonyports.IVRCommand{
		{Kind: telephonyports.IVRCommandStopPlayback},
		{Kind: telephonyports.IVRCommandPlay, Announce: domain.AnnounceInvalidOption, Prompt: "sound:welcome"},
	}, cmds)
}

// Task 4.2, design D8: the adapter steps a direct-dial menu against the
// tenant's numbers it was built with, hands the collected digits to
// domain.Step and back out as a collect with its inter-digit timer, and
// routes the dialled number as an extension_number target.
func TestIVRFlow_StepThreadsDirectDialDigits(t *testing.T) {
	g := domain.FlowGraph{SchemaVersion: 2, Entry: "main", Nodes: map[domain.NodeID]domain.Node{
		"main": {Kind: domain.NodeMenu, Menu: &domain.MenuNode{
			Prompt: "sound:welcome", TimeoutSeconds: 4, Retries: 1, DirectDial: true, Options: map[string]domain.NodeID{"1": "op"}}},
		"op": {Kind: domain.NodeGoto, Goto: &domain.GotoNode{
			Destination: domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: "e-op"}}},
	}}
	lookups := domain.FlowLookups{Calendar: domain.FlowCalendar{}, Directory: domain.ExtensionNumbers{"150", "201"}}
	flow := ivrflow.NewIVRFlow(g, lookups, nil)
	stop := telephonyports.IVRCommand{Kind: telephonyports.IVRCommandStopPlayback}
	digit := func(collected, k string) telephonyports.IVREvent {
		return telephonyports.IVREvent{Kind: telephonyports.IVREventDigit, Digit: k, Collected: collected}
	}

	node, attempts, cmds := flow.Step("main", 0, digit("", "2"), ivrNow)
	assert.Equal(t, "main", node)
	assert.Equal(t, 0, attempts)
	assert.Equal(t, []telephonyports.IVRCommand{stop,
		{Kind: telephonyports.IVRCommandCollect, Digits: "2", Timeout: 2 * time.Second},
	}, cmds, "a key an extension starts with is collected, with the inter-digit timer")

	_, _, cmds = flow.Step("main", 0, digit("20", "1"), ivrNow)
	assert.Equal(t, []telephonyports.IVRCommand{stop,
		{Kind: telephonyports.IVRCommandRoute, Target: telephonyports.IVRTarget{Kind: "extension_number", Ref: "201"}},
	}, cmds, "the collected digits come back in and the full number is routed")

	node, _, cmds = flow.Step("main", 0, telephonyports.IVREvent{Kind: telephonyports.IVREventInterDigitTimeout, Collected: "1"}, ivrNow)
	assert.Equal(t, "op", node, "a lone option key that starts 150 is taken when the inter-digit timer fires")
	assert.Equal(t, []telephonyports.IVRCommand{stop,
		{Kind: telephonyports.IVRCommandRoute, Target: telephonyports.IVRTarget{Kind: string(domain.FlowDestExtension), Ref: "e-op"}},
	}, cmds)

	node, attempts, _ = flow.Step("main", 0, telephonyports.IVREvent{Kind: telephonyports.IVREventRouteFailed}, ivrNow)
	assert.Equal(t, "main", node)
	assert.Equal(t, 1, attempts, "an unknown number is invalid input against the retries")
}

// Scenario "A menu option enters a queue" (task 3.4): a goto queue is
// resolved by joining the call (QueueService.Join); a joined caller is the
// Queue branch the session holds, a join sent elsewhere resolves that
// destination like any goto, and a refusal ends the call with its reason.
func TestIVRFlow_ResolveQueueJoinsAndReturnsQueueBranch(t *testing.T) {
	queueID, entry := uuid.New(), uuid.New()
	d := domain.FlowDestination{Kind: domain.FlowDestQueue, Ref: domain.QueueRef{QueueID: queueID, Priority: 4}.String()}
	ext := shareddomain.NewExtensionID()
	elsewhere := domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: ext.String()}
	rung := telephonyports.IVRResolution{Destination: &telephonyports.IVRDestination{EndpointURI: "PJSIP/e_x", ExtensionID: &ext}}
	var resolved []domain.FlowDestination
	resolve := func(_ context.Context, d domain.FlowDestination) (telephonyports.IVRResolution, error) {
		resolved = append(resolved, d)
		return rung, nil
	}
	joinWith := func(res ports.QueueJoinResult, err error, asked *[]domain.QueueRef) ivrflow.QueueJoiner {
		return func(_ context.Context, ref domain.QueueRef) (ports.QueueJoinResult, error) {
			*asked = append(*asked, ref)
			return res, err
		}
	}

	var asked []domain.QueueRef
	got, err := ivrflow.ResolveQueue(context.Background(), d, joinWith(ports.QueueJoinResult{
		Joined: &ports.QueueJoined{EntryID: entry, JoinPrompt: "sound:welcome-queue", MOHClass: "default"},
	}, nil, &asked), resolve)
	require.NoError(t, err)
	assert.Equal(t, []domain.QueueRef{{QueueID: queueID, Priority: 4}}, asked, "the ref's queue and priority are joined")
	assert.Equal(t, telephonyports.IVRResolution{Queue: &telephonyports.IVRQueueJoin{
		EntryID: telephonyports.QueueEntryID(entry), JoinPrompt: "sound:welcome-queue", MOHClass: "default",
	}}, got)
	assert.Empty(t, resolved, "a joined caller resolves nothing else")

	got, err = ivrflow.ResolveQueue(context.Background(), d, joinWith(ports.QueueJoinResult{Next: &elsewhere}, nil, &asked), resolve)
	require.NoError(t, err)
	assert.Equal(t, rung, got, "a join sent elsewhere resolves that destination")
	assert.Equal(t, []domain.FlowDestination{elsewhere}, resolved)

	got, err = ivrflow.ResolveQueue(context.Background(), d, joinWith(ports.QueueJoinResult{
		Next: &domain.FlowDestination{Kind: domain.FlowDestHangup, Ref: "queue_closed"}}, nil, &asked), resolve)
	require.NoError(t, err)
	assert.Equal(t, telephonyports.IVRResolution{Refused: "queue_closed"}, got, "a hangup destination ends the call with its reason")
	got, err = ivrflow.ResolveQueue(context.Background(), d, joinWith(ports.QueueJoinResult{
		Next: &domain.FlowDestination{Kind: domain.FlowDestHangup}}, nil, &asked), resolve)
	require.NoError(t, err)
	assert.Equal(t, telephonyports.IVRResolution{Refused: domain.ReasonIVRHangup}, got)
	assert.Equal(t, []domain.FlowDestination{elsewhere}, resolved, "a hangup is not resolved further")

	got, err = ivrflow.ResolveQueue(context.Background(), d, joinWith(ports.QueueJoinResult{Refused: ports.RefusedQueueLoop}, nil, &asked), resolve)
	require.NoError(t, err)
	assert.Equal(t, telephonyports.IVRResolution{Refused: ports.RefusedQueueLoop}, got)

	gone := errors.New("queue disabled")
	_, err = ivrflow.ResolveQueue(context.Background(), d, joinWith(ports.QueueJoinResult{}, gone, &asked), resolve)
	require.ErrorIs(t, err, gone, "a failed join is a failed resolution: the flow takes RouteFailed")

	_, err = ivrflow.ResolveQueue(context.Background(), d, joinWith(ports.QueueJoinResult{}, nil, &asked), resolve)
	require.Error(t, err, "an empty join result is never an empty route")

	before := len(asked)
	_, err = ivrflow.ResolveQueue(context.Background(), domain.FlowDestination{Kind: domain.FlowDestQueue, Ref: "not json"},
		joinWith(ports.QueueJoinResult{}, nil, &asked), resolve)
	require.ErrorIs(t, err, domain.ErrDestinationRefInvalid)
	assert.Len(t, asked, before, "a bad ref joins nothing")

	_, err = ivrflow.ResolveQueue(context.Background(), d, nil, resolve)
	require.Error(t, err, "a service without queues cannot join")
}

// Scenario "A full queue with no full destination gives busy" (task 4.3):
// the join's busy refusal resolves to Refused queue_full with Busy, so the
// session refuses SIP 486 before answer (task 4.2, design D6).
func TestIVRFlow_ResolveQueueFullRefusalIsBusy(t *testing.T) {
	d := domain.FlowDestination{Kind: domain.FlowDestQueue, Ref: domain.QueueRef{QueueID: uuid.New()}.String()}
	join := func(context.Context, domain.QueueRef) (ports.QueueJoinResult, error) {
		return ports.QueueJoinResult{Refused: ports.RefusedQueueFull, Busy: true}, nil
	}
	got, err := ivrflow.ResolveQueue(context.Background(), d, join, nil)
	require.NoError(t, err)
	assert.Equal(t, telephonyports.IVRResolution{Refused: "queue_full", Busy: true}, got)
}
