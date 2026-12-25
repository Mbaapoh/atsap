package domain

import (
	"regexp"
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

// EventKind is what happened to the call at its current node (design D3).
type EventKind int

// Events. PlaybackFinished moves a play node on; RouteFailed reports that
// the session could not resolve a goto's destination at call time.
const (
	EventEntered EventKind = iota
	EventDigit
	EventTimeout
	EventPlaybackFinished
	EventPlaybackFailed
	EventRouteFailed
)

// Event is one input to Step. Digit is set for EventDigit only.
type Event struct {
	Kind  EventKind
	Digit string
}

// CommandKind is what the telephony session must do next (design D3).
type CommandKind int

// Commands. The session cancels its pending timer before executing the
// commands of any step, so there is no stop-timer command.
const (
	CommandAnswer CommandKind = iota
	CommandPlay
	CommandStartTimer
	CommandStopPlayback
	CommandRoute
	CommandHangup
)

// Command is one instruction to the session. Only the field matching Kind
// is set.
type Command struct {
	Kind        CommandKind
	Prompt      string
	Seconds     int
	Destination FlowDestination
	Reason      string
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
)

// DefaultMenuTimeoutSeconds is the wait for a key when a menu sets none.
const DefaultMenuTimeoutSeconds = 5

// Step is the pure flow interpreter (design D3): given the pinned revision,
// the call's current node, the attempts made at it and an event, it returns
// the node the call is now at, the new attempts count and the commands to
// execute. It does no I/O and reads no clock.
//
// A menu plays its prompt and starts its timer together; the first key or
// timeout stops the prompt and decides. An unmatched key or a timeout
// replays the prompt and restarts the timer while attempts < Retries (one
// count shared by both, D8); the event that exhausts the retries takes its
// own branch (invalid or no-input), or ends the call with its stated
// reason. Retries 0 is today's behaviour (D-90). The count is zero whenever
// the call enters or leaves a node. A branch that cannot be followed ends
// the call with ivr_unroutable rather than leaving it silent.
func Step(rev FlowGraph, node NodeID, attempts int, ev Event, now time.Time, cal Calendar) (NodeID, int, []Command) {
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

func stepMenu(rev FlowGraph, node NodeID, m MenuNode, attempts int, ev Event, now time.Time, cal Calendar) (NodeID, int, []Command) {
	var target NodeID
	var reason string
	matched := false
	switch ev.Kind {
	case EventDigit:
		target, reason = m.Invalid, ReasonIVRInvalidInput
		if to, ok := m.Options[ev.Digit]; ok {
			target, matched = to, true
		}
	case EventTimeout:
		target, reason = m.NoInput, ReasonIVRNoInput
	default:
		return node, attempts, nil
	}
	cmds := []Command{{Kind: CommandStopPlayback}}
	if !matched && attempts < m.Retries {
		return node, attempts + 1, append(cmds, menuPrompt(m)...)
	}
	if target == "" {
		return node, 0, append(cmds, hangup(reason))
	}
	next, more := advance(rev, target, now, cal)
	return next, 0, append(cmds, more...)
}

// menuPrompt plays a menu's prompt and starts its timer together.
func menuPrompt(m MenuNode) []Command {
	timeout := m.TimeoutSeconds
	if timeout <= 0 {
		timeout = DefaultMenuTimeoutSeconds
	}
	return []Command{
		{Kind: CommandPlay, Prompt: m.Prompt},
		{Kind: CommandStartTimer, Seconds: timeout},
	}
}

// advance enters a node and follows schedules until the call waits on a
// menu or play node, or leaves the flow at a goto or hangup.
func advance(rev FlowGraph, id NodeID, now time.Time, cal Calendar) (NodeID, []Command) {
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

// stableReason keeps an author's reason only when it is a reason code;
// free text (or nothing) ends the call as ivr_hangup.
func stableReason(r string) string {
	if reasonCode.MatchString(r) {
		return r
	}
	return ReasonIVRHangup
}

func hangup(reason string) Command { return Command{Kind: CommandHangup, Reason: reason} }
