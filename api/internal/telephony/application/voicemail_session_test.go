package application_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

type scriptVMSession struct {
	mu       sync.Mutex
	start    []ports.MediaCommand
	startErr error
	onEvent  func(ev ports.MediaEvent) ([]ports.MediaCommand, error)
	events   []ports.MediaEvent
}

func (s *scriptVMSession) Start(_ context.Context) ([]ports.MediaCommand, error) {
	return s.start, s.startErr
}

func (s *scriptVMSession) On(_ context.Context, ev ports.MediaEvent) ([]ports.MediaCommand, error) {
	s.mu.Lock()
	s.events = append(s.events, ev)
	fn := s.onEvent
	s.mu.Unlock()
	if fn != nil {
		return fn(ev)
	}
	return nil, nil
}

func (s *scriptVMSession) Events() []ports.MediaEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ports.MediaEvent, len(s.events))
	copy(out, s.events)
	return out
}

type fakeStager struct {
	mu       sync.Mutex
	staged   int
	released int
	err      error
}

func (s *fakeStager) Stage(_ context.Context, _ shareddomain.TenantID, _ recordingstore.StoreRef, key recordingstore.Key) (string, func(), error) {
	s.mu.Lock()
	if s.err != nil {
		err := s.err
		s.mu.Unlock()
		return "", nil, err
	}
	s.staged++
	s.mu.Unlock()

	var once sync.Once
	return "sound:/var/lib/atsapbx/media-play/play-" + key.String(), func() {
		once.Do(func() {
			s.mu.Lock()
			s.released++
			s.mu.Unlock()
		})
	}, nil
}

func (s *fakeStager) Counts() (staged, released int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.staged, s.released
}

func newVoicemailTestRig(t *testing.T, vm ports.VoicemailSession) (*harness, *fakeStager, shareddomain.TenantID) {
	t.Helper()
	tenant := shareddomain.NewTenantID()
	h := arrivedHarness(&fakeInboundRouter{decision: ports.InboundDecision{
		Direction: domain.Inbound,
		Voicemail: vm,
	}})
	h.mediaGW.numberPlaybacks = true
	stager := &fakeStager{}
	h.svc.SetMediaStager(stager)
	return h, stager, tenant
}

func TestVoicemailRunner_AnswerPlayRecordDeliversRecordingFinished(t *testing.T) {
	var recFinished ports.MediaEvent
	vm := &scriptVMSession{
		start: []ports.MediaCommand{
			{Kind: ports.MediaCommandAnswer},
			{Kind: ports.MediaCommandPlay, Media: []string{"sound:vm-theperson", "sound:vm-isunavail"}},
		},
	}
	vm.onEvent = func(ev ports.MediaEvent) ([]ports.MediaCommand, error) {
		switch ev.Kind {
		case ports.MediaEventPlaybackFinished:
			if len(vm.events) == 1 {
				return []ports.MediaCommand{{Kind: ports.MediaCommandPlay, Media: []string{"sound:beep"}}}, nil
			}
			return []ports.MediaCommand{{
				Kind:        ports.MediaCommandRecord,
				Name:        "vm-rec-001",
				MaxSeconds:  180,
				MaxSilence:  10,
				TerminateOn: "#",
			}}, nil
		case ports.MediaEventRecordingFinished:
			recFinished = ev
			return []ports.MediaCommand{{Kind: ports.MediaCommandHangup, Reason: "voicemail_stored"}}, nil
		}
		return nil, nil
	}

	h, _, tenant := newVoicemailTestRig(t, vm)
	ctx := context.Background()

	require.NoError(t, h.svc.CallArrived(ctx, tenant.String(), "trunk-1", "", "+2371001", "+2376000", "ch-vm-1"))
	require.Len(t, h.mediaGW.answeredChans, 1)
	require.Len(t, h.mediaGW.playbackMedia(), 1)
	assert.Equal(t, []string{"sound:vm-theperson", "sound:vm-isunavail"}, h.mediaGW.playbackMedia()[0])

	// Greeting finishes -> beep plays.
	require.NoError(t, h.svc.IVRPlaybackFinished(ctx, "ch-vm-1", "pb-1"))
	require.Len(t, h.mediaGW.playbackMedia(), 2)
	assert.Equal(t, []string{"sound:beep"}, h.mediaGW.playbackMedia()[1])

	// Beep finishes -> recording starts.
	require.NoError(t, h.svc.IVRPlaybackFinished(ctx, "ch-vm-1", "pb-2"))
	require.Len(t, h.mediaGW.recorded, 1)
	assert.Equal(t, "vm-rec-001", h.mediaGW.recorded[0].Name)
	assert.Equal(t, 180, h.mediaGW.recorded[0].MaxDurationSeconds)
	assert.Equal(t, 10, h.mediaGW.recorded[0].MaxSilenceSeconds)
	assert.Equal(t, "#", h.mediaGW.recorded[0].TerminateOn)

	// Recording finishes -> delivered to session -> hangs up.
	require.NoError(t, h.svc.RecordingFinished(ctx, "vm-rec-001", 5*time.Second, "dtmf"))
	assert.Equal(t, ports.MediaEventRecordingFinished, recFinished.Kind)
	assert.Equal(t, "vm-rec-001", recFinished.Name)
	assert.Equal(t, 5*time.Second, recFinished.Duration)
	require.Len(t, h.mediaGW.destroyedChans, 1)

	call := lastSavedCall(t, h)
	assert.Equal(t, domain.CallTerminated, call.State)
	assert.Equal(t, "voicemail_stored", call.TerminationReason)
}

func TestVoicemailRunner_StopPlaybackOnDigit(t *testing.T) {
	vm := &scriptVMSession{
		start: []ports.MediaCommand{
			{Kind: ports.MediaCommandAnswer},
			{Kind: ports.MediaCommandPlay, Media: []string{"sound:vm-unavail"}},
		},
		onEvent: func(ev ports.MediaEvent) ([]ports.MediaCommand, error) {
			if ev.Kind == ports.MediaEventDigit && ev.Digit == "#" {
				return []ports.MediaCommand{
					{Kind: ports.MediaCommandStopPlayback},
					{Kind: ports.MediaCommandPlay, Media: []string{"sound:beep"}},
				}, nil
			}
			return nil, nil
		},
	}

	h, _, tenant := newVoicemailTestRig(t, vm)
	ctx := context.Background()

	require.NoError(t, h.svc.CallArrived(ctx, tenant.String(), "trunk-1", "", "+2371001", "+2376000", "ch-vm-2"))
	require.NoError(t, h.svc.IVRDigit(ctx, "ch-vm-2", "#"))

	assert.Equal(t, []string{"pb-1"}, h.mediaGW.stoppedPlaybacks)
	require.Len(t, h.mediaGW.playbackMedia(), 2)
	assert.Equal(t, []string{"sound:beep"}, h.mediaGW.playbackMedia()[1])
}

func TestVoicemailRunner_HangupDuringGreetingNeverRecords(t *testing.T) {
	vm := &scriptVMSession{
		start: []ports.MediaCommand{
			{Kind: ports.MediaCommandAnswer},
			{Kind: ports.MediaCommandPlay, Media: []string{"sound:vm-unavail"}},
		},
	}

	h, _, tenant := newVoicemailTestRig(t, vm)
	ctx := context.Background()

	require.NoError(t, h.svc.CallArrived(ctx, tenant.String(), "trunk-1", "", "+2371001", "+2376000", "ch-vm-3"))
	call := lastSavedCall(t, h)

	// Caller hangs up during greeting.
	require.NoError(t, h.svc.ParticipantLeft(ctx, tenant.String(), call.ID.String(), call.Participants[0].ID.String()))
	assert.Empty(t, h.mediaGW.recorded)

	evs := vm.Events()
	require.Len(t, evs, 1)
	assert.Equal(t, ports.MediaEventCallerLeft, evs[0].Kind)

	// Late PlaybackFinished after hang-up must not start recording.
	require.NoError(t, h.svc.IVRPlaybackFinished(ctx, "ch-vm-3", "pb-1"))
	assert.Empty(t, h.mediaGW.recorded)
}

func TestVoicemailRunner_RecordingFinishedAtMaxHangsUp(t *testing.T) {
	vm := &scriptVMSession{
		start: []ports.MediaCommand{
			{Kind: ports.MediaCommandAnswer},
			{Kind: ports.MediaCommandRecord, Name: "vm-max-1", MaxSeconds: 10, MaxSilence: 10, TerminateOn: "#"},
		},
		onEvent: func(ev ports.MediaEvent) ([]ports.MediaCommand, error) {
			if ev.Kind == ports.MediaEventRecordingFinished {
				return []ports.MediaCommand{{Kind: ports.MediaCommandHangup, Reason: "voicemail_stored"}}, nil
			}
			return nil, nil
		},
	}

	h, _, tenant := newVoicemailTestRig(t, vm)
	ctx := context.Background()

	require.NoError(t, h.svc.CallArrived(ctx, tenant.String(), "trunk-1", "", "+2371001", "+2376000", "ch-vm-4"))
	require.NoError(t, h.svc.RecordingFinished(ctx, "vm-max-1", 10*time.Second, "max_duration"))

	require.Len(t, h.mediaGW.destroyedChans, 1)
	call := lastSavedCall(t, h)
	assert.Equal(t, domain.CallTerminated, call.State)
}

func TestVoicemailRunner_RecordingFinishedAfterHangupStillDelivered(t *testing.T) {
	vm := &scriptVMSession{
		start: []ports.MediaCommand{
			{Kind: ports.MediaCommandAnswer},
			{Kind: ports.MediaCommandRecord, Name: "vm-hangup-1", MaxSeconds: 60, MaxSilence: 10, TerminateOn: "#"},
		},
	}

	h, _, tenant := newVoicemailTestRig(t, vm)
	ctx := context.Background()

	require.NoError(t, h.svc.CallArrived(ctx, tenant.String(), "trunk-1", "", "+2371001", "+2376000", "ch-vm-5"))
	call := lastSavedCall(t, h)

	// Caller hangs up mid-recording -> CallerLeft delivered, vmRecordings kept.
	require.NoError(t, h.svc.ParticipantLeft(ctx, tenant.String(), call.ID.String(), call.Participants[0].ID.String()))

	// Delayed RecordingFinished arrives from ARI after hang-up -> MUST still be delivered.
	require.NoError(t, h.svc.RecordingFinished(ctx, "vm-hangup-1", 4*time.Second, "hangup"))

	evs := vm.Events()
	require.Len(t, evs, 2)
	assert.Equal(t, ports.MediaEventCallerLeft, evs[0].Kind)
	assert.Equal(t, ports.MediaEventRecordingFinished, evs[1].Kind)
	assert.Equal(t, "vm-hangup-1", evs[1].Name)
	assert.Equal(t, 4*time.Second, evs[1].Duration)
}

func TestVoicemailRunner_StoreErrorStillPlaysNothingToCaller(t *testing.T) {
	vm := &scriptVMSession{
		start: []ports.MediaCommand{
			{Kind: ports.MediaCommandAnswer},
			{Kind: ports.MediaCommandRecord, Name: "vm-store-err", MaxSeconds: 60, MaxSilence: 10, TerminateOn: "#"},
		},
		onEvent: func(ev ports.MediaEvent) ([]ports.MediaCommand, error) {
			if ev.Kind == ports.MediaEventRecordingFinished {
				return nil, errors.New("recording storage unavailable")
			}
			return nil, nil
		},
	}

	h, _, tenant := newVoicemailTestRig(t, vm)
	ctx := context.Background()

	require.NoError(t, h.svc.CallArrived(ctx, tenant.String(), "trunk-1", "", "+2371001", "+2376000", "ch-vm-6"))
	require.NoError(t, h.svc.RecordingFinished(ctx, "vm-store-err", 5*time.Second, "dtmf"))

	// Storage error is never announced to the caller; call ends cleanly.
	assert.Empty(t, h.mediaGW.playbackMedia())
	require.Len(t, h.mediaGW.destroyedChans, 1)
}

func TestVoicemailRunner_StagedFileReleasedOnEveryEnding(t *testing.T) {
	key := recordingstore.VoicemailMessageKey(shareddomain.NewTenantID(), uuid.New(), uuid.New())

	t.Run("playback-finished", func(t *testing.T) {
		vm := &scriptVMSession{
			start: []ports.MediaCommand{
				{Kind: ports.MediaCommandAnswer},
				{Kind: ports.MediaCommandPlayStored, StoreRef: recordingstore.PlatformLocal, Key: key},
			},
		}
		h, stager, tenant := newVoicemailTestRig(t, vm)
		require.NoError(t, h.svc.CallArrived(context.Background(), tenant.String(), "trunk-1", "", "+2371001", "+2376000", "ch-stage-1"))
		staged, released := stager.Counts()
		assert.Equal(t, 1, staged)
		assert.Equal(t, 0, released)

		require.NoError(t, h.svc.IVRPlaybackFinished(context.Background(), "ch-stage-1", "pb-1"))
		staged, released = stager.Counts()
		assert.Equal(t, 1, staged)
		assert.Equal(t, 1, released)
	})

	t.Run("stop-on-digit-7", func(t *testing.T) {
		vm := &scriptVMSession{
			start: []ports.MediaCommand{
				{Kind: ports.MediaCommandAnswer},
				{Kind: ports.MediaCommandPlayStored, StoreRef: recordingstore.PlatformLocal, Key: key},
			},
			onEvent: func(ev ports.MediaEvent) ([]ports.MediaCommand, error) {
				if ev.Kind == ports.MediaEventDigit && ev.Digit == "7" {
					return []ports.MediaCommand{{Kind: ports.MediaCommandStopPlayback}}, nil
				}
				return nil, nil
			},
		}
		h, stager, tenant := newVoicemailTestRig(t, vm)
		require.NoError(t, h.svc.CallArrived(context.Background(), tenant.String(), "trunk-1", "", "+2371001", "+2376000", "ch-stage-2"))
		require.NoError(t, h.svc.IVRDigit(context.Background(), "ch-stage-2", "7"))
		assert.Equal(t, []string{"pb-1"}, h.mediaGW.stoppedPlaybacks)
		staged, released := stager.Counts()
		assert.Equal(t, 1, staged)
		assert.Equal(t, 1, released)
	})

	t.Run("caller-left", func(t *testing.T) {
		vm := &scriptVMSession{
			start: []ports.MediaCommand{
				{Kind: ports.MediaCommandAnswer},
				{Kind: ports.MediaCommandPlayStored, StoreRef: recordingstore.PlatformLocal, Key: key},
			},
		}
		h, stager, tenant := newVoicemailTestRig(t, vm)
		require.NoError(t, h.svc.CallArrived(context.Background(), tenant.String(), "trunk-1", "", "+2371001", "+2376000", "ch-stage-3"))
		call := lastSavedCall(t, h)
		require.NoError(t, h.svc.ParticipantLeft(context.Background(), tenant.String(), call.ID.String(), call.Participants[0].ID.String()))
		staged, released := stager.Counts()
		assert.Equal(t, 1, staged)
		assert.Equal(t, 1, released)
	})

	t.Run("hangup-command", func(t *testing.T) {
		vm := &scriptVMSession{
			start: []ports.MediaCommand{
				{Kind: ports.MediaCommandAnswer},
				{Kind: ports.MediaCommandPlayStored, StoreRef: recordingstore.PlatformLocal, Key: key},
				{Kind: ports.MediaCommandHangup, Reason: "normal"},
			},
		}
		h, stager, tenant := newVoicemailTestRig(t, vm)
		require.NoError(t, h.svc.CallArrived(context.Background(), tenant.String(), "trunk-1", "", "+2371001", "+2376000", "ch-stage-4"))
		staged, released := stager.Counts()
		assert.Equal(t, 1, staged)
		assert.Equal(t, 1, released)
	})
}

type stubUnavailableVoicemailFlow struct {
	answered bool
}

func (f *stubUnavailableVoicemailFlow) Entry() string { return "entry" }

func (f *stubUnavailableVoicemailFlow) Step(node string, attempts int, _ ports.IVREvent, _ time.Time) (string, int, []ports.IVRCommand) {
	var cmds []ports.IVRCommand
	if f.answered {
		cmds = append(cmds, ports.IVRCommand{Kind: ports.IVRCommandAnswer})
	}
	cmds = append(cmds, ports.IVRCommand{Kind: ports.IVRCommandRoute, Target: ports.IVRTarget{Kind: "voicemail", Ref: `{"mailbox_id":"00000000-0000-0000-0000-000000000001"}`}})
	return node, attempts, cmds
}

func (f *stubUnavailableVoicemailFlow) Resolve(_ context.Context, _ ports.IVRTarget) (ports.IVRResolution, error) {
	return ports.IVRResolution{Refused: "voicemail_unavailable"}, nil
}

func TestVoicemailRunner_RefusedAfterAnswerBusyToneThenHangup(t *testing.T) {
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(&stubUnavailableVoicemailFlow{answered: true})})
	h.mediaGW.numberPlaybacks = true
	h.svc.SetQueueBusyTone(10 * time.Millisecond)

	require.NoError(t, h.svc.CallArrived(context.Background(), shareddomain.NewTenantID().String(), "trunk-1", "", "+2371001", "+2376000", "ch-unavail-1"))
	require.Len(t, h.mediaGW.answeredChans, 1)
	require.NotEmpty(t, h.mediaGW.playbackMedia(), "busy tone must play after answer")

	require.Eventually(t, func() bool {
		return h.mediaGW.released("ch-unavail-1")
	}, time.Second, 5*time.Millisecond)

	require.Eventually(t, func() bool {
		h.callStore.mu.Lock()
		defer h.callStore.mu.Unlock()
		for _, c := range h.callStore.calls {
			if c.State == domain.CallTerminated && c.TerminationReason == "voicemail_unavailable" {
				return true
			}
		}
		return false
	}, time.Second, 5*time.Millisecond)
}

func TestVoicemailRunner_CollectTerminatorInterDigitAndTimeout(t *testing.T) {
	t.Run("hash-terminator", func(t *testing.T) {
		vm := &scriptVMSession{
			start: []ports.MediaCommand{
				{Kind: ports.MediaCommandAnswer},
				{Kind: ports.MediaCommandCollect, MaxDigits: 10, Terminator: "#", InterDigit: time.Minute, Timeout: time.Minute},
			},
		}
		h, _, tenant := newVoicemailTestRig(t, vm)
		ctx := context.Background()
		require.NoError(t, h.svc.CallArrived(ctx, tenant.String(), "trunk-1", "", "*97", "1001", "ch-col-1"))
		for _, d := range []string{"4", "8", "2", "9", "#"} {
			require.NoError(t, h.svc.IVRDigit(ctx, "ch-col-1", d))
		}
		evs := vm.Events()
		require.Len(t, evs, 1)
		assert.Equal(t, ports.MediaEventCollected, evs[0].Kind)
		assert.Equal(t, "4829", evs[0].Digits)
	})

	t.Run("max-digits", func(t *testing.T) {
		vm := &scriptVMSession{
			start: []ports.MediaCommand{
				{Kind: ports.MediaCommandAnswer},
				{Kind: ports.MediaCommandCollect, MaxDigits: 4, Terminator: "#", InterDigit: time.Minute, Timeout: time.Minute},
			},
		}
		h, _, tenant := newVoicemailTestRig(t, vm)
		ctx := context.Background()
		require.NoError(t, h.svc.CallArrived(ctx, tenant.String(), "trunk-1", "", "*97", "1001", "ch-col-2"))
		for _, d := range []string{"1", "3", "5", "7"} {
			require.NoError(t, h.svc.IVRDigit(ctx, "ch-col-2", d))
		}
		evs := vm.Events()
		require.Len(t, evs, 1)
		assert.Equal(t, ports.MediaEventCollected, evs[0].Kind)
		assert.Equal(t, "1357", evs[0].Digits)
	})

	t.Run("inter-digit-timeout-delivers-collected", func(t *testing.T) {
		vm := &scriptVMSession{
			start: []ports.MediaCommand{
				{Kind: ports.MediaCommandAnswer},
				{Kind: ports.MediaCommandCollect, MaxDigits: 10, Terminator: "#", InterDigit: 25 * time.Millisecond, Timeout: time.Minute},
			},
		}
		h, _, tenant := newVoicemailTestRig(t, vm)
		ctx := context.Background()
		require.NoError(t, h.svc.CallArrived(ctx, tenant.String(), "trunk-1", "", "*98", "1002", "ch-col-3"))
		require.NoError(t, h.svc.IVRDigit(ctx, "ch-col-3", "1"))
		require.NoError(t, h.svc.IVRDigit(ctx, "ch-col-3", "0"))
		require.NoError(t, h.svc.IVRDigit(ctx, "ch-col-3", "0"))
		require.NoError(t, h.svc.IVRDigit(ctx, "ch-col-3", "1"))

		require.Eventually(t, func() bool {
			return len(vm.Events()) == 1
		}, time.Second, 5*time.Millisecond)
		evs := vm.Events()
		assert.Equal(t, ports.MediaEventCollected, evs[0].Kind)
		assert.Equal(t, "1001", evs[0].Digits)
	})

	t.Run("overall-timeout-with-no-digits", func(t *testing.T) {
		vm := &scriptVMSession{
			start: []ports.MediaCommand{
				{Kind: ports.MediaCommandAnswer},
				{Kind: ports.MediaCommandCollect, MaxDigits: 10, Terminator: "#", InterDigit: 20 * time.Millisecond, Timeout: 30 * time.Millisecond},
			},
		}
		h, _, tenant := newVoicemailTestRig(t, vm)
		ctx := context.Background()
		require.NoError(t, h.svc.CallArrived(ctx, tenant.String(), "trunk-1", "", "*97", "1001", "ch-col-4"))

		require.Eventually(t, func() bool {
			return len(vm.Events()) == 1
		}, time.Second, 5*time.Millisecond)
		evs := vm.Events()
		assert.Equal(t, ports.MediaEventTimeout, evs[0].Kind)
	})
}

func TestVoicemailRunner_PlayStoredReleasedOnNextHashAndDigitStop(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	key1 := recordingstore.VoicemailMessageKey(tenant, uuid.New(), uuid.New())
	key2 := recordingstore.VoicemailMessageKey(tenant, uuid.New(), uuid.New())

	vm := &scriptVMSession{
		start: []ports.MediaCommand{
			{Kind: ports.MediaCommandAnswer},
			{Kind: ports.MediaCommandPlayStored, StoreRef: recordingstore.PlatformLocal, Key: key1},
		},
		onEvent: func(ev ports.MediaEvent) ([]ports.MediaCommand, error) {
			if ev.Kind == ports.MediaEventDigit {
				switch ev.Digit {
				case "5":
					// Session chooses not to stop playback on an ignored key.
					return nil, nil
				case "6":
					// Next message: stop current and play second stored message.
					return []ports.MediaCommand{
						{Kind: ports.MediaCommandStopPlayback},
						{Kind: ports.MediaCommandPlayStored, StoreRef: recordingstore.PlatformLocal, Key: key2},
					}, nil
				case "#":
					return []ports.MediaCommand{
						{Kind: ports.MediaCommandStopPlayback},
						{Kind: ports.MediaCommandHangup, Reason: "normal"},
					}, nil
				}
			}
			return nil, nil
		},
	}

	h, stager, tID := newVoicemailTestRig(t, vm)
	ctx := context.Background()
	require.NoError(t, h.svc.CallArrived(ctx, tID.String(), "trunk-1", "", "*97", "1001", "ch-nav-1"))

	// Digit "5" does not stop playback unless the session asks.
	require.NoError(t, h.svc.IVRDigit(ctx, "ch-nav-1", "5"))
	assert.Empty(t, h.mediaGW.stoppedPlaybacks)
	staged, released := stager.Counts()
	assert.Equal(t, 1, staged)
	assert.Equal(t, 0, released)

	// Digit "6" stops key1 (releasing its staged file) and stages key2.
	require.NoError(t, h.svc.IVRDigit(ctx, "ch-nav-1", "6"))
	assert.Equal(t, []string{"pb-1"}, h.mediaGW.stoppedPlaybacks)
	staged, released = stager.Counts()
	assert.Equal(t, 2, staged)
	assert.Equal(t, 1, released)

	// Digit "#" stops key2 and hangs up (releasing key2's staged file).
	require.NoError(t, h.svc.IVRDigit(ctx, "ch-nav-1", "#"))
	assert.Equal(t, []string{"pb-1", "pb-2"}, h.mediaGW.stoppedPlaybacks)
	staged, released = stager.Counts()
	assert.Equal(t, 2, staged)
	assert.Equal(t, 2, released)
}

func TestVoicemailRunner_PlayStoredFailedDeliversPlaybackFailedAndReleases(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	key := recordingstore.VoicemailMessageKey(tenant, uuid.New(), uuid.New())

	vm := &scriptVMSession{
		start: []ports.MediaCommand{
			{Kind: ports.MediaCommandAnswer},
			{Kind: ports.MediaCommandPlayStored, StoreRef: recordingstore.PlatformLocal, Key: key},
		},
	}
	h, stager, tID := newVoicemailTestRig(t, vm)
	ctx := context.Background()
	require.NoError(t, h.svc.CallArrived(ctx, tID.String(), "trunk-1", "", "*97", "1001", "ch-fail-pb"))

	// Engine reports PlaybackFinished with state "failed" (SPIKE-V1): must
	// deliver MediaEventPlaybackFailed (not Finished) and release the staged file.
	require.NoError(t, h.svc.IVRPlaybackFailed(ctx, "ch-fail-pb", "pb-1"))

	evs := vm.Events()
	require.Len(t, evs, 1)
	assert.Equal(t, ports.MediaEventPlaybackFailed, evs[0].Kind)
	staged, released := stager.Counts()
	assert.Equal(t, 1, staged)
	assert.Equal(t, 1, released)
}

func TestVoicemailRunner_CollectBargeInStopsPromptAndCollects(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	key := recordingstore.VoicemailMessageKey(tenant, uuid.New(), uuid.New())

	vm := &scriptVMSession{
		start: []ports.MediaCommand{
			{Kind: ports.MediaCommandAnswer},
			{Kind: ports.MediaCommandPlayStored, StoreRef: recordingstore.PlatformLocal, Key: key},
			{Kind: ports.MediaCommandCollect, MaxDigits: 4, Terminator: "#", InterDigit: time.Minute, Timeout: time.Minute},
		},
	}
	h, stager, tID := newVoicemailTestRig(t, vm)
	ctx := context.Background()
	require.NoError(t, h.svc.CallArrived(ctx, tID.String(), "trunk-1", "", "*97", "1001", "ch-barge-1"))

	// Caller enters first digit while prompt is still playing: prompt stops,
	// staged audio is released, and all digits are collected.
	require.NoError(t, h.svc.IVRDigit(ctx, "ch-barge-1", "4"))
	assert.Equal(t, []string{"pb-1"}, h.mediaGW.stoppedPlaybacks)
	staged, released := stager.Counts()
	assert.Equal(t, 1, staged)
	assert.Equal(t, 1, released)

	for _, d := range []string{"8", "2", "9"} {
		require.NoError(t, h.svc.IVRDigit(ctx, "ch-barge-1", d))
	}
	evs := vm.Events()
	require.Len(t, evs, 1)
	assert.Equal(t, ports.MediaEventCollected, evs[0].Kind)
	assert.Equal(t, "4829", evs[0].Digits)
}

func TestVoicemailRunner_CollectTimeoutCountsFromPromptEnd(t *testing.T) {
	vm := &scriptVMSession{
		start: []ports.MediaCommand{
			{Kind: ports.MediaCommandAnswer},
			{Kind: ports.MediaCommandPlay, Media: []string{"sound:vm-password"}},
			{Kind: ports.MediaCommandCollect, MaxDigits: 10, Terminator: "#", InterDigit: 20 * time.Millisecond, Timeout: 40 * time.Millisecond},
		},
	}
	h, _, tenant := newVoicemailTestRig(t, vm)
	ctx := context.Background()
	require.NoError(t, h.svc.CallArrived(ctx, tenant.String(), "trunk-1", "", "*97", "1001", "ch-defer-1"))

	// Wait longer than the 40 ms collect timeout while the prompt is still
	// playing: must NOT time out before PlaybackFinished arrives.
	time.Sleep(80 * time.Millisecond)
	assert.Empty(t, vm.Events(), "collect timeout must not fire while prompt is still playing")

	// Prompt finishes: timeout now counts from here and fires MediaEventTimeout.
	require.NoError(t, h.svc.IVRPlaybackFinished(ctx, "ch-defer-1", "pb-1"))
	require.Eventually(t, func() bool {
		for _, ev := range vm.Events() {
			if ev.Kind == ports.MediaEventTimeout {
				return true
			}
		}
		return false
	}, time.Second, 5*time.Millisecond)
}
