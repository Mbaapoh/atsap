package rpc

import (
	"errors"
	"fmt"
	"slices"

	"connectrpc.com/connect"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	"atsap-api/internal/shared/wire"
)

// Flow graphs on the wire (pbx-ivr-flow-graph task 3.3, design D1, D5).

// publishedGraph is the graph a create or publish request carries: the
// graph itself, or the deprecated v1 config translated into the graph a
// stored v1 revision converts to. Exactly one must be set. The graph's
// rules are the application's GraphValidator's; a v1 config is translated
// here, so its structural refusal names the node like a graph's.
func publishedGraph(g *atsapbxv1.FlowGraph, cfg *atsapbxv1.FlowConfig) (domain.FlowGraph, error) {
	switch {
	case g != nil && cfg != nil:
		return domain.FlowGraph{}, connect.NewError(connect.CodeInvalidArgument, errors.New("set graph or config, not both"))
	case g != nil:
		return flowGraphFromProto(g), nil
	case cfg != nil:
		c, err := flowConfigFromProto(cfg)
		if err != nil {
			return domain.FlowGraph{}, err
		}
		out, err := domain.TranslateV1Request(c)
		if err != nil {
			return domain.FlowGraph{}, mapErr(fmt.Errorf("%w: %w", ports.ErrInvalidInput, err))
		}
		return out, nil
	default:
		return domain.FlowGraph{}, connect.NewError(connect.CodeInvalidArgument, errors.New("graph is required"))
	}
}

// flowGraphFromProto maps a wire graph onto the domain. A node with no
// kind maps to a node the structural rules refuse, naming it.
func flowGraphFromProto(g *atsapbxv1.FlowGraph) domain.FlowGraph {
	out := domain.FlowGraph{SchemaVersion: 2, Entry: domain.NodeID(g.GetEntry()), Nodes: make(map[domain.NodeID]domain.Node, len(g.GetNodes()))}
	for id, n := range g.GetNodes() {
		out.Nodes[domain.NodeID(id)] = flowNodeFromProto(n)
	}
	return out
}

func flowNodeFromProto(n *atsapbxv1.FlowNode) domain.Node {
	switch k := n.GetKind().(type) {
	case *atsapbxv1.FlowNode_Schedule:
		s := k.Schedule
		return domain.Node{Kind: domain.NodeSchedule, Schedule: &domain.ScheduleNode{ScheduleID: s.GetScheduleId(),
			Open: domain.NodeID(s.GetOpen()), Closed: domain.NodeID(s.GetClosed()), Holiday: domain.NodeID(s.GetHoliday())}}
	case *atsapbxv1.FlowNode_Menu:
		m := k.Menu
		menu := &domain.MenuNode{Prompt: m.GetPrompt(), TimeoutSeconds: int(m.GetTimeoutSeconds()), Retries: int(m.GetRetries()),
			DirectDial: m.GetDirectDial(), DirectDialAllow: slices.Clone(m.GetDirectDialAllow()),
			NoInput: domain.NodeID(m.GetNoInput()), Invalid: domain.NodeID(m.GetInvalid())}
		if len(m.GetOptions()) > 0 {
			menu.Options = make(map[string]domain.NodeID, len(m.GetOptions()))
			for key, to := range m.GetOptions() {
				menu.Options[key] = domain.NodeID(to)
			}
		}
		return domain.Node{Kind: domain.NodeMenu, Menu: menu}
	case *atsapbxv1.FlowNode_Play:
		return domain.Node{Kind: domain.NodePlay, Play: &domain.PlayNode{Prompt: k.Play.GetPrompt(), Next: domain.NodeID(k.Play.GetNext())}}
	case *atsapbxv1.FlowNode_Goto:
		d := k.Goto.GetDestination()
		return domain.Node{Kind: domain.NodeGoto, Goto: &domain.GotoNode{Destination: domain.FlowDestination{
			Kind: domain.FlowDestinationKind(d.GetKind()), Ref: d.GetRef()}}}
	case *atsapbxv1.FlowNode_Hangup:
		return domain.Node{Kind: domain.NodeHangup, Hangup: &domain.HangupNode{Reason: k.Hangup.GetReason()}}
	default:
		return domain.Node{}
	}
}

// flowGraphToProto answers a revision's graph; nil when it has no nodes.
func flowGraphToProto(g domain.FlowGraph) *atsapbxv1.FlowGraph {
	if len(g.Nodes) == 0 {
		return nil
	}
	out := &atsapbxv1.FlowGraph{Entry: string(g.Entry), Nodes: make(map[string]*atsapbxv1.FlowNode, len(g.Nodes))}
	for id, n := range g.Nodes {
		out.Nodes[string(id)] = flowNodeToProto(n)
	}
	return out
}

func flowNodeToProto(n domain.Node) *atsapbxv1.FlowNode {
	switch {
	case n.Kind == domain.NodeSchedule && n.Schedule != nil:
		s := n.Schedule
		return &atsapbxv1.FlowNode{Kind: &atsapbxv1.FlowNode_Schedule{Schedule: &atsapbxv1.FlowScheduleNode{
			ScheduleId: s.ScheduleID, Open: string(s.Open), Closed: string(s.Closed), Holiday: string(s.Holiday)}}}
	case n.Kind == domain.NodeMenu && n.Menu != nil:
		m := n.Menu
		menu := &atsapbxv1.FlowMenuNode{Prompt: m.Prompt, TimeoutSeconds: wire.Int32(m.TimeoutSeconds),
			Retries: wire.Int32(m.Retries), DirectDial: m.DirectDial, DirectDialAllow: slices.Clone(m.DirectDialAllow),
			NoInput: string(m.NoInput), Invalid: string(m.Invalid)}
		if len(m.Options) > 0 {
			menu.Options = make(map[string]string, len(m.Options))
			for key, to := range m.Options {
				menu.Options[key] = string(to)
			}
		}
		return &atsapbxv1.FlowNode{Kind: &atsapbxv1.FlowNode_Menu{Menu: menu}}
	case n.Kind == domain.NodePlay && n.Play != nil:
		return &atsapbxv1.FlowNode{Kind: &atsapbxv1.FlowNode_Play{Play: &atsapbxv1.FlowPlayNode{Prompt: n.Play.Prompt, Next: string(n.Play.Next)}}}
	case n.Kind == domain.NodeGoto && n.Goto != nil:
		d := n.Goto.Destination
		return &atsapbxv1.FlowNode{Kind: &atsapbxv1.FlowNode_Goto{Goto: &atsapbxv1.FlowGotoNode{
			Destination: &atsapbxv1.FlowDestination{Kind: string(d.Kind), Ref: d.Ref}}}}
	case n.Kind == domain.NodeHangup && n.Hangup != nil:
		return &atsapbxv1.FlowNode{Kind: &atsapbxv1.FlowNode_Hangup{Hangup: &atsapbxv1.FlowHangupNode{Reason: n.Hangup.Reason}}}
	default:
		return &atsapbxv1.FlowNode{}
	}
}
