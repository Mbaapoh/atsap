// Package application implements telephony-core's CallService: the
// orchestrator wiring domain transitions, ports, and (via
// ports.CorrelationRegistrar and the acl.EventSink shape it satisfies
// structurally) the Asterisk ACL together. This package imports only
// domain and ports, never acl directly (docs/hld/01-architecture.md
// §1.2) — the composition root (cmd/, task 9.2) wires the concrete ACL
// adapters in.
package application

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/shared/event"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

// ErrNotImplemented is returned by CallService methods this change does
// not implement: hold, transfer, and explicit answer-by-command (both
// legs are originated by us in this change, so participants connect via
// ParticipantAnswered reacting to real ARI events, not an external
// command). See LLD-01 §1's out-of-scope table.
var ErrNotImplemented = errors.New("not implemented in this change")

// ErrCallNotFound is returned when a CallID has no in-flight Call.
// Terminated calls are removed from the in-flight set (see removeCall);
// querying a call's final state is GetCall's (task 8.2) job, backed by
// CallStore, not this in-memory set.
var ErrCallNotFound = errors.New("call not found")

// errBridgeAbandoned is ensureBridge's answer for a call that ended while
// (or before) its bridge was created: the bridge, if one was made, is
// destroyed rather than published.
var errBridgeAbandoned = errors.New("call ended before its bridge was created")

// callerNoAnswerReason is the termination reason of an ordered placement
// whose calling extension did not answer within the caller timeout
// (console-click-to-call design D1; spec: "A caller who does not answer
// rings no one").
const callerNoAnswerReason = "caller_no_answer"

// Service implements ports.CallService and structurally satisfies
// acl.EventSink (ParticipantAnswered/ParticipantLeft) without importing
// acl — see the package doc.
//
// In-flight calls live in memory (calls, bridges), not re-read from
// CallStore on every event: this is a deliberate choice for this walking
// skeleton, not an oversight — round-tripping Postgres for every single
// ARI event on the hot call-setup/teardown path is unnecessary work, and
// RLS tenant-scoping (SET LOCAL app.tenant_id) requires a tenant context
// this event-driven path does not otherwise carry (correlation only
// carries string IDs — see ports.CorrelationRegistrar). CallStore is
// still the durable, authoritative record: every meaningful transition
// is persisted via saveCall before this method returns.
type Service struct {
	mediaGateway ports.MediaGateway
	callStore    ports.CallStore
	license      ports.LicenseManager
	compliance   ports.ComplianceEngine
	registrar    ports.CorrelationRegistrar
	// inboundRouter resolves arriving calls (pbx-inbound-and-emergency
	// design D2). It defaults to NoInboundRouter, so telephony runs with
	// no pbx-core in the binary (LLD-03 DoD 15); the composition root
	// overrides it via SetInboundRouter where pbx-core is present.
	inboundRouter ports.InboundRouter
	callLimit     ports.TenantCallLimit
	admissions    ports.CallAdmissions
	attributor    ports.InboundAttributor
	// timeoutSeconds is the alerting timeout passed to MediaGateway.Originate
	// (PRD §11.1 Presenting; docs/hld/03-domain-model.md §2.1 default 20s).
	timeoutSeconds int
	logger         *slog.Logger

	mu    sync.Mutex
	calls map[string]*domain.Call
	// callLocks holds each live call's lock (lockCall), present while a
	// goroutine holds or waits for it.
	callLocks map[string]*callLock
	// snapshots is each live call as List reads it, published under mu
	// whenever the call's lock is released (and when the call is stored),
	// so List never waits for a call's lock.
	snapshots map[string]*liveSnapshot
	bridges   map[string]ports.BridgeID
	// bridgeSlots is the bridge creation in flight per call (ensureBridge):
	// one caller creates the bridge outside mu, the others wait on its
	// slot. bridgeClosed marks a call whose termination has begun, so a
	// creation that finishes afterwards destroys its bridge.
	bridgeSlots  map[string]*bridgeSlot
	bridgeClosed map[string]struct{}
	// arrived tracks calls that began with an arriving channel rather
	// than origination, keyed by call ID string. The entry maps the
	// caller participant to its engine channel (which, unlike
	// originated legs, has no deterministic address) and records
	// whether the caller has been answered yet.
	arrived map[string]*arrivedCall
	// ordered tracks calls originated in caller-first order, keyed by
	// call ID string: the caller participant, its placement timer, and
	// whether the destination may be originated yet.
	ordered map[string]*orderedCall
	// ivr tracks arriving callers waiting inside a call flow (a key, a
	// timer or a prompt), keyed by the caller channel id (D-90; D3 of
	// pbx-ivr-flow-graph).
	ivr map[string]*ivrSession
	// ivrPlaying holds, per caller channel, the playback finishes that
	// arrived while its session was out of ivr between starting a prompt
	// and waiting again; awaitIVR replays them (no finish is lost).
	ivrPlaying map[string]*ivrPlaying
	// ivrPromptBound is how long a prompt may play without reporting
	// finished before the session treats it as finished
	// (maxIVRPromptDuration; tests shorten it).
	ivrPromptBound time.Duration

	// Queue media (pbx-queues design D4, queue.go). The maps are guarded
	// by mu; queueMu serialises the queue operations themselves and is
	// never held while pbx-core is called.
	queueMu               sync.Mutex
	queueOutcome          ports.QueueOutcome
	queueAnsweredDeadline time.Duration
	queued                map[string]*queuedCall // by entry id
	queueByCall           map[string]string      // call id -> entry id
	offers                map[string]*queueOffer // by offer id
	offerLegs             map[string]*offerLeg   // by participant id
	endedOffers           map[string]struct{}
	endedOfferOrder       []string
	outcomes              *outcomeQueues
	outcomeRetryFirst     time.Duration
	outcomeRetryBudget    time.Duration
	// queueBusyTone is how long a busy refusal plays its tone before the
	// hang-up (queueBusyToneDuration; tests shorten it).
	queueBusyTone time.Duration

	// Voicemail session runner (pbx-voicemail design D4, D6, D14).
	mediaStager  ports.MediaStager
	voicemail    map[string]*vmSession // channel id -> active session
	vmRecordings map[string]*vmSession // recording name -> session awaiting RecordingFinished
}

// Live-call concurrency (pbx-queues task 5.3 gate). A live call's
// aggregate (its *domain.Call: state, participants and their fields) is
// read and written only under that call's lock, taken with lockCall at the
// entry points that reach the call: the event loop's handlers
// (CallArrived, ParticipantAnswered, ParticipantLeft, IVRDigit,
// IVRPlaybackFinished), the timers (callerTimedOut, ivrTimeout), the RPCs
// (InitiateCall, HangupCall) and the QueueMedia operations that touch the
// call (Hold, Offer, Connect, Leave, Refuse). Internal helpers assume the
// lock is held and never take it again (it is not reentrant). The event
// loop is serial, so the lock only orders it against the off-loop paths:
// a timer, an RPC or pbx-core's dispatcher. Cancel, Announce and the
// queue media steps touch no call aggregate and take no call lock.
//
// InitiateCall takes the lock before it stores the call (List and a
// hang-up can reach it from then on) and releases it once the call is
// Presenting, before the bridge and the legs: a leg's StasisStart must
// reach ParticipantAnswered within the engine's SDP window, so the lock is
// never held across origination. After the release it reads only the
// legs it captured under the lock (immutable ids and addresses).
//
// List takes no call lock: a holder may keep one across engine calls for
// seconds (askAnswered up to the answered deadline, Offer, Leave and Hold
// across ARI calls). It reads each call's snapshot (liveSnapshot), which
// the lock's release publishes under mu while the lock is still held, so
// a snapshot is always the call as last committed.
//
// Lock order: call lock, then queueMu, then mu. At most one call lock is
// held at a time, mu is held only briefly (never across an engine or
// store call, never while waiting for another lock; ensureBridge creates
// a bridge outside it, see bridgeSlot), and no lock is held while pbx-core is called back
// synchronously (askAnswered runs Answered under the call lock, but
// Answered never calls into telephony; outcomes are delivered off the
// caller's path by outcomeQueues).

// callLock is one live call's lock; refs counts its holders and waiters,
// so the entry is dropped when nobody needs it.
type callLock struct {
	mu   sync.Mutex
	refs int
}

// lockCall takes the call's lock and returns its release. A call that is
// not (or no longer) live still gets a lock: the caller then finds the
// call gone, as before.
func (s *Service) lockCall(id shareddomain.CallID) func() {
	key := id.String()
	s.mu.Lock()
	l, ok := s.callLocks[key]
	if !ok {
		l = &callLock{}
		s.callLocks[key] = l
	}
	l.refs++
	s.mu.Unlock()
	l.mu.Lock()
	return func() {
		// Publish before letting the next holder in, so snapshots are
		// published in the order the call's changes were committed.
		s.mu.Lock()
		s.publishLocked(key)
		l.refs--
		if l.refs == 0 {
			delete(s.callLocks, key)
		}
		s.mu.Unlock()
		l.mu.Unlock()
	}
}

// liveSnapshot is one live call as List reads it: an immutable copy of
// the call's live participants, taken under the call's lock. The queue
// entry and offer of each are joined at read time from the queue maps
// (guarded by mu), which change without the call's lock.
type liveSnapshot struct {
	tenant       shareddomain.TenantID
	callID       shareddomain.CallID
	participants []ports.LiveParticipant
}

// publishLocked replaces the call's snapshot with its current state, or
// drops it when the call is gone or terminated. The caller holds the
// call's lock and mu.
func (s *Service) publishLocked(key string) {
	call, ok := s.calls[key]
	if !ok || call.State == domain.CallTerminated {
		delete(s.snapshots, key)
		return
	}
	snap := &liveSnapshot{tenant: call.TenantID, callID: call.ID}
	for _, p := range call.Participants {
		if p.State == domain.ParticipantDisconnected {
			continue
		}
		snap.participants = append(snap.participants, ports.LiveParticipant{
			ParticipantID: p.ID, Role: p.Role, State: p.State,
			ExtensionID: clonePtr(p.ExtensionID), PrincipalID: clonePtr(p.PrincipalID),
			AnsweredAt: clonePtr(p.AnsweredAt),
		})
	}
	s.snapshots[key] = snap
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// orderedCall is the per-call state for an ordered (caller-first)
// placement (console-click-to-call design D1).
type orderedCall struct {
	callerParticipant     shareddomain.ParticipantID
	timer                 *time.Timer
	callerAnswered        bool
	destinationOriginated bool
	timedOut              bool
}

// arrivedCall is the per-call state for a call that began with an
// arriving channel.
type arrivedCall struct {
	callerParticipant shareddomain.ParticipantID
	callerRef         ports.ChannelRef
	answered          bool
	callerName        string
	// No-answer fallback armed for the currently ringing destination leg
	// (pbx-voicemail design D3, task 3.5). Cleared once the destination
	// answers, the caller hangs up, or the fallback fires.
	noAnswerTarget *ports.IVRTarget
	noAnswerDestID shareddomain.ParticipantID
}

// NewService wires a Service from its ports. timeoutSeconds is the
// alerting timeout for originated legs; pass 0 to use Asterisk's own
// default instead of an explicit one.
func NewService(
	mediaGateway ports.MediaGateway,
	callStore ports.CallStore,
	license ports.LicenseManager,
	compliance ports.ComplianceEngine,
	registrar ports.CorrelationRegistrar,
	timeoutSeconds int,
	logger *slog.Logger,
) *Service {
	return &Service{
		mediaGateway:   mediaGateway,
		callStore:      callStore,
		license:        license,
		compliance:     compliance,
		registrar:      registrar,
		inboundRouter:  ports.NoInboundRouter{},
		callLimit:      ports.NoTenantCallLimit{},
		timeoutSeconds: timeoutSeconds,
		logger:         logger,
		calls:          make(map[string]*domain.Call),
		callLocks:      make(map[string]*callLock),
		snapshots:      make(map[string]*liveSnapshot),
		bridges:        make(map[string]ports.BridgeID),
		bridgeSlots:    make(map[string]*bridgeSlot),
		bridgeClosed:   make(map[string]struct{}),
		arrived:        make(map[string]*arrivedCall),
		ordered:        make(map[string]*orderedCall),
		ivr:            make(map[string]*ivrSession),
		ivrPlaying:     make(map[string]*ivrPlaying),
		ivrPromptBound: maxIVRPromptDuration,

		queueAnsweredDeadline: ports.QueueAnsweredDeadline,
		queued:                make(map[string]*queuedCall),
		queueByCall:           make(map[string]string),
		offers:                make(map[string]*queueOffer),
		offerLegs:             make(map[string]*offerLeg),
		endedOffers:           make(map[string]struct{}),
		outcomes:              &outcomeQueues{},
		outcomeRetryFirst:     outcomeRetryFirst,
		outcomeRetryBudget:    outcomeRetryBudget,
		queueBusyTone:         queueBusyToneDuration,
		voicemail:             make(map[string]*vmSession),
		vmRecordings:          make(map[string]*vmSession),
	}
}

// SetInboundRouter overrides the default NoInboundRouter with pbx-core's
// implementation. Called by the composition root where pbx-core is part
// of the binary; telephony's own suites never call it (LLD-03 DoD 15).
func (s *Service) SetInboundRouter(router ports.InboundRouter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inboundRouter = router
}

// SetTenantCallLimit overrides the default NoTenantCallLimit with the
// trial limits identity holds (self-signup-google design D6). Called by
// the composition root; telephony's own suites never call it.
func (s *Service) SetTenantCallLimit(l ports.TenantCallLimit) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.callLimit = l
}

// SetCallAdmissions wires the store that admits a call under its tenant's
// live-call cap (self-signup-google design D6). A tenant with a cap and no
// admissions wired is refused: the cap fails closed.
func (s *Service) SetCallAdmissions(a ports.CallAdmissions) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.admissions = a
}

func (s *Service) tenantLimits() (ports.TenantCallLimit, ports.CallAdmissions) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.callLimit, s.admissions
}

// admitUnderTenantLimit screens a call against its tenant's live-call cap
// (self-signup-google design D6). It runs before the licence reservation,
// so a refused call reserves nothing. A tenant without a cap skips the
// lock entirely. Callers never pass an emergency call. stamped reports
// that a slot was taken, which the caller must give back
// (releaseAdmission) if the setup then fails.
func (s *Service) admitUnderTenantLimit(ctx context.Context, tenantID shareddomain.TenantID, callID shareddomain.CallID) (admitted, stamped bool, err error) {
	limits, admissions := s.tenantLimits()
	limit, err := limits.MaxConcurrentCalls(ctx, tenantID)
	if err != nil {
		return false, false, fmt.Errorf("read tenant call limit: %w", err)
	}
	if limit <= 0 {
		return true, false, nil
	}
	if admissions == nil {
		return false, false, errors.New("tenant has a call limit but no admissions store is wired")
	}
	ok, err := admissions.AdmitUnderLimit(ctx, tenantID, callID, limit)
	if err != nil {
		return false, false, err
	}
	return ok, ok, nil
}

// releaseAdmissionOnError gives back a call's slot when its setup failed
// after admission (*errp set on return), since such a call may never be
// closed. Deferred by the screening paths. Best effort: if it fails too,
// the slot comes back when the process restarts (only the current run's
// admissions count).
func (s *Service) releaseAdmissionOnError(ctx context.Context, stamped bool, tenantID shareddomain.TenantID, callID shareddomain.CallID, errp *error) {
	if !stamped || *errp == nil {
		return
	}
	_, admissions := s.tenantLimits()
	if admissions == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := admissions.ReleaseAdmission(ctx, tenantID, callID); err != nil {
		s.logger.Error("release tenant call-limit admission failed; the slot is held until restart",
			"error", err, "call_id", callID, "tenant_id", tenantID)
	}
}

// refuseOverTenantLimit screens an outbound call against its tenant's
// live-call cap. Over the cap the call is ended with ReasonTenantLimit,
// and when the cap cannot be checked with ReasonTenantLimitUnchecked,
// before any reservation or engine contact; refused is then true and the
// caller reads the reason from the call, as for any screened-out call.
// A refusal is never an error, so placement does not lay it at a trunk's
// door. stamped is as for admitUnderTenantLimit.
func (s *Service) refuseOverTenantLimit(ctx context.Context, call *domain.Call) (refused, stamped bool, err error) {
	admitted, stamped, err := s.admitUnderTenantLimit(ctx, call.TenantID, call.ID)
	reason := ports.ReasonTenantLimit
	switch {
	case err != nil:
		s.logger.Error("tenant call limit check failed; refusing",
			"error", err, "call_id", call.ID, "tenant_id", call.TenantID)
		reason = ports.ReasonTenantLimitUnchecked
	case admitted:
		return false, stamped, nil
	default:
		s.logger.Info("call refused at the tenant's concurrent-call limit",
			"call_id", call.ID, "tenant_id", call.TenantID)
	}
	endEvents, err := call.Terminate(reason, time.Now().UTC())
	if err != nil {
		return false, false, fmt.Errorf("terminate over tenant limit: %w", err)
	}
	if err := s.saveCall(ctx, call, endEvents...); err != nil {
		return false, false, err
	}
	s.removeCall(call.ID)
	return true, false, nil
}

// SetInboundAttributor wires the attributor that names the tenant of a
// call on the shared carrier ingress (D-77). Without one, a channel with
// no endpoint-configured tenant is refused, as before.
func (s *Service) SetInboundAttributor(a ports.InboundAttributor) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attributor = a
}

func (s *Service) inboundAttributor() ports.InboundAttributor {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attributor
}

func (s *Service) router() ports.InboundRouter {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inboundRouter
}

func (s *Service) arrivedOf(callID shareddomain.CallID) (arrivedCall, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.arrived[callID.String()]
	if !ok {
		return arrivedCall{}, false
	}
	return *a, true
}

func (s *Service) markArrivedAnswered(callID shareddomain.CallID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a, ok := s.arrived[callID.String()]; ok {
		a.answered = true
	}
}

func (s *Service) setNoAnswerFallback(callID shareddomain.CallID, destID shareddomain.ParticipantID, target *ports.IVRTarget, callerName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.arrived[callID.String()]
	if !ok {
		return
	}
	if callerName != "" {
		a.callerName = callerName
	}
	if target == nil {
		a.noAnswerTarget = nil
		a.noAnswerDestID = shareddomain.ParticipantID{}
		return
	}
	cp := *target
	a.noAnswerTarget = &cp
	a.noAnswerDestID = destID
}

func (s *Service) clearNoAnswerFallback(callID shareddomain.CallID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a, ok := s.arrived[callID.String()]; ok {
		a.noAnswerTarget = nil
		a.noAnswerDestID = shareddomain.ParticipantID{}
	}
}

// consumeNoAnswerFallback atomically claims the pending no-answer fallback
// if and only if participantID is the currently ringing destination leg.
// When the caller hangs up while ringing, any pending fallback is cleared
// and ok is false so nothing continues.
func (s *Service) consumeNoAnswerFallback(callID shareddomain.CallID, participantID shareddomain.ParticipantID) (arrivedCall, ports.IVRTarget, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.arrived[callID.String()]
	if !ok || a.noAnswerTarget == nil {
		return arrivedCall{}, ports.IVRTarget{}, false
	}
	if a.noAnswerDestID != participantID {
		a.noAnswerTarget = nil
		a.noAnswerDestID = shareddomain.ParticipantID{}
		return arrivedCall{}, ports.IVRTarget{}, false
	}
	target := *a.noAnswerTarget
	a.noAnswerTarget = nil
	a.noAnswerDestID = shareddomain.ParticipantID{}
	return *a, target, true
}

// InitiateCall creates a two-party Call (caller, callee — never fixed
// role columns, D-18), screens it (capacity + compliance), and — if
// permitted — originates both legs. Both legs are originated by us in
// this change, so correlation is registered synchronously here
// (originateParticipant), before either channel exists in Asterisk;
// neither leg's StasisStart needs to teach the ACL anything new (LLD-01
// §4.4, EventLoop's doc comment).
func (s *Service) InitiateCall(ctx context.Context, cmd ports.InitiateCallCommand) (_ shareddomain.CallID, retErr error) {
	now := time.Now().UTC()
	callID := shareddomain.NewCallID()
	call := domain.NewCall(callID, cmd.TenantID, cmd.Direction, cmd.SourceNumber, cmd.DestNumber, now)

	caller := &domain.CallParticipant{
		ID: shareddomain.NewParticipantID(), CallID: callID, TenantID: cmd.TenantID,
		Role: domain.RoleCaller, EndpointURI: cmd.SourceEndpointURI, JoinedAt: now,
		ExtensionID: cmd.SourceExtensionID, PrincipalID: cmd.SourcePrincipalID,
	}
	callee := &domain.CallParticipant{
		ID: shareddomain.NewParticipantID(), CallID: callID, TenantID: cmd.TenantID,
		Role: domain.RoleAgent, EndpointURI: cmd.DestEndpointURI, JoinedAt: now,
		ExtensionID: cmd.DestExtensionID, PrincipalID: cmd.DestPrincipalID,
	}
	if err := call.AddParticipant(caller); err != nil {
		return shareddomain.CallID{}, fmt.Errorf("add caller participant: %w", err)
	}
	if err := call.AddParticipant(callee); err != nil {
		return shareddomain.CallID{}, fmt.Errorf("add callee participant: %w", err)
	}

	// The call's lock is held from before the call is stored (List and a
	// hang-up can reach it from then on) until it is Presenting; it is
	// released before the bridge and the legs (the SDP window, see
	// Live-call concurrency).
	unlock := s.lockCall(callID)
	locked := true
	release := func() {
		if locked {
			locked = false
			unlock()
		}
	}
	defer release()

	s.storeCall(call)
	if err := s.saveCall(ctx, call, call.InitiatedEvent()); err != nil {
		return shareddomain.CallID{}, err
	}

	if err := call.TransitionToScreening(); err != nil {
		return shareddomain.CallID{}, fmt.Errorf("transition to screening: %w", err)
	}

	// INV-01: a bypass-marked call skips Screening entirely. Both consults
	// are skipped — capacity (licensing must never be positioned to block
	// one: spec capacity-enforcement, task 6.3) and compliance
	// (calling-hours and do-not-call rules must not interpose on emergency
	// either). Identification stays pbx-core's job (LLD-03 §4.3, §10.1);
	// cmd.BypassScreening is the exemption point its application layer
	// drives from domain.IsEmergency. No reservation is taken, so
	// teardown's unconditional ReleaseCapacity lands on its documented
	// no-op for unreserved IDs.
	capVerdict := ports.CapacityVerdict{Permitted: true}
	compVerdict := ports.ComplianceVerdict{Permitted: true}
	if cmd.BypassScreening {
		s.logger.Info("screening bypassed for emergency call",
			"call_id", call.ID, "tenant_id", cmd.TenantID)
	} else {
		refused, stamped, err := s.refuseOverTenantLimit(ctx, call)
		if err != nil {
			return shareddomain.CallID{}, err
		}
		if refused {
			return callID, nil
		}
		// Every later failure returns an error: give the slot back, or it
		// is held until the process restarts.
		defer s.releaseAdmissionOnError(ctx, stamped, cmd.TenantID, call.ID, &retErr)
		capVerdict, err = s.license.ValidateCapacity(ctx, cmd.TenantID, call.ID.String(), 1)
		if err != nil {
			return shareddomain.CallID{}, fmt.Errorf("validate capacity: %w", err)
		}
		compVerdict, err = s.compliance.Evaluate(ctx, cmd.TenantID, cmd.DestNumber)
		if err != nil {
			return shareddomain.CallID{}, fmt.Errorf("evaluate compliance: %w", err)
		}
	}

	screenEvents, err := call.ApplyScreeningVerdict(capVerdict.Permitted, compVerdict.Permitted, time.Now().UTC())
	if err != nil {
		return shareddomain.CallID{}, fmt.Errorf("apply screening verdict: %w", err)
	}
	if err := s.saveCall(ctx, call, screenEvents...); err != nil {
		return shareddomain.CallID{}, err
	}
	if call.State == domain.CallTerminated {
		// Screened out — not an API-level error; the caller reads the
		// rejection from the persisted call's TerminationReason (or the
		// published event) via GetCall.
		s.removeCall(callID)
		return callID, nil
	}

	if err := call.TransitionToPresenting(); err != nil {
		return shareddomain.CallID{}, fmt.Errorf("transition to presenting: %w", err)
	}
	if err := s.saveCall(ctx, call); err != nil {
		return shareddomain.CallID{}, err
	}
	legs := slices.Clone(call.Participants)
	release()

	// Create the bridge before originating anyone: against real
	// Asterisk, the window between a channel's StasisStart and its own
	// SDP-completion deadline is tight (observed directly — see
	// EventLoop's doc comment), and ensureBridge's ARI round trip on the
	// first participant's StasisStart was, by itself, consistently too
	// slow to make it. Creating the bridge here means StasisStart's
	// handler only ever needs one ARI call (AddChannelToBridge), not two.
	if _, err := s.ensureBridge(ctx, callID); err != nil {
		if errors.Is(err, errBridgeAbandoned) {
			// Hung up while presenting: nothing is originated, and, as
			// for a screened-out call, the outcome is read from the call.
			return callID, nil
		}
		return shareddomain.CallID{}, fmt.Errorf("create bridge: %w", err)
	}

	// Caller-first placement (console-click-to-call design D1): ring the
	// calling extension alone, and originate the destination only from
	// ParticipantAnswered once that extension answers. The timer ends a
	// placement nobody picks up, and the destination is never rung.
	if cmd.Ordered {
		callerTimeout := cmd.CallerTimeout
		if callerTimeout <= 0 {
			callerTimeout = ports.DefaultCallerTimeout
		}
		// Arm before originating: the caller can answer while this
		// function is still running, and the ordered state must exist
		// first or the answer would be treated as an ordinary one and
		// the destination would never be rung.
		s.armCallerTimeout(ctx, callID, caller.ID, callerTimeout)
		// Give the engine a longer alerting window than the platform's
		// timer, so the timer — not the engine — decides the reason
		// (caller_no_answer) and the capacity release.
		if err := s.originateParticipantWithTimeout(ctx, cmd.TenantID, callID, caller, "", callerAlertSeconds(callerTimeout)); err != nil {
			return shareddomain.CallID{}, fmt.Errorf("originate caller: %w", err)
		}
		return callID, nil
	}

	for _, p := range legs {
		if err := s.originateParticipant(ctx, cmd.TenantID, callID, p, ""); err != nil {
			return shareddomain.CallID{}, fmt.Errorf("originate participant %s: %w", p.ID, err)
		}
	}

	return callID, nil
}

// armCallerTimeout starts the caller-first placement timer. The timer is
// associated with the call and cancelled when the caller answers or the
// call ends, so a timer never outlives its call. It keeps ctx's values
// but not its cancellation: the request that placed the call has usually
// returned long before the timer fires.
func (s *Service) armCallerTimeout(ctx context.Context, callID shareddomain.CallID, callerID shareddomain.ParticipantID, timeout time.Duration) {
	if timeout <= 0 {
		timeout = ports.DefaultCallerTimeout
	}
	oc := &orderedCall{callerParticipant: callerID}
	timerCtx := context.WithoutCancel(ctx)
	s.mu.Lock()
	s.ordered[callID.String()] = oc
	oc.timer = time.AfterFunc(timeout, func() { s.callerTimedOut(timerCtx, callID) })
	s.mu.Unlock()
}

// callerAlertSeconds is the caller leg's engine alerting window: a few
// seconds longer than the placement timer, so the platform's timer fires
// first and records caller_no_answer rather than the engine's generic
// no-answer timeout.
func callerAlertSeconds(timeout time.Duration) int {
	seconds := int(timeout/time.Second) + 5
	if timeout%time.Second != 0 {
		seconds++
	}
	return seconds
}

// callerTimedOut ends an ordered placement whose caller never answered:
// no destination was originated, the caller's leg is released, and the
// capacity reserved at placement is given back (finalizeTermination does
// that). A call that already ended, or whose caller has answered, is left
// alone.
func (s *Service) callerTimedOut(ctx context.Context, callID shareddomain.CallID) {
	defer s.lockCall(callID)()
	s.mu.Lock()
	oc, ok := s.ordered[callID.String()]
	if !ok || oc.callerAnswered || oc.timedOut {
		s.mu.Unlock()
		return
	}
	oc.timedOut = true
	call, ok := s.calls[callID.String()]
	s.mu.Unlock()
	if !ok {
		return
	}

	if err := s.finalizeTermination(ctx, call, callerNoAnswerReason); err != nil {
		s.logger.Error("terminate unanswered caller placement", "error", err, "call_id", callID)
		return
	}
	s.releaseLegs(ctx, callID, []ports.ChannelRef{participantChannel(oc.callerParticipant)})
}

// orderedDestination is called from ParticipantAnswered. When participantID
// is the caller of an ordered placement, it marks the caller answered,
// cancels the timer, and returns the destination participant to originate
// — exactly once. handled is true for an ordered caller even when there is
// nothing left to originate (a placement already timed out, or a duplicate
// answer event). A non-caller, or a non-ordered call, returns handled false.
func (s *Service) orderedDestination(call *domain.Call, participantID shareddomain.ParticipantID) (*domain.CallParticipant, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	oc, ok := s.ordered[call.ID.String()]
	if !ok || oc.callerParticipant != participantID {
		return nil, false
	}
	if oc.timedOut {
		return nil, true
	}
	oc.callerAnswered = true
	if oc.timer != nil {
		oc.timer.Stop()
	}
	if oc.destinationOriginated {
		return nil, true
	}
	for _, p := range call.Participants {
		if p.ID != oc.callerParticipant {
			oc.destinationOriginated = true
			return p, true
		}
	}
	return nil, true
}

// connectArrived adds the routed destination to an arriving call and
// originates its leg. A destination that cannot be reached refuses the
// caller 480 rather than leaving it ringing.
func (s *Service) connectArrived(ctx context.Context, call *domain.Call, decision ports.InboundDecision, callerRef ports.ChannelRef, now time.Time) error {
	if decision.Flow != nil {
		return s.enterIVR(ctx, call, decision.Flow, callerRef)
	}
	if decision.Voicemail != nil {
		return s.enterVoicemail(ctx, call, decision.Voicemail, callerRef)
	}
	tenantID, callID := call.TenantID, call.ID
	destination := &domain.CallParticipant{
		ID: shareddomain.NewParticipantID(), CallID: callID, TenantID: tenantID,
		Role: domain.RoleAgent, EndpointURI: decision.DestinationURI, JoinedAt: now,
		ExtensionID: decision.DestinationExtensionID, PrincipalID: decision.DestinationPrincipalID,
	}
	for _, p := range call.Participants {
		if p.Role == domain.RoleCaller {
			p.ExtensionID, p.PrincipalID = decision.CallerExtensionID, decision.CallerPrincipalID
			break
		}
	}
	if err := call.AddParticipant(destination); err != nil {
		return fmt.Errorf("add arrived destination participant: %w", err)
	}
	// The destination must be persisted before origination: the channel
	// history row originateParticipant writes references it, and the
	// database refuses orphans.
	if err := s.saveCall(ctx, call); err != nil {
		return err
	}
	// The destination is shown who is calling: the dialling extension,
	// or the carrier's caller (phase-a-hardening D2).
	callerID := presentedCallerID(call.SourceNumber, decision.CallerName)
	timeoutSec := s.timeoutSeconds
	if decision.RingSeconds > 0 {
		timeoutSec = decision.RingSeconds
	}
	s.setNoAnswerFallback(callID, destination.ID, decision.NoAnswer, decision.CallerName)
	if err := s.originateParticipantWithTimeout(ctx, tenantID, callID, destination, callerID, timeoutSec); err != nil {
		if a, target, ok := s.consumeNoAnswerFallback(callID, destination.ID); ok {
			s.logger.Info("arriving call's destination unreachable; continuing to no-answer fallback",
				"error", err, "call_id", callID, "tenant_id", tenantID)
			if events, derr := call.DisconnectParticipant(destination.ID, time.Now().UTC()); derr == nil {
				_ = s.saveCall(ctx, call, events...)
			}
			return s.continueNoAnswer(ctx, call, a, target, ports.ContinueCauseUnreachable)
		}
		// The caller must hear why, never silence (spec inbound-routing:
		// "No arriving call is left silent"): a destination that cannot be
		// reached — an extension with no device registered — is 480.
		s.logger.Warn("arriving call's destination could not be reached; refusing",
			"error", err, "call_id", callID, "tenant_id", tenantID)
		if rerr := s.refuseArrived(ctx, callID, callerRef, ports.RefusalUnreachable, inboundRefusalReason(ports.RefusalUnreachable)); rerr != nil {
			return fmt.Errorf("originate arrived destination %s: %w (and refusing the caller: %v)", destination.ID, err, rerr)
		}
		return nil
	}

	return nil
}

// continueNoAnswer asks InboundRouter.Continue what follows an unanswered
// extension leg (timeout, SIP 486 busy, or 480/unregistered) and hands the
// arriving caller to the returned voicemail session (or refuses with the
// stated reason, never silence; pbx-voicemail design D3).
func (s *Service) continueNoAnswer(ctx context.Context, call *domain.Call, a arrivedCall, target ports.IVRTarget, cause ports.ContinueCause) error {
	res, err := s.router().Continue(ctx, ports.ContinueRequest{
		TenantID:     call.TenantID,
		CallID:       call.ID,
		CallerNumber: call.SourceNumber,
		CallerName:   a.callerName,
		Target:       target,
		Cause:        cause,
	})
	if err != nil {
		s.logger.Warn("no-answer continuation failed; ending call",
			"error", err, "call_id", call.ID, "cause", cause)
		return s.endArrivedNoAnswer(ctx, call, a, ports.RefusalUnreachable, "no_answer", false)
	}
	switch {
	case res.Voicemail != nil:
		return s.enterVoicemail(ctx, call, res.Voicemail, a.callerRef)
	case res.Flow != nil:
		return s.enterIVR(ctx, call, res.Flow, a.callerRef)
	case res.Refused != "":
		refuseCause := ports.RefusalUnreachable
		busyTone := res.Busy || res.Refused == "voicemail_unavailable"
		if res.Busy {
			refuseCause = ports.RefusalBusy
		}
		return s.endArrivedNoAnswer(ctx, call, a, refuseCause, res.Refused, busyTone)
	default:
		return s.endArrivedNoAnswer(ctx, call, a, ports.RefusalUnreachable, "no_answer", false)
	}
}

func (s *Service) endArrivedNoAnswer(ctx context.Context, call *domain.Call, a arrivedCall, refuseCause ports.RefusalCause, reason string, busyToneAfterAnswer bool) error {
	if !a.answered {
		s.dropBridge(ctx, call.ID)
		return s.refuseArrived(ctx, call.ID, a.callerRef, refuseCause, reason)
	}
	if busyToneAfterAnswer {
		return s.busyThenHangup(ctx, call, a.callerRef, reason)
	}
	return s.terminateIVR(ctx, call, a.callerRef, reason)
}

func continueCauseFromString(cause string) ports.ContinueCause {
	switch cause {
	case string(ports.ContinueCauseBusy):
		return ports.ContinueCauseBusy
	case string(ports.ContinueCauseUnreachable):
		return ports.ContinueCauseUnreachable
	default:
		return ports.ContinueCauseNoAnswer
	}
}

// attribute asks the inbound attributor which tenant and trunk a
// tenantless channel belongs to. Not found when there is no attributor,
// the endpoint is not the ingress, or no single trunk matches;
// unavailable when the lookup itself failed — never a guess.
func (s *Service) attribute(ctx context.Context, sourceEndpoint, sourceAddress, dialled string) (ports.Attribution, ports.RefusalCause) {
	a := s.inboundAttributor()
	if a == nil {
		return ports.Attribution{}, ports.RefusalNotFound
	}
	got, err := a.Attribute(ctx, ports.AttributionRequest{SourceEndpoint: sourceEndpoint, SourceAddress: sourceAddress, Dialled: dialled})
	switch {
	case err != nil:
		s.logger.Error("inbound attribution failed; refusing rather than guessing", "error", err, "source_endpoint", sourceEndpoint)
		return ports.Attribution{}, ports.RefusalUnavailable
	case !got.Applies, got.Refused:
		return ports.Attribution{}, ports.RefusalNotFound
	}
	return got, ports.RefusalNone
}

// arrivalTenant is the tenant an arriving channel belongs to, and the
// endpoint to treat it as arriving on. The endpoint's own configuration
// names it; failing that — the shared carrier ingress (D-77) — it is
// attributed before anything is recorded, because there is no tenant to
// record a refusal under. ok is false when the channel was refused here.
func (s *Service) arrivalTenant(ctx context.Context, tenantIDStr, sourceEndpoint, sourceAddress, dialled, channelID string) (shareddomain.TenantID, string, bool, error) {
	if tenantID, err := shareddomain.ParseTenantID(tenantIDStr); err == nil {
		return tenantID, sourceEndpoint, true, nil
	}
	attributed, refusal := s.attribute(ctx, sourceEndpoint, sourceAddress, dialled)
	if refusal == ports.RefusalNone {
		return attributed.TenantID, attributed.SourceEndpoint, true, nil
	}
	s.logger.Warn("arriving call without a tenant; refusing", "channel_id", channelID, "source_endpoint", sourceEndpoint)
	if err := s.mediaGateway.RejectChannel(ctx, ports.ChannelRef(channelID), refusal); err != nil {
		return shareddomain.TenantID{}, "", false, fmt.Errorf("reject tenantless arriving channel: %w", err)
	}
	return shareddomain.TenantID{}, "", false, nil
}

// CallArrived handles a channel that arrived at the engine without
// having been originated by the platform (pbx-inbound-and-emergency
// design D3). It implements the shape acl.EventSink declares for
// uncorrelated StasisStarts (structurally — this package never imports
// acl), alongside ParticipantAnswered/ParticipantLeft.
//
// The arriving channel becomes the call's caller participant, correlated
// under its own channel id. The router decides what the call is; a
// refusal is signalled at the SIP edge (never silence) and the call
// terminates with the reason. Otherwise the call is screened unless
// bypassed, the caller hears ringing while the destination leg is
// originated exactly as today, and the caller is answered and bridged
// when the destination answers (in ParticipantAnswered).
//
// A channel with no tenant variable is rejected NotFound without the
// router ever being consulted (design D1): without a tenant there is
// nothing to resolve and no scope to persist a call in.
func (s *Service) CallArrived(ctx context.Context, tenantIDStr, sourceEndpoint, sourceAddress, dialled, callerNumber, channelID string) (retErr error) {
	tenantID, sourceEndpoint, ok, err := s.arrivalTenant(ctx, tenantIDStr, sourceEndpoint, sourceAddress, dialled, channelID)
	if err != nil || !ok {
		return err
	}

	now := time.Now().UTC()
	callID := shareddomain.NewCallID()
	callerRef := ports.ChannelRef(channelID)
	// Held from the start: a timer or pbx-core may reach the call as soon
	// as it is stored (an IVR timer, a queue offer).
	defer s.lockCall(callID)()

	call := domain.NewCall(callID, tenantID, domain.Inbound, callerNumber, dialled, now)
	caller := &domain.CallParticipant{
		ID: shareddomain.NewParticipantID(), CallID: callID, TenantID: tenantID,
		Role: domain.RoleCaller, EndpointURI: "PJSIP/" + sourceEndpoint, JoinedAt: now,
	}
	if err := call.AddParticipant(caller); err != nil {
		return fmt.Errorf("add arriving caller participant: %w", err)
	}

	s.storeCall(call)
	if err := s.saveCall(ctx, call, call.InitiatedEvent()); err != nil {
		return err
	}

	decision, err := s.router().ResolveInbound(ctx, ports.InboundRequest{
		TenantID: tenantID, CallID: callID,
		SourceEndpoint: sourceEndpoint, Dialled: dialled, CallerNumber: callerNumber,
	})
	if err != nil {
		s.logger.Error("inbound router failed; refusing rather than hanging",
			"error", err, "call_id", callID, "tenant_id", tenantID)
		return s.refuseArrived(ctx, callID, callerRef,
			ports.RefusalUnavailable, "inbound routing failed")
	}
	// The router owns the call's direction (inbound from a trunk,
	// internal between extensions) and, for a desk phone, who is calling;
	// both are recorded once decided.
	call.Direction = decision.Direction
	if decision.CallerNumber != "" {
		call.SourceNumber = decision.CallerNumber
	}

	if decision.Refuse != ports.RefusalNone {
		return s.refuseArrived(ctx, callID, callerRef,
			decision.Refuse, inboundRefusalReason(decision.Refuse))
	}

	if err := call.TransitionToScreening(); err != nil {
		return fmt.Errorf("transition arrived call to screening: %w", err)
	}
	if err := s.saveCall(ctx, call); err != nil {
		return err
	}

	if !decision.BypassScreening {
		admitted, stamped, err := s.admitUnderTenantLimit(ctx, tenantID, call.ID)
		if err != nil {
			s.logger.Error("tenant call limit check for arrived call failed; refusing",
				"error", err, "call_id", callID)
			return s.refuseArrived(ctx, callID, callerRef,
				ports.RefusalUnavailable, ports.ReasonTenantLimitUnchecked)
		}
		if !admitted {
			return s.refuseArrived(ctx, callID, callerRef,
				ports.RefusalUnavailable, ports.ReasonTenantLimit)
		}
		// A refusal below ends the call, which frees its slot; a failure
		// returns an error and may leave the call open, so give the slot
		// back then.
		defer s.releaseAdmissionOnError(ctx, stamped, tenantID, call.ID, &retErr)
		capVerdict, err := s.license.ValidateCapacity(ctx, tenantID, call.ID.String(), 1)
		if err != nil {
			s.logger.Error("validate capacity for arrived call failed; refusing",
				"error", err, "call_id", callID)
			return s.refuseArrived(ctx, callID, callerRef,
				ports.RefusalUnavailable, "capacity check failed")
		}
		if !capVerdict.Permitted {
			return s.refuseArrived(ctx, callID, callerRef,
				ports.RefusalUnavailable, "capacity verdict rejected the call")
		}
		compVerdict, err := s.compliance.Evaluate(ctx, tenantID, dialled)
		if err != nil {
			s.logger.Error("evaluate compliance for arrived call failed; refusing",
				"error", err, "call_id", callID)
			return s.refuseArrived(ctx, callID, callerRef,
				ports.RefusalForbidden, "compliance check failed")
		}
		if !compVerdict.Permitted {
			return s.refuseArrived(ctx, callID, callerRef,
				ports.RefusalForbidden, "compliance verdict rejected the call")
		}
	} else {
		s.logger.Info("screening bypassed for arriving emergency call",
			"call_id", call.ID, "tenant_id", tenantID)
	}

	if _, err := call.ApplyScreeningVerdict(true, true, time.Now().UTC()); err != nil {
		return fmt.Errorf("apply screening verdict to arrived call: %w", err)
	}
	if err := s.saveCall(ctx, call); err != nil {
		return err
	}

	if err := call.TransitionToPresenting(); err != nil {
		return fmt.Errorf("transition arrived call to presenting: %w", err)
	}
	if err := s.saveCall(ctx, call); err != nil {
		return err
	}

	// The bridge exists before either leg needs it, exactly as in
	// InitiateCall: the destination leg's StasisStart must find a bridge
	// to join with a single ARI call.
	if _, err := s.ensureBridge(ctx, callID); err != nil {
		return fmt.Errorf("create bridge for arrived call: %w", err)
	}

	// The caller is correlated under its own channel id (D-19): the id
	// Asterisk assigned, not one we chose.
	s.registrar.RegisterCorrelation(channelID, tenantID.String(), callID.String(), caller.ID.String())
	s.mu.Lock()
	s.arrived[callID.String()] = &arrivedCall{callerParticipant: caller.ID, callerRef: callerRef}
	s.mu.Unlock()

	if err := s.callStore.AddChannelHistory(ctx, tenantID, caller.ID, callerRef, "", "arrived"); err != nil {
		return fmt.Errorf("add channel history for arriving caller: %w", err)
	}

	if err := s.mediaGateway.RingChannel(ctx, callerRef); err != nil {
		return fmt.Errorf("ring arriving caller: %w", err)
	}

	return s.connectArrived(ctx, call, decision, callerRef, now)
}

// refuseArrived rejects an arriving channel at the SIP edge and records
// the call as terminated with the reason. The call must already be
// stored; it is removed from the in-flight set like a screened-out
// originated call.
func (s *Service) refuseArrived(ctx context.Context, callID shareddomain.CallID, callerRef ports.ChannelRef, cause ports.RefusalCause, reason string) error {
	call, ok := s.loadCall(callID)
	if !ok {
		return fmt.Errorf("refuse arrived call %s: %w", callID, ErrCallNotFound)
	}
	if err := s.mediaGateway.RejectChannel(ctx, callerRef, cause); err != nil {
		return fmt.Errorf("reject arrived channel: %w", err)
	}
	terminateEvents, err := call.Terminate(reason, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("terminate refused arrived call: %w", err)
	}
	if err := s.saveCall(ctx, call, terminateEvents...); err != nil {
		return err
	}
	// A refusal after screening granted capacity — a compliance refusal,
	// or a destination that could not be reached — must give the channel
	// back. Releasing a call that holds nothing is a no-op (D-58), so
	// every refusal releases.
	if err := s.license.ReleaseCapacity(ctx, callID.String()); err != nil {
		s.logger.Error("release capacity on refusal", "error", err, "call_id", callID)
	}
	s.removeCall(callID)
	return nil
}

// inboundRefusalReason names why a router-refused arriving call ended,
// for the persisted record. Screening refusals reuse the originated
// path's reason strings.
func inboundRefusalReason(cause ports.RefusalCause) string {
	switch cause {
	case ports.RefusalNotFound:
		return "inbound call refused: destination not found"
	case ports.RefusalUnavailable:
		return "inbound call refused: no capacity"
	case ports.RefusalForbidden:
		return "inbound call refused: compliance rejected the call"
	case ports.RefusalUnreachable:
		return "inbound call refused: destination unreachable"
	default:
		return "inbound call refused"
	}
}

// AnswerParticipant, HoldParticipant, and TransferParticipant are not
// implemented in this change (LLD-01 §1's out-of-scope table): both legs
// connect via ParticipantAnswered reacting to real ARI events, not an
// explicit answer command, and hold/transfer are separate later changes
// against the same ports.

func (s *Service) AnswerParticipant(context.Context, shareddomain.CallID, shareddomain.ParticipantID) error {
	return fmt.Errorf("AnswerParticipant: %w", ErrNotImplemented)
}

func (s *Service) HoldParticipant(context.Context, shareddomain.CallID, shareddomain.ParticipantID) error {
	return fmt.Errorf("HoldParticipant: %w", ErrNotImplemented)
}

func (s *Service) TransferParticipant(context.Context, ports.TransferCommand) error {
	return fmt.Errorf("TransferParticipant: %w", ErrNotImplemented)
}

// HangupCall ends a Call: records final usage and disconnects every
// still-Connected participant, then finalizes to Terminated. Idempotent
// against events that arrive afterward — DisconnectParticipant/Terminate
// both reject a Terminated call (domain.ErrCallTerminated), which
// ParticipantLeft logs and treats as a no-op, not a fatal error.
func (s *Service) HangupCall(ctx context.Context, callID shareddomain.CallID, reason string) error {
	defer s.lockCall(callID)()
	call, ok := s.loadCall(callID)
	if !ok {
		return fmt.Errorf("hangup call %s: %w", callID, ErrCallNotFound)
	}
	if call.State == domain.CallTerminated {
		return domain.ErrCallTerminated
	}

	// The legs still on the engine, resolved to channels NOW: before the
	// loop below marks the connected ones Disconnected, and before
	// finalizeTermination forgets an arrived caller's channel (removeCall
	// deletes it — resolving afterwards silently fell back to the wrong
	// channel and left an arrived caller on the line).
	var live []ports.ChannelRef
	for _, p := range call.Participants {
		if p.State != domain.ParticipantDisconnected {
			live = append(live, s.legRef(callID, p.ID))
		}
	}

	now := time.Now().UTC()
	for _, p := range call.Participants {
		if p.State != domain.ParticipantConnected {
			continue
		}
		if err := s.recordUsageForParticipant(ctx, call, p, now); err != nil {
			s.logger.Error("record usage on hangup", "error", err, "call_id", callID, "participant_id", p.ID)
		}
		if _, err := call.DisconnectParticipant(p.ID, now); err != nil {
			s.logger.Error("disconnect participant on hangup", "error", err, "call_id", callID, "participant_id", p.ID)
		}
	}

	if err := s.finalizeTermination(ctx, call, reason); err != nil {
		return err
	}

	// Release every leg on the engine. Destroying the bridge alone left
	// both phones on the line, media still flowing, with the call recorded
	// as Terminated — found by pbx-call-placement's UAT, where a real phone
	// stayed in the call until killed. Done AFTER finalizeTermination, so
	// the ChannelDestroyed events this triggers find the call already gone
	// rather than racing a second termination. A leg the far end has just
	// hung up is already destroyed; that failure is expected and logged.
	s.releaseLegs(ctx, callID, live)
	return nil
}

// participantChannel is the engine channel a participant's leg is
// originated with. Deterministic, so a leg can be addressed by its
// participant alone (D-19 correlation).
// legRef is the engine channel of one participant: the channel an
// arrived caller came in on, or the atsa-part-<id> channel the platform
// originated for every other leg. Resolve it before finalizing a call.
func (s *Service) legRef(callID shareddomain.CallID, participantID shareddomain.ParticipantID) ports.ChannelRef {
	if a, ok := s.arrivedOf(callID); ok && a.callerParticipant == participantID {
		return a.callerRef
	}
	return participantChannel(participantID)
}

// releaseLegs hangs up channels after the call is finalized, so the
// ChannelDestroyed events find it gone rather than racing a second
// termination. A leg the far end already hung up fails; that is
// expected and only logged.
func (s *Service) releaseLegs(ctx context.Context, callID shareddomain.CallID, refs []ports.ChannelRef) {
	for _, ref := range refs {
		if err := s.mediaGateway.DestroyChannel(ctx, ref); err != nil {
			s.logger.Debug("release leg", "error", err, "call_id", callID, "channel", ref)
		}
	}
}

func participantChannel(id shareddomain.ParticipantID) ports.ChannelRef {
	return ports.ChannelRef("atsa-part-" + id.String())
}

// ParticipantAnswered implements the shape acl.EventSink declares
// (structurally — this package never imports acl). Connects the
// participant, bridges its channel into the call's bridge (creating the
// bridge on the first connect), and persists.
//
// For a call that began with an arriving channel, the answering leg is
// the originated destination: answering it also answers the waiting
// caller and bridges both, which is what moves the call to Active by
// the existing two-connected rule (design D3).
func (s *Service) ParticipantAnswered(ctx context.Context, _, callIDStr, participantIDStr, channelID string) error {
	callID, err := shareddomain.ParseCallID(callIDStr)
	if err != nil {
		return fmt.Errorf("parse call id: %w", err)
	}
	participantID, err := shareddomain.ParseParticipantID(participantIDStr)
	if err != nil {
		return fmt.Errorf("parse participant id: %w", err)
	}
	defer s.lockCall(callID)()

	// An offer leg of a queued caller answering is the queue's to decide
	// (pbx-queues design D4): it is put to pbx-core, never bridged here.
	if handled, err := s.queueLegAnswered(ctx, participantID); handled {
		return err
	}

	call, ok := s.loadCall(callID)
	if !ok {
		return fmt.Errorf("participant answered for call %s: %w", callID, ErrCallNotFound)
	}

	// Ordered placement: the caller answering is what starts the
	// destination's leg. A placement that already timed out has nothing
	// left to do here; the timer terminates it.
	destination, ordered := s.orderedDestination(call, participantID)
	if ordered && destination == nil {
		return nil
	}

	connectEvents, err := call.ConnectParticipant(participantID, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("connect participant: %w", err)
	}

	bridgeID, err := s.ensureBridge(ctx, callID)
	if err != nil {
		return fmt.Errorf("ensure bridge: %w", err)
	}
	if err := s.mediaGateway.AddChannelToBridge(ctx, bridgeID, ports.ChannelRef(channelID)); err != nil {
		return fmt.Errorf("add channel to bridge: %w", err)
	}

	// Only now is the destination rung: the caller has answered.
	if destination != nil {
		if err := s.originateParticipant(ctx, call.TenantID, callID, destination, ""); err != nil {
			s.logger.Error("originate ordered destination failed; ending call",
				"error", err, "call_id", callID)
			if ferr := s.finalizeTermination(ctx, call, "destination unreachable"); ferr != nil {
				return fmt.Errorf("terminate call after destination failure: %w", ferr)
			}
			s.releaseLegs(ctx, callID, []ports.ChannelRef{ports.ChannelRef(channelID)})
			return fmt.Errorf("originate ordered destination: %w", err)
		}
	}

	if a, ok := s.arrivedOf(callID); ok && a.callerParticipant != participantID {
		s.clearNoAnswerFallback(callID)
		if !a.answered {
			if err := s.mediaGateway.AnswerChannel(ctx, a.callerRef); err != nil {
				return fmt.Errorf("answer arriving caller: %w", err)
			}
			callerEvents, err := call.ConnectParticipant(a.callerParticipant, time.Now().UTC())
			if err != nil {
				return fmt.Errorf("connect arriving caller: %w", err)
			}
			if err := s.mediaGateway.AddChannelToBridge(ctx, bridgeID, a.callerRef); err != nil {
				return fmt.Errorf("add arriving caller to bridge: %w", err)
			}
			connectEvents = append(connectEvents, callerEvents...)
			s.markArrivedAnswered(callID)
		}
	}

	return s.saveCall(ctx, call, connectEvents...)
}

// ParticipantLeft implements the shape acl.EventSink declares. A
// participant leaving before the call ever reached Active (e.g. an
// unanswered leg torn down after the alerting timeout) terminates the
// whole call directly, matching the domain model's "destination did not
// answer" path rather than DisconnectParticipant's mid-call path.
func (s *Service) ParticipantLeft(ctx context.Context, tenantID, callIDStr, participantIDStr string) error {
	return s.ParticipantLeftWithCause(ctx, tenantID, callIDStr, participantIDStr, "")
}

// ParticipantLeftWithCause is ParticipantLeft with the engine-free hang-up
// cause ("busy", "no_answer", "unreachable", or "") decoded from ARI
// ChannelDestroyed / ChannelHangupRequest (pbx-voicemail design D3).
func (s *Service) ParticipantLeftWithCause(ctx context.Context, _, callIDStr, participantIDStr, cause string) error {
	callID, err := shareddomain.ParseCallID(callIDStr)
	if err != nil {
		return fmt.Errorf("parse call id: %w", err)
	}
	participantID, err := shareddomain.ParseParticipantID(participantIDStr)
	if err != nil {
		return fmt.Errorf("parse participant id: %w", err)
	}
	defer s.lockCall(callID)()

	call, ok := s.loadCall(callID)
	if !ok {
		// The call already ended — the first leg to leave finalized it and
		// released this one — or predates a restart. Either way there is
		// nothing to act on, and it happens after every two-party call, so
		// it is not an error (phase-a-hardening D6).
		s.logger.Debug("participant left a call no longer in flight",
			"call_id", callID, "participant_id", participantID)
		return nil
	}

	// A queue participant first: an offer leg that never connected leaves
	// without touching the call, and a queued caller's offers and holding
	// bridge go before the ordinary path ends the call.
	if handled, err := s.queueParticipantLeft(ctx, call, participantID); handled {
		return err
	}

	if call.State != domain.CallActive && call.State != domain.CallDegraded {
		// If the unanswered destination leg ended (timeout, 486 busy, or 480)
		// while a no-answer fallback is armed, continue to the fallback
		// instead of tearing down the caller (pbx-voicemail design D3). If
		// the caller itself hung up, consumeNoAnswerFallback clears the
		// fallback and returns false so the call ends normally leaving nothing.
		if a, target, fallback := s.consumeNoAnswerFallback(callID, participantID); fallback {
			if events, derr := call.DisconnectParticipant(participantID, time.Now().UTC()); derr == nil {
				if serr := s.saveCall(ctx, call, events...); serr != nil {
					return serr
				}
			}
			return s.continueNoAnswer(ctx, call, a, target, continueCauseFromString(cause))
		}
		// A leg that never reached Active leaves nothing to bill and
		// no bridge worth keeping. For an arrived call, the other leg
		// is still ringing on the engine — the caller hanging up while
		// ringing must release the destination leg (and vice versa),
		// or a phone rings forever for a call that no longer exists.
		// Originated calls keep their existing behavior: both legs
		// are torn down by HangupCall, never here.
		s.releaseArrivedSetupLegs(ctx, call, participantID)
		return s.finalizeTermination(ctx, call, "call setup did not complete")
	}

	target := findParticipant(call, participantID)
	if target == nil {
		return fmt.Errorf("participant %s not found on call %s", participantID, callID)
	}

	now := time.Now().UTC()
	if target.State == domain.ParticipantConnected {
		if err := s.recordUsageForParticipant(ctx, call, target, now); err != nil {
			s.logger.Error("record usage on participant left", "error", err, "call_id", callID, "participant_id", participantID)
		}
	}

	disconnectEvents, err := call.DisconnectParticipant(participantID, now)
	if err != nil {
		return fmt.Errorf("disconnect participant: %w", err)
	}
	if err := s.saveCall(ctx, call, disconnectEvents...); err != nil {
		return err
	}

	if call.State == domain.CallTerminating {
		return s.endForRemaining(ctx, call, now)
	}
	return nil
}

// releaseArrivedSetupLegs releases, for an arrived call that never
// reached Active, every other leg still on the engine: the caller hanging
// up while ringing must release the destination leg (and vice versa), or
// a phone rings forever for a call that no longer exists. Originated
// calls are not arrived calls; HangupCall tears down both their legs.
func (s *Service) releaseArrivedSetupLegs(ctx context.Context, call *domain.Call, left shareddomain.ParticipantID) {
	a, ok := s.arrivedOf(call.ID)
	if !ok {
		return
	}
	for _, p := range call.Participants {
		if p.ID == left || p.State == domain.ParticipantDisconnected {
			continue
		}
		ref := participantChannel(p.ID)
		if a.callerParticipant == p.ID {
			ref = a.callerRef
		}
		if err := s.mediaGateway.DestroyChannel(ctx, ref); err != nil {
			s.logger.Debug("destroy other leg on arrived setup teardown",
				"error", err, "call_id", call.ID, "participant_id", p.ID)
		}
	}
}

// findParticipant returns the call's participant with id, or nil.
func findParticipant(call *domain.Call, id shareddomain.ParticipantID) *domain.CallParticipant {
	for _, p := range call.Participants {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// endForRemaining ends a call whose last departure left fewer than two
// connected: the call is over for everyone still on it. It records their
// usage up to now, marks them left, finalizes, then releases their legs on
// the engine — otherwise the other party sits on a dead bridge in silence,
// accruing usage.
func (s *Service) endForRemaining(ctx context.Context, call *domain.Call, now time.Time) error {
	var remaining []ports.ChannelRef
	var leftEvents []event.DomainEvent
	for _, p := range call.Participants {
		if p.State != domain.ParticipantConnected {
			continue
		}
		if err := s.recordUsageForParticipant(ctx, call, p, now); err != nil {
			s.logger.Error("record usage on call end", "error", err, "call_id", call.ID, "participant_id", p.ID)
		}
		remaining = append(remaining, s.legRef(call.ID, p.ID))
		evs, err := call.DisconnectParticipant(p.ID, now)
		if err != nil {
			return fmt.Errorf("disconnect remaining participant: %w", err)
		}
		leftEvents = append(leftEvents, evs...)
	}
	if len(leftEvents) > 0 {
		if err := s.saveCall(ctx, call, leftEvents...); err != nil {
			return err
		}
	}
	if err := s.finalizeTermination(ctx, call, "normal clearing"); err != nil {
		return err
	}
	s.releaseLegs(ctx, call.ID, remaining)
	return nil
}

// originateParticipant asks the MediaGateway to place one leg, registers
// its correlation (D-19) so the event loop can find its way back to
// tenantID/callID/participantID, and records a channel-history entry.
// bridgeID is intentionally empty here: no bridge exists yet at
// origination time — ensureBridge creates it on the first connect.
func (s *Service) originateParticipant(ctx context.Context, tenantID shareddomain.TenantID, callID shareddomain.CallID, p *domain.CallParticipant, callerID string) error {
	return s.originateParticipantWithTimeout(ctx, tenantID, callID, p, callerID, s.timeoutSeconds)
}

// originateParticipantWithTimeout is originateParticipant with an
// explicit engine alerting window, for the caller-first leg whose timer
// the platform must win.
func (s *Service) originateParticipantWithTimeout(ctx context.Context, tenantID shareddomain.TenantID, callID shareddomain.CallID, p *domain.CallParticipant, callerID string, timeoutSeconds int) error {
	req := ports.OriginateRequest{
		EndpointURI: p.EndpointURI,
		CallerID:    callerID,
		ChannelID:   string(participantChannel(p.ID)),
		Variables: map[string]string{
			"ATSA_TENANT_ID":      tenantID.String(),
			"ATSA_CALL_ID":        callID.String(),
			"ATSA_PARTICIPANT_ID": p.ID.String(),
		},
		TimeoutSeconds: timeoutSeconds,
	}
	channelRef, err := s.mediaGateway.Originate(ctx, req)
	if err != nil {
		return fmt.Errorf("originate: %w", err)
	}

	s.registrar.RegisterCorrelation(string(channelRef), tenantID.String(), callID.String(), p.ID.String())

	if err := s.callStore.AddChannelHistory(ctx, tenantID, p.ID, channelRef, "", "originated"); err != nil {
		return fmt.Errorf("add channel history: %w", err)
	}
	return nil
}

// bridgeSlot is one call's bridge creation in flight: done is closed once
// id and err are set.
type bridgeSlot struct {
	done chan struct{}
	id   ports.BridgeID
	err  error
}

// ensureBridge returns the call's bridge, creating it on first use. mu is
// held only to look up, reserve and publish: the engine round trip runs
// outside it, and a concurrent caller for the same call waits on that
// call's slot, never on mu. A call that ended before the bridge is
// published gets errBridgeAbandoned, and a bridge created meanwhile is
// destroyed, never left in the engine.
func (s *Service) ensureBridge(ctx context.Context, callID shareddomain.CallID) (ports.BridgeID, error) {
	key := callID.String()
	s.mu.Lock()
	if id, ok := s.bridges[key]; ok {
		s.mu.Unlock()
		return id, nil
	}
	if slot, ok := s.bridgeSlots[key]; ok {
		s.mu.Unlock()
		select {
		case <-slot.done:
			return slot.id, slot.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if !s.bridgeOpenLocked(key) {
		s.mu.Unlock()
		return "", errBridgeAbandoned
	}
	slot := &bridgeSlot{done: make(chan struct{})}
	s.bridgeSlots[key] = slot
	s.mu.Unlock()

	bridgeID, err := s.mediaGateway.CreateBridge(ctx, "mixing")

	s.mu.Lock()
	delete(s.bridgeSlots, key)
	open := s.bridgeOpenLocked(key)
	if err == nil && open {
		s.bridges[key] = bridgeID
	}
	s.mu.Unlock()
	if err == nil && !open {
		if derr := s.mediaGateway.DestroyBridge(ctx, bridgeID); derr != nil {
			s.logger.Error("destroy bridge of an ended call", "error", derr, "call_id", callID, "bridge_id", bridgeID)
		}
		bridgeID, err = "", errBridgeAbandoned
	}
	slot.id, slot.err = bridgeID, err
	close(slot.done)
	return bridgeID, err
}

// bridgeOpenLocked reports whether the call may still get a bridge: it
// is live and its termination has not begun. The caller holds mu.
func (s *Service) bridgeOpenLocked(key string) bool {
	if _, closed := s.bridgeClosed[key]; closed {
		return false
	}
	_, live := s.calls[key]
	return live
}

// finalizeTermination destroys the call's bridge (if one was ever
// created — a call screened out or never answered has none) and moves
// the domain Call to Terminated. A bridge-destroy failure is logged, not
// returned: the domain record reaching Terminated must not depend on
// infrastructure cleanup succeeding (INV-03's spirit applied to
// teardown, not just to active calls).
func (s *Service) finalizeTermination(ctx context.Context, call *domain.Call, reason string) error {
	s.mu.Lock()
	for channelID, session := range s.ivr {
		if session.callID == call.ID {
			if session.timer != nil {
				session.timer.Stop()
			}
			delete(s.ivr, channelID)
		}
	}
	for channelID, p := range s.ivrPlaying {
		if p.callID == call.ID {
			delete(s.ivrPlaying, channelID)
		}
	}
	vmSess, vmRelease := s.detachVoicemailLocked(call.ID)
	bridgeID, hasBridge := s.bridges[call.ID.String()]
	delete(s.bridges, call.ID.String())
	// A bridge still being created (InitiateCall holds no call lock while
	// it creates one) is destroyed by its creator once it exists.
	s.bridgeClosed[call.ID.String()] = struct{}{}
	s.mu.Unlock()

	if vmRelease != nil {
		vmRelease()
	}
	if vmSess != nil && !vmSess.ended {
		if _, err := vmSess.session.On(ctx, ports.MediaEvent{Kind: ports.MediaEventCallerLeft}); err != nil {
			s.logger.Warn("voicemail caller-left notification failed", "call_id", call.ID, "error", err)
		}
	}

	if hasBridge {
		if err := s.mediaGateway.DestroyBridge(ctx, bridgeID); err != nil {
			s.logger.Error("destroy bridge on termination", "error", err, "call_id", call.ID, "bridge_id", bridgeID)
		}
	}
	s.releaseQueue(ctx, call.ID)

	terminateEvents, err := call.Terminate(reason, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("terminate call: %w", err)
	}
	if err := s.saveCall(ctx, call, terminateEvents...); err != nil {
		return err
	}

	// Return the channel this call reserved at Screening.
	//
	// Issued here and nowhere else: finalizeTermination is the single
	// funnel every termination route reaches, and it is already guarded
	// by the CallTerminated check above, so a second termination signal
	// for an already-terminated call never arrives here.
	//
	// The correctness of the count does NOT depend on that guard
	// holding, which is the point of keying the reservation by call
	// (D-58). A release for a call holding nothing is a no-op, so a
	// screened-out call that never reserved frees nothing, and a future
	// termination path added by someone who has not read this comment
	// cannot double-decrement. Relying on the guard alone would fail in
	// the expensive direction: under-counting permits calls that should
	// be refused, which is licence leakage nothing surfaces.
	//
	// A failure here is logged rather than returned: the call has
	// already terminated, its events are persisted, and refusing to
	// finish teardown over a counter would turn a licensing hiccup into
	// a stuck call.
	if err := s.license.ReleaseCapacity(ctx, call.ID.String()); err != nil {
		s.logger.Error("release capacity on termination", "error", err, "call_id", call.ID)
	}

	s.removeCall(call.ID)
	return nil
}

// recordUsageForParticipant persists one batch of per-second usage ticks
// for p's just-ended connected interval [p.AnsweredAt, until). Batched
// at disconnect/termination time, not streamed every second during the
// call — a deliberate scope choice for this walking skeleton (see
// design.md); D-24's seam is satisfied because the ticks themselves are
// still continuous and non-duplicated (domain.GenerateUsageTicks), just
// persisted together rather than one write per elapsed second.
func (s *Service) recordUsageForParticipant(ctx context.Context, call *domain.Call, p *domain.CallParticipant, until time.Time) error {
	if p.AnsweredAt == nil {
		return nil
	}
	ticks := domain.GenerateUsageTicks(p, call.ID, call.TenantID, call.Direction, *p.AnsweredAt, until)
	if len(ticks) == 0 {
		return nil
	}
	return s.callStore.RecordUsageTicks(ctx, ticks)
}

// saveCall persists the call's current state and enqueues any events
// produced by the transition that led here to the transactional outbox,
// atomically (CallStore.SaveCall's contract) — there is no separate
// publish step here; the outbox worker (task 7.2) does that
// asynchronously, independent of this call ever returning.
func (s *Service) saveCall(ctx context.Context, call *domain.Call, events ...event.DomainEvent) error {
	if err := s.callStore.SaveCall(ctx, call, events); err != nil {
		return fmt.Errorf("save call: %w", err)
	}
	return nil
}

func (s *Service) storeCall(call *domain.Call) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls[call.ID.String()] = call
	s.publishLocked(call.ID.String()) // the caller holds the call's lock
}

func (s *Service) loadCall(id shareddomain.CallID) (*domain.Call, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.calls[id.String()]
	return c, ok
}

func (s *Service) removeCall(id shareddomain.CallID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.calls, id.String())
	delete(s.snapshots, id.String())
	delete(s.bridgeClosed, id.String())
	delete(s.arrived, id.String())
	if oc, ok := s.ordered[id.String()]; ok {
		if oc.timer != nil {
			oc.timer.Stop()
		}
		delete(s.ordered, id.String())
	}
}
