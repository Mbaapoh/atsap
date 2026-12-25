package application_test

// Task 1.2 of openspec/changes/licensing-daily-confirmation (design D1).
// VerifyDailyEntitlement calls EntitlementConfirmer.Confirm before
// Store.TouchConfirmed, and touches only when Confirm succeeds.
//
// Spec scenarios (specs/licensing): "Confirmation runs on its own
// schedule", "A failed confirmation does not advance the last confirmed
// time", "An expired licence is not confirmed", "A tampered licence is
// not confirmed", "No licence means no confirmation", "An unreachable
// entitlement service does not affect calls", "A slow entitlement
// service does not affect calls".
//
// Replaces TestVerifyDailyEntitlement and rewrites
// TestConfirmationFailureDoesNotAffectCallSetup (coverage.md, 1.2).

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/licensing/application"
	"atsap-api/internal/licensing/confirmer"
	"atsap-api/internal/licensing/domain"
	"atsap-api/internal/licensing/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// fakeClock is a settable clock shared by the service and, where used,
// the real Local confirmer.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// fakeConfirmer records every Confirm call and answers with err.
type fakeConfirmer struct {
	mu        sync.Mutex
	err       error
	instances []string
}

func (f *fakeConfirmer) Confirm(_ context.Context, instanceID, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.instances = append(f.instances, instanceID)
	return f.err
}

func (f *fakeConfirmer) calls() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.instances) }

var _ ports.EntitlementConfirmer = (*fakeConfirmer)(nil)

// warnRecorder is a slog.Handler that keeps every record at WARN or above.
type warnRecorder struct {
	mu    sync.Mutex
	warns []slog.Record
}

func (h *warnRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (h *warnRecorder) Handle(_ context.Context, r slog.Record) error {
	if r.Level >= slog.LevelWarn {
		h.mu.Lock()
		h.warns = append(h.warns, r)
		h.mu.Unlock()
	}
	return nil
}
func (h *warnRecorder) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *warnRecorder) WithGroup(string) slog.Handler      { return h }
func (h *warnRecorder) count() int                         { h.mu.Lock(); defer h.mu.Unlock(); return len(h.warns) }

// confirmRig is newRig plus a fake clock, a captured logger and a
// confirmer injected with Service.WithConfirmer (the API task 1.2 adds).
type confirmRig struct {
	*rig
	clock *fakeClock
	logs  *warnRecorder
}

func newConfirmRig(t *testing.T, c ports.EntitlementConfirmer) *confirmRig {
	t.Helper()
	base := newRig(t)
	clock := &fakeClock{t: now}
	logs := &warnRecorder{}
	base.svc = application.NewService(base.store, base.keys, slog.New(logs)).
		WithClock(clock.Now).
		WithConfirmer(c)
	return &confirmRig{rig: base, clock: clock, logs: logs}
}

// TestVerifyDailyEntitlement_ConfirmedAdvancesLastConfirmed — scenario
// "Confirmation runs on its own schedule".
func TestVerifyDailyEntitlement_ConfirmedAdvancesLastConfirmed(t *testing.T) {
	ctx := context.Background()
	fc := &fakeConfirmer{}
	r := newConfirmRig(t, fc)
	require.NoError(t, r.svc.ApplyLicenseKey(ctx, r.sign(licensed(32))))

	later := now.Add(3 * 24 * time.Hour)
	r.clock.Set(later)

	state, err := r.svc.VerifyDailyEntitlement(ctx)

	require.NoError(t, err)
	assert.Equal(t, domain.StateValid, state)
	assert.Equal(t, later, r.store.lic.LastConfirmedAt)
	assert.Equal(t, 1, r.store.touches)
	// Interim: there is no independent installation identity yet, so the
	// stored licence's InstanceID is what is confirmed (D1).
	assert.Equal(t, []string{licensed(32).InstanceID}, fc.instances,
		"Confirm is called once, with the stored licence's instance ID")
}

// TestVerifyDailyEntitlement_RefusedLeavesLastConfirmedAndWarns —
// scenario "A failed confirmation does not advance the last confirmed
// time".
func TestVerifyDailyEntitlement_RefusedLeavesLastConfirmedAndWarns(t *testing.T) {
	ctx := context.Background()

	t.Run("a refused confirmation does not touch", func(t *testing.T) {
		fc := &fakeConfirmer{err: errors.New("entitlement service unreachable")}
		r := newConfirmRig(t, fc)
		require.NoError(t, r.svc.ApplyLicenseKey(ctx, r.sign(licensed(32))))
		confirmedAt := r.store.lic.LastConfirmedAt

		r.clock.Set(now.Add(2 * 24 * time.Hour))

		state, err := r.svc.VerifyDailyEntitlement(ctx)

		require.NoError(t, err, "a failed confirmation is survivable by design: that is what grace is for")
		assert.Equal(t, 1, fc.calls(), "Confirm is attempted")
		assert.Zero(t, r.store.touches, "a refused confirmation must not touch")
		assert.Equal(t, confirmedAt, r.store.lic.LastConfirmedAt, "last confirmed time is unchanged")
		assert.Equal(t, domain.StateUnverified, state, "the elapsed-time state: two days since the last success")
		assert.Equal(t, 1, r.logs.count(), "exactly one WARN record")
	})

	t.Run("a confirmation whose touch fails also warns and keeps the elapsed-time state", func(t *testing.T) {
		fc := &fakeConfirmer{}
		r := newConfirmRig(t, fc)
		require.NoError(t, r.svc.ApplyLicenseKey(ctx, r.sign(licensed(32))))
		r.store.failTouch = errors.New("database unavailable")
		r.clock.Set(now.Add(2 * 24 * time.Hour))

		state, err := r.svc.VerifyDailyEntitlement(ctx)

		require.NoError(t, err)
		assert.Equal(t, domain.StateUnverified, state)
		assert.Equal(t, 1, r.logs.count(), "exactly one WARN record")
	})
}

// TestVerifyDailyEntitlement_ExpiredNotConfirmed — scenario "An expired
// licence is not confirmed", through the real Local confirmer.
func TestVerifyDailyEntitlement_ExpiredNotConfirmed(t *testing.T) {
	ctx := context.Background()
	base := newRig(t)
	clock := &fakeClock{t: now}
	svc := application.NewService(base.store, base.keys, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithClock(clock.Now).
		WithConfirmer(confirmer.NewLocal(base.store, base.keys, clock.Now))

	tok := licensed(32)
	tok.ExpiresAt = now.Add(24 * time.Hour)
	require.NoError(t, svc.ApplyLicenseKey(ctx, base.sign(tok)))
	confirmedAt := base.store.lic.LastConfirmedAt

	clock.Set(now.Add(25 * time.Hour))

	state, err := svc.VerifyDailyEntitlement(ctx)

	require.NoError(t, err)
	assert.Zero(t, base.store.touches, "an expired licence must not be confirmed")
	assert.Equal(t, confirmedAt, base.store.lic.LastConfirmedAt)
	assert.Equal(t, domain.StateDegraded, state)
}

// TestVerifyDailyEntitlement_TamperedNotConfirmed — scenario "A tampered
// licence is not confirmed", through the real Local confirmer.
func TestVerifyDailyEntitlement_TamperedNotConfirmed(t *testing.T) {
	ctx := context.Background()
	base := newRig(t)
	clock := &fakeClock{t: now}
	svc := application.NewService(base.store, base.keys, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithClock(clock.Now).
		WithConfirmer(confirmer.NewLocal(base.store, base.keys, clock.Now))

	require.NoError(t, svc.ApplyLicenseKey(ctx, base.sign(licensed(32))))
	confirmedAt := base.store.lic.LastConfirmedAt

	// The payload now claims more than was signed: the signature is broken.
	forged, err := json.Marshal(licensed(99999))
	require.NoError(t, err)
	base.store.lic.SignedPayload = forged
	clock.Set(now.Add(2 * 24 * time.Hour))

	state, err := svc.VerifyDailyEntitlement(ctx)

	require.NoError(t, err)
	assert.Zero(t, base.store.touches, "a tampered licence must not be confirmed")
	assert.Equal(t, confirmedAt, base.store.lic.LastConfirmedAt)
	assert.Equal(t, domain.StateDegraded, state)
}

// TestVerifyDailyEntitlement_NoLicenceIsNoOp — scenario "No licence means
// no confirmation".
func TestVerifyDailyEntitlement_NoLicenceIsNoOp(t *testing.T) {
	fc := &fakeConfirmer{}
	r := newConfirmRig(t, fc)

	state, err := r.svc.VerifyDailyEntitlement(context.Background())

	require.NoError(t, err)
	assert.Equal(t, domain.StateSetup, state)
	assert.Zero(t, fc.calls(), "there is no licence to confirm")
	assert.Zero(t, r.store.touches)
}

// TestConfirmationFailureDoesNotAffectCallSetup is AC-06.3, scenario "An
// unreachable entitlement service does not affect calls". Rewritten for
// D1: the confirmer refuses, rather than the store failing to touch.
func TestConfirmationFailureDoesNotAffectCallSetup(t *testing.T) {
	ctx := context.Background()
	r := newConfirmRig(t, &fakeConfirmer{err: errors.New("entitlement service unreachable")})
	require.NoError(t, r.svc.ApplyLicenseKey(ctx, r.sign(licensed(4))))

	_, _ = r.svc.VerifyDailyEntitlement(ctx)

	for i := 0; i < 4; i++ {
		v, err := r.svc.ValidateCapacity(ctx, shareddomain.NewTenantID(), string(rune('a'+i)), 1)
		require.NoError(t, err)
		assert.True(t, v.Permitted, "call setup is unaffected by a failing confirmation")
	}
	assert.Zero(t, r.store.touches, "a refused confirmation does not touch")
}

// TestValidateCapacity_NeverCallsConfirmer — scenario "An unreachable
// entitlement service does not affect calls": the call path never
// consults the confirmer.
func TestValidateCapacity_NeverCallsConfirmer(t *testing.T) {
	ctx := context.Background()
	fc := &fakeConfirmer{}
	r := newConfirmRig(t, fc)
	require.NoError(t, r.svc.ApplyLicenseKey(ctx, r.sign(licensed(4))))

	v, err := r.svc.ValidateCapacity(ctx, shareddomain.NewTenantID(), "call-1", 1)
	require.NoError(t, err)
	require.True(t, v.Permitted)
	require.NoError(t, r.svc.ReleaseCapacity(ctx, "call-1"))

	assert.Zero(t, fc.calls(), "reserve and release never call the confirmer (AC-06.3)")
}

// blockingConfirmer signals entry and then blocks until its context ends.
type blockingConfirmer struct{ entered chan struct{} }

func (b *blockingConfirmer) Confirm(ctx context.Context, _, _ string) error {
	close(b.entered)
	<-ctx.Done()
	return ctx.Err()
}

// TestValidateCapacity_DoesNotWaitOnBlockingConfirmer — scenario "A slow
// entitlement service does not affect calls".
func TestValidateCapacity_DoesNotWaitOnBlockingConfirmer(t *testing.T) {
	ctx := context.Background()
	bc := &blockingConfirmer{entered: make(chan struct{})}
	r := newConfirmRig(t, bc)
	require.NoError(t, r.svc.ApplyLicenseKey(ctx, r.sign(licensed(4))))

	confirmCtx, cancel := context.WithCancel(ctx)
	verified := make(chan struct{})
	go func() {
		defer close(verified)
		_, _ = r.svc.VerifyDailyEntitlement(confirmCtx)
	}()
	t.Cleanup(func() { cancel(); <-verified })

	select {
	case <-bc.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("VerifyDailyEntitlement never called Confirm")
	}

	done := make(chan domain.CapacityVerdict, 1)
	go func() {
		v, _ := r.svc.ValidateCapacity(ctx, shareddomain.NewTenantID(), "call-1", 1)
		done <- v
	}()

	select {
	case v := <-done:
		assert.True(t, v.Permitted, "call setup proceeds while confirmation hangs")
	case <-time.After(200 * time.Millisecond):
		t.Fatal("ValidateCapacity waited on a blocked confirmer")
	}
}

// TestVerifyDailyEntitlement_NoConfirmerFailsSafe — with no confirmer
// configured, confirmation never succeeds: nothing is touched, a WARN is
// logged and the grace period keeps running (D1).
func TestVerifyDailyEntitlement_NoConfirmerFailsSafe(t *testing.T) {
	ctx := context.Background()
	base := newRig(t)
	clock := &fakeClock{t: now}
	logs := &warnRecorder{}
	svc := application.NewService(base.store, base.keys, slog.New(logs)).WithClock(clock.Now)
	require.NoError(t, svc.ApplyLicenseKey(ctx, base.sign(licensed(32))))
	confirmedAt := base.store.lic.LastConfirmedAt
	clock.Set(now.Add(2 * 24 * time.Hour))

	state, err := svc.VerifyDailyEntitlement(ctx)

	require.NoError(t, err)
	assert.Equal(t, domain.StateUnverified, state)
	assert.Zero(t, base.store.touches, "no confirmer must never count as a confirmation")
	assert.Equal(t, confirmedAt, base.store.lic.LastConfirmedAt)
	assert.Equal(t, 1, logs.count(), "exactly one WARN record")
}
