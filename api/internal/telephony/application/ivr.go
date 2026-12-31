package application

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

// defaultIVRTimeout is the wait for a key when a flow asks for a timer
// without a duration.
const defaultIVRTimeout = 5 * time.Second

// defaultIVRInterDigitTimeout is the wait for the next key of a
// direct-dial number when a collect names no duration (design D8).
const defaultIVRInterDigitTimeout = 2 * time.Second

// maxIVRPromptDuration bounds a prompt that never reports finished (a lost
// PlaybackFinished): at the bound the session stops it and steps the node
// as if it finished, so a menu still arms its no-input timer and a play
// node moves on instead of holding the caller forever
// (ivr-caller-feedback 1.5). It is far longer than any menu prompt.
const maxIVRPromptDuration = 120 * time.Second

// maxIVRHopsWithoutInput bounds flow hops taken without caller input.
// Publish refuses a deeper or input-free chain (design D6); this is
// defence in depth so a stored chain can never spin the session.
const maxIVRHopsWithoutInput = 8

// errIVRTooManyHops reports a flow chain the session refused to follow.
var errIVRTooManyHops = errors.New("too many flow hops without caller input")

// errEmptyIVRResolution reports a resolution that names nowhere to go.
var errEmptyIVRResolution = errors.New("empty resolution")

// ivrSession is one caller inside a call flow (pbx-ivr-flow-graph D3). It
// holds the revision pinned for the call, the node the caller is at and
// the attempts made there.
// A session is owned by whoever claimed it from Service.ivr; it is
// registered there only while it waits for the caller or a timer.
type ivrSession struct {
	tenantID          shareddomain.TenantID
	callID            shareddomain.CallID
	callerParticipant shareddomain.ParticipantID
	callerRef         ports.ChannelRef
	flow              ports.IVRFlow
	node              string
	// attempts is the re-prompts made at the current menu (design D8),
	// handed to every step and replaced by what the step returns.
	attempts int
	// collected is the direct-dial digits the last step's IVRCommandCollect
	// handed out (design D8), given back with the next key or the
	// inter-digit timeout; every other step clears it.
	collected string
	// timerEvent is what the pending timer steps when it fires: the menu's
	// no-input timeout, the inter-digit timeout of a collect, or
	// PlaybackFinished for the prompt bound (maxIVRPromptDuration).
	timerEvent ports.IVREventKind
	hops       int
	playbackID string
	timer      *time.Timer
	// gen tells a timer that fired for an earlier wait from the current
	// one, so a stale timeout never steps the session.
	gen uint64
}

// ivrPlaying marks a session that started a prompt and is not yet waiting
// in Service.ivr again. A PlaybackFinished for its channel in that window
// (Asterisk sends one near-instantly for a short or missing file, possibly
// before the play request even returns its id) is buffered here and
// replayed by awaitIVR, instead of being dropped and leaving the caller in
// silence.
type ivrPlaying struct {
	callID   shareddomain.CallID
	finished []string
}

// enterIVR enters the revision the router pinned for the call at its
// entry node. The caller already hears ringing; the flow decides whether
// it is answered.
func (s *Service) enterIVR(ctx context.Context, call *domain.Call, flow ports.IVRFlow, callerRef ports.ChannelRef) error {
	a, ok := s.arrivedOf(call.ID)
	if !ok {
		return fmt.Errorf("start IVR for call %s: %w", call.ID, ErrCallNotFound)
	}
	session := &ivrSession{
		tenantID: call.TenantID, callID: call.ID, callerParticipant: a.callerParticipant,
		callerRef: callerRef, flow: flow, node: flow.Entry(),
	}
	return s.stepIVR(ctx, session, ports.IVREvent{Kind: ports.IVREventEntered})
}

// IVRDigit hands one key from a caller in a flow to the interpreter.
func (s *Service) IVRDigit(ctx context.Context, channelID, digit string) error {
	session := s.claimIVR(channelID, 0, false)
	if session == nil {
		if handled, err := s.voicemailDigit(ctx, channelID, digit); handled {
			return err
		}
		return nil // not an IVR or voicemail channel, or a digit after the flow moved on
	}
	defer s.lockCall(session.callID)()
	session.hops = 0
	return s.stepIVR(ctx, session, ports.IVREvent{Kind: ports.IVREventDigit, Digit: digit, Collected: session.collected})
}

// IVRPlaybackFinished steps the session waiting on channelID when its own
// prompt finished, so a play node moves on. Another playback's finish, or
// one on a channel with no waiting session, steps nothing.
func (s *Service) IVRPlaybackFinished(ctx context.Context, channelID, playbackID string) error {
	if s.queuePlaybackFinished(ctx, channelID, playbackID) {
		return nil // a waiting caller's prompt: what follows plays
	}
	session, step := s.claimIVRPlayback(channelID, playbackID)
	if session == nil {
		if handled, err := s.voicemailPlaybackEnded(ctx, channelID, playbackID, false); handled {
			return err
		}
		return nil
	}
	defer s.lockCall(session.callID)()
	return s.runIVR(ctx, session, step)
}

// IVRPlaybackFailed reports that playbackID ended with ARI state "failed"
// (SPIKE-V1: unreadable staged file or hang-up). Voicemail sessions receive
// MediaEventPlaybackFailed (never mistaking an unplayed message for one
// played to its end); IVR and queue playbacks advance as normal.
func (s *Service) IVRPlaybackFailed(ctx context.Context, channelID, playbackID string) error {
	if handled, err := s.voicemailPlaybackEnded(ctx, channelID, playbackID, true); handled {
		return err
	}
	return s.IVRPlaybackFinished(ctx, channelID, playbackID)
}

// claimIVRPlayback steps the session waiting on channelID with
// PlaybackFinished when playbackID is the prompt it started: a play node
// moves on and a menu arms its no-input timer (ivr-caller-feedback 1.5),
// which replaces the prompt bound. A node that does not act on it is left
// waiting as it was.
func (s *Service) claimIVRPlayback(channelID, playbackID string) (*ivrSession, ivrStep) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.ivr[channelID]
	if !ok {
		if p, playing := s.ivrPlaying[channelID]; playing && playbackID != "" {
			p.finished = append(p.finished, playbackID) // replayed by awaitIVR
		}
		return nil, ivrStep{}
	}
	if playbackID == "" || session.playbackID != playbackID {
		return nil, ivrStep{}
	}
	session.playbackID = ""
	step := session.step(ports.IVREvent{Kind: ports.IVREventPlaybackFinished})
	if !step.acts(session) {
		return nil, ivrStep{}
	}
	delete(s.ivr, channelID)
	if session.timer != nil {
		session.timer.Stop()
		session.timer = nil
	}
	return session, step
}

func (s *Service) ivrTimeout(ctx context.Context, channelID string, gen uint64) {
	session := s.claimIVR(channelID, gen, true)
	if session == nil {
		return
	}
	defer s.lockCall(session.callID)()
	var ev ports.IVREvent
	switch session.timerEvent {
	case ports.IVREventPlaybackFinished:
		// The prompt bound: its finish was lost. Stop it and step the node
		// as if it finished; no caller input, so the hops are kept.
		s.logger.Warn("IVR prompt reported no finish within the bound; treating it as finished",
			"call_id", session.callID, "playback_id", session.playbackID)
		if session.playbackID != "" {
			_ = s.mediaGateway.StopPlayback(ctx, session.callerRef, session.playbackID)
		}
		session.playbackID = ""
		ev = ports.IVREvent{Kind: ports.IVREventPlaybackFinished}
	case ports.IVREventInterDigitTimeout:
		session.hops = 0
		ev = ports.IVREvent{Kind: ports.IVREventInterDigitTimeout, Collected: session.collected}
	default:
		session.hops = 0
		ev = ports.IVREvent{Kind: ports.IVREventTimeout}
	}
	if err := s.stepIVR(ctx, session, ev); err != nil {
		s.logger.Error("IVR timeout step failed", "error", err, "call_id", session.callID)
	}
}

// claimIVR takes a waiting session out of the registry so exactly one
// event steps it, and cancels its timer (the session cancels its timer on
// every step, design D3). A timer claims only the wait it was started for.
func (s *Service) claimIVR(channelID string, gen uint64, fromTimer bool) *ivrSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.ivr[channelID]
	if !ok || (fromTimer && session.gen != gen) {
		return nil
	}
	delete(s.ivr, channelID)
	if session.timer != nil {
		session.timer.Stop()
		session.timer = nil
	}
	return session
}

// stepIVR steps the pinned revision with ev and executes its commands in
// order. A route or hangup ends the session; otherwise it waits for the
// next key, timer or playback event.
func (s *Service) stepIVR(ctx context.Context, session *ivrSession, ev ports.IVREvent) error {
	return s.runIVR(ctx, session, session.step(ev))
}

// ivrStep is one step's outcome: the node the caller is now at, the
// attempts made there and the commands to execute.
type ivrStep struct {
	node     string
	attempts int
	cmds     []ports.IVRCommand
}

// step asks the pinned revision what ev does at the session's node,
// handing it the attempts made there. It changes nothing on the session.
func (session *ivrSession) step(ev ports.IVREvent) ivrStep {
	node, attempts, cmds := session.flow.Step(session.node, session.attempts, ev, time.Now().UTC())
	return ivrStep{node: node, attempts: attempts, cmds: cmds}
}

// acts reports whether a step does anything: a node that ignores the
// event (a menu whose prompt finished) returns no commands and stays put.
func (st ivrStep) acts(session *ivrSession) bool {
	return len(st.cmds) > 0 || st.node != session.node
}

// runIVR moves the session to the step's node and attempts and executes
// its commands.
func (s *Service) runIVR(ctx context.Context, session *ivrSession, step ivrStep) error {
	session.node, session.attempts = step.node, step.attempts
	session.collected, session.timerEvent = "", ports.IVREventTimeout
	var timeout time.Duration
	for _, cmd := range step.cmds {
		switch cmd.Kind {
		case ports.IVRCommandAnswer:
			if err := s.answerIVRCaller(ctx, session); err != nil {
				s.forgetIVRPlaying(session)
				return err
			}
		case ports.IVRCommandPlay:
			// Marked before the request: the finish may overtake its reply.
			s.markIVRPlaying(session)
			playbackID, err := s.mediaGateway.StartPlayback(ctx, session.callerRef, playMedia(cmd)...)
			if err != nil {
				s.forgetIVRPlaying(session)
				if serr := s.stepIVR(context.WithoutCancel(ctx), session, ports.IVREvent{Kind: ports.IVREventPlaybackFailed}); serr != nil {
					s.logger.Error("end IVR call after prompt failure", "error", serr, "call_id", session.callID)
				}
				return fmt.Errorf("start IVR prompt: %w", err)
			}
			session.playbackID = playbackID
		case ports.IVRCommandStartTimer:
			timeout = cmd.Timeout
			if timeout <= 0 {
				timeout = defaultIVRTimeout
			}
		case ports.IVRCommandCollect:
			// The inter-digit timer replaces the menu's no-input timer.
			session.collected, session.timerEvent = cmd.Digits, ports.IVREventInterDigitTimeout
			timeout = cmd.Timeout
			if timeout <= 0 {
				timeout = defaultIVRInterDigitTimeout
			}
		case ports.IVRCommandStopPlayback:
			if session.playbackID != "" { // a finished prompt has nothing to stop
				_ = s.mediaGateway.StopPlayback(ctx, session.callerRef, session.playbackID)
			}
			// A stopped prompt's late PlaybackFinished must not step the flow.
			session.playbackID = ""
		case ports.IVRCommandRoute:
			s.forgetIVRPlaying(session)
			return s.routeIVRTarget(ctx, session, cmd.Target)
		case ports.IVRCommandHangup:
			s.forgetIVRPlaying(session)
			return s.hangupIVR(ctx, session, cmd.Reason)
		}
	}
	if next, finished := s.awaitIVR(ctx, session, timeout); finished {
		return s.runIVR(ctx, session, next)
	}
	return nil
}

// playMedia is a Play's media in order: the announcement, when the step
// asked for one, then the prompt. They are one playback with one id, so
// the finish that steps the session is the prompt's (ivr-caller-feedback
// D1).
func playMedia(cmd ports.IVRCommand) []string {
	if cmd.Announce == "" {
		return []string{cmd.Prompt}
	}
	return []string{cmd.Announce, cmd.Prompt}
}

// markIVRPlaying starts buffering playback finishes for the session's
// channel until awaitIVR registers it (or the session ends).
func (s *Service) markIVRPlaying(session *ivrSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.ivrPlaying[string(session.callerRef)]; !ok {
		s.ivrPlaying[string(session.callerRef)] = &ivrPlaying{callID: session.callID}
	}
}

// forgetIVRPlaying drops the buffer of a session that will not wait again.
func (s *Service) forgetIVRPlaying(session *ivrSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.ivrPlaying, string(session.callerRef))
}

// answerIVRCaller answers the caller and joins it to the call's bridge,
// so the destination a key routes to is bridged when it answers exactly
// like any other arriving call. A flow entered through a goto asks again;
// a channel already answered is not answered twice (design D3 as built).
func (s *Service) answerIVRCaller(ctx context.Context, session *ivrSession) error {
	a, ok := s.arrivedOf(session.callID)
	if !ok {
		return fmt.Errorf("answer IVR caller for call %s: %w", session.callID, ErrCallNotFound)
	}
	if a.answered {
		return nil
	}
	call := s.loadCallOrNil(session.callID)
	if call == nil {
		return fmt.Errorf("answer IVR caller for call %s: %w", session.callID, ErrCallNotFound)
	}
	if err := s.mediaGateway.AnswerChannel(ctx, session.callerRef); err != nil {
		return fmt.Errorf("answer IVR caller: %w", err)
	}
	bridgeID, err := s.ensureBridge(ctx, session.callID)
	if err != nil {
		return fmt.Errorf("ensure IVR bridge: %w", err)
	}
	if err := s.mediaGateway.AddChannelToBridge(ctx, bridgeID, session.callerRef); err != nil {
		return fmt.Errorf("add IVR caller to bridge: %w", err)
	}
	connectEvents, err := call.ConnectParticipant(session.callerParticipant, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("connect IVR caller: %w", err)
	}
	if err := s.saveCall(ctx, call, connectEvents...); err != nil {
		return err
	}
	s.markArrivedAnswered(session.callID)
	return nil
}

// awaitIVR registers the session to wait for the caller, with a timer
// when the step started one, or else the prompt bound while its prompt
// plays (maxIVRPromptDuration). A call that ended meanwhile is not waited
// on.
//
// A finish of the session's own prompt that arrived while it was out of
// the registry is replayed first, under the same lock, so none is lost:
// when the node acts on it (a play node moves on, a menu arms its
// no-input timer) the session is not registered and the caller steps it
// with the returned node and commands; when it does not, the prompt is
// simply over and the session waits as usual.
func (s *Service) awaitIVR(ctx context.Context, session *ivrSession, timeout time.Duration) (ivrStep, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	channelID := string(session.callerRef)
	playing := s.ivrPlaying[channelID]
	delete(s.ivrPlaying, channelID)
	if _, live := s.calls[session.callID.String()]; !live {
		return ivrStep{}, false
	}
	if playing != nil && session.playbackID != "" && slices.Contains(playing.finished, session.playbackID) {
		session.playbackID = ""
		if step := session.step(ports.IVREvent{Kind: ports.IVREventPlaybackFinished}); step.acts(session) {
			return step, true
		}
	}
	if timeout <= 0 && session.playbackID != "" {
		// Nothing else ends this wait until the prompt reports finished
		// (a menu arms its timer only then): bound it, so a lost finish
		// never holds the caller forever.
		session.timerEvent, timeout = ports.IVREventPlaybackFinished, s.ivrPromptBound
	}
	session.gen++
	gen := session.gen
	s.ivr[channelID] = session
	if timeout > 0 {
		session.timer = time.AfterFunc(timeout, func() {
			s.ivrTimeout(context.WithoutCancel(ctx), channelID, gen)
		})
	}
	return ivrStep{}, false
}

// routeIVRTarget resolves a route target at call time and follows the
// resolution. A target that cannot be resolved is stepped as RouteFailed,
// so the call ends with a stated reason rather than silence.
func (s *Service) routeIVRTarget(ctx context.Context, session *ivrSession, target ports.IVRTarget) error {
	res, err := session.flow.Resolve(ctx, target)
	switch {
	case err != nil:
	case res.Flow != nil && session.hops >= maxIVRHopsWithoutInput:
		err = errIVRTooManyHops
	case ivrResolutionEmpty(res):
		err = errEmptyIVRResolution
	default:
		return s.followIVRResolution(ctx, session, res)
	}
	s.logger.Warn("IVR route target could not be resolved; the flow decides what follows",
		"error", err, "call_id", session.callID, "target_kind", target.Kind)
	return s.stepIVR(ctx, session, ports.IVREvent{Kind: ports.IVREventRouteFailed})
}

// followIVRResolution continues the caller as a resolution says: a flow's
// revision is pinned for the rest of the call and entered; a refusal ends
// the call with its reason (busy when it says so); a queue join holds the
// caller in the entry; a destination is rung. A caller leaving a queue
// (QueueMedia.Leave) continues here too.
func (s *Service) followIVRResolution(ctx context.Context, session *ivrSession, res ports.IVRResolution) error {
	switch {
	case res.Flow != nil:
		session.hops++
		session.flow, session.node, session.attempts = res.Flow, res.Flow.Entry(), 0
		return s.stepIVR(ctx, session, ports.IVREvent{Kind: ports.IVREventEntered})
	case res.Refused != "":
		// Screened out at dial time (D9), or a queue/voicemail refused the caller:
		// nothing is dialled and the call ends with the stated reason.
		s.logger.Info("IVR route refused at call time; ending the call",
			"call_id", session.callID, "reason", res.Refused, "busy", res.Busy)
		if res.Refused == "voicemail_unavailable" {
			return s.refuseVoicemailUnavailableIVR(ctx, session, res.Refused)
		}
		if res.Busy {
			return s.refuseBusyIVR(ctx, session, res.Refused)
		}
		return s.hangupIVR(ctx, session, res.Refused)
	case res.Queue != nil:
		// pbx-core joined the caller to a queue (design D4 item 1): the
		// session ends here and the caller waits in the entry.
		return s.holdFromIVR(ctx, session, *res.Queue)
	case res.Voicemail != nil:
		return s.enterVoicemailFromIVR(ctx, session, res.Voicemail)
	case res.Destination != nil:
		return s.routeIVR(ctx, session, *res.Destination)
	}
	return errEmptyIVRResolution
}

// ivrResolutionEmpty reports whether res names nowhere to go.
func ivrResolutionEmpty(res ports.IVRResolution) bool {
	return res.Destination == nil && res.Flow == nil && res.Queue == nil && res.Voicemail == nil && res.Refused == ""
}

func (s *Service) enterVoicemailFromIVR(ctx context.Context, session *ivrSession, vm ports.VoicemailSession) error {
	call := s.loadCallOrNil(session.callID)
	if call == nil {
		return nil
	}
	return s.enterVoicemail(ctx, call, vm, session.callerRef)
}

// refuseVoicemailUnavailableIVR implements design D3: a disabled or missing
// mailbox at call time refuses 480 before answer; after answer it plays a
// busy tone and hangs up with the stated reason (never silence).
func (s *Service) refuseVoicemailUnavailableIVR(ctx context.Context, session *ivrSession, reason string) error {
	call := s.loadCallOrNil(session.callID)
	if call == nil {
		return nil
	}
	if a, ok := s.arrivedOf(session.callID); ok && !a.answered {
		s.dropBridge(ctx, session.callID)
		return s.refuseArrived(ctx, session.callID, session.callerRef, ports.RefusalUnreachable, reason)
	}
	return s.busyThenHangup(ctx, call, session.callerRef, reason)
}

// routeIVR rings a resolved destination as the call's next leg. The call
// keeps the direction it arrived with: an inbound call stays inbound even
// when a flow sends it to an external number. Direction is recorded on the
// call only; there is no per-leg direction in telephony-core or in pbx's
// placed_call_legs. The external trunk leg is recorded the way placement
// records every carrier leg: pbx reserved a placed_call_legs row (trunk,
// route, destination) for this call when it resolved the number (D9), and
// the leg joins the call as a participant on that trunk address, so its
// carrier spend is rated from that participant's answer.
func (s *Service) routeIVR(ctx context.Context, session *ivrSession, dest ports.IVRDestination) error {
	call := s.loadCallOrNil(session.callID)
	if call == nil {
		return nil
	}
	decision := ports.InboundDecision{
		DestinationURI:         dest.EndpointURI,
		Direction:              call.Direction,
		DestinationExtensionID: dest.ExtensionID,
		DestinationPrincipalID: dest.PrincipalID,
		NoAnswer:               dest.NoAnswer,
		RingSeconds:            dest.RingSeconds,
	}
	return s.connectArrived(ctx, call, decision, session.callerRef, time.Now().UTC())
}

// hangupIVR ends the call with the flow's stated reason. An answered
// caller is hung up; one the flow never answered is refused at the SIP
// edge, as the router refused a flow with no destination before the
// session existed.
func (s *Service) hangupIVR(ctx context.Context, session *ivrSession, reason string) error {
	call := s.loadCallOrNil(session.callID)
	if call == nil {
		return nil
	}
	if a, ok := s.arrivedOf(session.callID); ok && !a.answered {
		s.dropBridge(ctx, session.callID)
		return s.refuseArrived(ctx, session.callID, session.callerRef, ports.RefusalNotFound, reason)
	}
	return s.terminateIVR(ctx, call, session.callerRef, reason)
}

// refuseBusyIVR ends the call busy (a full queue, design D6): a caller
// not yet answered is refused SIP 486 at the edge; an answered one hears
// the busy tone and is then hung up.
func (s *Service) refuseBusyIVR(ctx context.Context, session *ivrSession, reason string) error {
	call := s.loadCallOrNil(session.callID)
	if call == nil {
		return nil
	}
	if a, ok := s.arrivedOf(session.callID); ok && !a.answered {
		s.dropBridge(ctx, session.callID)
		return s.refuseArrived(ctx, session.callID, session.callerRef, ports.RefusalBusy, reason)
	}
	return s.busyThenHangup(ctx, call, session.callerRef, reason)
}

// dropBridge destroys the bridge an arriving call made for its legs, when
// the call is refused before anyone joined it.
func (s *Service) dropBridge(ctx context.Context, callID shareddomain.CallID) {
	s.mu.Lock()
	bridgeID, ok := s.bridges[callID.String()]
	delete(s.bridges, callID.String())
	s.mu.Unlock()
	if !ok {
		return
	}
	if err := s.mediaGateway.DestroyBridge(ctx, bridgeID); err != nil {
		s.logger.Error("destroy bridge of refused IVR call", "error", err, "call_id", callID, "bridge_id", bridgeID)
	}
}

func (s *Service) terminateIVR(ctx context.Context, call *domain.Call, callerRef ports.ChannelRef, reason string) error {
	if call == nil {
		return nil
	}
	_ = s.mediaGateway.DestroyChannel(ctx, callerRef)
	return s.finalizeTermination(ctx, call, reason)
}

func (s *Service) loadCallOrNil(id shareddomain.CallID) *domain.Call {
	call, ok := s.loadCall(id)
	if !ok {
		return nil
	}
	return call
}
