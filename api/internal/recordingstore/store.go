// Package recordingstore is the shared infrastructure port for encrypted
// call and voicemail recordings (pbx-voicemail design D11–D13). It belongs
// to no bounded context and imports none: whatever it needs from a context
// is declared as a port here and wired by cmd/.
package recordingstore

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	shareddomain "atsap-api/internal/shared/domain"
)

// Errors returned by RecordingStore and Backend implementations.
var (
	// ErrNotFound reports a missing object. Delete treats not-found as success.
	ErrNotFound = errors.New("recording object not found")
	// ErrUnavailable reports a transient storage failure that callers may retry.
	ErrUnavailable = errors.New("recording storage unavailable")
	// ErrRefused reports a non-retryable refusal (credentials, bucket, permissions).
	ErrRefused = errors.New("recording storage refused request")
	// ErrCorrupt reports an integrity or authentication failure during decrypt.
	ErrCorrupt = errors.New("recording object failed integrity check")
)

// StoreRef identifies which backend holds an object. It is persisted on
// every row that owns a recording so reads and deletes always reach the
// backend the object was written to, even after a tenant switches backends.
type StoreRef string

// StoreRef values defined in this change.
const (
	PlatformLocal StoreRef = "platform:local"
)

// String returns the persisted representation of r.
func (r StoreRef) String() string { return string(r) }

// ByteRange selects a slice of plaintext (on RecordingStore) or ciphertext
// (on Backend). Length <= 0 reads from Offset to EOF.
type ByteRange struct {
	Offset int64
	Length int64
}

// PutOptions carries optional metadata for RecordingStore.Put.
type PutOptions struct {
	ContentType string
	Size        int64
}

// Stored describes a freshly written recording object.
type Stored struct {
	Ref       StoreRef
	Size      int64
	WrittenAt time.Time
}

// Info describes a recording's plaintext metadata.
type Info struct {
	Size      int64
	WrittenAt time.Time
}

// BlobInfo describes a raw ciphertext object stored in a Backend.
type BlobInfo struct {
	Path       string
	Size       int64
	ModifiedAt time.Time
}

// RecordingStore is the consumer-facing port: plaintext in, plaintext out.
// Encryption and decryption happen inside the store (design D11, D13).
type RecordingStore interface {
	Put(ctx context.Context, tenant shareddomain.TenantID, key Key, r io.Reader, o PutOptions) (Stored, error)
	Get(ctx context.Context, tenant shareddomain.TenantID, ref StoreRef, key Key, rng *ByteRange) (io.ReadCloser, Info, error)
	SignedURL(ctx context.Context, tenant shareddomain.TenantID, ref StoreRef, key Key, ttl time.Duration) (string, time.Time, error)
	Delete(ctx context.Context, tenant shareddomain.TenantID, ref StoreRef, key Key) error
	Stat(ctx context.Context, tenant shareddomain.TenantID, ref StoreRef, key Key) (Info, error)
}

// Backend is the ciphertext-only adapter port (no crypto, no tenant policy).
type Backend interface {
	Put(ctx context.Context, path string, r io.Reader, size int64) error
	Get(ctx context.Context, path string, rng *ByteRange) (io.ReadCloser, int64, error)
	Stat(ctx context.Context, path string) (BlobInfo, error)
	Delete(ctx context.Context, path string) error
	List(ctx context.Context, prefix string, after string, limit int) ([]BlobInfo, error)
}

// HandoffMeta describes a committed hand-off passed to a Completer.
type HandoffMeta struct {
	ID         uuid.UUID
	TenantID   shareddomain.TenantID
	Purpose    string
	Key        Key
	StoreRef   StoreRef
	DurationMS int
	Meta       []byte
}

// Completer is implemented by each owning bounded context (e.g. voicemail,
// recording governance) and wired by cmd/ so the hand-off worker commits
// domain rows without importing any context (design D11, D12).
type Completer interface {
	Complete(ctx context.Context, h HandoffMeta) error
}

// NamespaceAuthorizer checks whether the owning context allows serving a
// recording through the signed media route /media/rec/{token}.
type NamespaceAuthorizer interface {
	AuthorizeRead(ctx context.Context, tenant shareddomain.TenantID, key Key, ref StoreRef) error
}

// KeyOwner reports which keys in a namespace are still owned by the
// calling context under the caller's tenant RLS transaction, so the orphan
// sweep never deletes live objects (design D11, D12).
type KeyOwner interface {
	OwnedKeys(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, keys []string) (map[string]bool, error)
}

// AuditEvent is a redacted audit record emitted by recordingstore (e.g.
// storage.key_rewrapped during platform KEK rotation). Never carry key
// material or secrets in Before or After.
type AuditEvent struct {
	TenantID     shareddomain.TenantID
	Action       string
	ResourceType string
	ResourceID   string
	Before       map[string]any
	After        map[string]any
	At           time.Time
}

// Auditor writes an AuditEvent inside a caller-owned transaction; wired by
// cmd/ to identity's audit log (design D11, D13).
type Auditor interface {
	AppendAudit(ctx context.Context, tx pgx.Tx, ev AuditEvent) error
}
