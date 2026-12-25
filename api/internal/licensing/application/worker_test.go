package application_test

// Task 1.3 of openspec/changes/licensing-daily-confirmation (design D4).
// The ConfirmationWorker checks once at start, then on every tick, and
// calls VerifyDailyEntitlement only when the last confirmation is older
// than 24 hours. It returns when its context is cancelled, and a failed
// check never stops the loop.
//
// Spec scenarios (specs/licensing): "Confirmation runs at start", "A
// recent confirmation is not repeated", "The schedule stops with the
// installation" (coverage.md, 1.3).

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/licensing/application"
	"atsap-api/internal/licensing/domain"
	"atsap-api/internal/licensing/ports"
)

// manualTicker is a tick source the test fires by hand, so the worker's
// schedule is driven without sleeping for an interval.
type manualTicker struct {
	c        chan time.Time
	mu       sync.Mutex
	interval time.Duration
	stopped  bool
}

func newManualTicker() *manualTicker { return &manualTicker{c: make(chan time.Time)} }

func (m *manualTicker) factory(d time.Duration) (<-chan time.Time, func()) {
	m.mu.Lock()
	m.interval = d
	m.mu.Unlock()
	return m.c, func() { m.mu.Lock(); m.stopped = true; m.mu.Unlock() }
}

// tick delivers one tick; it blocks until the worker receives it.
func (m *manualTicker) tick(t *testing.T) {
	t.Helper()
	select {
	case m.c <- time.Time{}:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not receive the tick")
	}
}

// workerRig is a real Service (fake store, fake confirmer, fake clock)
// with a ConfirmationWorker over it.
type workerRig struct {
	*confirmRig
	fc     *fakeConfirmer
	ticker *manualTicker
	worker *application.ConfirmationWorker
}

func newWorkerRig(t *testing.T) *workerRig {
	t.Helper()
	fc := &fakeConfirmer{}
	r := newConfirmRig(t, fc)
	require.NoError(t, r.svc.ApplyLicenseKey(context.Background(), r.sign(licensed(32))))
	tk := newManualTicker()
	w := application.NewConfirmationWorker(r.svc, slog.New(r.logs)).
		WithClock(r.clock.Now).
		WithTicker(tk.factory)
	return &workerRig{confirmRig: r, fc: fc, ticker: tk, worker: w}
}

// run starts Run in a goroutine and returns a cancel that waits for it.
func (r *workerRig) run(t *testing.T, interval time.Duration) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.worker.Run(ctx, interval); close(done) }()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("Run did not return after cancel")
		}
	}
}

func eventually(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	require.Eventually(t, cond, 2*time.Second, 2*time.Millisecond, msg)
}

// TestConfirmationWorker_RunsOnceAtStart — scenario "Confirmation runs
// at start". With a 1 h interval no tick fires during the test, so any
// attempt is the boot check.
func TestConfirmationWorker_RunsOnceAtStart(t *testing.T) {
	r := newWorkerRig(t)
	r.clock.Set(now.Add(2 * 24 * time.Hour))

	stop := r.run(t, time.Hour)

	eventually(t, func() bool { return r.fc.calls() == 1 }, "Run confirms before any tick")
	stop() // the worker has returned; the store is safe to read
	assert.Equal(t, now.Add(2*24*time.Hour), r.store.lic.LastConfirmedAt)
	r.ticker.mu.Lock()
	assert.Equal(t, time.Hour, r.ticker.interval, "the interval is passed to the ticker")
	r.ticker.mu.Unlock()
}

// TestConfirmationWorker_SkipsWhenConfirmedWithin24h — scenario "A
// recent confirmation is not repeated".
func TestConfirmationWorker_SkipsWhenConfirmedWithin24h(t *testing.T) {
	r := newWorkerRig(t)
	r.clock.Set(now.Add(23 * time.Hour))

	r.worker.RunOnce(context.Background())

	assert.Equal(t, 0, r.fc.calls(), "confirmed 23 h ago: no attempt")
	assert.Equal(t, now, r.store.lic.LastConfirmedAt)
}

// TestConfirmationWorker_ConfirmsWhenOlderThan24h — scenario "A recent
// confirmation is not repeated", the other side of the boundary; and
// the schedule: a later tick confirms once the day has passed.
func TestConfirmationWorker_ConfirmsWhenOlderThan24h(t *testing.T) {
	t.Run("RunOnce", func(t *testing.T) {
		r := newWorkerRig(t)
		r.clock.Set(now.Add(25 * time.Hour))

		r.worker.RunOnce(context.Background())

		assert.Equal(t, 1, r.fc.calls())
		assert.Equal(t, now.Add(25*time.Hour), r.store.lic.LastConfirmedAt)
	})

	t.Run("on a tick after the day has passed", func(t *testing.T) {
		r := newWorkerRig(t)
		r.clock.Set(now.Add(time.Hour))
		stop := r.run(t, time.Hour)
		defer stop()

		r.ticker.tick(t) // ensures the boot check has completed
		assert.Equal(t, 0, r.fc.calls(), "boot and first tick are within 24 h")

		r.clock.Set(now.Add(24*time.Hour + time.Minute))
		r.ticker.tick(t)
		eventually(t, func() bool { return r.fc.calls() == 1 }, "the tick after 24 h confirms")

		r.clock.Set(now.Add(25 * time.Hour))
		r.ticker.tick(t)
		r.ticker.tick(t) // the previous check has completed
		assert.Equal(t, 1, r.fc.calls(), "just confirmed: later ticks skip")
	})
}

// TestConfirmationWorker_StopsOnCancel — scenario "The schedule stops
// with the installation".
func TestConfirmationWorker_StopsOnCancel(t *testing.T) {
	r := newWorkerRig(t)
	r.clock.Set(now.Add(2 * 24 * time.Hour))
	stop := r.run(t, time.Hour)
	eventually(t, func() bool { return r.fc.calls() == 1 }, "boot check")

	stop() // fails the test if Run does not return

	r.clock.Set(now.Add(10 * 24 * time.Hour))
	select {
	case r.ticker.c <- time.Time{}:
		t.Fatal("a stopped worker received a tick")
	case <-time.After(5 * time.Millisecond):
	}
	assert.Equal(t, 1, r.fc.calls(), "no attempt after cancel")
	r.ticker.mu.Lock()
	assert.True(t, r.ticker.stopped, "the ticker is stopped on return")
	r.ticker.mu.Unlock()
}

// failingThenOK fails its first read and then delegates to the real
// service, proving one failed check does not stop the loop.
type failingThenOK struct {
	application.ConfirmationTarget
	mu    sync.Mutex
	fails int
}

func (f *failingThenOK) Status(ctx context.Context) (ports.LicenseStatus, error) {
	f.mu.Lock()
	if f.fails > 0 {
		f.fails--
		f.mu.Unlock()
		return ports.LicenseStatus{}, errors.New("database unavailable")
	}
	f.mu.Unlock()
	return f.ConfirmationTarget.Status(ctx)
}

// TestConfirmationWorker_FailedCheckDoesNotStopTheLoop — a failure in
// one check is logged and the next tick still checks.
func TestConfirmationWorker_FailedCheckDoesNotStopTheLoop(t *testing.T) {
	r := newWorkerRig(t)
	r.clock.Set(now.Add(2 * 24 * time.Hour))
	target := &failingThenOK{ConfirmationTarget: r.svc, fails: 1}
	r.worker = application.NewConfirmationWorker(target, slog.New(r.logs)).
		WithClock(r.clock.Now).
		WithTicker(r.ticker.factory)

	stop := r.run(t, time.Hour)
	defer stop()

	r.ticker.tick(t) // boot check (failed) has completed
	eventually(t, func() bool { return r.fc.calls() == 1 }, "the tick after a failed check confirms")
	assert.GreaterOrEqual(t, r.logs.count(), 1, "the failed check is logged")
}

// TestConfirmationWorker_NoLicenceIsNoOp — Setup has no confirmation
// time; the worker attempts nothing.
func TestConfirmationWorker_NoLicenceIsNoOp(t *testing.T) {
	fc := &fakeConfirmer{}
	r := newConfirmRig(t, fc)
	w := application.NewConfirmationWorker(r.svc, slog.New(r.logs)).WithClock(r.clock.Now)

	w.RunOnce(context.Background())

	assert.Equal(t, 0, fc.calls())
	assert.Equal(t, 0, r.logs.count(), "no licence is not a warning")
	st, err := r.svc.Status(context.Background())
	require.NoError(t, err)
	assert.Equal(t, domain.StateSetup, st.Entitlement.State)
}
