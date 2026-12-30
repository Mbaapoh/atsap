package handoff

import (
	"context"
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
