package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"atsap-api/internal/pbx/domain"
)

// ivr-caller-feedback task 1.5: a menu's no-input timer starts when its
// prompt (with any announcement) finishes playing, not when it starts. A
// menu step that plays emits Play only; PlaybackFinished at the menu arms
// the timer and keeps the attempts; a key during the prompt still routes.

func playbackFinished() domain.Event { return domain.Event{Kind: domain.EventPlaybackFinished} }

func TestStepMenu_PromptStartsNoTimer(t *testing.T) {
	g := graph("main", nodes{"main": menu(map[string]domain.NodeID{"1": "ext"}), "ext": gotoExt("e1")})
	next, attempts, cmds := domain.Step(g, "main", 0, entered(), stepNow, &fakeCalendar{})
	assert.Equal(t, domain.NodeID("main"), next)
	assert.Equal(t, 0, attempts)
	assert.Equal(t, []domain.Command{answerCmd, playCmd("press")}, cmds)
}

func TestStepMenu_RepromptStartsNoTimer(t *testing.T) {
	_, _, cmds := domain.Step(retryMenu(2, "op", "bad"), "main", 0, digit("9"), stepNow, &fakeCalendar{})
	assert.Equal(t, []domain.Command{stopCmd, announcedPlayCmd("press")}, cmds)
	_, _, cmds = domain.Step(retryMenu(2, "op", "bad"), "main", 0, timeoutEv, stepNow, &fakeCalendar{})
	assert.Equal(t, []domain.Command{stopCmd, playCmd("press")}, cmds)
}

func TestStepMenu_PromptFinishedArmsTheTimer(t *testing.T) {
	t.Run("the menu's timeout, attempts kept", func(t *testing.T) {
		next, attempts, cmds := domain.Step(retryMenu(2, "op", "bad"), "main", 1, playbackFinished(), stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("main"), next)
		assert.Equal(t, 1, attempts, "the prompt finishing neither counts nor clears an attempt")
		assert.Equal(t, []domain.Command{timerCmd(4)}, cmds)
	})
	t.Run("the default when the menu sets none", func(t *testing.T) {
		g := retryMenu(2, "op", "bad")
		g.Nodes["main"].Menu.TimeoutSeconds = 0
		_, _, cmds := domain.Step(g, "main", 0, playbackFinished(), stepNow, &fakeCalendar{})
		assert.Equal(t, []domain.Command{timerCmd(domain.DefaultMenuTimeoutSeconds)}, cmds)
	})
	t.Run("a direct-dial menu too", func(t *testing.T) {
		g := retryMenu(2, "op", "bad")
		g.Nodes["main"].Menu.DirectDial = true
		_, attempts, cmds := domain.Step(g, "main", 2, playbackFinished(), stepNow, &fakeCalendar{})
		assert.Equal(t, 2, attempts)
		assert.Equal(t, []domain.Command{timerCmd(4)}, cmds)
	})
}

func TestStepMenu_DigitDuringPromptRoutes(t *testing.T) {
	// No PlaybackFinished yet: the key stops the prompt and decides.
	next, attempts, cmds := domain.Step(retryMenu(2, "op", "bad"), "main", 0, digit("1"), stepNow, &fakeCalendar{})
	assert.Equal(t, domain.NodeID("sales"), next)
	assert.Equal(t, 0, attempts)
	assert.Equal(t, []domain.Command{stopCmd, routeExt("e-sales")}, cmds)
}

func TestStepMenu_PromptFailureStillEndsTheCall(t *testing.T) {
	_, _, cmds := domain.Step(retryMenu(2, "op", "bad"), "main", 1,
		domain.Event{Kind: domain.EventPlaybackFailed}, stepNow, &fakeCalendar{})
	assert.Equal(t, []domain.Command{hangupCmd(domain.ReasonIVRPromptFailed)}, cmds)
}

// Only a key, a timeout, a failed route and the prompt's finish act at a
// menu: a stray inter-digit timeout (no number being collected) changes
// nothing, so it never arms or restarts the timer.
func TestStepMenu_StrayEventChangesNothing(t *testing.T) {
	next, attempts, cmds := domain.Step(retryMenu(2, "op", "bad"), "main", 1,
		domain.Event{Kind: domain.EventInterDigitTimeout}, stepNow, &fakeCalendar{})
	assert.Equal(t, domain.NodeID("main"), next)
	assert.Equal(t, 1, attempts)
	assert.Empty(t, cmds)
}
