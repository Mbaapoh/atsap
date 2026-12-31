package ivrflow

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// GraphRefs looks up what a revision names, inside the publishing
// tenant's RLS scope, so another tenant's object is indistinguishable from
// a missing one (design D6, INV-10). Extension, Schedule and ActiveFlow
// report ports.ErrNotFound for anything the tenant cannot see.
type GraphRefs interface {
	Extension(ctx context.Context, id shareddomain.ExtensionID) error
	Schedule(ctx context.Context, id uuid.UUID) error
	// ActiveFlow returns the graph of the flow's active revision.
	ActiveFlow(ctx context.Context, id shareddomain.FlowID) (domain.FlowGraph, error)
	// ExternalAllowed reports whether the tenant's outbound policy lets a
	// flow dial number.
	ExternalAllowed(ctx context.Context, number string) (bool, error)
	// Queue reports whether the queue is enabled (pbx-queues design D3),
	// holding a key-share lock on it until the write commits.
	Queue(ctx context.Context, id uuid.UUID) (enabled bool, err error)
	// Mailbox reports whether the mailbox is enabled (pbx-voicemail design D3),
	// holding a key-share lock on it until the write commits.
	Mailbox(ctx context.Context, id uuid.UUID) (enabled bool, err error)
}

// MaxFlowLookups caps the active-flow lookups one validation makes while
// following flow hops; a graph needing more is refused as too deep.
const MaxFlowLookups = 64

// GraphValidator applies design D6 to a revision about to become active,
// on publish and on activation (rollback). The structural rules are the
// domain's; this adds the cross-aggregate ones: destinations, schedules,
// flow-hop depth and cycles, and the outbound policy.
type GraphValidator struct {
	destinations *domain.DestinationRegistry
}

// NewGraphValidator validates destinations against the kinds r enables.
func NewGraphValidator(r *domain.DestinationRegistry) GraphValidator {
	return GraphValidator{destinations: r}
}

// Validate refuses g, the revision flow self is about to activate. A
// refusal wraps ports.ErrInvalidInput and a *domain.GraphError naming the
// node; any other error is a lookup failure, returned as is.
func (v GraphValidator) Validate(ctx context.Context, refs GraphRefs, self shareddomain.FlowID, g domain.FlowGraph) error {
	err := v.validate(ctx, refs, self, g)
	var ge *domain.GraphError
	if errors.As(err, &ge) {
		return fmt.Errorf("%w: %w", ports.ErrInvalidInput, err)
	}
	return err
}

func (v GraphValidator) validate(ctx context.Context, refs GraphRefs, self shareddomain.FlowID, g domain.FlowGraph) error {
	if err := g.ValidateStructure(); err != nil {
		return err
	}
	if err := g.ValidateMenuLimits(); err != nil {
		return err
	}
	depths := g.MenuDepths()
	hops := newHopWalker(refs)
	for _, id := range slices.Sorted(maps.Keys(g.Nodes)) {
		n := g.Nodes[id]
		var err error
		switch {
		case n.Kind == domain.NodeSchedule && n.Schedule != nil:
			err = checkSchedule(ctx, refs, n.Schedule.ScheduleID)
		case n.Kind == domain.NodeGoto && n.Goto != nil:
			err = v.checkDestination(ctx, refs, hops, self, n.Goto.Destination, depths[id])
		}
		if err != nil {
			var cause refusal
			if errors.As(err, &cause) {
				return domain.RefuseNode(id, cause.err)
			}
			return err
		}
	}
	return nil
}

// refusal marks a lookup outcome that is the author's fault, so validate
// can name the node; anything else is an infrastructure error.
type refusal struct{ err error }

func (r refusal) Error() string { return r.err.Error() }

// checkSchedule accepts a v1 row's synthetic UTC-window schedule without a
// lookup; any other id must be a stored schedule the tenant can see.
func checkSchedule(ctx context.Context, refs GraphRefs, raw string) error {
	if _, ok := domain.EvaluateV1Schedule(raw, time.Time{}, false); ok {
		return nil
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return refusal{domain.ErrGraphScheduleNotFound}
	}
	return notFoundAs(refs.Schedule(ctx, id), domain.ErrGraphScheduleNotFound)
}

func (v GraphValidator) checkDestination(ctx context.Context, refs GraphRefs, hops *hopWalker, self shareddomain.FlowID, d domain.FlowDestination, depth int) error {
	if err := v.destinations.Check(d); err != nil {
		return refusal{err}
	}
	switch d.Kind {
	case domain.FlowDestExtension:
		id, err := shareddomain.ParseExtensionID(d.Ref)
		if err != nil {
			return refusal{domain.ErrGraphExtensionNotFound}
		}
		return notFoundAs(refs.Extension(ctx, id), domain.ErrGraphExtensionNotFound)
	case domain.FlowDestFlow:
		return checkFlowHop(ctx, hops, self, d.Ref, depth)
	case domain.FlowDestExternal:
		ok, err := refs.ExternalAllowed(ctx, d.Ref)
		if err != nil {
			return err
		}
		if !ok {
			return refusal{domain.ErrGraphExternalRefused}
		}
	case domain.FlowDestQueue:
		return checkQueue(ctx, refs, d.Ref)
	case domain.FlowDestVoicemail:
		return checkMailbox(ctx, refs, d.Ref)
	}
	return nil
}

// checkMailbox requires the target mailbox to be the tenant's and enabled
// (pbx-voicemail design D3). The registry has already parsed the ref.
func checkMailbox(ctx context.Context, refs GraphRefs, raw string) error {
	ref, err := domain.ParseVoicemailRef(raw)
	if err != nil {
		return refusal{err}
	}
	enabled, err := refs.Mailbox(ctx, ref.MailboxID)
	if err != nil {
		return notFoundAs(err, domain.ErrGraphMailboxNotFound)
	}
	if !enabled {
		return refusal{domain.ErrGraphMailboxDisabled}
	}
	return nil
}

// checkQueue requires the entered queue to be the tenant's and enabled
// (pbx-queues design D3). The registry has already parsed the ref.
func checkQueue(ctx context.Context, refs GraphRefs, raw string) error {
	ref, err := domain.ParseQueueRef(raw)
	if err != nil {
		return refusal{err}
	}
	enabled, err := refs.Queue(ctx, ref.QueueID)
	if err != nil {
		return notFoundAs(err, domain.ErrGraphQueueNotFound)
	}
	if !enabled {
		return refusal{domain.ErrGraphQueueDisabled}
	}
	return nil
}

// CheckQueueDestination applies the cross-aggregate checks of a flow's
// goto to one of a queue's destinations (pbx-queues design D3): the
// extension, flow or queue must be the tenant's (a queue also enabled),
// and an external number must pass the outbound policy. The destination
// has already passed the domain's QueueConfig rules. A refusal is
// returned as its domain.ErrGraph* cause; any other error is a lookup
// failure.
func CheckQueueDestination(ctx context.Context, refs GraphRefs, d domain.FlowDestination) error {
	var err error
	switch d.Kind {
	case domain.FlowDestExtension:
		id, perr := shareddomain.ParseExtensionID(d.Ref)
		if perr != nil {
			return domain.ErrGraphExtensionNotFound
		}
		err = notFoundAs(refs.Extension(ctx, id), domain.ErrGraphExtensionNotFound)
	case domain.FlowDestFlow:
		id, perr := shareddomain.ParseFlowID(d.Ref)
		if perr != nil {
			return domain.ErrGraphFlowNotFound
		}
		_, ferr := refs.ActiveFlow(ctx, id)
		err = notFoundAs(ferr, domain.ErrGraphFlowNotFound)
	case domain.FlowDestExternal:
		ok, eerr := refs.ExternalAllowed(ctx, d.Ref)
		switch {
		case eerr != nil:
			err = eerr
		case !ok:
			err = refusal{domain.ErrGraphExternalRefused}
		}
	case domain.FlowDestQueue:
		err = checkQueue(ctx, refs, d.Ref)
	case domain.FlowDestVoicemail:
		err = checkMailbox(ctx, refs, d.Ref)
	}
	var cause refusal
	if errors.As(err, &cause) {
		return cause.err
	}
	return err
}

// checkFlowHop requires the entered flow to exist, not to lead back to a
// flow already on the path (self included), and its menus plus the depth
// at the goto to stay within domain.MaxMenuDepth.
func checkFlowHop(ctx context.Context, hops *hopWalker, self shareddomain.FlowID, ref string, depth int) error {
	id, err := shareddomain.ParseFlowID(ref)
	if err != nil {
		return refusal{domain.ErrGraphFlowNotFound}
	}
	if id == self {
		return refusal{domain.ErrGraphFlowCycle}
	}
	entered, found, err := hops.flowDepth(ctx, id, map[shareddomain.FlowID]bool{self: true, id: true})
	if err != nil {
		return err
	}
	if !found {
		return refusal{domain.ErrGraphFlowNotFound}
	}
	if depth+entered > domain.MaxMenuDepth {
		return refusal{domain.ErrGraphTooDeep}
	}
	return nil
}

// hopWalker follows flow hops for one Validate call. It memoises each
// entered flow's depth, so a flow reached along many paths is looked up and
// walked once, and it caps the ActiveFlow lookups at MaxFlowLookups. The
// memo is sound because the entered flows were validated acyclic when they
// were activated; the path check still catches a hop back to the candidate
// or to a flow on the walk in progress, which is never yet memoised.
type hopWalker struct {
	refs    GraphRefs
	depths  map[shareddomain.FlowID]int  // finished walks
	missing map[shareddomain.FlowID]bool // lookups that found nothing
	lookups int
}

func newHopWalker(refs GraphRefs) *hopWalker {
	return &hopWalker{refs: refs, depths: map[shareddomain.FlowID]int{}, missing: map[shareddomain.FlowID]bool{}}
}

// flowDepth is the deepest menu nesting a call can reach once it enters
// flow id, following its own flow hops; found is false when the tenant has
// no such active flow. path holds the flows on the walk, id included.
func (w *hopWalker) flowDepth(ctx context.Context, id shareddomain.FlowID, path map[shareddomain.FlowID]bool) (depth int, found bool, err error) {
	if d, ok := w.depths[id]; ok {
		return d, true, nil
	}
	if w.missing[id] {
		return 0, false, nil
	}
	if w.lookups >= MaxFlowLookups {
		return 0, false, refusal{domain.ErrGraphTooDeep}
	}
	w.lookups++
	g, err := w.refs.ActiveFlow(ctx, id)
	if errors.Is(err, ports.ErrNotFound) {
		w.missing[id] = true
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	d, err := w.enteredDepth(ctx, g, path)
	if err != nil {
		return 0, false, err
	}
	w.depths[id] = d
	return d, true, nil
}

// enteredDepth is the deepest menu nesting a call can reach once it
// enters g, following g's own flow hops. A hop back to a flow on the path
// is a cycle. The entered flows were validated when they were activated,
// so a hop they make to a flow that has since gone adds nothing here: the
// call ends with a stated reason there (design D3).
func (w *hopWalker) enteredDepth(ctx context.Context, g domain.FlowGraph, path map[shareddomain.FlowID]bool) (int, error) {
	if !walkable(g) {
		return 0, nil // refused at its own activation; nothing to add here
	}
	depths := g.MenuDepths()
	deepest := 0
	for _, id := range slices.Sorted(maps.Keys(depths)) {
		d := depths[id]
		deepest = max(deepest, d)
		n := g.Nodes[id]
		if n.Kind != domain.NodeGoto || n.Goto == nil || n.Goto.Destination.Kind != domain.FlowDestFlow {
			continue
		}
		next, err := shareddomain.ParseFlowID(n.Goto.Destination.Ref)
		if err != nil {
			continue
		}
		if path[next] {
			return 0, refusal{domain.ErrGraphFlowCycle}
		}
		inner, _, err := w.flowDepth(ctx, next, withFlow(path, next))
		if err != nil {
			return 0, err
		}
		deepest = max(deepest, d+inner)
	}
	return deepest, nil
}

// walkable reports whether g passes the structural rules, so its depths
// can be counted.
func walkable(g domain.FlowGraph) bool { return g.ValidateStructure() == nil }

func withFlow(path map[shareddomain.FlowID]bool, id shareddomain.FlowID) map[shareddomain.FlowID]bool {
	out := maps.Clone(path)
	out[id] = true
	return out
}

// notFoundAs turns a lookup's ports.ErrNotFound into the refusal cause.
func notFoundAs(err, cause error) error {
	if errors.Is(err, ports.ErrNotFound) {
		return refusal{cause}
	}
	return err
}
