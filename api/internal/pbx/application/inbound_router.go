package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	identityapp "atsap-api/internal/identity/application"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
	telephonydomain "atsap-api/internal/telephony/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// Inbound is what arriving-call routing needs beyond configuration.
// Supplied with WithInbound; a Service without it refuses every
// arriving call as not found rather than guessing.
type Inbound struct {
	// Addresser translates the source endpoint string to a domain
	// identity (design D4). The only engine vocabulary on this path.
	Addresser ports.EndpointAddresser
	// Numbers resolves DIDs to extensions.
	Numbers ports.InboundNumberStore
	// Emergency resolves the tenant's effective emergency set.
	Emergency ports.EmergencyStore
	// Legs reserves trunk channels for trunk-bound destinations.
	Legs ports.CallLegStore
	// Status reads a call's outcome for the health watcher.
	Status ports.CallStatus
	// Tenants reads the called tenant's status, so a suspended
	// tenant's DID calls are refused before any destination logic
	// (self-signup-google design D7). Production always wires it;
	// unwired, every tenant is taken as active.
	Tenants ports.TenantStatusReader
	// ReportHealth records observed trunk health. Wired to
	// Service.ReportRouteHealth by the composition root.
	ReportHealth func(ctx context.Context, trunkID shareddomain.TrunkID, statusCode int, latency time.Duration) error
	// WatchInterval and WatchTimeout bound the health observer.
	WatchInterval time.Duration
	WatchTimeout  time.Duration
}

// WithInbound returns a copy of s able to route arriving calls.
func (s *Service) WithInbound(in Inbound) *Service {
	clone := *s
	if in.WatchInterval == 0 {
		in.WatchInterval = 500 * time.Millisecond
	}
	if in.WatchTimeout == 0 {
		in.WatchTimeout = 40 * time.Second
	}
	clone.inbound = &in
	return &clone
}

var _ telephonyports.InboundRouter = (*Service)(nil)

// ResolveInbound implements telephony-core's InboundRouter port
// (design D4): a trunk source resolves the DID through the tenant's
// inbound numbers; an extension source runs the PlaceCall dial plan
// with the tenant's effective emergency set. Unknown sources and
// unassigned DIDs are refused NotFound; a full trunk plant is refused
// Unavailable; BypassScreening is set only on an emergency match.
func (s *Service) ResolveInbound(ctx context.Context, req telephonyports.InboundRequest) (telephonyports.InboundDecision, error) {
	notFound := telephonyports.InboundDecision{Refuse: telephonyports.RefusalNotFound}
	in := s.inbound
	if in == nil {
		return notFound, nil
	}

	ident, ok := in.Addresser.Identify(req.SourceEndpoint)
	if !ok {
		return notFound, nil
	}

	if ident.IsTrunk {
		return s.resolveTrunkCall(ctx, req, ident.TrunkID)
	}
	return s.resolveDeskPhoneCall(ctx, req, ident.ExtensionID)
}

// resolveTrunkCall is a carrier call to a DID: it rings the assigned
// extension, internally, or the carrier gets a 404.
func (s *Service) resolveTrunkCall(ctx context.Context, req telephonyports.InboundRequest, _ shareddomain.TrunkID) (telephonyports.InboundDecision, error) {
	notFound := telephonyports.InboundDecision{Refuse: telephonyports.RefusalNotFound}
	in := s.inbound

	// A suspended tenant's number is refused like an unassigned one,
	// before IVR, queues, voicemail or forwarding, so it costs no trunk
	// money ("Suspension SHALL block new calls", design D7). Only call
	// setup is gated: calls already up are untouched.
	active, err := s.tenantAcceptsInbound(ctx, req.TenantID)
	if err != nil {
		return telephonyports.InboundDecision{}, err
	}
	if !active {
		slog.Default().Info("pbx: inbound call refused, tenant is not active",
			"tenant_id", req.TenantID, "call_id", req.CallID)
		return notFound, nil
	}

	var (
		extID shareddomain.ExtensionID
		flow  telephonyports.IVRFlow
	)
	number := domain.NormalizeDialled(req.Dialled)
	err = s.pool.WithTenant(ctx, req.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		if s.flows != nil {
			_, version, err := s.flows.FindByNumber(ctx, tx, req.TenantID, number)
			if err == nil {
				flow, err = s.pinIVRFlow(ctx, tx, ivrCall{
					tenantID: req.TenantID, callID: req.CallID, caller: req.CallerNumber, dialled: number,
				}, version)
				return err
			}
			if !errors.Is(err, ports.ErrNotFound) {
				return err
			}
		}
		inboundNumber, err := in.Numbers.FindByNumber(ctx, tx, number)
		if err != nil {
			return err
		}
		ext, err := s.store.Get(ctx, tx, req.TenantID, inboundNumber.ExtensionID)
		if err != nil {
			return err
		}
		extID = ext.ID
		return nil
	})
	if errors.Is(err, ports.ErrNotFound) {
		return notFound, nil
	}
	if err != nil {
		return telephonyports.InboundDecision{}, err
	}
	if flow != nil {
		// The active revision is pinned for the call: telephony's session
		// steps it, and a publish or rollback meanwhile does not change it
		// (design D3).
		return telephonyports.InboundDecision{Flow: flow, Direction: telephonydomain.Inbound}, nil
	}
	noAnswer, ringSec := s.extensionNoAnswer(ctx, req.TenantID, extID)
	return telephonyports.InboundDecision{
		DestinationURI:         in.Addresser.ExtensionAddress(extID),
		Direction:              telephonydomain.Inbound,
		DestinationExtensionID: &extID,
		DestinationPrincipalID: s.principalForExtension(ctx, req.TenantID, extID),
		NoAnswer:               noAnswer,
		RingSeconds:            ringSec,
	}, nil
}

// tenantAcceptsInbound reports whether the tenant may take new arriving
// calls (domain.TenantTakesNewCalls). A failed read is an error, as the
// router's other lookup failures are, so telephony refuses the call
// (Unavailable) rather than routing it unchecked: fail closed.
func (s *Service) tenantAcceptsInbound(ctx context.Context, tenantID shareddomain.TenantID) (bool, error) {
	if s.inbound.Tenants == nil {
		return true, nil
	}
	status, err := s.inbound.Tenants.TenantStatus(ctx, tenantID)
	if err != nil {
		return false, fmt.Errorf("read tenant status: %w", err)
	}
	return domain.TenantTakesNewCalls(status), nil
}

// Continue implements telephonyports.InboundRouter.Continue (pbx-voicemail
// design D3, task 3.5): resolves a no-answer fallback target after an
// extension leg times out, answers busy (486), or is unreachable (480).
func (s *Service) Continue(ctx context.Context, req telephonyports.ContinueRequest) (telephonyports.IVRResolution, error) {
	if req.Target.Kind != string(domain.FlowDestVoicemail) {
		return telephonyports.IVRResolution{}, fmt.Errorf("%w: %q", errIVRDestinationNotRoutable, req.Target.Kind)
	}
	reason := domain.DepositReasonUnavailable
	if req.Cause == telephonyports.ContinueCauseBusy {
		reason = domain.DepositReasonBusy
	}
	return s.resolveIVRVoicemail(ctx, ivrCall{
		tenantID:   req.TenantID,
		callID:     req.CallID,
		caller:     req.CallerNumber,
		callerName: req.CallerName,
	}, req.Target.Ref, reason)
}

// extensionNoAnswer returns the voicemail fallback target and alerting
// timeout (20 s, design D1, D3) when extID has an enabled mailbox.
// Disabled mailboxes and services wired without a MailboxStore return
// (nil, 0) so existing unanswered behaviour is preserved.
func (s *Service) extensionNoAnswer(ctx context.Context, tenantID shareddomain.TenantID, extID shareddomain.ExtensionID) (*telephonyports.IVRTarget, int) {
	if s.mailboxes == nil {
		return nil, 0
	}
	var mb ports.MailboxRecord
	err := s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var rerr error
		mb, rerr = s.mailboxes.GetMailboxByExtension(ctx, tx, tenantID, extID)
		return rerr
	})
	if err != nil || !mb.Mailbox.Config.Enabled {
		return nil, 0
	}
	return &telephonyports.IVRTarget{
		Kind: string(domain.FlowDestVoicemail),
		Ref:  fmt.Sprintf(`{"mailbox_id":%q}`, mb.Mailbox.ID.String()),
	}, domain.VoicemailNoAnswerSeconds
}

// flowCalendar answers a revision's schedules with the tenant's holidays
// and stored schedules as loaded when the call arrived (pinned for the
// call, design D3). A v1 synthetic schedule matches a holiday on the UTC
// date, as the v1 router did; a stored schedule matches it on its own
// local date (design D4).
func flowCalendar(holidays map[string]string, schedules map[string]domain.Schedule) domain.FlowCalendar {
	return domain.FlowCalendar{
		IsHoliday: func(now time.Time) bool {
			_, ok := holidays[now.UTC().Format(time.DateOnly)]
			return ok
		},
		Schedules: schedules,
		IsHolidayOn: func(localDate string) bool {
			_, ok := holidays[localDate]
			return ok
		},
	}
}

func (s *Service) ivrDestination(ctx context.Context, tenantID shareddomain.TenantID, extID shareddomain.ExtensionID) telephonyports.IVRDestination {
	noAnswer, ringSec := s.extensionNoAnswer(ctx, tenantID, extID)
	return telephonyports.IVRDestination{
		EndpointURI: s.inbound.Addresser.ExtensionAddress(extID),
		ExtensionID: &extID,
		PrincipalID: s.principalForExtension(ctx, tenantID, extID),
		NoAnswer:    noAnswer,
		RingSeconds: ringSec,
	}
}

// deskPhoneInternalDecision connects a desk phone to another extension,
// with that extension's no-answer fallback (pbx-voicemail 3.5) unless the
// call is emergency. Split out of resolveDeskPhoneCall to keep its
// cognitive complexity bounded.
func (s *Service) deskPhoneInternalDecision(ctx context.Context, tenantID shareddomain.TenantID, caller domain.Extension,
	callerPrincipal *shareddomain.PrincipalID, res domain.Resolution) telephonyports.InboundDecision {
	destID := *res.Destination.ExtensionID
	var (
		noAnswer *telephonyports.IVRTarget
		ringSec  int
	)
	if !res.Emergency {
		noAnswer, ringSec = s.extensionNoAnswer(ctx, tenantID, destID)
	}
	return telephonyports.InboundDecision{
		DestinationURI:         s.inbound.Addresser.ExtensionAddress(destID),
		Direction:              telephonydomain.Internal,
		BypassScreening:        res.Emergency,
		CallerNumber:           caller.Number,
		CallerName:             caller.DisplayName,
		CallerExtensionID:      &caller.ID,
		CallerPrincipalID:      callerPrincipal,
		DestinationExtensionID: &destID,
		DestinationPrincipalID: s.principalForExtension(ctx, tenantID, destID),
		NoAnswer:               noAnswer,
		RingSeconds:            ringSec,
	}
}

// resolveDeskPhoneCall runs a registered phone's dialling through the
// same dial plan PlaceCall uses: emergency first, then internal, then
// routes — with the trunk's channel limit reserved and the health
// watcher attached.
func (s *Service) resolveDeskPhoneCall(ctx context.Context, req telephonyports.InboundRequest, dialling shareddomain.ExtensionID) (telephonyports.InboundDecision, error) {
	notFound := telephonyports.InboundDecision{Refuse: telephonyports.RefusalNotFound}
	in := s.inbound

	var (
		res       domain.Resolution
		emergency domain.EmergencyNumberSet
		caller    domain.Extension
		vmMatch   domain.VoicemailCodeMatch
		trial     ports.TrialLimits
	)
	err := s.pool.WithTenant(ctx, req.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		// The phone presents its engine endpoint as its caller number;
		// the call is attributed to the extension behind it.
		var err error
		caller, err = s.store.Get(ctx, tx, req.TenantID, dialling)
		if err != nil {
			return err
		}
		country, _, err := in.Emergency.GetCountry(ctx, tx)
		if err != nil {
			return err
		}
		additions, err := in.Emergency.ListAdditions(ctx, tx)
		if err != nil {
			return err
		}
		emergency, _ = domain.EffectiveEmergencySet(country, additions)

		// Voicemail feature codes (*97/*98) are matched after the emergency
		// matcher and before extensions (INV-01, pbx-voicemail design D1).
		if m, matched := matchNonEmergencyVoicemail(req.Dialled, emergency); matched {
			vmMatch = m
			return nil
		}

		routes, err := s.routes.List(ctx, tx, ports.Page{Limit: allRoutes})
		if err != nil {
			return err
		}
		trunks, err := s.trunks.List(ctx, tx, ports.Page{Limit: allRoutes})
		if err != nil {
			return err
		}
		var lookupErr error
		lookup := s.extensionNumberLookup(ctx, tx, &lookupErr)
		res, err = domain.ResolveDestination(req.Dialled, emergency, lookup, routes, trunks)
		if lookupErr != nil {
			return lookupErr
		}
		if err != nil {
			return err
		}
		trial, err = s.trialOutboundFor(ctx, tx, req.TenantID, res)
		return err
	})
	switch {
	case errors.Is(err, domain.ErrDestinationInvalid):
		return notFound, nil
	case errors.Is(err, domain.ErrUnroutable):
		return notFound, nil
	case errors.Is(err, ports.ErrNotFound):
		// The dialling extension no longer exists: an unknown source.
		return notFound, nil
	case err != nil:
		return telephonyports.InboundDecision{}, err
	}

	addresser := in.Addresser
	callerPrincipal := s.principalForExtension(ctx, req.TenantID, caller.ID)
	if vmMatch.Matched {
		return s.deskPhoneVoicemailDecision(req.TenantID, caller, callerPrincipal, vmMatch), nil
	}
	if res.Destination.Kind == domain.DestinationExtension {
		return s.deskPhoneInternalDecision(ctx, req.TenantID, caller, callerPrincipal, res), nil
	}

	// A desk phone is screened like click-to-call, before any channel is
	// reserved: an unapproved trial's routing (self-signup-google design
	// D5), its extension's outbound class, then the tenant's fraud guard.
	// Emergency passes all three (AC-08.3).
	res, refused, err := s.screenDeskPhoneOutbound(ctx, req, caller, trial, res)
	if err != nil {
		return telephonyports.InboundDecision{}, err
	}
	if refused {
		return telephonyports.InboundDecision{Refuse: telephonyports.RefusalForbidden}, nil
	}

	for _, c := range res.Candidates {
		leg := domain.PlacedCallLeg{
			ID: uuid.New(), TenantID: req.TenantID,
			CallID:      &req.CallID,
			ExtensionID: dialling,
			Destination: req.Dialled,
			TrunkID:     &c.Trunk.ID, RouteID: &c.Route.ID,
			Emergency: res.Emergency, CreatedAt: s.now(),
		}
		// The call id is already known (telephony assigned it before
		// routing), so the reservation lands attached — no later
		// AttachCall, and no orphan window.
		reserved, err := s.reserveTrunk(ctx, req.TenantID, c.Trunk, leg)
		if err != nil {
			return telephonyports.InboundDecision{}, err
		}
		if !reserved {
			continue // at its channel limit: next candidate
		}
		if in.ReportHealth != nil {
			go s.watchInboundLeg(context.WithoutCancel(ctx), req.TenantID, c.Trunk.ID, req.CallID)
		}
		// Carrier spend is the trunk leg's, from its own answer, so the
		// spend caps see desk-phone calls as they see placed ones.
		legURI := addresser.TrunkAddress(c.Trunk.ID, req.Dialled)
		if s.placement != nil {
			go s.watchUsage(context.WithoutCancel(ctx), req.TenantID, req.CallID, legURI, c.Route.CostPerMinute)
		}
		return telephonyports.InboundDecision{
			DestinationURI:    legURI,
			Direction:         telephonydomain.Outbound,
			BypassScreening:   res.Emergency,
			CallerNumber:      caller.Number,
			CallerName:        caller.DisplayName,
			CallerExtensionID: &caller.ID,
			CallerPrincipalID: callerPrincipal,
		}, nil
	}
	return telephonyports.InboundDecision{Refuse: telephonyports.RefusalUnavailable}, nil
}

// screenDeskPhoneOutbound screens a desk phone's call as PlaceCall
// screens click-to-call: an unapproved trial's routing narrows res (or
// refuses), then the outbound class, then the fraud guard (blocked
// prefixes, suspension, spend caps, anomaly). A refusal is reported as
// refused, never as an error; any other failure is an error, so the call
// is not placed unscreened.
func (s *Service) screenDeskPhoneOutbound(ctx context.Context, req telephonyports.InboundRequest, caller domain.Extension,
	trial ports.TrialLimits, res domain.Resolution) (domain.Resolution, bool, error) {
	res, err := trialRouting(trial, res, req.Dialled)
	if err == nil {
		err = checkOutboundClass(caller, res, req.Dialled)
	}
	if err == nil {
		err = s.checkFraudGuard(ctx, req.TenantID, res, req.Dialled)
	}
	switch {
	case err == nil:
		return res, false, nil
	case errors.Is(err, ports.ErrTrialOutboundNotApproved), errors.Is(err, ports.ErrOutboundForbidden),
		errors.Is(err, ports.ErrOutboundBlocked), errors.Is(err, ports.ErrOutboundSuspended),
		errors.Is(err, ports.ErrSpendCapReached):
		slog.Default().Info("pbx: desk-phone call refused by the outbound screen",
			"tenant_id", req.TenantID, "call_id", req.CallID, "cause", err)
		return res, true, nil
	default:
		return res, false, fmt.Errorf("screen desk-phone call: %w", err)
	}
}

// watchInboundLeg reports a trunk-bound inbound leg's health the way
// watchLeg does for placed calls: an answer implicates the carrier
// well, nothing else reports anything. Health reporting reads its
// tenant from the context, and the router's caller (telephony's event
// loop) carries none — so the tenant travels explicitly here.
func (s *Service) watchInboundLeg(ctx context.Context, tenantID shareddomain.TenantID, trunkID shareddomain.TrunkID, callID shareddomain.CallID) {
	in := s.inbound
	ctx = identityapp.WithTenantContext(ctx, &identityports.TenantContext{TenantID: tenantID})
	deadline := time.Now().Add(in.WatchTimeout)
	for time.Now().Before(deadline) {
		out, err := in.Status.Status(ctx, tenantID, callID)
		if err == nil {
			if out.AnsweredAt != nil {
				_ = in.ReportHealth(ctx, trunkID, 200, 0)
				return
			}
			if out.Ended {
				return
			}
		}
		time.Sleep(in.WatchInterval)
	}
}
