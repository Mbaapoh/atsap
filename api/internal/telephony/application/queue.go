package application

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/shared/event"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

// Queue media (pbx-queues design D4; LLD-01 §23.1). pbx-core owns entries
// and decisions; this file executes the media:
//
//   - Hold: the caller leaves the call's main bridge for the entry's
//     holding bridge atsa-q-<entry>, hears the join prompt on its own
//     channel, then bridge MOH (SPIKE-Q2: play on the channel, never the
//     holding bridge).
//   - Offer: each agent device is an AGENT participant of the call, rung
//     on a leg with the explicit id acdo-<offer>-<n> (SPIKE-Q3: a reused id
//     is refused, so a repeated offer never rings twice).
//   - The first leg to answer is put to pbx-core (QueueOutcome.Answered,
//     synchronous, under a 2 s deadline; anything but Connect is Reject).
//   - Connect: the caller moves from the holding bridge into the call's
//     main bridge with that agent (the main bridge is never replaced,
//     D-99); the holding bridge is destroyed and the siblings stop
//     "answered elsewhere" (cause 26 falls back to normal until
//     SPIKE-CC-4).
//   - Announce: MOH off, the prompts on the caller's channel, MOH on; one
//     playback at a time, later prompts queued behind it (task 4.2).
//   - Leave and Refuse: the caller leaves the holding bridge and continues
//     as the IVR session does for pbx-core's resolution, or is refused
//     busy (task 4.2, design D6).
//
// Concurrency. Queue state lives in maps under s.mu, held only briefly.
// queueMu serialises the queue operations themselves (pbx-core's
// dispatcher calls Offer, Cancel and Connect from its goroutines while the
// engine's events arrive on the event loop), so a call's participants are
// changed by one queue operation at a time. queueMu is never held while
// pbx-core is called: Answered runs outside it, and the other outcomes are
// delivered in order per entry by outcomeQueues, off the caller's path, so
// pbx-core may call back into QueueMedia from any outcome without deadlock.

// queueBridgePrefix names an entry's holding bridge.
const queueBridgePrefix = "atsa-q-"

// offerLegPrefix names an offer leg's channel: acdo-<offer>-<n>.
const offerLegPrefix = "acdo-"

// answeredElsewhere is why a sibling leg is stopped. The engine is asked
// for a normal clearing until SPIKE-CC-4 proves cause 26 (design D4 item 4).
const answeredElsewhere = "answered_elsewhere"

// queueEntryVariable is the caller channel's variable naming its entry.
const queueEntryVariable = "ATSA_QUEUE_ENTRY"

// queueUnavailableReason ends a call whose caller could not be held.
const queueUnavailableReason = "queue_unavailable"

// queueFullReason ends a call refused busy when Refuse names no reason.
const queueFullReason = "queue_full"

// queueLeftReason is why an offer leg stops when its caller leaves the queue.
const queueLeftReason = "queue_left"

// busyTone is the engine's busy tone, played on the caller's channel.
const busyTone = "tone:busy"

// queueBusyToneDuration is how long an answered caller refused busy hears
// the tone before the hang-up (design D6: 3 s).
const queueBusyToneDuration = 3 * time.Second

// maxEndedOffers bounds the memory of offers whose call ended, kept so a
// late Connect is told the call is gone rather than the offer unknown.
const maxEndedOffers = 1024

// queuedCall is one caller held in a queue entry.
type queuedCall struct {
	entry             ports.QueueEntryID
	tenantID          shareddomain.TenantID
	callID            shareddomain.CallID
	callerParticipant shareddomain.ParticipantID
	callerRef         ports.ChannelRef
	bridge            ports.BridgeID
	mohClass          string
	// Media on the caller's channel (LLD-01 §23.1 item 4): one playback at
	// a time (the join prompt, then announcements), the batches due
	// meanwhile in prompts, and the bridge's MOH between them (mohOn: asked
	// for and not stopped since). playPending is set while a play request
	// is out (a finish may overtake the reply and is buffered in
	// playFinished); playbackID is the one playing until it finishes or its
	// bound fires, and playGen tells a stale bound from the current one.
	playPending  bool
	playbackID   string
	playFinished []string
	playTimer    *time.Timer
	playGen      uint64
	prompts      [][]string
	mohOn        bool
	// connecting is set while Connect moves the caller to an agent, and
	// gone once the entry is dropped (the caller left, left the queue or
	// was refused). No media step acts on either.
	connecting bool
	gone       bool
	connected  bool
	// reported is set once pbx-core has been told how the entry ended
	// (CallerLeft or Ended), so it is told exactly once.
	reported bool
}

// queueOffer is one offer of an entry and its legs.
type queueOffer struct {
	id        ports.OfferID
	entry     ports.QueueEntryID
	callID    shareddomain.CallID
	legs      []*offerLeg
	cancelled bool
	// claimed is set while one answered leg is being put to pbx-core; a
	// second answer meanwhile is answered elsewhere.
	claimed bool
	winner  *offerLeg
}

// offerLeg is one rung device of an offer.
type offerLeg struct {
	offer       *queueOffer
	participant shareddomain.ParticipantID
	channel     ports.ChannelRef
	agent       shareddomain.PrincipalID
	answered    bool // the device answered (StasisStart)
	stopped     bool // telephony hung it up: cancelled, rejected or a sibling
	done        bool // the leg is gone
}

// SetQueueOutcome wires pbx-core's QueueOutcome. Without one, every answer
// is rejected and nothing is reported, which only matters if something
// queues a caller.
func (s *Service) SetQueueOutcome(o ports.QueueOutcome) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queueOutcome = o
}

func (s *Service) outcome() ports.QueueOutcome {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queueOutcome
}

// Outcome delivery retry: a failed Missed, Ended or CallerLeft is tried
// again after outcomeRetryFirst, doubling up to outcomeRetryMaxWait, until
// about outcomeRetryBudget has passed; then it is logged and dropped, and
// pbx-core's sweeper and recovery repair it (LLD-03 §3.3.1). A retried
// outcome may reach pbx-core twice, so its handling is idempotent.
const (
	outcomeRetryFirst   = 250 * time.Millisecond
	outcomeRetryMaxWait = 5 * time.Second
	outcomeRetryBudget  = 30 * time.Second
)

// notify delivers one outcome of entry to pbx-core, off the caller's path
// and in order with the entry's other outcomes; another entry's retries
// never hold it up.
// ctx's values are kept but not its cancellation: the event that caused
// the outcome is usually over before it is delivered.
func (s *Service) notify(ctx context.Context, entry ports.QueueEntryID, what string, f func(context.Context, ports.QueueOutcome) error) {
	o := s.outcome()
	if o == nil {
		return
	}
	nctx := context.WithoutCancel(ctx)
	s.outcomes.push(entry.String(), func() { s.deliverOutcome(nctx, entry, what, func(ctx context.Context) error { return f(ctx, o) }) })
}

// deliverOutcome runs one delivery with the bounded retry.
func (s *Service) deliverOutcome(ctx context.Context, entry ports.QueueEntryID, what string, deliver func(context.Context) error) {
	s.mu.Lock()
	wait, budget := s.outcomeRetryFirst, s.outcomeRetryBudget
	s.mu.Unlock()
	deadline := time.Now().Add(budget)
	for attempt := 1; ; attempt++ {
		err := deliver(ctx)
		if err == nil {
			return
		}
		if time.Now().Add(wait).After(deadline) {
			s.logger.Error("queue outcome not delivered; giving up",
				"outcome", what, "queue_entry", entry, "attempts", attempt, "error", err)
			return
		}
		s.logger.Warn("queue outcome delivery failed; retrying",
			"outcome", what, "queue_entry", entry, "attempt", attempt, "retry_in", wait, "error", err)
		time.Sleep(wait)
		wait = min(wait*2, outcomeRetryMaxWait)
	}
}

// outcomeQueues runs pushed functions one at a time per key, in push
// order, each key on its own goroutine that lives only while the key has
// work.
type outcomeQueues struct {
	mu      sync.Mutex
	pending map[string][]func() // a key is present while its goroutine runs
}

func (q *outcomeQueues) push(key string, f func()) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.pending == nil {
		q.pending = make(map[string][]func())
	}
	_, running := q.pending[key]
	q.pending[key] = append(q.pending[key], f)
	if !running {
		go q.drain(key)
	}
}

func (q *outcomeQueues) drain(key string) {
	for {
		q.mu.Lock()
		fs := q.pending[key]
		if len(fs) == 0 {
			delete(q.pending, key)
			q.mu.Unlock()
			return
		}
		f := fs[0]
		q.pending[key] = fs[1:]
		q.mu.Unlock()
		f()
	}
}

// --- Hold -------------------------------------------------------------------

// Hold puts the caller of call into the entry's holding bridge
// (QueueMedia). A call of another tenant reads as gone (INV-10).
func (s *Service) Hold(ctx context.Context, entry ports.QueueEntryID, callID shareddomain.CallID, hold ports.QueueHold) error {
	defer s.lockCall(callID)()
	return s.hold(ctx, entry, callID, &hold.TenantID, hold.JoinPrompt, hold.MOHClass)
}

// holdFromIVR runs Hold for a goto queue (design D4 item 1). A caller
// that cannot be held is not left in silence: the call ends with
// queue_unavailable and pbx-core is told the caller left the entry.
func (s *Service) holdFromIVR(ctx context.Context, session *ivrSession, join ports.IVRQueueJoin) error {
	err := s.hold(ctx, join.EntryID, session.callID, nil, join.JoinPrompt, join.MOHClass)
	if err == nil {
		return nil
	}
	s.logger.Error("queue caller could not be held; ending the call",
		"error", err, "call_id", session.callID, "queue_entry", join.EntryID)
	entry := join.EntryID
	s.notify(ctx, entry, "caller_left", func(ctx context.Context, o ports.QueueOutcome) error { return o.CallerLeft(ctx, entry) })
	return s.hangupIVR(ctx, session, queueUnavailableReason)
}

func (s *Service) hold(ctx context.Context, entry ports.QueueEntryID, callID shareddomain.CallID, tenant *shareddomain.TenantID, joinPrompt, mohClass string) error {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()

	call, ok := s.loadCall(callID)
	if !ok || (tenant != nil && call.TenantID != *tenant) {
		return fmt.Errorf("hold %s: %w", entry, ports.ErrCallGone)
	}
	a, ok := s.arrivedOf(callID)
	if !ok {
		return fmt.Errorf("hold %s: only an arriving caller can be queued: %w", entry, ports.ErrCallGone)
	}
	if s.queueEntryOf(callID) != nil {
		return fmt.Errorf("hold %s: %w", entry, ports.ErrAlreadyQueued)
	}

	inMain := a.answered
	if !a.answered {
		if err := s.answerQueueCaller(ctx, call, a); err != nil {
			return err
		}
	}

	bridge := ports.BridgeID(queueBridgePrefix + entry.String())
	if err := s.mediaGateway.CreateBridgeWithID(ctx, bridge, "holding"); err != nil {
		return fmt.Errorf("create holding bridge: %w: %w", ports.ErrEngineUnavailable, err)
	}
	if inMain {
		if main, ok := s.mainBridge(callID); ok {
			if err := s.mediaGateway.RemoveChannelFromBridge(ctx, main, a.callerRef); err != nil {
				s.logger.Warn("remove queue caller from the main bridge", "error", err, "call_id", callID)
			}
		}
	}
	if err := s.mediaGateway.AddChannelToBridge(ctx, bridge, a.callerRef); err != nil {
		if derr := s.mediaGateway.DestroyBridge(ctx, bridge); derr != nil {
			s.logger.Debug("destroy unused holding bridge", "error", derr, "bridge_id", bridge)
		}
		return fmt.Errorf("add caller to holding bridge: %w: %w", ports.ErrEngineUnavailable, err)
	}
	// The caller's channel names its entry, so it describes itself after a
	// restart (LLD-01 §23.1). Only correlation is lost without it.
	if err := s.mediaGateway.SetChannelVariable(ctx, a.callerRef, queueEntryVariable, entry.String()); err != nil {
		s.logger.Warn("tag queue caller channel with its entry", "error", err, "call_id", callID, "queue_entry", entry)
	}

	q := &queuedCall{
		entry: entry, tenantID: call.TenantID, callID: callID,
		callerParticipant: a.callerParticipant, callerRef: a.callerRef,
		bridge: bridge, mohClass: mohClass, playPending: joinPrompt != "",
	}
	s.mu.Lock()
	s.queued[entry.String()] = q
	s.queueByCall[callID.String()] = entry.String()
	step := queueMediaStep{media: []string{joinPrompt}}
	if joinPrompt == "" {
		step = s.nextQueueMediaLocked(q)
	}
	s.mu.Unlock()

	// The join prompt plays on the caller's channel; MOH starts when it
	// finishes, fails, or reaches the prompt bound with its finish lost.
	s.runQueueMedia(ctx, q, step)
	return nil
}

// answerQueueCaller answers a caller that reaches a queue before any flow
// answered it. It is not put into the main bridge: it goes straight to the
// holding bridge.
func (s *Service) answerQueueCaller(ctx context.Context, call *domain.Call, a arrivedCall) error {
	if err := s.mediaGateway.AnswerChannel(ctx, a.callerRef); err != nil {
		return fmt.Errorf("answer queue caller: %w: %w", ports.ErrEngineUnavailable, err)
	}
	events, err := call.ConnectParticipant(a.callerParticipant, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("connect queue caller: %w", err)
	}
	if err := s.saveCall(ctx, call, events...); err != nil {
		return err
	}
	s.markArrivedAnswered(call.ID)
	return nil
}

// --- media on the waiting caller's channel ---------------------------------------

// queueMediaStep is what plays next to a waiting caller: a batch of prompts
// on its channel, or the holding bridge's music. The zero value is nothing.
type queueMediaStep struct {
	media []string
	moh   bool
}

// nextQueueMediaLocked decides what follows a playback that ended (or the
// start of the wait): the next queued batch, marked pending, or the music
// when it is not on. A caller moving to an agent or gone gets nothing. The
// caller holds s.mu.
func (s *Service) nextQueueMediaLocked(q *queuedCall) queueMediaStep {
	switch {
	case q.gone || q.connecting || q.connected:
		return queueMediaStep{}
	case len(q.prompts) > 0:
		media := q.prompts[0]
		q.prompts = q.prompts[1:]
		q.playPending = true
		return queueMediaStep{media: media}
	case q.mohOn:
		return queueMediaStep{}
	}
	q.mohOn = true
	return queueMediaStep{moh: true}
}

// runQueueMedia runs step and what follows it at once, until the caller
// waits on a playback or the music. A music failure leaves the caller held
// without music, logged (LLD-01 §23.1 item 9): it never ends the call.
func (s *Service) runQueueMedia(ctx context.Context, q *queuedCall, step queueMediaStep) {
	for {
		switch {
		case step.moh:
			if err := s.mediaGateway.StartBridgeMOH(ctx, q.bridge, q.mohClass); err != nil {
				s.logger.Error("queue music on hold failed; the caller waits without music",
					"error", err, "call_id", q.callID, "bridge_id", q.bridge)
			}
			return
		case step.media == nil:
			return
		}
		step = s.playQueueMedia(ctx, q, step.media)
	}
}

// playQueueMedia plays one batch on the caller's channel (SPIKE-Q2: never
// on the holding bridge); whoever chose it set q.playPending under s.mu.
// It returns what follows at once: the next step when the play failed (the
// queued batches are dropped and the music comes back) or its finish
// overtook the reply; nothing while it plays. A playback that starts as the
// caller moves on (Connect or Leave saw it pending, not playing) is stopped
// here.
func (s *Service) playQueueMedia(ctx context.Context, q *queuedCall, media []string) queueMediaStep {
	id, err := s.mediaGateway.StartPlayback(ctx, q.callerRef, media...)
	s.mu.Lock()
	q.playPending = false
	finished := err == nil && slices.Contains(q.playFinished, id)
	q.playFinished = nil
	switch {
	case err != nil:
		q.prompts = nil
		step := s.nextQueueMediaLocked(q)
		s.mu.Unlock()
		s.logger.Warn("queue prompt failed; back to the music", "error", err, "call_id", q.callID)
		return step
	case q.gone || q.connecting || q.connected:
		s.mu.Unlock()
		_ = s.mediaGateway.StopPlayback(ctx, q.callerRef, id)
		return queueMediaStep{}
	case finished:
		step := s.nextQueueMediaLocked(q)
		s.mu.Unlock()
		return step
	}
	q.playbackID = id
	q.playGen++
	gen := q.playGen
	bgCtx := context.WithoutCancel(ctx)
	q.playTimer = time.AfterFunc(s.ivrPromptBound, func() { s.queuePlaybackBound(bgCtx, q, gen) })
	s.mu.Unlock()
	return queueMediaStep{}
}

// queuePlaybackFinished reports whether a playback finish belongs to a
// waiting caller, and plays what follows when it was the one playing.
func (s *Service) queuePlaybackFinished(ctx context.Context, channelID, playbackID string) bool {
	s.mu.Lock()
	var q *queuedCall
	for _, c := range s.queued {
		if string(c.callerRef) == channelID {
			q = c
			break
		}
	}
	switch {
	case q == nil || playbackID == "":
		s.mu.Unlock()
		return false
	case q.playPending:
		q.playFinished = append(q.playFinished, playbackID)
		s.mu.Unlock()
		return true
	case q.playbackID != playbackID:
		s.mu.Unlock()
		return false
	}
	q.playbackID = ""
	stopQueuePlayTimerLocked(q)
	step := s.nextQueueMediaLocked(q)
	s.mu.Unlock()
	s.runQueueMedia(ctx, q, step)
	return true
}

// queuePlaybackBound treats a playback whose finish was lost as finished
// at the prompt bound: it is stopped and what follows plays.
func (s *Service) queuePlaybackBound(ctx context.Context, q *queuedCall, gen uint64) {
	s.mu.Lock()
	if q.playGen != gen || q.playbackID == "" {
		s.mu.Unlock()
		return
	}
	id := q.playbackID
	q.playbackID, q.playTimer = "", nil
	step := s.nextQueueMediaLocked(q)
	s.mu.Unlock()
	s.logger.Warn("queue prompt reported no finish within the bound; treating it as finished",
		"call_id", q.callID, "playback_id", id)
	_ = s.mediaGateway.StopPlayback(ctx, q.callerRef, id)
	s.runQueueMedia(ctx, q, step)
}

// stopQueuePlayTimerLocked stops the bound of the playing prompt. The
// caller holds s.mu.
func stopQueuePlayTimerLocked(q *queuedCall) {
	if q.playTimer != nil {
		q.playTimer.Stop()
		q.playTimer = nil
	}
}

// Announce stops the entry's music, plays the prompts on the caller's
// channel and restarts the music (QueueMedia; design D4 item 5, SPIKE-Q2).
// Prompts due while another plays follow it. A failed playback restarts
// the music and returns nil (LLD-01 §23.1 item 9).
func (s *Service) Announce(ctx context.Context, entry ports.QueueEntryID, prompts []string) error {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()

	s.mu.Lock()
	q, ok := s.queued[entry.String()]
	switch {
	case !ok:
		s.mu.Unlock()
		return fmt.Errorf("announce %s: %w", entry, ports.ErrCallGone)
	case q.connected || q.connecting:
		s.mu.Unlock()
		return fmt.Errorf("announce %s: %w", entry, ports.ErrNotQueued)
	case len(prompts) == 0:
		s.mu.Unlock()
		return nil
	case q.playPending || q.playbackID != "":
		q.prompts = append(q.prompts, slices.Clone(prompts))
		s.mu.Unlock()
		return nil
	}
	q.playPending = true
	stopMOH := q.mohOn
	q.mohOn = false
	s.mu.Unlock()

	if stopMOH {
		if err := s.mediaGateway.StopBridgeMOH(ctx, q.bridge); err != nil {
			s.logger.Debug("stop queue music for an announcement", "error", err, "bridge_id", q.bridge)
		}
	}
	s.runQueueMedia(ctx, q, queueMediaStep{media: slices.Clone(prompts)})
	return nil
}

// --- Offer, Cancel ----------------------------------------------------------

// Offer rings every device of every agent (QueueMedia). Idempotent by
// OfferID; a device whose leg already exists (ErrOfferExists) counts as
// rung. Every device failing is an engine failure pbx-core retries.
func (s *Service) Offer(ctx context.Context, o ports.QueueOffer) error {
	defer s.lockCall(o.CallID)()
	s.queueMu.Lock()
	defer s.queueMu.Unlock()

	s.mu.Lock()
	_, known := s.offers[o.OfferID.String()]
	q := s.queued[o.Entry.String()]
	s.mu.Unlock()
	if known {
		return nil
	}
	call, ok := s.loadCall(o.CallID)
	if !ok || q == nil || q.callID != o.CallID || call.TenantID != o.TenantID || q.connected {
		return fmt.Errorf("offer %s: %w", o.OfferID, ports.ErrCallGone)
	}

	offer := &queueOffer{id: o.OfferID, entry: o.Entry, callID: o.CallID}
	now := time.Now().UTC()
	for _, agent := range o.Agents {
		for _, uri := range agent.DeviceURIs {
			principal, extension := agent.PrincipalID, agent.ExtensionID
			p := &domain.CallParticipant{
				ID: shareddomain.NewParticipantID(), CallID: o.CallID, TenantID: o.TenantID,
				Role: domain.RoleAgent, EndpointURI: uri, JoinedAt: now,
				ExtensionID: &extension, PrincipalID: &principal,
			}
			if err := call.AddParticipant(p); err != nil {
				return fmt.Errorf("add offer leg participant: %w", err)
			}
			offer.legs = append(offer.legs, &offerLeg{
				offer: offer, participant: p.ID, agent: principal,
				channel: ports.ChannelRef(fmt.Sprintf("%s%s-%d", offerLegPrefix, o.OfferID, len(offer.legs))),
			})
		}
	}
	// The legs are persisted before origination: their channel history
	// rows reference them.
	if err := s.saveCall(ctx, call); err != nil {
		return err
	}
	s.mu.Lock()
	s.offers[o.OfferID.String()] = offer
	for _, leg := range offer.legs {
		s.offerLegs[leg.participant.String()] = leg
	}
	s.mu.Unlock()

	placed, events := s.originateOfferLegs(ctx, call, q, o, offer)
	if len(events) > 0 {
		if err := s.saveCall(ctx, call, events...); err != nil {
			s.logger.Error("save failed offer legs", "error", err, "call_id", call.ID)
		}
	}
	if placed == 0 && len(offer.legs) > 0 {
		s.mu.Lock()
		delete(s.offers, o.OfferID.String())
		s.mu.Unlock()
		return fmt.Errorf("offer %s: no device could be rung: %w", o.OfferID, ports.ErrEngineUnavailable)
	}
	for _, agent := range unreachableAgents(offer) {
		offerID, agent := o.OfferID, agent
		s.notify(ctx, o.Entry, "missed", func(ctx context.Context, out ports.QueueOutcome) error {
			return out.Missed(ctx, offerID, agent, ports.QueueMissedUnreachable)
		})
	}
	return nil
}

// originateOfferLegs rings each leg and returns how many are out and the
// events of the legs that could not be placed.
func (s *Service) originateOfferLegs(ctx context.Context, call *domain.Call, q *queuedCall, o ports.QueueOffer, offer *queueOffer) (int, []event.DomainEvent) {
	placed := 0
	var events []event.DomainEvent
	for _, leg := range offer.legs {
		p := findParticipant(call, leg.participant)
		req := ports.OriginateRequest{
			EndpointURI: p.EndpointURI,
			CallerID:    o.CallerID,
			ChannelID:   string(leg.channel),
			Variables: map[string]string{
				"ATSA_TENANT_ID":      o.TenantID.String(),
				"ATSA_CALL_ID":        o.CallID.String(),
				"ATSA_PARTICIPANT_ID": leg.participant.String(),
				queueEntryVariable:    q.entry.String(),
				"ATSA_QUEUE_OFFER":    o.OfferID.String(),
			},
			TimeoutSeconds: o.RingSeconds,
		}
		ref, err := s.mediaGateway.OriginateWithID(ctx, req)
		switch {
		case errors.Is(err, ports.ErrOfferExists):
			s.logger.Info("offer leg already exists; treating it as rung", "channel", leg.channel, "call_id", o.CallID)
			ref = leg.channel
		case err != nil:
			s.logger.Warn("offer leg could not be rung", "error", err, "channel", leg.channel, "call_id", o.CallID)
			s.mu.Lock()
			leg.done = true
			s.mu.Unlock()
			if evs, derr := call.DisconnectParticipant(leg.participant, time.Now().UTC()); derr == nil {
				events = append(events, evs...)
			}
			continue
		}
		placed++
		s.registrar.RegisterCorrelation(string(ref), o.TenantID.String(), o.CallID.String(), leg.participant.String())
		if err := s.callStore.AddChannelHistory(ctx, o.TenantID, leg.participant, ref, "", "originated"); err != nil {
			s.logger.Error("add channel history for offer leg", "error", err, "call_id", o.CallID)
		}
	}
	return placed, events
}

// unreachableAgents are the agents none of whose devices could be rung.
func unreachableAgents(offer *queueOffer) []shareddomain.PrincipalID {
	var out []shareddomain.PrincipalID
	for _, leg := range offer.legs {
		if slices.Contains(out, leg.agent) {
			continue
		}
		all := true
		for _, other := range offer.legs {
			if other.agent == leg.agent && !other.done {
				all = false
			}
		}
		if all {
			out = append(out, leg.agent)
		}
	}
	return out
}

// Cancel stops every leg of the offer that has not connected
// (QueueMedia). Idempotent; an unknown offer is a no-op. A cancelled leg
// is never reported missed.
func (s *Service) Cancel(ctx context.Context, offerID ports.OfferID, reason string) error {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()

	s.mu.Lock()
	offer, ok := s.offers[offerID.String()]
	if !ok || offer.cancelled {
		s.mu.Unlock()
		return nil
	}
	offer.cancelled = true
	stop := stopLegs(offer, nil)
	s.mu.Unlock()

	s.hangupLegs(ctx, stop, reason)
	return nil
}

// stopLegs marks every live leg of offer except keep stopped and returns
// their channels. The caller holds s.mu.
func stopLegs(offer *queueOffer, keep *offerLeg) []ports.ChannelRef {
	var out []ports.ChannelRef
	for _, leg := range offer.legs {
		if leg == keep || leg == offer.winner || leg.done || leg.stopped {
			continue
		}
		leg.stopped = true
		out = append(out, leg.channel)
	}
	return out
}

func (s *Service) hangupLegs(ctx context.Context, refs []ports.ChannelRef, reason string) {
	for _, ref := range refs {
		if err := s.mediaGateway.DestroyChannel(ctx, ref); err != nil {
			s.logger.Debug("stop offer leg", "error", err, "channel", ref, "reason", reason)
		}
	}
}

// --- an agent answers, Connect ---------------------------------------------

// queueLegAnswered handles an offer leg answering. It reports false for a
// participant that is not an offer leg. The first leg to answer is put to
// pbx-core under the deadline; Connect moves the caller to the agent, and
// anything else hangs the leg up while the caller keeps waiting.
func (s *Service) queueLegAnswered(ctx context.Context, participantID shareddomain.ParticipantID) (bool, error) {
	s.queueMu.Lock()
	s.mu.Lock()
	leg, ok := s.offerLegs[participantID.String()]
	if !ok {
		s.mu.Unlock()
		s.queueMu.Unlock()
		return false, nil
	}
	offer := leg.offer
	q := s.queued[offer.entry.String()]
	if leg.done || leg.stopped || offer.cancelled || offer.winner != nil || offer.claimed || q == nil || q.connected {
		leg.stopped = true
		s.mu.Unlock()
		s.queueMu.Unlock()
		s.hangupLegs(ctx, []ports.ChannelRef{leg.channel}, answeredElsewhere)
		return true, nil
	}
	leg.answered, offer.claimed = true, true
	s.mu.Unlock()
	s.queueMu.Unlock()

	verdict := s.askAnswered(ctx, offer.id, leg.agent)

	s.mu.Lock()
	offer.claimed = false
	s.mu.Unlock()
	if verdict != ports.ConnectVerdictConnect {
		s.mu.Lock()
		leg.stopped = true
		s.mu.Unlock()
		s.hangupLegs(ctx, []ports.ChannelRef{leg.channel}, "rejected")
		return true, nil
	}
	if err := s.connectLeg(ctx, leg); err != nil {
		s.logger.Warn("queue connect failed after the agent answered", "error", err, "call_id", offer.callID)
	}
	return true, nil
}

// askAnswered puts an answer to pbx-core and waits at most the deadline.
// A timeout, an error or no outcome port is Reject (design D4).
func (s *Service) askAnswered(ctx context.Context, offer ports.OfferID, agent shareddomain.PrincipalID) ports.ConnectVerdict {
	o := s.outcome()
	if o == nil {
		return ports.ConnectVerdictReject
	}
	s.mu.Lock()
	deadline := s.queueAnsweredDeadline
	s.mu.Unlock()
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deadline)
	defer cancel()

	type answer struct {
		verdict ports.ConnectVerdict
		err     error
	}
	done := make(chan answer, 1)
	go func() {
		v, err := o.Answered(actx, offer, agent)
		done <- answer{v, err}
	}()
	select {
	case a := <-done:
		if a.err != nil {
			s.logger.Warn("queue answer refused: pbx-core failed", "error", a.err, "offer", offer)
			return ports.ConnectVerdictReject
		}
		return a.verdict
	case <-actx.Done():
		s.logger.Warn("queue answer refused: pbx-core missed the deadline", "offer", offer, "deadline", deadline)
		return ports.ConnectVerdictReject
	}
}

// Connect moves the caller and agent into the call's main bridge
// (QueueMedia). Telephony runs it itself on a Connect verdict, so a call
// for the agent already connected is a no-op.
func (s *Service) Connect(ctx context.Context, offerID ports.OfferID, agent shareddomain.PrincipalID) error {
	s.mu.Lock()
	known, ok := s.offers[offerID.String()]
	s.mu.Unlock()
	if ok {
		defer s.lockCall(known.callID)()
	}
	s.mu.Lock()
	offer, ok := s.offers[offerID.String()]
	_, ended := s.endedOffers[offerID.String()]
	var leg *offerLeg
	if ok {
		if offer.winner != nil && offer.winner.agent == agent {
			s.mu.Unlock()
			return nil
		}
		for _, l := range offer.legs {
			if l.agent == agent && l.answered && !l.done && !l.stopped {
				leg = l
				break
			}
		}
	}
	s.mu.Unlock()
	switch {
	case ended:
		return fmt.Errorf("connect %s: %w", offerID, ports.ErrCallGone)
	case leg == nil:
		return fmt.Errorf("connect %s: %w", offerID, ports.ErrOfferGone)
	}
	return s.connectLeg(ctx, leg)
}

// connectLeg bridges the caller with leg's agent. A caller who left is
// ErrCallGone and an offer that was cancelled or went to another agent is
// ErrOfferGone; in both the agent's leg is hung up.
//
// The engine steps run first and the call records the agent connected only
// once they all succeed. A step that fails is undone by connectFailed: the
// caller goes back to the holding bridge and its music, the agent's legs
// are hung up and pbx-core hears a connect_failed miss, so dispatch goes on.
// Connected, the entry's other offers stop: the caller is no longer theirs.
func (s *Service) connectLeg(ctx context.Context, leg *offerLeg) error {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()

	offer := leg.offer
	s.mu.Lock()
	q := s.queued[offer.entry.String()]
	var refusal error
	switch {
	case offer.winner == leg:
		s.mu.Unlock()
		return nil
	case q == nil || q.connected:
		refusal = ports.ErrCallGone
	case offer.cancelled || offer.winner != nil || leg.done || leg.stopped:
		refusal = ports.ErrOfferGone
	}
	if refusal != nil {
		leg.stopped = true
		s.mu.Unlock()
		s.hangupLegs(ctx, []ports.ChannelRef{leg.channel}, answeredElsewhere)
		return fmt.Errorf("connect %s: %w", offer.id, refusal)
	}
	s.mu.Unlock()

	call, ok := s.loadCall(offer.callID)
	if !ok || call.State == domain.CallTerminated || findParticipant(call, leg.participant) == nil {
		s.hangupLegs(ctx, []ports.ChannelRef{leg.channel}, answeredElsewhere)
		return fmt.Errorf("connect %s: %w", offer.id, ports.ErrCallGone)
	}

	main, err := s.ensureBridge(ctx, call.ID)
	if err != nil {
		return s.connectFailed(ctx, q, leg, undoNothing, "",
			fmt.Errorf("connect: main bridge: %w: %w", ports.ErrEngineUnavailable, err))
	}
	// From here the caller's media is the connect's: the playing prompt
	// stops, queued ones are dropped, and a play request still out is
	// stopped by playQueueMedia when it returns (LLD-01 §23.1 item 4).
	s.mu.Lock()
	q.connecting = true
	playback := q.playbackID
	q.playbackID, q.prompts = "", nil
	stopQueuePlayTimerLocked(q)
	s.mu.Unlock()
	if playback != "" {
		_ = s.mediaGateway.StopPlayback(ctx, q.callerRef, playback)
	}
	if err := s.mediaGateway.StopBridgeMOH(ctx, q.bridge); err != nil {
		s.logger.Debug("stop queue music", "error", err, "bridge_id", q.bridge)
	}
	if err := s.mediaGateway.RemoveChannelFromBridge(ctx, q.bridge, q.callerRef); err != nil {
		s.logger.Warn("remove caller from the holding bridge", "error", err, "call_id", call.ID)
	}
	if err := s.mediaGateway.AddChannelToBridge(ctx, main, q.callerRef); err != nil {
		return s.connectFailed(ctx, q, leg, undoBackToHolding, main,
			fmt.Errorf("connect: add caller to main bridge: %w: %w", ports.ErrEngineUnavailable, err))
	}
	if err := s.mediaGateway.AddChannelToBridge(ctx, main, leg.channel); err != nil {
		return s.connectFailed(ctx, q, leg, undoOutOfMain, main,
			fmt.Errorf("connect: add agent to main bridge: %w: %w", ports.ErrEngineUnavailable, err))
	}
	if err := s.mediaGateway.DestroyBridge(ctx, q.bridge); err != nil {
		s.logger.Debug("destroy holding bridge", "error", err, "bridge_id", q.bridge)
	}

	// The participant was checked above, so this records the agent connected.
	events, err := call.ConnectParticipant(leg.participant, time.Now().UTC())
	if err != nil {
		s.logger.Error("record the queue agent connected", "error", err, "call_id", call.ID)
	}

	s.mu.Lock()
	offer.winner, q.connected, q.connecting = leg, true, false
	stop := stopLegs(offer, leg)
	for _, other := range s.offers {
		if other == offer || other.entry != offer.entry || other.cancelled {
			continue
		}
		other.cancelled = true
		stop = append(stop, stopLegs(other, nil)...)
	}
	s.mu.Unlock()
	s.hangupLegs(ctx, stop, answeredElsewhere)

	return s.saveCall(ctx, call, events...)
}

// connectUndo is how far a failed connect got, so connectFailed knows what
// to put back.
type connectUndo int

const (
	undoNothing       connectUndo = iota // the caller never left the holding bridge
	undoBackToHolding                    // the caller left the holding bridge, its music stopped
	undoOutOfMain                        // the caller is in the main bridge without the agent
)

// connectFailed undoes a connect that failed at undo and returns cause.
// The caller is put back into the holding bridge with its music (failures
// here are logged: the caller is never hung up for them), every leg of the
// agent in the offer is hung up, and pbx-core is told the agent missed the
// call with connect_failed, so the dispatcher offers the caller again.
func (s *Service) connectFailed(ctx context.Context, q *queuedCall, leg *offerLeg, undo connectUndo, main ports.BridgeID, cause error) error {
	offer := leg.offer
	s.logger.Error("queue connect failed; the caller goes back on hold",
		"error", cause, "call_id", offer.callID, "queue_entry", offer.entry, "offer", offer.id)
	if undo == undoOutOfMain {
		if err := s.mediaGateway.RemoveChannelFromBridge(ctx, main, q.callerRef); err != nil {
			s.logger.Warn("take caller back out of the main bridge", "error", err, "call_id", offer.callID)
		}
	}
	if undo != undoNothing {
		if err := s.mediaGateway.AddChannelToBridge(ctx, q.bridge, q.callerRef); err != nil {
			s.logger.Error("put caller back into the holding bridge", "error", err, "call_id", offer.callID, "bridge_id", q.bridge)
		}
		s.mu.Lock()
		q.connecting, q.mohOn = false, true
		s.mu.Unlock()
		if err := s.mediaGateway.StartBridgeMOH(ctx, q.bridge, q.mohClass); err != nil {
			s.logger.Error("restart queue music after a failed connect", "error", err, "call_id", offer.callID, "bridge_id", q.bridge)
		}
	}

	s.mu.Lock()
	var stop []ports.ChannelRef
	for _, l := range offer.legs {
		if l.agent != leg.agent || l.done || l.stopped {
			continue
		}
		l.stopped = true
		stop = append(stop, l.channel)
	}
	s.mu.Unlock()
	s.hangupLegs(ctx, stop, ports.QueueMissedConnectFailed)

	offerID, agent := offer.id, leg.agent
	s.notify(ctx, offer.entry, "missed", func(ctx context.Context, o ports.QueueOutcome) error {
		return o.Missed(ctx, offerID, agent, ports.QueueMissedConnectFailed)
	})
	return cause
}

// --- Leave, Refuse -------------------------------------------------------------

// Leave takes the waiting caller out of the queue and continues it as the
// IVR session does for next (QueueMedia; design D4 item 2): ring a
// destination, enter a flow (pinned), join another queue, or end the call
// with the refusal. The caller first goes back into the call's main
// bridge, where an answered IVR caller is. An empty resolution is refused
// before anything moves, so the caller is never left with nowhere to go.
func (s *Service) Leave(ctx context.Context, entry ports.QueueEntryID, next ports.IVRResolution) error {
	if ivrResolutionEmpty(next) {
		return fmt.Errorf("leave %s: %w", entry, errEmptyIVRResolution)
	}
	// The call lock is held across the resolution too: what follows adds
	// a destination participant, which ParticipantLeft must not read
	// meanwhile (the race found by the task 5.3 gate).
	if callID, ok := s.entryCall(entry); ok {
		defer s.lockCall(callID)()
	}
	s.queueMu.Lock()
	q, _, err := s.leaveQueue(ctx, entry)
	if err == nil && next.Refused == "" {
		s.rejoinMainBridge(ctx, q)
	}
	s.queueMu.Unlock()
	if err != nil {
		return fmt.Errorf("leave: %w", err)
	}
	session := &ivrSession{
		tenantID: q.tenantID, callID: q.callID,
		callerParticipant: q.callerParticipant, callerRef: q.callerRef,
	}
	return s.followIVRResolution(ctx, session, next)
}

// Refuse ends the waiting caller's call busy (QueueMedia; design D6): it
// leaves the queue, hears the busy tone (Hold answered it) and is hung up
// with reason.
func (s *Service) Refuse(ctx context.Context, entry ports.QueueEntryID, reason string) error {
	if reason == "" {
		reason = queueFullReason
	}
	if callID, ok := s.entryCall(entry); ok {
		defer s.lockCall(callID)()
	}
	s.queueMu.Lock()
	q, call, err := s.leaveQueue(ctx, entry)
	s.queueMu.Unlock()
	if err != nil {
		return fmt.Errorf("refuse: %w", err)
	}
	return s.busyThenHangup(ctx, call, q.callerRef, reason)
}

// entryCall is the call of a queued entry, if it is still queued. The
// entry is checked again under the call lock.
func (s *Service) entryCall(entry ports.QueueEntryID) (shareddomain.CallID, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q, ok := s.queued[entry.String()]
	if !ok {
		return shareddomain.CallID{}, false
	}
	return q.callID, true
}

// leaveQueue takes the waiting caller of entry out of the queue: the
// entry is dropped, its offers are cancelled (no leg is reported missed),
// the playing prompt and the music stop, the caller leaves the holding
// bridge and it is destroyed. pbx-core decided this, so it is not told the
// caller left. The caller holds queueMu.
func (s *Service) leaveQueue(ctx context.Context, entry ports.QueueEntryID) (*queuedCall, *domain.Call, error) {
	s.mu.Lock()
	q, ok := s.queued[entry.String()]
	if !ok {
		s.mu.Unlock()
		return nil, nil, fmt.Errorf("entry %s: %w", entry, ports.ErrCallGone)
	}
	if q.connected {
		s.mu.Unlock()
		return nil, nil, fmt.Errorf("entry %s: %w", entry, ports.ErrNotQueued)
	}
	call, live := s.calls[q.callID.String()]
	if !live || call.State == domain.CallTerminated {
		s.mu.Unlock()
		return nil, nil, fmt.Errorf("entry %s: %w", entry, ports.ErrCallGone)
	}
	playback := q.playbackID
	q.playbackID, q.prompts, q.reported = "", nil, true
	var stop []ports.ChannelRef
	var legs []shareddomain.ParticipantID
	for _, offer := range s.offers {
		if offer.entry != q.entry || offer.cancelled {
			continue
		}
		offer.cancelled = true
		for _, leg := range offer.legs {
			if !leg.done {
				legs = append(legs, leg.participant)
			}
		}
		stop = append(stop, stopLegs(offer, nil)...)
	}
	s.dropQueueEntryLocked(q)
	s.mu.Unlock()

	if playback != "" {
		_ = s.mediaGateway.StopPlayback(ctx, q.callerRef, playback)
	}
	if err := s.mediaGateway.StopBridgeMOH(ctx, q.bridge); err != nil {
		s.logger.Debug("stop queue music on leaving", "error", err, "bridge_id", q.bridge)
	}
	if err := s.mediaGateway.RemoveChannelFromBridge(ctx, q.bridge, q.callerRef); err != nil {
		s.logger.Warn("remove caller from the holding bridge on leaving", "error", err, "call_id", q.callID)
	}
	if err := s.mediaGateway.DestroyBridge(ctx, q.bridge); err != nil {
		s.logger.Debug("destroy holding bridge on leaving", "error", err, "bridge_id", q.bridge)
	}
	s.hangupLegs(ctx, stop, queueLeftReason)
	// The caller's channel no longer names an entry (LLD-01 §23.1).
	if err := s.mediaGateway.SetChannelVariable(ctx, q.callerRef, queueEntryVariable, ""); err != nil {
		s.logger.Debug("clear the caller channel's queue entry", "error", err, "call_id", q.callID)
	}

	var events []event.DomainEvent
	now := time.Now().UTC()
	for _, id := range legs {
		if evs, err := call.DisconnectParticipant(id, now); err == nil {
			events = append(events, evs...)
		}
	}
	if len(events) > 0 {
		if err := s.saveCall(ctx, call, events...); err != nil {
			s.logger.Error("save cancelled offer legs on leaving", "error", err, "call_id", q.callID)
		}
	}
	return q, call, nil
}

// rejoinMainBridge puts a caller that left the queue back into the call's
// main bridge. A failure is logged: what follows still runs, as after a
// failed bridge join on the IVR path.
func (s *Service) rejoinMainBridge(ctx context.Context, q *queuedCall) {
	main, err := s.ensureBridge(ctx, q.callID)
	if err == nil {
		err = s.mediaGateway.AddChannelToBridge(ctx, main, q.callerRef)
	}
	if err != nil {
		s.logger.Error("put the caller back into the main bridge after the queue", "error", err, "call_id", q.callID)
	}
}

// busyThenHangup ends an answered caller's call busy (design D6): the call
// terminates with reason, the busy tone plays on the caller's channel, and
// the channel is hung up when the tone ends, or at once when it cannot
// play. The call terminates first, so its main bridge is gone before the
// tone starts and nothing is left to leak while it plays.
func (s *Service) busyThenHangup(ctx context.Context, call *domain.Call, callerRef ports.ChannelRef, reason string) error {
	ferr := s.finalizeTermination(ctx, call, reason)
	if _, err := s.mediaGateway.StartPlayback(ctx, callerRef, busyTone); err != nil {
		s.logger.Warn("busy tone failed; hanging up at once", "error", err, "call_id", call.ID)
		if derr := s.mediaGateway.DestroyChannel(ctx, callerRef); derr != nil {
			s.logger.Debug("hang up refused caller", "error", derr, "call_id", call.ID)
		}
		return ferr
	}
	s.mu.Lock()
	tone := s.queueBusyTone
	s.mu.Unlock()
	bgCtx := context.WithoutCancel(ctx)
	callID := call.ID
	time.AfterFunc(tone, func() {
		if err := s.mediaGateway.DestroyChannel(bgCtx, callerRef); err != nil {
			s.logger.Debug("hang up refused caller after the busy tone", "error", err, "call_id", callID)
		}
	})
	return ferr
}

// --- legs and callers leaving -----------------------------------------------

// queueParticipantLeft handles a queue participant leaving. It reports
// true when the departure is fully handled here (an offer leg that never
// connected), and false when the ordinary path must still run (the caller,
// or the connected agent, whose leaving ends the call).
func (s *Service) queueParticipantLeft(ctx context.Context, call *domain.Call, participantID shareddomain.ParticipantID) (bool, error) {
	s.queueMu.Lock()
	defer s.queueMu.Unlock()

	s.mu.Lock()
	leg, isLeg := s.offerLegs[participantID.String()]
	q := s.queueEntryLocked(call.ID)
	s.mu.Unlock()

	switch {
	case isLeg:
		return s.offerLegLeft(ctx, call, leg)
	case q != nil && q.callerParticipant == participantID:
		s.queuedCallerLeft(ctx, call, q)
	}
	return false, nil
}

// offerLegLeft records an offer leg that ended. An unanswered leg nobody
// stopped is a miss, reported once per agent when its last device ends.
func (s *Service) offerLegLeft(ctx context.Context, call *domain.Call, leg *offerLeg) (bool, error) {
	offer := leg.offer
	s.mu.Lock()
	if leg == offer.winner {
		q := s.queued[offer.entry.String()]
		report := q != nil && !q.reported
		if report {
			q.reported = true
		}
		s.mu.Unlock()
		if report {
			entry := offer.entry
			s.notify(ctx, entry, "ended", func(ctx context.Context, o ports.QueueOutcome) error {
				return o.Ended(ctx, entry, ports.QueueEndedAgentLeft)
			})
		}
		return false, nil
	}
	if leg.done {
		s.mu.Unlock()
		return true, nil
	}
	leg.done = true
	missed := !leg.stopped && !offer.cancelled && offer.winner == nil && agentLegsAllDoneUnstopped(offer, leg.agent)
	s.mu.Unlock()

	if p := findParticipant(call, leg.participant); p != nil && p.State != domain.ParticipantDisconnected {
		events, err := call.DisconnectParticipant(leg.participant, time.Now().UTC())
		if err != nil {
			return true, fmt.Errorf("disconnect offer leg: %w", err)
		}
		if err := s.saveCall(ctx, call, events...); err != nil {
			return true, err
		}
	}
	if missed {
		offerID, agent := offer.id, leg.agent
		s.notify(ctx, offer.entry, "missed", func(ctx context.Context, o ports.QueueOutcome) error {
			return o.Missed(ctx, offerID, agent, ports.QueueMissedNoAnswer)
		})
	}
	return true, nil
}

// agentLegsAllDoneUnstopped reports whether every leg of agent in offer
// has ended without telephony stopping any. The caller holds s.mu.
func agentLegsAllDoneUnstopped(offer *queueOffer, agent shareddomain.PrincipalID) bool {
	for _, l := range offer.legs {
		if l.agent == agent && (!l.done || l.stopped) {
			return false
		}
	}
	return true
}

// queuedCallerLeft handles the caller hanging up. Connected, the entry
// ends caller_left; still waiting, its offers are cancelled, the holding
// bridge goes and pbx-core is told the caller left.
func (s *Service) queuedCallerLeft(ctx context.Context, call *domain.Call, q *queuedCall) {
	s.mu.Lock()
	report := !q.reported
	q.reported = true
	if q.connected {
		s.mu.Unlock()
		if report {
			entry := q.entry
			s.notify(ctx, entry, "ended", func(ctx context.Context, o ports.QueueOutcome) error {
				return o.Ended(ctx, entry, ports.QueueEndedCallerLeft)
			})
		}
		return
	}
	var stop []ports.ChannelRef
	var legs []shareddomain.ParticipantID
	for _, offer := range s.offers {
		if offer.entry != q.entry {
			continue
		}
		offer.cancelled = true
		for _, leg := range offer.legs {
			if !leg.done {
				legs = append(legs, leg.participant)
			}
		}
		stop = append(stop, stopLegs(offer, nil)...)
	}
	s.dropQueueEntryLocked(q)
	s.mu.Unlock()

	s.hangupLegs(ctx, stop, "caller_left")
	if err := s.mediaGateway.DestroyBridge(ctx, q.bridge); err != nil {
		s.logger.Debug("destroy holding bridge after the caller left", "error", err, "bridge_id", q.bridge)
	}
	var events []event.DomainEvent
	now := time.Now().UTC()
	for _, id := range legs {
		if evs, err := call.DisconnectParticipant(id, now); err == nil {
			events = append(events, evs...)
		}
	}
	if len(events) > 0 {
		if err := s.saveCall(ctx, call, events...); err != nil {
			s.logger.Error("save cancelled offer legs", "error", err, "call_id", call.ID)
		}
	}
	if report {
		entry := q.entry
		s.notify(ctx, entry, "caller_left", func(ctx context.Context, o ports.QueueOutcome) error { return o.CallerLeft(ctx, entry) })
	}
}

// releaseQueue forgets a terminating call's queue state: the holding
// bridge and live offer legs are released, and pbx-core is told how the
// entry ended if it has not been. Called from finalizeTermination, so it
// takes s.mu only.
func (s *Service) releaseQueue(ctx context.Context, callID shareddomain.CallID) {
	s.mu.Lock()
	q := s.queueEntryLocked(callID)
	var stop []ports.ChannelRef
	for id, offer := range s.offers {
		if offer.callID != callID {
			continue
		}
		stop = append(stop, stopLegs(offer, nil)...)
		for _, leg := range offer.legs {
			delete(s.offerLegs, leg.participant.String())
		}
		delete(s.offers, id)
		s.rememberEndedOfferLocked(id)
	}
	report, connected := false, false
	if q != nil {
		report, connected = !q.reported, q.connected
		q.reported = true
		s.dropQueueEntryLocked(q)
	}
	s.mu.Unlock()

	s.hangupLegs(ctx, stop, "call_ended")
	if q == nil {
		return
	}
	if !connected {
		if err := s.mediaGateway.DestroyBridge(ctx, q.bridge); err != nil {
			s.logger.Debug("destroy holding bridge on call end", "error", err, "bridge_id", q.bridge)
		}
	}
	if !report {
		return
	}
	entry := q.entry
	if connected {
		s.notify(ctx, entry, "ended", func(ctx context.Context, o ports.QueueOutcome) error {
			return o.Ended(ctx, entry, ports.QueueEndedCallEnded)
		})
		return
	}
	s.notify(ctx, entry, "caller_left", func(ctx context.Context, o ports.QueueOutcome) error { return o.CallerLeft(ctx, entry) })
}

// rememberEndedOfferLocked keeps a bounded memory of offers whose call
// ended. The caller holds s.mu.
func (s *Service) rememberEndedOfferLocked(id string) {
	if _, ok := s.endedOffers[id]; ok {
		return
	}
	s.endedOffers[id] = struct{}{}
	s.endedOfferOrder = append(s.endedOfferOrder, id)
	if len(s.endedOfferOrder) > maxEndedOffers {
		delete(s.endedOffers, s.endedOfferOrder[0])
		s.endedOfferOrder = s.endedOfferOrder[1:]
	}
}

// dropQueueEntryLocked forgets a queued caller. The caller holds s.mu.
func (s *Service) dropQueueEntryLocked(q *queuedCall) {
	q.gone, q.playbackID, q.prompts = true, "", nil
	stopQueuePlayTimerLocked(q)
	delete(s.queued, q.entry.String())
	delete(s.queueByCall, q.callID.String())
}

func (s *Service) queueEntryOf(callID shareddomain.CallID) *queuedCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.queueEntryLocked(callID)
}

// queueEntryLocked is the call's queued caller, if any. The caller holds s.mu.
func (s *Service) queueEntryLocked(callID shareddomain.CallID) *queuedCall {
	entry, ok := s.queueByCall[callID.String()]
	if !ok {
		return nil
	}
	return s.queued[entry]
}

func (s *Service) mainBridge(callID shareddomain.CallID) (ports.BridgeID, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.bridges[callID.String()]
	return id, ok
}

// --- LiveCalls ----------------------------------------------------------------

// List returns the tenant's in-flight calls with their queue entry and the
// participants that have not left (LiveCalls; INV-10: one tenant only).
// It reads memory only: one instance owns each call today (design Risks).
//
// It takes no call lock, only mu, briefly: each call is read from its
// snapshot, published when its lock was last released (Live-call
// concurrency), so the dispatcher's tick and recovery never wait behind
// a call's lock holder. The queue entry and offers are joined from the
// queue maps as they are now.
func (s *Service) List(_ context.Context, tenant shareddomain.TenantID) ([]ports.LiveCall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ports.LiveCall
	for id, snap := range s.snapshots {
		if snap.tenant != tenant {
			continue
		}
		live := ports.LiveCall{CallID: snap.callID}
		if entry, ok := s.queueByCall[id]; ok {
			e := s.queued[entry].entry
			live.QueueEntry = &e
		}
		for _, lp := range snap.participants {
			// The reader gets its own copies: the snapshot stays immutable.
			lp.ExtensionID, lp.PrincipalID = clonePtr(lp.ExtensionID), clonePtr(lp.PrincipalID)
			lp.AnsweredAt = clonePtr(lp.AnsweredAt)
			if leg, ok := s.offerLegs[lp.ParticipantID.String()]; ok {
				offer := leg.offer.id
				lp.QueueOffer = &offer
			}
			live.Participants = append(live.Participants, lp)
		}
		out = append(out, live)
	}
	return out, nil
}
