package application_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

// Task 4.2, design D8: the session's half of direct dial. The interpreter
// decides what a key does; the session holds the digits collected so far
// (handed out by IVRCommandCollect), hands them back with the next key
// (IVREvent.Collected), runs the inter-digit timer the collect asked for
// and, when it fires, steps IVREventInterDigitTimeout with the digits.
// The dialled number is resolved at call time through IVRFlow.Resolve
// (pbx looks it up under the tenant's RLS scope); a number that is not
// there is stepped as RouteFailed, which the menu treats as invalid input.

// directDialFlow is a menu with direct dial over three-digit extension
// numbers. Its no-input timer is a minute, so only the inter-digit timer
// can fire within a test.
func directDialFlow(dir *fakeDirectory, interDigit time.Duration) *scriptedFlow {
	f := menuFlow(dir, "sound:welcome", time.Minute, nil)
	f.directDial, f.interDigit = 3, interDigit
	return f
}

func keys(t *testing.T, h *harness, digits ...string) {
	t.Helper()
	for _, d := range digits {
		require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", d))
	}
}

func digitEvents(f *scriptedFlow) []ports.IVREvent {
	var out []ports.IVREvent
	for _, ev := range f.seen() {
		if ev.Kind == ports.IVREventDigit {
			out = append(out, ev)
		}
	}
	return out
}

// Spec scenario "Direct dial reaches an extension".
func TestCallArrived_IVRDirectDialRingsExtension(t *testing.T) {
	dir := newFakeDirectory()
	dir.addNumber("201", "PJSIP/1201")
	flow := directDialFlow(dir, time.Minute)
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	keys(t, h, "2", "0")
	assert.Empty(t, h.mediaGW.originated(), "nothing rings while the number is being keyed")
	assert.False(t, h.mediaGW.released("chan-arriving"))
	keys(t, h, "1")

	require.Len(t, h.mediaGW.originated(), 1)
	assert.Equal(t, "PJSIP/1201", h.mediaGW.originated()[0].EndpointURI)
	assert.Contains(t, dir.resolvedTargets(), ports.IVRTarget{Kind: "extension_number", Ref: "201"},
		"the dialled number is resolved at call time")
	assert.Equal(t, []ports.IVREvent{
		{Kind: ports.IVREventDigit, Digit: "2"},
		{Kind: ports.IVREventDigit, Digit: "0", Collected: "2"},
		{Kind: ports.IVREventDigit, Digit: "1", Collected: "20"},
	}, digitEvents(flow), "each key carries the digits collected before it")
	assert.Equal(t, welcomes(1), h.mediaGW.prompts(), "collecting never replays the prompt")
	assert.Equal(t, []int{0, 0, 0, 0}, flow.attemptsSeen(), "collecting is not an attempt")
}

// D8: the inter-digit timeout (the collect's own timer, not the menu's
// no-input timer) ends the number and hands the collected digits back.
func TestCallArrived_IVRDirectDialInterDigitTimeoutEndsTheNumber(t *testing.T) {
	dir := newFakeDirectory()
	dir.addNumber("20", "PJSIP/1020")
	flow := directDialFlow(dir, 30*time.Millisecond)
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	keys(t, h, "2", "0")
	require.Eventually(t, func() bool { return len(h.mediaGW.originated()) == 1 }, 2*time.Second, 5*time.Millisecond,
		"the inter-digit timer ends the number")
	assert.Equal(t, "PJSIP/1020", h.mediaGW.originated()[0].EndpointURI)
	assert.Contains(t, flow.seen(), ports.IVREvent{Kind: ports.IVREventInterDigitTimeout, Collected: "20"})
	assert.NotContains(t, flow.seen(), ports.IVREvent{Kind: ports.IVREventTimeout}, "the menu's no-input timer was replaced")
}

// D8: # ends the number at once, without waiting for the timer.
func TestCallArrived_IVRDirectDialHashEndsTheNumber(t *testing.T) {
	dir := newFakeDirectory()
	dir.addNumber("20", "PJSIP/1020")
	flow := directDialFlow(dir, time.Minute)
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	keys(t, h, "2", "0", "#")
	require.Len(t, h.mediaGW.originated(), 1)
	assert.Equal(t, "PJSIP/1020", h.mediaGW.originated()[0].EndpointURI)
	assert.Equal(t, ports.IVREvent{Kind: ports.IVREventDigit, Digit: "#", Collected: "20"}, digitEvents(flow)[2])
}

// D8: an unknown number takes invalid. The number is resolved at call
// time; one that is not the tenant's (absent, or another tenant's under
// RLS) is stepped as RouteFailed at the menu.
func TestCallArrived_IVRDirectDialUnknownNumberTakesInvalid(t *testing.T) {
	t.Run("re-prompts with a fresh number, then falls back", func(t *testing.T) {
		dir := newFakeDirectory()
		fallback := dir.addExtension("PJSIP/1002")
		flow := directDialFlow(dir, time.Minute)
		flow.invalid, flow.retries = &fallback, 1
		h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
		arriveTestCall(t, h, shareddomain.NewTenantID().String())

		keys(t, h, "9", "9", "9")
		assert.Empty(t, h.mediaGW.originated(), "an unknown number rings nothing")
		assert.False(t, h.mediaGW.released("chan-arriving"), "it re-prompts while a retry remains")
		assert.Equal(t, welcomes(2), h.mediaGW.prompts())
		events := flow.seen()
		require.NotEmpty(t, events)
		assert.Equal(t, ports.IVREventRouteFailed, events[len(events)-1].Kind)

		keys(t, h, "2")
		got := digitEvents(flow)
		assert.Equal(t, ports.IVREvent{Kind: ports.IVREventDigit, Digit: "2"}, got[len(got)-1],
			"the re-prompt starts a fresh number")
		keys(t, h, "9", "9")
		require.Len(t, h.mediaGW.originated(), 1, "the second unknown number uses up the retry")
		assert.Equal(t, "PJSIP/1002", h.mediaGW.originated()[0].EndpointURI)
	})
	t.Run("without an invalid branch ends ivr_invalid_input", func(t *testing.T) {
		dir := newFakeDirectory()
		dir.addNumber("201", "PJSIP/1201")
		flow := directDialFlow(dir, time.Minute)
		h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
		arriveTestCall(t, h, shareddomain.NewTenantID().String())

		keys(t, h, "2", "0", "2")
		assert.Empty(t, h.mediaGW.originated())
		assert.True(t, h.mediaGW.released("chan-arriving"))
		call := lastSavedCall(t, h)
		assert.Equal(t, domain.CallTerminated, call.State)
		assert.Equal(t, "ivr_invalid_input", call.TerminationReason)
	})
}

// From the 4.1 review: a menu's prompt finishing between re-prompts
// neither counts nor clears an attempt, so the retries still run out on
// schedule.
func TestIVRPlaybackFinished_BetweenRepromptsLeavesAttemptsUnchanged(t *testing.T) {
	dir := newFakeDirectory()
	fallback := dir.addExtension("PJSIP/1002")
	flow := menuFlow(dir, "sound:welcome", time.Minute, nil)
	flow.invalid, flow.retries = &fallback, 2
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	keys(t, h, "9")
	require.Equal(t, welcomes(2), h.mediaGW.prompts(), "the first invalid key re-prompts")
	require.NoError(t, h.svc.IVRPlaybackFinished(context.Background(), "chan-arriving", "pb-1"),
		"the re-prompt finishes playing")
	keys(t, h, "9")
	assert.Empty(t, h.mediaGW.originated(), "the second invalid key still re-prompts")
	assert.Equal(t, welcomes(3), h.mediaGW.prompts())
	keys(t, h, "9")
	require.Len(t, h.mediaGW.originated(), 1, "the third uses up the retries")
	assert.Equal(t, "PJSIP/1002", h.mediaGW.originated()[0].EndpointURI)
	assert.Equal(t, []int{0, 0, 1, 1, 2}, flow.attemptsSeen(),
		"entered, key, the finish (count 1), then the keys carry 1 and 2")
}
