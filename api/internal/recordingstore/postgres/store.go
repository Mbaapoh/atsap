// Package postgres implements recordingstore's PostgreSQL repositories
// (tenant_storage_keys, recording_handoffs, and the D-101 cross-tenant scan
// functions from migration 0044) and the composed encrypted RecordingStore
// (pbx-voicemail task 2.3, design D11–D13).
package postgres

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/envelope"
	shareddomain "atsap-api/internal/shared/domain"
)

const (
	// DefaultDEKCacheTTL is how long unwrapped tenant DEKs stay in process memory (design D13).
	DefaultDEKCacheTTL = 10 * time.Minute

	probePrefix = "_atsapbx/probe-"
)

// Handoff states stored in recording_handoffs.state (design D12).
const (
	HandoffRecording = "recording"
	HandoffFinished  = "finished"
	HandoffUploaded  = "uploaded"
	HandoffCommitted = "committed"
)

// ResolveBackendName maps ATSAPBX_RECORDING_STORE to a StoreRef. Empty string
// defaults to platform:local; any unknown value is refused at start-up (D-102).
func ResolveBackendName(raw string) (recordingstore.StoreRef, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "local":
		return recordingstore.PlatformLocal, nil
	default:
		return "", fmt.Errorf("unknown recording store backend %q: %w", raw, recordingstore.ErrRefused)
	}
}

// TenantKey is one row of tenant_storage_keys.
type TenantKey struct {
	TenantID   shareddomain.TenantID
	Version    uint32
	KEKID      string
	WrappedKey []byte
	CreatedAt  time.Time
	RetiredAt  *time.Time
}

// KeyStore persists wrapped tenant data keys under tenant RLS.
type KeyStore struct{}

// NewKeyStore returns a KeyStore.
func NewKeyStore() *KeyStore { return &KeyStore{} }

// GetOrCreateActive returns the tenant's active key row, inserting wrapped
// as version 1 if none exists. Concurrent first writers agree on one row via
// the partial unique index on (tenant_id) WHERE retired_at IS NULL.
func (ks *KeyStore) GetOrCreateActive(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, kekID string, wrapped []byte) (TenantKey, bool, error) {
	tag, err := tx.Exec(ctx, `
		INSERT INTO tenant_storage_keys (tenant_id, version, kek_id, wrapped_key)
		VALUES ($1, 1, $2, $3)
		ON CONFLICT (tenant_id) WHERE retired_at IS NULL DO NOTHING`,
		tenant.String(), kekID, wrapped)
	if err != nil {
		return TenantKey{}, false, fmt.Errorf("insert tenant storage key: %w", err)
	}
	created := tag.RowsAffected() == 1

	var (
		k          TenantKey
		rawTenant  string
		rawVersion int32
	)
	err = tx.QueryRow(ctx, `
		SELECT tenant_id, version, kek_id, wrapped_key, created_at, retired_at
		FROM tenant_storage_keys
		WHERE tenant_id = $1 AND retired_at IS NULL`,
		tenant.String()).Scan(&rawTenant, &rawVersion, &k.KEKID, &k.WrappedKey, &k.CreatedAt, &k.RetiredAt)
	if err != nil {
		return TenantKey{}, false, fmt.Errorf("read active tenant storage key: %w", err)
	}
	if rawVersion < 1 {
		return TenantKey{}, false, fmt.Errorf("invalid tenant storage key version %d", rawVersion)
	}
	k.TenantID = tenant
	k.Version = uint32(rawVersion)
	return k, created, nil
}

// GetByVersion reads one specific version of a tenant's data key.
func (ks *KeyStore) GetByVersion(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, version uint32) (TenantKey, error) {
	var (
		k          TenantKey
		rawTenant  string
		rawVersion int32
	)
	err := tx.QueryRow(ctx, `
		SELECT tenant_id, version, kek_id, wrapped_key, created_at, retired_at
		FROM tenant_storage_keys
		WHERE tenant_id = $1 AND version = $2`,
		tenant.String(), int32(version)).Scan(&rawTenant, &rawVersion, &k.KEKID, &k.WrappedKey, &k.CreatedAt, &k.RetiredAt) //nolint:gosec // versions are small positive integers
	if errors.Is(err, pgx.ErrNoRows) {
		return TenantKey{}, recordingstore.ErrNotFound
	}
	if err != nil {
		return TenantKey{}, fmt.Errorf("read tenant storage key version %d: %w", version, err)
	}
	if rawVersion < 1 {
		return TenantKey{}, fmt.Errorf("invalid tenant storage key version %d", rawVersion)
	}
	k.TenantID = tenant
	k.Version = uint32(rawVersion)
	return k, nil
}

// Handoff is one row of recording_handoffs (design D12).
type Handoff struct {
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
	LastError     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// HandoffRef identifies one hand-off row returned by the D-101 cross-tenant scan.
type HandoffRef struct {
	TenantID shareddomain.TenantID
	ID       uuid.UUID
}

// KeyRef identifies one tenant key row returned by storage_keys_wrapped_by.
type KeyRef struct {
	TenantID shareddomain.TenantID
	Version  uint32
}

// KEKUsage is one aggregate row returned by storage_kek_ids_in_use.
type KEKUsage struct {
	KEKID string
	Count int64
}

// HandoffStore persists recording_handoffs rows under tenant RLS.
type HandoffStore struct{}

// NewHandoffStore returns a HandoffStore.
func NewHandoffStore() *HandoffStore { return &HandoffStore{} }

// Create inserts a new hand-off row (typically in state "recording").
func (hs *HandoffStore) Create(ctx context.Context, tx pgx.Tx, h Handoff) error {
	meta := h.Meta
	if len(meta) == 0 {
		meta = []byte("{}")
	}
	state := h.State
	if state == "" {
		state = HandoffRecording
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO recording_handoffs
			(tenant_id, id, purpose, spool_name, storage_key, store_ref, meta, state, duration_ms, next_attempt_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, COALESCE($10, NOW()))`,
		h.TenantID.String(), h.ID, h.Purpose, h.SpoolName, h.StorageKey, h.StoreRef.String(),
		meta, state, h.DurationMS, nullableTime(h.NextAttemptAt))
	if err != nil {
		return fmt.Errorf("insert recording handoff: %w", err)
	}
	return nil
}

// GetForUpdate locks and returns one hand-off row within the caller's tenant tx.
func (hs *HandoffStore) GetForUpdate(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, id uuid.UUID) (Handoff, error) {
	var (
		h         Handoff
		rawTenant string
		rawRef    string
	)
	err := tx.QueryRow(ctx, `
		SELECT tenant_id, id, purpose, spool_name, storage_key, store_ref, meta,
			state, duration_ms, attempts, next_attempt_at, last_error, created_at, updated_at
		FROM recording_handoffs
		WHERE tenant_id = $1 AND id = $2
		FOR UPDATE`,
		tenant.String(), id).Scan(
		&rawTenant, &h.ID, &h.Purpose, &h.SpoolName, &h.StorageKey, &rawRef, &h.Meta,
		&h.State, &h.DurationMS, &h.Attempts, &h.NextAttemptAt, &h.LastError, &h.CreatedAt, &h.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Handoff{}, recordingstore.ErrNotFound
	}
	if err != nil {
		return Handoff{}, fmt.Errorf("read recording handoff: %w", err)
	}
	h.TenantID = tenant
	h.StoreRef = recordingstore.StoreRef(rawRef)
	return h, nil
}

// MarkFinished moves a recording hand-off to finished with its duration.
func (hs *HandoffStore) MarkFinished(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, id uuid.UUID, durationMS int, at time.Time) error {
	return hs.transition(ctx, tx, tenant, id, HandoffFinished, durationMS, at)
}

// MarkUploaded marks the object written to the encrypted store.
func (hs *HandoffStore) MarkUploaded(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, id uuid.UUID, at time.Time) error {
	return hs.transition(ctx, tx, tenant, id, HandoffUploaded, -1, at)
}

// MarkCommitted marks the owning context's domain row committed.
func (hs *HandoffStore) MarkCommitted(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, id uuid.UUID, at time.Time) error {
	return hs.transition(ctx, tx, tenant, id, HandoffCommitted, -1, at)
}

// Delete removes one hand-off row (for example when a recording under the
// minimum duration is discarded before upload, design D6/D12). Idempotent.
func (hs *HandoffStore) Delete(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		DELETE FROM recording_handoffs
		WHERE tenant_id = $1 AND id = $2`,
		tenant.String(), id)
	if err != nil {
		return fmt.Errorf("delete recording handoff: %w", err)
	}
	return nil
}

func (hs *HandoffStore) transition(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, id uuid.UUID, state string, durationMS int, at time.Time) error {
	var (
		tag interface{ RowsAffected() int64 }
		err error
	)
	if durationMS >= 0 {
		tag, err = tx.Exec(ctx, `
			UPDATE recording_handoffs
			SET state = $3, duration_ms = $4, last_error = '', next_attempt_at = $5, updated_at = $5
			WHERE tenant_id = $1 AND id = $2`,
			tenant.String(), id, state, durationMS, at)
	} else {
		tag, err = tx.Exec(ctx, `
			UPDATE recording_handoffs
			SET state = $3, last_error = '', updated_at = $4
			WHERE tenant_id = $1 AND id = $2`,
			tenant.String(), id, state, at)
	}
	if err != nil {
		return fmt.Errorf("update recording handoff state %s: %w", state, err)
	}
	if tag.RowsAffected() == 0 {
		return recordingstore.ErrNotFound
	}
	return nil
}

// MarkRetry records a failed attempt and schedules the next retry time.
func (hs *HandoffStore) MarkRetry(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, id uuid.UUID, lastErr string, nextAttempt, at time.Time) error {
	tag, err := tx.Exec(ctx, `
		UPDATE recording_handoffs
		SET attempts = attempts + 1, last_error = $3, next_attempt_at = $4, updated_at = $5
		WHERE tenant_id = $1 AND id = $2`,
		tenant.String(), id, lastErr, nextAttempt, at)
	if err != nil {
		return fmt.Errorf("mark recording handoff retry: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return recordingstore.ErrNotFound
	}
	return nil
}

// OwnedKeys reports which keys appear in recording_handoffs under tenant RLS.
func (hs *HandoffStore) OwnedKeys(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, keys []string) (map[string]bool, error) {
	owned := make(map[string]bool)
	if len(keys) == 0 {
		return owned, nil
	}
	rows, err := tx.Query(ctx, `
		SELECT storage_key FROM recording_handoffs
		WHERE tenant_id = $1 AND storage_key = ANY($2)`,
		tenant.String(), keys)
	if err != nil {
		return nil, fmt.Errorf("check owned handoff keys: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, fmt.Errorf("scan owned handoff key: %w", err)
		}
		owned[k] = true
	}
	return owned, rows.Err()
}

// DueHandoffs calls the D-101 cross-tenant function recording_handoffs_due.
func DueHandoffs(ctx context.Context, pool *corepostgres.Pool, limit int) ([]HandoffRef, error) {
	rows, err := pool.Unwrap().Query(ctx, `SELECT tenant_id, id FROM recording_handoffs_due($1)`, limit)
	if err != nil {
		return nil, fmt.Errorf("query due handoffs: %w", err)
	}
	defer rows.Close()
	var out []HandoffRef
	for rows.Next() {
		var (
			rawTenant string
			id        uuid.UUID
		)
		if err := rows.Scan(&rawTenant, &id); err != nil {
			return nil, fmt.Errorf("scan due handoff: %w", err)
		}
		tid, err := shareddomain.ParseTenantID(rawTenant)
		if err != nil {
			return nil, fmt.Errorf("parse due handoff tenant id: %w", err)
		}
		out = append(out, HandoffRef{TenantID: tid, ID: id})
	}
	return out, rows.Err()
}

// KnownSpools calls the D-101 cross-tenant function recording_spool_known.
func KnownSpools(ctx context.Context, pool *corepostgres.Pool, names []string) (map[string]bool, error) {
	known := make(map[string]bool)
	if len(names) == 0 {
		return known, nil
	}
	rows, err := pool.Unwrap().Query(ctx, `SELECT spool_name FROM recording_spool_known($1)`, names)
	if err != nil {
		return nil, fmt.Errorf("query known spools: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan known spool: %w", err)
		}
		known[name] = true
	}
	return known, rows.Err()
}

// KeysWrappedBy calls the D-101 cross-tenant function storage_keys_wrapped_by.
func KeysWrappedBy(ctx context.Context, pool *corepostgres.Pool, kekID string, limit int) ([]KeyRef, error) {
	rows, err := pool.Unwrap().Query(ctx, `SELECT tenant_id, version FROM storage_keys_wrapped_by($1, $2)`, kekID, limit)
	if err != nil {
		return nil, fmt.Errorf("query keys wrapped by kek: %w", err)
	}
	defer rows.Close()
	var out []KeyRef
	for rows.Next() {
		var (
			rawTenant  string
			rawVersion int32
		)
		if err := rows.Scan(&rawTenant, &rawVersion); err != nil {
			return nil, fmt.Errorf("scan wrapped key ref: %w", err)
		}
		tid, err := shareddomain.ParseTenantID(rawTenant)
		if err != nil {
			return nil, fmt.Errorf("parse wrapped key tenant id: %w", err)
		}
		if rawVersion < 1 {
			return nil, fmt.Errorf("invalid key version %d", rawVersion)
		}
		out = append(out, KeyRef{TenantID: tid, Version: uint32(rawVersion)})
	}
	return out, rows.Err()
}

// KEKIDsInUse calls the D-101 cross-tenant function storage_kek_ids_in_use.
func KEKIDsInUse(ctx context.Context, pool *corepostgres.Pool) ([]KEKUsage, error) {
	rows, err := pool.Unwrap().Query(ctx, `SELECT kek_id, key_count FROM storage_kek_ids_in_use()`)
	if err != nil {
		return nil, fmt.Errorf("query kek ids in use: %w", err)
	}
	defer rows.Close()
	var out []KEKUsage
	for rows.Next() {
		var u KEKUsage
		if err := rows.Scan(&u.KEKID, &u.Count); err != nil {
			return nil, fmt.Errorf("scan kek usage: %w", err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// StoreConfig wires a Store.
type StoreConfig struct {
	Pool       *corepostgres.Pool
	Wrapper    envelope.KeyWrapper
	Keys       *KeyStore
	DefaultRef recordingstore.StoreRef
	Backends   map[recordingstore.StoreRef]recordingstore.Backend
	CacheTTL   time.Duration
	Now        func() time.Time
	Signer     func(ctx context.Context, tenant shareddomain.TenantID, ref recordingstore.StoreRef, key recordingstore.Key, ttl time.Duration) (string, time.Time, error)
}

type dekCacheKey struct {
	tenant  shareddomain.TenantID
	version uint32
}

type cachedDEK struct {
	dek       []byte
	expiresAt time.Time
}

// Store composes envelope encryption, PostgreSQL-backed tenant DEKs, and
// backend dispatch by StoreRef (design D11, D13).
type Store struct {
	pool       *corepostgres.Pool
	wrapper    envelope.KeyWrapper
	keys       *KeyStore
	defaultRef recordingstore.StoreRef
	backends   map[recordingstore.StoreRef]recordingstore.Backend
	cacheTTL   time.Duration
	now        func() time.Time
	signer     func(ctx context.Context, tenant shareddomain.TenantID, ref recordingstore.StoreRef, key recordingstore.Key, ttl time.Duration) (string, time.Time, error)

	mu       sync.RWMutex
	dekCache map[dekCacheKey]cachedDEK
}

var _ recordingstore.RecordingStore = (*Store)(nil)

// NewStore validates cfg and returns a Store.
func NewStore(cfg StoreConfig) (*Store, error) {
	if cfg.Pool == nil {
		return nil, fmt.Errorf("recording store pool is required: %w", recordingstore.ErrRefused)
	}
	if cfg.Wrapper == nil {
		return nil, fmt.Errorf("recording store key wrapper is required: %w", recordingstore.ErrRefused)
	}
	if cfg.DefaultRef == "" {
		cfg.DefaultRef = recordingstore.PlatformLocal
	}
	if _, ok := cfg.Backends[cfg.DefaultRef]; !ok {
		return nil, fmt.Errorf("default recording backend %q is not registered: %w", cfg.DefaultRef, recordingstore.ErrRefused)
	}
	if cfg.Keys == nil {
		cfg.Keys = NewKeyStore()
	}
	if cfg.CacheTTL <= 0 {
		cfg.CacheTTL = DefaultDEKCacheTTL
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	backends := make(map[recordingstore.StoreRef]recordingstore.Backend, len(cfg.Backends))
	for k, v := range cfg.Backends {
		backends[k] = v
	}
	return &Store{
		pool:       cfg.Pool,
		wrapper:    cfg.Wrapper,
		keys:       cfg.Keys,
		defaultRef: cfg.DefaultRef,
		backends:   backends,
		cacheTTL:   cfg.CacheTTL,
		now:        cfg.Now,
		signer:     cfg.Signer,
		dekCache:   make(map[dekCacheKey]cachedDEK),
	}, nil
}

// Probe performs a write, read, verify, and delete against the default backend
// so start-up fails loudly if storage is unusable. Errors never carry secrets.
func (s *Store) Probe(ctx context.Context) error {
	backend := s.backends[s.defaultRef]
	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return fmt.Errorf("probe backend %s: generate id: %w", s.defaultRef, err)
	}
	path := probePrefix + hex.EncodeToString(rnd[:])
	payload := make([]byte, 32)
	if _, err := rand.Read(payload); err != nil {
		return fmt.Errorf("probe backend %s: generate payload: %w", s.defaultRef, err)
	}
	if err := backend.Put(ctx, path, bytes.NewReader(payload), int64(len(payload))); err != nil {
		return fmt.Errorf("probe backend %s write failed: %w", s.defaultRef, err)
	}
	rc, _, err := backend.Get(ctx, path, nil)
	if err != nil {
		_ = backend.Delete(ctx, path)
		return fmt.Errorf("probe backend %s read failed: %w", s.defaultRef, err)
	}
	got, rerr := io.ReadAll(rc)
	cerr := rc.Close()
	derr := backend.Delete(ctx, path)
	if rerr != nil {
		return fmt.Errorf("probe backend %s read body failed: %w", s.defaultRef, rerr)
	}
	if cerr != nil {
		return fmt.Errorf("probe backend %s close failed: %w", s.defaultRef, cerr)
	}
	if !bytes.Equal(got, payload) {
		return fmt.Errorf("probe backend %s read back unexpected bytes: %w", s.defaultRef, recordingstore.ErrUnavailable)
	}
	if derr != nil {
		return fmt.Errorf("probe backend %s cleanup delete failed: %w", s.defaultRef, derr)
	}
	return nil
}

// Put encrypts r under tenant's active DEK and streams ciphertext to the default backend.
func (s *Store) Put(ctx context.Context, tenant shareddomain.TenantID, key recordingstore.Key, r io.Reader, _ recordingstore.PutOptions) (recordingstore.Stored, error) {
	if err := validateKey(tenant, key); err != nil {
		return recordingstore.Stored{}, err
	}
	backend := s.backends[s.defaultRef]
	ver, dek, err := s.activeDEK(ctx, tenant)
	if err != nil {
		return recordingstore.Stored{}, err
	}
	hdr, err := envelope.NewHeader(ver, envelope.DefaultChunkSize)
	if err != nil {
		return recordingstore.Stored{}, err
	}

	pr, pw := io.Pipe()
	type encResult struct {
		plain int64
		err   error
	}
	resCh := make(chan encResult, 1)
	go func() {
		pn, _, eerr := envelope.Encrypt(pw, hdr, dek, tenant.String(), key.String(), r)
		_ = pw.CloseWithError(eerr)
		resCh <- encResult{plain: pn, err: eerr}
	}()

	putErr := backend.Put(ctx, key.String(), pr, -1)
	_ = pr.CloseWithError(putErr)
	res := <-resCh
	if res.err != nil {
		return recordingstore.Stored{}, res.err
	}
	if putErr != nil {
		return recordingstore.Stored{}, putErr
	}
	return recordingstore.Stored{
		Ref:       s.defaultRef,
		Size:      res.plain,
		WrittenAt: s.now(),
	}, nil
}

// Get decrypts and streams the object identified by ref and key (or a plaintext ByteRange).
func (s *Store) Get(ctx context.Context, tenant shareddomain.TenantID, ref recordingstore.StoreRef, key recordingstore.Key, rng *recordingstore.ByteRange) (io.ReadCloser, recordingstore.Info, error) {
	if err := validateKey(tenant, key); err != nil {
		return nil, recordingstore.Info{}, err
	}
	backend, err := s.backend(ref)
	if err != nil {
		return nil, recordingstore.Info{}, err
	}
	hdr, stat, err := s.readHeaderAndStat(ctx, backend, key.String())
	if err != nil {
		return nil, recordingstore.Info{}, err
	}
	dek, err := s.dekByVersion(ctx, tenant, hdr.DEKVersion)
	if err != nil {
		return nil, recordingstore.Info{}, err
	}
	plainSize, err := envelope.PlaintextSize(stat.Size, hdr.ChunkSize)
	if err != nil {
		return nil, recordingstore.Info{}, err
	}
	info := recordingstore.Info{Size: plainSize, WrittenAt: stat.ModifiedAt}

	if rng != nil {
		ra := &backendReaderAt{ctx: ctx, backend: backend, path: key.String()}
		plain, _, err := envelope.DecryptRange(ra, stat.Size, dek, tenant.String(), key.String(), rng)
		if err != nil {
			return nil, recordingstore.Info{}, err
		}
		return io.NopCloser(bytes.NewReader(plain)), info, nil
	}

	ct, _, err := backend.Get(ctx, key.String(), nil)
	if err != nil {
		return nil, recordingstore.Info{}, err
	}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		defer close(done)
		_, _, derr := envelope.Decrypt(pw, ct, dek, tenant.String(), key.String())
		cerr := ct.Close()
		_ = pw.CloseWithError(derr)
		done <- cerr
	}()
	return &pipeCloseWrapper{pr: pr, done: done}, info, nil
}

// Stat reads the object's header and ciphertext size to report plaintext size.
func (s *Store) Stat(ctx context.Context, tenant shareddomain.TenantID, ref recordingstore.StoreRef, key recordingstore.Key) (recordingstore.Info, error) {
	if err := validateKey(tenant, key); err != nil {
		return recordingstore.Info{}, err
	}
	backend, err := s.backend(ref)
	if err != nil {
		return recordingstore.Info{}, err
	}
	hdr, stat, err := s.readHeaderAndStat(ctx, backend, key.String())
	if err != nil {
		return recordingstore.Info{}, err
	}
	plainSize, err := envelope.PlaintextSize(stat.Size, hdr.ChunkSize)
	if err != nil {
		return recordingstore.Info{}, err
	}
	return recordingstore.Info{Size: plainSize, WrittenAt: stat.ModifiedAt}, nil
}

// Delete removes key from the backend identified by ref (idempotent).
func (s *Store) Delete(ctx context.Context, tenant shareddomain.TenantID, ref recordingstore.StoreRef, key recordingstore.Key) error {
	if err := validateKey(tenant, key); err != nil {
		return err
	}
	backend, err := s.backend(ref)
	if err != nil {
		return err
	}
	return backend.Delete(ctx, key.String())
}

// SignedURL delegates to the configured URL signer (wired in slice 4).
func (s *Store) SignedURL(ctx context.Context, tenant shareddomain.TenantID, ref recordingstore.StoreRef, key recordingstore.Key, ttl time.Duration) (string, time.Time, error) {
	if err := validateKey(tenant, key); err != nil {
		return "", time.Time{}, err
	}
	if s.signer == nil {
		return "", time.Time{}, recordingstore.ErrUnavailable
	}
	return s.signer(ctx, tenant, ref, key, ttl)
}

func (s *Store) backend(ref recordingstore.StoreRef) (recordingstore.Backend, error) {
	b, ok := s.backends[ref]
	if !ok {
		return nil, fmt.Errorf("unknown recording backend %q: %w", ref, recordingstore.ErrRefused)
	}
	return b, nil
}

func (s *Store) readHeaderAndStat(ctx context.Context, backend recordingstore.Backend, path string) (envelope.Header, recordingstore.BlobInfo, error) {
	stat, err := backend.Stat(ctx, path)
	if err != nil {
		return envelope.Header{}, recordingstore.BlobInfo{}, err
	}
	if stat.Size < envelope.HeaderSize {
		return envelope.Header{}, recordingstore.BlobInfo{}, fmt.Errorf("object header too short: %w", recordingstore.ErrCorrupt)
	}
	rc, _, err := backend.Get(ctx, path, &recordingstore.ByteRange{Offset: 0, Length: envelope.HeaderSize})
	if err != nil {
		return envelope.Header{}, recordingstore.BlobInfo{}, err
	}
	var raw [envelope.HeaderSize]byte
	_, rerr := io.ReadFull(rc, raw[:])
	_ = rc.Close()
	if rerr != nil {
		return envelope.Header{}, recordingstore.BlobInfo{}, fmt.Errorf("read object header: %w", recordingstore.ErrCorrupt)
	}
	hdr, err := envelope.ParseHeader(raw[:])
	if err != nil {
		return envelope.Header{}, recordingstore.BlobInfo{}, err
	}
	return hdr, stat, nil
}

func (s *Store) activeDEK(ctx context.Context, tenant shareddomain.TenantID) (uint32, []byte, error) {
	candidate := make([]byte, envelope.DEKSize)
	if _, err := rand.Read(candidate); err != nil {
		return 0, nil, fmt.Errorf("generate tenant DEK: %w", err)
	}
	kekID, wrapped, err := s.wrapper.Wrap(tenant.String(), 1, candidate)
	if err != nil {
		return 0, nil, err
	}
	var rec TenantKey
	var created bool
	err = s.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		var ierr error
		rec, created, ierr = s.keys.GetOrCreateActive(ctx, tx, tenant, kekID, wrapped)
		return ierr
	})
	if err != nil {
		return 0, nil, err
	}
	if created {
		s.cacheDEK(tenant, rec.Version, candidate)
		return rec.Version, candidate, nil
	}
	if cached, ok := s.getCachedDEK(tenant, rec.Version); ok {
		return rec.Version, cached, nil
	}
	dek, err := s.wrapper.Unwrap(rec.KEKID, tenant.String(), rec.Version, rec.WrappedKey)
	if err != nil {
		return 0, nil, err
	}
	s.cacheDEK(tenant, rec.Version, dek)
	return rec.Version, dek, nil
}

func (s *Store) dekByVersion(ctx context.Context, tenant shareddomain.TenantID, version uint32) ([]byte, error) {
	if cached, ok := s.getCachedDEK(tenant, version); ok {
		return cached, nil
	}
	var rec TenantKey
	err := s.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		var ierr error
		rec, ierr = s.keys.GetByVersion(ctx, tx, tenant, version)
		return ierr
	})
	if err != nil {
		return nil, err
	}
	dek, err := s.wrapper.Unwrap(rec.KEKID, tenant.String(), rec.Version, rec.WrappedKey)
	if err != nil {
		return nil, err
	}
	s.cacheDEK(tenant, rec.Version, dek)
	return dek, nil
}

func (s *Store) getCachedDEK(tenant shareddomain.TenantID, version uint32) ([]byte, bool) {
	s.mu.RLock()
	entry, ok := s.dekCache[dekCacheKey{tenant: tenant, version: version}]
	s.mu.RUnlock()
	if !ok || !s.now().Before(entry.expiresAt) {
		return nil, false
	}
	cp := make([]byte, len(entry.dek))
	copy(cp, entry.dek)
	return cp, true
}

func (s *Store) cacheDEK(tenant shareddomain.TenantID, version uint32, dek []byte) {
	cp := make([]byte, len(dek))
	copy(cp, dek)
	s.mu.Lock()
	s.dekCache[dekCacheKey{tenant: tenant, version: version}] = cachedDEK{
		dek:       cp,
		expiresAt: s.now().Add(s.cacheTTL),
	}
	s.mu.Unlock()
}

func validateKey(tenant shareddomain.TenantID, key recordingstore.Key) error {
	if tenant.IsZero() {
		return fmt.Errorf("tenant id is required: %w", recordingstore.ErrRefused)
	}
	if key.IsZero() {
		return fmt.Errorf("recording key is required: %w", recordingstore.ErrRefused)
	}
	if key.TenantID() != tenant {
		return fmt.Errorf("recording key tenant mismatch: %w", recordingstore.ErrRefused)
	}
	return nil
}

func nullableTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

type backendReaderAt struct {
	ctx     context.Context
	backend recordingstore.Backend
	path    string
}

func (r *backendReaderAt) ReadAt(p []byte, off int64) (int, error) {
	rc, _, err := r.backend.Get(r.ctx, r.path, &recordingstore.ByteRange{Offset: off, Length: int64(len(p))})
	if err != nil {
		return 0, err
	}
	n, rerr := io.ReadFull(rc, p)
	_ = rc.Close()
	return n, rerr
}

type pipeCloseWrapper struct {
	pr   *io.PipeReader
	done <-chan error
}

func (w *pipeCloseWrapper) Read(p []byte) (int, error) {
	return w.pr.Read(p)
}

func (w *pipeCloseWrapper) Close() error {
	perr := w.pr.Close()
	cerr := <-w.done
	if perr != nil {
		return perr
	}
	return cerr
}
