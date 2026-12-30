//go:build integration

package handoff_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/envelope"
	"atsap-api/internal/recordingstore/handoff"
	"atsap-api/internal/recordingstore/local"
	rspg "atsap-api/internal/recordingstore/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

type pgJournal struct {
	pool *corepostgres.Pool
	hs   *rspg.HandoffStore
	now  func() time.Time
}

func (j *pgJournal) Due(ctx context.Context, limit int) ([]handoff.DueRef, error) {
	refs, err := rspg.DueHandoffs(ctx, j.pool, limit)
	if err != nil {
		return nil, err
	}
	out := make([]handoff.DueRef, len(refs))
	for i, r := range refs {
		out[i] = handoff.DueRef{TenantID: r.TenantID, ID: r.ID}
	}
	return out, nil
}

func (j *pgJournal) ProcessRow(ctx context.Context, ref handoff.DueRef, fn func(ctx context.Context, row handoff.Row, ops handoff.RowOps) error) (bool, error) {
	claimed := false
	err := j.pool.WithTenant(ctx, ref.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		var (
			h         rspg.Handoff
			rawTenant string
			rawRef    string
		)
		err := tx.QueryRow(ctx, `
			SELECT tenant_id, id, purpose, spool_name, storage_key, store_ref, meta,
				state, duration_ms, attempts, next_attempt_at, last_error, created_at, updated_at
			FROM recording_handoffs
			WHERE tenant_id = $1 AND id = $2
			FOR UPDATE SKIP LOCKED`,
			ref.TenantID.String(), ref.ID).Scan(
			&rawTenant, &h.ID, &h.Purpose, &h.SpoolName, &h.StorageKey, &rawRef, &h.Meta,
			&h.State, &h.DurationMS, &h.Attempts, &h.NextAttemptAt, &h.LastError, &h.CreatedAt, &h.UpdatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		claimed = true
		h.TenantID = ref.TenantID
		h.StoreRef = recordingstore.StoreRef(rawRef)
		row := handoff.Row{
			TenantID:      h.TenantID,
			ID:            h.ID,
			Purpose:       h.Purpose,
			SpoolName:     h.SpoolName,
			StorageKey:    h.StorageKey,
			StoreRef:      h.StoreRef,
			Meta:          h.Meta,
			State:         h.State,
			DurationMS:    h.DurationMS,
			Attempts:      h.Attempts,
			NextAttemptAt: h.NextAttemptAt,
			CreatedAt:     h.CreatedAt,
			UpdatedAt:     h.UpdatedAt,
		}
		return fn(ctx, row, &pgRowOps{tx: tx, hs: j.hs, tenant: h.TenantID, id: h.ID, now: j.now})
	})
	return claimed, err
}

type pgRowOps struct {
	tx     pgx.Tx
	hs     *rspg.HandoffStore
	tenant shareddomain.TenantID
	id     uuid.UUID
	now    func() time.Time
}

func (o *pgRowOps) MarkUploaded(ctx context.Context, _ recordingstore.StoreRef) error {
	return o.hs.MarkUploaded(ctx, o.tx, o.tenant, o.id, o.now())
}

func (o *pgRowOps) MarkCommitted(ctx context.Context) error {
	return o.hs.MarkCommitted(ctx, o.tx, o.tenant, o.id, o.now())
}

func (o *pgRowOps) MarkRetry(ctx context.Context, nextAttemptAt, _ time.Time, lastErr string) error {
	return o.hs.MarkRetry(ctx, o.tx, o.tenant, o.id, lastErr, nextAttemptAt, o.now())
}

func (o *pgRowOps) MarkAlerted(context.Context, time.Time) error { return nil }

func (o *pgRowOps) DeleteRow(ctx context.Context) error {
	_, err := o.tx.Exec(ctx, `DELETE FROM recording_handoffs WHERE tenant_id = $1 AND id = $2`, o.tenant.String(), o.id)
	return err
}

type memSpool struct {
	mu    sync.Mutex
	files map[string][]byte
	opens atomic.Int64
	dels  atomic.Int64
}

func (s *memSpool) Open(_ context.Context, name string) (io.ReadCloser, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.files[name]
	if !ok {
		return nil, 0, recordingstore.ErrNotFound
	}
	s.opens.Add(1)
	return io.NopCloser(bytes.NewReader(b)), int64(len(b)), nil
}

func (s *memSpool) Delete(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dels.Add(1)
	delete(s.files, name)
	return nil
}

func (s *memSpool) List(context.Context, string, time.Time) ([]handoff.SpoolEntry, error) {
	return nil, nil
}

type countingCompleter struct {
	calls atomic.Int64
}

func (c *countingCompleter) Complete(context.Context, recordingstore.HandoffMeta) error {
	c.calls.Add(1)
	return nil
}

func TestWorker_TwoConcurrentWorkersUploadOnce(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	require.NotEmpty(t, dbURL, "DATABASE_URL must be set for integration tests")
	migDir, err := filepath.Abs(filepath.Join("..", "..", "..", "migrations"))
	require.NoError(t, err)
	require.NoError(t, corepostgres.MigrateUp(dbURL, migDir))

	ctx := context.Background()
	pool, err := corepostgres.Open(ctx, dbURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	tenant := shareddomain.NewTenantID()
	_, err = pool.Unwrap().Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, $2)`, tenant.String(), "ho-"+tenant.String())
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Unwrap().Exec(context.Background(), `DELETE FROM tenants WHERE id = $1`, tenant.String())
	})

	dir := t.TempDir()
	backend, err := local.New(dir)
	require.NoError(t, err)
	kek := make([]byte, envelope.DEKSize)
	_, err = rand.Read(kek)
	require.NoError(t, err)
	wrapper, err := envelope.NewLocalKeyring("kek-ho-1", kek, "", nil)
	require.NoError(t, err)
	store, err := rspg.NewStore(rspg.StoreConfig{
		Pool:       pool,
		Wrapper:    wrapper,
		DefaultRef: recordingstore.PlatformLocal,
		Backends:   map[recordingstore.StoreRef]recordingstore.Backend{recordingstore.PlatformLocal: backend},
	})
	require.NoError(t, err)

	hs := rspg.NewHandoffStore()
	mbID := uuid.New()
	msgID := uuid.New()
	key := recordingstore.VoicemailMessageKey(tenant, mbID, msgID)
	spoolName := "vm-" + uuid.NewString()
	payload := bytes.Repeat([]byte("RIFFwavdata"), 200)
	spool := &memSpool{files: map[string][]byte{spoolName: payload}}
	completer := &countingCompleter{}

	require.NoError(t, pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		return hs.Create(ctx, tx, rspg.Handoff{
			TenantID:   tenant,
			ID:         uuid.New(),
			Purpose:    "voicemail",
			SpoolName:  spoolName,
			StorageKey: key.String(),
			StoreRef:   recordingstore.PlatformLocal,
			State:      handoff.StateFinished,
			DurationMS: 5000,
		})
	}))

	j := &pgJournal{pool: pool, hs: hs, now: time.Now}
	w1 := handoff.NewWorker(handoff.Config{
		Store:        store,
		Spool:        spool,
		Journal:      j,
		Completers:   map[string]recordingstore.Completer{"voicemail": completer},
		MinDurations: map[string]int{"voicemail": 2000},
	})
	w2 := handoff.NewWorker(handoff.Config{
		Store:        store,
		Spool:        spool,
		Journal:      j,
		Completers:   map[string]recordingstore.Completer{"voicemail": completer},
		MinDurations: map[string]int{"voicemail": 2000},
	})

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, w := range []*handoff.Worker{w1, w2} {
		wg.Add(1)
		go func(idx int, worker *handoff.Worker) {
			defer wg.Done()
			_, errs[idx] = worker.ProcessDue(ctx)
		}(i, w)
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])

	assert.Equal(t, int64(1), spool.opens.Load(), "exactly one worker must open and upload the spool file")
	assert.Equal(t, int64(1), completer.calls.Load(), "Completer must be called exactly once")
	assert.Equal(t, int64(1), spool.dels.Load(), "spool file must be deleted once")

	// Stored object decrypts to original payload.
	rc, _, err := store.Get(ctx, tenant, recordingstore.PlatformLocal, key, nil)
	require.NoError(t, err)
	got, err := io.ReadAll(rc)
	require.NoError(t, rc.Close())
	require.NoError(t, err)
	assert.Equal(t, payload, got)

	// Journal row is deleted.
	var remaining int
	require.NoError(t, pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM recording_handoffs WHERE tenant_id = $1`, tenant.String()).Scan(&remaining)
	}))
	assert.Equal(t, 0, remaining)
}
