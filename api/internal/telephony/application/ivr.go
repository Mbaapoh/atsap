package application

import (
	"context"
	"errors"
	"fmt"
	"time"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

// defaultIVRTimeout is the wait for a key when a flow asks for a timer
// without a duration.
const defaultIVRTimeout = 5 * time.Second

// maxIVRHopsWithoutInput bounds flow hops taken without caller input.
// Publish refuses a deeper or input-free chain (design D6); this is
// defence in depth so a stored chain can never spin the session.
const maxIVRHopsWithoutInput = 8

// errIVRTooManyHops reports a flow chain the session refused to follow.
var errIVRTooManyHops = errors.New("too many flow hops without caller input")

// ivrSession is one caller inside a call flow (pbx-ivr-flow-graph D3). It
// holds the revision pinned for the call and the node the caller is at.
// A session is owned by whoever claimed it from Service.ivr; it is
// registered there only while it waits for the caller or a timer.
type ivrSession struct {
	tenantID          shareddomain.TenantID
	callID            shareddomain.CallID
	callerParticipant shareddomain.ParticipantID
	callerRef         ports.ChannelRef
	flow              ports.IVRFlow
	node              string
	hops              int
	playbackID        string
	timer             *time.Timer
	// gen tells a timer that fired for an earlier wait from the current
	// one, so a stale timeout never steps the session.
	gen uint64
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
		return nil // not an IVR channel, or a digit after the flow moved on
	}
	session.hops = 0
	return s.stepIVR(ctx, session, ports.IVREvent{Kind: ports.IVREventDigit, Digit: digit})
}

func (s *Service) ivrTimeout(ctx context.Context, channelID string, gen uint64) {
	session := s.claimIVR(channelID, gen, true)
	if session == nil {
		return
	}
	session.hops = 0
	if err := s.stepIVR(ctx, session, ports.IVREvent{Kind: ports.IVREventTimeout}); err != nil {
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
	node, cmds := session.flow.Step(session.node, ev, time.Now().UTC())
	session.node = node
	var timeout time.Duration
	for _, cmd := range cmds {
		switch cmd.Kind {
		case ports.IVRCommandAnswer:
			if err := s.answerIVRCaller(ctx, session); err != nil {
				return err
			}
		case ports.IVRCommandPlay:
			playbackID, err := s.mediaGateway.StartPlayback(ctx, session.callerRef, cmd.Prompt)
			if err != nil {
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
		case ports.IVRCommandStopPlayback:
			_ = s.mediaGateway.StopPlayback(ctx, session.callerRef, session.playbackID)
		case ports.IVRCommandRoute:
			return s.routeIVRTarget(ctx, session, cmd.Target)
		case ports.IVRCommandHangup:
			return s.hangupIVR(ctx, session, cmd.Reason)
		}
	}
	s.awaitIVR(ctx, session, timeout)
	return nil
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
// when the step started one. A call that ended meanwhile is not waited on.
func (s *Service) awaitIVR(ctx context.Context, session *ivrSession, timeout time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, live := s.calls[session.callID.String()]; !live {
		return
	}
	session.gen++
	gen, channelID := session.gen, string(session.callerRef)
	s.ivr[channelID] = session
	if timeout > 0 {
		session.timer = time.AfterFunc(timeout, func() {
			s.ivrTimeout(context.WithoutCancel(ctx), channelID, gen)
		})
	}
}

// routeIVRTarget resolves a route target at call time: a destination is
// rung; a flow's active revision is pinned for the rest of the call and
// entered. A target that cannot be resolved is stepped as RouteFailed, so
// the call ends with a stated reason rather than silence.
func (s *Service) routeIVRTarget(ctx context.Context, session *ivrSession, target ports.IVRTarget) error {
	res, err := session.flow.Resolve(ctx, target)
	switch {
	case err == nil && res.Flow != nil && session.hops < maxIVRHopsWithoutInput:
		session.hops++
		session.flow, session.node = res.Flow, res.Flow.Entry()
		return s.stepIVR(ctx, session, ports.IVREvent{Kind: ports.IVREventEntered})
	case err == nil && res.Flow != nil:
		err = errIVRTooManyHops
	case err == nil && res.Destination != nil:
		return s.routeIVR(ctx, session, *res.Destination)
	case err == nil:
		err = errors.New("empty resolution")
	}
	s.logger.Warn("IVR route target could not be resolved; ending the call",
		"error", err, "call_id", session.callID, "target_kind", target.Kind)
	return s.stepIVR(ctx, session, ports.IVREvent{Kind: ports.IVREventRouteFailed})
}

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
