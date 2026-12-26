// Package ivrflow holds pbx-core's pure IVR flow pieces: the publish-time
// GraphValidator (design D6) and the IVRFlow adapter that puts a pinned
// revision behind telephony-core's port (design D3). It depends only on
// pbx/domain, pbx/ports and telephony/ports, so its unit tests do not pull
// the application layer into the unit coverage tier.
package ivrflow

import (
	"context"
	"errors"
	"time"

	"atsap-api/internal/pbx/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// IVRResolver looks a flow destination up at call time: an extension
// that still exists, or a flow's active revision to enter.
type IVRResolver func(ctx context.Context, d domain.FlowDestination) (telephonyports.IVRResolution, error)

// errNoIVRResolver is returned when a flow was built without a resolver.
var errNoIVRResolver = errors.New("flow has no destination resolver")

// ivrFlow is one pinned revision behind telephony-core's IVRFlow port
// (design D3). Telephony may not import pbx-core (HLD 04 §10.1), so pbx
// implements telephony's port: Step runs the pure interpreter and
// translates its events and commands; Resolve hands the target back to
// pbx as the destination it came from.
type ivrFlow struct {
	graph   domain.FlowGraph
	lookups domain.Lookups
	resolve IVRResolver
}

var _ telephonyports.IVRFlow = (*ivrFlow)(nil)

// NewIVRFlow wraps a revision's graph, the lookups it is stepped with (the
// calendar its schedules are answered with and the tenant's extension
// numbers a direct-dial menu collects against, design D8) and a call-time
// resolver as a telephony IVRFlow.
func NewIVRFlow(graph domain.FlowGraph, lookups domain.Lookups, resolve IVRResolver) telephonyports.IVRFlow {
	return &ivrFlow{graph: graph, lookups: lookups, resolve: resolve}
}

// Entry is the revision's entry node.
func (f *ivrFlow) Entry() string { return string(f.graph.Entry) }

// Step runs domain.Step in the session's terms.
func (f *ivrFlow) Step(node string, attempts int, ev telephonyports.IVREvent, now time.Time) (string, int, []telephonyports.IVRCommand) {
	next, after, cmds := domain.Step(f.graph, domain.NodeID(node), attempts, domainEvent(ev), now, f.lookups)
	out := make([]telephonyports.IVRCommand, 0, len(cmds))
	for _, c := range cmds {
		out = append(out, sessionCommand(c))
	}
	return string(next), after, out
}

// Resolve translates the target back to a flow destination and resolves
// it at call time.
func (f *ivrFlow) Resolve(ctx context.Context, t telephonyports.IVRTarget) (telephonyports.IVRResolution, error) {
	if f.resolve == nil {
		return telephonyports.IVRResolution{}, errNoIVRResolver
	}
	return f.resolve(ctx, domain.FlowDestination{Kind: domain.FlowDestinationKind(t.Kind), Ref: t.Ref})
}

func domainEvent(ev telephonyports.IVREvent) domain.Event {
	// An event this adapter does not know steps nothing: no node kind
	// acts on it, so the caller stays where it is.
	kind := domain.EventKind(-1)
	switch ev.Kind {
	case telephonyports.IVREventEntered:
		kind = domain.EventEntered
	case telephonyports.IVREventDigit:
		kind = domain.EventDigit
	case telephonyports.IVREventTimeout:
		kind = domain.EventTimeout
	case telephonyports.IVREventPlaybackFinished:
		kind = domain.EventPlaybackFinished
	case telephonyports.IVREventPlaybackFailed:
		kind = domain.EventPlaybackFailed
	case telephonyports.IVREventRouteFailed:
		kind = domain.EventRouteFailed
	case telephonyports.IVREventInterDigitTimeout:
		kind = domain.EventInterDigitTimeout
	}
	return domain.Event{Kind: kind, Digit: ev.Digit, Collected: ev.Collected}
}

func sessionCommand(c domain.Command) telephonyports.IVRCommand {
	switch c.Kind {
	case domain.CommandAnswer:
		return telephonyports.IVRCommand{Kind: telephonyports.IVRCommandAnswer}
	case domain.CommandPlay:
		return telephonyports.IVRCommand{Kind: telephonyports.IVRCommandPlay, Announce: c.Announce, Prompt: c.Prompt}
	case domain.CommandStartTimer:
		return telephonyports.IVRCommand{Kind: telephonyports.IVRCommandStartTimer, Timeout: time.Duration(c.Seconds) * time.Second}
	case domain.CommandStopPlayback:
		return telephonyports.IVRCommand{Kind: telephonyports.IVRCommandStopPlayback}
	case domain.CommandRoute:
		return telephonyports.IVRCommand{Kind: telephonyports.IVRCommandRoute,
			Target: telephonyports.IVRTarget{Kind: string(c.Destination.Kind), Ref: c.Destination.Ref}}
	case domain.CommandHangup:
		return telephonyports.IVRCommand{Kind: telephonyports.IVRCommandHangup, Reason: c.Reason}
	case domain.CommandCollect:
		return telephonyports.IVRCommand{Kind: telephonyports.IVRCommandCollect, Digits: c.Digits,
			Timeout: time.Duration(c.Seconds) * time.Second}
	}
	// An unknown command never leaves the caller silent.
	return telephonyports.IVRCommand{Kind: telephonyports.IVRCommandHangup, Reason: domain.ReasonIVRUnroutable}
}
