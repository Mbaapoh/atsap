package application_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/shared/event"
	"atsap-api/internal/telephony/acl"
	"atsap-api/internal/telephony/application"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// --- fakes ---------------------------------------------------------------

type fakeMediaGateway struct {
	mu               sync.Mutex
	originateCalls   []ports.OriginateRequest
	bridgesCreated   int
	addedToBridge    []addedChannel
	destroyedBridges []ports.BridgeID
	destroyedChans   []ports.ChannelRef
	rungChans        []ports.ChannelRef
	answeredChans    []ports.ChannelRef
	rejectedChans    []rejectedChannel
	// playedPrompts is the prompt of each playback (its last media);
	// playbacks is each playback's whole media list, in play order.
	playedPrompts []string
	playbacks     [][]string
	// stoppedPlaybacks is each playback id the session asked to stop.
	stoppedPlaybacks []string
	// numberPlaybacks gives each playback its own id (pb-1, pb-2, ...)
	// instead of always pb-1, so a test can send a stale finish.
	numberPlaybacks bool

	failOriginate     error
	failPlayback      error
	failRecord        error
	failCreateBridge  error
	failAddToBridge   error
	failDestroyBridge error
	recorded          []ports.RecordRequest

	// onPlayback, when set, runs after StartPlayback recorded the prompt
	// and before it returns, outside the fake's lock: it models the
	// engine's PlaybackFinished overtaking the play response.
	onPlayback func(playbackID string)
	// onOriginate, when set, runs first in Originate, outside the fake's
	// lock: a test can hold a leg's origination open.
	onOriginate func(req ports.OriginateRequest)
	// onCreateBridge, when set, runs first in CreateBridge, outside the
	// fake's lock: a test can hold a bridge's creation open.
	onCreateBridge func()

	// Queue media (pbx-queues task 3.3): ops is every engine step in
	// order, as "verb arg..." strings, so a test can assert a sequence.
	ops                    []string
	failCreateBridgeWithID error
	failStartMOH           error
	// originateWithIDErr answers OriginateWithID for a channel id with an
	// error instead of a channel (ErrOfferExists models SPIKE-Q3's 409).
	originateWithIDErr map[string]error
	// addToBridgeErr fails AddChannelToBridge for one "bridge channel"
	// pair, so a test can fail one step of a queue connect.
	addToBridgeErr map[string]error
	failSetVar     error
}

type rejectedChannel struct {
	channelRef ports.ChannelRef
	cause      ports.RefusalCause
}

type addedChannel struct {
	bridgeID   ports.BridgeID
	channelRef ports.ChannelRef
}

func (f *fakeMediaGateway) Originate(_ context.Context, req ports.OriginateRequest) (ports.ChannelRef, error) {
	if f.onOriginate != nil {
		f.onOriginate(req)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failOriginate != nil {
		return "", f.failOriginate
	}
	f.originateCalls = append(f.originateCalls, req)
	// Echoes the requested channelId, matching real ARI semantics when
	// channelId is supplied on origination (D-19).
	return ports.ChannelRef(req.ChannelID), nil
}

func (f *fakeMediaGateway) CreateBridge(_ context.Context, _ string) (ports.BridgeID, error) {
	if f.onCreateBridge != nil {
		f.onCreateBridge()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failCreateBridge != nil {
		return "", f.failCreateBridge
	}
	f.bridgesCreated++
	return ports.BridgeID(fmt.Sprintf("bridge-%d", f.bridgesCreated)), nil
}

func (f *fakeMediaGateway) AddChannelToBridge(_ context.Context, bridgeID ports.BridgeID, channelRef ports.ChannelRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAddToBridge != nil {
		return f.failAddToBridge
	}
	if err := f.addToBridgeErr[fmt.Sprintf("%s %s", bridgeID, channelRef)]; err != nil {
		return err
	}
	f.addedToBridge = append(f.addedToBridge, addedChannel{bridgeID, channelRef})
	f.ops = append(f.ops, fmt.Sprintf("add %s %s", bridgeID, channelRef))
	return nil
}

func (f *fakeMediaGateway) DestroyBridge(_ context.Context, bridgeID ports.BridgeID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failDestroyBridge != nil {
		return f.failDestroyBridge
	}
	f.destroyedBridges = append(f.destroyedBridges, bridgeID)
	f.ops = append(f.ops, fmt.Sprintf("destroy-bridge %s", bridgeID))
	return nil
}

func (f *fakeMediaGateway) StartPlayback(_ context.Context, ref ports.ChannelRef, media ...string) (string, error) {
	f.mu.Lock()
	if f.failPlayback != nil {
		f.mu.Unlock()
		return "", f.failPlayback
	}
	if len(media) > 0 {
		f.playedPrompts = append(f.playedPrompts, media[len(media)-1])
	}
	f.playbacks = append(f.playbacks, append([]string(nil), media...))
	id := "pb-1"
	if f.numberPlaybacks {
		id = fmt.Sprintf("pb-%d", len(f.playbacks))
	}
	f.ops = append(f.ops, fmt.Sprintf("play %s %s", ref, strings.Join(media, ",")))
	hook := f.onPlayback
	f.mu.Unlock()
	if hook != nil {
		hook(id)
	}
	return id, nil
}
func (f *fakeMediaGateway) StopPlayback(_ context.Context, _ ports.ChannelRef, playbackID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stoppedPlaybacks = append(f.stoppedPlaybacks, playbackID)
	return nil
}

func (f *fakeMediaGateway) stopped() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.stoppedPlaybacks...)
}
func (f *fakeMediaGateway) StartSnoop(context.Context, ports.ChannelRef, ports.SnoopRequest) (ports.SnoopRef, error) {
	return "", errors.New("StartSnoop: not implemented in this change")
}
func (f *fakeMediaGateway) DestroyChannel(_ context.Context, ref ports.ChannelRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.destroyedChans = append(f.destroyedChans, ref)
	f.ops = append(f.ops, fmt.Sprintf("hangup %s", ref))
	return nil
}

func (f *fakeMediaGateway) RingChannel(_ context.Context, ref ports.ChannelRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rungChans = append(f.rungChans, ref)
	return nil
}

func (f *fakeMediaGateway) AnswerChannel(_ context.Context, ref ports.ChannelRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answeredChans = append(f.answeredChans, ref)
	f.ops = append(f.ops, fmt.Sprintf("answer %s", ref))
	return nil
}

func (f *fakeMediaGateway) RejectChannel(_ context.Context, ref ports.ChannelRef, cause ports.RefusalCause) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rejectedChans = append(f.rejectedChans, rejectedChannel{ref, cause})
	return nil
}

// originated returns a snapshot of the legs originated so far, safe to
// read while a placement timer may run on another goroutine.
func (f *fakeMediaGateway) originated() []ports.OriginateRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ports.OriginateRequest(nil), f.originateCalls...)
}

func (f *fakeMediaGateway) destroyedChannelCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.destroyedChans)
}

type channelHistoryEntry struct {
	participantID string
	channelRef    ports.ChannelRef
	bridgeID      ports.BridgeID
	eventType     string
}

type fakeCallStore struct {
	mu             sync.Mutex
	calls          map[string]*domain.Call
	saveCount      int
	channelHistory []channelHistoryEntry
	usageTicks     []domain.UsageTick
	savedEvents    []event.DomainEvent // every event ever passed to SaveCall, across all calls

	failSave           error
	failAddChanHistory error
	failRecordUsage    error
}

func newFakeCallStore() *fakeCallStore {
	return &fakeCallStore{calls: make(map[string]*domain.Call)}
}

// SaveCall stands in for the real transactional-outbox write
// (internal/telephony/postgres.CallStore.SaveCall persists call and
// events in one DB transaction; this fake just records both, proving
// the orchestrator passes events through on every save, not that they
// commit atomically — that guarantee is proven separately, by the real
// adapter's integration test).
func (f *fakeCallStore) SaveCall(_ context.Context, call *domain.Call, events []event.DomainEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failSave != nil {
		return f.failSave
	}
	f.calls[call.ID.String()] = call
	f.saveCount++
	f.savedEvents = append(f.savedEvents, events...)
	return nil
}

func (f *fakeCallStore) GetCall(_ context.Context, _ shareddomain.TenantID, id shareddomain.CallID) (*domain.Call, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.calls[id.String()]
	if !ok {
		return nil, fmt.Errorf("call %s not found", id)
	}
	return c, nil
}

func (f *fakeCallStore) AddChannelHistory(_ context.Context, _ shareddomain.TenantID, participantID shareddomain.ParticipantID, channelRef ports.ChannelRef, bridgeID ports.BridgeID, eventType string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAddChanHistory != nil {
		return f.failAddChanHistory
	}
	f.channelHistory = append(f.channelHistory, channelHistoryEntry{participantID.String(), channelRef, bridgeID, eventType})
	return nil
}

func (f *fakeCallStore) RecordUsageTicks(_ context.Context, ticks []domain.UsageTick) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failRecordUsage != nil {
		return f.failRecordUsage
	}
	f.usageTicks = append(f.usageTicks, ticks...)
	return nil
}

func (f *fakeCallStore) get(id shareddomain.CallID) *domain.Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[id.String()]
}

// hasEvent reports whether any event saved for callID matches want. It
// locks, so a test may poll it while the placement timer saves from
// another goroutine.
func (f *fakeCallStore) hasEvent(want func(event.DomainEvent) bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, e := range f.savedEvents {
		if want(e) {
			return true
		}
	}
	return false
}

// --- test harness ----------------------------------------------------------

type harness struct {
	svc       *application.Service
	mediaGW   *fakeMediaGateway
	callStore *fakeCallStore
	registry  *acl.CorrelationRegistry
	license   *recordingLicense
}

func newHarness() *harness {
	h := &harness{
		mediaGW:   &fakeMediaGateway{},
		callStore: newFakeCallStore(),
		registry:  acl.NewCorrelationRegistry(),
		// The permissive stub this replaced counted nothing, so no test
		// could observe a reservation. Recording instead means the
		// reserve/release balance is assertable — the property D-58
		// protects — without changing what any existing test expects.
		license: newRecordingLicense(),
	}
	h.svc = application.NewService(
		h.mediaGW,
		h.callStore,
		h.license,
		application.NewAlwaysPermitCompliance(),
		h.registry,
		20,
		discardLogger(),
	)
	return h
}

func initiateTestCall(t *testing.T, h *harness) shareddomain.CallID {
	t.Helper()
	callID, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID:          shareddomain.NewTenantID(),
		Direction:         domain.Outbound,
		SourceNumber:      "1000",
		DestNumber:        "1001",
		SourceEndpointURI: "PJSIP/1000",
		DestEndpointURI:   "PJSIP/1001",
	})
	require.NoError(t, err)
	return callID
}

// answerBothParticipants drives the two ParticipantAnswered calls the
// real ACL event loop would produce once both originated channels reach
// Up, using the channel IDs the fake MediaGateway echoed back.
func answerBothParticipants(t *testing.T, h *harness, callID shareddomain.CallID) {
	t.Helper()
	require.Len(t, h.mediaGW.originateCalls, 2)
	for _, req := range h.mediaGW.originateCalls {
		corr, ok := h.registry.Lookup(req.ChannelID)
		require.True(t, ok, "correlation should be registered for %s", req.ChannelID)
		err := h.svc.ParticipantAnswered(context.Background(), corr.TenantID, corr.CallID, corr.ParticipantID, req.ChannelID)
		require.NoError(t, err)
	}
	_ = callID
}

// rewindAnsweredAt sets every participant's AnsweredAt back by d,
// simulating a real multi-second connected interval deterministically
// (no sleep). The fake CallStore holds the same *domain.Call pointer the
// Service mutates (SaveCall never copies), so this reaches the live
// object the next Service call will operate on.
func rewindAnsweredAt(t *testing.T, h *harness, callID shareddomain.CallID, d time.Duration) {
	t.Helper()
	saved := h.callStore.get(callID)
	require.NotNil(t, saved)
	for _, p := range saved.Participants {
		require.NotNil(t, p.AnsweredAt)
		rewound := p.AnsweredAt.Add(-d)
		p.AnsweredAt = &rewound
	}
}

// --- tests -----------------------------------------------------------------

// TestInitiateCall_ReachesActive covers task 6.1: InitiateCall through
// to Active, using a fake MediaGateway/CallStore and the real
// always-permit stub adapters.
func TestInitiateCall_ReachesActive(t *testing.T) {
	h := newHarness()
	callID := initiateTestCall(t, h)

	saved := h.callStore.get(callID)
	require.NotNil(t, saved)
	assert.Equal(t, domain.CallPresenting, saved.State, "InitiateCall should leave the call Presenting, awaiting answers")
	assert.Len(t, h.mediaGW.originateCalls, 2, "both legs are originated")
	assert.Len(t, h.callStore.channelHistory, 2)

	answerBothParticipants(t, h, callID)

	saved = h.callStore.get(callID)
	require.NotNil(t, saved)
	assert.Equal(t, domain.CallActive, saved.State)
	assert.Equal(t, 1, h.mediaGW.bridgesCreated, "one bridge, created up front by InitiateCall")
	assert.Len(t, h.mediaGW.addedToBridge, 2, "both legs added to the same bridge")
	assert.Equal(t, h.mediaGW.addedToBridge[0].bridgeID, h.mediaGW.addedToBridge[1].bridgeID)

	var sawInitiated, sawActive bool
	for _, e := range h.callStore.savedEvents {
		switch e.(type) {
		case domain.CallInitiatedEvent:
			sawInitiated = true
		case domain.CallActiveEvent:
			sawActive = true
		}
	}
	assert.True(t, sawInitiated)
	assert.True(t, sawActive)
}

// initiateOrderedCall places a caller-first call (console-click-to-call
// design D1) with the given caller timeout.
func initiateOrderedCall(t *testing.T, h *harness, timeout time.Duration) shareddomain.CallID {
	t.Helper()
	callID, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID:          shareddomain.NewTenantID(),
		Direction:         domain.Outbound,
		SourceNumber:      "1000",
		DestNumber:        "1001",
		SourceEndpointURI: "PJSIP/1000",
		DestEndpointURI:   "PJSIP/1001",
		Ordered:           true,
		CallerTimeout:     timeout,
	})
	require.NoError(t, err)
	return callID
}

// answerOriginated answers the leg the fake MediaGateway originated at
// index i, using the correlation registered for its channel.
func answerOriginated(t *testing.T, h *harness, i int) {
	t.Helper()
	req := h.mediaGW.originated()[i]
	corr, ok := h.registry.Lookup(req.ChannelID)
	require.True(t, ok, "correlation should be registered for %s", req.ChannelID)
	require.NoError(t, h.svc.ParticipantAnswered(context.Background(),
		corr.TenantID, corr.CallID, corr.ParticipantID, req.ChannelID))
}

// TestInitiateCall_OrderedWaitsForCaller proves that in ordered mode the
// destination is not rung until the caller answers, and that answering
// the caller rungs it exactly once (console-click-to-call spec: "The
// destination is never rung before the caller answers").
func TestInitiateCall_OrderedWaitsForCaller(t *testing.T) {
	h := newHarness()
	callID := initiateOrderedCall(t, h, 20*time.Second)

	require.Len(t, h.mediaGW.originated(), 1, "only the caller is rung before it answers")
	assert.Greater(t, h.mediaGW.originated()[0].TimeoutSeconds, 20,
		"the engine must not time the caller out before the placement timer does")
	saved := h.callStore.get(callID)
	require.NotNil(t, saved)
	assert.Equal(t, domain.CallPresenting, saved.State)

	answerOriginated(t, h, 0)
	require.Len(t, h.mediaGW.originated(), 2, "the destination rings once the caller answers")
	saved = h.callStore.get(callID)
	require.NotNil(t, saved)
	assert.Equal(t, domain.CallPresenting, saved.State, "one connected participant is not Active")

	answerOriginated(t, h, 0)
	assert.Len(t, h.mediaGW.originated(), 2, "a duplicate answer does not originate the destination twice")
}

// TestInitiateCall_OrderedConnects proves the caller-first call reaches
// Active when both parties answer, and reserves/releases capacity once.
func TestInitiateCall_OrderedConnects(t *testing.T) {
	h := newHarness()
	callID := initiateOrderedCall(t, h, time.Second)

	answerOriginated(t, h, 0)
	answerOriginated(t, h, 1)

	assert.Equal(t, domain.CallActive, h.callStore.get(callID).State)
	require.NoError(t, h.svc.HangupCall(context.Background(), callID, "api_hangup"))

	reserved, released := h.license.counts(callID.String())
	assert.Equal(t, 1, reserved, "capacity is reserved once")
	assert.Equal(t, 1, released, "capacity is released once")
}

// TestInitiateCall_OrderedCallerTimeout proves an unanswered caller ends
// the call with caller_no_answer, never rings the destination, releases
// the caller's leg and gives the licence channel back
// (console-click-to-call spec: "A caller who does not answer rings no
// one").
func TestInitiateCall_OrderedCallerTimeout(t *testing.T) {
	h := newHarness()
	callID := initiateOrderedCall(t, h, 20*time.Millisecond)

	require.Eventually(t, func() bool {
		return h.callStore.hasEvent(func(e event.DomainEvent) bool {
			ev, ok := e.(domain.CallTerminatedEvent)
			return ok && ev.Reason == "caller_no_answer"
		})
	}, 2*time.Second, 5*time.Millisecond, "the placement should time out")

	assert.Equal(t, domain.CallTerminated, h.callStore.get(callID).State)
	assert.Equal(t, "caller_no_answer", h.callStore.get(callID).TerminationReason)
	assert.Len(t, h.mediaGW.originated(), 1, "the destination must never be rung")

	require.Eventually(t, func() bool {
		reserved, released := h.license.counts(callID.String())
		return reserved == 1 && released == 1
	}, 2*time.Second, 5*time.Millisecond, "capacity is reserved and released once")
	require.Eventually(t, func() bool {
		return h.mediaGW.destroyedChannelCount() == 1
	}, 2*time.Second, 5*time.Millisecond, "the ringing caller leg is released")
}

// TestInitiateCall_OrderedAnswerCancelsTimeout proves that once the
// caller answers, the placement timer no longer ends the call.
func TestInitiateCall_OrderedAnswerCancelsTimeout(t *testing.T) {
	h := newHarness()
	callID := initiateOrderedCall(t, h, 40*time.Millisecond)

	answerOriginated(t, h, 0)
	answerOriginated(t, h, 1)
	require.Equal(t, domain.CallActive, h.callStore.get(callID).State)

	time.Sleep(120 * time.Millisecond)
	assert.Equal(t, domain.CallActive, h.callStore.get(callID).State,
		"the placement timeout must not end a call whose caller answered")
}

// TestInitiateCall_ScreeningRejection covers a call whose capacity or
// compliance verdict is not permitted — the stub adapters always permit,
// so this uses a rejecting fake in their place.
func TestInitiateCall_ScreeningRejection(t *testing.T) {
	h := newHarness()
	h.svc = application.NewService(
		h.mediaGW, h.callStore, rejectingLicense{}, application.NewAlwaysPermitCompliance(),
		h.registry, 20, discardLogger(),
	)

	callID, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID: shareddomain.NewTenantID(), Direction: domain.Outbound,
		SourceNumber: "1000", DestNumber: "1001",
		SourceEndpointURI: "PJSIP/1000", DestEndpointURI: "PJSIP/1001",
	})
	require.NoError(t, err)

	saved := h.callStore.get(callID)
	require.NotNil(t, saved)
	assert.Equal(t, domain.CallTerminated, saved.State)
	assert.Contains(t, saved.TerminationReason, "capacity")
	assert.Empty(t, h.mediaGW.originateCalls, "a screened-out call must never originate")
}

type rejectingLicense struct{}

func (rejectingLicense) ValidateCapacity(context.Context, shareddomain.TenantID, string, int) (ports.CapacityVerdict, error) {
	return ports.CapacityVerdict{Permitted: false, Reason: "over capacity"}, nil
}

func (rejectingLicense) ReleaseCapacity(context.Context, string) error { return nil }

type failingLicense struct{}

func (failingLicense) ValidateCapacity(context.Context, shareddomain.TenantID, string, int) (ports.CapacityVerdict, error) {
	return ports.CapacityVerdict{}, errors.New("entitlement service unreachable")
}

func (failingLicense) ReleaseCapacity(context.Context, string) error { return nil }

// recordingLicense observes reservation and release so a test can assert
// the count returns to where it started, which is the property D-58
// exists to protect. A plain counter would hide a double release; the
// per-call map does not.
type recordingLicense struct {
	mu        sync.Mutex
	reserved  map[string]int
	released  map[string]int
	permitted bool
}

func newRecordingLicense() *recordingLicense {
	return &recordingLicense{reserved: map[string]int{}, released: map[string]int{}, permitted: true}
}

func (r *recordingLicense) ValidateCapacity(_ context.Context, _ shareddomain.TenantID, callID string, _ int) (ports.CapacityVerdict, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.permitted {
		return ports.CapacityVerdict{Permitted: false, Reason: "over capacity"}, nil
	}
	r.reserved[callID]++
	return ports.CapacityVerdict{Permitted: true}, nil
}

func (r *recordingLicense) ReleaseCapacity(_ context.Context, callID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.released[callID]++
	return nil
}

func (r *recordingLicense) counts(callID string) (reserved, released int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reserved[callID], r.released[callID]
}

type failingCompliance struct{}

func (failingCompliance) Evaluate(context.Context, shareddomain.TenantID, string) (ports.ComplianceVerdict, error) {
	return ports.ComplianceVerdict{}, errors.New("compliance service unreachable")
}

// TestInitiateCall_LicenseServiceFailure and
// TestInitiateCall_ComplianceServiceFailure cover the port *failing*
// (a network/db error), distinct from ApplyScreeningVerdict's own
// rejected-but-answered verdict path (TestInitiateCall_ScreeningRejection).
func TestInitiateCall_LicenseServiceFailure(t *testing.T) {
	h := newHarness()
	h.svc = application.NewService(
		h.mediaGW, h.callStore, failingLicense{}, application.NewAlwaysPermitCompliance(),
		h.registry, 20, discardLogger(),
	)
	_, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID: shareddomain.NewTenantID(), Direction: domain.Outbound,
		SourceNumber: "1000", DestNumber: "1001",
		SourceEndpointURI: "PJSIP/1000", DestEndpointURI: "PJSIP/1001",
	})
	assert.ErrorContains(t, err, "entitlement service unreachable")
}

func TestInitiateCall_ComplianceServiceFailure(t *testing.T) {
	h := newHarness()
	h.svc = application.NewService(
		h.mediaGW, h.callStore, h.license, failingCompliance{},
		h.registry, 20, discardLogger(),
	)
	_, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID: shareddomain.NewTenantID(), Direction: domain.Outbound,
		SourceNumber: "1000", DestNumber: "1001",
		SourceEndpointURI: "PJSIP/1000", DestEndpointURI: "PJSIP/1001",
	})
	assert.ErrorContains(t, err, "compliance service unreachable")
}

// denyCompliance refuses every evaluation and counts calls, so a test can
// prove the emergency path never consulted it.
type denyCompliance struct{ calls int }

func (d *denyCompliance) Evaluate(context.Context, shareddomain.TenantID, string) (ports.ComplianceVerdict, error) {
	d.calls++
	return ports.ComplianceVerdict{Permitted: false, Reason: "do-not-call"}, nil
}

// TestInitiateCall_EmergencyBypassesScreeningConsults is task 6.3 at unit
// level (INV-01, spec capacity-enforcement): with capacity refusing and
// compliance refusing, an emergency call still proceeds to Presenting,
// reserves nothing, and tears down cleanly — while the ordinary control
// is screened out. DestNumber "112" is a label only: identification is
// pbx-core's job (LLD-03); the flag stands in for it here.
func TestInitiateCall_EmergencyBypassesScreeningConsults(t *testing.T) {
	h := newHarness()
	h.license.permitted = false
	deny := &denyCompliance{}
	h.svc = application.NewService(
		h.mediaGW, h.callStore, h.license, deny,
		h.registry, 20, discardLogger(),
	)

	// Control first: without the flag, both refusals screen the call out.
	refused, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID: shareddomain.NewTenantID(), Direction: domain.Outbound,
		SourceNumber: "1000", DestNumber: "1001",
		SourceEndpointURI: "PJSIP/1000", DestEndpointURI: "PJSIP/1001",
	})
	require.NoError(t, err, "screened-out is a verdict, not an error")
	assert.Equal(t, domain.CallTerminated, h.callStore.get(refused).State)
	require.Equal(t, 1, deny.calls, "control must consult compliance or the test is vacuous")

	callID, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID: shareddomain.NewTenantID(), Direction: domain.Outbound,
		SourceNumber: "1000", DestNumber: "112", BypassScreening: true,
		SourceEndpointURI: "PJSIP/1000", DestEndpointURI: "PJSIP/1001",
	})
	require.NoError(t, err)
	assert.Equal(t, domain.CallPresenting, h.callStore.get(callID).State,
		"emergency proceeds past Screening with both consults refusing")
	assert.Len(t, h.mediaGW.originateCalls, 2, "both legs originated")
	reserved, _ := h.license.counts(callID.String())
	assert.Zero(t, reserved, "emergency takes no reservation")
	assert.Equal(t, 1, deny.calls, "compliance consulted once (control only), never for emergency")

	// Teardown lands on the documented no-op: nothing reserved, nothing freed.
	require.NoError(t, h.svc.HangupCall(context.Background(), callID, "test complete"))
	reserved, released := h.license.counts(callID.String())
	assert.Zero(t, reserved)
	assert.Equal(t, 1, released, "unconditional release fired and was a no-op")
}

// errLicense fails every check: the never-licensed installation, where
// there is no entitlement to consult at all and ValidateCapacity fails
// closed with an error rather than a refusing verdict.
type errLicense struct{}

func (errLicense) ValidateCapacity(context.Context, shareddomain.TenantID, string, int) (ports.CapacityVerdict, error) {
	return ports.CapacityVerdict{}, errors.New("no entitlement")
}

func (errLicense) ReleaseCapacity(context.Context, string) error { return nil }

// TestInitiateCall_EmergencyProceedsWhenLicensingErrors covers the
// fresh-installation path of task 6.3: with licensing erroring (not
// merely refusing), the ordinary setup fails with that error while the
// emergency call proceeds — the bypass sits before either consult and
// never distinguishes error from refusal.
func TestInitiateCall_EmergencyProceedsWhenLicensingErrors(t *testing.T) {
	h := newHarness()
	deny := &denyCompliance{}
	h.svc = application.NewService(
		h.mediaGW, h.callStore, errLicense{}, deny,
		h.registry, 20, discardLogger(),
	)

	_, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID: shareddomain.NewTenantID(), Direction: domain.Outbound,
		SourceNumber: "1000", DestNumber: "1001",
		SourceEndpointURI: "PJSIP/1000", DestEndpointURI: "PJSIP/1001",
	})
	require.Error(t, err, "no licence means no call path")

	callID, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID: shareddomain.NewTenantID(), Direction: domain.Outbound,
		SourceNumber: "1000", DestNumber: "112", BypassScreening: true,
		SourceEndpointURI: "PJSIP/1000", DestEndpointURI: "PJSIP/1001",
	})
	require.NoError(t, err)
	assert.Equal(t, domain.CallPresenting, h.callStore.get(callID).State)
	assert.Zero(t, deny.calls, "neither consult runs for emergency, error path included")
}

// TestParticipantAnswered_SaveFailure and
// TestHangupCall_DestroyBridgeFailure_StillTerminates cover
// persistAndPublish and finalizeTermination's own failure paths beyond
// what InitiateCall's tests already exercise.
func TestParticipantAnswered_SaveFailure(t *testing.T) {
	h := newHarness()
	callID := initiateTestCall(t, h)
	req := h.mediaGW.originateCalls[0]
	corr, ok := h.registry.Lookup(req.ChannelID)
	require.True(t, ok)

	h.callStore.failSave = errors.New("db unavailable")
	err := h.svc.ParticipantAnswered(context.Background(), corr.TenantID, corr.CallID, corr.ParticipantID, req.ChannelID)
	assert.ErrorContains(t, err, "db unavailable")
	_ = callID
}

func TestHangupCall_DestroyBridgeFailure_StillTerminates(t *testing.T) {
	h := newHarness()
	callID := initiateTestCall(t, h)
	answerBothParticipants(t, h, callID)
	h.mediaGW.failDestroyBridge = errors.New("bridge already gone")

	// DestroyBridge failing must not block the domain record from
	// reaching Terminated (finalizeTermination logs, does not return,
	// this specific error).
	err := h.svc.HangupCall(context.Background(), callID, "test")
	require.NoError(t, err)
	saved := h.callStore.get(callID)
	require.NotNil(t, saved)
	assert.Equal(t, domain.CallTerminated, saved.State)
}

// TestHangupCall_TerminatesAndIsImmutable covers task 6.2.
func TestHangupCall_TerminatesAndIsImmutable(t *testing.T) {
	h := newHarness()
	callID := initiateTestCall(t, h)
	answerBothParticipants(t, h, callID)

	err := h.svc.HangupCall(context.Background(), callID, "caller hung up")
	require.NoError(t, err)

	saved := h.callStore.get(callID)
	require.NotNil(t, saved)
	assert.Equal(t, domain.CallTerminated, saved.State)
	assert.Equal(t, "caller hung up", saved.TerminationReason)
	assert.Len(t, h.mediaGW.destroyedBridges, 1)

	err = h.svc.HangupCall(context.Background(), callID, "again")
	assert.ErrorIs(t, err, application.ErrCallNotFound, "a Terminated call is removed from the in-flight set")
}

// HangupCall must release the legs on the engine, not only the bridge:
// destroying the bridge alone left both phones on the line with media
// flowing while the call read Terminated (pbx-call-placement UAT).
func TestHangupCall_ReleasesEveryLegOnTheEngine(t *testing.T) {
	h := newHarness()
	callID := initiateTestCall(t, h)
	answerBothParticipants(t, h, callID)

	require.NoError(t, h.svc.HangupCall(context.Background(), callID, "api hangup"))
	assert.Len(t, h.mediaGW.destroyedChans, 2, "both legs are hung up")
	for _, ref := range h.mediaGW.destroyedChans {
		assert.True(t, strings.HasPrefix(string(ref), "atsa-part-"), "addressed by the channel each leg was originated with")
	}
	originated := map[string]bool{}
	for _, o := range h.mediaGW.originateCalls {
		originated[o.ChannelID] = true
	}
	for _, ref := range h.mediaGW.destroyedChans {
		assert.True(t, originated[string(ref)], "%s must be a channel this call originated", ref)
	}
}

// A call hung up while still ringing releases its ringing legs too.
func TestHangupCall_ReleasesRingingLegs(t *testing.T) {
	h := newHarness()
	callID := initiateTestCall(t, h)

	require.NoError(t, h.svc.HangupCall(context.Background(), callID, "abandoned"))
	assert.Len(t, h.mediaGW.destroyedChans, 2, "legs that never answered are released as well")
}

// TestParticipantLeft_LastConnectedTerminates covers the natural
// hangup path (ChannelDestroyed events, not an explicit HangupCall):
// disconnecting the last connected participant reaches Terminated.
func TestParticipantLeft_LastConnectedTerminates(t *testing.T) {
	h := newHarness()
	callID := initiateTestCall(t, h)
	answerBothParticipants(t, h, callID)

	var corrs []acl.Correlation
	for _, req := range h.mediaGW.originateCalls {
		corr, ok := h.registry.Lookup(req.ChannelID)
		require.True(t, ok)
		corrs = append(corrs, corr)
	}

	ctx := context.Background()
	require.NoError(t, h.svc.ParticipantLeft(ctx, corrs[0].TenantID, corrs[0].CallID, corrs[0].ParticipantID))

	// One party leaving ends a two-party call, and the OTHER party's leg
	// is released on the engine — not left on a dead bridge, in silence,
	// accruing usage.
	saved := h.callStore.get(callID)
	require.NotNil(t, saved)
	assert.Equal(t, domain.CallTerminated, saved.State)
	assert.Equal(t, "normal clearing", saved.TerminationReason)
	require.Len(t, h.mediaGW.destroyedChans, 1, "the remaining party's leg is hung up")
	assert.Equal(t, "atsa-part-"+corrs[1].ParticipantID, string(h.mediaGW.destroyedChans[0]))
	for _, p := range saved.Participants {
		assert.Equal(t, domain.ParticipantDisconnected, p.State, "nobody is left connected")
	}

	// The second leg's own ChannelDestroyed then arrives for a call that
	// is already over: the expected echo, not a second ending — and not
	// an error either (phase-a-hardening task 5.1: it was logged at ERROR
	// after every hang-up).
	require.NoError(t, h.svc.ParticipantLeft(ctx, corrs[1].TenantID, corrs[1].CallID, corrs[1].ParticipantID))
	again := h.callStore.get(callID)
	assert.Equal(t, domain.CallTerminated, again.State, "the ended call is untouched")
	assert.Equal(t, "normal clearing", again.TerminationReason)
	assert.Len(t, h.mediaGW.destroyedChans, 1, "nothing more is released")
}

// TestParticipantLeft_NeverAnswered_TerminatesDirectly covers the
// "Destination does not answer" path: a leg destroyed (e.g. Asterisk's
// own alerting timeout) before the call ever reached Active terminates
// the whole call directly, never via DisconnectParticipant's mid-call
// path (spec: "the call moves to Terminated without ever reaching
// Active, and no usage is recorded for that attempt").
func TestParticipantLeft_NeverAnswered_TerminatesDirectly(t *testing.T) {
	h := newHarness()
	callID := initiateTestCall(t, h)

	req := h.mediaGW.originateCalls[0]
	corr, ok := h.registry.Lookup(req.ChannelID)
	require.True(t, ok)

	err := h.svc.ParticipantLeft(context.Background(), corr.TenantID, corr.CallID, corr.ParticipantID)
	require.NoError(t, err)

	saved := h.callStore.get(callID)
	require.NotNil(t, saved)
	assert.Equal(t, domain.CallTerminated, saved.State)
	assert.Empty(t, h.callStore.usageTicks, "no usage for a leg that never connected")
	_ = callID
}

// TestNotImplementedMethods covers AnswerParticipant, HoldParticipant,
// and TransferParticipant: not built in this change (LLD-01 §1), but
// must fail loudly and identifiably, never silently no-op.
func TestNotImplementedMethods(t *testing.T) {
	h := newHarness()
	ctx := context.Background()

	err := h.svc.AnswerParticipant(ctx, shareddomain.NewCallID(), shareddomain.NewParticipantID())
	assert.ErrorIs(t, err, application.ErrNotImplemented)

	err = h.svc.HoldParticipant(ctx, shareddomain.NewCallID(), shareddomain.NewParticipantID())
	assert.ErrorIs(t, err, application.ErrNotImplemented)

	err = h.svc.TransferParticipant(ctx, ports.TransferCommand{})
	assert.ErrorIs(t, err, application.ErrNotImplemented)
}

// TestInitiateCall_OriginateFailure covers a MediaGateway failure during
// origination: the error must propagate, not be swallowed.
func TestInitiateCall_OriginateFailure(t *testing.T) {
	h := newHarness()
	h.mediaGW.failOriginate = errors.New("asterisk unreachable")

	_, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID: shareddomain.NewTenantID(), Direction: domain.Outbound,
		SourceNumber: "1000", DestNumber: "1001",
		SourceEndpointURI: "PJSIP/1000", DestEndpointURI: "PJSIP/1001",
	})
	assert.ErrorContains(t, err, "asterisk unreachable")
}

func TestInitiateCall_SaveCallFailure(t *testing.T) {
	h := newHarness()
	h.callStore.failSave = errors.New("db unavailable")

	_, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID: shareddomain.NewTenantID(), Direction: domain.Outbound,
		SourceNumber: "1000", DestNumber: "1001",
		SourceEndpointURI: "PJSIP/1000", DestEndpointURI: "PJSIP/1001",
	})
	assert.ErrorContains(t, err, "db unavailable")
}

func TestInitiateCall_ChannelHistoryFailure(t *testing.T) {
	h := newHarness()
	h.callStore.failAddChanHistory = errors.New("db write failed")

	_, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID: shareddomain.NewTenantID(), Direction: domain.Outbound,
		SourceNumber: "1000", DestNumber: "1001",
		SourceEndpointURI: "PJSIP/1000", DestEndpointURI: "PJSIP/1001",
	})
	assert.ErrorContains(t, err, "db write failed")
}

// TestParticipantAnswered_UnknownCall / TestParticipantLeft_UnknownCall
// cover an ARI event for a call this process has no in-flight record of
// (e.g. after a restart — an accepted limitation, see LLD-01 §9).
func TestParticipantAnswered_UnknownCall(t *testing.T) {
	h := newHarness()
	err := h.svc.ParticipantAnswered(context.Background(), "tenant-1", shareddomain.NewCallID().String(), shareddomain.NewParticipantID().String(), "chan1")
	assert.ErrorIs(t, err, application.ErrCallNotFound)
}

func TestParticipantAnswered_BadCallID(t *testing.T) {
	h := newHarness()
	err := h.svc.ParticipantAnswered(context.Background(), "tenant-1", "not-a-uuid", shareddomain.NewParticipantID().String(), "chan1")
	assert.Error(t, err)
}

func TestParticipantAnswered_BadParticipantID(t *testing.T) {
	h := newHarness()
	err := h.svc.ParticipantAnswered(context.Background(), "tenant-1", shareddomain.NewCallID().String(), "not-a-uuid", "chan1")
	assert.Error(t, err)
}

// TestInitiateCall_BridgeCreateFailure: the bridge is created inside
// InitiateCall itself, before either leg is originated (real-Asterisk
// SDP timing — see EventLoop's doc comment), so a bridge-create failure
// surfaces there, not later from ParticipantAnswered.
func TestInitiateCall_BridgeCreateFailure(t *testing.T) {
	h := newHarness()
	h.mediaGW.failCreateBridge = errors.New("bridge create failed")

	_, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID:          shareddomain.NewTenantID(),
		Direction:         domain.Outbound,
		SourceNumber:      "1000",
		DestNumber:        "1001",
		SourceEndpointURI: "PJSIP/1000",
		DestEndpointURI:   "PJSIP/1001",
	})
	assert.ErrorContains(t, err, "bridge create failed")
	assert.Empty(t, h.mediaGW.originateCalls, "must not originate either leg once the bridge can't be created")
}

func TestParticipantAnswered_AddToBridgeFailure(t *testing.T) {
	h := newHarness()
	callID := initiateTestCall(t, h)
	h.mediaGW.failAddToBridge = errors.New("add to bridge failed")

	req := h.mediaGW.originateCalls[0]
	corr, ok := h.registry.Lookup(req.ChannelID)
	require.True(t, ok)

	err := h.svc.ParticipantAnswered(context.Background(), corr.TenantID, corr.CallID, corr.ParticipantID, req.ChannelID)
	assert.ErrorContains(t, err, "add to bridge failed")
	_ = callID
}

// A leg leaving a call this process holds no record of — already ended,
// or from before a restart — has nothing to act on: it is not an error.
func TestParticipantLeft_UnknownCall(t *testing.T) {
	h := newHarness()
	err := h.svc.ParticipantLeft(context.Background(), "tenant-1", shareddomain.NewCallID().String(), shareddomain.NewParticipantID().String())
	assert.NoError(t, err)
	assert.Empty(t, h.mediaGW.destroyedChans)
	assert.Empty(t, h.callStore.calls, "nothing is recorded")
}

func TestParticipantLeft_BadCallID(t *testing.T) {
	h := newHarness()
	err := h.svc.ParticipantLeft(context.Background(), "tenant-1", "not-a-uuid", shareddomain.NewParticipantID().String())
	assert.Error(t, err)
}

func TestParticipantLeft_BadParticipantID(t *testing.T) {
	h := newHarness()
	err := h.svc.ParticipantLeft(context.Background(), "tenant-1", shareddomain.NewCallID().String(), "not-a-uuid")
	assert.Error(t, err)
}

func TestParticipantLeft_UnknownParticipantOnCall(t *testing.T) {
	h := newHarness()
	callID := initiateTestCall(t, h)
	answerBothParticipants(t, h, callID)

	err := h.svc.ParticipantLeft(context.Background(), "tenant-1", callID.String(), shareddomain.NewParticipantID().String())
	assert.Error(t, err)
}

func TestHangupCall_UnknownCall(t *testing.T) {
	h := newHarness()
	err := h.svc.HangupCall(context.Background(), shareddomain.NewCallID(), "reason")
	assert.ErrorIs(t, err, application.ErrCallNotFound)
}

func TestHangupCall_RecordUsageFailure_StillTerminates(t *testing.T) {
	h := newHarness()
	callID := initiateTestCall(t, h)
	answerBothParticipants(t, h, callID)
	rewindAnsweredAt(t, h, callID, 5*time.Second) // ensure GenerateUsageTicks actually produces ticks
	h.callStore.failRecordUsage = errors.New("usage write failed")

	// recordUsageForParticipant's error is logged, not fatal — a usage
	// write failure must never block the call from reaching Terminated.
	err := h.svc.HangupCall(context.Background(), callID, "test")
	require.NoError(t, err)

	saved := h.callStore.get(callID)
	require.NotNil(t, saved)
	assert.Equal(t, domain.CallTerminated, saved.State)
}

// TestUsageTicks_RecordedOnDisconnect covers task 6.3: continuous,
// non-duplicated per-second usage ticks for a Connected participant,
// persisted via CallStore when its connected interval ends.
//
// answerBothParticipants and HangupCall below happen microseconds apart
// in a unit test, so real elapsed time would round down to zero whole
// seconds and produce no ticks — not a bug in the scheduling, just an
// unrealistic clock for a fast unit test. The fake CallStore holds the
// same *domain.Call pointer the Service mutates (SaveCall never copies),
// so rewinding each participant's AnsweredAt here simulates a real
// multi-second connected interval deterministically, with no sleep.
func TestUsageTicks_RecordedOnDisconnect(t *testing.T) {
	h := newHarness()
	callID := initiateTestCall(t, h)
	answerBothParticipants(t, h, callID)

	rewindAnsweredAt(t, h, callID, 5*time.Second)

	require.NoError(t, h.svc.HangupCall(context.Background(), callID, "test teardown"))

	require.NotEmpty(t, h.callStore.usageTicks, "two participants were connected: ticks must exist")

	seen := make(map[string]bool)
	for _, tick := range h.callStore.usageTicks {
		key := tick.ParticipantID.String() + "|" + tick.SecondTS.String()
		assert.False(t, seen[key], "duplicate usage tick: %s", key)
		seen[key] = true
		assert.Equal(t, callID, tick.CallID)
	}
}

// TestCapacityIsReleasedOnEveryTerminationRoute is task 4.2 and the
// telephony half of D-58.
//
// A call that reserved a channel must return it however it ends. The
// failure mode this guards is quiet and expensive: a route that forgets
// to release leaves the count high, so the installation refuses calls it
// should permit, and nothing indicates why.
func TestCapacityIsReleasedOnEveryTerminationRoute(t *testing.T) {
	ctx := context.Background()

	t.Run("normal hangup", func(t *testing.T) {
		h := newHarness()
		callID := initiateTestCall(t, h)

		require.NoError(t, h.svc.HangupCall(ctx, callID, "caller hung up"))

		reserved, released := h.license.counts(callID.String())
		assert.Equal(t, 1, reserved)
		assert.Equal(t, 1, released, "a completed call returns its channel")
	})

	t.Run("last participant leaves", func(t *testing.T) {
		h := newHarness()
		callID := initiateTestCall(t, h)
		call := h.callStore.get(callID)
		require.NotNil(t, call)

		for _, p := range call.Participants {
			_ = h.svc.ParticipantLeft(ctx, "", callID.String(), p.ID.String())
		}

		_, released := h.license.counts(callID.String())
		assert.Equal(t, 1, released, "a call ended by its last participant returns its channel")
	})

	t.Run("terminating twice releases once", func(t *testing.T) {
		h := newHarness()
		callID := initiateTestCall(t, h)

		require.NoError(t, h.svc.HangupCall(ctx, callID, "caller hung up"))
		// A second termination signal for the same call — a duplicate
		// StasisEnd, a retried hangup, an ACL redelivery.
		_ = h.svc.HangupCall(ctx, callID, "caller hung up again")

		_, released := h.license.counts(callID.String())
		assert.Equal(t, 1, released,
			"terminating twice must free one channel, not two — under-counting permits calls that should be refused")
	})
}

// TestScreenedOutCallReleasesNothing: a call refused at Screening never
// reserved anything, so its termination must not free someone else's
// channel.
func TestScreenedOutCallReleasesNothing(t *testing.T) {
	h := newHarness()
	h.license.permitted = false
	h.svc = application.NewService(
		h.mediaGW, h.callStore, h.license, application.NewAlwaysPermitCompliance(),
		h.registry, 20, discardLogger(),
	)

	callID, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID: shareddomain.NewTenantID(), Direction: domain.Outbound,
		SourceNumber: "1000", DestNumber: "1001",
		SourceEndpointURI: "PJSIP/1000", DestEndpointURI: "PJSIP/1001",
	})
	require.NoError(t, err)

	reserved, _ := h.license.counts(callID.String())
	assert.Zero(t, reserved, "a refused call consumes no channel")
}

// --- arriving calls (pbx-inbound-and-emergency task 2.2) --------------------

// fakeInboundRouter stands in for pbx-core's router: telephony owns the
// port, so the fake lives on this side of the seam (the same arrangement
// as BypassScreening in InitiateCallCommand).
type fakeInboundRouter struct {
	mu           sync.Mutex
	decision     ports.InboundDecision
	err          error
	calls        []ports.InboundRequest
	continueRes  ports.IVRResolution
	continueErr  error
	continueFn   func(ports.ContinueRequest) (ports.IVRResolution, error)
	continueReqs []ports.ContinueRequest
}

func (f *fakeInboundRouter) ResolveInbound(_ context.Context, req ports.InboundRequest) (ports.InboundDecision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req)
	return f.decision, f.err
}

func (f *fakeInboundRouter) Continue(_ context.Context, req ports.ContinueRequest) (ports.IVRResolution, error) {
	f.mu.Lock()
	f.continueReqs = append(f.continueReqs, req)
	fn := f.continueFn
	res, err := f.continueRes, f.continueErr
	f.mu.Unlock()
	if fn != nil {
		return fn(req)
	}
	return res, err
}

func connectDecision() ports.InboundDecision {
	return ports.InboundDecision{DestinationURI: "PJSIP/1001", Direction: domain.Inbound}
}

// arrivedHarness wires a harness whose Service consults router for
// arriving calls.
func arrivedHarness(router ports.InboundRouter) *harness {
	h := newHarness()
	h.svc.SetInboundRouter(router)
	return h
}

// lastSavedCall returns the single call the fake store holds. Arriving
// calls allocate their own ID inside CallArrived, so tests cannot name
// it up front — but each test creates exactly one.
func lastSavedCall(t *testing.T, h *harness) *domain.Call {
	t.Helper()
	h.callStore.mu.Lock()
	defer h.callStore.mu.Unlock()
	require.Len(t, h.callStore.calls, 1, "exactly one call should be persisted")
	for _, c := range h.callStore.calls {
		return c
	}
	return nil
}

func arriveTestCall(t *testing.T, h *harness, tenant string) {
	t.Helper()
	err := h.svc.CallArrived(context.Background(), tenant, "e_caller", "", "2000", "+1555000111", "chan-arriving")
	require.NoError(t, err)
}

// finishEveryPrompt makes the engine report every prompt finished as soon
// as it starts, overtaking the play response (the buffered path). A
// menu's no-input timer starts only when its prompt finishes
// (ivr-caller-feedback 1.5), so a test of the timeout needs the finish.
func finishEveryPrompt(h *harness) {
	h.mediaGW.mu.Lock()
	defer h.mediaGW.mu.Unlock()
	h.mediaGW.onPlayback = func(id string) {
		_ = h.svc.IVRPlaybackFinished(context.Background(), "chan-arriving", id)
	}
}

// TestCallArrived_ConnectsToActive covers the arriving-call happy path:
// router connects, caller hears ringing, destination originates, and the
// destination answering answers the caller and bridges both to Active.
func TestCallArrived_ConnectsToActive(t *testing.T) {
	router := &fakeInboundRouter{decision: connectDecision()}
	h := arrivedHarness(router)
	tenant := shareddomain.NewTenantID()
	arriveTestCall(t, h, tenant.String())

	require.Len(t, router.calls, 1, "the router decides every arriving call")
	assert.Equal(t, tenant, router.calls[0].TenantID)
	assert.Equal(t, "e_caller", router.calls[0].SourceEndpoint)
	assert.Equal(t, "2000", router.calls[0].Dialled)
	assert.Equal(t, "+1555000111", router.calls[0].CallerNumber)
	assert.NotEmpty(t, router.calls[0].CallID)

	saved := lastSavedCall(t, h)
	assert.Equal(t, domain.CallPresenting, saved.State)
	require.Len(t, saved.Participants, 2, "caller plus originated destination")
	assert.Equal(t, []ports.ChannelRef{"chan-arriving"}, h.mediaGW.rungChans, "caller hears ringing while the destination sets up")
	require.Len(t, h.mediaGW.originateCalls, 1, "only the destination leg is originated")
	assert.Equal(t, "PJSIP/1001", h.mediaGW.originateCalls[0].EndpointURI)
	assert.Empty(t, h.mediaGW.answeredChans, "caller is answered only when the far end answers, so it hears ringing, not early media")

	corr, ok := h.registry.Lookup(h.mediaGW.originateCalls[0].ChannelID)
	require.True(t, ok, "destination leg is correlated under its originated id")
	require.NoError(t, h.svc.ParticipantAnswered(context.Background(), corr.TenantID, corr.CallID, corr.ParticipantID, h.mediaGW.originateCalls[0].ChannelID))

	saved = lastSavedCall(t, h)
	assert.Equal(t, domain.CallActive, saved.State, "caller answered + both bridged: Active by the two-connected rule")
	assert.Equal(t, []ports.ChannelRef{"chan-arriving"}, h.mediaGW.answeredChans)
	require.Len(t, h.mediaGW.addedToBridge, 2, "destination and caller share one bridge")
	assert.Equal(t, h.mediaGW.addedToBridge[0].bridgeID, h.mediaGW.addedToBridge[1].bridgeID)
}

// TestCallArrived_RecordsTheRoutersDirectionAndCaller covers
// phase-a-hardening task 1.1: the router decides what an arriving call is
// — a desk phone calling another extension is INTERNAL, from that
// extension's number, not from the engine endpoint the channel carried —
// and an empty caller keeps the channel's own number (a carrier call).
func TestCallArrived_RecordsTheRoutersDirectionAndCaller(t *testing.T) {
	cases := []struct {
		name       string
		decision   ports.InboundDecision
		wantDir    domain.Direction
		wantSource string
	}{
		{
			name:       "desk phone to extension",
			decision:   ports.InboundDecision{DestinationURI: "PJSIP/1002", Direction: domain.Internal, CallerNumber: "1001", CallerName: "Reception"},
			wantDir:    domain.Internal,
			wantSource: "1001",
		},
		{
			name:       "carrier call keeps the channel's number",
			decision:   connectDecision(),
			wantDir:    domain.Inbound,
			wantSource: "+1555000111",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := arrivedHarness(&fakeInboundRouter{decision: tc.decision})
			arriveTestCall(t, h, shareddomain.NewTenantID().String())

			saved := lastSavedCall(t, h)
			assert.Equal(t, tc.wantDir, saved.Direction)
			assert.Equal(t, tc.wantSource, saved.SourceNumber)
			assert.Equal(t, "2000", saved.DestNumber, "the dialled number is unchanged")
		})
	}
}

// TestCallArrived_PresentsTheCallerToTheDestination covers
// phase-a-hardening task 1.3: the ringing phone is shown who is calling
// (it showed "anonymous"). A user-entered display name or a carrier's
// caller number can never rewrite the presented number: the characters
// that delimit or escape the engine's "name" <number> form are dropped.
func TestCallArrived_PresentsTheCallerToTheDestination(t *testing.T) {
	cases := []struct {
		name     string
		decision ports.InboundDecision
		want     string
	}{
		{"extension with a name", ports.InboundDecision{DestinationURI: "PJSIP/1002", Direction: domain.Internal, CallerNumber: "1001", CallerName: "Reception"}, `"Reception" <1001>`},
		{"extension without a name", ports.InboundDecision{DestinationURI: "PJSIP/1002", Direction: domain.Internal, CallerNumber: "1001"}, "<1001>"},
		{"carrier caller", connectDecision(), "<+1555000111>"},
		{"hostile name", ports.InboundDecision{DestinationURI: "PJSIP/1002", Direction: domain.Internal, CallerNumber: "1001", CallerName: "Boss\" <999> \\\n\x00x"}, `"Boss 999 x" <1001>`},
		{"hostile number", ports.InboundDecision{DestinationURI: "PJSIP/1002", Direction: domain.Inbound, CallerNumber: "12<3>\"4 5"}, "<12345>"},
		{"nothing presentable", ports.InboundDecision{DestinationURI: "PJSIP/1002", Direction: domain.Inbound, CallerNumber: "<>"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := arrivedHarness(&fakeInboundRouter{decision: tc.decision})
			arriveTestCall(t, h, shareddomain.NewTenantID().String())

			require.Len(t, h.mediaGW.originateCalls, 1)
			assert.Equal(t, tc.want, h.mediaGW.originateCalls[0].CallerID)
		})
	}
}

// TestInitiateCall_PresentsNoCallerID pins the other half of task 1.3:
// API-placed calls are unchanged — their legs carry no caller ID.
func TestInitiateCall_PresentsNoCallerID(t *testing.T) {
	h := newHarness()
	initiateTestCall(t, h)
	require.Len(t, h.mediaGW.originateCalls, 2)
	for _, req := range h.mediaGW.originateCalls {
		assert.Empty(t, req.CallerID)
	}
}

// TestCallArrived_Refusals covers every router refusal cause: the
// channel is rejected with the mapped cause, the call terminates with
// the reason, and no other leg is ever originated.
func TestCallArrived_Refusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cause  ports.RefusalCause
		reason string
	}{
		{"not found", ports.RefusalNotFound, "inbound call refused: destination not found"},
		{"unavailable", ports.RefusalUnavailable, "inbound call refused: no capacity"},
		{"forbidden", ports.RefusalForbidden, "inbound call refused: compliance rejected the call"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := &fakeInboundRouter{decision: ports.InboundDecision{Refuse: tc.cause}}
			h := arrivedHarness(router)
			arriveTestCall(t, h, shareddomain.NewTenantID().String())

			require.Len(t, h.mediaGW.rejectedChans, 1)
			assert.Equal(t, ports.ChannelRef("chan-arriving"), h.mediaGW.rejectedChans[0].channelRef)
			assert.Equal(t, tc.cause, h.mediaGW.rejectedChans[0].cause)
			saved := lastSavedCall(t, h)
			assert.Equal(t, domain.CallTerminated, saved.State)
			assert.Equal(t, tc.reason, saved.TerminationReason)
			assert.Empty(t, h.mediaGW.originateCalls, "a refused call originates no other leg")
			assert.Empty(t, h.mediaGW.rungChans, "a refused call never rings")
		})
	}
}

// TestCallArrived_ScreeningRefusals covers Screening on the arrived
// path: a capacity refusal is a 503 (Unavailable) and a compliance
// refusal a 403 (Forbidden).
func TestCallArrived_ScreeningRefusals(t *testing.T) {
	t.Run("capacity refused", func(t *testing.T) {
		h := arrivedHarness(&fakeInboundRouter{decision: connectDecision()})
		h.license.permitted = false
		arriveTestCall(t, h, shareddomain.NewTenantID().String())

		require.Len(t, h.mediaGW.rejectedChans, 1)
		assert.Equal(t, ports.RefusalUnavailable, h.mediaGW.rejectedChans[0].cause)
		assert.Equal(t, domain.CallTerminated, lastSavedCall(t, h).State)
		assert.Empty(t, h.mediaGW.originateCalls)
	})

	t.Run("compliance refused", func(t *testing.T) {
		h := arrivedHarness(&fakeInboundRouter{decision: connectDecision()})
		deny := &denyCompliance{}
		h.svc = application.NewService(
			h.mediaGW, h.callStore, h.license, deny,
			h.registry, 20, discardLogger(),
		)
		h.svc.SetInboundRouter(&fakeInboundRouter{decision: connectDecision()})
		arriveTestCall(t, h, shareddomain.NewTenantID().String())

		require.Len(t, h.mediaGW.rejectedChans, 1)
		assert.Equal(t, ports.RefusalForbidden, h.mediaGW.rejectedChans[0].cause)
		assert.Equal(t, domain.CallTerminated, lastSavedCall(t, h).State)
	})
}

// TestCallArrived_BypassSkipsScreeningUnderExhaustion covers the
// emergency path: a bypassed call connects with licensed capacity
// exhausted, consulting neither capacity nor compliance.
func TestCallArrived_BypassSkipsScreeningUnderExhaustion(t *testing.T) {
	router := &fakeInboundRouter{decision: ports.InboundDecision{
		DestinationURI: "PJSIP/1001", Direction: domain.Inbound, BypassScreening: true,
	}}
	h := arrivedHarness(router)
	h.license.permitted = false
	deny := &denyCompliance{}
	h.svc = application.NewService(
		h.mediaGW, h.callStore, h.license, deny,
		h.registry, 20, discardLogger(),
	)
	h.svc.SetInboundRouter(router)

	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	assert.Equal(t, domain.CallPresenting, lastSavedCall(t, h).State)
	assert.Len(t, h.mediaGW.originateCalls, 1)
	assert.Zero(t, deny.calls, "a bypassed call never consults compliance")
}

// TestCallArrived_CallerHangupWhileRingingReleasesDestination covers the
// race the design calls out: the caller leaves before the destination
// answers, so the still-ringing destination leg must be released rather
// than ringing forever for a call that no longer exists.
func TestCallArrived_CallerHangupWhileRingingReleasesDestination(t *testing.T) {
	h := arrivedHarness(&fakeInboundRouter{decision: connectDecision()})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())
	require.Len(t, h.mediaGW.originateCalls, 1)
	destChannelID := h.mediaGW.originateCalls[0].ChannelID

	corr, ok := h.registry.Lookup("chan-arriving")
	require.True(t, ok, "arriving caller is correlated under its own channel id")
	require.NoError(t, h.svc.ParticipantLeft(context.Background(), corr.TenantID, corr.CallID, corr.ParticipantID))

	assert.Equal(t, domain.CallTerminated, lastSavedCall(t, h).State)
	assert.Contains(t, h.mediaGW.destroyedChans, ports.ChannelRef(destChannelID),
		"the ringing destination leg is released on caller hangup")
}

// TestCallArrived_RouterErrorRefuses covers the router failing: the call
// is refused (Unavailable — retryable, never a wrong 404) rather than
// left hanging in silence.
func TestCallArrived_RouterErrorRefuses(t *testing.T) {
	router := &fakeInboundRouter{err: errors.New("router store unreachable")}
	h := arrivedHarness(router)
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.Len(t, h.mediaGW.rejectedChans, 1)
	assert.Equal(t, ports.RefusalUnavailable, h.mediaGW.rejectedChans[0].cause)
	assert.Equal(t, domain.CallTerminated, lastSavedCall(t, h).State)
	assert.Empty(t, h.mediaGW.originateCalls)
}

// TestCallArrived_NoTenantVariableRefusesWithoutRouter covers design D1:
// a channel carrying no tenant never reaches the router and is refused
// NotFound (404).
func TestCallArrived_NoTenantVariableRefusesWithoutRouter(t *testing.T) {
	router := &fakeInboundRouter{decision: connectDecision()}
	h := arrivedHarness(router)

	require.NoError(t, h.svc.CallArrived(context.Background(), "", "e_caller", "", "2000", "+1555000111", "chan-unknown"))
	require.NoError(t, h.svc.CallArrived(context.Background(), "not-a-uuid", "e_caller", "", "2000", "+1555000111", "chan-garbage"))

	assert.Empty(t, router.calls, "no tenant means no routing decision to make")
	require.Len(t, h.mediaGW.rejectedChans, 2)
	for _, r := range h.mediaGW.rejectedChans {
		assert.Equal(t, ports.RefusalNotFound, r.cause)
	}
	assert.Empty(t, h.mediaGW.originateCalls)
}

// TestCallArrived_DefaultRouterRefusesNotFound covers LLD-03 DoD 15 at
// unit level: a Service wired with no pbx-core refuses every arriving
// call as not found (the e2e half — the walking-skeleton suites passing
// unmodified — is task 2.4's gate).
func TestCallArrived_DefaultRouterRefusesNotFound(t *testing.T) {
	h := newHarness()
	require.NoError(t, h.svc.CallArrived(context.Background(),
		shareddomain.NewTenantID().String(), "e_caller", "", "2000", "+1555000111", "chan-arriving"))

	require.Len(t, h.mediaGW.rejectedChans, 1)
	assert.Equal(t, ports.RefusalNotFound, h.mediaGW.rejectedChans[0].cause)
	assert.Empty(t, h.mediaGW.originateCalls)
}

// connectArrived drives an arriving call to Active and returns it with
// the destination leg's correlation.
func connectArrived(t *testing.T, h *harness) (*domain.Call, acl.Correlation) {
	t.Helper()
	arriveTestCall(t, h, shareddomain.NewTenantID().String())
	corr, ok := h.registry.Lookup(h.mediaGW.originateCalls[0].ChannelID)
	require.True(t, ok)
	require.NoError(t, h.svc.ParticipantAnswered(context.Background(), corr.TenantID, corr.CallID, corr.ParticipantID,
		h.mediaGW.originateCalls[0].ChannelID))
	call := lastSavedCall(t, h)
	require.Equal(t, domain.CallActive, call.State)
	return call, corr
}

// HangupCall on an arrived call releases the caller's REAL channel — the
// one Asterisk assigned — not the atsa-part-<id> name originated legs
// use. It used to resolve the caller's channel after finalizing, by which
// point the arrived record was already deleted, so the fallback named a
// channel that does not exist and the caller stayed on the line.
func TestHangupCall_ArrivedReleasesTheCallersOwnChannel(t *testing.T) {
	h := arrivedHarness(&fakeInboundRouter{decision: connectDecision()})
	call, _ := connectArrived(t, h)

	require.NoError(t, h.svc.HangupCall(context.Background(), call.ID, "api hangup"))
	assert.Contains(t, h.mediaGW.destroyedChans, ports.ChannelRef("chan-arriving"), "the arrived caller's own channel is hung up")
	assert.Contains(t, h.mediaGW.destroyedChans, ports.ChannelRef(h.mediaGW.originateCalls[0].ChannelID), "and the destination's")
}

// The destination hanging up an arrived call releases the caller.
func TestParticipantLeft_DestinationLeavingReleasesArrivedCaller(t *testing.T) {
	h := arrivedHarness(&fakeInboundRouter{decision: connectDecision()})
	call, corr := connectArrived(t, h)

	require.NoError(t, h.svc.ParticipantLeft(context.Background(), corr.TenantID, corr.CallID, corr.ParticipantID))
	assert.Equal(t, []ports.ChannelRef{"chan-arriving"}, h.mediaGW.destroyedChans,
		"the caller is released, not left on a dead bridge")
	assert.Equal(t, domain.CallTerminated, h.callStore.get(call.ID).State)
}

// The caller hanging up an arrived call releases the destination.
func TestParticipantLeft_ArrivedCallerLeavingReleasesDestination(t *testing.T) {
	h := arrivedHarness(&fakeInboundRouter{decision: connectDecision()})
	call, corr := connectArrived(t, h)

	var caller shareddomain.ParticipantID
	for _, p := range call.Participants {
		if p.ID.String() != corr.ParticipantID {
			caller = p.ID
		}
	}
	require.NoError(t, h.svc.ParticipantLeft(context.Background(), corr.TenantID, corr.CallID, caller.String()))
	assert.Equal(t, []ports.ChannelRef{ports.ChannelRef(h.mediaGW.originateCalls[0].ChannelID)}, h.mediaGW.destroyedChans)
	assert.Equal(t, domain.CallTerminated, h.callStore.get(call.ID).State)
}

type fakeAttributor struct {
	got ports.AttributionRequest
	out ports.Attribution
	err error
}

func (f *fakeAttributor) Attribute(_ context.Context, req ports.AttributionRequest) (ports.Attribution, error) {
	f.got = req
	return f.out, f.err
}

// D-77: a channel on the shared carrier ingress names no tenant. It is
// attributed before anything is recorded — and recorded only once it is,
// under the attributed tenant, with the router treating it as arriving on
// the attributed trunk. A refusal or a failed lookup writes nothing.
func TestCallArrived_TheCarrierIngressIsAttributedFirst(t *testing.T) {
	tenant := shareddomain.NewTenantID()

	t.Run("attributed", func(t *testing.T) {
		router := &fakeInboundRouter{decision: connectDecision()}
		h := arrivedHarness(router)
		attributor := &fakeAttributor{out: ports.Attribution{Applies: true, TenantID: tenant, SourceEndpoint: "t_0123"}}
		h.svc.SetInboundAttributor(attributor)
		require.NoError(t, h.svc.CallArrived(context.Background(), "", "carrier-ingress", "203.0.113.9:5060", "+442071234599", "+15550001", "chan-ingress"))

		assert.Equal(t, ports.AttributionRequest{SourceEndpoint: "carrier-ingress", SourceAddress: "203.0.113.9:5060", Dialled: "+442071234599"}, attributor.got)
		call := lastSavedCall(t, h)
		assert.Equal(t, tenant, call.TenantID, "recorded under the attributed tenant")
		require.Len(t, router.calls, 1)
		assert.Equal(t, tenant, router.calls[0].TenantID)
		assert.Equal(t, "t_0123", router.calls[0].SourceEndpoint, "routed as the attributed trunk's call")
		assert.Empty(t, h.mediaGW.rejectedChans)
	})

	for name, tc := range map[string]struct {
		attributor *fakeAttributor
		want       ports.RefusalCause
	}{
		"refused":      {&fakeAttributor{out: ports.Attribution{Applies: true, Refused: true}}, ports.RefusalNotFound},
		"not ingress":  {&fakeAttributor{out: ports.Attribution{}}, ports.RefusalNotFound},
		"lookup fails": {&fakeAttributor{err: errors.New("db down")}, ports.RefusalUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			router := &fakeInboundRouter{decision: connectDecision()}
			h := arrivedHarness(router)
			h.svc.SetInboundAttributor(tc.attributor)
			require.NoError(t, h.svc.CallArrived(context.Background(), "", "carrier-ingress", "203.0.113.9:5060", "+442071234599", "+15550001", "chan-ingress"))
			require.Len(t, h.mediaGW.rejectedChans, 1)
			assert.Equal(t, tc.want, h.mediaGW.rejectedChans[0].cause)
			assert.Empty(t, router.calls, "never routed")
			h.callStore.mu.Lock()
			assert.Empty(t, h.callStore.calls, "nothing recorded: there is no tenant to record it under")
			h.callStore.mu.Unlock()
		})
	}
}

// Spec inbound-routing, "No arriving call is left silent": when the
// destination cannot be reached — originating its leg fails, as for an
// extension with no device registered — the caller is refused 480 and the
// call ends, instead of ringing until the carrier gives up. (Found by the
// pbx-carrier-ingress e2e: the carrier heard 180 Ringing, then nothing.)
func TestCallArrived_AnUnreachableDestinationIsRefusedNotLeftRinging(t *testing.T) {
	h := arrivedHarness(&fakeInboundRouter{decision: connectDecision()})
	h.mediaGW.failOriginate = errors.New("ari: allocation failed")
	require.NoError(t, h.svc.CallArrived(context.Background(), shareddomain.NewTenantID().String(), "t_0123", "", "+442071234599", "+15550001", "chan-arriving"))

	require.Len(t, h.mediaGW.rejectedChans, 1)
	assert.Equal(t, ports.RefusalUnreachable, h.mediaGW.rejectedChans[0].cause)
	call := lastSavedCall(t, h)
	assert.Equal(t, domain.CallTerminated, call.State)
	assert.Equal(t, "inbound call refused: destination unreachable", call.TerminationReason)
	reserved, released := h.license.counts(call.ID.String())
	assert.Equal(t, 1, reserved, "screening granted a channel")
	assert.Equal(t, reserved, released, "and the refusal gave it back")
}

// --- IVR session over a pinned flow (pbx-ivr-flow-graph task 1.5) ---------
//
// The session steps the pure interpreter (pbx domain.Step, design D3) over
// ARI. Telephony may not import pbx-core (HLD 04 §10.1, depguard
// telephony-must-not-import-pbx, test files included), so the interpreter
// reaches the session through a port telephony owns: the router's decision
// carries a ports.IVRFlow, the revision pinned for the call, which the
// session steps and asks to resolve route targets at call time. pbx wraps
// domain.Step behind that port (pbx/application/ivr_flow_test.go pins the
// translation); here a scripted flow emits the commands domain.Step emits
// for the same shapes, so these tests prove the session executes them.

// fakeDirectory is pbx's call-time view of route targets: extensions ring,
// flows are entered at their active revision. Deleting from it after the
// call started models a target removed after publish.
type fakeDirectory struct {
	mu       sync.Mutex
	exts     map[string]ports.IVRDestination
	flows    map[string]ports.IVRFlow
	external map[string]ports.IVRResolution // number -> what the placement path answers
	// numbers are the tenant's extension numbers a direct-dial menu
	// resolves at call time (task 4.2, design D8); pbx looks them up under
	// the tenant's RLS scope, so another tenant's number is not here.
	numbers  map[string]ports.IVRDestination
	resolved []ports.IVRTarget
}

func newFakeDirectory() *fakeDirectory {
	return &fakeDirectory{exts: map[string]ports.IVRDestination{}, flows: map[string]ports.IVRFlow{},
		external: map[string]ports.IVRResolution{}, numbers: map[string]ports.IVRDestination{}}
}

// addNumber gives the tenant an extension number a caller can direct-dial.
func (d *fakeDirectory) addNumber(number, uri string) {
	ext := shareddomain.NewExtensionID()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.numbers[number] = ports.IVRDestination{EndpointURI: uri, ExtensionID: &ext}
}

func (d *fakeDirectory) resolvedTargets() []ports.IVRTarget {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]ports.IVRTarget(nil), d.resolved...)
}

// addExternal models pbx's placement path screening number at dial time
// and choosing a carrier trunk for it: the leg rings trunkURI.
func (d *fakeDirectory) addExternal(number, trunkURI string) ports.IVRTarget {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.external[number] = ports.IVRResolution{Destination: &ports.IVRDestination{EndpointURI: trunkURI}}
	return ports.IVRTarget{Kind: "external", Ref: number}
}

// refuseExternal models the placement path refusing number at dial time
// (the policy, spend cap or a suspension changed after publish, D9).
func (d *fakeDirectory) refuseExternal(number, reason string) ports.IVRTarget {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.external[number] = ports.IVRResolution{Refused: reason}
	return ports.IVRTarget{Kind: "external", Ref: number}
}

func (d *fakeDirectory) addExtension(uri string) ports.IVRTarget {
	ext := shareddomain.NewExtensionID()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.exts[ext.String()] = ports.IVRDestination{EndpointURI: uri, ExtensionID: &ext}
	return ports.IVRTarget{Kind: "extension", Ref: ext.String()}
}

func (d *fakeDirectory) setFlow(name string, f ports.IVRFlow) ports.IVRTarget {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.flows[name] = f
	return ports.IVRTarget{Kind: "flow", Ref: name}
}

func (d *fakeDirectory) remove(t ports.IVRTarget) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.exts, t.Ref)
	delete(d.flows, t.Ref)
}

func (d *fakeDirectory) resolve(t ports.IVRTarget) (ports.IVRResolution, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.resolved = append(d.resolved, t)
	if dest, ok := d.exts[t.Ref]; ok && t.Kind == "extension" {
		return ports.IVRResolution{Destination: &dest}, nil
	}
	if f, ok := d.flows[t.Ref]; ok && t.Kind == "flow" {
		return ports.IVRResolution{Flow: f}, nil
	}
	if res, ok := d.external[t.Ref]; ok && t.Kind == "external" {
		return res, nil
	}
	if dest, ok := d.numbers[t.Ref]; ok && t.Kind == "extension_number" {
		return ports.IVRResolution{Destination: &dest}, nil
	}
	return ports.IVRResolution{}, fmt.Errorf("resolve %s %s: not found", t.Kind, t.Ref)
}

func (d *fakeDirectory) resolvedCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.resolved)
}

// scriptedFlow is one pinned revision with today's (D-90) shapes: a menu
// (answer, play, start the timer; a key or timeout stops the prompt and
// routes or hangs up with its reason), a route-only flow (a schedule that
// lands on a goto: no answer, no prompt), or a flow that hangs up at once.
// It records every event so a test can tell which revision a call used.
type scriptedFlow struct {
	dir     *fakeDirectory
	prompt  string
	timeout time.Duration
	options map[string]ports.IVRTarget
	noInput *ports.IVRTarget
	invalid *ports.IVRTarget
	route   *ports.IVRTarget // route-only flow
	play    *ports.IVRTarget // play the prompt, then route here when it finishes
	hangup  string           // hang-up-only flow
	// retries is the menu's re-prompts (task 4.1, design D8): a timeout or
	// an invalid key replays the prompt while attempts < retries.
	retries int
	// announce, when set, is the media an invalid-key re-prompt's Play
	// carries before the prompt (ivr-caller-feedback D1).
	announce string
	// directDial, when set, is the tenant's extension length for a
	// direct-dial menu (task 4.2, design D8): a digit 0-9 is collected
	// (CommandCollect with interDigit) until that length, # or the
	// inter-digit timeout, then routed as an extension_number target; the
	// call stays at the menu, so a RouteFailed there is invalid input.
	directDial int
	interDigit time.Duration

	mu       sync.Mutex
	events   []ports.IVREvent
	attempts []int // the attempts the session passed with each event
}

func menuFlow(dir *fakeDirectory, prompt string, timeout time.Duration, options map[string]ports.IVRTarget) *scriptedFlow {
	return &scriptedFlow{dir: dir, prompt: prompt, timeout: timeout, options: options}
}

func routeFlow(dir *fakeDirectory, t ports.IVRTarget) *scriptedFlow {
	return &scriptedFlow{dir: dir, route: &t}
}

func hangupFlow(reason string) *scriptedFlow { return &scriptedFlow{hangup: reason} }

func (f *scriptedFlow) Entry() string { return "entry" }

func (f *scriptedFlow) Step(node string, attempts int, ev ports.IVREvent, _ time.Time) (string, int, []ports.IVRCommand) {
	f.mu.Lock()
	f.events = append(f.events, ev)
	f.attempts = append(f.attempts, attempts)
	f.mu.Unlock()
	next, after, cmds := f.step(node, attempts, ev)
	return next, after, cmds
}

func (f *scriptedFlow) step(node string, attempts int, ev ports.IVREvent) (string, int, []ports.IVRCommand) {
	hangup := func(reason string) ports.IVRCommand {
		return ports.IVRCommand{Kind: ports.IVRCommandHangup, Reason: reason}
	}
	route := func(t ports.IVRTarget) ports.IVRCommand {
		return ports.IVRCommand{Kind: ports.IVRCommandRoute, Target: t}
	}
	if node == "menu" && f.directDial > 0 {
		if cmds, ok := f.directDialStep(ev); ok {
			return node, attempts, cmds
		}
	}
	if node == "menu" && ev.Kind == ports.IVREventRouteFailed {
		ev = ports.IVREvent{Kind: ports.IVREventDigit} // a dialled number that is not there: invalid input
	}
	switch ev.Kind {
	case ports.IVREventEntered:
		switch {
		case f.hangup != "":
			return "bye", 0, []ports.IVRCommand{hangup(f.hangup)}
		case f.route != nil:
			return "goto", 0, []ports.IVRCommand{route(*f.route)}
		case f.play != nil:
			return "play", 0, []ports.IVRCommand{{Kind: ports.IVRCommandAnswer}, {Kind: ports.IVRCommandPlay, Prompt: f.prompt}}
		}
		// The menu's timer starts when its prompt finishes (ivr-caller-feedback 1.5).
		return "menu", 0, []ports.IVRCommand{
			{Kind: ports.IVRCommandAnswer},
			{Kind: ports.IVRCommandPlay, Prompt: f.prompt},
		}
	case ports.IVREventPlaybackFailed:
		return node, attempts, []ports.IVRCommand{hangup("ivr_prompt_failed")}
	case ports.IVREventRouteFailed:
		return node, attempts, []ports.IVRCommand{hangup("ivr_unroutable")}
	case ports.IVREventDigit, ports.IVREventTimeout:
		if node != "menu" {
			return node, attempts, nil
		}
		target, reason, miss := f.invalid, "ivr_invalid_input", true
		if ev.Kind == ports.IVREventTimeout {
			target, reason = f.noInput, "ivr_no_input"
		} else if t, ok := f.options[ev.Digit]; ok {
			target, miss = &t, false
		}
		cmds := []ports.IVRCommand{{Kind: ports.IVRCommandStopPlayback}}
		if miss && attempts < f.retries {
			announce := f.announce
			if ev.Kind == ports.IVREventTimeout {
				announce = ""
			}
			return node, attempts + 1, append(cmds,
				ports.IVRCommand{Kind: ports.IVRCommandPlay, Announce: announce, Prompt: f.prompt})
		}
		if target == nil {
			return node, 0, append(cmds, hangup(reason))
		}
		return "goto", 0, append(cmds, route(*target))
	case ports.IVREventPlaybackFinished:
		if node == "play" && f.play != nil {
			return "goto", 0, []ports.IVRCommand{route(*f.play)}
		}
		if node == "menu" {
			return node, attempts, []ports.IVRCommand{{Kind: ports.IVRCommandStartTimer, Timeout: f.timeout}}
		}
	}
	return node, attempts, nil
}

// directDialStep collects a direct-dial number the way domain.Step does
// (D8), reporting false for a key that is an option or invalid input.
func (f *scriptedFlow) directDialStep(ev ports.IVREvent) ([]ports.IVRCommand, bool) {
	stop := ports.IVRCommand{Kind: ports.IVRCommandStopPlayback}
	dial := func(number string) []ports.IVRCommand {
		return []ports.IVRCommand{stop, {Kind: ports.IVRCommandRoute, Target: ports.IVRTarget{Kind: "extension_number", Ref: number}}}
	}
	switch {
	case ev.Kind == ports.IVREventInterDigitTimeout:
		return dial(ev.Collected), true
	case ev.Kind != ports.IVREventDigit:
		return nil, false
	case ev.Digit == "#" && ev.Collected != "":
		return dial(ev.Collected), true
	case len(ev.Digit) == 1 && ev.Digit[0] >= '0' && ev.Digit[0] <= '9':
		number := ev.Collected + ev.Digit
		if len(number) >= f.directDial {
			return dial(number), true
		}
		return []ports.IVRCommand{stop, {Kind: ports.IVRCommandCollect, Digits: number, Timeout: f.interDigit}}, true
	}
	return nil, false
}

func (f *scriptedFlow) Resolve(_ context.Context, t ports.IVRTarget) (ports.IVRResolution, error) {
	return f.dir.resolve(t)
}

func (f *scriptedFlow) seen() []ports.IVREvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ports.IVREvent(nil), f.events...)
}

func (f *scriptedFlow) attemptsSeen() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.attempts...)
}

func flowDecision(f ports.IVRFlow) ports.InboundDecision {
	return ports.InboundDecision{Direction: domain.Inbound, Flow: f}
}

func (f *fakeMediaGateway) prompts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.playedPrompts...)
}

func (f *fakeMediaGateway) playbackMedia() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]string(nil), f.playbacks...)
}

func (f *fakeMediaGateway) answered() []ports.ChannelRef {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ports.ChannelRef(nil), f.answeredChans...)
}

// released says the caller's channel was let go, whichever way: hung up
// after answer, or refused before it.
func (f *fakeMediaGateway) released(ref ports.ChannelRef) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.destroyedChans {
		if c == ref {
			return true
		}
	}
	for _, r := range f.rejectedChans {
		if r.channelRef == ref {
			return true
		}
	}
	return false
}

// --- D-90 guards, rewired to the pinned flow (meaning unchanged) ----------

func TestCallArrived_IVRDigitRoutesToDestination(t *testing.T) {
	dir := newFakeDirectory()
	target := dir.addExtension("PJSIP/1001")
	ext := dir.exts[target.Ref].ExtensionID
	router := &fakeInboundRouter{decision: flowDecision(menuFlow(dir, "sound:welcome", time.Second,
		map[string]ports.IVRTarget{"1": target}))}
	h := arrivedHarness(router)
	tenant := shareddomain.NewTenantID()
	arriveTestCall(t, h, tenant.String())

	assert.Equal(t, []ports.ChannelRef{"chan-arriving"}, h.mediaGW.answeredChans, "the IVR answers the caller")
	assert.Empty(t, h.mediaGW.originateCalls, "no destination is rung before a digit")
	saved := lastSavedCall(t, h)
	require.Len(t, saved.Participants, 1, "only the caller is on the call during the menu")
	require.Equal(t, domain.ParticipantConnected, saved.Participants[0].State)

	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "1"))
	require.Len(t, h.mediaGW.originateCalls, 1)
	assert.Equal(t, "PJSIP/1001", h.mediaGW.originateCalls[0].EndpointURI)
	saved = lastSavedCall(t, h)
	require.Len(t, saved.Participants, 2)
	require.NotNil(t, saved.Participants[1].ExtensionID)
	assert.Equal(t, *ext, *saved.Participants[1].ExtensionID)
}

func TestCallArrived_IVRInvalidDigitUsesFallback(t *testing.T) {
	dir := newFakeDirectory()
	fallback := dir.addExtension("PJSIP/1002")
	flow := menuFlow(dir, "sound:welcome", time.Second, nil)
	flow.invalid = &fallback
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())
	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "9"))
	require.Len(t, h.mediaGW.originateCalls, 1)
	assert.Equal(t, "PJSIP/1002", h.mediaGW.originateCalls[0].EndpointURI)
}

func TestCallArrived_IVRNoInputTimeoutUsesFallback(t *testing.T) {
	dir := newFakeDirectory()
	fallback := dir.addExtension("PJSIP/1003")
	flow := menuFlow(dir, "sound:welcome", 10*time.Millisecond, nil)
	flow.noInput = &fallback
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	finishEveryPrompt(h)
	arriveTestCall(t, h, shareddomain.NewTenantID().String())
	require.Eventually(t, func() bool { return len(h.mediaGW.originated()) == 1 }, time.Second, 10*time.Millisecond)
	assert.Equal(t, "PJSIP/1003", h.mediaGW.originated()[0].EndpointURI)
}

func TestCallArrived_IVRInvalidWithoutFallbackHangsUp(t *testing.T) {
	dir := newFakeDirectory()
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(menuFlow(dir, "sound:welcome", time.Second, nil))})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())
	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "9"))
	assert.Equal(t, []ports.ChannelRef{"chan-arriving"}, h.mediaGW.destroyedChans)
}

// --- Task 4.1: re-prompt with retries, then fallback (design D3, D8) ------
// The session holds the attempts count (D3): it passes it to every step and
// keeps what the step returns, so a re-prompt is counted and the menu's
// timer is started again for each replay.

func welcomes(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "sound:welcome"
	}
	return out
}

// Spec scenario "The menu re-prompts before falling back".
func TestCallArrived_IVRNoInputRepromptsThenFallsBack(t *testing.T) {
	dir := newFakeDirectory()
	fallback := dir.addExtension("PJSIP/1003")
	flow := menuFlow(dir, "sound:welcome", 10*time.Millisecond, nil)
	flow.noInput, flow.retries = &fallback, 2
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	finishEveryPrompt(h)
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.Eventually(t, func() bool { return len(h.mediaGW.originated()) == 1 }, 2*time.Second, 10*time.Millisecond,
		"the no-input fallback is rung once the retries are used up")
	assert.Equal(t, "PJSIP/1003", h.mediaGW.originated()[0].EndpointURI)
	assert.Equal(t, welcomes(3), h.mediaGW.prompts(), "the prompt plays retries+1 times")
	assert.Equal(t, []ports.ChannelRef{"chan-arriving"}, h.mediaGW.answered(), "a re-prompt never answers again")
	assert.Equal(t, []int{0, 0, 0, 1, 1, 2, 2}, flow.attemptsSeen(),
		"entered, then each prompt's finish and timeout carry the count the previous step returned")
}

// Spec scenario "No input or invalid input uses its fallback": an invalid
// key re-prompts first, and the one that uses up the retries takes the
// invalid branch.
func TestCallArrived_IVRInvalidRepromptsThenFallsBack(t *testing.T) {
	dir := newFakeDirectory()
	fallback := dir.addExtension("PJSIP/1002")
	flow := menuFlow(dir, "sound:welcome", time.Minute, nil)
	flow.invalid, flow.retries = &fallback, 1
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "9"))
	assert.Empty(t, h.mediaGW.originated(), "the first invalid key re-prompts, it does not fall back")
	assert.Equal(t, welcomes(2), h.mediaGW.prompts())
	assert.False(t, h.mediaGW.released("chan-arriving"))

	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "9"))
	require.Len(t, h.mediaGW.originated(), 1)
	assert.Equal(t, "PJSIP/1002", h.mediaGW.originated()[0].EndpointURI)
	assert.Equal(t, welcomes(2), h.mediaGW.prompts(), "falling back plays no further prompt")
}

// Without a fallback, the retries end the call with its stated reason.
func TestCallArrived_IVRRetriesWithoutFallbackEndWithReason(t *testing.T) {
	t.Run("no input", func(t *testing.T) {
		dir := newFakeDirectory()
		flow := menuFlow(dir, "sound:welcome", 10*time.Millisecond, nil)
		flow.retries = 1
		h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
		finishEveryPrompt(h)
		arriveTestCall(t, h, shareddomain.NewTenantID().String())

		require.Eventually(t, func() bool { return h.mediaGW.released("chan-arriving") }, 2*time.Second, 10*time.Millisecond)
		assert.Equal(t, welcomes(2), h.mediaGW.prompts())
		assert.Empty(t, h.mediaGW.originated())
		require.Eventually(t, func() bool {
			h.callStore.mu.Lock()
			defer h.callStore.mu.Unlock()
			for _, c := range h.callStore.calls {
				return c.State == domain.CallTerminated && c.TerminationReason == "ivr_no_input"
			}
			return false
		}, time.Second, 10*time.Millisecond, "the call ends ivr_no_input")
	})
	t.Run("invalid input", func(t *testing.T) {
		dir := newFakeDirectory()
		flow := menuFlow(dir, "sound:welcome", time.Minute, nil)
		flow.retries = 1
		h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
		arriveTestCall(t, h, shareddomain.NewTenantID().String())

		require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "9"))
		assert.False(t, h.mediaGW.released("chan-arriving"), "the first invalid key re-prompts")
		require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "9"))
		assert.True(t, h.mediaGW.released("chan-arriving"))
		assert.Equal(t, welcomes(2), h.mediaGW.prompts())
		call := lastSavedCall(t, h)
		assert.Equal(t, domain.CallTerminated, call.State)
		assert.Equal(t, "ivr_invalid_input", call.TerminationReason)
	})
}

func TestCallArrived_IVRPromptFailureTerminates(t *testing.T) {
	dir := newFakeDirectory()
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(menuFlow(dir, "sound:missing", time.Second, nil))})
	h.mediaGW.failPlayback = errors.New("playback failed")
	err := h.svc.CallArrived(context.Background(), shareddomain.NewTenantID().String(), "e_caller", "", "2000", "+1555000111", "chan-arriving")
	require.Error(t, err)
	assert.Contains(t, h.mediaGW.destroyedChans, ports.ChannelRef("chan-arriving"))
}

func TestIVRDigit_UnknownChannelIsIgnored(t *testing.T) {
	h := arrivedHarness(&fakeInboundRouter{})
	require.NoError(t, h.svc.IVRDigit(context.Background(), "no-such-channel", "1"))
}

// --- task 1.5: the session steps the interpreter ---------------------------

// Scenario "Open hours ring the open destination": the session enters the
// pinned revision at its entry node; a schedule that lands on a goto routes
// without answering or prompting, exactly as a schedule-only flow rings its
// extension today.
func TestCallArrived_IVRScheduleOpenStepsToOpenNode(t *testing.T) {
	dir := newFakeDirectory()
	open := dir.addExtension("PJSIP/1001")
	flow := routeFlow(dir, open)
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.NotEmpty(t, flow.seen())
	assert.Equal(t, ports.IVREventEntered, flow.seen()[0].Kind, "the session enters the flow first")
	require.Len(t, h.mediaGW.originateCalls, 1)
	assert.Equal(t, "PJSIP/1001", h.mediaGW.originateCalls[0].EndpointURI)
	assert.Contains(t, h.mediaGW.rungChans, ports.ChannelRef("chan-arriving"), "the caller hears ringing")
	assert.Empty(t, h.mediaGW.answered(), "a route-only flow does not answer")
}

// Scenario "Closed/holiday never enters the menu": when the step lands on
// the closed extension, no prompt is played and the caller is not answered
// before the closed destination answers.
func TestCallArrived_IVRClosedPlaysNoPrompt(t *testing.T) {
	dir := newFakeDirectory()
	closed := dir.addExtension("PJSIP/1009")
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(routeFlow(dir, closed))})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	assert.Empty(t, h.mediaGW.prompts(), "no prompt on the closed branch")
	assert.Empty(t, h.mediaGW.answered())
	require.Len(t, h.mediaGW.originateCalls, 1)
	assert.Equal(t, "PJSIP/1009", h.mediaGW.originateCalls[0].EndpointURI)
}

// Scenario "A closed flow with no destination refuses" (D3 as built): a
// converted v1 row with an empty closed branch hangs up ivr_unroutable. The
// call is released with that reason, never left silent, and its channel
// reservation is returned.
func TestCallArrived_IVRClosedWithoutDestinationRefuses(t *testing.T) {
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(hangupFlow("ivr_unroutable"))})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	assert.Empty(t, h.mediaGW.originateCalls)
	assert.Empty(t, h.mediaGW.answered(), "the caller was never answered")
	require.Len(t, h.mediaGW.rejectedChans, 1, "an unanswered caller is refused, not hung up")
	assert.Equal(t, ports.ChannelRef("chan-arriving"), h.mediaGW.rejectedChans[0].channelRef)
	assert.Equal(t, ports.RefusalNotFound, h.mediaGW.rejectedChans[0].cause, "the refusal is a 404")
	assert.Len(t, h.mediaGW.destroyedBridges, 1, "the call's bridge is torn down")
	call := lastSavedCall(t, h)
	assert.Equal(t, domain.CallTerminated, call.State)
	assert.Equal(t, "ivr_unroutable", call.TerminationReason)
	reserved, released := h.license.counts(call.ID.String())
	assert.Equal(t, reserved, released, "the reserved channel is given back")
}

// Scenario "Flow hops without caller input are bounded": a chain of
// route-only flows hops main -> f1 -> ... -> fN -> extension. Eight hops
// without input are allowed and ring the extension; the ninth hop ends the
// call ivr_unroutable with nothing rung.
func TestCallArrived_IVRFlowHopsWithoutInputAreBounded(t *testing.T) {
	for _, tc := range []struct {
		hops    int
		allowed bool
	}{{8, true}, {9, false}} {
		t.Run(fmt.Sprintf("%d hops", tc.hops), func(t *testing.T) {
			dir := newFakeDirectory()
			next := dir.addExtension("PJSIP/1001")
			for i := tc.hops; i >= 1; i-- {
				next = dir.setFlow(fmt.Sprintf("f%d", i), routeFlow(dir, next))
			}
			h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(routeFlow(dir, next))})
			arriveTestCall(t, h, shareddomain.NewTenantID().String())

			call := lastSavedCall(t, h)
			if tc.allowed {
				require.Len(t, h.mediaGW.originateCalls, 1, "eight hops still reach the destination")
				assert.Equal(t, "PJSIP/1001", h.mediaGW.originateCalls[0].EndpointURI)
				assert.NotEqual(t, domain.CallTerminated, call.State)
				return
			}
			assert.Empty(t, h.mediaGW.originateCalls, "nothing is rung past the hop limit")
			assert.True(t, h.mediaGW.released("chan-arriving"), "the caller is let go, not left silent")
			assert.Equal(t, domain.CallTerminated, call.State)
			assert.Equal(t, "ivr_unroutable", call.TerminationReason)
		})
	}
}

// Scenario "A branch that cannot be routed at call time ends the call with
// a reason": the digit's extension is deleted after the call started; the
// session's resolution fails, it steps RouteFailed, and the call ends
// ivr_unroutable with the caller released and nothing rung.
func TestCallArrived_IVRTargetGoneAfterPublishEndsWithReason(t *testing.T) {
	dir := newFakeDirectory()
	target := dir.addExtension("PJSIP/1001")
	flow := menuFlow(dir, "sound:welcome", time.Second, map[string]ports.IVRTarget{"1": target})
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	dir.remove(target)
	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "1"))

	assert.Empty(t, h.mediaGW.originateCalls, "nothing is rung for a target that is gone")
	events := flow.seen()
	require.NotEmpty(t, events)
	assert.Equal(t, ports.IVREventRouteFailed, events[len(events)-1].Kind, "the failed resolution is stepped as RouteFailed")
	assert.Contains(t, h.mediaGW.destroyedChans, ports.ChannelRef("chan-arriving"))
	call := lastSavedCall(t, h)
	assert.Equal(t, domain.CallTerminated, call.State)
	assert.Equal(t, "ivr_unroutable", call.TerminationReason)
}

// Scenario "A digit routes the caller" (keys * and #): the session hands
// the key to the interpreter as pressed.
func TestCallArrived_IVRStarAndHashRouteToTheirOptions(t *testing.T) {
	for key, uri := range map[string]string{"*": "PJSIP/1010", "#": "PJSIP/1011"} {
		t.Run(key, func(t *testing.T) {
			dir := newFakeDirectory()
			options := map[string]ports.IVRTarget{"*": dir.addExtension("PJSIP/1010"), "#": dir.addExtension("PJSIP/1011")}
			h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(menuFlow(dir, "sound:welcome", time.Second, options))})
			arriveTestCall(t, h, shareddomain.NewTenantID().String())
			require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", key))
			require.Len(t, h.mediaGW.originateCalls, 1)
			assert.Equal(t, uri, h.mediaGW.originateCalls[0].EndpointURI)
		})
	}
}

// Scenario "A call in progress keeps the revision it started on" (D3): the
// router pins v1 for the first call; a publish (the router now answers v2)
// between the call's arrival and its digit does not change it. The next
// call starts on v2.
func TestCallArrived_IVRCallKeepsItsRevisionAcrossPublish(t *testing.T) {
	dir := newFakeDirectory()
	v1 := menuFlow(dir, "sound:v1", time.Second, map[string]ports.IVRTarget{"1": dir.addExtension("PJSIP/1001")})
	v2 := menuFlow(dir, "sound:v2", time.Second, map[string]ports.IVRTarget{"1": dir.addExtension("PJSIP/2001")})
	router := &fakeInboundRouter{decision: flowDecision(v1)}
	h := arrivedHarness(router)
	tenant := shareddomain.NewTenantID().String()
	require.NoError(t, h.svc.CallArrived(context.Background(), tenant, "e_caller", "", "2000", "+1555000111", "chan-first"))

	router.mu.Lock()
	router.decision = flowDecision(v2) // publish v2 mid-call
	router.mu.Unlock()

	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-first", "1"))
	require.Len(t, h.mediaGW.originated(), 1)
	assert.Equal(t, "PJSIP/1001", h.mediaGW.originated()[0].EndpointURI, "the call finishes on the revision it started on")
	assert.Empty(t, v2.seen(), "the first call never steps v2")

	require.NoError(t, h.svc.CallArrived(context.Background(), tenant, "e_caller", "", "2000", "+1555000112", "chan-second"))
	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-second", "1"))
	require.Len(t, h.mediaGW.originated(), 2)
	assert.Equal(t, "PJSIP/2001", h.mediaGW.originated()[1].EndpointURI, "the next call reads the newly active revision")
	assert.Equal(t, []string{"sound:v1", "sound:v2"}, h.mediaGW.prompts())
}

// Scenario "A call in progress keeps the revision it started on", per flow
// hop: entering another flow resolves its active revision once and pins it;
// a publish of that flow while the caller is in its menu does not change it.
func TestCallArrived_IVRFlowHopPinsEnteredFlowRevision(t *testing.T) {
	dir := newFakeDirectory()
	salesV1 := menuFlow(dir, "sound:sales-v1", time.Second, map[string]ports.IVRTarget{"1": dir.addExtension("PJSIP/3001")})
	salesV2 := menuFlow(dir, "sound:sales-v2", time.Second, map[string]ports.IVRTarget{"1": dir.addExtension("PJSIP/3002")})
	sales := dir.setFlow("sales", salesV1)
	main := menuFlow(dir, "sound:main", time.Second, map[string]ports.IVRTarget{"2": sales})
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(main)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "2"))
	assert.Equal(t, []string{"sound:main", "sound:sales-v1"}, h.mediaGW.prompts(), "the entered flow's menu plays")
	resolvedAtHop := dir.resolvedCount()

	dir.setFlow("sales", salesV2) // publish sales v2 while the caller is in it
	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "1"))
	require.Len(t, h.mediaGW.originated(), 1)
	assert.Equal(t, "PJSIP/3001", h.mediaGW.originated()[0].EndpointURI, "the hop's pinned revision routes")
	assert.Empty(t, salesV2.seen())
	assert.Equal(t, resolvedAtHop+1, dir.resolvedCount(), "only the extension is resolved after the hop; the flow is not reloaded")
}

// D3 as built: entering a flow through a goto emits Answer again. The
// session skips it on a channel it already answered, so the engine sees
// exactly one answer, and the entered flow's prompt still plays.
func TestCallArrived_IVRFlowHopDoesNotAnswerTwice(t *testing.T) {
	dir := newFakeDirectory()
	support := dir.setFlow("support", menuFlow(dir, "sound:support", time.Second, nil))
	main := menuFlow(dir, "sound:main", time.Second, map[string]ports.IVRTarget{"3": support})
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(main)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())
	require.Equal(t, []ports.ChannelRef{"chan-arriving"}, h.mediaGW.answered())

	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "3"))
	assert.Equal(t, []ports.ChannelRef{"chan-arriving"}, h.mediaGW.answered(), "the repeated Answer is skipped")
	assert.Equal(t, []string{"sound:main", "sound:support"}, h.mediaGW.prompts())
	call := lastSavedCall(t, h)
	assert.NotEqual(t, domain.CallTerminated, call.State, "the caller waits in the entered flow's menu")
	require.Len(t, call.Participants, 1, "the caller joined the call once")
	// End the waiting menu on this goroutine so its 1 s no-input timer never
	// fires after the test and races the read above.
	t.Cleanup(func() { _ = h.svc.IVRDigit(context.Background(), "chan-arriving", "9") })
}

// --- Routing to flow, external and hangup destinations (task 3.2) ---------

// Scenario "A menu option enters a second-level flow": a flow destination
// is resolved to that flow's active revision, entered at its entry node
// (Entered, then its own menu), and the hop counts toward the bound.
func TestCallArrived_IVRFlowDestinationEntersActiveRevisionAtEntry(t *testing.T) {
	dir := newFakeDirectory()
	sales := menuFlow(dir, "sound:sales", time.Second, map[string]ports.IVRTarget{"1": dir.addExtension("PJSIP/3001")})
	salesTarget := dir.setFlow("sales", sales)
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(routeFlow(dir, salesTarget))})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	events := sales.seen()
	require.NotEmpty(t, events)
	assert.Equal(t, ports.IVREventEntered, events[0].Kind, "the entered flow starts at its entry")
	assert.Equal(t, []string{"sound:sales"}, h.mediaGW.prompts(), "the active revision's menu plays")

	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "1"))
	require.Len(t, h.mediaGW.originated(), 1)
	assert.Equal(t, "PJSIP/3001", h.mediaGW.originated()[0].EndpointURI)
}

// Scenario "An external destination refused at dial time ends the call
// with a stated reason" (D9), allowed half: the external number goes
// through the placement path (the flow's Resolve, which pbx backs with
// the outbound screening and a carrier route), and the leg rings the trunk
// address that path chose, never the raw number.
func TestCallArrived_IVRExternalDestinationPlacesThroughPolicy(t *testing.T) {
	dir := newFakeDirectory()
	target := dir.addExternal("+237699000000", "PJSIP/+237699000000@t_trunk")
	flow := menuFlow(dir, "sound:welcome", time.Second, map[string]ports.IVRTarget{"1": target})
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "1"))
	dir.mu.Lock()
	resolved := append([]ports.IVRTarget(nil), dir.resolved...)
	dir.mu.Unlock()
	assert.Contains(t, resolved, target, "the external number is screened through the placement path")
	require.Len(t, h.mediaGW.originated(), 1)
	assert.Equal(t, "PJSIP/+237699000000@t_trunk", h.mediaGW.originated()[0].EndpointURI,
		"the leg rings the trunk the placement path chose")
	assert.NotEqual(t, domain.CallTerminated, lastSavedCall(t, h).State)
	assert.Equal(t, domain.Inbound, lastSavedCall(t, h).Direction,
		"the call keeps the direction it arrived with; the trunk leg is a participant of it")
}

// Refused half: the placement path refuses the number at dial time;
// nothing is originated, the caller is released and the call ends with
// the stated reason, not ivr_unroutable.
func TestCallArrived_IVRExternalRefusedAtDialTimeEndsWithReason(t *testing.T) {
	dir := newFakeDirectory()
	target := dir.refuseExternal("+237699000000", "ivr_external_refused")
	flow := menuFlow(dir, "sound:welcome", time.Second, map[string]ports.IVRTarget{"1": target})
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "1"))
	assert.Empty(t, h.mediaGW.originated(), "a refused external number is never dialled")
	assert.True(t, h.mediaGW.released("chan-arriving"), "the caller is let go, not left silent")
	call := lastSavedCall(t, h)
	assert.Equal(t, domain.CallTerminated, call.State)
	assert.Equal(t, "ivr_external_refused", call.TerminationReason)
}

// 1.5 as built: a play node waits for PlaybackFinished. The session steps
// it when the engine reports the session's own prompt finished, and the
// flow moves on.
func TestIVRPlaybackFinished_MovesPlayNodeOn(t *testing.T) {
	dir := newFakeDirectory()
	next := dir.addExtension("PJSIP/1001")
	flow := &scriptedFlow{dir: dir, prompt: "sound:hello", play: &next}
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())
	require.Equal(t, []string{"sound:hello"}, h.mediaGW.prompts())
	assert.Empty(t, h.mediaGW.originated(), "the play node waits for its prompt")

	require.NoError(t, h.svc.IVRPlaybackFinished(context.Background(), "chan-arriving", "pb-1"))
	require.Len(t, h.mediaGW.originated(), 1, "the finished prompt moves the flow on")
	assert.Equal(t, "PJSIP/1001", h.mediaGW.originated()[0].EndpointURI)
}

// Only the session's own prompt moves it on: another playback's finish
// on the channel, or one on a channel with no session, steps nothing.
func TestIVRPlaybackFinished_IgnoresOtherPlaybacks(t *testing.T) {
	dir := newFakeDirectory()
	next := dir.addExtension("PJSIP/1001")
	flow := &scriptedFlow{dir: dir, prompt: "sound:hello", play: &next}
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.NoError(t, h.svc.IVRPlaybackFinished(context.Background(), "chan-arriving", "pb-other"))
	require.NoError(t, h.svc.IVRPlaybackFinished(context.Background(), "no-such-channel", "pb-1"))
	assert.Empty(t, h.mediaGW.originated(), "a foreign playback does not move the flow")
	for _, ev := range flow.seen() {
		assert.NotEqual(t, ports.IVREventPlaybackFinished, ev.Kind)
	}

	require.NoError(t, h.svc.IVRPlaybackFinished(context.Background(), "chan-arriving", "pb-1"))
	assert.Len(t, h.mediaGW.originated(), 1, "the session still waits for its own prompt")
}

// A menu's prompt finishing starts its no-input timer (ivr-caller-feedback
// 1.5): the session steps the finish, arms the timer the step asks for,
// and the no-input fallback runs when it fires.
func TestIVRPlaybackFinished_MenuKeepsItsNoInputTimer(t *testing.T) {
	dir := newFakeDirectory()
	fallback := dir.addExtension("PJSIP/1009")
	flow := menuFlow(dir, "sound:welcome", 50*time.Millisecond, nil)
	flow.noInput = &fallback
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.NoError(t, h.svc.IVRPlaybackFinished(context.Background(), "chan-arriving", "pb-1"))
	require.Eventually(t, func() bool { return len(h.mediaGW.originated()) == 1 }, 2*time.Second, 10*time.Millisecond,
		"the no-input timer still fires after the prompt finished")
	assert.Equal(t, "PJSIP/1009", h.mediaGW.originated()[0].EndpointURI)
}

// Review finding (race): a step taken on a timer goroutine that reaches a
// play node must not lose a PlaybackFinished the engine sends before the
// session is waiting again (Asterisk answers a short or missing prompt
// near-instantly). The fake delivers the finish synchronously from inside
// StartPlayback, the worst interleaving, and the flow still moves on.
func TestIVRPlaybackFinished_EarlyFinishOnTimerPathMovesOn(t *testing.T) {
	dir := newFakeDirectory()
	next := dir.addExtension("PJSIP/1001")
	played := dir.setFlow("played", &scriptedFlow{dir: dir, prompt: "sound:short", play: &next})
	flow := menuFlow(dir, "sound:welcome", 20*time.Millisecond, nil)
	flow.noInput = &played
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	h.mediaGW.mu.Lock()
	h.mediaGW.onPlayback = func(id string) {
		// The menu's finish arms its timer; the play node's, on the timer
		// path, overtakes the play response.
		_ = h.svc.IVRPlaybackFinished(context.Background(), "chan-arriving", id)
	}
	h.mediaGW.mu.Unlock()
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.Eventually(t, func() bool { return len(h.mediaGW.originated()) == 1 }, 2*time.Second, 5*time.Millisecond,
		"a finish that overtook the play response still moves the play node on")
	assert.Equal(t, "PJSIP/1001", h.mediaGW.originated()[0].EndpointURI)
	assert.Equal(t, []string{"sound:welcome", "sound:short"}, h.mediaGW.prompts())
}

// --- ivr-caller-feedback 1.2: the invalid-option announcement --------------

const invalidOption = "sound:pm-invalid-option"

// announcingMenu is a menu whose invalid-key re-prompt carries the
// announcement, with one retry and numbered playbacks.
func announcingMenu(t *testing.T, timeout time.Duration) (*scriptedFlow, *harness, ports.IVRTarget) {
	t.Helper()
	dir := newFakeDirectory()
	fallback := dir.addExtension("PJSIP/1004")
	flow := menuFlow(dir, "sound:welcome", timeout, nil)
	flow.invalid, flow.noInput, flow.retries, flow.announce = &fallback, &fallback, 1, invalidOption
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(flow)})
	h.mediaGW.mu.Lock()
	h.mediaGW.numberPlaybacks = true
	h.mediaGW.mu.Unlock()
	return flow, h, fallback
}

func finishesSeen(flow *scriptedFlow) int {
	n := 0
	for _, ev := range flow.seen() {
		if ev.Kind == ports.IVREventPlaybackFinished {
			n++
		}
	}
	return n
}

// Spec scenario "A wrong key is announced before the re-prompt" (design
// D1): the session starts ONE playback whose media are the announcement
// then the prompt, in that order, never two playbacks.
func TestIVR_InvalidKeyPlaysAnnouncementThenPrompt(t *testing.T) {
	_, h, _ := announcingMenu(t, time.Minute)
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "9"))
	assert.Equal(t, [][]string{{"sound:welcome"}, {invalidOption, "sound:welcome"}}, h.mediaGW.playbackMedia(),
		"the first prompt plays alone; the re-prompt is one playback of announcement then prompt")
	assert.Empty(t, h.mediaGW.originated(), "the re-prompt does not fall back")
}

// A timeout re-prompt's Play carries no announcement, so the session plays
// the prompt alone.
func TestIVR_TimeoutRepromptPlaysThePromptAlone(t *testing.T) {
	_, h, _ := announcingMenu(t, 20*time.Millisecond)
	finishEveryPrompt(h)
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	require.Eventually(t, func() bool { return len(h.mediaGW.originated()) == 1 }, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, [][]string{{"sound:welcome"}, {"sound:welcome"}}, h.mediaGW.playbackMedia())
}

// The announced re-prompt is the session's one tracked playback (design
// D1, ivrPlaying guard unchanged): a late finish of the stopped first
// prompt steps nothing, the re-prompt's own finish is the one the menu
// sees, and neither costs the menu its no-input timer.
func TestIVR_AnnouncedRepromptStaleFinishDoesNotStep(t *testing.T) {
	flow, h, _ := announcingMenu(t, 50*time.Millisecond)
	arriveTestCall(t, h, shareddomain.NewTenantID().String())
	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "9"))
	require.Len(t, h.mediaGW.playbackMedia(), 2)

	require.NoError(t, h.svc.IVRPlaybackFinished(context.Background(), "chan-arriving", "pb-1"))
	assert.Zero(t, finishesSeen(flow), "the stopped first prompt's finish does not step the new visit")

	require.NoError(t, h.svc.IVRPlaybackFinished(context.Background(), "chan-arriving", "pb-2"))
	assert.Equal(t, 1, finishesSeen(flow), "the announced re-prompt is one playback, tracked by its id")

	require.Eventually(t, func() bool { return len(h.mediaGW.originated()) == 1 }, 2*time.Second, 5*time.Millisecond,
		"the re-prompt's no-input timer still runs")
	assert.Equal(t, "PJSIP/1004", h.mediaGW.originated()[0].EndpointURI)
	assert.Equal(t, []int{0, 0, 1, 1}, flow.attemptsSeen(), "entered, the key, the finish and the timeout")
}

// 3.2 guarantee kept: a finish of the announced re-prompt that overtakes
// the play response is buffered and replayed, the menu keeps waiting with
// its timer, and the call falls back on the timeout rather than going
// silent or stepping twice.
func TestIVR_AnnouncedRepromptEarlyFinishIsBuffered(t *testing.T) {
	flow, h, _ := announcingMenu(t, 50*time.Millisecond)
	h.mediaGW.mu.Lock()
	h.mediaGW.onPlayback = func(id string) {
		if id == "pb-2" {
			_ = h.svc.IVRPlaybackFinished(context.Background(), "chan-arriving", id)
		}
	}
	h.mediaGW.mu.Unlock()
	arriveTestCall(t, h, shareddomain.NewTenantID().String())
	require.NoError(t, h.svc.IVRDigit(context.Background(), "chan-arriving", "9"))

	require.Eventually(t, func() bool { return len(h.mediaGW.originated()) == 1 }, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, [][]string{{"sound:welcome"}, {invalidOption, "sound:welcome"}}, h.mediaGW.playbackMedia())
	assert.Equal(t, 1, finishesSeen(flow), "the buffered finish is replayed once")
}
