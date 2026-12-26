package application_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/ports"
)

// ivr-caller-feedback task 1.5: a menu's no-input timer starts when its
// prompt finishes, not when it starts. The session arms the timer the
// interpreter asks for on PlaybackFinished; an early finish is buffered
// (3.2) and still arms it; a prompt that never reports finished is bounded.

func noInputMenu(t *testing.T, timeout time.Duration) (*scriptedFlow, *harness) {
	t.Helper()
	dir := newFakeDirectory()
	fallback := dir.addExtension("PJSIP/1005")
	flow := menuFlow(dir, "sound:welcome", timeout, nil)
	flow.noInput = &fallback
	return flow, arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
}

// The timer is not running while the prompt plays: however long the
// prompt, no-input never fires before it finishes.
func TestIVR_MenuTimerArmsOnlyAfterPromptFinishes(t *testing.T) {
	flow, h := noInputMenu(t, 20*time.Millisecond)
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	time.Sleep(150 * time.Millisecond) // many timeouts' worth while the prompt "plays"
	assert.Empty(t, h.mediaGW.originated(), "no no-input while the prompt is still playing")
	assert.Zero(t, finishesSeen(flow))

	require.NoError(t, h.svc.IVRPlaybackFinished(context.Background(), "chan-arriving", "pb-1"))
	require.Eventually(t, func() bool { return len(h.mediaGW.originated()) == 1 }, 2*time.Second, 5*time.Millisecond,
		"the finish arms the timer and no-input follows")
	assert.Equal(t, "PJSIP/1005", h.mediaGW.originated()[0].EndpointURI)
}

// A key during the prompt still routes, and stops the prompt.
func TestIVR_DigitDuringPromptRoutesAndStopsIt(t *testing.T) {
	dir := newFakeDirectory()
	target := dir.addExtension("PJSIP/1001")
	flow := menuFlow(dir, "sound:welcome", 20*time.Millisecond, map[string]ports.IVRTarget{"1": target})
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "1"))
	require.Len(t, h.mediaGW.originated(), 1)
	assert.Equal(t, "PJSIP/1001", h.mediaGW.originated()[0].EndpointURI)
	assert.Equal(t, []string{"pb-1"}, h.mediaGW.stopped(), "the key stops the prompt")
}

// 3.2 kept, now essential: a finish that overtakes the play response is
// buffered and replayed, so it still arms the menu's timer exactly once.
func TestIVR_MenuEarlyFinishIsBufferedAndArmsTheTimer(t *testing.T) {
	flow, h := noInputMenu(t, 20*time.Millisecond)
	finishEveryPrompt(h)
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.Eventually(t, func() bool { return len(h.mediaGW.originated()) == 1 }, 2*time.Second, 5*time.Millisecond,
		"the buffered finish armed the timer")
	assert.Equal(t, 1, finishesSeen(flow), "the buffered finish is stepped once")
}

// The session's bound on a prompt that never reports finished is two
// minutes by default, longer than any menu prompt.
func TestIVR_PromptBoundDefault(t *testing.T) {
	flow, h := noInputMenu(t, 20*time.Millisecond)
	arriveTestCall(t, h, shareddomain.NewTenantID().String())
	time.Sleep(100 * time.Millisecond)
	assert.Zero(t, finishesSeen(flow), "the default bound is far longer than a test")
}

// A menu prompt whose finish is lost is treated as finished at the bound:
// it is stopped, the menu's timer is armed and no-input follows, so the
// caller is never left waiting forever.
func TestIVR_MenuPromptNeverFinishedIsBounded(t *testing.T) {
	flow, h := noInputMenu(t, 20*time.Millisecond)
	h.svc.SetIVRPromptBound(30 * time.Millisecond)
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.Eventually(t, func() bool { return len(h.mediaGW.originated()) == 1 }, 2*time.Second, 5*time.Millisecond,
		"the bound arms the menu's timer and no-input follows")
	assert.Equal(t, 1, finishesSeen(flow), "the bound steps the menu as its prompt finished, once")
	assert.Equal(t, []string{"pb-1"}, h.mediaGW.stopped(), "the stuck prompt is stopped")
}

// A play node whose finish is lost moves on at the bound.
func TestIVR_PlayPromptNeverFinishedIsBounded(t *testing.T) {
	dir := newFakeDirectory()
	next := dir.addExtension("PJSIP/1001")
	flow := &scriptedFlow{dir: dir, prompt: "sound:hello", play: &next}
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	h.svc.SetIVRPromptBound(30 * time.Millisecond)
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.Eventually(t, func() bool { return len(h.mediaGW.originated()) == 1 }, 2*time.Second, 5*time.Millisecond,
		"the play node moves on at the bound")
	assert.Equal(t, "PJSIP/1001", h.mediaGW.originated()[0].EndpointURI)
}

// The bound belongs to the prompt it was armed for: once the prompt
// finished and the menu's own timer runs, a late bound steps nothing.
// (A key cancelling the bound is the next test.)
func TestIVR_PromptBoundIsCancelledByTheFinish(t *testing.T) {
	flow, h := noInputMenu(t, time.Minute)
	h.svc.SetIVRPromptBound(30 * time.Millisecond)
	arriveTestCall(t, h, shareddomain.NewTenantID().String())
	require.NoError(t, h.svc.IVRPlaybackFinished(context.Background(), "chan-arriving", "pb-1"))

	time.Sleep(120 * time.Millisecond)
	assert.Equal(t, 1, finishesSeen(flow), "the bound did not step the menu again")
	assert.Empty(t, h.mediaGW.originated(), "the menu's one-minute timer is still running")
}

// A key pressed during the prompt cancels the bound: after the key routes,
// waiting past the bound neither stops anything again nor steps the menu.
func TestIVR_PromptBoundIsCancelledByAKey(t *testing.T) {
	dir := newFakeDirectory()
	target := dir.addExtension("PJSIP/1001")
	flow := menuFlow(dir, "sound:welcome", time.Minute, map[string]ports.IVRTarget{"1": target})
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	h.svc.SetIVRPromptBound(40 * time.Millisecond)
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "1"))
	require.Len(t, h.mediaGW.originated(), 1)
	seen := len(flow.seen())

	time.Sleep(150 * time.Millisecond)
	assert.Equal(t, []string{"pb-1"}, h.mediaGW.stopped(), "the bound did not stop anything again")
	assert.Len(t, flow.seen(), seen, "the bound stepped nothing")
	assert.Len(t, h.mediaGW.originated(), 1)
}

// A bound firing is not caller input: it does not reset the hop count, so a
// chain of play flows whose prompts never finish is limited like any other
// chain (eight hops reach the destination, the ninth ends the call).
func TestIVR_PromptBoundDoesNotResetTheHopLimit(t *testing.T) {
	for _, tc := range []struct {
		hops    int
		allowed bool
	}{{8, true}, {9, false}} {
		t.Run(fmt.Sprintf("%d hops", tc.hops), func(t *testing.T) {
			dir := newFakeDirectory()
			next := dir.addExtension("PJSIP/1001")
			for i := tc.hops; i >= 1; i-- {
				to := next // the flow points at this target, not at the moving variable
				next = dir.setFlow(fmt.Sprintf("f%d", i), &scriptedFlow{dir: dir, prompt: "sound:hello", play: &to})
			}
			main := next
			h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(&scriptedFlow{dir: dir, prompt: "sound:hello", play: &main})})
			h.svc.SetIVRPromptBound(10 * time.Millisecond)
			arriveTestCall(t, h, shareddomain.NewTenantID().String())

			if tc.allowed {
				require.Eventually(t, func() bool { return len(h.mediaGW.originated()) == 1 }, 5*time.Second, 5*time.Millisecond)
				assert.Equal(t, "PJSIP/1001", h.mediaGW.originated()[0].EndpointURI)
				return
			}
			require.Eventually(t, func() bool { return h.mediaGW.released("chan-arriving") }, 5*time.Second, 5*time.Millisecond,
				"the ninth hop ends the call")
			assert.Empty(t, h.mediaGW.originated(), "nothing is rung past the hop limit")
		})
	}
}
