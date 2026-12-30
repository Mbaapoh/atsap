//go:build integration

package handoff_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/handoff"
	"atsap-api/internal/recordingstore/local"
	rspg "atsap-api/internal/recordingstore/postgres"
	shareddomain "atsap-api/internal/shared/domain"

	"os"
	"path/filepath"
)

func TestSweeper_IntegrationFakeClockAndRLS(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	require.NotEmpty(t, dbURL, "DATABASE_URL must be set for integration tests")
	migDir, err := filepath.Abs(filepath.Join("..", "..", "..", "migrations"))
	require.NoError(t, err)
	require.NoError(t, corepostgres.MigrateUp(dbURL, migDir))

	ctx := context.Background()
	pool, err := corepostgres.Open(ctx, dbURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	tenantA := shareddomain.NewTenantID()
	tenantB := shareddomain.NewTenantID()
	for _, tid := range []shareddomain.TenantID{tenantA, tenantB} {
		_, err := pool.Unwrap().Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`, tid.String(), "sw-"+tid.String())
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		_, _ = pool.Unwrap().Exec(context.Background(), `DELETE FROM tenants WHERE id = ANY($1)`, []string{tenantA.String(), tenantB.String()})
	})

	dir := t.TempDir()
	backend, err := local.New(dir)
	require.NoError(t, err)
	hs := rspg.NewHandoffStore()

	mbA := uuid.New()
	ownedKeyA := recordingstore.VoicemailMessageKey(tenantA, mbA, uuid.New())
	orphanKeyA := recordingstore.VoicemailMessageKey(tenantA, mbA, uuid.New())
	knownSpool := "vm-" + uuid.NewString()
	orphanSpool := "vm-" + uuid.NewString()

	require.NoError(t, pool.WithTenant(ctx, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return hs.Create(ctx, tx, rspg.Handoff{
			TenantID:   tenantA,
			ID:         uuid.New(),
			Purpose:    "voicemail",
			SpoolName:  knownSpool,
			StorageKey: ownedKeyA.String(),
			StoreRef:   recordingstore.PlatformLocal,
			State:      handoff.StateUploaded,
			DurationMS: 3000,
		})
	}))

	// Write both objects and backdate them past 24 h.
	for _, k := range []recordingstore.Key{ownedKeyA, orphanKeyA} {
		require.NoError(t, backend.Put(ctx, k.String(), bytes.NewReader([]byte("ct")), 2))
		old := time.Now().Add(-30 * time.Hour)
		require.NoError(t, os.Chtimes(filepath.Join(dir, filepath.FromSlash(k.String())), old, old))
	}

	// Ownership query under tenant B must never see tenant A's owned key.
	var bOwned map[string]bool
	require.NoError(t, pool.WithTenant(ctx, tenantB, func(ctx context.Context, tx pgx.Tx) error {
		var gerr error
		bOwned, gerr = hs.OwnedKeys(ctx, tx, tenantB, []string{ownedKeyA.String()})
		return gerr
	}))
	assert.Empty(t, bOwned)

	spool := &memSpool{files: map[string][]byte{
		knownSpool:  []byte("keep"),
		orphanSpool: []byte("drop"),
	}}
	// Use a fake clock 2 hours ahead so both spool entries look old.
	now := time.Now().Add(2 * time.Hour)
	listSpool := &listableSpool{memSpool: spool, entries: []handoff.SpoolEntry{
		{Name: knownSpool, ModifiedAt: now.Add(-2 * time.Hour)},
		{Name: orphanSpool, ModifiedAt: now.Add(-2 * time.Hour)},
	}}

	sw := handoff.NewSweeper(handoff.SweeperConfig{
		Spool: listSpool,
		SpoolKnown: func(ctx context.Context, names []string) (map[string]bool, error) {
			return rspg.KnownSpools(ctx, pool, names)
		},
		Backend: backend,
		Now:     func() time.Time { return now },
		OwnerCheck: func(ctx context.Context, tenant shareddomain.TenantID, _ string, keys []string) (map[string]bool, error) {
			var owned map[string]bool
			err := pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
				var gerr error
				owned, gerr = hs.OwnedKeys(ctx, tx, tenant, keys)
				return gerr
			})
			return owned, err
		},
	})

	spoolStats, err := sw.SweepSpool(ctx)
	require.NoError(t, err)
	assert.Equal(t, handoff.SweepStats{Scanned: 2, Deleted: 1}, spoolStats)
	assert.Contains(t, spool.files, knownSpool)
	assert.NotContains(t, spool.files, orphanSpool)

	storeStats, err := sw.SweepStore(ctx)
	require.NoError(t, err)
	assert.Equal(t, handoff.SweepStats{Scanned: 2, Deleted: 1}, storeStats)
	_, err = backend.Stat(ctx, ownedKeyA.String())
	assert.NoError(t, err)
	_, err = backend.Stat(ctx, orphanKeyA.String())
	assert.ErrorIs(t, err, recordingstore.ErrNotFound)
}

type listableSpool struct {
	*memSpool
	entries []handoff.SpoolEntry
}

func (l *listableSpool) List(context.Context, string, time.Time) ([]handoff.SpoolEntry, error) {
	return l.entries, nil
}
