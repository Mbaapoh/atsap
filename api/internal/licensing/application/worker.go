package application

import (
	"context"
	"log/slog"
	"time"

	"atsap-api/internal/licensing/domain"
	"atsap-api/internal/licensing/ports"
)

// confirmationAge is how old the last confirmation must be before the
// worker asks for another (design D4 of licensing-daily-confirmation).
const confirmationAge = 24 * time.Hour

// ConfirmationTarget is the narrow view of the licensing Service the
// worker needs: the existing status read, for last_confirmed_at, and
// the scheduled confirmation itself. *Service satisfies it.
type ConfirmationTarget interface {
	Status(ctx context.Context) (ports.LicenseStatus, error)
	VerifyDailyEntitlement(ctx context.Context) (domain.State, error)
}

var _ ConfirmationTarget = (*Service)(nil)

// TickerFunc returns a tick channel firing every interval and a func
// that stops it. The default wraps time.NewTicker.
type TickerFunc func(interval time.Duration) (<-chan time.Time, func())

// ConfirmationWorker runs the daily entitlement confirmation on its own
// schedule, outside every call path (AC-06.3, design D4).
type ConfirmationWorker struct {
	target    ConfirmationTarget
	now       func() time.Time
	newTicker TickerFunc
	logger    *slog.Logger
}

// NewConfirmationWorker returns a worker confirming through target.
func NewConfirmationWorker(target ConfirmationTarget, logger *slog.Logger) *ConfirmationWorker {
	return &ConfirmationWorker{
		target: target,
		now:    func() time.Time { return time.Now().UTC() },
		newTicker: func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		},
		logger: logger,
	}
}

// WithClock injects the clock the 24-hour age is measured against.
func (w *ConfirmationWorker) WithClock(now func() time.Time) *ConfirmationWorker {
	w.now = now
	return w
}

// WithTicker injects the tick source, so tests drive the schedule
// without waiting an interval.
func (w *ConfirmationWorker) WithTicker(f TickerFunc) *ConfirmationWorker {
	w.newTicker = f
	return w
}

// RunOnce confirms when the last confirmation is 24 hours old or more,
// and otherwise does nothing. No licence means nothing to confirm.
// Failures are logged, never returned: the next check retries, and the
// grace period exists so a missed confirmation is survivable.
func (w *ConfirmationWorker) RunOnce(ctx context.Context) {
	st, err := w.target.Status(ctx)
	if err != nil {
		w.logger.Warn("licensing: reading the licence status for confirmation failed", "error", err)
		return
	}
	if st.LastConfirmedAt == nil {
		// Setup, or a licence that no longer verifies: nothing to confirm.
		return
	}
	if w.now().Sub(*st.LastConfirmedAt) < confirmationAge {
		return
	}
	if _, err := w.target.VerifyDailyEntitlement(ctx); err != nil {
		w.logger.Warn("licensing: scheduled entitlement confirmation failed", "error", err)
	}
}

// Run checks once immediately, then on every tick of interval, until
// ctx is cancelled. The caller owns the goroutine: Run blocks until
// ctx.Done().
func (w *ConfirmationWorker) Run(ctx context.Context, interval time.Duration) {
	ticks, stop := w.newTicker(interval)
	defer stop()

	w.RunOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			w.RunOnce(ctx)
		}
	}
}
