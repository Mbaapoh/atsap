package domain_test

import (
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
	t.Run("open into a menu answers, plays the prompt and starts the timer", func(t *testing.T) {
		cal := &fakeCalendar{answer: domain.ScheduleOpen}
		next, cmds := domain.Step(hoursGraph(""), "hours", entered(), stepNow, cal)
		assert.Equal(t, domain.NodeID("main"), next)
		assert.Equal(t, []domain.Command{answerCmd, playCmd("press"), timerCmd(5)}, cmds)
		assert.Equal(t, "s1", cal.askedID)
		assert.True(t, stepNow.Equal(cal.askedNow), "the clock is the caller's, not time.Now")
	})
	t.Run("open straight to an extension rings it without answering", func(t *testing.T) {
		g := graph("hours", nodes{
			"hours":  schedule("open", "closed", ""),
			"open":   gotoExt("e-open"),
			"closed": gotoExt("e-closed"),
		})
		next, cmds := domain.Step(g, "hours", entered(), stepNow, &fakeCalendar{answer: domain.ScheduleOpen})
		assert.Equal(t, domain.NodeID("open"), next)
		assert.Equal(t, []domain.Command{routeExt("e-open")}, cmds)
	})
	t.Run("a menu with no timeout uses today's 5 s", func(t *testing.T) {
		g := hoursGraph("")
		m := *g.Nodes["main"].Menu
		m.TimeoutSeconds = 0
		g.Nodes["main"] = domain.Node{Kind: domain.NodeMenu, Menu: &m}
		_, cmds := domain.Step(g, "hours", entered(), stepNow, &fakeCalendar{answer: domain.ScheduleOpen})
		assert.Equal(t, []domain.Command{answerCmd, playCmd("press"), timerCmd(5)}, cmds)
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
			next, cmds := domain.Step(hoursGraph(tc.holiday), "hours", entered(), stepNow,
				&fakeCalendar{answer: tc.answer})
			assert.Equal(t, tc.want, next)
			assert.Equal(t, []domain.Command{answerCmd, playCmd(tc.prompt)}, cmds)
		})
	}
}

// Spec scenario "Closed/holiday never enters the menu".
func TestStep_ClosedBranchPlaysNoMenuPrompt(t *testing.T) {
	for _, answer := range []domain.ScheduleAnswer{domain.ScheduleClosed, domain.ScheduleHoliday} {
		_, cmds := domain.Step(hoursGraph("holidaymsg"), "hours", entered(), stepNow,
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
		next, cmds := domain.Step(g, "main", digit(k), stepNow, &fakeCalendar{})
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
		next, cmds := domain.Step(g, "main", digit("2"), stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("sub"), next)
		assert.Equal(t, []domain.Command{stopCmd, playCmd("sub"), timerCmd(7)}, cmds)
	})
}

// Today's D-90 fallbacks: the first timeout or invalid key stops the prompt
// and takes the fallback, or ends the call with the stated reason. Re-prompt
// on retries is task 4.1.
func TestStep_MenuNoInputAndInvalidFollowTodaysFallbacks(t *testing.T) {
	withFallbacks := func(noInput, invalid domain.NodeID) domain.FlowGraph {
		m := menu(map[string]domain.NodeID{"1": "sales"})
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
			next, cmds := domain.Step(tc.g, "main", tc.ev, stepNow, &fakeCalendar{})
			assert.Equal(t, tc.next, next)
			assert.Equal(t, []domain.Command{stopCmd, tc.final}, cmds)
		})
	}

	t.Run("the prompt finishing does not end the menu", func(t *testing.T) {
		next, cmds := domain.Step(withFallbacks("op", "bad"), "main",
			domain.Event{Kind: domain.EventPlaybackFinished}, stepNow, &fakeCalendar{})
		assert.Equal(t, domain.NodeID("main"), next)
		assert.Empty(t, cmds)
	})
}

func TestStep_PlayNodeMovesOnWhenPlaybackFinishes(t *testing.T) {
	g := graph("hello", nodes{"hello": playPrompt("hi", "ext"), "ext": gotoExt("e1")})

	next, cmds := domain.Step(g, "hello", entered(), stepNow, &fakeCalendar{})
	assert.Equal(t, domain.NodeID("hello"), next)
	assert.Equal(t, []domain.Command{answerCmd, playCmd("hi")}, cmds)

	next, cmds = domain.Step(g, "hello", digit("1"), stepNow, &fakeCalendar{})
	assert.Equal(t, domain.NodeID("hello"), next, "a play node takes no input")
	assert.Empty(t, cmds)

	next, cmds = domain.Step(g, "hello", domain.Event{Kind: domain.EventPlaybackFinished}, stepNow, &fakeCalendar{})
	assert.Equal(t, domain.NodeID("ext"), next)
	assert.Equal(t, []domain.Command{routeExt("e1")}, cmds)
}

// Today's D-90 behaviour: a prompt that cannot play ends the call.
func TestStep_PlaybackFailureHangsUpWithReason(t *testing.T) {
	g := graph("main", nodes{"main": menu(map[string]domain.NodeID{"1": "ext"}), "ext": gotoExt("e1")})
	next, cmds := domain.Step(g, "main", domain.Event{Kind: domain.EventPlaybackFailed}, stepNow, &fakeCalendar{})
	assert.Equal(t, domain.NodeID("main"), next)
	assert.Equal(t, []domain.Command{hangupCmd(domain.ReasonIVRPromptFailed)}, cmds)
}

func TestStep_HangupEndsTheCallWithItsReason(t *testing.T) {
	g := graph("bye", nodes{
		"bye":  {Kind: domain.NodeHangup, Hangup: &domain.HangupNode{Reason: "closed_for_good"}},
		"bye2": {Kind: domain.NodeGoto, Goto: &domain.GotoNode{Destination: domain.FlowDestination{Kind: domain.FlowDestHangup}}},
	})
	_, cmds := domain.Step(g, "bye", entered(), stepNow, &fakeCalendar{})
	assert.Equal(t, []domain.Command{hangupCmd("closed_for_good")}, cmds)
	_, cmds = domain.Step(g, "bye2", entered(), stepNow, &fakeCalendar{})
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
			_, cmds := domain.Step(g, n, entered(), stepNow, &fakeCalendar{})
			assert.Equal(t, []domain.Command{hangupCmd(domain.ReasonIVRHangup)}, cmds, "%s via %s", bad, n)
		}
	}
	g := graph("bye2", nodes{"bye2": {Kind: domain.NodeGoto, Goto: &domain.GotoNode{
		Destination: domain.FlowDestination{Kind: domain.FlowDestHangup, Ref: "closed_for_good"}}}})
	_, cmds := domain.Step(g, "bye2", entered(), stepNow, &fakeCalendar{})
	assert.Equal(t, []domain.Command{hangupCmd("closed_for_good")}, cmds)
}

// Spec scenario "A branch that cannot be routed at call time ends the call
// with a reason" (design D3, defence in depth).
func TestStep_UnroutableTargetHangsUpWithReason(t *testing.T) {
	unroutable := []domain.Command{hangupCmd(domain.ReasonIVRUnroutable)}
	routeFailed := domain.Event{Kind: domain.EventRouteFailed}

	t.Run("an extension lookup fails", func(t *testing.T) {
		g := graph("ext", nodes{"ext": gotoExt("gone")})
		_, cmds := domain.Step(g, "ext", routeFailed, stepNow, &fakeCalendar{})
		assert.Equal(t, unroutable, cmds)
	})
	t.Run("a flow lookup fails", func(t *testing.T) {
		g := graph("f", nodes{"f": gotoFlow("inactive")})
		_, cmds := domain.Step(g, "f", routeFailed, stepNow, &fakeCalendar{})
		assert.Equal(t, unroutable, cmds)
	})
	t.Run("an option points to a missing node", func(t *testing.T) {
		g := graph("main", nodes{"main": menu(map[string]domain.NodeID{"1": "ghost"})})
		_, cmds := domain.Step(g, "main", digit("1"), stepNow, &fakeCalendar{})
		assert.Equal(t, []domain.Command{stopCmd, hangupCmd(domain.ReasonIVRUnroutable)}, cmds)
	})
	t.Run("a schedule branch is empty, as a v1 row may be", func(t *testing.T) {
		g := graph("hours", nodes{"hours": schedule("open", "", ""), "open": gotoExt("e1")})
		_, cmds := domain.Step(g, "hours", entered(), stepNow, &fakeCalendar{answer: domain.ScheduleClosed})
		assert.Equal(t, unroutable, cmds)
	})
	t.Run("a goto has no reference", func(t *testing.T) {
		g := graph("ext", nodes{"ext": gotoExt("")})
		_, cmds := domain.Step(g, "ext", entered(), stepNow, &fakeCalendar{})
		assert.Equal(t, unroutable, cmds)
	})
	t.Run("an input-free cycle cannot spin", func(t *testing.T) {
		g := graph("a", nodes{"a": schedule("b", "b", ""), "b": schedule("a", "a", "")})
		_, cmds := domain.Step(g, "a", entered(), stepNow, &fakeCalendar{answer: domain.ScheduleOpen})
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
	next, cmds := domain.Step(g, "main", digit("2"), stepNow, &fakeCalendar{})
	assert.Equal(t, domain.NodeID("second"), next)
	assert.Equal(t, []domain.Command{stopCmd, {Kind: domain.CommandRoute,
		Destination: domain.FlowDestination{Kind: domain.FlowDestFlow, Ref: "flow-2"}}}, cmds)
}
