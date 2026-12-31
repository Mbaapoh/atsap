package acl

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"atsap-api/internal/telephony/acl/ari"
)

// EventSink receives the ACL's interpretation of raw Asterisk events,
// translated from Asterisk-channel terms into Participant terms. The
// CallService orchestrator implements this — using only plain strings
// (not the acl-defined Correlation type) so application can satisfy this
// interface structurally without ever importing acl
// (docs/hld/01-architecture.md §1.2: application depends only on domain
// and ports).
type EventSink interface {
	// ParticipantAnswered is called when a channel backing a participant
	// reaches the Up state (answered). channelID is passed through
	// because bridging a newly answered leg into the call's bridge
	// (MediaGateway.AddChannelToBridge) needs it — the orchestrator, not
	// this package, decides what to do with it.
	ParticipantAnswered(ctx context.Context, tenantID, callID, participantID, channelID string) error
	// ParticipantLeft is called when a channel backing a participant is
	// destroyed or hung up.
	ParticipantLeft(ctx context.Context, tenantID, callID, participantID string) error
	// CallArrived is called when a channel enters Stasis with no
	// correlation — a call the platform did not originate (a carrier
	// INVITE, or a registered phone dialling). tenantID is the
	// endpoint-configured ATSA_TENANT_ID, empty when the channel
	// carries none — the shared carrier ingress (D-77) — in which case
	// sourceAddress is the channel's transport source
	// (CHANNEL(pjsip,remote_addr)) for the orchestrator to attribute it
	// by; it never consults its router for a channel it cannot attribute.
	CallArrived(ctx context.Context, tenantID, sourceEndpoint, sourceAddress, dialled, callerNumber, channelID string) error
	// IVRDigit delivers one DTMF digit from an IVR channel (D-90).
	IVRDigit(ctx context.Context, channelID, digit string) error
	// IVRPlaybackFinished reports that playbackID finished on channelID,
	// so a flow's play node moves on (pbx-ivr-flow-graph D3). The sink
	// decides whether the playback is the one its session waits for.
	IVRPlaybackFinished(ctx context.Context, channelID, playbackID string) error
	// IVRPlaybackFailed reports that playbackID ended in state "failed"
	// (e.g., an unreadable staged WAV; SPIKE-V1, pbx-voicemail design D14).
	IVRPlaybackFailed(ctx context.Context, channelID, playbackID string) error
	// RecordingFinished reports that a live recording completed on the
	// engine spool (pbx-voicemail design D4, D6). Delivered even after the
	// caller hung up so the session finishes the hand-off.
	RecordingFinished(ctx context.Context, name string, duration time.Duration, cause string) error
	// RecordingFailed reports that a live recording failed on the engine.
	RecordingFailed(ctx context.Context, name, cause string) error
}

// ChannelVariableReader reads a variable off a live engine channel. It
// is the narrow slice of the ARI client the event loop needs to learn
// an uncorrelated channel's tenant (design D1); *ari.Client satisfies
// it, and tests substitute a map.
type ChannelVariableReader interface {
	GetChannelVariable(ctx context.Context, channelID, name string) (string, error)
}

// EventLoop dispatches raw ARI events through a CorrelationRegistry
// lookup to an EventSink (docs/hld/01-architecture.md §2; LLD-01 §4.4).
//
// ParticipantAnswered fires on StasisStart, not ChannelStateChange(Up).
// Both legs of a call are originated by us (InitiateCall), so
// correlation is registered synchronously right after Originate returns
// — this loop does not need StasisStart to learn the CallID/
// ParticipantID. It needs StasisStart for timing instead: against real
// Asterisk, an ARI-originated channel reaches Up (the underlying dial
// answers) *before* Stasis takes control of it, and Asterisk expects the
// SDP offer/answer cycle for the Stasis-controlled channel to complete
// essentially immediately once that handover happens. Bridging on
// ChannelStateChange(Up) instead was tried first and observed to lose
// that race against real Asterisk: the extra round trip (event decode +
// ensureBridge + AddChannelToBridge) was consistently too slow, and
// Asterisk hung up the channel itself with cause 127 ("Interworking,
// unspecified"), BYE Reason "SDP offer/answer incomplete", before our
// bridge-add call ever landed (task 10.2's e2e test surfaced this — the
// task 5.6 unit test's scripted event sequence never modeled Asterisk's
// actual StasisStart-after-Up ordering or this timing pressure).
// StasisStart fires once per channel and only after Up, so reacting to
// it alone is both simpler and faster than also watching
// ChannelStateChange.
type EventLoop struct {
	registry *CorrelationRegistry
	sink     EventSink
	vars     ChannelVariableReader
	logger   *slog.Logger
}

// NewEventLoop returns an EventLoop dispatching through registry to sink.
func NewEventLoop(registry *CorrelationRegistry, sink EventSink, logger *slog.Logger) *EventLoop {
	return &EventLoop{registry: registry, sink: sink, logger: logger}
}

// SetChannelVariableReader wires the reader uncorrelated StasisStarts
// need for their tenant. The composition root sets the ARI client;
// without one, arriving channels carry no tenant and are refused.
func (l *EventLoop) SetChannelVariableReader(r ChannelVariableReader) {
	l.vars = r
}

// Handle processes one raw ARI event. Its signature matches
// ari.EventHandler once wrapped in a closure over ctx, the same pattern
// api/cmd/atsap-api/main.go uses when it calls eventLoop.Handle from its
// ari.Client.StreamEvents callback.
func (l *EventLoop) Handle(ctx context.Context, ev ari.Event) {
	switch ev.Type {
	case "StasisStart":
		l.handleStasisStart(ctx, ev)
	case "ChannelDestroyed", "ChannelHangupRequest":
		l.handleChannelGone(ctx, ev)
	case "ChannelDtmfReceived":
		l.handleIVRDigit(ctx, ev)
	case "PlaybackFinished":
		l.handlePlaybackFinished(ctx, ev)
	case "RecordingFinished":
		l.handleRecordingFinished(ctx, ev)
	case "RecordingFailed":
		l.handleRecordingFailed(ctx, ev)
	}
}

type channelPayload struct {
	Channel struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		State    string `json:"state"`
		Dialplan struct {
			Exten string `json:"exten"`
		} `json:"dialplan"`
		Caller struct {
			Number string `json:"number"`
		} `json:"caller"`
	} `json:"channel"`
	Cause int `json:"cause"`
}

func (l *EventLoop) handleStasisStart(ctx context.Context, ev ari.Event) {
	var payload channelPayload
	if err := json.Unmarshal(ev.Raw, &payload); err != nil {
		l.logger.Warn("acl: failed to decode StasisStart", "error", err)
		return
	}

	corr, ok := l.registry.Lookup(payload.Channel.ID)
	if !ok {
		l.handleArrivingChannel(ctx, payload.Channel.ID, payload.Channel.Name,
			payload.Channel.Dialplan.Exten, payload.Channel.Caller.Number)
		return
	}

	if err := l.sink.ParticipantAnswered(ctx, corr.TenantID, corr.CallID, corr.ParticipantID, payload.Channel.ID); err != nil {
		l.logger.Error("acl: participant-answered handler failed", "error", err,
			"call_id", corr.CallID, "participant_id", corr.ParticipantID)
	}
}

// handleArrivingChannel routes a StasisStart no originated leg owns to
// the arriving-call path (design D3): the channel stays unanswered while
// the orchestrator decides what it is. The tenant comes from the
// endpoint's configuration (ATSA_TENANT_ID, design D1) — never from a
// caller-controlled header — read off the live channel; the endpoint
// from the channel name; the dialled number from the dialplan extension;
// the caller number from the caller ID.
func (l *EventLoop) handleArrivingChannel(ctx context.Context, channelID, channelName, dialled, callerNumber string) {
	tenantID, sourceAddress := "", ""
	if l.vars != nil {
		// A channel on the carrier ingress names no tenant (D-77): the
		// variable is absent, which is not an error worth a warning.
		if v, err := l.vars.GetChannelVariable(ctx, channelID, "ATSA_TENANT_ID"); err == nil {
			tenantID = v
		}
		if tenantID == "" {
			// The transport's source address — what the platform
			// attributes a carrier call by, never a header (D-77).
			v, err := l.vars.GetChannelVariable(ctx, channelID, "CHANNEL(pjsip,remote_addr)")
			if err != nil {
				l.logger.Warn("acl: cannot read the source address of a tenantless arriving channel",
					"error", err, "channel_id", channelID)
			} else {
				sourceAddress = v
			}
		}
	}
	source := sourceEndpointFromChannelName(channelName)
	if err := l.sink.CallArrived(ctx, tenantID, source, sourceAddress, dialled, callerNumber, channelID); err != nil {
		l.logger.Error("acl: arrived-call handler failed", "error", err, "channel_id", channelID)
	}
}

// sourceEndpointFromChannelName recovers the endpoint an arriving
// channel was created on from its Asterisk name ("PJSIP/<endpoint>-<id>")
// by dropping the technology prefix and the unique suffix Asterisk
// appends after the last dash. Anything unparseable passes through:
// the router refuses unknown sources, so a guess here would only move
// the refusal somewhere harder to see.
func sourceEndpointFromChannelName(name string) string {
	s := strings.TrimPrefix(name, "PJSIP/")
	if i := strings.LastIndex(s, "-"); i >= 0 {
		s = s[:i]
	}
	return s
}

type participantCauseSink interface {
	ParticipantLeftWithCause(ctx context.Context, tenantID, callID, participantID, cause string) error
}

// hangupCauseFromQ850 translates Asterisk's ISDN Q.850 hang-up cause on
// ChannelDestroyed / ChannelHangupRequest into the engine-free cause name
// telephony's no-answer fallback uses (pbx-voicemail design D3).
func hangupCauseFromQ850(cause int) string {
	switch cause {
	case 17: // AST_CAUSE_USER_BUSY (SIP 486)
		return "busy"
	case 18, 19: // AST_CAUSE_NO_USER_RESPONSE, AST_CAUSE_NO_ANSWER
		return "no_answer"
	case 1, 20, 21, 34, 38, 41: // unallocated, subscriber absent (480), rejected, congestion, temp failure
		return "unreachable"
	default:
		return ""
	}
}

func (l *EventLoop) handleChannelGone(ctx context.Context, ev ari.Event) {
	var payload channelPayload
	if err := json.Unmarshal(ev.Raw, &payload); err != nil {
		l.logger.Warn("acl: failed to decode channel-gone event", "error", err)
		return
	}

	corr, ok := l.registry.Lookup(payload.Channel.ID)
	if !ok {
		// Already removed (e.g. ChannelDestroyed following a
		// ChannelHangupRequest for the same channel), or a channel this
		// package doesn't track. Not an error.
		return
	}
	l.registry.Remove(payload.Channel.ID)

	var err error
	if cs, ok := l.sink.(participantCauseSink); ok {
		err = cs.ParticipantLeftWithCause(ctx, corr.TenantID, corr.CallID, corr.ParticipantID, hangupCauseFromQ850(payload.Cause))
	} else {
		err = l.sink.ParticipantLeft(ctx, corr.TenantID, corr.CallID, corr.ParticipantID)
	}
	if err != nil {
		l.logger.Error("acl: participant-left handler failed", "error", err,
			"call_id", corr.CallID, "participant_id", corr.ParticipantID)
	}
}

type dtmfPayload struct {
	Channel struct {
		ID string `json:"id"`
	} `json:"channel"`
	Digit string `json:"digit"`
}

func (l *EventLoop) handleIVRDigit(ctx context.Context, ev ari.Event) {
	var payload dtmfPayload
	if err := json.Unmarshal(ev.Raw, &payload); err != nil {
		l.logger.Warn("acl: failed to decode ChannelDtmfReceived", "error", err)
		return
	}
	if payload.Channel.ID == "" || payload.Digit == "" {
		return
	}
	if err := l.sink.IVRDigit(ctx, payload.Channel.ID, payload.Digit); err != nil {
		l.logger.Error("acl: IVR digit handler failed", "channel_id", payload.Channel.ID, "error", err)
	}
}

type playbackPayload struct {
	Playback struct {
		ID        string `json:"id"`
		TargetURI string `json:"target_uri"`
		State     string `json:"state"`
	} `json:"playback"`
}

// handlePlaybackFinished forwards a prompt that finished on a channel. A
// playback on a bridge, or one without ids, is not an IVR prompt. When the
// engine reports state "failed" (SPIKE-V1: unreadable staged audio or
// hang-up), it dispatches IVRPlaybackFailed so a voicemail session does not
// mistake an unplayed message for one played to its end.
func (l *EventLoop) handlePlaybackFinished(ctx context.Context, ev ari.Event) {
	var payload playbackPayload
	if err := json.Unmarshal(ev.Raw, &payload); err != nil {
		l.logger.Warn("acl: failed to decode PlaybackFinished", "error", err)
		return
	}
	channelID, ok := strings.CutPrefix(payload.Playback.TargetURI, "channel:")
	if !ok || channelID == "" || payload.Playback.ID == "" {
		return
	}
	if payload.Playback.State == "failed" {
		if err := l.sink.IVRPlaybackFailed(ctx, channelID, payload.Playback.ID); err != nil {
			l.logger.Error("acl: IVR playback-failed handler failed", "channel_id", channelID, "error", err)
		}
		return
	}
	if err := l.sink.IVRPlaybackFinished(ctx, channelID, payload.Playback.ID); err != nil {
		l.logger.Error("acl: IVR playback handler failed", "channel_id", channelID, "error", err)
	}
}

type recordingPayload struct {
	Recording struct {
		Name     string `json:"name"`
		Duration int    `json:"duration"`
		Cause    string `json:"cause"`
	} `json:"recording"`
}

func (l *EventLoop) handleRecordingFinished(ctx context.Context, ev ari.Event) {
	var payload recordingPayload
	if err := json.Unmarshal(ev.Raw, &payload); err != nil {
		l.logger.Warn("acl: failed to decode RecordingFinished", "error", err)
		return
	}
	if payload.Recording.Name == "" {
		return
	}
	dur := time.Duration(payload.Recording.Duration) * time.Second
	if err := l.sink.RecordingFinished(ctx, payload.Recording.Name, dur, payload.Recording.Cause); err != nil {
		// Design D4: never log spool names above Debug.
		l.logger.Error("acl: recording-finished handler failed", "error", err)
		l.logger.Debug("acl: recording-finished failure detail", "recording", payload.Recording.Name, "error", err)
	}
}

func (l *EventLoop) handleRecordingFailed(ctx context.Context, ev ari.Event) {
	var payload recordingPayload
	if err := json.Unmarshal(ev.Raw, &payload); err != nil {
		l.logger.Warn("acl: failed to decode RecordingFailed", "error", err)
		return
	}
	if payload.Recording.Name == "" {
		return
	}
	if err := l.sink.RecordingFailed(ctx, payload.Recording.Name, payload.Recording.Cause); err != nil {
		// Design D4: never log spool names above Debug.
		l.logger.Error("acl: recording-failed handler failed", "error", err)
		l.logger.Debug("acl: recording-failed failure detail", "recording", payload.Recording.Name, "error", err)
	}
}
