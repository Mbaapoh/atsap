package application

import (
	"context"
	"fmt"
	"time"

	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

const (
	defaultVMCollectInterDigit = 3 * time.Second
	defaultVMCollectTimeout    = 10 * time.Second
	vmRecordingOrphanTTL       = 15 * time.Minute
)

// vmSession tracks one active voicemail Program-runner session on a live
// caller channel (pbx-voicemail design D4, D6, D14; tasks 3.3, 5.2).
// Mutated under the call's lock (Service.lockCall); registry membership in
// Service.voicemail and Service.vmRecordings is guarded by Service.mu.
type vmSession struct {
	tenantID          shareddomain.TenantID
	callID            shareddomain.CallID
	callerParticipant shareddomain.ParticipantID
	callerRef         ports.ChannelRef
	session           ports.VoicemailSession

	playbackID    string
	releaseStage  func()
	recordingName string
	callerLeft    bool
	ended         bool

	// DTMF collection state (task 5.2; Asterisk Read barge-in semantics).
	collecting           bool
	collectWaitingPrompt bool
	collectBuf           string
	collectMax           int
	collectTerm          string
	collectInter         time.Duration
	collectTimeout       time.Duration
	collectDeadline      time.Time
	collectTimer         *time.Timer
	collectGen           uint64
}

func (vs *vmSession) stopCollect() {
	vs.collecting = false
	vs.collectWaitingPrompt = false
	vs.collectBuf = ""
	vs.collectDeadline = time.Time{}
	if vs.collectTimer != nil {
		vs.collectTimer.Stop()
		vs.collectTimer = nil
	}
}

func (vs *vmSession) releaseStaged() {
	if vs.releaseStage != nil {
		fn := vs.releaseStage
		vs.releaseStage = nil
		fn()
	}
}

// SetMediaStager wires the MediaStager adapter used by PlayStored commands
// (design D4, D14; SPIKE-V1).
func (s *Service) SetMediaStager(stager ports.MediaStager) {
	s.mu.Lock()
	s.mediaStager = stager
	s.mu.Unlock()
}

func (s *Service) enterVoicemail(ctx context.Context, call *domain.Call, session ports.VoicemailSession, callerRef ports.ChannelRef) error {
	a, ok := s.arrivedOf(call.ID)
	if !ok {
		return fmt.Errorf("start voicemail for call %s: %w", call.ID, ErrCallNotFound)
	}
	vs := &vmSession{
		tenantID:          call.TenantID,
		callID:            call.ID,
		callerParticipant: a.callerParticipant,
		callerRef:         callerRef,
		session:           session,
	}
	s.mu.Lock()
	s.voicemail[string(callerRef)] = vs
	s.mu.Unlock()

	cmds, err := session.Start(ctx)
	if err != nil {
		s.logger.Warn("voicemail session start failed; ending call without announcing error",
			"call_id", call.ID, "error", err)
		return s.endVoicemailSilently(ctx, vs, "voicemail_error")
	}
	return s.runVoicemailCommands(ctx, vs, cmds)
}

func (s *Service) voicemailDigit(ctx context.Context, channelID, digit string) (bool, error) {
	s.mu.Lock()
	vs, ok := s.voicemail[channelID]
	s.mu.Unlock()
	if !ok {
		return false, nil
	}
	defer s.lockCall(vs.callID)()
	if vs.callerLeft || vs.ended {
		return true, nil
	}
	if vs.collecting {
		return true, s.vmCollectDigit(ctx, vs, digit)
	}
	cmds, err := vs.session.On(ctx, ports.MediaEvent{
		Kind:  ports.MediaEventDigit,
		Digit: digit,
	})
	if err != nil {
		s.logger.Warn("voicemail digit step failed; ending call without announcing error",
			"call_id", vs.callID, "error", err)
		return true, s.endVoicemailSilently(ctx, vs, "voicemail_error")
	}
	return true, s.runVoicemailCommands(ctx, vs, cmds)
}

func (s *Service) vmStartCollect(ctx context.Context, vs *vmSession, cmd ports.MediaCommand) {
	vs.stopCollect()
	term := cmd.Terminator
	if term == "" {
		term = "#"
	}
	inter := cmd.InterDigit
	if inter <= 0 {
		inter = defaultVMCollectInterDigit
	}
	overall := cmd.Timeout
	if overall <= 0 {
		overall = defaultVMCollectTimeout
	}
	vs.collecting = true
	vs.collectBuf = ""
	vs.collectMax = cmd.MaxDigits
	vs.collectTerm = term
	vs.collectInter = inter
	vs.collectTimeout = overall
	// Asterisk Read semantics: when a prompt is currently playing, defer
	// starting the overall collect timeout until the prompt finishes (or the
	// caller barges in with a digit).
	if vs.playbackID != "" {
		vs.collectWaitingPrompt = true
		return
	}
	vs.collectDeadline = time.Now().Add(overall)
	s.armVMCollectTimer(ctx, vs, overall)
}

func (s *Service) armVMCollectTimer(ctx context.Context, vs *vmSession, d time.Duration) {
	if vs.collectTimer != nil {
		vs.collectTimer.Stop()
	}
	if d < 0 {
		d = 0
	}
	vs.collectGen++
	gen := vs.collectGen
	channelID := string(vs.callerRef)
	vs.collectTimer = time.AfterFunc(d, func() {
		s.vmCollectTimeout(context.WithoutCancel(ctx), channelID, gen)
	})
}

func (s *Service) vmCollectDigit(ctx context.Context, vs *vmSession, digit string) error {
	// Barge-in: the first digit pressed during a prompt stops the prompt
	// and releases any staged audio before buffering the digit.
	if vs.playbackID != "" {
		s.vmStopPlayback(ctx, vs)
	}
	if vs.collectWaitingPrompt {
		vs.collectWaitingPrompt = false
		vs.collectDeadline = time.Now().Add(vs.collectTimeout)
	}
	if digit == vs.collectTerm {
		digits := vs.collectBuf
		vs.stopCollect()
		return s.vmDeliverEvent(ctx, vs, ports.MediaEvent{Kind: ports.MediaEventCollected, Digits: digits})
	}
	vs.collectBuf += digit
	if vs.collectMax > 0 && len(vs.collectBuf) >= vs.collectMax {
		digits := vs.collectBuf
		vs.stopCollect()
		return s.vmDeliverEvent(ctx, vs, ports.MediaEvent{Kind: ports.MediaEventCollected, Digits: digits})
	}
	nextWait := vs.collectInter
	if !vs.collectDeadline.IsZero() {
		if rem := time.Until(vs.collectDeadline); rem < nextWait {
			nextWait = rem
		}
	}
	s.armVMCollectTimer(ctx, vs, nextWait)
	return nil
}

func (s *Service) vmCollectTimeout(ctx context.Context, channelID string, gen uint64) {
	s.mu.Lock()
	vs, ok := s.voicemail[channelID]
	s.mu.Unlock()
	if !ok {
		return
	}
	defer s.lockCall(vs.callID)()
	if !vs.collecting || vs.collectGen != gen || vs.callerLeft || vs.ended {
		return
	}
	digits := vs.collectBuf
	vs.stopCollect()
	ev := ports.MediaEvent{Kind: ports.MediaEventTimeout}
	if digits != "" {
		ev = ports.MediaEvent{Kind: ports.MediaEventCollected, Digits: digits}
	}
	if err := s.vmDeliverEvent(ctx, vs, ev); err != nil {
		s.logger.Error("voicemail collect timeout step failed", "call_id", vs.callID, "error", err)
	}
}

func (s *Service) vmDeliverEvent(ctx context.Context, vs *vmSession, ev ports.MediaEvent) error {
	cmds, err := vs.session.On(ctx, ev)
	if err != nil {
		s.logger.Warn("voicemail step failed; ending call without announcing error",
			"call_id", vs.callID, "error", err)
		return s.endVoicemailSilently(ctx, vs, "voicemail_error")
	}
	return s.runVoicemailCommands(ctx, vs, cmds)
}

func (s *Service) voicemailPlaybackEnded(ctx context.Context, channelID, playbackID string, failed bool) (bool, error) {
	s.mu.Lock()
	vs, ok := s.voicemail[channelID]
	s.mu.Unlock()
	if !ok {
		return false, nil
	}
	defer s.lockCall(vs.callID)()
	if vs.ended || vs.callerLeft {
		vs.releaseStaged()
		return true, nil
	}
	if playbackID == "" || vs.playbackID != playbackID {
		return true, nil
	}
	vs.playbackID = ""
	vs.releaseStaged()

	// If Collect was armed while this prompt played, start the overall
	// timeout now that the prompt has finished.
	if vs.collecting && vs.collectWaitingPrompt {
		vs.collectWaitingPrompt = false
		vs.collectDeadline = time.Now().Add(vs.collectTimeout)
		s.armVMCollectTimer(ctx, vs, vs.collectTimeout)
	}

	evKind := ports.MediaEventPlaybackFinished
	if failed {
		evKind = ports.MediaEventPlaybackFailed
	}
	cmds, err := vs.session.On(ctx, ports.MediaEvent{Kind: evKind})
	if err != nil {
		s.logger.Warn("voicemail playback-finished step failed; ending call without announcing error",
			"call_id", vs.callID, "error", err)
		return true, s.endVoicemailSilently(ctx, vs, "voicemail_error")
	}
	return true, s.runVoicemailCommands(ctx, vs, cmds)
}

// RecordingFinished delivers an ARI RecordingFinished event to the waiting
// voicemail session, even if the caller already hung up (design D4, D6).
func (s *Service) RecordingFinished(ctx context.Context, name string, duration time.Duration, cause string) error {
	s.mu.Lock()
	vs, ok := s.vmRecordings[name]
	if ok {
		delete(s.vmRecordings, name)
	}
	s.mu.Unlock()
	if !ok {
		return nil
	}
	defer s.lockCall(vs.callID)()
	if vs.recordingName == name {
		vs.recordingName = ""
	}
	cmds, err := vs.session.On(ctx, ports.MediaEvent{
		Kind:     ports.MediaEventRecordingFinished,
		Name:     name,
		Duration: duration,
		Cause:    cause,
	})
	if err != nil {
		s.logger.Warn("voicemail recording-finished step failed; playing nothing to caller",
			"call_id", vs.callID, "error", err)
		if !vs.callerLeft && !vs.ended {
			return s.endVoicemailSilently(ctx, vs, "voicemail_error")
		}
		return nil
	}
	if vs.callerLeft || vs.ended {
		vs.releaseStaged()
		return nil
	}
	return s.runVoicemailCommands(ctx, vs, cmds)
}

// RecordingFailed delivers an ARI RecordingFailed event to the waiting
// voicemail session (design D4, D6).
func (s *Service) RecordingFailed(ctx context.Context, name, cause string) error {
	s.mu.Lock()
	vs, ok := s.vmRecordings[name]
	if ok {
		delete(s.vmRecordings, name)
	}
	s.mu.Unlock()
	if !ok {
		return nil
	}
	defer s.lockCall(vs.callID)()
	if vs.recordingName == name {
		vs.recordingName = ""
	}
	cmds, err := vs.session.On(ctx, ports.MediaEvent{
		Kind:  ports.MediaEventRecordingFailed,
		Name:  name,
		Cause: cause,
	})
	if err != nil {
		s.logger.Warn("voicemail recording-failed step failed; playing nothing to caller",
			"call_id", vs.callID, "error", err)
		if !vs.callerLeft && !vs.ended {
			return s.endVoicemailSilently(ctx, vs, "voicemail_error")
		}
		return nil
	}
	if vs.callerLeft || vs.ended {
		vs.releaseStaged()
		return nil
	}
	return s.runVoicemailCommands(ctx, vs, cmds)
}

func (s *Service) runVoicemailCommands(ctx context.Context, vs *vmSession, cmds []ports.MediaCommand) error {
	for _, cmd := range cmds {
		if vs.ended || vs.callerLeft {
			vs.releaseStaged()
			return nil
		}
		switch cmd.Kind {
		case ports.MediaCommandAnswer:
			if err := s.answerVoicemailCaller(ctx, vs); err != nil {
				return s.endVoicemailSilently(ctx, vs, "voicemail_error")
			}
		case ports.MediaCommandPlay:
			if err := s.vmPlay(ctx, vs, cmd.Media); err != nil {
				return err
			}
		case ports.MediaCommandPlayStored:
			if err := s.vmPlayStored(ctx, vs, cmd.StoreRef, cmd.Key); err != nil {
				return err
			}
		case ports.MediaCommandStopPlayback:
			s.vmStopPlayback(ctx, vs)
		case ports.MediaCommandCollect:
			s.vmStartCollect(ctx, vs, cmd)
		case ports.MediaCommandRecord:
			if err := s.vmRecord(ctx, vs, cmd); err != nil {
				return err
			}
		case ports.MediaCommandHangup:
			return s.vmHangup(ctx, vs, cmd.Reason, cmd.BusyTone)
		}
	}
	return nil
}

func (s *Service) answerVoicemailCaller(ctx context.Context, vs *vmSession) error {
	a, ok := s.arrivedOf(vs.callID)
	if !ok {
		return fmt.Errorf("answer voicemail caller for call %s: %w", vs.callID, ErrCallNotFound)
	}
	if a.answered {
		return nil
	}
	call := s.loadCallOrNil(vs.callID)
	if call == nil {
		return fmt.Errorf("answer voicemail caller for call %s: %w", vs.callID, ErrCallNotFound)
	}
	if err := s.mediaGateway.AnswerChannel(ctx, vs.callerRef); err != nil {
		return fmt.Errorf("answer voicemail caller: %w", err)
	}
	bridgeID, err := s.ensureBridge(ctx, vs.callID)
	if err != nil {
		return fmt.Errorf("ensure voicemail bridge: %w", err)
	}
	if err := s.mediaGateway.AddChannelToBridge(ctx, bridgeID, vs.callerRef); err != nil {
		return fmt.Errorf("add voicemail caller to bridge: %w", err)
	}
	connectEvents, err := call.ConnectParticipant(vs.callerParticipant, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("connect voicemail caller: %w", err)
	}
	if err := s.saveCall(ctx, call, connectEvents...); err != nil {
		return err
	}
	s.markArrivedAnswered(vs.callID)
	return nil
}

func (s *Service) vmPlay(ctx context.Context, vs *vmSession, media []string) error {
	// Release any previous staged file before starting a new playback.
	vs.releaseStaged()
	playbackID, err := s.mediaGateway.StartPlayback(ctx, vs.callerRef, media...)
	if err != nil {
		return s.vmFeedPlaybackFailed(ctx, vs)
	}
	vs.playbackID = playbackID
	return nil
}

func (s *Service) vmPlayStored(ctx context.Context, vs *vmSession, ref recordingstore.StoreRef, key recordingstore.Key) error {
	vs.releaseStaged()
	s.mu.Lock()
	stager := s.mediaStager
	s.mu.Unlock()
	if stager == nil {
		s.logger.Warn("voicemail PlayStored requested with no MediaStager wired", "call_id", vs.callID)
		return s.vmFeedPlaybackFailed(ctx, vs)
	}
	uri, release, err := stager.Stage(ctx, vs.tenantID, ref, key)
	if err != nil {
		// Design D4: never log staged file paths or storage keys above Debug.
		s.logger.Warn("voicemail MediaStager.Stage failed", "call_id", vs.callID)
		s.logger.Debug("voicemail MediaStager.Stage detail", "call_id", vs.callID, "error", err)
		return s.vmFeedPlaybackFailed(ctx, vs)
	}
	vs.releaseStage = release
	playbackID, err := s.mediaGateway.StartPlayback(ctx, vs.callerRef, uri)
	if err != nil {
		vs.releaseStaged()
		return s.vmFeedPlaybackFailed(ctx, vs)
	}
	vs.playbackID = playbackID
	return nil
}

func (s *Service) vmFeedPlaybackFailed(ctx context.Context, vs *vmSession) error {
	cmds, err := vs.session.On(ctx, ports.MediaEvent{Kind: ports.MediaEventPlaybackFailed})
	if err != nil {
		s.logger.Warn("voicemail playback-failed step failed; ending call silently",
			"call_id", vs.callID, "error", err)
		return s.endVoicemailSilently(ctx, vs, "voicemail_error")
	}
	return s.runVoicemailCommands(ctx, vs, cmds)
}

func (s *Service) vmStopPlayback(ctx context.Context, vs *vmSession) {
	if vs.playbackID != "" {
		_ = s.mediaGateway.StopPlayback(ctx, vs.callerRef, vs.playbackID)
		vs.playbackID = ""
	}
	vs.releaseStaged()
}

func (s *Service) vmRecord(ctx context.Context, vs *vmSession, cmd ports.MediaCommand) error {
	vs.releaseStaged()
	req := ports.RecordRequest{
		Name:               cmd.Name,
		Format:             "wav",
		MaxDurationSeconds: cmd.MaxSeconds,
		MaxSilenceSeconds:  cmd.MaxSilence,
		TerminateOn:        cmd.TerminateOn,
		IfExists:           "fail",
		Beep:               cmd.Beep,
	}
	s.mu.Lock()
	s.vmRecordings[cmd.Name] = vs
	s.mu.Unlock()
	vs.recordingName = cmd.Name

	if err := s.mediaGateway.StartRecording(ctx, vs.callerRef, req); err != nil {
		s.mu.Lock()
		delete(s.vmRecordings, cmd.Name)
		s.mu.Unlock()
		vs.recordingName = ""
		cmds, serr := vs.session.On(ctx, ports.MediaEvent{
			Kind:  ports.MediaEventRecordingFailed,
			Name:  cmd.Name,
			Cause: err.Error(),
		})
		if serr != nil {
			return s.endVoicemailSilently(ctx, vs, "voicemail_error")
		}
		return s.runVoicemailCommands(ctx, vs, cmds)
	}
	return nil
}

func (s *Service) vmHangup(ctx context.Context, vs *vmSession, reason string, busyTone bool) error {
	vs.ended = true
	vs.stopCollect()
	vs.releaseStaged()
	s.mu.Lock()
	delete(s.voicemail, string(vs.callerRef))
	s.mu.Unlock()

	call := s.loadCallOrNil(vs.callID)
	if call == nil {
		return nil
	}
	if reason == "" {
		reason = "normal"
	}
	if a, ok := s.arrivedOf(vs.callID); ok && !a.answered {
		s.dropBridge(ctx, vs.callID)
		cause := ports.RefusalUnreachable
		if busyTone {
			cause = ports.RefusalBusy
		}
		return s.refuseArrived(ctx, vs.callID, vs.callerRef, cause, reason)
	}
	if busyTone {
		return s.busyThenHangup(ctx, call, vs.callerRef, reason)
	}
	return s.terminateIVR(ctx, call, vs.callerRef, reason)
}

func (s *Service) endVoicemailSilently(ctx context.Context, vs *vmSession, reason string) error {
	return s.vmHangup(ctx, vs, reason, false)
}

// detachVoicemailOnTermination removes any voicemail session for callID
// from s.voicemail when the call terminates (e.g. caller hang-up),
// releasing staged audio immediately while leaving any in-flight
// vmRecordings entry intact so a delayed RecordingFinished still reaches
// the session (design D4, D6, D14). Called with s.mu held.
func (s *Service) detachVoicemailLocked(callID shareddomain.CallID) (*vmSession, func()) {
	for chID, vs := range s.voicemail {
		if vs.callID != callID {
			continue
		}
		delete(s.voicemail, chID)
		vs.callerLeft = true
		vs.stopCollect()
		rel := vs.releaseStage
		vs.releaseStage = nil
		if name := vs.recordingName; name != "" {
			// Prune vmRecordings after a bounded grace window so an engine
			// restart mid-recording cannot leak the map entry forever.
			time.AfterFunc(vmRecordingOrphanTTL, func() {
				s.mu.Lock()
				if cur, exists := s.vmRecordings[name]; exists && cur == vs {
					delete(s.vmRecordings, name)
				}
				s.mu.Unlock()
			})
		}
		return vs, rel
	}
	return nil, nil
}
