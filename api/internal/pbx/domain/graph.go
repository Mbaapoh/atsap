package domain

import (
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
)

// NodeID names a node, unique within one revision (design D1).
type NodeID string

// NodeKind is one of the five node kinds (design D1).
type NodeKind string

// The five node kinds. A new behaviour is a new kind, never a script node.
const (
	NodeSchedule NodeKind = "schedule"
	NodeMenu     NodeKind = "menu"
	NodePlay     NodeKind = "play"
	NodeGoto     NodeKind = "goto"
	NodeHangup   NodeKind = "hangup"
)

// MaxMenuDepth bounds menu nesting along any path, counting flow hops
// (design D6).
const MaxMenuDepth = 5

// Menu bounds (design D1): a menu waits 1-60 s for a key and re-prompts
// 0-5 times.
const (
	MinMenuTimeoutSeconds = 1
	MaxMenuTimeoutSeconds = 60
	MaxMenuRetries        = 5
)

// ScheduleNode branches on a schedule. Holiday is optional: it falls back
// to Closed.
type ScheduleNode struct {
	ScheduleID string
	Open       NodeID
	Closed     NodeID
	Holiday    NodeID
}

// MenuNode plays a prompt and branches on a key. NoInput and Invalid are
// optional: without them the call ends with a stated reason.
type MenuNode struct {
	Prompt          string
	TimeoutSeconds  int
	Retries         int
	Options         map[string]NodeID
	DirectDial      bool
	DirectDialAllow []string
	NoInput         NodeID
	Invalid         NodeID
}

// PlayNode plays a prompt then moves on.
type PlayNode struct {
	Prompt string
	Next   NodeID
}

// GotoNode hands the call to a destination; it ends the flow.
type GotoNode struct {
	Destination FlowDestination
}

// HangupNode ends the call with a stated reason.
type HangupNode struct {
	Reason string
}

// Node is one step of a flow. Exactly the payload matching Kind is set.
type Node struct {
	Kind     NodeKind
	Schedule *ScheduleNode
	Menu     *MenuNode
	Play     *PlayNode
	Goto     *GotoNode
	Hangup   *HangupNode
}

// FlowGraph is a v2 revision: an entry and its nodes (design D1).
type FlowGraph struct {
	SchemaVersion int
	Entry         NodeID
	Nodes         map[NodeID]Node
}

// Graph structure errors (design D6). Each refusal is a *GraphError naming
// the node.
var (
	ErrGraphEntryMissing      = errors.New("flow entry is missing")
	ErrGraphNodeInvalid       = errors.New("node kind and payload do not match")
	ErrGraphMenuPromptMissing = errors.New("menu needs a prompt")
	ErrGraphPlayPromptMissing = errors.New("play needs a prompt")
	ErrGraphDeadEnd           = errors.New("node is a dead end")
	ErrGraphNodeMissing       = errors.New("node points to a missing node")
	ErrGraphNodeUnreachable   = errors.New("node is unreachable from the entry")
	ErrGraphInputFreeCycle    = errors.New("cycle can be taken without caller input")
	ErrGraphTooDeep           = errors.New("menus are nested too deep")
	ErrGraphMenuTimeout       = errors.New("menu timeout must be 1-60 seconds")
	ErrGraphMenuRetries       = errors.New("menu retries must be 0-5")
)

// Cross-aggregate refusals (design D6), raised by the application's
// publish validator. A reference the publishing tenant cannot see, its own
// missing object or another tenant's, is "not found" with the same message
// either way (INV-10). The refusal names the node, and a converted v1
// graph's node ids embed the extension id (ext-<uuid>), so a v1 refusal
// can echo that reference; it is the caller's own input, identical for a
// missing and a foreign object, so it reveals nothing about existence.
var (
	ErrGraphExtensionNotFound = errors.New("extension not found")
	ErrGraphFlowNotFound      = errors.New("flow not found")
	ErrGraphScheduleNotFound  = errors.New("schedule not found")
	ErrGraphExternalRefused   = errors.New("external number is refused by the outbound policy")
	ErrGraphFlowCycle         = errors.New("flow destinations form a cycle")
	ErrGraphQueueNotFound     = errors.New("queue not found")
	ErrGraphQueueDisabled     = errors.New("queue is disabled")
	ErrGraphMailboxNotFound   = errors.New("mailbox not found")
	ErrGraphMailboxDisabled   = errors.New("mailbox is disabled")
)

// GraphError is a structural refusal naming the node at fault.
type GraphError struct {
	Node NodeID
	Err  error
}

func (e *GraphError) Error() string { return fmt.Sprintf("node %q: %v", e.Node, e.Err) }

func (e *GraphError) Unwrap() error { return e.Err }

func refuse(id NodeID, err error) error { return &GraphError{Node: id, Err: err} }

// RefuseNode names the node at fault for a refusal found outside the
// structural rules (the application's cross-aggregate checks).
func RefuseNode(id NodeID, err error) error { return refuse(id, err) }

// edge is a step from one node to another. input is true when taking it
// needs the caller to press a digit.
type edge struct {
	to    NodeID
	input bool
}

// ValidateStructure applies the pure structural rules of design D6. The
// cross-aggregate rules (destinations, schedules, flow hops) are the
// application's. Nodes are visited in sorted order so the refusal is stable.
func (g FlowGraph) ValidateStructure() error {
	if _, ok := g.Nodes[g.Entry]; g.Entry == "" || !ok {
		return refuse(g.Entry, ErrGraphEntryMissing)
	}
	ids := g.sortedIDs()
	for _, id := range ids {
		if err := g.checkNode(id); err != nil {
			return err
		}
	}
	order := g.walk()
	for _, id := range ids {
		if _, ok := order.seen[id]; !ok {
			return refuse(id, ErrGraphNodeUnreachable)
		}
	}
	if err := g.checkInputFreeCycles(ids); err != nil {
		return err
	}
	return g.checkDepth(order)
}

func (g FlowGraph) sortedIDs() []NodeID {
	ids := make([]NodeID, 0, len(g.Nodes))
	for id := range g.Nodes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// checkNode refuses a malformed node, a menu or play without a prompt, a dead end
// and a step to a missing node.
func (g FlowGraph) checkNode(id NodeID) error {
	n := g.Nodes[id]
	var required []NodeID
	switch {
	case n.Kind == NodeSchedule && n.Schedule != nil:
		required = []NodeID{n.Schedule.Open, n.Schedule.Closed}
	case n.Kind == NodeMenu && n.Menu != nil:
		if n.Menu.Prompt == "" {
			return refuse(id, ErrGraphMenuPromptMissing)
		}
		for _, key := range sortedKeys(n.Menu.Options) {
			required = append(required, n.Menu.Options[key])
		}
	case n.Kind == NodePlay && n.Play != nil:
		if n.Play.Prompt == "" {
			return refuse(id, ErrGraphPlayPromptMissing)
		}
		required = []NodeID{n.Play.Next}
	case n.Kind == NodeGoto && n.Goto != nil, n.Kind == NodeHangup && n.Hangup != nil:
		return nil
	default:
		return refuse(id, ErrGraphNodeInvalid)
	}
	if slices.Contains(required, "") {
		return refuse(id, ErrGraphDeadEnd)
	}
	for _, e := range g.edges(id) {
		if _, ok := g.Nodes[e.to]; !ok {
			return refuse(id, ErrGraphNodeMissing)
		}
	}
	return nil
}

// edges lists a node's outgoing steps in a fixed order, skipping optional
// branches that are unset. Only a menu's digit options and its invalid
// branch need caller input; no_input is taken on a timeout.
func (g FlowGraph) edges(id NodeID) []edge {
	n := g.Nodes[id]
	var out []edge
	add := func(to NodeID, input bool) {
		if to != "" {
			out = append(out, edge{to: to, input: input})
		}
	}
	switch n.Kind {
	case NodeSchedule:
		add(n.Schedule.Open, false)
		add(n.Schedule.Closed, false)
		add(n.Schedule.Holiday, false)
	case NodeMenu:
		for _, key := range sortedKeys(n.Menu.Options) {
			add(n.Menu.Options[key], true)
		}
		add(n.Menu.NoInput, false)
		add(n.Menu.Invalid, true)
	case NodePlay:
		add(n.Play.Next, false)
	case NodeGoto, NodeHangup:
	}
	return out
}

// walkOrder is the result of a depth-first walk from the entry: the nodes
// reached, in reverse post-order, and the back edges (steps to a node still
// on the path).
type walkOrder struct {
	seen map[NodeID]struct{}
	topo []NodeID
	back map[[2]NodeID]bool
}

// walk does a depth-first walk from the entry over every step.
func (g FlowGraph) walk() walkOrder {
	w := walkOrder{seen: map[NodeID]struct{}{}, back: map[[2]NodeID]bool{}}
	onPath := map[NodeID]bool{}
	var post []NodeID
	var visit func(id NodeID)
	visit = func(id NodeID) {
		w.seen[id] = struct{}{}
		onPath[id] = true
		for _, e := range g.edges(id) {
			if onPath[e.to] {
				w.back[[2]NodeID{id, e.to}] = true
				continue
			}
			if _, ok := w.seen[e.to]; !ok {
				visit(e.to)
			}
		}
		delete(onPath, id)
		post = append(post, id)
	}
	visit(g.Entry)
	slices.Reverse(post)
	w.topo = post
	return w
}

// checkInputFreeCycles refuses a cycle made only of steps that need no
// caller input, naming the node the cycle closes on.
func (g FlowGraph) checkInputFreeCycles(ids []NodeID) error {
	const (
		unvisited = iota
		active
		done
	)
	state := map[NodeID]int{}
	var visit func(id NodeID) error
	visit = func(id NodeID) error {
		state[id] = active
		for _, e := range g.edges(id) {
			if e.input {
				continue
			}
			switch state[e.to] {
			case active:
				return refuse(e.to, ErrGraphInputFreeCycle)
			case unvisited:
				if err := visit(e.to); err != nil {
					return err
				}
			}
		}
		state[id] = done
		return nil
	}
	for _, id := range ids {
		if state[id] == unvisited {
			if err := visit(id); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkDepth counts menus along every path from the entry, ignoring back
// edges (a digit option back to an ancestor is not deeper nesting), and
// refuses the first menu past MaxMenuDepth.
func (g FlowGraph) checkDepth(w walkOrder) error {
	depth := g.depths(w)
	for _, id := range w.topo {
		if g.Nodes[id].Kind == NodeMenu && depth[id] > MaxMenuDepth {
			return refuse(id, ErrGraphTooDeep)
		}
	}
	return nil
}

// MenuDepths counts, for every node reached from the entry, the menus on
// the deepest path to it, the node included. A digit option back to an
// ancestor does not deepen it. The application adds a referenced flow's
// depth at its goto node (design D6). Call it on a graph that passed
// ValidateStructure.
func (g FlowGraph) MenuDepths() map[NodeID]int {
	return g.depths(g.walk())
}

func (g FlowGraph) depths(w walkOrder) map[NodeID]int {
	depth := make(map[NodeID]int, len(w.topo))
	for _, id := range w.topo {
		d := depth[id] // every reached node gets an entry, menu or not
		if g.Nodes[id].Kind == NodeMenu {
			d++
		}
		depth[id] = d
		for _, e := range g.edges(id) {
			if !w.back[[2]NodeID{id, e.to}] && depth[id] > depth[e.to] {
				depth[e.to] = depth[id]
			}
		}
	}
	return depth
}

// ValidateMenuLimits refuses a menu whose timeout or retries fall outside
// design D1's bounds, naming the menu. Nodes are visited in sorted order.
func (g FlowGraph) ValidateMenuLimits() error {
	for _, id := range g.sortedIDs() {
		m := g.Nodes[id].Menu
		if g.Nodes[id].Kind != NodeMenu || m == nil {
			continue
		}
		if m.TimeoutSeconds < MinMenuTimeoutSeconds || m.TimeoutSeconds > MaxMenuTimeoutSeconds {
			return refuse(id, ErrGraphMenuTimeout)
		}
		if m.Retries < 0 || m.Retries > MaxMenuRetries {
			return refuse(id, ErrGraphMenuRetries)
		}
		if err := ValidateDirectDialAllow(m.DirectDialAllow); err != nil {
			return refuse(id, err)
		}
	}
	return nil
}

func sortedKeys(m map[string]NodeID) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// RoutesTo reports whether any goto node of the revision hands the call to
// d. The deletion guards (design D7) ask it of each active revision: a menu
// option, a fallback or a schedule branch reaches a destination only
// through a goto node, so scanning those finds every use.
func (g FlowGraph) RoutesTo(d FlowDestination) bool {
	for _, n := range g.Nodes {
		if n.Kind == NodeGoto && n.Goto != nil && n.Goto.Destination == d {
			return true
		}
	}
	return false
}

// RoutesToMailbox reports whether any goto node of the revision hands the
// call to mailbox id (pbx-voicemail design D3). Parses the JSON ref so
// formatting differences cannot hide a reference.
func (g FlowGraph) RoutesToMailbox(id uuid.UUID) bool {
	for _, n := range g.Nodes {
		if n.Kind != NodeGoto || n.Goto == nil || n.Goto.Destination.Kind != FlowDestVoicemail {
			continue
		}
		ref, err := ParseVoicemailRef(n.Goto.Destination.Ref)
		if err == nil && ref.MailboxID == id {
			return true
		}
	}
	return false
}

// UsesSchedule reports whether any schedule node of the revision branches
// on the schedule with this id. The schedule delete guard (design D7) asks
// it of each active revision.
func (g FlowGraph) UsesSchedule(id string) bool {
	for _, n := range g.Nodes {
		if n.Kind == NodeSchedule && n.Schedule != nil && n.Schedule.ScheduleID == id {
			return true
		}
	}
	return false
}
