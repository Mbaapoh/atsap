package application_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

// pbx-voicemail task 3.5 (design D3; coverage.md): no-answer fallback from
// extension calls (direct DID, desk phone, and IVR extension destination)
// into InboundRouter.Continue and voicemail deposit.

func noAnswerDecision(target ports.IVRTarget) ports.InboundDecision {
	return ports.InboundDecision{
		DestinationURI: "PJSIP/e_1001",
		Direction:      domain.Inbound,
		CallerName:     "Alice Caller",
		NoAnswer:       &target,
		RingSeconds:    20,
	}
}

// coverage.md: "No answer reaches the mailbox" (U, 3.5).
func TestNoAnswerFallback_TimeoutContinuesToVoicemailUnavailable(t *testing.T) {
	target := ports.IVRTarget{Kind: "voicemail", Ref: `{"mailbox_id":"mb-1001"}`}
	vm := &scriptVMSession{
		start: []ports.MediaCommand{
			{Kind: ports.MediaCommandAnswer},
			{Kind: ports.MediaCommandPlay, Media: []string{"sound:vm-theperson", "sound:vm-isunavail"}},
		},
	}
	router := &fakeInboundRouter{
		decision:    noAnswerDecision(target),
		continueRes: ports.IVRResolution{Voicemail: vm},
	}
	h := arrivedHarness(router)
	h.mediaGW.numberPlaybacks = true
	tenant := shareddomain.NewTenantID()

	require.NoError(t, h.svc.CallArrived(context.Background(), tenant.String(), "tr_1", "", "1001", "+15550001", "chan-in-1"))
	call := lastSavedCall(t, h)

	// Originate used RingSeconds = 20 and caller is not yet answered.
	require.Len(t, h.mediaGW.originated(), 1)
	assert.Equal(t, 20, h.mediaGW.originated()[0].TimeoutSeconds)
	assert.Empty(t, h.mediaGW.answeredChans, "caller stays unanswered while destination rings")

	// Alerting times out: destination leg leaves with no_answer cause.
	destID := call.Participants[1].ID
	require.NoError(t, h.svc.ParticipantLeftWithCause(context.Background(), tenant.String(), call.ID.String(), destID.String(), "no_answer"))

	// InboundRouter.Continue was invoked with the fallback target and no_answer cause.
	require.Len(t, router.continueReqs, 1)
	assert.Equal(t, tenant, router.continueReqs[0].TenantID)
	assert.Equal(t, call.ID, router.continueReqs[0].CallID)
	assert.Equal(t, "+15550001", router.continueReqs[0].CallerNumber)
	assert.Equal(t, "Alice Caller", router.continueReqs[0].CallerName)
	assert.Equal(t, target, router.continueReqs[0].Target)
	assert.Equal(t, ports.ContinueCauseNoAnswer, router.continueReqs[0].Cause)

	// Voicemail session answered the caller and started playing the unavailable greeting.
	assert.Equal(t, []ports.ChannelRef{"chan-in-1"}, h.mediaGW.answeredChans)
	require.Len(t, h.mediaGW.playbacks, 1)
	assert.Equal(t, []string{"sound:vm-theperson", "sound:vm-isunavail"}, h.mediaGW.playbacks[0])
	assert.Empty(t, h.mediaGW.rejectedChans)
}

// coverage.md: "A busy extension reaches the mailbox with the busy greeting" (U, 3.5).
func TestNoAnswerFallback_Busy486UsesBusyGreeting(t *testing.T) {
	target := ports.IVRTarget{Kind: "voicemail", Ref: `{"mailbox_id":"mb-1001"}`}
	busyVM := &scriptVMSession{
		start: []ports.MediaCommand{
			{Kind: ports.MediaCommandAnswer},
			{Kind: ports.MediaCommandPlay, Media: []string{"sound:vm-isonphone"}},
		},
	}
	router := &fakeInboundRouter{
		decision: noAnswerDecision(target),
		continueFn: func(req ports.ContinueRequest) (ports.IVRResolution, error) {
			if req.Cause == ports.ContinueCauseBusy {
				return ports.IVRResolution{Voicemail: busyVM}, nil
			}
			return ports.IVRResolution{Refused: "unexpected_cause"}, nil
		},
	}
	h := arrivedHarness(router)
	h.mediaGW.numberPlaybacks = true
	tenant := shareddomain.NewTenantID()

	require.NoError(t, h.svc.CallArrived(context.Background(), tenant.String(), "tr_1", "", "1001", "+15550002", "chan-in-busy"))
	call := lastSavedCall(t, h)
	destID := call.Participants[1].ID

	// Destination rejects with SIP 486 (busy).
	require.NoError(t, h.svc.ParticipantLeftWithCause(context.Background(), tenant.String(), call.ID.String(), destID.String(), "busy"))

	require.Len(t, router.continueReqs, 1)
	assert.Equal(t, ports.ContinueCauseBusy, router.continueReqs[0].Cause)
	require.Len(t, h.mediaGW.playbacks, 1)
	assert.Equal(t, []string{"sound:vm-isonphone"}, h.mediaGW.playbacks[0])
}

// coverage.md: "An extension with no phone registered reaches the mailbox at once" (U, 3.5).
func TestNoAnswerFallback_UnreachableGoesStraightToVoicemail(t *testing.T) {
	t.Run("originate error continues immediately", func(t *testing.T) {
		target := ports.IVRTarget{Kind: "voicemail", Ref: `{"mailbox_id":"mb-1001"}`}
		vm := &scriptVMSession{
			start: []ports.MediaCommand{
				{Kind: ports.MediaCommandAnswer},
				{Kind: ports.MediaCommandPlay, Media: []string{"sound:vm-isunavail"}},
			},
		}
		router := &fakeInboundRouter{
			decision:    noAnswerDecision(target),
			continueRes: ports.IVRResolution{Voicemail: vm},
		}
		h := arrivedHarness(router)
		h.mediaGW.failOriginate = errors.New("480 temporarily unavailable")
		h.mediaGW.numberPlaybacks = true
		tenant := shareddomain.NewTenantID()

		require.NoError(t, h.svc.CallArrived(context.Background(), tenant.String(), "tr_1", "", "1001", "+15550003", "chan-in-480"))

		require.Len(t, router.continueReqs, 1)
		assert.Equal(t, ports.ContinueCauseUnreachable, router.continueReqs[0].Cause)
		assert.Empty(t, h.mediaGW.rejectedChans, "caller goes to voicemail, not 480 refusal")
		assert.Equal(t, []ports.ChannelRef{"chan-in-480"}, h.mediaGW.answeredChans)
		require.Len(t, h.mediaGW.playbacks, 1)
		assert.Equal(t, []string{"sound:vm-isunavail"}, h.mediaGW.playbacks[0])
	})

	t.Run("destroyed with unreachable cause continues immediately", func(t *testing.T) {
		target := ports.IVRTarget{Kind: "voicemail", Ref: `{"mailbox_id":"mb-1001"}`}
		vm := &scriptVMSession{
			start: []ports.MediaCommand{
				{Kind: ports.MediaCommandAnswer},
				{Kind: ports.MediaCommandPlay, Media: []string{"sound:vm-isunavail"}},
			},
		}
		router := &fakeInboundRouter{
			decision:    noAnswerDecision(target),
			continueRes: ports.IVRResolution{Voicemail: vm},
		}
		h := arrivedHarness(router)
		h.mediaGW.numberPlaybacks = true
		tenant := shareddomain.NewTenantID()

		require.NoError(t, h.svc.CallArrived(context.Background(), tenant.String(), "tr_1", "", "1001", "+15550004", "chan-in-480b"))
		call := lastSavedCall(t, h)
		destID := call.Participants[1].ID

		require.NoError(t, h.svc.ParticipantLeftWithCause(context.Background(), tenant.String(), call.ID.String(), destID.String(), "unreachable"))
		require.Len(t, router.continueReqs, 1)
		assert.Equal(t, ports.ContinueCauseUnreachable, router.continueReqs[0].Cause)
		assert.Equal(t, []ports.ChannelRef{"chan-in-480b"}, h.mediaGW.answeredChans)
	})

	t.Run("mailbox disabled before continue refuses 480 before answer", func(t *testing.T) {
		target := ports.IVRTarget{Kind: "voicemail", Ref: `{"mailbox_id":"mb-1001"}`}
		router := &fakeInboundRouter{
			decision:    noAnswerDecision(target),
			continueRes: ports.IVRResolution{Refused: "voicemail_unavailable"},
		}
		h := arrivedHarness(router)
		h.mediaGW.failOriginate = errors.New("480 temporarily unavailable")
		tenant := shareddomain.NewTenantID()

		require.NoError(t, h.svc.CallArrived(context.Background(), tenant.String(), "tr_1", "", "1001", "+15550005", "chan-in-unavail"))
		require.Len(t, h.mediaGW.rejectedChans, 1)
		assert.Equal(t, ports.RefusalUnreachable, h.mediaGW.rejectedChans[0].cause)
		assert.Empty(t, h.mediaGW.answeredChans)
	})
}

type answeredExtFlow struct {
	dest ports.IVRDestination
}

func (f *answeredExtFlow) Entry() string { return "entry" }

func (f *answeredExtFlow) Step(node string, attempts int, ev ports.IVREvent, _ time.Time) (string, int, []ports.IVRCommand) {
	if ev.Kind == ports.IVREventEntered {
		return node, attempts, []ports.IVRCommand{
			{Kind: ports.IVRCommandAnswer},
			{Kind: ports.IVRCommandRoute, Target: ports.IVRTarget{Kind: "extension", Ref: "ext-1001"}},
		}
	}
	return node, attempts, nil
}

func (f *answeredExtFlow) Resolve(_ context.Context, _ ports.IVRTarget) (ports.IVRResolution, error) {
	d := f.dest
	return ports.IVRResolution{Destination: &d}, nil
}

// coverage.md: "A flow's extension destination falls back to the mailbox" (U, 3.5).
func TestNoAnswerFallback_IVRExtensionLegFallsBack(t *testing.T) {
	target := ports.IVRTarget{Kind: "voicemail", Ref: `{"mailbox_id":"mb-1001"}`}
	vm := &scriptVMSession{
		start: []ports.MediaCommand{
			{Kind: ports.MediaCommandAnswer},
			{Kind: ports.MediaCommandPlay, Media: []string{"sound:vm-isunavail"}},
		},
	}
	flow := &answeredExtFlow{
		dest: ports.IVRDestination{
			EndpointURI: "PJSIP/e_1001",
			NoAnswer:    &target,
			RingSeconds: 20,
		},
	}
	router := &fakeInboundRouter{
		decision:    flowDecision(flow),
		continueRes: ports.IVRResolution{Voicemail: vm},
	}
	h := arrivedHarness(router)
	h.mediaGW.numberPlaybacks = true
	tenant := shareddomain.NewTenantID()

	require.NoError(t, h.svc.CallArrived(context.Background(), tenant.String(), "tr_1", "", "44201", "+15550006", "chan-ivr-1"))
	call := lastSavedCall(t, h)

	// IVR answered the caller once and originated the extension leg with 20s timeout.
	assert.Equal(t, []ports.ChannelRef{"chan-ivr-1"}, h.mediaGW.answeredChans)
	require.Len(t, h.mediaGW.originated(), 1)
	assert.Equal(t, 20, h.mediaGW.originated()[0].TimeoutSeconds)

	// Extension leg times out -> voicemail session starts without answering twice.
	destID := call.Participants[1].ID
	require.NoError(t, h.svc.ParticipantLeftWithCause(context.Background(), tenant.String(), call.ID.String(), destID.String(), "no_answer"))

	require.Len(t, router.continueReqs, 1)
	assert.Equal(t, target, router.continueReqs[0].Target)
	assert.Equal(t, []ports.ChannelRef{"chan-ivr-1"}, h.mediaGW.answeredChans, "already-answered IVR caller must not be answered twice")
	require.Len(t, h.mediaGW.playbacks, 1)
	assert.Equal(t, []string{"sound:vm-isunavail"}, h.mediaGW.playbacks[0])
}

// coverage.md: "The caller hanging up while ringing leaves nothing" (U, 3.5).
func TestNoAnswerFallback_CallerHangupWhileRingingLeavesNothing(t *testing.T) {
	target := ports.IVRTarget{Kind: "voicemail", Ref: `{"mailbox_id":"mb-1001"}`}
	router := &fakeInboundRouter{
		decision: noAnswerDecision(target),
		continueRes: ports.IVRResolution{Voicemail: &scriptVMSession{
			start: []ports.MediaCommand{{Kind: ports.MediaCommandAnswer}},
		}},
	}
	h := arrivedHarness(router)
	tenant := shareddomain.NewTenantID()

	require.NoError(t, h.svc.CallArrived(context.Background(), tenant.String(), "tr_1", "", "1001", "+15550007", "chan-in-hangup"))
	call := lastSavedCall(t, h)
	callerID := call.Participants[0].ID

	// Caller hangs up while extension is still ringing.
	require.NoError(t, h.svc.ParticipantLeft(context.Background(), tenant.String(), call.ID.String(), callerID.String()))

	assert.Empty(t, router.continueReqs, "caller hang-up while ringing must never enter voicemail")
	assert.Empty(t, h.mediaGW.answeredChans)
	assert.Equal(t, domain.CallTerminated, call.State)
	require.NotEmpty(t, h.mediaGW.destroyedChans, "ringing destination leg must be released")
}

// Answering the destination clears the fallback: a normal hang-up later
// ends the call without entering voicemail.
func TestNoAnswerFallback_AnsweredCallNeverTriggersFallbackOnHangup(t *testing.T) {
	target := ports.IVRTarget{Kind: "voicemail", Ref: `{"mailbox_id":"mb-1001"}`}
	router := &fakeInboundRouter{
		decision: noAnswerDecision(target),
		continueRes: ports.IVRResolution{Voicemail: &scriptVMSession{
			start: []ports.MediaCommand{{Kind: ports.MediaCommandAnswer}},
		}},
	}
	h := arrivedHarness(router)
	tenant := shareddomain.NewTenantID()

	require.NoError(t, h.svc.CallArrived(context.Background(), tenant.String(), "tr_1", "", "1001", "+15550008", "chan-in-ans"))
	call := lastSavedCall(t, h)
	destID := call.Participants[1].ID

	require.NoError(t, h.svc.ParticipantAnswered(context.Background(), tenant.String(), call.ID.String(), destID.String(), "chan-dest-ans"))
	assert.Equal(t, domain.CallActive, call.State)

	require.NoError(t, h.svc.ParticipantLeft(context.Background(), tenant.String(), call.ID.String(), destID.String()))
	assert.Empty(t, router.continueReqs, "answered call must never fall back to voicemail on hang-up")
	assert.Equal(t, domain.CallTerminated, call.State)
}
