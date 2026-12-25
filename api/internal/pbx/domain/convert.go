package domain

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	shareddomain "atsap-api/internal/shared/domain"
)

// Node ids of a converted v1 row. They are fixed, and an extension's goto
// node is named after the extension, so the same row always converts to the
// same graph and a reused extension is one node.
const (
	v1HoursNode      NodeID = "hours"
	v1MenuNode       NodeID = "menu"
	v1UnroutableNode NodeID = "unroutable"
	v1ExtNodePrefix         = "ext-"
)

// v1SchedulePrefix marks the synthetic schedule a v1 row's UTC window
// converts to; it cannot collide with a stored schedule's id.
const v1SchedulePrefix = "v1-utc-"

// V1ScheduleID names the synthetic schedule for a v1 UTC window (design
// D5): the window on all seven days, open all day when start equals end.
func V1ScheduleID(startMinute, endMinute int) string {
	return fmt.Sprintf("%s%04d-%04d", v1SchedulePrefix, startMinute, endMinute)
}

// EvaluateV1Schedule answers a synthetic v1 schedule at now, exactly as
// the v1 router did: a holiday first, then the UTC window. ok is false when
// the id is not a v1 window, so a Calendar can fall through to the stored
// schedules.
func EvaluateV1Schedule(scheduleID string, now time.Time, holiday bool) (answer ScheduleAnswer, ok bool) {
	start, end, ok := parseV1ScheduleID(scheduleID)
	if !ok {
		return ScheduleClosed, false
	}
	if holiday {
		return ScheduleHoliday, true
	}
	if start == end {
		return ScheduleOpen, true
	}
	minute := now.UTC().Hour()*60 + now.UTC().Minute()
	var open bool
	if start < end {
		open = minute >= start && minute < end
	} else {
		open = minute >= start || minute < end
	}
	if open {
		return ScheduleOpen, true
	}
	return ScheduleClosed, true
}

func parseV1ScheduleID(id string) (start, end int, ok bool) {
	rest, ok := strings.CutPrefix(id, v1SchedulePrefix)
	if !ok {
		return 0, 0, false
	}
	a, b, ok := strings.Cut(rest, "-")
	if !ok {
		return 0, 0, false
	}
	start, errA := strconv.Atoi(a)
	end, errB := strconv.Atoi(b)
	const day = 24 * 60
	if errA != nil || errB != nil || start < 0 || start >= day || end < 0 || end >= day {
		return 0, 0, false
	}
	// One spelling per window: "+540" or "0540" would parse to the same
	// window, so only the canonical form is accepted.
	if id != V1ScheduleID(start, end) {
		return 0, 0, false
	}
	return start, end, true
}

// ConvertV1 converts a stored v1 revision to a v2 graph on read (design
// D5), preserving today's routing exactly:
//   - the entry is a schedule over the row's UTC window on every day, with
//     no holiday branch, so a holiday takes the closed branch;
//   - open goes to a menu when the row has one, else to the open extension;
//     a menu's digits and fallbacks go to their extensions, and its timeout
//     is the v1 default of 5 s when unset, with no retries;
//   - closed goes to the closed extension; any branch the row leaves empty
//     (no closed, or no open) hangs up ivr_unroutable, where the v1 router
//     refused the call.
//
// Only nodes reachable from the entry are emitted, so a menu row's open
// extension (which v1 never rings) has no node. The result is checked
// against the structural rules; a row that fails them (a menu without a
// prompt, which v1 validation never stores) is refused.
func ConvertV1(c FlowConfig) (FlowGraph, error) {
	g := FlowGraph{SchemaVersion: 2, Entry: v1HoursNode, Nodes: map[NodeID]Node{}}
	hours := &ScheduleNode{
		ScheduleID: V1ScheduleID(c.BusinessStartMinute, c.BusinessEndMinute),
		Closed:     g.v1Goto(c.ClosedExtensionID),
	}
	switch {
	case c.OpenExtensionID != nil && len(c.Menu) > 0:
		hours.Open = v1MenuNode
		g.Nodes[v1MenuNode] = Node{Kind: NodeMenu, Menu: g.v1Menu(c)}
	default:
		hours.Open = g.v1Goto(c.OpenExtensionID)
	}
	g.Nodes[v1HoursNode] = Node{Kind: NodeSchedule, Schedule: hours}
	if err := g.ValidateStructure(); err != nil {
		return FlowGraph{}, fmt.Errorf("convert v1 revision: %w", err)
	}
	return g, nil
}

func (g FlowGraph) v1Menu(c FlowConfig) *MenuNode {
	timeout := c.MenuTimeoutSeconds
	if timeout <= 0 {
		timeout = DefaultMenuTimeoutSeconds
	}
	m := &MenuNode{
		Prompt:         c.Prompt,
		TimeoutSeconds: timeout,
		Retries:        0, // v1 menus make one attempt
		Options:        make(map[string]NodeID, len(c.Menu)),
	}
	for digit, ext := range c.Menu {
		m.Options[digit] = g.v1Goto(&ext)
	}
	if c.NoInputExtensionID != nil {
		m.NoInput = g.v1Goto(c.NoInputExtensionID)
	}
	if c.InvalidExtensionID != nil {
		m.Invalid = g.v1Goto(c.InvalidExtensionID)
	}
	return m
}

// v1Goto adds the node a v1 extension reference converts to and returns
// its id: a goto to the extension, or the shared unroutable hangup when
// the reference is empty.
// v1Goto adds nodes to g.Nodes; a value receiver suffices because Nodes
// is a map, shared with the caller's graph.
func (g FlowGraph) v1Goto(ext *shareddomain.ExtensionID) NodeID {
	if ext == nil {
		g.Nodes[v1UnroutableNode] = Node{Kind: NodeHangup, Hangup: &HangupNode{Reason: ReasonIVRUnroutable}}
		return v1UnroutableNode
	}
	id := NodeID(v1ExtNodePrefix + ext.String())
	g.Nodes[id] = Node{Kind: NodeGoto, Goto: &GotoNode{
		Destination: FlowDestination{Kind: FlowDestExtension, Ref: ext.String()}}}
	return id
}

// TranslateV1Request translates a deprecated v1 publish request into the
// graph a stored v1 revision converts to (design D5), so a v1 request and
// a graph are published and refused by the same rules. A structural
// refusal is the *GraphError naming the node; the v1 field rules
// (FlowConfig.Validate) then apply.
func TranslateV1Request(c FlowConfig) (FlowGraph, error) {
	g, err := ConvertV1(c)
	if err != nil {
		var ge *GraphError
		if errors.As(err, &ge) {
			return FlowGraph{}, ge
		}
		return FlowGraph{}, err
	}
	if err := c.Validate(); err != nil {
		return FlowGraph{}, err
	}
	return g, nil
}
