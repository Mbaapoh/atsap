package application_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/telephony/application"
	"atsap-api/internal/telephony/ports"
)

// pbx-queues task 3.7 gate: LLD-01 §22 "App restarted, engine alive"
// with no FL-04 re-adoption. At startup, before any ARI event is taken,
// telephony hangs up every channel the app owns and destroys every
// bridge it named, so no offer leg rings on and no caller waits on in a
// bridge nobody serves.

type fakeSweepGateway struct {
	mu          sync.Mutex
	channels    []ports.EngineChannel
	bridges     []ports.BridgeID
	listFails   int // the first listFails List calls fail
	listCalls   int
	hangupErr   map[ports.ChannelRef]error
	destroyErr  map[ports.BridgeID]error
	hungUp      []ports.ChannelRef
	destroyed   []ports.BridgeID
	ops         []string
	listBlocked bool // ListChannels always fails
}

func (f *fakeSweepGateway) ListChannels(context.Context) ([]ports.EngineChannel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listCalls++
	if f.listBlocked || f.listCalls <= f.listFails {
		return nil, errors.New("ari unreachable")
	}
	return append([]ports.EngineChannel(nil), f.channels...), nil
}

func (f *fakeSweepGateway) ListBridges(context.Context) ([]ports.BridgeID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ports.BridgeID(nil), f.bridges...), nil
}

func (f *fakeSweepGateway) HangupChannel(_ context.Context, ref ports.ChannelRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.hangupErr[ref]; err != nil {
		return err
	}
	f.hungUp = append(f.hungUp, ref)
	f.ops = append(f.ops, "hangup "+string(ref))
	return nil
}

func (f *fakeSweepGateway) DestroyBridge(_ context.Context, id ports.BridgeID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.destroyErr[id]; err != nil {
		return err
	}
	f.destroyed = append(f.destroyed, id)
	f.ops = append(f.ops, "destroy "+string(id))
	return nil
}

func sweepConfig() application.StartupSweepConfig {
	return application.StartupSweepConfig{AppName: "voip-app", Attempts: 3, Backoff: time.Millisecond}
}

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func engineWithEveryKindOfResource() *fakeSweepGateway {
	return &fakeSweepGateway{
		channels: []ports.EngineChannel{
			{ID: "atsa-part-1111"},                        // an originated participant leg
			{ID: "acdo-2222-0"},                           // a queue offer leg
			{ID: "1700000000.42", StasisApp: "voip-app"},  // an inbound caller in our app
			{ID: "1700000000.43", StasisApp: "other-app"}, // another app's caller
			{ID: "1700000000.44"},                         // a channel in no Stasis app
			{ID: "aitap-3333", StasisApp: "voip-app"},     // LLD-10's AI tap, swept by LLD-10
			{ID: "aixm-4444", StasisApp: "voip-app"},      // LLD-10's AI mix leg
			{ID: "other-acdo-5555"},                       // a prefix that only contains ours
		},
		bridges: []ports.BridgeID{
			"atsa-q-6666",  // a queue holding bridge
			"atsa-m-7777",  // a main bridge named per LLD-01 §5
			"aitapbr-8888", // LLD-10's AI tap bridge
			"9b7c-anon",    // a bridge someone else created
		},
	}
}

func TestStartupSweep_HangsUpOwnedChannelsAndDestroysOwnedBridges(t *testing.T) {
	gw := engineWithEveryKindOfResource()

	res := application.SweepEngineAtStartup(context.Background(), gw, sweepConfig(), quietLogger())

	assert.ElementsMatch(t, []ports.ChannelRef{"atsa-part-1111", "acdo-2222-0", "1700000000.42"}, gw.hungUp)
	assert.ElementsMatch(t, []ports.BridgeID{"atsa-q-6666", "atsa-m-7777"}, gw.destroyed)
	assert.Equal(t, application.StartupSweepResult{Listed: true, ChannelsHungUp: 3, BridgesDestroyed: 2}, res)
}

func TestStartupSweep_HangsUpChannelsBeforeDestroyingBridges(t *testing.T) {
	gw := engineWithEveryKindOfResource()

	application.SweepEngineAtStartup(context.Background(), gw, sweepConfig(), quietLogger())

	callerHangup := slices.IndexFunc(gw.ops, func(op string) bool { return op == "hangup 1700000000.42" })
	firstDestroy := slices.IndexFunc(gw.ops, func(op string) bool { return op == "destroy atsa-q-6666" })
	require.NotEqual(t, -1, callerHangup)
	require.NotEqual(t, -1, firstDestroy)
	assert.Less(t, callerHangup, firstDestroy, "channels go before their bridges: %v", gw.ops)
}

func TestStartupSweep_RetriesListingThenSweeps(t *testing.T) {
	gw := engineWithEveryKindOfResource()
	gw.listFails = 2

	res := application.SweepEngineAtStartup(context.Background(), gw, sweepConfig(), quietLogger())

	assert.True(t, res.Listed)
	assert.Equal(t, 3, gw.listCalls)
	assert.Equal(t, 3, res.ChannelsHungUp)
}

func TestStartupSweep_GivesUpAfterBoundedAttemptsWithoutBlocking(t *testing.T) {
	gw := engineWithEveryKindOfResource()
	gw.listBlocked = true

	done := make(chan application.StartupSweepResult, 1)
	go func() {
		done <- application.SweepEngineAtStartup(context.Background(), gw, sweepConfig(), quietLogger())
	}()

	select {
	case res := <-done:
		assert.False(t, res.Listed)
		assert.Equal(t, 3, gw.listCalls, "exactly the configured attempts")
		assert.Empty(t, gw.hungUp)
	case <-time.After(5 * time.Second):
		t.Fatal("the sweep blocked startup")
	}
}

func TestStartupSweep_StopsRetryingWhenTheContextEnds(t *testing.T) {
	gw := engineWithEveryKindOfResource()
	gw.listBlocked = true
	cfg := sweepConfig()
	cfg.Attempts = 1000
	cfg.Backoff = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	res := application.SweepEngineAtStartup(ctx, gw, cfg, quietLogger())

	assert.False(t, res.Listed)
	assert.Equal(t, 1, gw.listCalls)
}

func TestStartupSweep_CountsAFailedStepAndCarriesOn(t *testing.T) {
	gw := engineWithEveryKindOfResource()
	gw.hangupErr = map[ports.ChannelRef]error{"acdo-2222-0": errors.New("boom")}
	gw.destroyErr = map[ports.BridgeID]error{"atsa-q-6666": errors.New("boom")}

	res := application.SweepEngineAtStartup(context.Background(), gw, sweepConfig(), quietLogger())

	assert.Equal(t, application.StartupSweepResult{Listed: true, ChannelsHungUp: 2, BridgesDestroyed: 1, Failures: 2}, res)
	assert.Contains(t, gw.destroyed, ports.BridgeID("atsa-m-7777"))
}

func TestStartupSweep_EmptyAppNameNeverClaimsUnprefixedChannels(t *testing.T) {
	gw := &fakeSweepGateway{channels: []ports.EngineChannel{{ID: "1700000000.1"}, {ID: "1700000000.2", StasisApp: "x"}}}
	cfg := sweepConfig()
	cfg.AppName = ""

	res := application.SweepEngineAtStartup(context.Background(), gw, cfg, quietLogger())

	assert.Empty(t, gw.hungUp)
	assert.Zero(t, res.ChannelsHungUp)
}
