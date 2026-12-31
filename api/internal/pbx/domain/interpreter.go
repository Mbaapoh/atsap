package domain

import (
	"regexp"
	"strings"
	"time"
)

// ScheduleAnswer is a schedule's state at a moment (design D4). The
// evaluation itself lives behind Calendar.
type ScheduleAnswer int

// Schedule answers. A holiday takes the holiday branch when one is set,
// otherwise the closed branch.
const (
	ScheduleClosed ScheduleAnswer = iota
	ScheduleOpen
	ScheduleHoliday
)

// Calendar answers whether a schedule is open at now. It is injected so
// Step stays pure; the caller supplies the clock.
type Calendar interface {
	Evaluate(scheduleID string, now time.Time) ScheduleAnswer
}

// Directory answers what a direct-dial menu needs to know about the
// tenant's extension numbers (design D8): how long the longest is, and
// whether any starts with the digits collected so far. A menu with an
// allow list calls Filter to restrict the directory to allowed numbers
// for both prefix and max-length checks. It is injected so Step stays
// pure; the application loads the numbers when the call arrives, and
// resolves a dialled number under RLS at call time.
type Directory interface {
	MaxExtensionLength() int
	HasExtensionPrefix(digits string) bool
	Filter(allow func(string) bool) Directory
}

// Lookups is everything Step may consult besides the revision: the
// calendar its schedules are answered with and the tenant's directory.
type Lookups interface {
	Calendar
	Directory
}

// ExtensionNumbers is the production Directory: the tenant's extension
// numbers as loaded when the call arrived.
type ExtensionNumbers []string

var _ Directory = ExtensionNumbers(nil)

// MaxExtensionLength is the length of the longest number, 0 when none.
func (n ExtensionNumbers) MaxExtensionLength() int {
	longest := 0
	for _, number := range n {
		longest = max(longest, len(number))
	}
	return longest
}

// HasExtensionPrefix reports whether any number starts with digits.
func (n ExtensionNumbers) HasExtensionPrefix(digits string) bool {
	for _, number := range n {
		if strings.HasPrefix(number, digits) {
			return true
		}
	}
	return false
}

// Filter returns the subset of numbers satisfying allow.
func (n ExtensionNumbers) Filter(allow func(string) bool) Directory {
	out := make(ExtensionNumbers, 0, len(n))
	for _, number := range n {
		if allow(number) {
			out = append(out, number)
		}
	}
	return out
}

// FlowLookups joins a calendar and a directory into Step's Lookups.
type FlowLookups struct {
	Calendar
	Directory
}

var _ Lookups = FlowLookups{}

// EventKind is what happened to the call at its current node (design D3).
type EventKind int

// Events. PlaybackFinished moves a play node on and starts a menu's
// no-input timer; RouteFailed reports that
// the session could not resolve a route target at call time (a goto's
// destination, or a direct-dialled number at a menu). InterDigitTimeout
// ends a direct-dial number being collected (design D8).
const (
	EventEntered EventKind = iota
	EventDigit
	EventTimeout
	EventPlaybackFinished
	EventPlaybackFailed
	EventRouteFailed
	EventInterDigitTimeout
)

// Event is one input to Step. Digit is set for EventDigit only.
// Collected is the direct-dial digits collected before this event, as the
// last CommandCollect handed them to the session (design D8); it is set
// for EventDigit and EventInterDigitTimeout only.
type Event struct {
	Kind      EventKind
	Digit     string
	Collected string
}

// CommandKind is what the telephony session must do next (design D3).
type CommandKind int

// Commands. The session cancels its pending timer before executing the
// commands of any step, so there is no stop-timer command. CommandCollect
// asks the session to hold Digits and start the inter-digit timer of
// Seconds, handing the digits back with the next key or timeout (D8).
const (
	CommandAnswer CommandKind = iota
	CommandPlay
	CommandStartTimer
	CommandStopPlayback
	CommandRoute
	CommandHangup
	CommandCollect
)

// Command is one instruction to the session. Only the fields matching Kind
// are set. A Play may carry Announce, media the session plays before Prompt
// in the same playback (ivr-caller-feedback D1).
type Command struct {
	Kind        CommandKind
	Announce    string
	Prompt      string
	Seconds     int
	Destination FlowDestination
	Reason      string
	Digits      string
}

// Stated reasons for ending a call inside a flow.
const (
	ReasonIVRNoInput      = "ivr_no_input"
	ReasonIVRInvalidInput = "ivr_invalid_input"
	ReasonIVRPromptFailed = "ivr_prompt_failed"
	ReasonIVRUnroutable   = "ivr_unroutable"
	ReasonIVRHangup       = "ivr_hangup"
	// ReasonIVRExternalRefused ends a call whose external destination the
	// placement path refused at dial time (design D9).
	ReasonIVRExternalRefused = "ivr_external_refused"
	// ReasonVoicemailUnavailable ends a call whose mailbox destination is
	// missing or disabled at call time (pbx-voicemail design D3).
	ReasonVoicemailUnavailable = "voicemail_unavailable"
)

// AnnounceInvalidOption is the stock Asterisk core sound a menu plays
// before re-prompting after invalid input (ivr-caller-feedback D1, D2). It
// is engine-side only, never flow data.
const AnnounceInvalidOption = "sound:pm-invalid-option"

// DefaultMenuTimeoutSeconds is the wait for a key when a menu sets none.
const DefaultMenuTimeoutSeconds = 5

// DirectDialInterDigitSeconds is the wait for the next key of a
// direct-dial number before what was collected is taken (design D8).
const DirectDialInterDigitSeconds = 2

// FlowDestExtensionNumber is a direct-dialled extension number (design
// D8). Only the interpreter produces it, never an author: it is not in the
// destination registry, so publish refuses it. pbx resolves the number at
// call time under the tenant's RLS scope.
const FlowDestExtensionNumber FlowDestinationKind = "extension_number"

// Step is the pure flow interpreter (design D3): given the pinned revision,
// the call's current node, the attempts made at it and an event, it returns
// the node the call is now at, the new attempts count and the commands to
// execute. It does no I/O and reads no clock.
//
// A menu plays its prompt and starts its no-input timer when the prompt
// finishes (ivr-caller-feedback 1.5); the first key, during the prompt or
// after it, or the timeout stops the prompt and decides. An unmatched key
// or a timeout replays the prompt (its timer again starting at the end)
// while attempts < Retries (one
// count shared by both, D8), the replay after invalid input preceded by
// the invalid-option announcement (ivr-caller-feedback D2); the event
// that exhausts the retries takes its own branch (invalid or no-input),
// with no announcement, or ends the call with its stated reason. Retries 0 is today's behaviour (D-90). The count is zero whenever
// the call enters or leaves a node. A branch that cannot be followed ends
// the call with ivr_unroutable rather than leaving it silent.
//
// A direct-dial menu also collects extension numbers (D8, see
// stepDirectDial); a dialled number is routed with the call left at the
// menu, so a RouteFailed there is invalid input against the same count.
func Step(rev FlowGraph, node NodeID, attempts int, ev Event, now time.Time, cal Lookups) (NodeID, int, []Command) {
	if ev.Kind == EventPlaybackFailed {
		return node, attempts, []Command{hangup(ReasonIVRPromptFailed)}
	}
	if ev.Kind == EventEntered {
		next, cmds := advance(rev, node, now, cal)
		return next, 0, answerBeforeMedia(cmds)
	}
	n, ok := rev.Nodes[node]
	if !ok {
		return node, attempts, []Command{hangup(ReasonIVRUnroutable)}
	}
	switch {
	case n.Kind == NodeMenu && n.Menu != nil:
		return stepMenu(rev, node, *n.Menu, attempts, ev, now, cal)
	case n.Kind == NodePlay && n.Play != nil:
		if ev.Kind == EventPlaybackFinished {
			next, cmds := advance(rev, n.Play.Next, now, cal)
			return next, 0, cmds
		}
	case n.Kind == NodeGoto && n.Goto != nil:
		if ev.Kind == EventRouteFailed {
			return node, attempts, []Command{hangup(ReasonIVRUnroutable)}
		}
	}
	return node, attempts, nil
}

func stepMenu(rev FlowGraph, node NodeID, m MenuNode, attempts int, ev Event, now time.Time, cal Lookups) (NodeID, int, []Command) {
	if m.DirectDial {
		var cmds []Command
		if ev, cmds = stepDirectDial(m, ev, cal); cmds != nil {
			return node, attempts, cmds
		}
	}
	var target NodeID
	var reason string
	matched := false
	switch ev.Kind {
	case EventDigit:
		target, reason = m.Invalid, ReasonIVRInvalidInput
		if to, ok := m.Options[ev.Digit]; ok {
			target, matched = to, true
		}
	case EventRouteFailed:
		// Only a dialled number is routed from a menu: one that is not
		// the tenant's is invalid input (D8).
		target, reason = m.Invalid, ReasonIVRInvalidInput
	case EventTimeout:
		target, reason = m.NoInput, ReasonIVRNoInput
	case EventPlaybackFinished:
		// The prompt is over: the caller's time to answer starts now
		// (ivr-caller-feedback 1.5). The attempts are unchanged.
		return node, attempts, []Command{menuTimer(m)}
	default:
		return node, attempts, nil
	}
	cmds := []Command{{Kind: CommandStopPlayback}}
	if !matched && attempts < m.Retries {
		prompt := menuPrompt(m)
		if reason == ReasonIVRInvalidInput {
			// A wrong choice is announced before the prompt (D2); silence is not.
			prompt[0].Announce = AnnounceInvalidOption
		}
		return node, attempts + 1, append(cmds, prompt...)
	}
	if target == "" {
		return node, 0, append(cmds, hangup(reason))
	}
	next, more := advance(rev, target, now, cal)
	return next, 0, append(cmds, more...)
}

// stepDirectDial applies a direct-dial menu's rules (design D8) to ev. It
// either returns the commands that collect or dial a number, or returns
// nil commands and the event the menu then handles as usual: the event
// itself, a lone key to take as an option (or invalid input), or
// RouteFailed for a number no extension starts with (invalid input).
//
// A digit 0-9 is collected while some extension number starts with the
// digits so far, up to the longest number; a single key that is also an
// option waits for the inter-digit timeout before the option is taken. #
// ends a number being collected; * and a leading # are keys, never part of
// a number. The inter-digit timeout dials what was collected.
func stepDirectDial(m MenuNode, ev Event, dir Directory) (Event, []Command) {
	switch {
	case ev.Kind == EventInterDigitTimeout && ev.Collected == "":
		return ev, nil
	case ev.Kind == EventInterDigitTimeout:
		if _, option := m.Options[ev.Collected]; option && len(ev.Collected) == 1 {
			return Event{Kind: EventDigit, Digit: ev.Collected}, nil
		}
		if !m.AllowsDirectDial(ev.Collected) {
			return Event{Kind: EventRouteFailed}, nil
		}
		return ev, dialNumber(ev.Collected)
	case ev.Kind != EventDigit:
		return ev, nil
	case ev.Digit == "#" && ev.Collected != "":
		if !m.AllowsDirectDial(ev.Collected) {
			return Event{Kind: EventRouteFailed}, nil
		}
		return ev, dialNumber(ev.Collected)
	case !isDialDigit(ev.Digit):
		return Event{Kind: EventDigit, Digit: ev.Digit}, nil
	}
	if len(m.DirectDialAllow) > 0 {
		dir = dir.Filter(m.AllowsDirectDial)
	}
	number := ev.Collected + ev.Digit
	if !dir.HasExtensionPrefix(number) {
		if ev.Collected == "" {
			return ev, nil // an option or invalid input, as without direct dial
		}
		return Event{Kind: EventRouteFailed}, nil
	}
	_, option := m.Options[number]
	waitForOption := option && ev.Collected == ""
	if !waitForOption && len(number) >= dir.MaxExtensionLength() {
		return ev, dialNumber(number)
	}
	return ev, []Command{{Kind: CommandStopPlayback},
		{Kind: CommandCollect, Digits: number, Seconds: DirectDialInterDigitSeconds}}
}

func isDialDigit(k string) bool { return len(k) == 1 && k[0] >= '0' && k[0] <= '9' }

// dialNumber routes a direct-dialled number. The call stays at the menu
// with its attempts, so an unknown number is invalid input there.
func dialNumber(number string) []Command {
	return []Command{{Kind: CommandStopPlayback},
		{Kind: CommandRoute, Destination: FlowDestination{Kind: FlowDestExtensionNumber, Ref: number}}}
}

// menuPrompt plays a menu's prompt. Its timer starts when the prompt
// finishes (menuTimer, on PlaybackFinished), so a long prompt or an
// announced re-prompt never eats into the caller's time to answer.
func menuPrompt(m MenuNode) []Command {
	return []Command{{Kind: CommandPlay, Prompt: m.Prompt}}
}

// menuTimer starts a menu's no-input timer, the default when it sets none.
func menuTimer(m MenuNode) Command {
	timeout := m.TimeoutSeconds
	if timeout <= 0 {
		timeout = DefaultMenuTimeoutSeconds
	}
	return Command{Kind: CommandStartTimer, Seconds: timeout}
}

// advance enters a node and follows schedules until the call waits on a
// menu or play node, or leaves the flow at a goto or hangup.
func advance(rev FlowGraph, id NodeID, now time.Time, cal Lookups) (NodeID, []Command) {
	for range len(rev.Nodes) + 1 {
		n, ok := rev.Nodes[id]
		if !ok {
			return id, []Command{hangup(ReasonIVRUnroutable)}
		}
		switch {
		case n.Kind == NodeSchedule && n.Schedule != nil:
			next := scheduleBranch(*n.Schedule, cal.Evaluate(n.Schedule.ScheduleID, now))
			if next == "" {
				return id, []Command{hangup(ReasonIVRUnroutable)}
			}
			id = next
		case n.Kind == NodeMenu && n.Menu != nil:
			return id, menuPrompt(*n.Menu)
		case n.Kind == NodePlay && n.Play != nil:
			return id, []Command{{Kind: CommandPlay, Prompt: n.Play.Prompt}}
		case n.Kind == NodeGoto && n.Goto != nil:
			return id, []Command{gotoCommand(n.Goto.Destination)}
		case n.Kind == NodeHangup && n.Hangup != nil:
			return id, []Command{hangup(stableReason(n.Hangup.Reason))}
		default:
			return id, []Command{hangup(ReasonIVRUnroutable)}
		}
	}
	// Only an input-free cycle gets here; publish refuses one (D6).
	return id, []Command{hangup(ReasonIVRUnroutable)}
}

func scheduleBranch(s ScheduleNode, answer ScheduleAnswer) NodeID {
	switch answer {
	case ScheduleOpen:
		return s.Open
	case ScheduleHoliday:
		if s.Holiday != "" {
			return s.Holiday
		}
	case ScheduleClosed:
	}
	return s.Closed
}

func gotoCommand(d FlowDestination) Command {
	switch {
	case d.Kind == FlowDestHangup:
		return hangup(stableReason(d.Ref))
	case d.Kind == FlowDestVoicemailMain:
		return Command{Kind: CommandRoute, Destination: d}
	case d.Ref == "":
		return hangup(ReasonIVRUnroutable)
	}
	return Command{Kind: CommandRoute, Destination: d}
}

// answerBeforeMedia answers the caller before the first prompt when the
// call enters a flow. A flow that only routes is not answered, exactly as
// a schedule-only flow rings its extension today.
func answerBeforeMedia(cmds []Command) []Command {
	for i, c := range cmds {
		if c.Kind == CommandPlay {
			out := make([]Command, 0, len(cmds)+1)
			out = append(out, cmds[:i]...)
			out = append(out, Command{Kind: CommandAnswer})
			return append(out, cmds[i:]...)
		}
	}
	return cmds
}

// reasonCode is the shape of a termination reason: a short snake_case
// code, safe to store on the call record and to report on.
var reasonCode = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// HangupReason is the hang-up reason of a hangup destination: its ref
// when it is a stable snake_case code, else ivr_hangup.
func HangupReason(ref string) string { return stableReason(ref) }

// stableReason keeps an author's reason only when it is a reason code;
// free text (or nothing) ends the call as ivr_hangup.
func stableReason(r string) string {
	if reasonCode.MatchString(r) {
		return r
	}
	return ReasonIVRHangup
}

func hangup(reason string) Command { return Command{Kind: CommandHangup, Reason: reason} }
