//go:build integration

package keys_test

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

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/envelope"
	"atsap-api/internal/recordingstore/keys"
	"atsap-api/internal/recordingstore/local"
	rspg "atsap-api/internal/recordingstore/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

type pgKeyRepo struct {
	pool *corepostgres.Pool
}

func (r *pgKeyRepo) KeysWrappedBy(ctx context.Context, kekID string, limit int) ([]keys.KeyRef, error) {
	refs, err := rspg.KeysWrappedBy(ctx, r.pool, kekID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]keys.KeyRef, len(refs))
	for i, ref := range refs {
		out[i] = keys.KeyRef{TenantID: ref.TenantID, Version: ref.Version}
	}
	return out, nil
}

func (r *pgKeyRepo) RewrapTenant(ctx context.Context, tenant shareddomain.TenantID, versions []uint32, prevID string, rewrapFn func(k keys.WrappedKey) (string, []byte, error), onAudit func(tx pgx.Tx, count int) error) (int, error) {
	rewrapped := 0
	err := r.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		for _, ver := range versions {
			var (
				kekID   string
				wrapped []byte
			)
			err := tx.QueryRow(ctx, `
				SELECT kek_id, wrapped_key FROM tenant_storage_keys
				WHERE tenant_id = $1 AND version = $2 AND kek_id = $3
				FOR UPDATE`,
				tenant.String(), int32(ver), prevID).Scan(&kekID, &wrapped)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			newID, newWrapped, err := rewrapFn(keys.WrappedKey{
				TenantID: tenant,
				Version:  ver,
				KEKID:    kekID,
				Wrapped:  wrapped,
			})
			if err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `
				UPDATE tenant_storage_keys
				SET kek_id = $3, wrapped_key = $4
				WHERE tenant_id = $1 AND version = $2 AND kek_id = $5`,
				tenant.String(), int32(ver), newID, newWrapped, prevID)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 1 {
				rewrapped++
			}
		}
		if rewrapped > 0 && onAudit != nil {
			return onAudit(tx, rewrapped)
		}
		return nil
	})
	return rewrapped, err
}

type recordingAuditor struct {
	mu     sync.Mutex
	events []recordingstore.AuditEvent
}

func (a *recordingAuditor) AppendAudit(_ context.Context, _ pgx.Tx, ev recordingstore.AuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, ev)
	return nil
}

func mustRandKEK(t *testing.T) []byte {
	t.Helper()
	b := make([]byte, envelope.DEKSize)
	_, err := rand.Read(b)
	require.NoError(t, err)
	return b
}

func readAllStore(t *testing.T, s *rspg.Store, tenant shareddomain.TenantID, key recordingstore.Key) []byte {
	t.Helper()
	rc, _, err := s.Get(context.Background(), tenant, recordingstore.PlatformLocal, key, nil)
	require.NoError(t, err)
	got, err := io.ReadAll(rc)
	require.NoError(t, rc.Close())
	require.NoError(t, err)
	return got
}

func TestRewrap_BothKeksDecryptDuringWindowOnlyNewAfter(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	require.NotEmpty(t, dbURL, "DATABASE_URL must be set for integration tests")
	migDir, err := filepath.Abs(filepath.Join("..", "..", "..", "migrations"))
	require.NoError(t, err)
	require.NoError(t, corepostgres.MigrateUp(dbURL, migDir))

	ctx := context.Background()
	pool, err := corepostgres.Open(ctx, dbURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	t1 := shareddomain.NewTenantID()
	t2 := shareddomain.NewTenantID()
	for _, tid := range []shareddomain.TenantID{t1, t2} {
		_, err := pool.Unwrap().Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`, tid.String(), "rw-"+tid.String())
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		_, _ = pool.Unwrap().Exec(context.Background(), `DELETE FROM tenants WHERE id = ANY($1)`, []string{t1.String(), t2.String()})
	})

	dir := t.TempDir()
	backend, err := local.New(dir)
	require.NoError(t, err)

	kekA := mustRandKEK(t)
	kekB := mustRandKEK(t)
	idA := "kek-a-" + uuid.NewString()[:8]
	idB := "kek-b-" + uuid.NewString()[:8]

	krA, err := envelope.NewLocalKeyring(idA, kekA, "", nil)
	require.NoError(t, err)
	krBoth, err := envelope.NewLocalKeyring(idB, kekB, idA, kekA)
	require.NoError(t, err)
	krB, err := envelope.NewLocalKeyring(idB, kekB, "", nil)
	require.NoError(t, err)

	newStore := func(w envelope.KeyWrapper) *rspg.Store {
		s, err := rspg.NewStore(rspg.StoreConfig{
			Pool:       pool,
			Wrapper:    w,
			DefaultRef: recordingstore.PlatformLocal,
			Backends:   map[recordingstore.StoreRef]recordingstore.Backend{recordingstore.PlatformLocal: backend},
		})
		require.NoError(t, err)
		return s
	}

	// Write one recording per tenant under KEK A.
	storeA := newStore(krA)
	k1 := recordingstore.VoicemailMessageKey(t1, uuid.New(), uuid.New())
	k2 := recordingstore.VoicemailMessageKey(t2, uuid.New(), uuid.New())
	p1 := bytes.Repeat([]byte("tenant-one-audio"), 128)
	p2 := bytes.Repeat([]byte("tenant-two-audio"), 128)
	_, err = storeA.Put(ctx, t1, k1, bytes.NewReader(p1), recordingstore.PutOptions{})
	require.NoError(t, err)
	_, err = storeA.Put(ctx, t2, k2, bytes.NewReader(p2), recordingstore.PutOptions{})
	require.NoError(t, err)

	// Start-up check with B alone before rewrap must refuse, naming idA.
	usages, err := rspg.KEKIDsInUse(ctx, pool)
	require.NoError(t, err)
	var kUsages []keys.KEKUsage
	for _, u := range usages {
		kUsages = append(kUsages, keys.KEKUsage{KEKID: u.KEKID, Count: u.Count})
	}
	err = keys.CheckKEKsInUse(kUsages, krB)
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	assert.Contains(t, err.Error(), idA)

	// Rewrap concurrently from two callers; each key is re-wrapped and audited once.
	repo := &pgKeyRepo{pool: pool}
	aud := &recordingAuditor{}
	var wg sync.WaitGroup
	sums := make([]keys.RewrapSummary, 2)
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			sums[idx], errs[idx] = keys.Rewrap(ctx, repo, krBoth, aud, keys.RewrapOptions{PreviousID: idA, PageSize: 10})
		}(i)
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.Equal(t, 2, sums[0].KeysRewrapped+sums[1].KeysRewrapped)
	assert.Len(t, aud.events, 2)

	// Both recordings decrypt under B alone.
	storeB := newStore(krB)
	assert.Equal(t, p1, readAllStore(t, storeB, t1, k1))
	assert.Equal(t, p2, readAllStore(t, storeB, t2, k2))

	// A alone unwraps neither.
	storeAOnly := newStore(krA)
	_, _, err = storeAOnly.Get(ctx, t1, recordingstore.PlatformLocal, k1, nil)
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	_, _, err = storeAOnly.Get(ctx, t2, recordingstore.PlatformLocal, k2, nil)
	require.ErrorIs(t, err, recordingstore.ErrRefused)

	// Running again after completion changes nothing.
	sumAfter, err := keys.Rewrap(ctx, repo, krBoth, aud, keys.RewrapOptions{PreviousID: idA})
	require.NoError(t, err)
	assert.Equal(t, 0, sumAfter.KeysRewrapped)
	assert.Len(t, aud.events, 2)
}
