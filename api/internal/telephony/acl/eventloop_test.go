package acl_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/acl"
	"atsap-api/internal/telephony/acl/ari"
	"atsap-api/internal/telephony/domain"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// domainSink is an EventSink backed by a real *domain.Call, so the test
// proves the event loop drives real domain transitions (task 5.6's
// "asserts the resulting Call/Participant states match the expected
// happy-path progression"), not just that some callback fired.
type domainSink struct {
	call *domain.Call
}

func (s *domainSink) ParticipantAnswered(_ context.Context, _, _, participantID, _ string) error {
	pid, err := shareddomain.ParseParticipantID(participantID)
	if err != nil {
		return err
	}
	_, err = s.call.ConnectParticipant(pid, fixedEventTime)
	return err
}

func (s *domainSink) ParticipantLeft(_ context.Context, _, _, participantID string) error {
	pid, err := shareddomain.ParseParticipantID(participantID)
	if err != nil {
		return err
	}
	_, err = s.call.DisconnectParticipant(pid, fixedEventTime)
	return err
}

func (s *domainSink) CallArrived(context.Context, string, string, string, string, string, string) error {
	return errors.New("domainSink: arriving calls are not part of the originated happy path")
}

func (s *domainSink) IVRDigit(context.Context, string, string) error { return nil }

func (s *domainSink) IVRPlaybackFinished(context.Context, string, string) error { return nil }

func (s *domainSink) IVRPlaybackFailed(context.Context, string, string) error { return nil }

func (s *domainSink) RecordingFinished(context.Context, string, time.Duration, string) error {
	return nil
}

func (s *domainSink) RecordingFailed(context.Context, string, string) error { return nil }

var fixedEventTime = time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)

func stasisStartEvent(t *testing.T, channelID string) ari.Event {
	t.Helper()
	raw := fmt.Sprintf(`{"type":"StasisStart","channel":{"id":%q,"state":"Up"}}`, channelID)
	return ari.Event{Type: "StasisStart", Raw: []byte(raw)}
}

func channelStateChangeEvent(t *testing.T, channelID, state string) ari.Event {
	t.Helper()
	raw := fmt.Sprintf(`{"type":"ChannelStateChange","channel":{"id":%q,"state":%q}}`, channelID, state)
	return ari.Event{Type: "ChannelStateChange", Raw: []byte(raw)}
}

func channelDestroyedEvent(t *testing.T, channelID string) ari.Event {
	t.Helper()
	raw := fmt.Sprintf(`{"type":"ChannelDestroyed","channel":{"id":%q}}`, channelID)
	return ari.Event{Type: "ChannelDestroyed", Raw: []byte(raw)}
}

// newPresentingTwoPartyCall builds a Call already advanced to Presenting
// with two Invited participants, matching the state the orchestrator
// (task 6.1) would hand off to the event loop after origination.
func newPresentingTwoPartyCall(t *testing.T) (*domain.Call, *domain.CallParticipant, *domain.CallParticipant) {
	t.Helper()
	call := domain.NewCall(shareddomain.NewCallID(), shareddomain.NewTenantID(), domain.Outbound, "1000", "1001", fixedEventTime)
	caller := &domain.CallParticipant{ID: shareddomain.NewParticipantID(), CallID: call.ID, TenantID: call.TenantID, Role: domain.RoleCaller}
	callee := &domain.CallParticipant{ID: shareddomain.NewParticipantID(), CallID: call.ID, TenantID: call.TenantID, Role: domain.RoleAgent}
	require.NoError(t, call.AddParticipant(caller))
	require.NoError(t, call.AddParticipant(callee))
	require.NoError(t, call.TransitionToScreening())
	_, err := call.ApplyScreeningVerdict(true, true, fixedEventTime)
	require.NoError(t, err)
	require.NoError(t, call.TransitionToPresenting())
	return call, caller, callee
}

// TestEventLoop_HappyPathProgression scripts the exact ARI event
// sequence a real two-party call produces and asserts the resulting
// domain state matches the expected happy-path progression.
func TestEventLoop_HappyPathProgression(t *testing.T) {
	call, caller, callee := newPresentingTwoPartyCall(t)

	registry := acl.NewCorrelationRegistry()
	registry.Register("chan-caller", acl.Correlation{CallID: call.ID.String(), ParticipantID: caller.ID.String()})
	registry.Register("chan-callee", acl.Correlation{CallID: call.ID.String(), ParticipantID: callee.ID.String()})

	loop := acl.NewEventLoop(registry, &domainSink{call: call}, discardLogger())
	ctx := context.Background()

	loop.Handle(ctx, stasisStartEvent(t, "chan-caller"))
	assert.Equal(t, domain.CallPresenting, call.State, "one participant answered is not enough for Active")

	loop.Handle(ctx, stasisStartEvent(t, "chan-callee"))
	assert.Equal(t, domain.CallActive, call.State, "both participants answered: Active")

	loop.Handle(ctx, channelDestroyedEvent(t, "chan-caller"))
	assert.Equal(t, domain.CallTerminating, call.State,
		"one party leaving a two-party call ends it: Terminating, not left Active for the other alone")

	loop.Handle(ctx, channelDestroyedEvent(t, "chan-callee"))
	assert.Equal(t, domain.CallTerminating, call.State, "the other leg's departure echoes into an already-ending call")

	_, ok := registry.Lookup("chan-caller")
	assert.False(t, ok, "destroyed channels are removed from the registry")
	_, ok = registry.Lookup("chan-callee")
	assert.False(t, ok)
}

// TestEventLoop_ChannelStateChange_NoSinkCall covers that
// ChannelStateChange (Ringing, Up, or any other state) is not acted on
// at all: ParticipantAnswered fires on StasisStart instead (see
// EventLoop's doc comment for why).
func TestEventLoop_ChannelStateChange_NoSinkCall(t *testing.T) {
	call, caller, _ := newPresentingTwoPartyCall(t)
	registry := acl.NewCorrelationRegistry()
	registry.Register("chan-caller", acl.Correlation{CallID: call.ID.String(), ParticipantID: caller.ID.String()})

	loop := acl.NewEventLoop(registry, &domainSink{call: call}, discardLogger())
	loop.Handle(context.Background(), channelStateChangeEvent(t, "chan-caller", "Up"))

	assert.Equal(t, domain.ParticipantInvited, caller.State, "ChannelStateChange must not connect the participant")
}

// TestEventLoop_UncorrelatedStasisStart_RoutesToCallArrived covers the
// arriving-call dispatch (task 2.3): a StasisStart no originated leg owns
// is not answered bookkeeping — it is a new call, and the sink learns
// the tenant (from the channel variable), the source endpoint (from the
// channel name), the dialled number (from the dialplan extension), and
// the caller number.
func TestEventLoop_UncorrelatedStasisStart_RoutesToCallArrived(t *testing.T) {
	for _, tc := range []struct {
		name        string
		channelID   string
		channelName string
		dialled     string
		caller      string
		vars        map[string]string
		wantTenant  string
		wantSource  string
	}{
		{
			name:        "extension channel",
			channelID:   "chan-ext",
			channelName: "PJSIP/e_6f8b2c1a-4d3e-4f5a-8b1c-9d2e3f4a5b6c-00000001",
			dialled:     "+442071234567", caller: "+1555000111",
			vars:       map[string]string{"chan-ext": "11111111-2222-3333-4444-555555555555"},
			wantTenant: "11111111-2222-3333-4444-555555555555",
			wantSource: "e_6f8b2c1a-4d3e-4f5a-8b1c-9d2e3f4a5b6c",
		},
		{
			name:        "trunk channel",
			channelID:   "chan-trunk",
			channelName: "PJSIP/t_a1b2c3d4-5e6f-4a5b-8c9d-0e1f2a3b4c5d-00000002",
			dialled:     "442071234567", caller: "+1555000222",
			vars:       map[string]string{"chan-trunk": "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"},
			wantTenant: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
			wantSource: "t_a1b2c3d4-5e6f-4a5b-8c9d-0e1f2a3b4c5d",
		},
		{
			name:        "no tenant variable",
			channelID:   "chan-static",
			channelName: "PJSIP/1000-00000003",
			dialled:     "2000", caller: "1000",
			vars:       map[string]string{},
			wantTenant: "",
			wantSource: "1000",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := acl.NewCorrelationRegistry()
			sink := &recordingSink{}
			loop := acl.NewEventLoop(registry, sink, discardLogger())
			loop.SetChannelVariableReader(mapVarReader{vars: tc.vars})

			channelID := tc.channelID
			loop.Handle(context.Background(), arrivingStasisStart(channelID, tc.channelName, tc.dialled, tc.caller))

			require.Len(t, sink.arrivedCalls, 1, "an uncorrelated StasisStart is an arriving call")
			got := sink.arrivedCalls[0]
			assert.Equal(t, tc.wantTenant, got.tenantID)
			assert.Equal(t, tc.wantSource, got.sourceEndpoint)
			assert.Equal(t, tc.dialled, got.dialled)
			assert.Equal(t, tc.caller, got.callerNumber)
			assert.Equal(t, channelID, got.channelID)
			assert.Zero(t, sink.answeredCalls, "an arriving channel is never answered by dispatch")
		})
	}
}

// TestEventLoop_UncorrelatedChannelGone_NoSinkCall covers the counterpart:
// a ChannelDestroyed for an unknown channel is still bookkeeping, not a
// call — nothing is routed anywhere.
func TestEventLoop_UncorrelatedChannelGone_NoSinkCall(t *testing.T) {
	registry := acl.NewCorrelationRegistry()
	sink := &recordingSink{}
	loop := acl.NewEventLoop(registry, sink, discardLogger())

	loop.Handle(context.Background(), channelDestroyedEvent(t, "unknown-chan"))

	assert.Zero(t, sink.answeredCalls)
	assert.Zero(t, sink.leftCalls)
	assert.Empty(t, sink.arrivedCalls)
}

// TestEventLoop_UnhandledEventType_NoSinkCall covers event types this
// loop deliberately does not act on (e.g. Dial, ChannelVarset — the
// many bookkeeping events real Asterisk sends alongside the ones this
// loop cares about).
func TestEventLoop_UnhandledEventType_NoSinkCall(t *testing.T) {
	registry := acl.NewCorrelationRegistry()
	registry.Register("chan1", acl.Correlation{CallID: "call-1", ParticipantID: "participant-1"})
	sink := &recordingSink{}
	loop := acl.NewEventLoop(registry, sink, discardLogger())

	loop.Handle(context.Background(), ari.Event{Type: "ChannelVarset", Raw: []byte(`{"channel":{"id":"chan1"}}`)})

	assert.Zero(t, sink.answeredCalls)
	assert.Zero(t, sink.leftCalls)
}

func TestEventLoop_DecodeError_NoSinkCall(t *testing.T) {
	registry := acl.NewCorrelationRegistry()
	sink := &recordingSink{}
	loop := acl.NewEventLoop(registry, sink, discardLogger())

	loop.Handle(context.Background(), ari.Event{Type: "StasisStart", Raw: []byte("not json")})
	loop.Handle(context.Background(), ari.Event{Type: "ChannelDestroyed", Raw: []byte("not json")})

	assert.Zero(t, sink.answeredCalls)
	assert.Zero(t, sink.leftCalls)
}

// TestEventLoop_SinkError_Logged covers a sink returning an error: the
// loop logs it and continues (never panics, never blocks the stream).
func TestEventLoop_SinkError_Logged(t *testing.T) {
	registry := acl.NewCorrelationRegistry()
	registry.Register("chan1", acl.Correlation{CallID: "call-1", ParticipantID: "participant-1"})
	sink := &recordingSink{err: errors.New("boom")}
	loop := acl.NewEventLoop(registry, sink, discardLogger())

	assert.NotPanics(t, func() {
		loop.Handle(context.Background(), stasisStartEvent(t, "chan1"))
	})
	assert.Equal(t, 1, sink.answeredCalls)

	registry.Register("chan2", acl.Correlation{CallID: "call-1", ParticipantID: "participant-2"})
	assert.NotPanics(t, func() {
		loop.Handle(context.Background(), channelDestroyedEvent(t, "chan2"))
	})
	assert.Equal(t, 1, sink.leftCalls)
}

// TestEventLoop_ParticipantAnswered_PassesChannelID covers that the
// triggering channel ID reaches the sink — needed downstream to bridge
// the newly answered leg (MediaGateway.AddChannelToBridge).
func TestEventLoop_ParticipantAnswered_PassesChannelID(t *testing.T) {
	registry := acl.NewCorrelationRegistry()
	registry.Register("chan-42", acl.Correlation{CallID: "call-1", ParticipantID: "participant-1"})
	sink := &recordingSink{}
	loop := acl.NewEventLoop(registry, sink, discardLogger())

	loop.Handle(context.Background(), stasisStartEvent(t, "chan-42"))

	assert.Equal(t, "chan-42", sink.lastAnsweredChan)
}

// TestEventLoop_ChannelHangupRequest covers the second event name that
// maps to the same handler as ChannelDestroyed.
func TestEventLoop_ChannelHangupRequest(t *testing.T) {
	registry := acl.NewCorrelationRegistry()
	registry.Register("chan1", acl.Correlation{CallID: "call-1", ParticipantID: "participant-1"})
	sink := &recordingSink{}
	loop := acl.NewEventLoop(registry, sink, discardLogger())

	raw := `{"type":"ChannelHangupRequest","channel":{"id":"chan1"}}`
	loop.Handle(context.Background(), ari.Event{Type: "ChannelHangupRequest", Raw: []byte(raw)})

	assert.Equal(t, 1, sink.leftCalls)
	_, ok := registry.Lookup("chan1")
	assert.False(t, ok)
}

type recordingSink struct {
	ivrDigits         []struct{ channelID, digit string }
	playbacks         []struct{ channelID, playbackID string }
	playbacksFailed   []struct{ channelID, playbackID string }
	recordingFinished []struct {
		name     string
		duration time.Duration
		cause    string
	}
	recordingFailed  []struct{ name, cause string }
	answeredCalls    int
	leftCalls        int
	lastAnsweredChan string
	arrivedCalls     []arrivedCall
	sourceAddresses  []string
	err              error
}

type arrivedCall struct {
	tenantID       string
	sourceEndpoint string
	dialled        string
	callerNumber   string
	channelID      string
}

func (s *recordingSink) ParticipantAnswered(_ context.Context, _, _, _, channelID string) error {
	s.answeredCalls++
	s.lastAnsweredChan = channelID
	return s.err
}

func (s *recordingSink) ParticipantLeft(_ context.Context, _, _, _ string) error {
	s.leftCalls++
	return s.err
}

func (s *recordingSink) CallArrived(_ context.Context, tenantID, sourceEndpoint, sourceAddress, dialled, callerNumber, channelID string) error {
	s.arrivedCalls = append(s.arrivedCalls, arrivedCall{tenantID, sourceEndpoint, dialled, callerNumber, channelID})
	s.sourceAddresses = append(s.sourceAddresses, sourceAddress)
	return s.err
}

func (s *recordingSink) IVRDigit(_ context.Context, channelID, digit string) error {
	s.ivrDigits = append(s.ivrDigits, struct{ channelID, digit string }{channelID, digit})
	return s.err
}

func (s *recordingSink) IVRPlaybackFinished(_ context.Context, channelID, playbackID string) error {
	s.playbacks = append(s.playbacks, struct{ channelID, playbackID string }{channelID, playbackID})
	return s.err
}

func (s *recordingSink) IVRPlaybackFailed(_ context.Context, channelID, playbackID string) error {
	s.playbacksFailed = append(s.playbacksFailed, struct{ channelID, playbackID string }{channelID, playbackID})
	return s.err
}

func (s *recordingSink) RecordingFinished(_ context.Context, name string, duration time.Duration, cause string) error {
	s.recordingFinished = append(s.recordingFinished, struct {
		name     string
		duration time.Duration
		cause    string
	}{name: name, duration: duration, cause: cause})
	return s.err
}

func (s *recordingSink) RecordingFailed(_ context.Context, name, cause string) error {
	s.recordingFailed = append(s.recordingFailed, struct{ name, cause string }{name: name, cause: cause})
	return s.err
}

func TestEventLoop_RecordingFinishedAndFailed(t *testing.T) {
	registry := acl.NewCorrelationRegistry()
	sink := &recordingSink{}
	loop := acl.NewEventLoop(registry, sink, discardLogger())

	loop.Handle(context.Background(), ari.Event{
		Type: "RecordingFinished",
		Raw:  []byte(`{"type":"RecordingFinished","recording":{"name":"vm-abc","duration":7,"cause":"hangup"}}`),
	})
	loop.Handle(context.Background(), ari.Event{
		Type: "RecordingFailed",
		Raw:  []byte(`{"type":"RecordingFailed","recording":{"name":"vm-bad","cause":"write_error"}}`),
	})

	require.Len(t, sink.recordingFinished, 1)
	assert.Equal(t, "vm-abc", sink.recordingFinished[0].name)
	assert.Equal(t, 7*time.Second, sink.recordingFinished[0].duration)
	assert.Equal(t, "hangup", sink.recordingFinished[0].cause)

	require.Len(t, sink.recordingFailed, 1)
	assert.Equal(t, "vm-bad", sink.recordingFailed[0].name)
	assert.Equal(t, "write_error", sink.recordingFailed[0].cause)
}

func TestEventLoop_PlaybackFinishedStateDispatchesFinishedOrFailed(t *testing.T) {
	registry := acl.NewCorrelationRegistry()
	sink := &recordingSink{}
	loop := acl.NewEventLoop(registry, sink, discardLogger())

	loop.Handle(context.Background(), ari.Event{
		Type: "PlaybackFinished",
		Raw:  []byte(`{"type":"PlaybackFinished","playback":{"id":"pb-ok","target_uri":"channel:ch-1","state":"done"}}`),
	})
	loop.Handle(context.Background(), ari.Event{
		Type: "PlaybackFinished",
		Raw:  []byte(`{"type":"PlaybackFinished","playback":{"id":"pb-bad","target_uri":"channel:ch-1","state":"failed"}}`),
	})

	require.Len(t, sink.playbacks, 1)
	assert.Equal(t, "pb-ok", sink.playbacks[0].playbackID)
	require.Len(t, sink.playbacksFailed, 1)
	assert.Equal(t, "pb-bad", sink.playbacksFailed[0].playbackID)
}

// mapVarReader stands in for the ARI client's channel-variable reads.
type mapVarReader struct {
	vars map[string]string
	err  error
}

func (m mapVarReader) GetChannelVariable(_ context.Context, channelID, _ string) (string, error) {
	if m.err != nil {
		return "", m.err
	}
	return m.vars[channelID], nil
}

// arrivingStasisStart builds a StasisStart payload the way real Asterisk
// sends one for a channel the platform did not originate: a tech/name
// channel id, dialplan extension, and caller ID.
func arrivingStasisStart(channelID, channelName, dialled, callerNumber string) ari.Event {
	raw := fmt.Sprintf(`{"type":"StasisStart","channel":{"id":%q,"name":%q,"state":"Ring","dialplan":{"context":"stasis-in","exten":%q,"priority":1},"caller":{"number":%q,"name":%q}}}`,
		channelID, channelName, dialled, callerNumber, callerNumber)
	return ari.Event{Type: "StasisStart", Raw: []byte(raw)}
}

// namedVarReader answers per variable name, as ARI does: a variable the
// channel does not carry is an error (404), not an empty string. It
// records what was asked.
type namedVarReader struct {
	vars  map[string]string
	asked []string
}

func (r *namedVarReader) GetChannelVariable(_ context.Context, _, name string) (string, error) {
	r.asked = append(r.asked, name)
	v, ok := r.vars[name]
	if !ok {
		return "", errors.New("ari: 404 Provided variable was not found")
	}
	return v, nil
}

// D-77: a channel on the shared carrier ingress carries no tenant, so the
// loop reads its transport source address and hands both on; a channel
// whose endpoint names its tenant is never asked for its address.
func TestEventLoop_ATenantlessChannelCarriesItsSourceAddress(t *testing.T) {
	sink := &recordingSink{}
	loop := acl.NewEventLoop(acl.NewCorrelationRegistry(), sink, discardLogger())
	reader := &namedVarReader{vars: map[string]string{"CHANNEL(pjsip,remote_addr)": "172.18.0.8:60217"}}
	loop.SetChannelVariableReader(reader)
	loop.Handle(context.Background(), arrivingStasisStart("chan-ingress", "PJSIP/carrier-ingress-0000000e", "+442071234599", "+15550001"))
	require.Len(t, sink.arrivedCalls, 1)
	assert.Empty(t, sink.arrivedCalls[0].tenantID, "a missing variable is no tenant, not a failure")
	assert.Equal(t, "carrier-ingress", sink.arrivedCalls[0].sourceEndpoint)
	assert.Equal(t, []string{"172.18.0.8:60217"}, sink.sourceAddresses)

	sink = &recordingSink{}
	loop = acl.NewEventLoop(acl.NewCorrelationRegistry(), sink, discardLogger())
	reader = &namedVarReader{vars: map[string]string{"ATSA_TENANT_ID": "11111111-2222-3333-4444-555555555555", "CHANNEL(pjsip,remote_addr)": "198.51.100.1:5060"}}
	loop.SetChannelVariableReader(reader)
	loop.Handle(context.Background(), arrivingStasisStart("chan-ext", "PJSIP/e_6f8b2c1a-00000001", "2000", "1000"))
	require.Len(t, sink.arrivedCalls, 1)
	assert.Equal(t, []string{""}, sink.sourceAddresses, "a configured tenant needs no address")
	assert.Equal(t, []string{"ATSA_TENANT_ID"}, reader.asked)
}

func TestEventLoop_ChannelDtmfReceivedRoutesToSink(t *testing.T) {
	sink := &recordingSink{}
	loop := acl.NewEventLoop(acl.NewCorrelationRegistry(), sink, discardLogger())
	loop.Handle(context.Background(), ari.Event{Type: "ChannelDtmfReceived", Raw: []byte(`{"channel":{"id":"chan-ivr"},"digit":"7"}`)})
	require.Len(t, sink.ivrDigits, 1)
	assert.Equal(t, "chan-ivr", sink.ivrDigits[0].channelID)
	assert.Equal(t, "7", sink.ivrDigits[0].digit)
}

// Scenario "A digit routes the caller" (keys * and #): an ARI digit of *
// or # reaches the IVR session as pressed, never dropped or rewritten.
func TestEventLoop_DTMFStarAndHashReachTheSession(t *testing.T) {
	sink := &recordingSink{}
	loop := acl.NewEventLoop(acl.NewCorrelationRegistry(), sink, discardLogger())
	loop.Handle(context.Background(), ari.Event{Type: "ChannelDtmfReceived", Raw: []byte(`{"channel":{"id":"chan-ivr"},"digit":"*"}`)})
	loop.Handle(context.Background(), ari.Event{Type: "ChannelDtmfReceived", Raw: []byte(`{"channel":{"id":"chan-ivr"},"digit":"#"}`)})
	require.Len(t, sink.ivrDigits, 2)
	assert.Equal(t, "*", sink.ivrDigits[0].digit)
	assert.Equal(t, "#", sink.ivrDigits[1].digit)
}

// Task 3.2: a prompt finishing on a channel reaches the IVR session with
// the channel and playback ids, so a v2 play node moves on. The session,
// not the loop, decides whether the playback is its own.
func TestEventLoop_PlaybackFinishedRoutesToSink(t *testing.T) {
	sink := &recordingSink{}
	loop := acl.NewEventLoop(acl.NewCorrelationRegistry(), sink, discardLogger())
	loop.Handle(context.Background(), ari.Event{Type: "PlaybackFinished",
		Raw: []byte(`{"type":"PlaybackFinished","playback":{"id":"pb-7","media_uri":"sound:hello","target_uri":"channel:chan-ivr","state":"done"}}`)})
	require.Len(t, sink.playbacks, 1)
	assert.Equal(t, "chan-ivr", sink.playbacks[0].channelID)
	assert.Equal(t, "pb-7", sink.playbacks[0].playbackID)
}

// A playback on anything but a channel (a bridge), or one missing its
// ids, is not an IVR prompt and is dropped.
func TestEventLoop_PlaybackFinishedIgnoresNonChannelTargets(t *testing.T) {
	sink := &recordingSink{}
	loop := acl.NewEventLoop(acl.NewCorrelationRegistry(), sink, discardLogger())
	for _, raw := range []string{
		`{"playback":{"id":"pb-1","target_uri":"bridge:b-1"}}`,
		`{"playback":{"id":"","target_uri":"channel:chan-ivr"}}`,
		`{"playback":{"id":"pb-1","target_uri":"channel:"}}`,
		`not json`,
	} {
		loop.Handle(context.Background(), ari.Event{Type: "PlaybackFinished", Raw: []byte(raw)})
	}
	assert.Empty(t, sink.playbacks)
}

type causeRecordingSink struct {
	recordingSink
	leftCauses []string
}

func (s *causeRecordingSink) ParticipantLeftWithCause(_ context.Context, _, _, _, cause string) error {
	s.leftCauses = append(s.leftCauses, cause)
	return nil
}

// pbx-voicemail 3.5: ChannelDestroyed / ChannelHangupRequest Q.850 cause codes
// are translated at the ACL boundary into engine-free causes for no-answer fallback.
func TestEventLoop_ChannelDestroyedCauseForwarded(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		event string
		want  string
	}{
		{name: "busy 486 (Q.850 17)", event: "ChannelDestroyed", raw: `{"type":"ChannelDestroyed","cause":17,"channel":{"id":"c1"}}`, want: "busy"},
		{name: "no answer (Q.850 19)", event: "ChannelDestroyed", raw: `{"type":"ChannelDestroyed","cause":19,"channel":{"id":"c2"}}`, want: "no_answer"},
		{name: "subscriber absent 480 (Q.850 20)", event: "ChannelDestroyed", raw: `{"type":"ChannelDestroyed","cause":20,"channel":{"id":"c3"}}`, want: "unreachable"},
		{name: "hangup request without cause", event: "ChannelHangupRequest", raw: `{"type":"ChannelHangupRequest","channel":{"id":"c4"}}`, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := acl.NewCorrelationRegistry()
			chID := tc.raw[len(tc.raw)-5 : len(tc.raw)-3]
			reg.Register(chID, acl.Correlation{TenantID: "t1", CallID: "call-1", ParticipantID: "p1"})
			sink := &causeRecordingSink{}
			loop := acl.NewEventLoop(reg, sink, discardLogger())
			loop.Handle(context.Background(), ari.Event{Type: tc.event, Raw: []byte(tc.raw)})
			require.Equal(t, []string{tc.want}, sink.leftCauses)
		})
	}
}
