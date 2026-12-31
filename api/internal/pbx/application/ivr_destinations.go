package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ivrflow"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// errIVRDestinationNotRoutable is a flow destination kind the session
// cannot route to (a reserved kind a stored revision should never hold,
// design D2). The session ends such a call ivr_unroutable.
var errIVRDestinationNotRoutable = errors.New("flow destination kind is not routable")

// errIVRExternalUnconfigured is an external destination reached on a
// service built without call placement: there is no path to dial it.
var errIVRExternalUnconfigured = errors.New("external flow destinations need call placement")

// ivrCall is the call a flow's resolver is bound to: its tenant and id,
// the numbers a queue entry records (pbx-queues task 3.4), and the queues
// the call has passed through (routing_hops, the design D5 loop guard).
type ivrCall struct {
	tenantID   shareddomain.TenantID
	callID     shareddomain.CallID
	caller     string
	callerName string
	dialled    string
	hops       int
}

// nextHop is the call once it has passed through one more queue.
func (c ivrCall) nextHop() ivrCall {
	c.hops++
	return c
}

// pinIVRFlow wraps a revision as the flow a call steps, with the tenant's
// holidays and the revision's schedules loaded now and pinned for the call
// (design D3), the tenant's extension numbers when a menu direct-dials
// (D8), and a resolver bound to the call.
func (s *Service) pinIVRFlow(ctx context.Context, tx pgx.Tx, call ivrCall, version domain.FlowVersion) (telephonyports.IVRFlow, error) {
	tenantID := call.tenantID
	holidays, err := s.flows.ListHolidays(ctx, tx, tenantID)
	if err != nil {
		return nil, err
	}
	schedules, err := s.pinnedSchedules(ctx, tx, tenantID, version.Graph)
	if err != nil {
		return nil, err
	}
	var numbers domain.ExtensionNumbers
	if hasDirectDial(version.Graph) {
		if numbers, err = s.store.ListNumbers(ctx, tx); err != nil {
			return nil, err
		}
	}
	lookups := domain.FlowLookups{Calendar: flowCalendar(holidays, schedules), Directory: numbers}
	return ivrflow.NewIVRFlow(version.Graph, lookups, s.ivrResolver(call)), nil
}

// hasDirectDial reports whether any menu of the graph direct-dials, so
// a flow without one never loads the tenant's numbers.
func hasDirectDial(g domain.FlowGraph) bool {
	for _, n := range g.Nodes {
		if n.Kind == domain.NodeMenu && n.Menu != nil && n.Menu.DirectDial {
			return true
		}
	}
	return false
}

// ivrResolver resolves a flow's route targets for the tenant at call time
// (design D2/D3): an extension that still exists rings; a flow is entered
// at its active revision, pinned from then on; an external number is
// placed through the placement path, screened again at dial time (D9); a
// queue joins the caller (pbx-queues design D4 item 1, D5).
func (s *Service) ivrResolver(call ivrCall) ivrflow.IVRResolver {
	tenantID, callID := call.tenantID, call.callID
	return func(ctx context.Context, d domain.FlowDestination) (telephonyports.IVRResolution, error) {
		switch d.Kind {
		case domain.FlowDestExtension:
			return s.resolveIVRExtension(ctx, tenantID, d.Ref)
		case domain.FlowDestFlow:
			return s.resolveIVRFlow(ctx, call, d.Ref)
		case domain.FlowDestExternal:
			return s.placeIVRExternal(ctx, tenantID, callID, d.Ref)
		case domain.FlowDestExtensionNumber:
			return s.resolveIVRExtensionNumber(ctx, tenantID, d.Ref)
		case domain.FlowDestQueue:
			// Wherever the queue sends the caller instead (its full or
			// no-agents destination, an overflow on a second join), and
			// any flow entered from there, counts one more hop.
			return ivrflow.ResolveQueue(ctx, d, s.queueJoiner(call), s.ivrResolver(call.nextHop()))
		case domain.FlowDestVoicemail:
			return s.resolveIVRVoicemail(ctx, call, d.Ref, domain.DepositReasonUnavailable)
		case domain.FlowDestVoicemailMain:
			if s.mailboxes == nil || s.vmRetrieval == nil {
				return telephonyports.IVRResolution{Refused: domain.ReasonVoicemailUnavailable}, nil
			}
			return telephonyports.IVRResolution{
				Voicemail: s.newVoicemailRetrievalSession(tenantID, false, nil, ""),
			}, nil
		}
		return telephonyports.IVRResolution{}, fmt.Errorf("%w: %q", errIVRDestinationNotRoutable, d.Kind)
	}
}

// ResolveQueueExit resolves where a caller leaving entry e goes (the
// overflow of LLD-03 §3.3.2, design D4 item 2), through the flow
// resolver at call time, for telephony's QueueMedia.Leave. The call has
// passed through e's queue, so a queue or flow reached from here counts
// one more routing hop. A hangup destination ends the call with its
// reason.
func (s *Service) ResolveQueueExit(ctx context.Context, tenantID shareddomain.TenantID, e ports.QueueEntry, dest domain.FlowDestination) (telephonyports.IVRResolution, error) {
	if dest.Kind == domain.FlowDestHangup {
		return telephonyports.IVRResolution{Refused: domain.HangupReason(dest.Ref)}, nil
	}
	call := ivrCall{tenantID: tenantID, callID: shareddomain.CallID(e.CallID), caller: e.CallerNumber,
		dialled: e.DialledNumber, hops: e.RoutingHops + 1}
	return s.ivrResolver(call)(ctx, dest)
}

// queueJoiner binds QueueService.Join to the call; nil without queue
// entries, so the flow takes RouteFailed.
func (s *Service) queueJoiner(call ivrCall) ivrflow.QueueJoiner {
	if s.queueEntries == nil {
		return nil
	}
	return func(ctx context.Context, ref domain.QueueRef) (ports.QueueJoinResult, error) {
		return s.JoinQueue(ctx, ports.QueueJoinCommand{
			TenantID: call.tenantID, CallID: call.callID, Queue: ref,
			CallerNumber: call.caller, DialledNumber: call.dialled, RoutingHops: call.hops,
		})
	}
}

// resolveIVRExtension rings an extension that still exists, so one deleted
// after publish fails here rather than ringing.
func (s *Service) resolveIVRExtension(ctx context.Context, tenantID shareddomain.TenantID, ref string) (telephonyports.IVRResolution, error) {
	extID, err := shareddomain.ParseExtensionID(ref)
	if err != nil {
		return telephonyports.IVRResolution{}, fmt.Errorf("flow destination extension %q: %w", ref, err)
	}
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, err := s.store.Get(ctx, tx, tenantID, extID)
		return err
	})
	if err != nil {
		return telephonyports.IVRResolution{}, fmt.Errorf("resolve flow destination extension %s: %w", extID, err)
	}
	dest := s.ivrDestination(ctx, tenantID, extID)
	return telephonyports.IVRResolution{Destination: &dest}, nil
}

// resolveIVRExtensionNumber rings the tenant's extension with a
// direct-dialled number (design D8), looked up now under the tenant's RLS
// scope: an absent number and another tenant's are both ErrNotFound, so
// the session steps RouteFailed and the menu takes invalid input.
func (s *Service) resolveIVRExtensionNumber(ctx context.Context, tenantID shareddomain.TenantID, number string) (telephonyports.IVRResolution, error) {
	var extID shareddomain.ExtensionID
	err := s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		ext, err := s.store.FindByNumber(ctx, tx, number)
		extID = ext.ID
		return err
	})
	if err != nil {
		return telephonyports.IVRResolution{}, fmt.Errorf("resolve direct-dialled number: %w", err)
	}
	dest := s.ivrDestination(ctx, tenantID, extID)
	return telephonyports.IVRResolution{Destination: &dest}, nil
}

// resolveIVRVoicemail resolves a voicemail goto destination at call time
// (pbx-voicemail design D3): a missing or disabled mailbox returns Refused
// with "voicemail_unavailable" (never silence); an enabled mailbox returns
// a VoicemailDepositSession.
func (s *Service) resolveIVRVoicemail(ctx context.Context, call ivrCall, rawRef string, reason domain.DepositReason) (telephonyports.IVRResolution, error) {
	if s.mailboxes == nil {
		return telephonyports.IVRResolution{Refused: domain.ReasonVoicemailUnavailable}, nil
	}
	ref, err := domain.ParseVoicemailRef(rawRef)
	if err != nil {
		//nolint:nilerr // malformed stored ref is refused cleanly at call time
		return telephonyports.IVRResolution{Refused: domain.ReasonVoicemailUnavailable}, nil
	}
	var enabled bool
	err = s.pool.WithTenant(ctx, call.tenantID, func(ctx context.Context, tx pgx.Tx) error {
		mb, rerr := s.mailboxes.GetMailbox(ctx, tx, call.tenantID, ref.MailboxID)
		if rerr != nil {
			return rerr
		}
		enabled = mb.Mailbox.Config.Enabled
		return nil
	})
	if errors.Is(err, ports.ErrNotFound) || (err == nil && !enabled) {
		return telephonyports.IVRResolution{Refused: domain.ReasonVoicemailUnavailable}, nil
	}
	if err != nil {
		return telephonyports.IVRResolution{}, fmt.Errorf("resolve voicemail destination: %w", err)
	}
	var deps VoicemailDepositDeps
	if s.vmDeposit != nil {
		deps = *s.vmDeposit
	}
	session := NewVoicemailDepositSession(s.pool, s.mailboxes, deps, call.tenantID, ref.MailboxID, reason, call.caller, call.callerName, s.now)
	return telephonyports.IVRResolution{Voicemail: session}, nil
}

// resolveIVRFlow loads the target flow's active revision under the
// tenant's RLS scope. A flow that is gone (or another tenant's) is an
// error, so the session ends the call ivr_unroutable rather than routing
// nowhere.
func (s *Service) resolveIVRFlow(ctx context.Context, call ivrCall, ref string) (telephonyports.IVRResolution, error) {
	tenantID := call.tenantID
	flowID, err := shareddomain.ParseFlowID(ref)
	if err != nil {
		return telephonyports.IVRResolution{}, fmt.Errorf("flow destination flow %q: %w", ref, err)
	}
	if s.flows == nil {
		return telephonyports.IVRResolution{}, fmt.Errorf("resolve flow destination flow %s: %w", flowID, ports.ErrNotFound)
	}
	var flow telephonyports.IVRFlow
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, version, err := s.flows.Get(ctx, tx, tenantID, flowID)
		if err != nil {
			return err
		}
		flow, err = s.pinIVRFlow(ctx, tx, call, version)
		return err
	})
	if err != nil {
		return telephonyports.IVRResolution{}, fmt.Errorf("resolve flow destination flow %s: %w", flowID, err)
	}
	return telephonyports.IVRResolution{Flow: flow}, nil
}

// placeIVRExternal places a flow's external number the way any outbound
// call is placed (design D9, INV-09): the tenant's carrier routes select
// the trunks, the fraud guard (blocked prefixes, suspension, spend caps,
// anomaly) runs again now, and a channel is reserved on the first trunk
// with room, attached to the call so it is freed when the call ends. The
// number is never matched as an emergency number: emergency calls do not
// pass through an inbound flow, so nothing here may bypass screening.
//
// A refusal by the policy or a full trunk plant is a stated outcome, not a
// lookup failure: the resolution carries ivr_external_refused and nothing
// is dialled. A number no route covers is unroutable.
func (s *Service) placeIVRExternal(ctx context.Context, tenantID shareddomain.TenantID, callID shareddomain.CallID, number string) (telephonyports.IVRResolution, error) {
	if s.placement == nil || s.inbound == nil {
		return telephonyports.IVRResolution{}, errIVRExternalUnconfigured
	}
	var (
		res   domain.Resolution
		trial ports.TrialLimits
	)
	err := s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		routes, err := s.routes.List(ctx, tx, ports.Page{Limit: allRoutes})
		if err != nil {
			return err
		}
		trunks, err := s.trunks.List(ctx, tx, ports.Page{Limit: allRoutes})
		if err != nil {
			return err
		}
		noExtension := func(string) (shareddomain.ExtensionID, bool) { return shareddomain.ExtensionID{}, false }
		res, err = domain.ResolveDestination(number, nil, noExtension, routes, trunks)
		if err != nil {
			return err
		}
		trial, err = s.trialOutbound(ctx, tx, tenantID)
		return err
	})
	if err != nil {
		return telephonyports.IVRResolution{}, fmt.Errorf("place flow external destination: %w", err)
	}

	refused := func(cause error) (telephonyports.IVRResolution, error) {
		slog.Default().Info("pbx: flow external destination refused at dial time",
			"tenant_id", tenantID, "call_id", callID, "cause", cause)
		return telephonyports.IVRResolution{Refused: domain.ReasonIVRExternalRefused}, nil
	}
	// An unapproved trial's flow reaches no international number and no
	// paid route (self-signup-google design D5).
	if res, err = trialRouting(trial, res, number); err != nil {
		return refused(err)
	}
	if err := s.checkFraudGuard(ctx, tenantID, res, number); err != nil {
		if errors.Is(err, ports.ErrOutboundBlocked) || errors.Is(err, ports.ErrOutboundSuspended) ||
			errors.Is(err, ports.ErrSpendCapReached) {
			return refused(err)
		}
		return telephonyports.IVRResolution{}, fmt.Errorf("screen flow external destination: %w", err)
	}

	for _, c := range res.Candidates {
		trunkID, routeID := c.Trunk.ID, c.Route.ID
		// A flow has no caller extension: the leg is the call's, named by
		// its call id; extension_id holds the nil id.
		leg := domain.PlacedCallLeg{
			ID: uuid.New(), TenantID: tenantID, CallID: &callID,
			TrunkID: &trunkID, RouteID: &routeID, Destination: number, CreatedAt: s.now(),
		}
		reserved, err := s.reserveTrunk(ctx, tenantID, c.Trunk, leg)
		if err != nil {
			return telephonyports.IVRResolution{}, err
		}
		if !reserved {
			continue // at its channel limit: next candidate
		}
		if s.inbound.ReportHealth != nil {
			go s.watchInboundLeg(context.WithoutCancel(ctx), tenantID, trunkID, callID)
		}
		// Carrier spend is the external leg's, measured from its own
		// answer: the caller's time in the flow is not carrier time.
		legURI := s.inbound.Addresser.TrunkAddress(trunkID, number)
		go s.watchUsage(context.WithoutCancel(ctx), tenantID, callID, legURI, c.Route.CostPerMinute)
		return telephonyports.IVRResolution{Destination: &telephonyports.IVRDestination{EndpointURI: legURI}}, nil
	}
	return refused(ports.ErrTrunkCapacity)
}
