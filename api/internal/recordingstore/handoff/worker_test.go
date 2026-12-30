package handoff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
)

type fakeSpool struct {
	mu      sync.Mutex
	files   map[string][]byte
	deleted []string
	delErr  error
}

func newFakeSpool() *fakeSpool {
	return &fakeSpool{files: make(map[string][]byte)}
}

func (s *fakeSpool) Open(_ context.Context, name string) (io.ReadCloser, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.files[name]
	if !ok {
		return nil, 0, recordingstore.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), int64(len(b)), nil
}

func (s *fakeSpool) Delete(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.delErr != nil {
		return s.delErr
	}
	s.deleted = append(s.deleted, name)
	delete(s.files, name)
	return nil
}

func (s *fakeSpool) List(_ context.Context, _ string, _ time.Time) ([]SpoolEntry, error) {
	return nil, nil
}

type fakeStore struct {
	mu      sync.Mutex
	objects map[string][]byte
	putErr  error
	puts    int
	deletes int
}

func newFakeStore() *fakeStore {
	return &fakeStore{objects: make(map[string][]byte)}
}

func (s *fakeStore) Put(_ context.Context, _ shareddomain.TenantID, key recordingstore.Key, r io.Reader, _ recordingstore.PutOptions) (recordingstore.Stored, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.putErr != nil {
		return recordingstore.Stored{}, s.putErr
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return recordingstore.Stored{}, err
	}
	s.objects[key.String()] = b
	s.puts++
	return recordingstore.Stored{Ref: recordingstore.PlatformLocal, Size: int64(len(b))}, nil
}

func (s *fakeStore) Get(_ context.Context, _ shareddomain.TenantID, _ recordingstore.StoreRef, key recordingstore.Key, _ *recordingstore.ByteRange) (io.ReadCloser, recordingstore.Info, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.objects[key.String()]
	if !ok {
		return nil, recordingstore.Info{}, recordingstore.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), recordingstore.Info{Size: int64(len(b))}, nil
}

func (s *fakeStore) SignedURL(context.Context, shareddomain.TenantID, recordingstore.StoreRef, recordingstore.Key, time.Duration) (string, time.Time, error) {
	return "", time.Time{}, recordingstore.ErrUnavailable
}

func (s *fakeStore) Delete(_ context.Context, _ shareddomain.TenantID, _ recordingstore.StoreRef, key recordingstore.Key) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deletes++
	delete(s.objects, key.String())
	return nil
}

func (s *fakeStore) Stat(_ context.Context, _ shareddomain.TenantID, _ recordingstore.StoreRef, key recordingstore.Key) (recordingstore.Info, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.objects[key.String()]
	if !ok {
		return recordingstore.Info{}, recordingstore.ErrNotFound
	}
	return recordingstore.Info{Size: int64(len(b))}, nil
}

type fakeJournal struct {
	mu   sync.Mutex
	rows map[uuid.UUID]*Row
	now  func() time.Time
}

func newFakeJournal(now func() time.Time) *fakeJournal {
	return &fakeJournal{rows: make(map[uuid.UUID]*Row), now: now}
}

func (j *fakeJournal) Due(_ context.Context, limit int) ([]DueRef, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []DueRef
	now := j.now()
	for _, r := range j.rows {
		if r.State == StateRecording {
			continue
		}
		if !r.NextAttemptAt.IsZero() && r.NextAttemptAt.After(now) {
			continue
		}
		out = append(out, DueRef{TenantID: r.TenantID, ID: r.ID})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (j *fakeJournal) ProcessRow(ctx context.Context, ref DueRef, fn func(ctx context.Context, row Row, ops RowOps) error) (bool, error) {
	j.mu.Lock()
	r, ok := j.rows[ref.ID]
	if !ok {
		j.mu.Unlock()
		return false, nil
	}
	snapshot := *r
	j.mu.Unlock()

	ops := &fakeRowOps{j: j, id: ref.ID}
	return true, fn(ctx, snapshot, ops)
}

type fakeRowOps struct {
	j  *fakeJournal
	id uuid.UUID
}

func (o *fakeRowOps) MarkUploaded(_ context.Context, ref recordingstore.StoreRef) error {
	o.j.mu.Lock()
	defer o.j.mu.Unlock()
	r := o.j.rows[o.id]
	r.StoreRef = ref
	r.State = StateUploaded
	r.UpdatedAt = o.j.now()
	return nil
}

func (o *fakeRowOps) MarkCommitted(_ context.Context) error {
	o.j.mu.Lock()
	defer o.j.mu.Unlock()
	r := o.j.rows[o.id]
	r.State = StateCommitted
	r.UpdatedAt = o.j.now()
	return nil
}

func (o *fakeRowOps) MarkRetry(_ context.Context, nextAttemptAt, firstFailedAt time.Time, _ string) error {
	o.j.mu.Lock()
	defer o.j.mu.Unlock()
	r := o.j.rows[o.id]
	r.Attempts++
	r.NextAttemptAt = nextAttemptAt
	r.FirstFailedAt = firstFailedAt
	return nil
}

func (o *fakeRowOps) MarkAlerted(_ context.Context, at time.Time) error {
	o.j.mu.Lock()
	defer o.j.mu.Unlock()
	r := o.j.rows[o.id]
	r.AlertedAt = at
	return nil
}

func (o *fakeRowOps) DeleteRow(_ context.Context) error {
	o.j.mu.Lock()
	defer o.j.mu.Unlock()
	delete(o.j.rows, o.id)
	return nil
}

type fakeCompleter struct {
	calls int
	err   error
	seen  []recordingstore.HandoffMeta
}

func (c *fakeCompleter) Complete(_ context.Context, h recordingstore.HandoffMeta) error {
	c.calls++
	c.seen = append(c.seen, h)
	return c.err
}

func newTestRow(tenant shareddomain.TenantID, state string, durationMS int) *Row {
	mbID := uuid.New()
	msgID := uuid.New()
	key := recordingstore.VoicemailMessageKey(tenant, mbID, msgID)
	return &Row{
		TenantID:   tenant,
		ID:         uuid.New(),
		Purpose:    "voicemail",
		SpoolName:  "vm-" + uuid.NewString(),
		StorageKey: key.String(),
		StoreRef:   recordingstore.PlatformLocal,
		State:      state,
		DurationMS: durationMS,
	}
}

func TestWorker_ResumeFromEveryState(t *testing.T) {
	ctx := context.Background()
	tenant := shareddomain.NewTenantID()

	// Full happy path from finished -> uploaded -> committed -> deleted.
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	spool := newFakeSpool()
	store := newFakeStore()
	journal := newFakeJournal(func() time.Time { return now })
	completer := &fakeCompleter{}
	row := newTestRow(tenant, StateFinished, 5000)
	spool.files[row.SpoolName] = []byte("wav-payload")
	journal.rows[row.ID] = row

	w := NewWorker(Config{
		Store:        store,
		Spool:        spool,
		Journal:      journal,
		Completers:   map[string]recordingstore.Completer{"voicemail": completer},
		MinDurations: map[string]int{"voicemail": 2000},
		Now:          func() time.Time { return now },
	})
	n, err := w.ProcessDue(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, 1, store.puts)
	assert.Equal(t, 1, completer.calls)
	assert.Empty(t, spool.files)
	assert.Empty(t, journal.rows)

	// Crash after uploaded: Complete runs and spool is deleted without re-upload.
	row2 := newTestRow(tenant, StateUploaded, 4000)
	spool.files[row2.SpoolName] = []byte("wav-2")
	store.objects[row2.StorageKey] = []byte("wav-2")
	journal.rows[row2.ID] = row2
	n, err = w.ProcessDue(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, 1, store.puts)
	assert.Equal(t, 2, completer.calls)
	assert.Empty(t, spool.files)
	assert.Empty(t, journal.rows)

	// Crash after committed: only spool delete and row delete run.
	row3 := newTestRow(tenant, StateCommitted, 4000)
	spool.files[row3.SpoolName] = []byte("wav-3")
	journal.rows[row3.ID] = row3
	n, err = w.ProcessDue(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, 1, store.puts)
	assert.Equal(t, 2, completer.calls)
	assert.Empty(t, spool.files)
	assert.Empty(t, journal.rows)
}

func TestWorker_ShortRecordingDiscarded(t *testing.T) {
	ctx := context.Background()
	tenant := shareddomain.NewTenantID()
	spool := newFakeSpool()
	store := newFakeStore()
	journal := newFakeJournal(time.Now)
	completer := &fakeCompleter{}
	row := newTestRow(tenant, StateFinished, 1500)
	spool.files[row.SpoolName] = []byte("short")
	journal.rows[row.ID] = row

	w := NewWorker(Config{
		Store:        store,
		Spool:        spool,
		Journal:      journal,
		Completers:   map[string]recordingstore.Completer{"voicemail": completer},
		MinDurations: map[string]int{"voicemail": 2000},
	})
	n, err := w.ProcessDue(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, 0, store.puts)
	assert.Equal(t, 0, completer.calls)
	assert.Empty(t, spool.files)
	assert.Empty(t, journal.rows)
}

func TestWorker_StorageDownKeepsSpoolBackoffAndAlert(t *testing.T) {
	ctx := context.Background()
	tenant := shareddomain.NewTenantID()
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	spool := newFakeSpool()
	store := newFakeStore()
	store.putErr = recordingstore.ErrUnavailable
	journal := newFakeJournal(func() time.Time { return now })
	completer := &fakeCompleter{}
	row := newTestRow(tenant, StateFinished, 5000)
	spool.files[row.SpoolName] = []byte("keep-me")
	journal.rows[row.ID] = row

	alerts := 0
	w := NewWorker(Config{
		Store:        store,
		Spool:        spool,
		Journal:      journal,
		Completers:   map[string]recordingstore.Completer{"voicemail": completer},
		MinDurations: map[string]int{"voicemail": 2000},
		Now:          func() time.Time { return now },
		OnAlert: func(_ context.Context, _ shareddomain.TenantID, _ recordingstore.StoreRef) {
			alerts++
		},
	})

	// Check exact D12 backoff schedule.
	expected := []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, 30 * time.Minute}
	for i, want := range expected {
		assert.Equal(t, want, Backoff(i+1))
		_, err := w.ProcessDue(ctx)
		require.NoError(t, err)
		assert.Contains(t, spool.files, row.SpoolName, "spool file must never be deleted while storage is down")
		assert.Equal(t, now.Add(want), journal.rows[row.ID].NextAttemptAt)
		now = now.Add(want)
	}
	assert.Equal(t, 1, alerts, "alert fires once after 15 minutes of continuous failure")
}

func TestWorker_DiscardByCompleterDeletesObjectAndSpool(t *testing.T) {
	ctx := context.Background()
	tenant := shareddomain.NewTenantID()
	spool := newFakeSpool()
	store := newFakeStore()
	journal := newFakeJournal(time.Now)
	completer := &fakeCompleter{err: fmt.Errorf("mailbox full: %w", ErrDiscard)}
	row := newTestRow(tenant, StateFinished, 5000)
	spool.files[row.SpoolName] = []byte("payload")
	journal.rows[row.ID] = row

	w := NewWorker(Config{
		Store:      store,
		Spool:      spool,
		Journal:    journal,
		Completers: map[string]recordingstore.Completer{"voicemail": completer},
	})
	_, err := w.ProcessDue(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, store.deletes)
	assert.Empty(t, store.objects)
	assert.Empty(t, spool.files)
	assert.Empty(t, journal.rows)
}

func TestWorker_FreeSpaceGuard(t *testing.T) {
	g := &FreeSpaceGuard{
		minFreeBytes: 100,
		freeBytes:    func(string) (uint64, error) { return 50, nil },
	}
	assert.ErrorIs(t, g.Check(), ErrSpoolLowSpace)

	g.freeBytes = func(string) (uint64, error) { return 100, nil }
	assert.NoError(t, g.Check())

	g.freeBytes = func(string) (uint64, error) { return 0, errors.New("stat failed") }
	assert.Error(t, g.Check())

	// Also ensure zero threshold disables the check.
	assert.NoError(t, NewFreeSpaceGuard("/nonexistent", 0).Check())
}

func TestWorker_WakeAndRunCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	journal := newFakeJournal(time.Now)
	w := NewWorker(Config{
		Journal:      journal,
		PollInterval: time.Hour,
	})
	w.Wake()
	w.Wake() // non-blocking even when buffered
	done := make(chan struct{})
	go func() {
		w.Run(ctx)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not exit on context cancel")
	}
}

func TestWorker_StateEdgesMissingCompleterAndAlertClear(t *testing.T) {
	ctx := context.Background()
	tenant := shareddomain.NewTenantID()
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	spool := newFakeSpool()
	store := newFakeStore()
	journal := newFakeJournal(func() time.Time { return now })

	alerts := 0
	w := NewWorker(Config{
		Store:        store,
		Spool:        spool,
		Journal:      journal,
		Completers:   map[string]recordingstore.Completer{},
		MinDurations: map[string]int{"voicemail": 2000},
		Now:          func() time.Time { return now },
		OnAlert: func(_ context.Context, _ shareddomain.TenantID, _ recordingstore.StoreRef) {
			alerts++
		},
	})

	// StateRecording is a no-op via advanceRow.
	recRow := newTestRow(tenant, StateRecording, 0)
	journal.rows[recRow.ID] = recRow
	claimed, err := journal.ProcessRow(ctx, DueRef{TenantID: tenant, ID: recRow.ID}, w.advanceRow)
	require.NoError(t, err)
	assert.True(t, claimed)
	assert.Equal(t, StateRecording, journal.rows[recRow.ID].State)
	delete(journal.rows, recRow.ID)

	// Unknown state returns an error.
	badRow := newTestRow(tenant, "bogus", 0)
	journal.rows[badRow.ID] = badRow
	_, err = journal.ProcessRow(ctx, DueRef{TenantID: tenant, ID: badRow.ID}, w.advanceRow)
	require.Error(t, err)
	delete(journal.rows, badRow.ID)

	// Missing completer schedules retry rather than failing silently.
	upRow := newTestRow(tenant, StateUploaded, 4000)
	journal.rows[upRow.ID] = upRow
	_, err = w.ProcessDue(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, journal.rows[upRow.ID].Attempts)
	delete(journal.rows, upRow.ID)

	// Short recording whose spool delete fails schedules retry.
	shortRow := newTestRow(tenant, StateFinished, 500)
	spool.delErr = recordingstore.ErrUnavailable
	journal.rows[shortRow.ID] = shortRow
	_, err = w.ProcessDue(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, journal.rows[shortRow.ID].Attempts)
	delete(journal.rows, shortRow.ID)
	spool.delErr = nil

	// Alert fires once past AlertAfter, then clears on successful upload.
	failRow := newTestRow(tenant, StateFinished, 5000)
	spool.files[failRow.SpoolName] = []byte("audio")
	journal.rows[failRow.ID] = failRow
	store.putErr = recordingstore.ErrUnavailable
	failRow.FirstFailedAt = now.Add(-20 * time.Minute)
	_, err = w.ProcessDue(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, alerts)
	// Second alert while still set is suppressed.
	journal.rows[failRow.ID].NextAttemptAt = now
	journal.rows[failRow.ID].AlertedAt = time.Time{}
	_, err = w.ProcessDue(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, alerts)

	// Once storage recovers and completer is registered, alert clears and row finishes.
	store.putErr = nil
	w.cfg.Completers["voicemail"] = &fakeCompleter{}
	journal.rows[failRow.ID].NextAttemptAt = now
	_, err = w.ProcessDue(ctx)
	require.NoError(t, err)
	assert.Empty(t, journal.rows)
	w.alertMu.Lock()
	assert.Empty(t, w.alerted)
	w.alertMu.Unlock()

	// Invalid key on finished and uploaded rows schedules retry instead of crashing.
	badKeyRow := newTestRow(tenant, StateFinished, 5000)
	badKeyRow.StorageKey = "not/a/valid/key"
	journal.rows[badKeyRow.ID] = badKeyRow
	_, err = w.ProcessDue(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, journal.rows[badKeyRow.ID].Attempts)
	badKeyRow.State = StateUploaded
	badKeyRow.NextAttemptAt = now
	journal.rows[badKeyRow.ID] = badKeyRow
	_, err = w.ProcessDue(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, journal.rows[badKeyRow.ID].Attempts)
	delete(journal.rows, badKeyRow.ID)

	// Committed row whose spool delete fails schedules retry.
	comRow := newTestRow(tenant, StateCommitted, 4000)
	spool.delErr = recordingstore.ErrUnavailable
	journal.rows[comRow.ID] = comRow
	_, err = w.ProcessDue(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, journal.rows[comRow.ID].Attempts)
	spool.delErr = nil
}

func TestRetryReason(t *testing.T) {
	assert.Equal(t, "storage_unavailable", retryReason(recordingstore.ErrUnavailable))
	assert.Equal(t, "storage_refused", retryReason(recordingstore.ErrRefused))
	assert.Equal(t, "storage_corrupt", retryReason(recordingstore.ErrCorrupt))
	assert.Equal(t, "not_found", retryReason(recordingstore.ErrNotFound))
	assert.Equal(t, "handoff_error", retryReason(errors.New("boom")))
}
