package domain_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

type nodes = map[domain.NodeID]domain.Node

func gotoExt(ref string) domain.Node {
	return domain.Node{Kind: domain.NodeGoto, Goto: &domain.GotoNode{
		Destination: domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: ref}}}
}

func play(next domain.NodeID) domain.Node {
	return domain.Node{Kind: domain.NodePlay, Play: &domain.PlayNode{Prompt: "hello", Next: next}}
}

func menu(opts map[string]domain.NodeID) domain.Node {
	return domain.Node{Kind: domain.NodeMenu, Menu: &domain.MenuNode{
		Prompt: "press", TimeoutSeconds: 5, Retries: 2, Options: opts}}
}

func graph(entry domain.NodeID, n nodes) domain.FlowGraph {
	return domain.FlowGraph{SchemaVersion: 2, Entry: entry, Nodes: n}
}

// Spec scenarios (design D1, D6 structural rules): "A menu without a prompt
// is refused", "An unreachable node is refused", "A dead end is refused",
// "A closed flow with no destination refuses", "A bad destination is
// refused", "A cycle without caller input is refused". Each refusal names
// the node.
func TestGraph_StructuralRefusalsNameTheNode(t *testing.T) {
	hangup := domain.Node{Kind: domain.NodeHangup, Hangup: &domain.HangupNode{Reason: "done"}}
	noPrompt := menu(map[string]domain.NodeID{"1": "ext"})
	noPrompt.Menu.Prompt = ""
	noPlayPrompt := play("bye")
	noPlayPrompt.Play.Prompt = ""

	cases := []struct {
		name  string
		g     domain.FlowGraph
		err   error           // nil means accepted
		nodes []domain.NodeID // the refusal names exactly this node (one entry)
	}{
		{name: "valid schedule, menu, play, goto, hangup", g: graph("hours", nodes{
			"hours": {Kind: domain.NodeSchedule, Schedule: &domain.ScheduleNode{
				ScheduleID: "s1", Open: "main", Closed: "closedmsg"}},
			"main":      menu(map[string]domain.NodeID{"1": "ext", "#": "bye"}),
			"closedmsg": play("bye"),
			"ext":       gotoExt("e1"),
			"bye":       hangup,
		})},
		{name: "entry missing", g: graph("", nodes{"ext": gotoExt("e1")}),
			err: domain.ErrGraphEntryMissing},
		{name: "entry names no node", g: graph("ghost", nodes{"ext": gotoExt("e1")}),
			err: domain.ErrGraphEntryMissing},
		{name: "menu without prompt", g: graph("m", nodes{"m": noPrompt, "ext": gotoExt("e1")}),
			err: domain.ErrGraphMenuPromptMissing, nodes: []domain.NodeID{"m"}},
		{name: "play without prompt", g: graph("p", nodes{"p": noPlayPrompt, "bye": hangup}),
			err: domain.ErrGraphPlayPromptMissing, nodes: []domain.NodeID{"p"}},
		{name: "unreachable node", g: graph("ext", nodes{"ext": gotoExt("e1"), "orphan": hangup}),
			err: domain.ErrGraphNodeUnreachable, nodes: []domain.NodeID{"orphan"}},
		{name: "play without next", g: graph("p", nodes{"p": play("")}),
			err: domain.ErrGraphDeadEnd, nodes: []domain.NodeID{"p"}},
		{name: "option with no node", g: graph("m", nodes{"m": menu(map[string]domain.NodeID{"1": ""})}),
			err: domain.ErrGraphDeadEnd, nodes: []domain.NodeID{"m"}},
		{name: "schedule without closed is a dead end", g: graph("hours", nodes{
			"hours": {Kind: domain.NodeSchedule, Schedule: &domain.ScheduleNode{ScheduleID: "s1", Open: "ext"}},
			"ext":   gotoExt("e1"),
		}), err: domain.ErrGraphDeadEnd, nodes: []domain.NodeID{"hours"}},
		{name: "schedule without open is a dead end", g: graph("hours", nodes{
			"hours": {Kind: domain.NodeSchedule, Schedule: &domain.ScheduleNode{ScheduleID: "s1", Closed: "ext"}},
			"ext":   gotoExt("e1"),
		}), err: domain.ErrGraphDeadEnd, nodes: []domain.NodeID{"hours"}},
		{name: "holiday, no_input and invalid are optional", g: graph("hours", nodes{
			"hours": {Kind: domain.NodeSchedule, Schedule: &domain.ScheduleNode{
				ScheduleID: "s1", Open: "m", Closed: "ext"}},
			"m":   menu(map[string]domain.NodeID{"1": "ext"}),
			"ext": gotoExt("e1"),
		})},
		{name: "option to a missing node", g: graph("m", nodes{"m": menu(map[string]domain.NodeID{"1": "ghost"})}),
			err: domain.ErrGraphNodeMissing, nodes: []domain.NodeID{"m"}},
		{name: "play/goto cycle refused", g: graph("a", nodes{"a": play("b"), "b": play("a")}),
			err: domain.ErrGraphInputFreeCycle, nodes: []domain.NodeID{"a"}},
		{name: "menu fallback cycle refused", g: graph("m", nodes{
			"m": {Kind: domain.NodeMenu, Menu: &domain.MenuNode{Prompt: "p", TimeoutSeconds: 5,
				Options: map[string]domain.NodeID{"1": "ext"}, NoInput: "again"}},
			"again": play("m"),
			"ext":   gotoExt("e1"),
		}), err: domain.ErrGraphInputFreeCycle, nodes: []domain.NodeID{"again"}},
		{name: "kind and payload mismatch", g: graph("m", nodes{
			"m":   {Kind: domain.NodeMenu, Play: &domain.PlayNode{Prompt: "hello", Next: "ext"}},
			"ext": gotoExt("e1"),
		}), err: domain.ErrGraphNodeInvalid, nodes: []domain.NodeID{"m"}},
		{name: "invalid branch back to its own menu allowed (needs a key press)", g: graph("m", nodes{
			"m": {Kind: domain.NodeMenu, Menu: &domain.MenuNode{Prompt: "p", TimeoutSeconds: 5,
				Options: map[string]domain.NodeID{"1": "ext"}, Invalid: "m"}},
			"ext": gotoExt("e1"),
		})},
		{name: "digit option back to an ancestor allowed", g: graph("top", nodes{
			"top": menu(map[string]domain.NodeID{"1": "sub", "2": "ext"}),
			"sub": menu(map[string]domain.NodeID{"9": "top", "0": "sub", "1": "ext"}),
			"ext": gotoExt("e1"),
		})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.g.ValidateStructure()
			if tc.err == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, tc.err)
			if len(tc.nodes) == 0 {
				return
			}
			var ge *domain.GraphError
			require.True(t, errors.As(err, &ge), "refusal must be a *domain.GraphError naming the node")
			require.Len(t, tc.nodes, 1, "pin exactly one expected node")
			assert.Equal(t, tc.nodes[0], ge.Node)
			assert.Contains(t, err.Error(), string(ge.Node))
		})
	}
}

// Spec: "Too deep a menu is refused" — five nested menus are accepted, a
// sixth is refused and named (design D6; flow hops are counted in 3.1).
func TestGraph_MenuDepthFiveAcceptedSixRefused(t *testing.T) {
	chain := func(depth int) domain.FlowGraph {
		n := nodes{"ext": gotoExt("e1")}
		for i := 1; i <= depth; i++ {
			next := domain.NodeID("ext")
			if i < depth {
				next = domain.NodeID(fmt.Sprintf("m%d", i+1))
			}
			n[domain.NodeID(fmt.Sprintf("m%d", i))] = menu(map[string]domain.NodeID{"1": next})
		}
		return graph("m1", n)
	}
	require.Equal(t, 5, domain.MaxMenuDepth)
	require.NoError(t, chain(5).ValidateStructure())

	err := chain(6).ValidateStructure()
	require.ErrorIs(t, err, domain.ErrGraphTooDeep)
	var ge *domain.GraphError
	require.True(t, errors.As(err, &ge))
	assert.Equal(t, domain.NodeID("m6"), ge.Node)
}

// Design D1 bounds, applied at publish (task 3.1): a menu waits 1-60 s for
// a key and re-prompts 0-5 times. The refusal names the menu.
func TestGraph_MenuLimitsNameTheMenu(t *testing.T) {
	withLimits := func(timeout, retries int) domain.FlowGraph {
		m := menu(map[string]domain.NodeID{"1": "ext"})
		m.Menu.TimeoutSeconds, m.Menu.Retries = timeout, retries
		return graph("main", nodes{"main": m, "ext": gotoExt("e1")})
	}
	cases := []struct {
		name             string
		timeout, retries int
		err              error
	}{
		{name: "timeout 1 and retries 0", timeout: 1, retries: 0},
		{name: "timeout 60 and retries 5", timeout: 60, retries: 5},
		{name: "timeout 0", timeout: 0, retries: 2, err: domain.ErrGraphMenuTimeout},
		{name: "timeout 61", timeout: 61, retries: 2, err: domain.ErrGraphMenuTimeout},
		{name: "retries -1", timeout: 5, retries: -1, err: domain.ErrGraphMenuRetries},
		{name: "retries 6", timeout: 5, retries: 6, err: domain.ErrGraphMenuRetries},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := withLimits(tc.timeout, tc.retries).ValidateMenuLimits()
			if tc.err == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, tc.err)
			var ge *domain.GraphError
			require.True(t, errors.As(err, &ge))
			assert.Equal(t, domain.NodeID("main"), ge.Node)
		})
	}
}

// MenuDepths counts the menus on the deepest path from the entry to each
// node, the node included; a digit option back to an ancestor does not
// deepen it. Task 3.1 adds a referenced flow's depth at its goto node.
func TestGraph_MenuDepthsCountMenusOnTheDeepestPath(t *testing.T) {
	g := graph("m1", nodes{
		"m1":   menu(map[string]domain.NodeID{"1": "m2", "2": "hop", "9": "m1"}),
		"m2":   menu(map[string]domain.NodeID{"1": "hop", "0": "m1"}),
		"hop":  gotoExt("e1"),
		"lone": gotoExt("e2"),
	})
	g.Nodes["m1"].Menu.Options["3"] = "lone"
	require.NoError(t, g.ValidateStructure())
	assert.Equal(t, map[domain.NodeID]int{"m1": 1, "m2": 2, "hop": 2, "lone": 1}, g.MenuDepths())
}

// Design D7: a deletion guard asks whether a revision routes to a
// destination; any goto node naming it counts, whatever leads there.
func TestFlowGraph_RoutesTo(t *testing.T) {
	ext := domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: "e1"}
	g := domain.FlowGraph{SchemaVersion: 2, Entry: "menu", Nodes: nodes{
		"menu": {Kind: domain.NodeMenu, Menu: &domain.MenuNode{Prompt: "p", Options: map[string]domain.NodeID{"1": "bye"}, NoInput: "late"}},
		"late": gotoExt("e1"),
		"bye":  {Kind: domain.NodeHangup, Hangup: &domain.HangupNode{Reason: "bye"}},
	}}
	assert.True(t, g.RoutesTo(ext), "a menu fallback to the extension routes to it")
	assert.False(t, g.RoutesTo(domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: "e2"}))
	assert.False(t, g.RoutesTo(domain.FlowDestination{Kind: domain.FlowDestFlow, Ref: "e1"}))
}

// Design D7: the schedule delete asks whether a revision uses a schedule;
// any schedule node naming it counts.
func TestFlowGraph_UsesSchedule(t *testing.T) {
	g := domain.FlowGraph{SchemaVersion: 2, Entry: "hours", Nodes: nodes{
		"hours": {Kind: domain.NodeSchedule, Schedule: &domain.ScheduleNode{ScheduleID: "s1", Open: "bye", Closed: "bye"}},
		"bye":   {Kind: domain.NodeHangup, Hangup: &domain.HangupNode{Reason: "bye"}},
	}}
	assert.True(t, g.UsesSchedule("s1"))
	assert.False(t, g.UsesSchedule("s2"))
	assert.False(t, domain.FlowGraph{}.UsesSchedule("s1"), "an empty revision uses nothing")
}

// pbx-voicemail 3.4: extension delete asks whether any active revision
// routes to its mailbox (parsing the JSON VoicemailRef).
func TestFlowGraph_RoutesToMailbox(t *testing.T) {
	mb1, mb2 := uuid.New(), uuid.New()
	g := domain.FlowGraph{SchemaVersion: 2, Entry: "vm", Nodes: nodes{
		"vm": {Kind: domain.NodeGoto, Goto: &domain.GotoNode{
			Destination: domain.FlowDestination{Kind: domain.FlowDestVoicemail, Ref: domain.VoicemailRef{MailboxID: mb1}.String()},
		}},
	}}
	assert.True(t, g.RoutesToMailbox(mb1))
	assert.False(t, g.RoutesToMailbox(mb2))
	assert.False(t, domain.FlowGraph{}.RoutesToMailbox(mb1))
}
