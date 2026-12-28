package domain_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

// fakeCalendar answers every schedule with a fixed state and records what
// it was asked, so a test can prove the interpreter passes the clock in.
type fakeCalendar struct {
	answer   domain.ScheduleAnswer
	askedID  string
	askedNow time.Time
}

func (c *fakeCalendar) Evaluate(scheduleID string, now time.Time) domain.ScheduleAnswer {
	c.askedID, c.askedNow = scheduleID, now
	return c.answer
}

// A fakeCalendar knows no extension numbers (task 4.2: Step's lookups are
// the calendar and the tenant's directory).
func (c *fakeCalendar) MaxExtensionLength() int                   { return 0 }
func (c *fakeCalendar) HasExtensionPrefix(string) bool            { return false }
func (c *fakeCalendar) Filter(func(string) bool) domain.Directory { return c }

// noNumbers lends any calendar an empty directory, for tests that pass a
// calendar on its own.
type noNumbers struct{ domain.Calendar }

func (noNumbers) MaxExtensionLength() int                   { return 0 }
func (noNumbers) HasExtensionPrefix(string) bool            { return false }
func (noNumbers) Filter(func(string) bool) domain.Directory { return noNumbers{} }

var stepNow = time.Date(2026, 12, 25, 9, 30, 0, 0, time.UTC)

func entered() domain.Event { return domain.Event{Kind: domain.EventEntered} }

func digit(k string) domain.Event { return domain.Event{Kind: domain.EventDigit, Digit: k} }

func gotoFlow(ref string) domain.Node {
	return domain.Node{Kind: domain.NodeGoto, Goto: &domain.GotoNode{
		Destination: domain.FlowDestination{Kind: domain.FlowDestFlow, Ref: ref}}}
}

func schedule(open, closed, holiday domain.NodeID) domain.Node {
	return domain.Node{Kind: domain.NodeSchedule, Schedule: &domain.ScheduleNode{
		ScheduleID: "s1", Open: open, Closed: closed, Holiday: holiday}}
}

func playPrompt(prompt string, next domain.NodeID) domain.Node {
	return domain.Node{Kind: domain.NodePlay, Play: &domain.PlayNode{Prompt: prompt, Next: next}}
}

func routeExt(ref string) domain.Command {
	return domain.Command{Kind: domain.CommandRoute,
		Destination: domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: ref}}
}

func playCmd(prompt string) domain.Command {
	return domain.Command{Kind: domain.CommandPlay, Prompt: prompt}
}

func timerCmd(s int) domain.Command {
	return domain.Command{Kind: domain.CommandStartTimer, Seconds: s}
}

func hangupCmd(reason string) domain.Command {
	return domain.Command{Kind: domain.CommandHangup, Reason: reason}
}

var (
	answerCmd = domain.Command{Kind: domain.CommandAnswer}
	stopCmd   = domain.Command{Kind: domain.CommandStopPlayback}
)

// hoursGraph is the shape of every converted v1 flow: a schedule over a
// menu when open, a closed message otherwise, and an optional holiday.
func hoursGraph(holiday domain.NodeID) domain.FlowGraph {
	return graph("hours", nodes{
		"hours":      schedule("main", "closedmsg", holiday),
		"main":       menu(map[string]domain.NodeID{"1": "sales"}),
		"sales":      gotoExt("e-sales"),
		"closedmsg":  playPrompt("closed", "closedext"),
		"closedext":  gotoExt("e-closed"),
		"holidaymsg": playPrompt("holiday", "closedext"),
	})
}

// Spec scenario "Open hours ring the open destination" (design D3).
func TestStep_ScheduleNodeTakesOpenBranch(t *testing.T) {
	t.Run("open into a menu answers and plays the prompt (its timer starts when it finishes)", func(t *testing.T) {
		cal := &fakeCalendar{answer: domain.ScheduleOpen}
		next, _, cmds := domain.Step(hoursGraph(""), "hours", 0, entered(), stepNow, cal)
		assert.Equal(t, domain.NodeID("main"), next)
		assert.Equal(t, []domain.Command{answerCmd, playCmd("press")}, cmds)
		assert.Equal(t, "s1", cal.askedID)
		assert.True(t, stepNow.Equal(cal.askedNow), "the clock is the caller's, not time.Now")
	})
	t.Run("open straight to an extension rings it without answering", func(t *testing.T) {
		g := graph("hours", nodes{
			"hours":  schedule("open", "closed", ""),
			"open":   gotoExt("e-open"),
			"closed": gotoExt("e-closed"),
		})
		next, _, cmds := domain.Step(g, "hours", 0, entered(), stepNow, &fakeCalendar{answer: domain.ScheduleOpen})
		assert.Equal(t, domain.NodeID("open"), next)
		assert.Equal(t, []domain.Command{routeExt("e-open")}, cmds)
	})
	t.Run("a menu with no timeout uses today's 5 s", func(t *testing.T) {
		g := hoursGraph("")
		m := *g.Nodes["main"].Menu
		m.TimeoutSeconds = 0
		g.Nodes["main"] = domain.Node{Kind: domain.NodeMenu, Menu: &m}
		_, _, cmds := domain.Step(g, "hours", 0, entered(), stepNow, &fakeCalendar{answer: domain.ScheduleOpen})
		assert.Equal(t, []domain.Command{answerCmd, playCmd("press")}, cmds)
		_, _, cmds = domain.Step(g, "main", 0, domain.Event{Kind: domain.EventPlaybackFinished}, stepNow, &fakeCalendar{})
		assert.Equal(t, []domain.Command{timerCmd(5)}, cmds)
	})
}

// Spec scenario "Closed hours and holidays use the closed destination".
func TestStep_ScheduleNodeTakesHolidayBranchWhenSetElseClosed(t *testing.T) {
	cases := []struct {
		name    string
		holiday domain.NodeID
		answer  domain.ScheduleAnswer
		want    domain.NodeID
		prompt  string
	}{
		{"holiday with a holiday branch", "holidaymsg", domain.ScheduleHoliday, "holidaymsg", "holiday"},
		{"holiday without a holiday branch falls back to closed", "", domain.ScheduleHoliday, "closedmsg", "closed"},
		{"closed ignores the holiday branch", "holidaymsg", domain.ScheduleClosed, "closedmsg", "closed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next, _, cmds := domain.Step(hoursGraph(tc.holiday), "hours", 0, entered(), stepNow,
				&fakeCalendar{answer: tc.answer})
			assert.Equal(t, tc.want, next)
			assert.Equal(t, []domain.Command{answerCmd, playCmd(tc.prompt)}, cmds)
		})
	}
}

// Spec scenario "Closed/holiday never enters the menu".
func TestStep_ClosedBranchPlaysNoMenuPrompt(t *testing.T) {
	for _, answer := range []domain.ScheduleAnswer{domain.ScheduleClosed, domain.ScheduleHoliday} {
		_, _, cmds := domain.Step(hoursGraph("holidaymsg"), "hours", 0, entered(), stepNow,
			&fakeCalendar{answer: answer})
		assert.NotContains(t, cmds, playCmd("press"), "answer %v", answer)
		for _, c := range cmds {
			assert.NotEqual(t, domain.CommandStartTimer, c.Kind, "no menu timer on answer %v", answer)
		}
	}
}

// Spec scenario "A digit routes the caller": every key 0–9, * and #.
func TestStep_MenuDigitStopsPlaybackAndTimerAndFollowsOption(t *testing.T) {
	keys := []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9", "*", "#"}
	opts := map[string]domain.NodeID{}
	n := nodes{}
	for _, k := range keys {
		id := domain.NodeID("to" + k)
		opts[k] = id
		n[id] = gotoExt("e" + k)
	}
	n["main"] = menu(opts)
	g := graph("main", n)
	for _, k := range keys {
		next, _, cmds := domain.Step(g, "main", 0, digit(k), stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("to"+k), next, "key %s", k)
		assert.Equal(t, []domain.Command{stopCmd, routeExt("e" + k)}, cmds, "key %s", k)
	}

	t.Run("an option into a second menu plays its prompt without answering again", func(t *testing.T) {
		sub := menu(map[string]domain.NodeID{"1": "ext"})
		sub.Menu.Prompt, sub.Menu.TimeoutSeconds = "sub", 7
		g := graph("main", nodes{
			"main": menu(map[string]domain.NodeID{"2": "sub"}),
			"sub":  sub,
			"ext":  gotoExt("e1"),
		})
		next, _, cmds := domain.Step(g, "main", 0, digit("2"), stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("sub"), next)
		assert.Equal(t, []domain.Command{stopCmd, playCmd("sub")}, cmds)
	})
}

// Today's D-90 fallbacks, kept by a menu with Retries 0 (every converted
// v1 menu): the first timeout or invalid key stops the prompt and takes the
// fallback, or ends the call with the stated reason.
func TestStep_MenuNoInputAndInvalidFollowTodaysFallbacks(t *testing.T) {
	withFallbacks := func(noInput, invalid domain.NodeID) domain.FlowGraph {
		m := menu(map[string]domain.NodeID{"1": "sales"})
		m.Menu.Retries = 0
		m.Menu.NoInput, m.Menu.Invalid = noInput, invalid
		return graph("main", nodes{
			"main": m, "sales": gotoExt("e-sales"),
			"op": gotoExt("e-op"), "bad": gotoExt("e-bad"),
		})
	}
	timeout := domain.Event{Kind: domain.EventTimeout}
	cases := []struct {
		name  string
		g     domain.FlowGraph
		ev    domain.Event
		next  domain.NodeID
		final domain.Command
	}{
		{"timeout with no-input", withFallbacks("op", ""), timeout, "op", routeExt("e-op")},
		{"timeout without no-input", withFallbacks("", "bad"), timeout, "main", hangupCmd(domain.ReasonIVRNoInput)},
		{"invalid with invalid", withFallbacks("op", "bad"), digit("9"), "bad", routeExt("e-bad")},
		{"invalid without invalid", withFallbacks("op", ""), digit("9"), "main", hangupCmd(domain.ReasonIVRInvalidInput)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next, _, cmds := domain.Step(tc.g, "main", 0, tc.ev, stepNow, &fakeCalendar{})
			assert.Equal(t, tc.next, next)
			assert.Equal(t, []domain.Command{stopCmd, tc.final}, cmds)
		})
	}

	t.Run("the prompt finishing does not end the menu, it starts the timer", func(t *testing.T) {
		next, _, cmds := domain.Step(withFallbacks("op", "bad"), "main", 0,
			domain.Event{Kind: domain.EventPlaybackFinished}, stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("main"), next)
		assert.Equal(t, []domain.Command{timerCmd(5)}, cmds)
	})
}

func TestStep_PlayNodeMovesOnWhenPlaybackFinishes(t *testing.T) {
	g := graph("hello", nodes{"hello": playPrompt("hi", "ext"), "ext": gotoExt("e1")})

	next, _, cmds := domain.Step(g, "hello", 0, entered(), stepNow, &fakeCalendar{})
	assert.Equal(t, domain.NodeID("hello"), next)
	assert.Equal(t, []domain.Command{answerCmd, playCmd("hi")}, cmds)

	next, _, cmds = domain.Step(g, "hello", 0, digit("1"), stepNow, &fakeCalendar{})
	assert.Equal(t, domain.NodeID("hello"), next, "a play node takes no input")
	assert.Empty(t, cmds)

	next, _, cmds = domain.Step(g, "hello", 0, domain.Event{Kind: domain.EventPlaybackFinished}, stepNow, &fakeCalendar{})
	assert.Equal(t, domain.NodeID("ext"), next)
	assert.Equal(t, []domain.Command{routeExt("e1")}, cmds)
}

// Today's D-90 behaviour: a prompt that cannot play ends the call.
func TestStep_PlaybackFailureHangsUpWithReason(t *testing.T) {
	g := graph("main", nodes{"main": menu(map[string]domain.NodeID{"1": "ext"}), "ext": gotoExt("e1")})
	next, _, cmds := domain.Step(g, "main", 0, domain.Event{Kind: domain.EventPlaybackFailed}, stepNow, &fakeCalendar{})
	assert.Equal(t, domain.NodeID("main"), next)
	assert.Equal(t, []domain.Command{hangupCmd(domain.ReasonIVRPromptFailed)}, cmds)
}

func TestStep_HangupEndsTheCallWithItsReason(t *testing.T) {
	g := graph("bye", nodes{
		"bye":  {Kind: domain.NodeHangup, Hangup: &domain.HangupNode{Reason: "closed_for_good"}},
		"bye2": {Kind: domain.NodeGoto, Goto: &domain.GotoNode{Destination: domain.FlowDestination{Kind: domain.FlowDestHangup}}},
	})
	_, _, cmds := domain.Step(g, "bye", 0, entered(), stepNow, &fakeCalendar{})
	assert.Equal(t, []domain.Command{hangupCmd("closed_for_good")}, cmds)
	_, _, cmds = domain.Step(g, "bye2", 0, entered(), stepNow, &fakeCalendar{})
	assert.Equal(t, []domain.Command{hangupCmd(domain.ReasonIVRHangup)}, cmds)
}

// A termination reason is a stable code, never free text an author typed:
// anything but a short snake_case code becomes ivr_hangup.
func TestStep_HangupReasonIsBoundedToAStableCode(t *testing.T) {
	for _, bad := range []string{"Closed For Good", "x; drop", "a-b", strings.Repeat("a", 33), "9lives"} {
		g := graph("bye", nodes{
			"bye":  {Kind: domain.NodeHangup, Hangup: &domain.HangupNode{Reason: bad}},
			"bye2": {Kind: domain.NodeGoto, Goto: &domain.GotoNode{Destination: domain.FlowDestination{Kind: domain.FlowDestHangup, Ref: bad}}},
		})
		for _, n := range []domain.NodeID{"bye", "bye2"} {
			_, _, cmds := domain.Step(g, n, 0, entered(), stepNow, &fakeCalendar{})
			assert.Equal(t, []domain.Command{hangupCmd(domain.ReasonIVRHangup)}, cmds, "%s via %s", bad, n)
		}
	}
	g := graph("bye2", nodes{"bye2": {Kind: domain.NodeGoto, Goto: &domain.GotoNode{
		Destination: domain.FlowDestination{Kind: domain.FlowDestHangup, Ref: "closed_for_good"}}}})
	_, _, cmds := domain.Step(g, "bye2", 0, entered(), stepNow, &fakeCalendar{})
	assert.Equal(t, []domain.Command{hangupCmd("closed_for_good")}, cmds)
}

// Spec scenario "A branch that cannot be routed at call time ends the call
// with a reason" (design D3, defence in depth).
func TestStep_UnroutableTargetHangsUpWithReason(t *testing.T) {
	unroutable := []domain.Command{hangupCmd(domain.ReasonIVRUnroutable)}
	routeFailed := domain.Event{Kind: domain.EventRouteFailed}

	t.Run("an extension lookup fails", func(t *testing.T) {
		g := graph("ext", nodes{"ext": gotoExt("gone")})
		_, _, cmds := domain.Step(g, "ext", 0, routeFailed, stepNow, &fakeCalendar{})
		assert.Equal(t, unroutable, cmds)
	})
	t.Run("a flow lookup fails", func(t *testing.T) {
		g := graph("f", nodes{"f": gotoFlow("inactive")})
		_, _, cmds := domain.Step(g, "f", 0, routeFailed, stepNow, &fakeCalendar{})
		assert.Equal(t, unroutable, cmds)
	})
	t.Run("an option points to a missing node", func(t *testing.T) {
		g := graph("main", nodes{"main": menu(map[string]domain.NodeID{"1": "ghost"})})
		_, _, cmds := domain.Step(g, "main", 0, digit("1"), stepNow, &fakeCalendar{})
		assert.Equal(t, []domain.Command{stopCmd, hangupCmd(domain.ReasonIVRUnroutable)}, cmds)
	})
	t.Run("a schedule branch is empty, as a v1 row may be", func(t *testing.T) {
		g := graph("hours", nodes{"hours": schedule("open", "", ""), "open": gotoExt("e1")})
		_, _, cmds := domain.Step(g, "hours", 0, entered(), stepNow, &fakeCalendar{answer: domain.ScheduleClosed})
		assert.Equal(t, unroutable, cmds)
	})
	t.Run("a goto has no reference", func(t *testing.T) {
		g := graph("ext", nodes{"ext": gotoExt("")})
		_, _, cmds := domain.Step(g, "ext", 0, entered(), stepNow, &fakeCalendar{})
		assert.Equal(t, unroutable, cmds)
	})
	t.Run("an input-free cycle cannot spin", func(t *testing.T) {
		g := graph("a", nodes{"a": schedule("b", "b", ""), "b": schedule("a", "a", "")})
		_, _, cmds := domain.Step(g, "a", 0, entered(), stepNow, &fakeCalendar{answer: domain.ScheduleOpen})
		require.Len(t, cmds, 1)
		assert.Equal(t, unroutable, cmds)
	})
}

// Spec scenario "A menu option enters a second-level flow".
func TestStep_GotoFlowEmitsRouteFlow(t *testing.T) {
	g := graph("main", nodes{
		"main":   menu(map[string]domain.NodeID{"2": "second"}),
		"second": gotoFlow("flow-2"),
	})
	next, _, cmds := domain.Step(g, "main", 0, digit("2"), stepNow, &fakeCalendar{})
	assert.Equal(t, domain.NodeID("second"), next)
	assert.Equal(t, []domain.Command{stopCmd, {Kind: domain.CommandRoute,
		Destination: domain.FlowDestination{Kind: domain.FlowDestFlow, Ref: "flow-2"}}}, cmds)
}

// --- Task 4.1: re-prompt with retries, then fallback (design D3, D8) ------
//
// D8: "Invalid input or a timeout replays the prompt while attempts <
// retries, then takes the fallback". There is one attempts counter per menu
// visit, shared by no-input and invalid input; the event that exhausts it
// picks the branch. The session holds attempts (D3) and passes it back in;
// Step returns the new count, zero whenever the call enters a node.

var timeoutEv = domain.Event{Kind: domain.EventTimeout}

// retryMenu is a menu with one option, the given retries and fallbacks.
func retryMenu(retries int, noInput, invalid domain.NodeID) domain.FlowGraph {
	m := menu(map[string]domain.NodeID{"1": "sales"})
	m.Menu.Prompt, m.Menu.TimeoutSeconds, m.Menu.Retries = "press", 4, retries
	m.Menu.NoInput, m.Menu.Invalid = noInput, invalid
	return graph("main", nodes{
		"main": m, "sales": gotoExt("e-sales"),
		"op": gotoExt("e-op"), "bad": gotoExt("e-bad"),
	})
}

// replay is what a re-prompt does: stop the prompt and play it again from
// the start; the menu's timer restarts when it finishes (task 1.5).
var replay = []domain.Command{stopCmd, playCmd("press")}

// announced is the re-prompt after invalid input (ivr-caller-feedback D1):
// the stock invalid-option announcement then the prompt, as one Play.
var announced = []domain.Command{stopCmd, announcedPlayCmd("press")}

func announcedPlayCmd(prompt string) domain.Command {
	return domain.Command{Kind: domain.CommandPlay, Announce: domain.AnnounceInvalidOption, Prompt: prompt}
}

// Spec scenario "The menu re-prompts before falling back".
func TestStep_MenuTimeoutReplaysPromptWhileAttemptsRemain(t *testing.T) {
	for _, retries := range []int{0, 1, 2, domain.MaxMenuRetries} {
		for _, noInput := range []domain.NodeID{"op", ""} {
			t.Run(fmt.Sprintf("retries %d no-input %q", retries, noInput), func(t *testing.T) {
				g := retryMenu(retries, noInput, "bad")
				attempts := 0
				for i := range retries {
					var next domain.NodeID
					var cmds []domain.Command
					next, attempts, cmds = domain.Step(g, "main", attempts, timeoutEv, stepNow, &fakeCalendar{})
					require.Equal(t, domain.NodeID("main"), next, "timeout %d stays on the menu", i+1)
					require.Equal(t, i+1, attempts, "timeout %d counts one attempt", i+1)
					require.Equal(t, replay, cmds, "timeout %d replays the prompt and restarts the timer", i+1)
				}
				next, after, cmds := domain.Step(g, "main", attempts, timeoutEv, stepNow, &fakeCalendar{})
				assert.Equal(t, 0, after, "leaving the menu clears the count")
				if noInput == "" {
					assert.Equal(t, domain.NodeID("main"), next)
					assert.Equal(t, []domain.Command{stopCmd, hangupCmd(domain.ReasonIVRNoInput)}, cmds)
					return
				}
				assert.Equal(t, domain.NodeID("op"), next)
				assert.Equal(t, []domain.Command{stopCmd, routeExt("e-op")}, cmds)
			})
		}
	}

	t.Run("a menu without a timeout replays with the default", func(t *testing.T) {
		g := retryMenu(1, "op", "")
		m := g.Nodes["main"]
		m.Menu.TimeoutSeconds = 0
		_, attempts, cmds := domain.Step(g, "main", 0, timeoutEv, stepNow, &fakeCalendar{})
		assert.Equal(t, 1, attempts)
		assert.Equal(t, []domain.Command{stopCmd, playCmd("press")}, cmds)
		_, _, cmds = domain.Step(g, "main", attempts, domain.Event{Kind: domain.EventPlaybackFinished}, stepNow, &fakeCalendar{})
		assert.Equal(t, []domain.Command{timerCmd(domain.DefaultMenuTimeoutSeconds)}, cmds)
	})

	t.Run("a count already past retries falls back, never replays", func(t *testing.T) {
		next, attempts, cmds := domain.Step(retryMenu(2, "op", ""), "main", 7, timeoutEv, stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("op"), next)
		assert.Equal(t, 0, attempts)
		assert.Equal(t, []domain.Command{stopCmd, routeExt("e-op")}, cmds)
	})

	t.Run("the prompt finishing neither counts nor clears an attempt", func(t *testing.T) {
		next, attempts, cmds := domain.Step(retryMenu(2, "op", ""), "main", 1,
			domain.Event{Kind: domain.EventPlaybackFinished}, stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("main"), next)
		assert.Equal(t, 1, attempts)
		assert.Equal(t, []domain.Command{timerCmd(4)}, cmds, "it only starts the timer")
	})
}

// Spec scenario "No input or invalid input uses its fallback": once the
// retries are used up, the event that exhausts them takes its own branch,
// or ends the call with its own reason.
func TestStep_MenuFallbacksAfterRetries(t *testing.T) {
	cases := []struct {
		name             string
		noInput, invalid domain.NodeID
		ev               domain.Event
		next             domain.NodeID
		final            domain.Command
		reprompt         []domain.Command
	}{
		{"no input with no-input set", "op", "bad", timeoutEv, "op", routeExt("e-op"), replay},
		{"no input with no-input unset", "", "bad", timeoutEv, "main", hangupCmd(domain.ReasonIVRNoInput), replay},
		{"invalid with invalid set", "op", "bad", digit("9"), "bad", routeExt("e-bad"), announced},
		{"invalid with invalid unset", "op", "", digit("9"), "main", hangupCmd(domain.ReasonIVRInvalidInput), announced},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := retryMenu(2, tc.noInput, tc.invalid)
			attempts := 0
			for i := range 2 {
				var next domain.NodeID
				var cmds []domain.Command
				next, attempts, cmds = domain.Step(g, "main", attempts, tc.ev, stepNow, &fakeCalendar{})
				require.Equal(t, domain.NodeID("main"), next, "event %d re-prompts", i+1)
				require.Equal(t, tc.reprompt, cmds, "event %d re-prompts", i+1)
			}
			next, after, cmds := domain.Step(g, "main", attempts, tc.ev, stepNow, &fakeCalendar{})
			assert.Equal(t, tc.next, next)
			assert.Equal(t, 0, after)
			assert.Equal(t, []domain.Command{stopCmd, tc.final}, cmds)
		})
	}

	t.Run("a valid key after a re-prompt follows its option", func(t *testing.T) {
		g := retryMenu(2, "op", "bad")
		_, attempts, _ := domain.Step(g, "main", 0, digit("9"), stepNow, &fakeCalendar{})
		require.Equal(t, 1, attempts)
		next, attempts, cmds := domain.Step(g, "main", attempts, digit("1"), stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("sales"), next)
		assert.Equal(t, 0, attempts)
		assert.Equal(t, []domain.Command{stopCmd, routeExt("e-sales")}, cmds)
	})
}

// D8 has one attempts counter: no-input and invalid input draw on the same
// retries, and the event that exhausts them picks the branch.
func TestStep_MenuNoInputAndInvalidShareOneAttemptCount(t *testing.T) {
	g := retryMenu(2, "op", "bad")
	_, attempts, cmds := domain.Step(g, "main", 0, timeoutEv, stepNow, &fakeCalendar{})
	require.Equal(t, 1, attempts)
	require.Equal(t, replay, cmds)
	_, attempts, cmds = domain.Step(g, "main", attempts, digit("9"), stepNow, &fakeCalendar{})
	require.Equal(t, 2, attempts, "an invalid key uses the same count as a timeout")
	require.Equal(t, announced, cmds)

	t.Run("a timeout exhausts it", func(t *testing.T) {
		next, after, cmds := domain.Step(g, "main", attempts, timeoutEv, stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("op"), next)
		assert.Equal(t, 0, after)
		assert.Equal(t, []domain.Command{stopCmd, routeExt("e-op")}, cmds)
	})
	t.Run("an invalid key exhausts it", func(t *testing.T) {
		next, after, cmds := domain.Step(g, "main", attempts, digit("9"), stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("bad"), next)
		assert.Equal(t, 0, after)
		assert.Equal(t, []domain.Command{stopCmd, routeExt("e-bad")}, cmds)
	})
}

// The count belongs to one menu visit: entering another menu (an option, a
// fallback, or a flow's entry) starts it again at zero.
func TestStep_MenuAttemptsResetOnEnteringAnotherMenu(t *testing.T) {
	main := menu(map[string]domain.NodeID{"2": "sub"})
	main.Menu.Retries, main.Menu.NoInput, main.Menu.Invalid = 2, "", "sub"
	sub := menu(map[string]domain.NodeID{"1": "ext"})
	sub.Menu.Prompt, sub.Menu.TimeoutSeconds, sub.Menu.Retries = "sub", 7, 1
	g := graph("main", nodes{"main": main, "sub": sub, "ext": gotoExt("e1")})

	t.Run("an option into another menu", func(t *testing.T) {
		_, attempts, _ := domain.Step(g, "main", 0, timeoutEv, stepNow, &fakeCalendar{})
		require.Equal(t, 1, attempts)
		next, attempts, cmds := domain.Step(g, "main", attempts, digit("2"), stepNow, &fakeCalendar{})
		require.Equal(t, domain.NodeID("sub"), next)
		assert.Equal(t, 0, attempts)
		assert.Equal(t, []domain.Command{stopCmd, playCmd("sub")}, cmds)

		next, attempts, cmds = domain.Step(g, "sub", attempts, timeoutEv, stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("sub"), next, "the second menu has its own retry")
		assert.Equal(t, 1, attempts)
		assert.Equal(t, []domain.Command{stopCmd, playCmd("sub")}, cmds)
	})

	t.Run("a fallback into another menu", func(t *testing.T) {
		attempts := 0
		for range 2 {
			_, attempts, _ = domain.Step(g, "main", attempts, digit("9"), stepNow, &fakeCalendar{})
		}
		require.Equal(t, 2, attempts)
		next, attempts, _ := domain.Step(g, "main", attempts, digit("9"), stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("sub"), next)
		assert.Equal(t, 0, attempts)
	})

	t.Run("entering a flow", func(t *testing.T) {
		next, attempts, cmds := domain.Step(g, "main", 2, entered(), stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("main"), next)
		assert.Equal(t, 0, attempts, "a flow hop never carries the last menu's count")
		assert.Equal(t, []domain.Command{answerCmd, playCmd("press")}, cmds)
	})
}

// ivr-caller-feedback D2: the invalid-option announcement plays before a
// re-prompt that follows invalid input only. Spec scenario "A wrong key is
// announced before the re-prompt", including a dialled number no extension
// has (a RouteFailed at a direct-dial menu).
func TestStepMenu_InvalidKeyRepromptAnnounces(t *testing.T) {
	t.Run("a key with no option", func(t *testing.T) {
		next, attempts, cmds := domain.Step(retryMenu(2, "op", "bad"), "main", 0, digit("9"), stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("main"), next)
		assert.Equal(t, 1, attempts)
		assert.Equal(t, announced, cmds)
	})
	t.Run("a dialled number no extension has", func(t *testing.T) {
		g := retryMenu(2, "op", "bad")
		g.Nodes["main"].Menu.DirectDial = true
		next, attempts, cmds := domain.Step(g, "main", 1, domain.Event{Kind: domain.EventRouteFailed}, stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("main"), next)
		assert.Equal(t, 2, attempts)
		assert.Equal(t, announced, cmds)
	})
	t.Run("the announcement is the stock invalid-option sound", func(t *testing.T) {
		assert.Equal(t, "sound:pm-invalid-option", domain.AnnounceInvalidOption)
	})
}

// Spec scenario "A timeout re-prompts without the announcement".
func TestStepMenu_TimeoutRepromptIsSilent(t *testing.T) {
	next, attempts, cmds := domain.Step(retryMenu(2, "op", "bad"), "main", 0, timeoutEv, stepNow, &fakeCalendar{})
	assert.Equal(t, domain.NodeID("main"), next)
	assert.Equal(t, 1, attempts)
	assert.Equal(t, replay, cmds)
	for _, c := range cmds {
		assert.Empty(t, c.Announce, "no announcement on a timeout re-prompt")
	}
}

// Spec scenario "The last miss falls back without the announcement", and a
// matched key never announces.
func TestStepMenu_LastMissNoAnnouncement(t *testing.T) {
	cases := []struct {
		name    string
		invalid domain.NodeID
		ev      domain.Event
		want    []domain.Command
	}{
		{"invalid key to the invalid branch", "bad", digit("9"), []domain.Command{stopCmd, routeExt("e-bad")}},
		{"invalid key with no branch", "", digit("9"), []domain.Command{stopCmd, hangupCmd(domain.ReasonIVRInvalidInput)}},
		{"unknown dialled number", "bad", domain.Event{Kind: domain.EventRouteFailed}, []domain.Command{stopCmd, routeExt("e-bad")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := retryMenu(2, "op", tc.invalid)
			_, attempts, cmds := domain.Step(g, "main", 2, tc.ev, stepNow, &fakeCalendar{})
			assert.Equal(t, 0, attempts)
			assert.Equal(t, tc.want, cmds)
		})
	}
	t.Run("a matched key after a re-prompt", func(t *testing.T) {
		next, _, cmds := domain.Step(retryMenu(2, "op", "bad"), "main", 1, digit("1"), stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("sales"), next)
		assert.Equal(t, []domain.Command{stopCmd, routeExt("e-sales")}, cmds)
	})
	t.Run("a matched key into another menu plays its prompt only", func(t *testing.T) {
		main := menu(map[string]domain.NodeID{"2": "sub"})
		main.Menu.Retries = 2
		sub := menu(map[string]domain.NodeID{"1": "ext"})
		sub.Menu.Prompt, sub.Menu.TimeoutSeconds = "sub", 7
		g := graph("main", nodes{"main": main, "sub": sub, "ext": gotoExt("e1")})
		_, _, cmds := domain.Step(g, "main", 1, digit("2"), stepNow, &fakeCalendar{})
		assert.Equal(t, []domain.Command{stopCmd, playCmd("sub")}, cmds)
	})
}

// Spec scenario "A converted v1 menu is unchanged": Retries 0 never
// re-prompts, so it never announces.
func TestStepMenu_RetriesZeroNoAnnouncement(t *testing.T) {
	for _, invalid := range []domain.NodeID{"bad", ""} {
		t.Run(fmt.Sprintf("invalid %q", invalid), func(t *testing.T) {
			next, attempts, cmds := domain.Step(retryMenu(0, "op", invalid), "main", 0, digit("9"), stepNow, &fakeCalendar{})
			assert.Equal(t, 0, attempts)
			want := []domain.Command{stopCmd, routeExt("e-bad")}
			if invalid == "" {
				assert.Equal(t, domain.NodeID("main"), next)
				want = []domain.Command{stopCmd, hangupCmd(domain.ReasonIVRInvalidInput)}
			}
			assert.Equal(t, want, cmds)
		})
	}
}
