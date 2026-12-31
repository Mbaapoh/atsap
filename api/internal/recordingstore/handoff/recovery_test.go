package handoff

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
)

type memRecoveryStore struct {
	rows map[uuid.UUID]*Row
}

func (s *memRecoveryStore) StaleRecordings(_ context.Context, purpose string, createdBefore time.Time) ([]DueRef, error) {
	var out []DueRef
	for _, r := range s.rows {
		if r.State != StateRecording || r.Purpose != purpose {
			continue
		}
		if !createdBefore.IsZero() && r.CreatedAt.After(createdBefore) {
			continue
		}
		out = append(out, DueRef{TenantID: r.TenantID, ID: r.ID})
	}
	return out, nil
}

func (s *memRecoveryStore) RecoverRow(ctx context.Context, ref DueRef, fn func(ctx context.Context, row Row, ops RecoveryOps) error) (bool, error) {
	r, ok := s.rows[ref.ID]
	if !ok {
		return false, nil
	}
	return true, fn(ctx, *r, &memRecoveryOps{store: s, id: ref.ID})
}

type memRecoveryOps struct {
	store *memRecoveryStore
	id    uuid.UUID
}

func (o *memRecoveryOps) MarkFinished(_ context.Context, durationMS int) error {
	r := o.store.rows[o.id]
	r.State = StateFinished
	r.DurationMS = durationMS
	return nil
}

func (o *memRecoveryOps) DeleteRow(_ context.Context) error {
	delete(o.store.rows, o.id)
	return nil
}

func TestRecoverer_PromotesLongDiscardsShortAndCleansMissing(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	longID, shortID, missingID, liveID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	store := &memRecoveryStore{rows: map[uuid.UUID]*Row{
		longID:    {TenantID: tenant, ID: longID, Purpose: "voicemail", SpoolName: "vm-long", State: StateRecording, CreatedAt: now.Add(-20 * time.Minute)},
		shortID:   {TenantID: tenant, ID: shortID, Purpose: "voicemail", SpoolName: "vm-short", State: StateRecording, CreatedAt: now.Add(-20 * time.Minute)},
		missingID: {TenantID: tenant, ID: missingID, Purpose: "voicemail", SpoolName: "vm-gone", State: StateRecording, CreatedAt: now.Add(-20 * time.Minute)},
		liveID:    {TenantID: tenant, ID: liveID, Purpose: "voicemail", SpoolName: "vm-live", State: StateRecording, CreatedAt: now.Add(-20 * time.Minute)},
	}}
	spool := newFakeSpool()
	spool.files["vm-long"] = buildTestWAV(8000, 4500, nil)
	spool.files["vm-short"] = buildTestWAV(8000, 1500, nil)
	spool.files["vm-live"] = buildTestWAV(8000, 5000, nil)

	rec := NewRecoverer(RecoveryConfig{
		Store:         store,
		Spool:         spool,
		Purpose:       "voicemail",
		MinDurationMS: 2000,
		IsLive:        func(name string) bool { return name == "vm-live" },
		Now:           func() time.Time { return now },
	})

	summary, err := rec.RecoverStale(context.Background(), 12*time.Minute)
	require.NoError(t, err)
	assert.Equal(t, RecoverySummary{Promoted: 1, Discarded: 1, Missing: 1, Skipped: 1}, summary)

	require.Contains(t, store.rows, longID)
	assert.Equal(t, StateFinished, store.rows[longID].State)
	assert.Equal(t, 4500, store.rows[longID].DurationMS)
	assert.NotContains(t, store.rows, shortID)
	assert.NotContains(t, spool.files, "vm-short")
	assert.NotContains(t, store.rows, missingID)
	assert.Equal(t, StateRecording, store.rows[liveID].State)
}

type failingSpool struct {
	openErr   error
	deleteErr error
	data      []byte
}

func (f *failingSpool) Open(_ context.Context, _ string) (io.ReadCloser, int64, error) {
	if f.openErr != nil {
		return nil, 0, f.openErr
	}
	return io.NopCloser(bytesReader(f.data)), int64(len(f.data)), nil
}

func (f *failingSpool) Delete(_ context.Context, _ string) error { return f.deleteErr }

func (f *failingSpool) List(_ context.Context, _ string, _ time.Time) ([]SpoolEntry, error) {
	return nil, nil
}

func bytesReader(b []byte) io.Reader { return &sliceReader{b: b} }

type sliceReader struct {
	b []byte
	i int
}

func (r *sliceReader) Read(p []byte) (int, error) {
	if r.i >= len(r.b) {
		return 0, io.EOF
	}
	n := copy(p, r.b[r.i:])
	r.i += n
	return n, nil
}

// D11: recovery errors never leak the spool name (only opaque hand-off UUID).
func TestRecoverer_ErrorsNeverExposeSpoolName(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	id := uuid.New()
	secretSpool := "vm-secret-spool-42"
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	makeStore := func() *memRecoveryStore {
		return &memRecoveryStore{rows: map[uuid.UUID]*Row{
			id: {TenantID: tenant, ID: id, Purpose: "voicemail", SpoolName: secretSpool, State: StateRecording, CreatedAt: now.Add(-time.Hour)},
		}}
	}

	recOpen := NewRecoverer(RecoveryConfig{
		Store: makeStore(), Spool: &failingSpool{openErr: errors.New("spool io failure")}, Purpose: "voicemail", MinDurationMS: 2000,
	})
	_, err := recOpen.RecoverStartup(context.Background())
	require.Error(t, err)
	assert.NotContains(t, err.Error(), secretSpool)
	assert.Contains(t, err.Error(), id.String())

	recDel := NewRecoverer(RecoveryConfig{
		Store: makeStore(), Spool: &failingSpool{data: buildTestWAV(8000, 1000, nil), deleteErr: errors.New("delete failed")}, Purpose: "voicemail", MinDurationMS: 2000,
	})
	_, err = recDel.RecoverStartup(context.Background())
	require.Error(t, err)
	assert.NotContains(t, err.Error(), secretSpool)
	assert.Contains(t, err.Error(), id.String())
}
