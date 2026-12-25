package postgres

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"atsap-api/internal/pbx/domain"
)

// Revision storage forms (design D5). A v1 row has only the 0025 columns
// and is converted on read; a v2 row carries its graph document.
const (
	revisionSchemaV1 = 1
	revisionSchemaV2 = 2
)

// errRevisionSchemaUnknown refuses a revision this build cannot read.
var errRevisionSchemaUnknown = errors.New("flow revision has an unknown schema version")

// revisionGraph returns a stored revision as a v2 graph: a v1 row is
// converted from its columns, a v2 row is decoded, and any other version
// is refused rather than guessed at.
func revisionGraph(schemaVersion int, raw []byte, config domain.FlowConfig) (domain.FlowGraph, error) {
	switch schemaVersion {
	case revisionSchemaV1:
		return domain.ConvertV1(config)
	case revisionSchemaV2:
		return decodeFlowGraph(raw)
	default:
		return domain.FlowGraph{}, fmt.Errorf("%w: schema version %d", errRevisionSchemaUnknown, schemaVersion)
	}
}

// The graph document. Field names are explicit and part of the stored
// format: renaming one is a new schema version, never an edit. Maps encode
// with sorted keys, so one graph always encodes to the same bytes.
type graphDoc struct {
	SchemaVersion int                `json:"schema_version"`
	Entry         string             `json:"entry"`
	Nodes         map[string]nodeDoc `json:"nodes"`
}

type nodeDoc struct {
	Kind     string       `json:"kind"`
	Schedule *scheduleDoc `json:"schedule,omitempty"`
	Menu     *menuDoc     `json:"menu,omitempty"`
	Play     *playDoc     `json:"play,omitempty"`
	Goto     *gotoDoc     `json:"goto,omitempty"`
	Hangup   *hangupDoc   `json:"hangup,omitempty"`
}

type scheduleDoc struct {
	ScheduleID string `json:"schedule_id"`
	Open       string `json:"open"`
	Closed     string `json:"closed"`
	Holiday    string `json:"holiday,omitempty"`
}

type menuDoc struct {
	Prompt         string            `json:"prompt"`
	TimeoutSeconds int               `json:"timeout_s"`
	Retries        int               `json:"retries"`
	Options        map[string]string `json:"options,omitempty"`
	DirectDial     bool              `json:"direct_dial"`
	NoInput        string            `json:"no_input,omitempty"`
	Invalid        string            `json:"invalid,omitempty"`
}

type playDoc struct {
	Prompt string `json:"prompt"`
	Next   string `json:"next"`
}

type gotoDoc struct {
	Destination destinationDoc `json:"destination"`
}

type destinationDoc struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

type hangupDoc struct {
	Reason string `json:"reason"`
}

// encodeFlowGraph writes a v2 graph document.
func encodeFlowGraph(g domain.FlowGraph) ([]byte, error) {
	if g.SchemaVersion != revisionSchemaV2 {
		return nil, fmt.Errorf("%w: schema version %d", errRevisionSchemaUnknown, g.SchemaVersion)
	}
	doc := graphDoc{SchemaVersion: revisionSchemaV2, Entry: string(g.Entry), Nodes: make(map[string]nodeDoc, len(g.Nodes))}
	for id, n := range g.Nodes {
		nd := nodeDoc{Kind: string(n.Kind)}
		if s := n.Schedule; s != nil {
			nd.Schedule = &scheduleDoc{ScheduleID: s.ScheduleID, Open: string(s.Open), Closed: string(s.Closed), Holiday: string(s.Holiday)}
		}
		if m := n.Menu; m != nil {
			md := &menuDoc{Prompt: m.Prompt, TimeoutSeconds: m.TimeoutSeconds, Retries: m.Retries, DirectDial: m.DirectDial,
				NoInput: string(m.NoInput), Invalid: string(m.Invalid)}
			if len(m.Options) > 0 {
				md.Options = make(map[string]string, len(m.Options))
				for key, to := range m.Options {
					md.Options[key] = string(to)
				}
			}
			nd.Menu = md
		}
		if p := n.Play; p != nil {
			nd.Play = &playDoc{Prompt: p.Prompt, Next: string(p.Next)}
		}
		if gt := n.Goto; gt != nil {
			nd.Goto = &gotoDoc{Destination: destinationDoc{Kind: string(gt.Destination.Kind), Ref: gt.Destination.Ref}}
		}
		if h := n.Hangup; h != nil {
			nd.Hangup = &hangupDoc{Reason: h.Reason}
		}
		if err := checkNodeDoc(nd); err != nil {
			return nil, fmt.Errorf("encode flow graph: node %q: %w", id, err)
		}
		doc.Nodes[string(id)] = nd
	}
	return json.Marshal(doc)
}

// DecodeFlowGraph reads a graph written in the stored v2 document format,
// with the same refusals as a stored row. Integration tests use it to
// publish a graph written as its document.
func DecodeFlowGraph(raw []byte) (domain.FlowGraph, error) { return decodeFlowGraph(raw) }

// decodeFlowGraph reads a v2 graph document. It refuses an unknown field,
// a document of another version and a node whose payload does not match
// its kind, so the interpreter never meets a half-read node.
func decodeFlowGraph(raw []byte) (domain.FlowGraph, error) {
	var doc graphDoc
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return domain.FlowGraph{}, fmt.Errorf("decode flow graph: %w", err)
	}
	if doc.SchemaVersion != revisionSchemaV2 {
		return domain.FlowGraph{}, fmt.Errorf("decode flow graph: %w: schema version %d in a v2 row",
			errRevisionSchemaUnknown, doc.SchemaVersion)
	}
	g := domain.FlowGraph{SchemaVersion: revisionSchemaV2, Entry: domain.NodeID(doc.Entry), Nodes: make(map[domain.NodeID]domain.Node, len(doc.Nodes))}
	for id, nd := range doc.Nodes {
		if err := checkNodeDoc(nd); err != nil {
			return domain.FlowGraph{}, fmt.Errorf("decode flow graph: node %q: %w", id, err)
		}
		n := domain.Node{Kind: domain.NodeKind(nd.Kind)}
		switch {
		case nd.Schedule != nil:
			s := nd.Schedule
			n.Schedule = &domain.ScheduleNode{ScheduleID: s.ScheduleID, Open: domain.NodeID(s.Open),
				Closed: domain.NodeID(s.Closed), Holiday: domain.NodeID(s.Holiday)}
		case nd.Menu != nil:
			m := nd.Menu
			mn := &domain.MenuNode{Prompt: m.Prompt, TimeoutSeconds: m.TimeoutSeconds, Retries: m.Retries,
				DirectDial: m.DirectDial, NoInput: domain.NodeID(m.NoInput), Invalid: domain.NodeID(m.Invalid)}
			if len(m.Options) > 0 {
				mn.Options = make(map[string]domain.NodeID, len(m.Options))
				for key, to := range m.Options {
					mn.Options[key] = domain.NodeID(to)
				}
			}
			n.Menu = mn
		case nd.Play != nil:
			n.Play = &domain.PlayNode{Prompt: nd.Play.Prompt, Next: domain.NodeID(nd.Play.Next)}
		case nd.Goto != nil:
			n.Goto = &domain.GotoNode{Destination: domain.FlowDestination{
				Kind: domain.FlowDestinationKind(nd.Goto.Destination.Kind), Ref: nd.Goto.Destination.Ref}}
		case nd.Hangup != nil:
			n.Hangup = &domain.HangupNode{Reason: nd.Hangup.Reason}
		}
		g.Nodes[domain.NodeID(id)] = n
	}
	return g, nil
}

// checkNodeDoc requires exactly the payload that matches the node's kind.
func checkNodeDoc(nd nodeDoc) error {
	present := map[domain.NodeKind]bool{
		domain.NodeSchedule: nd.Schedule != nil,
		domain.NodeMenu:     nd.Menu != nil,
		domain.NodePlay:     nd.Play != nil,
		domain.NodeGoto:     nd.Goto != nil,
		domain.NodeHangup:   nd.Hangup != nil,
	}
	kind := domain.NodeKind(nd.Kind)
	if _, known := present[kind]; !known {
		return fmt.Errorf("unknown node kind %q", nd.Kind)
	}
	for k, set := range present {
		if set != (k == kind) {
			return fmt.Errorf("%w: kind %q", domain.ErrGraphNodeInvalid, nd.Kind)
		}
	}
	return nil
}
