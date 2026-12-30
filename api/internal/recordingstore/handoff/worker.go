// Package handoff implements the journaled, at-least-once pipeline that
// moves finished recordings from the engine spool into the encrypted
// RecordingStore, calls the owning context's Completer, and only then
// deletes the spool file (pbx-voicemail design D4, D12).
package handoff

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"

	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
)

// Journal states matching recording_handoffs.state (migration 0044).
const (
	StateRecording = "recording"
	StateFinished  = "finished"
	StateUploaded  = "uploaded"
	StateCommitted = "committed"
)

// Default timing parameters (design D12).
const (
	DefaultPollInterval = 5 * time.Second
	DefaultAlertAfter   = 15 * time.Minute
	DefaultBatchSize    = 50
)

// ErrDiscard may be wrapped by a Completer to signal a permanent refusal
// (for example, a full mailbox at commit time). The worker deletes the
// stored object, the spool file, and the hand-off row.
var ErrDiscard = errors.New("handoff discarded by completer")

// ErrSpoolLowSpace is returned by FreeSpaceGuard when the spool volume has
// less free space than the configured minimum.
var ErrSpoolLowSpace = errors.New("recording spool free space below minimum")

// SpoolEntry describes one stored recording in the engine spool.
type SpoolEntry struct {
	Name       string
	Size       int64
	ModifiedAt time.Time
}

// Spool mirrors telephony/ports.EngineSpool without importing telephony
// (design D11). cmd/ wires the two together.
type Spool interface {
	Open(ctx context.Context, name string) (io.ReadCloser, int64, error)
	Delete(ctx context.Context, name string) error
	List(ctx context.Context, prefix string, olderThan time.Time) ([]SpoolEntry, error)
}

// Row is the hand-off journal record worked on by Worker.
type Row struct {
	TenantID      shareddomain.TenantID
	ID            uuid.UUID
	Purpose       string
	SpoolName     string
	StorageKey    string
	StoreRef      recordingstore.StoreRef
	Meta          []byte
	State         string
	DurationMS    int
	Attempts      int
	NextAttemptAt time.Time
	FirstFailedAt time.Time
	AlertedAt     time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// DueRef identifies one due hand-off row returned by a cross-tenant scan.
type DueRef struct {
	TenantID shareddomain.TenantID
	ID       uuid.UUID
}

// Journal is the persistence port implemented by recordingstore/postgres
// (via a thin adapter in cmd/ or tests). ProcessRow MUST run fn inside a
// tenant-scoped RLS transaction holding FOR UPDATE SKIP LOCKED on the row,
// and return (false, nil) if the row is locked by another worker or gone.
type Journal interface {
	Due(ctx context.Context, limit int) ([]DueRef, error)
	ProcessRow(ctx context.Context, ref DueRef, fn func(ctx context.Context, row Row, ops RowOps) error) (bool, error)
}

// RowOps mutates the locked hand-off row inside ProcessRow's transaction.
type RowOps interface {
	MarkUploaded(ctx context.Context, ref recordingstore.StoreRef) error
	MarkCommitted(ctx context.Context) error
	MarkRetry(ctx context.Context, nextAttemptAt time.Time, firstFailedAt time.Time, lastErr string) error
	MarkAlerted(ctx context.Context, at time.Time) error
	DeleteRow(ctx context.Context) error
}

// AlertFunc is invoked once per tenant/backend when a hand-off has been
// failing for longer than AlertAfter. Implementations must not include
// secrets, paths, or spool names in user-visible text.
type AlertFunc func(ctx context.Context, tenant shareddomain.TenantID, ref recordingstore.StoreRef)

// Config configures a Worker.
type Config struct {
	Store        recordingstore.RecordingStore
	Spool        Spool
	Journal      Journal
	Completers   map[string]recordingstore.Completer
	MinDurations map[string]int // purpose -> minimum duration in ms (e.g. "voicemail": 2000)
	PollInterval time.Duration
	AlertAfter   time.Duration
	BatchSize    int
	Now          func() time.Time
	OnAlert      AlertFunc
	KeyParser    func(tenant shareddomain.TenantID, raw string) (recordingstore.Key, error)
}

// Worker drains due hand-off rows with idempotent, crash-safe steps.
type Worker struct {
	cfg     Config
	wakeCh  chan struct{}
	alertMu sync.Mutex
	alerted map[alertKey]bool
}

type alertKey struct {
	tenant shareddomain.TenantID
	ref    recordingstore.StoreRef
}

// NewWorker returns a configured Worker.
func NewWorker(cfg Config) *Worker {
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = DefaultPollInterval
	}
	if cfg.AlertAfter <= 0 {
		cfg.AlertAfter = DefaultAlertAfter
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = DefaultBatchSize
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.KeyParser == nil {
		cfg.KeyParser = defaultParseKey
	}
	return &Worker{
		cfg:     cfg,
		wakeCh:  make(chan struct{}, 1),
		alerted: make(map[alertKey]bool),
	}
}

// Wake requests an immediate pass of ProcessDue (non-blocking).
func (w *Worker) Wake() {
	select {
	case w.wakeCh <- struct{}{}:
	default:
	}
}

// Run polls ProcessDue on PollInterval and on Wake until ctx is canceled.
func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.cfg.PollInterval)
	defer ticker.Stop()
	for {
		_, _ = w.ProcessDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-w.wakeCh:
		case <-ticker.C:
		}
	}
}

// ProcessDue scans up to BatchSize due hand-off rows and advances each one.
// Returns the number of rows actually claimed and processed.
func (w *Worker) ProcessDue(ctx context.Context) (int, error) {
	due, err := w.cfg.Journal.Due(ctx, w.cfg.BatchSize)
	if err != nil {
		return 0, fmt.Errorf("handoff: list due: %w", err)
	}
	processed := 0
	var firstErr error
	for _, ref := range due {
		if ctx.Err() != nil {
			return processed, ctx.Err()
		}
		claimed, err := w.cfg.Journal.ProcessRow(ctx, ref, w.advanceRow)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if claimed {
			processed++
		}
	}
	return processed, firstErr
}

// Backoff returns the retry delay for attempt (1-based) per design D12:
// 30 s, 2 min, 10 min, then 30 min forever.
func Backoff(attempt int) time.Duration {
	switch attempt {
	case 0, 1:
		return 30 * time.Second
	case 2:
		return 2 * time.Minute
	case 3:
		return 10 * time.Minute
	default:
		return 30 * time.Minute
	}
}

func (w *Worker) advanceRow(ctx context.Context, row Row, ops RowOps) error {
	switch row.State {
	case StateRecording:
		// Still recording; wait for Finished event or recovery sweep.
		return nil
	case StateFinished:
		return w.handleFinished(ctx, row, ops)
	case StateUploaded:
		return w.handleUploaded(ctx, row, ops)
	case StateCommitted:
		return w.handleCommitted(ctx, row, ops)
	default:
		return fmt.Errorf("handoff: unknown state %q", row.State)
	}
}

func (w *Worker) handleFinished(ctx context.Context, row Row, ops RowOps) error {
	if minMS := w.cfg.MinDurations[row.Purpose]; minMS > 0 && row.DurationMS < minMS {
		if err := w.cfg.Spool.Delete(ctx, row.SpoolName); err != nil {
			return w.scheduleRetry(ctx, row, ops, err)
		}
		return ops.DeleteRow(ctx)
	}

	key, err := w.cfg.KeyParser(row.TenantID, row.StorageKey)
	if err != nil {
		return w.scheduleRetry(ctx, row, ops, err)
	}

	rc, size, err := w.cfg.Spool.Open(ctx, row.SpoolName)
	if err != nil {
		return w.scheduleRetry(ctx, row, ops, err)
	}
	defer func() { _ = rc.Close() }()

	stored, err := w.cfg.Store.Put(ctx, row.TenantID, key, rc, recordingstore.PutOptions{
		ContentType: "audio/wav",
		Size:        size,
	})
	if err != nil {
		// Storage unavailable or refused: never delete the spool file.
		return w.scheduleRetry(ctx, row, ops, err)
	}

	if _, err := w.cfg.Store.Stat(ctx, row.TenantID, stored.Ref, key); err != nil {
		return w.scheduleRetry(ctx, row, ops, err)
	}

	if err := ops.MarkUploaded(ctx, stored.Ref); err != nil {
		return err
	}
	w.clearAlert(row.TenantID, stored.Ref)

	row.StoreRef = stored.Ref
	row.State = StateUploaded
	return w.handleUploaded(ctx, row, ops)
}

func (w *Worker) handleUploaded(ctx context.Context, row Row, ops RowOps) error {
	completer, ok := w.cfg.Completers[row.Purpose]
	if !ok || completer == nil {
		return w.scheduleRetry(ctx, row, ops, fmt.Errorf("handoff: no completer for purpose %q", row.Purpose))
	}

	key, err := w.cfg.KeyParser(row.TenantID, row.StorageKey)
	if err != nil {
		return w.scheduleRetry(ctx, row, ops, err)
	}

	meta := recordingstore.HandoffMeta{
		ID:         row.ID,
		TenantID:   row.TenantID,
		Purpose:    row.Purpose,
		Key:        key,
		StoreRef:   row.StoreRef,
		DurationMS: row.DurationMS,
		Meta:       row.Meta,
	}
	if err := completer.Complete(ctx, meta); err != nil {
		if errors.Is(err, ErrDiscard) {
			// Permanent refusal (e.g. mailbox full): clean up object, spool, and row.
			if derr := w.cfg.Store.Delete(ctx, row.TenantID, row.StoreRef, key); derr != nil {
				return w.scheduleRetry(ctx, row, ops, derr)
			}
			if derr := w.cfg.Spool.Delete(ctx, row.SpoolName); derr != nil {
				return w.scheduleRetry(ctx, row, ops, derr)
			}
			return ops.DeleteRow(ctx)
		}
		return w.scheduleRetry(ctx, row, ops, err)
	}

	if err := ops.MarkCommitted(ctx); err != nil {
		return err
	}
	row.State = StateCommitted
	return w.handleCommitted(ctx, row, ops)
}

func (w *Worker) handleCommitted(ctx context.Context, row Row, ops RowOps) error {
	if err := w.cfg.Spool.Delete(ctx, row.SpoolName); err != nil {
		return w.scheduleRetry(ctx, row, ops, err)
	}
	return ops.DeleteRow(ctx)
}

func (w *Worker) scheduleRetry(ctx context.Context, row Row, ops RowOps, cause error) error {
	now := w.cfg.Now()
	firstFailed := row.FirstFailedAt
	if firstFailed.IsZero() {
		firstFailed = now
	}
	nextAttempt := now.Add(Backoff(row.Attempts + 1))

	if err := ops.MarkRetry(ctx, nextAttempt, firstFailed, retryReason(cause)); err != nil {
		return err
	}
	if now.Sub(firstFailed) >= w.cfg.AlertAfter && row.AlertedAt.IsZero() {
		w.maybeAlert(ctx, row.TenantID, row.StoreRef, now, ops)
	}
	return nil
}

func (w *Worker) maybeAlert(ctx context.Context, tenant shareddomain.TenantID, ref recordingstore.StoreRef, now time.Time, ops RowOps) {
	if w.cfg.OnAlert == nil {
		return
	}
	k := alertKey{tenant: tenant, ref: ref}
	w.alertMu.Lock()
	already := w.alerted[k]
	if !already {
		w.alerted[k] = true
	}
	w.alertMu.Unlock()
	if already {
		return
	}
	w.cfg.OnAlert(ctx, tenant, ref)
	_ = ops.MarkAlerted(ctx, now)
}

func (w *Worker) clearAlert(tenant shareddomain.TenantID, ref recordingstore.StoreRef) {
	w.alertMu.Lock()
	delete(w.alerted, alertKey{tenant: tenant, ref: ref})
	w.alertMu.Unlock()
}

func retryReason(err error) string {
	switch {
	case errors.Is(err, recordingstore.ErrUnavailable):
		return "storage_unavailable"
	case errors.Is(err, recordingstore.ErrRefused):
		return "storage_refused"
	case errors.Is(err, recordingstore.ErrCorrupt):
		return "storage_corrupt"
	case errors.Is(err, recordingstore.ErrNotFound):
		return "not_found"
	default:
		return "handoff_error"
	}
}

func defaultParseKey(tenant shareddomain.TenantID, raw string) (recordingstore.Key, error) {
	return recordingstore.ParseKey(tenant, raw)
}

// FreeSpaceGuard refuses new recordings when the spool volume has less
// than minFreeBytes available (design D12, LLD-09 §4.10).
type FreeSpaceGuard struct {
	minFreeBytes uint64
	freeBytes    func(dir string) (uint64, error)
	dir          string
}

// NewFreeSpaceGuard checks dir using syscall.Statfs.
func NewFreeSpaceGuard(dir string, minFreeBytes uint64) *FreeSpaceGuard {
	return &FreeSpaceGuard{
		dir:          dir,
		minFreeBytes: minFreeBytes,
		freeBytes:    statfsFreeBytes,
	}
}

// Check returns ErrSpoolLowSpace when available bytes are below minFreeBytes.
func (g *FreeSpaceGuard) Check() error {
	if g.minFreeBytes == 0 {
		return nil
	}
	free, err := g.freeBytes(g.dir)
	if err != nil {
		return fmt.Errorf("handoff: check spool free space: %w", err)
	}
	if free < g.minFreeBytes {
		return ErrSpoolLowSpace
	}
	return nil
}

func statfsFreeBytes(dir string) (uint64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	if st.Bsize <= 0 {
		return 0, fmt.Errorf("invalid filesystem block size %d", st.Bsize)
	}
	return st.Bavail * uint64(st.Bsize), nil
}
