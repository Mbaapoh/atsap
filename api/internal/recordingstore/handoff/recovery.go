package handoff

import (
	"context"
	"errors"
	"fmt"
	"time"

	"atsap-api/internal/recordingstore"
)

// DefaultStaleRecordingAge is the default threshold past which an orphaned
// "recording" hand-off row is treated as finished during periodic recovery
// (10 min max message length + 2 min grace; pbx-voicemail design D12).
const DefaultStaleRecordingAge = 12 * time.Minute

// RecoveryOps mutates one locked "recording" hand-off row during restart or
// stale recovery.
type RecoveryOps interface {
	MarkFinished(ctx context.Context, durationMS int) error
	DeleteRow(ctx context.Context) error
}

// RecordingRecoveryStore finds and locks "recording" hand-off rows across
// tenants (each processed under that tenant's RLS).
type RecordingRecoveryStore interface {
	// StaleRecordings returns recording-state rows for purpose. When
	// createdBefore is zero, every recording-state row is returned (used at
	// start-up when FL-04 ended all calls).
	StaleRecordings(ctx context.Context, purpose string, createdBefore time.Time) ([]DueRef, error)
	// RecoverRow locks ref with FOR UPDATE SKIP LOCKED inside a tenant-scoped
	// transaction and invokes fn. Returns (false, nil) if locked or missing.
	RecoverRow(ctx context.Context, ref DueRef, fn func(ctx context.Context, row Row, ops RecoveryOps) error) (bool, error)
}

// RecoveryConfig configures a Recoverer.
type RecoveryConfig struct {
	Store         RecordingRecoveryStore
	Spool         Spool
	Worker        *Worker
	Purpose       string
	MinDurationMS int
	IsLive        func(spoolName string) bool
	Now           func() time.Time
}

// RecoverySummary reports what one recovery pass did.
type RecoverySummary struct {
	Promoted  int // >= MinDurationMS: marked finished and queued for upload/deposit
	Discarded int // < MinDurationMS or invalid WAV: spool and row deleted
	Missing   int // spool file absent: orphaned recording row deleted
	Skipped   int // still live or already advanced
}

// Recoverer recovers "recording" hand-offs whose call ended during an API
// restart or crash by reading the duration from the spool WAV header
// (pbx-voicemail task 3.6, design D12).
type Recoverer struct {
	cfg RecoveryConfig
}

// NewRecoverer returns a configured Recoverer.
func NewRecoverer(cfg RecoveryConfig) *Recoverer {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Recoverer{cfg: cfg}
}

// RecoverStartup recovers every leftover "recording" hand-off row after an
// API restart (FL-04 ends live calls on restart) and immediately drains the
// hand-off worker so qualifying recordings are encrypted and deposited.
func (r *Recoverer) RecoverStartup(ctx context.Context) (RecoverySummary, error) {
	return r.recoverOlderThan(ctx, time.Time{}, false)
}

// RecoverStale recovers "recording" hand-off rows older than maxAge whose
// spool file is no longer live.
func (r *Recoverer) RecoverStale(ctx context.Context, maxAge time.Duration) (RecoverySummary, error) {
	if maxAge <= 0 {
		maxAge = DefaultStaleRecordingAge
	}
	return r.recoverOlderThan(ctx, r.cfg.Now().Add(-maxAge), true)
}

func (r *Recoverer) recoverOlderThan(ctx context.Context, createdBefore time.Time, checkLive bool) (RecoverySummary, error) {
	var summary RecoverySummary
	refs, err := r.cfg.Store.StaleRecordings(ctx, r.cfg.Purpose, createdBefore)
	if err != nil {
		return summary, fmt.Errorf("handoff recovery: list stale recordings: %w", err)
	}
	var firstErr error
	for _, ref := range refs {
		if ctx.Err() != nil {
			return summary, ctx.Err()
		}
		_, err := r.cfg.Store.RecoverRow(ctx, ref, func(ctx context.Context, row Row, ops RecoveryOps) error {
			return r.recoverOne(ctx, row, ops, checkLive, &summary)
		})
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if summary.Promoted > 0 && r.cfg.Worker != nil {
		if _, err := r.cfg.Worker.ProcessDue(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return summary, firstErr
}

func (r *Recoverer) recoverOne(ctx context.Context, row Row, ops RecoveryOps, checkLive bool, summary *RecoverySummary) error {
	if row.State != StateRecording {
		summary.Skipped++
		return nil
	}
	if checkLive && r.cfg.IsLive != nil && r.cfg.IsLive(row.SpoolName) {
		summary.Skipped++
		return nil
	}

	rc, size, err := r.cfg.Spool.Open(ctx, row.SpoolName)
	if errors.Is(err, recordingstore.ErrNotFound) {
		summary.Missing++
		return ops.DeleteRow(ctx)
	}
	if err != nil {
		return fmt.Errorf("handoff recovery: open spool for handoff %s: %w", row.ID, err)
	}
	durMS, parseErr := ParseWAVDurationMSWithSize(rc, size)
	_ = rc.Close()

	if parseErr != nil || (r.cfg.MinDurationMS > 0 && durMS < r.cfg.MinDurationMS) {
		if derr := r.cfg.Spool.Delete(ctx, row.SpoolName); derr != nil {
			return fmt.Errorf("handoff recovery: delete discarded spool for handoff %s: %w", row.ID, derr)
		}
		summary.Discarded++
		return ops.DeleteRow(ctx)
	}

	if err := ops.MarkFinished(ctx, durMS); err != nil {
		return fmt.Errorf("handoff recovery: mark finished: %w", err)
	}
	summary.Promoted++
	return nil
}
