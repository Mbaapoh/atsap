package application_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/application"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

// The task 5.3 gate's review: the live-call lock, List and bridge creation.

func initiateForTenant(ctx context.Context, h *harness, tenant shareddomain.TenantID) (shareddomain.CallID, error) {
	return h.svc.InitiateCall(ctx, ports.InitiateCallCommand{
		TenantID: tenant, Direction: domain.Outbound,
		SourceNumber: "1000", DestNumber: "1001",
		SourceEndpointURI: "PJSIP/1000", DestEndpointURI: "PJSIP/1001",
	})
}

// List reads a call while InitiateCall screens and presents it. Without
// InitiateCall holding the call's lock from the moment the call is stored,
// `go test -race` reports List against the state transitions.
func TestInitiateCall_ListRacingInitiation(t *testing.T) {
	ctx := context.Background()
	h := newHarness()
	tenant := shareddomain.NewTenantID()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_, err := h.svc.List(ctx, tenant)
			assert.NoError(t, err)
		}
	}()
	for range 50 {
		_, err := initiateForTenant(ctx, h, tenant)
		require.NoError(t, err)
	}
	close(stop)
	<-done
	live, err := h.svc.List(ctx, tenant)
	require.NoError(t, err)
	assert.Len(t, live, 50)
}

// List (the dispatcher's tick, recovery) never waits behind a call's lock:
// a holder may keep it across engine calls for seconds. It returns the
// call as last committed; a change waiting for the lock is not seen until
// it is done.
func TestList_DoesNotWaitForACallLockHolder(t *testing.T) {
	ctx := context.Background()
	h := newHarness()
	tenant := shareddomain.NewTenantID()
	callID, err := initiateForTenant(ctx, h, tenant)
	require.NoError(t, err)
	answerBothParticipants(t, h, callID)
	callee := h.mediaGW.originateCalls[1]
	corr, ok := h.registry.Lookup(callee.ChannelID)
	require.True(t, ok)

	var once sync.Once
	unlock := h.svc.LockCallForTest(callID)
	release := func() { once.Do(unlock) }
	safety := time.AfterFunc(2*time.Second, release)
	defer safety.Stop()

	leftErr := make(chan error, 1)
	go func() { leftErr <- h.svc.ParticipantLeft(ctx, corr.TenantID, corr.CallID, corr.ParticipantID) }()

	start := time.Now()
	live, err := h.svc.List(ctx, tenant)
	elapsed := time.Since(start)
	require.NoError(t, err)
	assert.Less(t, elapsed, 100*time.Millisecond, "List waited for the call's lock")
	require.Len(t, live, 1)
	assert.Equal(t, callID, live[0].CallID)
	require.Len(t, live[0].Participants, 2)
	for _, p := range live[0].Participants {
		assert.Equal(t, domain.ParticipantConnected, p.State)
	}

	release()
	require.NoError(t, <-leftErr)
	live, err = h.svc.List(ctx, tenant)
	require.NoError(t, err)
	for _, c := range live {
		for _, p := range c.Participants {
			assert.NotEqual(t, corr.ParticipantID, p.ParticipantID.String(), "the leg that left is still listed")
		}
	}
}

// Creating a call's bridge (an engine round trip) holds no service-wide
// lock: List, and every other call, carry on meanwhile.
func TestEnsureBridge_CreationHoldsNoServiceLock(t *testing.T) {
	ctx := context.Background()
	h := newHarness()
	tenant := shareddomain.NewTenantID()
	reached, gate := make(chan struct{}, 1), make(chan struct{})
	h.mediaGW.onCreateBridge = func() {
		select {
		case reached <- struct{}{}:
		default:
		}
		<-gate
	}
	initErr := make(chan error, 1)
	go func() {
		_, err := initiateForTenant(ctx, h, tenant)
		initErr <- err
	}()
	<-reached

	type listed struct {
		live []ports.LiveCall
		err  error
	}
	got := make(chan listed, 1)
	go func() {
		live, err := h.svc.List(ctx, tenant)
		got <- listed{live, err}
	}()
	select {
	case l := <-got:
		close(gate)
		require.NoError(t, l.err)
		require.Len(t, l.live, 1)
	case <-time.After(100 * time.Millisecond):
		close(gate)
		<-got
		t.Fatal("List waited for the bridge's creation")
	}
	require.NoError(t, <-initErr)
}

// Concurrent callers for one call's bridge share a single creation: a
// second caller waits for the first's, and gets the same bridge.
func TestEnsureBridge_ConcurrentCallersShareOneCreation(t *testing.T) {
	ctx := context.Background()
	h := newHarness()
	var creations atomic.Int32
	reached, gate := make(chan struct{}, 1), make(chan struct{})
	h.mediaGW.onCreateBridge = func() {
		creations.Add(1)
		select {
		case reached <- struct{}{}:
		default:
		}
		<-gate
	}
	initErr := make(chan error, 1)
	go func() {
		_, err := initiateForTenant(ctx, h, shareddomain.NewTenantID())
		initErr <- err
	}()
	<-reached
	callID := onlyStoredCall(h)

	type result struct {
		id  ports.BridgeID
		err error
	}
	second := make(chan result, 1)
	go func() {
		id, err := h.svc.EnsureBridgeForTest(ctx, callID)
		second <- result{id, err}
	}()
	time.Sleep(20 * time.Millisecond) // the second caller is waiting
	close(gate)
	require.NoError(t, <-initErr)
	got := <-second
	require.NoError(t, got.err)
	assert.Equal(t, ports.BridgeID("bridge-1"), got.id)
	assert.Equal(t, int32(1), creations.Load())
}

// onlyStoredCall is the id of the one call the store holds.
func onlyStoredCall(h *harness) shareddomain.CallID {
	h.callStore.mu.Lock()
	defer h.callStore.mu.Unlock()
	var id shareddomain.CallID
	for _, c := range h.callStore.calls {
		id = c.ID
	}
	return id
}

// A call hung up while its bridge is being created: the bridge is
// destroyed once it exists (never left in the engine), no leg is
// originated, and InitiateCall reports the call, not an error.
func TestInitiateCall_HungUpWhileItsBridgeIsCreated(t *testing.T) {
	ctx := context.Background()
	h := newHarness()
	tenant := shareddomain.NewTenantID()
	reached, gate := make(chan struct{}, 1), make(chan struct{})
	h.mediaGW.onCreateBridge = func() {
		select {
		case reached <- struct{}{}:
		default:
		}
		<-gate
	}
	type result struct {
		id  shareddomain.CallID
		err error
	}
	initRes := make(chan result, 1)
	go func() {
		id, err := initiateForTenant(ctx, h, tenant)
		initRes <- result{id, err}
	}()
	<-reached
	callID := onlyStoredCall(h)

	hungUp := make(chan error, 1)
	go func() { hungUp <- h.svc.HangupCall(ctx, callID, "admin") }()
	select {
	case err := <-hungUp:
		close(gate)
		require.NoError(t, err)
	case <-time.After(time.Second):
		close(gate)
		<-hungUp
		t.Fatal("the hang-up waited for the bridge's creation")
	}
	res := <-initRes
	require.NoError(t, res.err)
	assert.Equal(t, callID, res.id)

	assert.Equal(t, domain.CallTerminated, h.callStore.get(callID).State)
	assert.Empty(t, h.mediaGW.originated())
	h.mediaGW.mu.Lock()
	destroyed := append([]ports.BridgeID(nil), h.mediaGW.destroyedBridges...)
	h.mediaGW.mu.Unlock()
	assert.Equal(t, []ports.BridgeID{"bridge-1"}, destroyed)
}

// gatedLicense holds screening open until the test lets it go.
type gatedLicense struct{ reached, gate chan struct{} }

func (g gatedLicense) ValidateCapacity(context.Context, shareddomain.TenantID, string, int) (ports.CapacityVerdict, error) {
	g.reached <- struct{}{}
	<-g.gate
	return ports.CapacityVerdict{Permitted: true}, nil
}

func (gatedLicense) ReleaseCapacity(context.Context, string) error { return nil }

// A hang-up reaching a call InitiateCall is still screening waits for the
// call's lock: InitiateCall holds it from storing the call until it is
// Presenting. The hang-up then ends the call.
func TestInitiateCall_HangupWaitsForScreening(t *testing.T) {
	ctx := context.Background()
	h := newHarness()
	license := gatedLicense{reached: make(chan struct{}, 1), gate: make(chan struct{})}
	h.svc = application.NewService(h.mediaGW, h.callStore, license,
		application.NewAlwaysPermitCompliance(), h.registry, 20, discardLogger())
	initErr := make(chan error, 1)
	go func() {
		_, err := initiateForTenant(ctx, h, shareddomain.NewTenantID())
		initErr <- err
	}()
	<-license.reached
	callID := onlyStoredCall(h)

	hungUp := make(chan error, 1)
	go func() { hungUp <- h.svc.HangupCall(ctx, callID, "admin") }()
	select {
	case err := <-hungUp:
		close(license.gate)
		t.Fatalf("the hang-up ran while InitiateCall was screening (err %v)", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(license.gate)
	require.NoError(t, <-initErr)
	require.NoError(t, <-hungUp)
	assert.Equal(t, domain.CallTerminated, h.callStore.get(callID).State)
}
