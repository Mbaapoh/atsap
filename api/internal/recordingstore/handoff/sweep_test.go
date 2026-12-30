package handoff

import (
	"context"
	"io"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
)

type sweepFakeSpool struct {
	entries []SpoolEntry
	deleted []string
}

func (s *sweepFakeSpool) Open(context.Context, string) (io.ReadCloser, int64, error) {
	return nil, 0, recordingstore.ErrNotFound
}

func (s *sweepFakeSpool) Delete(_ context.Context, name string) error {
	s.deleted = append(s.deleted, name)
	return nil
}

func (s *sweepFakeSpool) List(_ context.Context, _ string, _ time.Time) ([]SpoolEntry, error) {
	return s.entries, nil
}

type sweepFakeBackend struct {
	blobs   []recordingstore.BlobInfo
	deleted []string
}

func (b *sweepFakeBackend) Put(context.Context, string, io.Reader, int64) error { return nil }
func (b *sweepFakeBackend) Get(context.Context, string, *recordingstore.ByteRange) (io.ReadCloser, int64, error) {
	return nil, 0, recordingstore.ErrNotFound
}
func (b *sweepFakeBackend) Stat(context.Context, string) (recordingstore.BlobInfo, error) {
	return recordingstore.BlobInfo{}, recordingstore.ErrNotFound
}
func (b *sweepFakeBackend) Delete(_ context.Context, path string) error {
	b.deleted = append(b.deleted, path)
	return nil
}
func (b *sweepFakeBackend) List(_ context.Context, prefix, after string, limit int) ([]recordingstore.BlobInfo, error) {
	var out []recordingstore.BlobInfo
	for _, bl := range b.blobs {
		if prefix != "" && !strings.HasPrefix(bl.Path, prefix) {
			continue
		}
		if after != "" && bl.Path <= after {
			continue
		}
		out = append(out, bl)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func TestSweeper_SpoolAndStoreOrphans(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	tenantA := shareddomain.NewTenantID()
	tenantB := shareddomain.NewTenantID()

	spool := &sweepFakeSpool{
		entries: []SpoolEntry{
			{Name: "vm-orphan", ModifiedAt: now.Add(-2 * time.Hour)},
			{Name: "vm-known", ModifiedAt: now.Add(-2 * time.Hour)},
			{Name: "vm-young", ModifiedAt: now.Add(-10 * time.Minute)},
			{Name: "other-prefix", ModifiedAt: now.Add(-2 * time.Hour)},
		},
	}

	orphanA := recordingstore.VoicemailMessageKey(tenantA, uuid.New(), uuid.New()).String()
	ownedA := recordingstore.VoicemailMessageKey(tenantA, uuid.New(), uuid.New()).String()
	youngA := recordingstore.VoicemailMessageKey(tenantA, uuid.New(), uuid.New()).String()
	outsidePrefix := "external/" + uuid.NewString() + "/keep"
	orphanB := recordingstore.VoicemailMessageKey(tenantB, uuid.New(), uuid.New()).String()

	blobs := []recordingstore.BlobInfo{
		{Path: orphanA, ModifiedAt: now.Add(-30 * time.Hour)},
		{Path: ownedA, ModifiedAt: now.Add(-30 * time.Hour)},
		{Path: youngA, ModifiedAt: now.Add(-2 * time.Hour)},
		{Path: outsidePrefix, ModifiedAt: now.Add(-72 * time.Hour)},
		{Path: orphanB, ModifiedAt: now.Add(-30 * time.Hour)},
	}
	sort.Slice(blobs, func(i, j int) bool { return blobs[i].Path < blobs[j].Path })
	backend := &sweepFakeBackend{blobs: blobs}

	seenByTenant := make(map[shareddomain.TenantID][]string)
	sw := NewSweeper(SweeperConfig{
		Spool: spool,
		SpoolKnown: func(_ context.Context, _ []string) (map[string]bool, error) {
			return map[string]bool{"vm-known": true}, nil
		},
		Backend:        backend,
		PlatformPrefix: tenantA.String() + "/",
		Now:            func() time.Time { return now },
		OwnerCheck: func(_ context.Context, tenant shareddomain.TenantID, _ string, keys []string) (map[string]bool, error) {
			seenByTenant[tenant] = append(seenByTenant[tenant], keys...)
			return map[string]bool{ownedA: true}, nil
		},
	})

	spoolStats, err := sw.SweepSpool(ctx)
	require.NoError(t, err)
	assert.Equal(t, SweepStats{Scanned: 2, Deleted: 1}, spoolStats)
	assert.Equal(t, []string{"vm-orphan"}, spool.deleted)

	storeStats, err := sw.SweepStore(ctx)
	require.NoError(t, err)
	assert.Equal(t, SweepStats{Scanned: 2, Deleted: 1}, storeStats)
	assert.Equal(t, []string{orphanA}, backend.deleted)
	assert.NotContains(t, seenByTenant, tenantB, "keys outside PlatformPrefix must never be scanned or deleted")
	assert.ElementsMatch(t, []string{orphanA, ownedA}, seenByTenant[tenantA])
}

func TestSweeper_TenantIsolationAndCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	tenantA := shareddomain.NewTenantID()
	tenantB := shareddomain.NewTenantID()
	keyA := recordingstore.VoicemailMessageKey(tenantA, uuid.New(), uuid.New()).String()
	keyB := recordingstore.VoicemailMessageKey(tenantB, uuid.New(), uuid.New()).String()
	blobs := []recordingstore.BlobInfo{
		{Path: keyA, ModifiedAt: now.Add(-48 * time.Hour)},
		{Path: keyB, ModifiedAt: now.Add(-48 * time.Hour)},
		{Path: "bad/key", ModifiedAt: now.Add(-48 * time.Hour)},
	}
	sort.Slice(blobs, func(i, j int) bool { return blobs[i].Path < blobs[j].Path })
	backend := &sweepFakeBackend{blobs: blobs}

	seen := make(map[shareddomain.TenantID][]string)
	sw := NewSweeper(SweeperConfig{
		Backend:  backend,
		PageSize: 1,
		Interval: time.Hour,
		Now:      func() time.Time { return now },
		OwnerCheck: func(_ context.Context, tenant shareddomain.TenantID, _ string, keys []string) (map[string]bool, error) {
			seen[tenant] = append(seen[tenant], keys...)
			return map[string]bool{}, nil
		},
	})

	stats, err := sw.SweepStore(ctx)
	require.NoError(t, err)
	assert.Equal(t, SweepStats{Scanned: 2, Deleted: 2}, stats)
	assert.Equal(t, []string{keyA}, seen[tenantA], "tenant A owner check must only see tenant A keys")
	assert.Equal(t, []string{keyB}, seen[tenantB], "tenant B owner check must only see tenant B keys")

	done := make(chan struct{})
	go func() {
		sw.Run(ctx)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not exit on cancel")
	}
}

func TestSweeper_NilEmptyAndErrors(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)
	tenant := shareddomain.NewTenantID()
	key := recordingstore.VoicemailMessageKey(tenant, uuid.New(), uuid.New()).String()

	// Nil spool/backend return zero stats cleanly.
	empty := NewSweeper(SweeperConfig{})
	stats, err := empty.SweepSpool(ctx)
	require.NoError(t, err)
	assert.Equal(t, SweepStats{}, stats)
	stats, err = empty.SweepStore(ctx)
	require.NoError(t, err)
	assert.Equal(t, SweepStats{}, stats)

	// Empty spool candidate list skips SpoolKnown.
	knownCalled := false
	sw := NewSweeper(SweeperConfig{
		Spool: &sweepFakeSpool{entries: []SpoolEntry{{Name: "vm-young", ModifiedAt: now}}},
		SpoolKnown: func(context.Context, []string) (map[string]bool, error) {
			knownCalled = true
			return nil, nil
		},
		Now: func() time.Time { return now },
	})
	stats, err = sw.SweepSpool(ctx)
	require.NoError(t, err)
	assert.Equal(t, SweepStats{}, stats)
	assert.False(t, knownCalled)

	// Spool list, SpoolKnown, and spool delete errors propagate.
	boom := recordingstore.ErrUnavailable
	errSpool := &errFakeSpool{listErr: boom}
	sw = NewSweeper(SweeperConfig{
		Spool: errSpool,
		SpoolKnown: func(context.Context, []string) (map[string]bool, error) {
			return nil, nil
		},
		Now: func() time.Time { return now },
	})
	_, err = sw.SweepSpool(ctx)
	require.ErrorIs(t, err, boom)

	errSpool = &errFakeSpool{entries: []SpoolEntry{{Name: "vm-old", ModifiedAt: now.Add(-2 * time.Hour)}}}
	sw = NewSweeper(SweeperConfig{
		Spool: errSpool,
		SpoolKnown: func(context.Context, []string) (map[string]bool, error) {
			return nil, boom
		},
		Now: func() time.Time { return now },
	})
	_, err = sw.SweepSpool(ctx)
	require.ErrorIs(t, err, boom)

	errSpool.delErr = boom
	sw = NewSweeper(SweeperConfig{
		Spool: errSpool,
		SpoolKnown: func(context.Context, []string) (map[string]bool, error) {
			return map[string]bool{}, nil
		},
		Now: func() time.Time { return now },
	})
	_, err = sw.SweepSpool(ctx)
	require.ErrorIs(t, err, boom)

	// Backend list, OwnerCheck, and backend delete errors propagate.
	sw = NewSweeper(SweeperConfig{
		Backend: &errFakeBackend{listErr: boom},
		OwnerCheck: func(context.Context, shareddomain.TenantID, string, []string) (map[string]bool, error) {
			return nil, nil
		},
		Now: func() time.Time { return now },
	})
	_, err = sw.SweepStore(ctx)
	require.ErrorIs(t, err, boom)

	blobs := []recordingstore.BlobInfo{{Path: key, ModifiedAt: now.Add(-48 * time.Hour)}}
	sw = NewSweeper(SweeperConfig{
		Backend: &errFakeBackend{blobs: blobs},
		OwnerCheck: func(context.Context, shareddomain.TenantID, string, []string) (map[string]bool, error) {
			return nil, boom
		},
		Now: func() time.Time { return now },
	})
	_, err = sw.SweepStore(ctx)
	require.ErrorIs(t, err, boom)

	sw = NewSweeper(SweeperConfig{
		Backend: &errFakeBackend{blobs: blobs, delErr: boom},
		OwnerCheck: func(context.Context, shareddomain.TenantID, string, []string) (map[string]bool, error) {
			return map[string]bool{}, nil
		},
		Now: func() time.Time { return now },
	})
	_, err = sw.SweepStore(ctx)
	require.ErrorIs(t, err, boom)
}

type errFakeSpool struct {
	entries []SpoolEntry
	listErr error
	delErr  error
}

func (s *errFakeSpool) Open(context.Context, string) (io.ReadCloser, int64, error) {
	return nil, 0, recordingstore.ErrNotFound
}

func (s *errFakeSpool) Delete(context.Context, string) error { return s.delErr }

func (s *errFakeSpool) List(context.Context, string, time.Time) ([]SpoolEntry, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.entries, nil
}

type errFakeBackend struct {
	blobs   []recordingstore.BlobInfo
	listErr error
	delErr  error
}

func (b *errFakeBackend) Put(context.Context, string, io.Reader, int64) error { return nil }
func (b *errFakeBackend) Get(context.Context, string, *recordingstore.ByteRange) (io.ReadCloser, int64, error) {
	return nil, 0, recordingstore.ErrNotFound
}
func (b *errFakeBackend) Stat(context.Context, string) (recordingstore.BlobInfo, error) {
	return recordingstore.BlobInfo{}, recordingstore.ErrNotFound
}
func (b *errFakeBackend) Delete(context.Context, string) error { return b.delErr }
func (b *errFakeBackend) List(context.Context, string, string, int) ([]recordingstore.BlobInfo, error) {
	if b.listErr != nil {
		return nil, b.listErr
	}
	return b.blobs, nil
}
