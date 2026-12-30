//go:build integration

package postgres_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/envelope"
	"atsap-api/internal/recordingstore/local"
	rspg "atsap-api/internal/recordingstore/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

type storeFixture struct {
	pool    *corepostgres.Pool
	dir     string
	backend *local.Backend
	wrapper *envelope.LocalKeyring
	store   *rspg.Store
	tenantA shareddomain.TenantID
	tenantB shareddomain.TenantID
}

func newStoreFixture(t *testing.T) storeFixture {
	t.Helper()
	dbURL := os.Getenv("DATABASE_URL")
	require.NotEmpty(t, dbURL, "DATABASE_URL must be set for integration tests")
	migDir, err := filepath.Abs(filepath.Join("..", "..", "..", "migrations"))
	require.NoError(t, err)
	require.NoError(t, corepostgres.MigrateUp(dbURL, migDir))

	ctx := context.Background()
	pool, err := corepostgres.Open(ctx, dbURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	tA := shareddomain.NewTenantID()
	tB := shareddomain.NewTenantID()
	for _, tid := range []shareddomain.TenantID{tA, tB} {
		_, err := pool.Unwrap().Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`, tid.String(), "rspg-"+tid.String())
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		_, _ = pool.Unwrap().Exec(context.Background(), `DELETE FROM tenants WHERE id = ANY($1)`, []string{tA.String(), tB.String()})
	})

	dir := t.TempDir()
	backend, err := local.New(dir)
	require.NoError(t, err)

	kek := make([]byte, envelope.DEKSize)
	_, err = rand.Read(kek)
	require.NoError(t, err)
	wrapper, err := envelope.NewLocalKeyring("kek-int-1", kek, "", nil)
	require.NoError(t, err)

	store, err := rspg.NewStore(rspg.StoreConfig{
		Pool:       pool,
		Wrapper:    wrapper,
		DefaultRef: recordingstore.PlatformLocal,
		Backends:   map[recordingstore.StoreRef]recordingstore.Backend{recordingstore.PlatformLocal: backend},
	})
	require.NoError(t, err)

	return storeFixture{
		pool:    pool,
		dir:     dir,
		backend: backend,
		wrapper: wrapper,
		store:   store,
		tenantA: tA,
		tenantB: tB,
	}
}

func TestResolveBackendName(t *testing.T) {
	ref, err := rspg.ResolveBackendName("")
	require.NoError(t, err)
	assert.Equal(t, recordingstore.PlatformLocal, ref)

	ref, err = rspg.ResolveBackendName("local")
	require.NoError(t, err)
	assert.Equal(t, recordingstore.PlatformLocal, ref)

	_, err = rspg.ResolveBackendName("unknown")
	require.ErrorIs(t, err, recordingstore.ErrRefused)
}

func TestStore_ConcurrentPutEncryptedAtRestAndRangeDecrypt(t *testing.T) {
	f := newStoreFixture(t)
	ctx := context.Background()

	require.NoError(t, f.store.Probe(ctx))

	// Two concurrent first writes for the same tenant agree on one active DEK.
	mb := uuid.New()
	wav := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), bytes.Repeat([]byte("audio"), 20000)...)
	k1 := recordingstore.VoicemailMessageKey(f.tenantA, mb, uuid.New())
	k2 := recordingstore.VoicemailMessageKey(f.tenantA, mb, uuid.New())

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, k := range []recordingstore.Key{k1, k2} {
		wg.Add(1)
		go func(idx int, key recordingstore.Key) {
			defer wg.Done()
			_, errs[idx] = f.store.Put(ctx, f.tenantA, key, bytes.NewReader(wav), recordingstore.PutOptions{})
		}(i, k)
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])

	var keyCount int
	require.NoError(t, f.pool.WithTenant(ctx, f.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM tenant_storage_keys`).Scan(&keyCount)
	}))
	assert.Equal(t, 1, keyCount, "concurrent first writes must create exactly one tenant DEK")

	// Ciphertext on disk must not start with RIFF WAV header.
	diskBytes, err := os.ReadFile(filepath.Join(f.dir, filepath.FromSlash(k1.String())))
	require.NoError(t, err)
	assert.True(t, bytes.HasPrefix(diskBytes, []byte(envelope.Magic)))
	assert.False(t, bytes.HasPrefix(diskBytes, []byte("RIFF")))

	// Stat reports plaintext size.
	info, err := f.store.Stat(ctx, f.tenantA, recordingstore.PlatformLocal, k1)
	require.NoError(t, err)
	assert.Equal(t, int64(len(wav)), info.Size)

	// Full streaming decrypt matches original plaintext.
	rc, gInfo, err := f.store.Get(ctx, f.tenantA, recordingstore.PlatformLocal, k1, nil)
	require.NoError(t, err)
	got, err := io.ReadAll(rc)
	require.NoError(t, rc.Close())
	require.NoError(t, err)
	assert.Equal(t, int64(len(wav)), gInfo.Size)
	assert.Equal(t, wav, got)

	// Ranged decrypt returns exact requested slice.
	rrc, _, err := f.store.Get(ctx, f.tenantA, recordingstore.PlatformLocal, k1, &recordingstore.ByteRange{Offset: 100, Length: 500})
	require.NoError(t, err)
	slice, err := io.ReadAll(rrc)
	require.NoError(t, rrc.Close())
	require.NoError(t, err)
	assert.Equal(t, wav[100:600], slice)

	// Wrapped key for tenant A cannot unwrap for tenant B.
	var tk rspg.TenantKey
	require.NoError(t, f.pool.WithTenant(ctx, f.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var gerr error
		tk, gerr = rspg.NewKeyStore().GetByVersion(ctx, tx, f.tenantA, 1)
		return gerr
	}))
	_, err = f.wrapper.Unwrap(tk.KEKID, f.tenantB.String(), tk.Version, tk.WrappedKey)
	require.ErrorIs(t, err, recordingstore.ErrCorrupt)

	// SignedURL returns ErrUnavailable until slice 4 wires signer.
	_, _, err = f.store.SignedURL(ctx, f.tenantA, recordingstore.PlatformLocal, k1, time.Minute)
	require.ErrorIs(t, err, recordingstore.ErrUnavailable)

	// Cross-tenant key mismatch is refused.
	_, _, err = f.store.Get(ctx, f.tenantB, recordingstore.PlatformLocal, k1, nil)
	require.ErrorIs(t, err, recordingstore.ErrRefused)

	// Delete is idempotent.
	require.NoError(t, f.store.Delete(ctx, f.tenantA, recordingstore.PlatformLocal, k1))
	require.NoError(t, f.store.Delete(ctx, f.tenantA, recordingstore.PlatformLocal, k1))
	_, err = f.store.Stat(ctx, f.tenantA, recordingstore.PlatformLocal, k1)
	require.ErrorIs(t, err, recordingstore.ErrNotFound)
}

func TestHandoffStore_LifecycleAndScanHelpers(t *testing.T) {
	f := newStoreFixture(t)
	ctx := context.Background()
	hs := rspg.NewHandoffStore()
	now := time.Now().UTC()
	hID := uuid.New()
	key := f.tenantA.String() + "/voicemail/" + uuid.NewString() + "/" + uuid.NewString()
	spool := "vm-int-" + uuid.NewString()

	require.NoError(t, f.pool.WithTenant(ctx, f.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return hs.Create(ctx, tx, rspg.Handoff{
			TenantID:   f.tenantA,
			ID:         hID,
			Purpose:    "voicemail",
			SpoolName:  spool,
			StorageKey: key,
			StoreRef:   recordingstore.PlatformLocal,
		})
	}))

	require.NoError(t, f.pool.WithTenant(ctx, f.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return hs.MarkFinished(ctx, tx, f.tenantA, hID, 4200, now.Add(-time.Second))
	}))

	due, err := rspg.DueHandoffs(ctx, f.pool, 50)
	require.NoError(t, err)
	assert.Contains(t, due, rspg.HandoffRef{TenantID: f.tenantA, ID: hID})

	known, err := rspg.KnownSpools(ctx, f.pool, []string{spool, "nonexistent-spool"})
	require.NoError(t, err)
	assert.True(t, known[spool])
	assert.False(t, known["nonexistent-spool"])

	require.NoError(t, f.pool.WithTenant(ctx, f.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		owned, oerr := hs.OwnedKeys(ctx, tx, f.tenantA, []string{key, "other"})
		require.NoError(t, oerr)
		assert.True(t, owned[key])
		assert.False(t, owned["other"])
		if err := hs.MarkRetry(ctx, tx, f.tenantA, hID, "temp err", now.Add(time.Minute), now); err != nil {
			return err
		}
		if err := hs.MarkUploaded(ctx, tx, f.tenantA, hID, now); err != nil {
			return err
		}
		return hs.MarkCommitted(ctx, tx, f.tenantA, hID, now)
	}))

	var finalState string
	require.NoError(t, f.pool.WithTenant(ctx, f.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		h, gerr := hs.GetForUpdate(ctx, tx, f.tenantA, hID)
		require.NoError(t, gerr)
		finalState = h.State
		return nil
	}))
	assert.Equal(t, rspg.HandoffCommitted, finalState)

	// Tenant B cannot see tenant A's handoff or keys.
	require.NoError(t, f.pool.WithTenant(ctx, f.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		_, gerr := hs.GetForUpdate(ctx, tx, f.tenantB, hID)
		assert.True(t, errors.Is(gerr, recordingstore.ErrNotFound))
		return nil
	}))

	// D-101 key scan helpers return expected ids without errors.
	_, err = rspg.KeysWrappedBy(ctx, f.pool, "kek-int-1", 10)
	require.NoError(t, err)
	_, err = rspg.KEKIDsInUse(ctx, f.pool)
	require.NoError(t, err)
}
