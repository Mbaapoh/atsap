package recordingstore_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/envelope"
	shareddomain "atsap-api/internal/shared/domain"
)

type memEncryptedStore struct {
	blobs   map[string][]byte
	deks    map[string][]byte
	corrupt map[string]bool
}

func newMemEncryptedStore() *memEncryptedStore {
	return &memEncryptedStore{
		blobs:   make(map[string][]byte),
		deks:    make(map[string][]byte),
		corrupt: make(map[string]bool),
	}
}

func (m *memEncryptedStore) Put(_ context.Context, tenant shareddomain.TenantID, key recordingstore.Key, r io.Reader, _ recordingstore.PutOptions) (recordingstore.Stored, error) {
	dek := bytes.Repeat([]byte{0x42}, envelope.DEKSize)
	hdr, err := envelope.NewHeader(1, envelope.DefaultChunkSize)
	if err != nil {
		return recordingstore.Stored{}, err
	}
	var ct bytes.Buffer
	plainSize, _, err := envelope.Encrypt(&ct, hdr, dek, tenant.String(), key.String(), r)
	if err != nil {
		return recordingstore.Stored{}, err
	}
	m.blobs[key.String()] = ct.Bytes()
	m.deks[key.String()] = dek
	return recordingstore.Stored{Ref: recordingstore.PlatformLocal, Size: plainSize, WrittenAt: time.Now().UTC()}, nil
}

func (m *memEncryptedStore) Stat(_ context.Context, _ shareddomain.TenantID, _ recordingstore.StoreRef, key recordingstore.Key) (recordingstore.Info, error) {
	raw, ok := m.blobs[key.String()]
	if !ok {
		return recordingstore.Info{}, recordingstore.ErrNotFound
	}
	if len(raw) < envelope.HeaderSize {
		return recordingstore.Info{}, recordingstore.ErrCorrupt
	}
	hdr, err := envelope.ParseHeader(raw[:envelope.HeaderSize])
	if err != nil {
		return recordingstore.Info{}, err
	}
	sz, err := envelope.PlaintextSize(int64(len(raw)), hdr.ChunkSize)
	if err != nil {
		return recordingstore.Info{}, err
	}
	return recordingstore.Info{Size: sz, WrittenAt: time.Now().UTC()}, nil
}

func (m *memEncryptedStore) Get(_ context.Context, tenant shareddomain.TenantID, _ recordingstore.StoreRef, key recordingstore.Key, rng *recordingstore.ByteRange) (io.ReadCloser, recordingstore.Info, error) {
	raw, ok := m.blobs[key.String()]
	if !ok {
		return nil, recordingstore.Info{}, recordingstore.ErrNotFound
	}
	data := append([]byte(nil), raw...)
	if m.corrupt[key.String()] {
		// Flip one ciphertext byte past the 64-byte header.
		data[envelope.HeaderSize+5] ^= 0xff
	}
	hdr, err := envelope.ParseHeader(data[:envelope.HeaderSize])
	if err != nil {
		return nil, recordingstore.Info{}, err
	}
	plainSize, err := envelope.PlaintextSize(int64(len(data)), hdr.ChunkSize)
	if err != nil {
		return nil, recordingstore.Info{}, err
	}
	var dec bytes.Buffer
	if _, _, err := envelope.Decrypt(&dec, bytes.NewReader(data), m.deks[key.String()], tenant.String(), key.String()); err != nil {
		return nil, recordingstore.Info{}, err
	}
	out := dec.Bytes()
	if rng != nil {
		end := rng.Offset + rng.Length
		if rng.Length <= 0 || end > int64(len(out)) {
			end = int64(len(out))
		}
		out = out[rng.Offset:end]
	}
	return io.NopCloser(bytes.NewReader(out)), recordingstore.Info{Size: plainSize}, nil
}

func (m *memEncryptedStore) SignedURL(context.Context, shareddomain.TenantID, recordingstore.StoreRef, recordingstore.Key, time.Duration) (string, time.Time, error) {
	return "", time.Time{}, errors.New("unused")
}

func (m *memEncryptedStore) Delete(_ context.Context, _ shareddomain.TenantID, _ recordingstore.StoreRef, key recordingstore.Key) error {
	delete(m.blobs, key.String())
	return nil
}

type mapNamespaceAuthz struct {
	allowed map[string]bool
}

func (a *mapNamespaceAuthz) AuthorizeRead(_ context.Context, _ shareddomain.TenantID, key recordingstore.Key, _ recordingstore.StoreRef) error {
	if a.allowed[key.String()] {
		return nil
	}
	return recordingstore.ErrNotFound
}

func TestMediaRoute_ValidTokenStreamsDecryptedWavWithRange(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	signer, err := recordingstore.NewTokenSigner(bytes.Repeat([]byte{0x7a}, 32), func() time.Time { return now })
	require.NoError(t, err)

	store := newMemEncryptedStore()
	tenant := shareddomain.NewTenantID()
	key := recordingstore.VoicemailMessageKey(tenant, uuid.New(), uuid.New())
	wav := []byte("RIFF\x24\x00\x00\x00WAVEfmt 0123456789abcdef-decrypted-audio")
	_, err = store.Put(context.Background(), tenant, key, bytes.NewReader(wav), recordingstore.PutOptions{Size: int64(len(wav))})
	require.NoError(t, err)

	authz := &mapNamespaceAuthz{allowed: map[string]bool{key.String(): true}}
	handler := recordingstore.NewMediaHandler(store, signer, map[string]recordingstore.NamespaceAuthorizer{"voicemail": authz}, nil)

	urlFn := recordingstore.SignedURLFunc(signer)
	mediaURL, exp, err := urlFn(context.Background(), tenant, recordingstore.PlatformLocal, key, 5*time.Minute)
	require.NoError(t, err)
	assert.Equal(t, now.Add(5*time.Minute), exp)

	// Full GET.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, mediaURL, nil)
	handler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "audio/wav", rec.Header().Get("Content-Type"))
	assert.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
	assert.Equal(t, "bytes", rec.Header().Get("Accept-Ranges"))
	assert.Equal(t, wav, rec.Body.Bytes())

	// Partial Range GET.
	recRange := httptest.NewRecorder()
	reqRange := httptest.NewRequest(http.MethodGet, mediaURL, nil)
	reqRange.Header.Set("Range", "bytes=0-11")
	handler.ServeHTTP(recRange, reqRange)
	require.Equal(t, http.StatusPartialContent, recRange.Code)
	assert.Equal(t, fmt.Sprintf("bytes 0-11/%d", len(wav)), recRange.Header().Get("Content-Range"))
	assert.Equal(t, wav[:12], recRange.Body.Bytes())

	// Suffix Range GET.
	recSuffix := httptest.NewRecorder()
	reqSuffix := httptest.NewRequest(http.MethodGet, mediaURL, nil)
	reqSuffix.Header.Set("Range", "bytes=-5")
	handler.ServeHTTP(recSuffix, reqSuffix)
	require.Equal(t, http.StatusPartialContent, recSuffix.Code)
	assert.Equal(t, wav[len(wav)-5:], recSuffix.Body.Bytes())

	// Unsatisfiable range -> 416.
	recBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodGet, mediaURL, nil)
	reqBad.Header.Set("Range", "bytes=999-1000")
	handler.ServeHTTP(recBad, reqBad)
	assert.Equal(t, http.StatusRequestedRangeNotSatisfiable, recBad.Code)
}

func TestMediaRoute_TamperedExpiredOrDeletedIsNotFound(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	signer, err := recordingstore.NewTokenSigner(bytes.Repeat([]byte{0x7b}, 32), func() time.Time { return now })
	require.NoError(t, err)

	store := newMemEncryptedStore()
	tenant := shareddomain.NewTenantID()
	key := recordingstore.VoicemailMessageKey(tenant, uuid.New(), uuid.New())
	_, err = store.Put(context.Background(), tenant, key, bytes.NewReader([]byte("audio")), recordingstore.PutOptions{})
	require.NoError(t, err)

	authz := &mapNamespaceAuthz{allowed: map[string]bool{key.String(): true}}
	handler := recordingstore.NewMediaHandler(store, signer, map[string]recordingstore.NamespaceAuthorizer{"voicemail": authz}, nil)

	urlFn := recordingstore.SignedURLFunc(signer)
	mediaURL, _, err := urlFn(context.Background(), tenant, recordingstore.PlatformLocal, key, 2*time.Minute)
	require.NoError(t, err)

	// Tampered payload segment (middle byte) and tampered signature segment
	// (middle byte) are both deterministically refused with 404.
	tok, ok := strings.CutPrefix(mediaURL, recordingstore.MediaRoutePrefix)
	require.True(t, ok)
	payloadSeg, sigSeg, ok := strings.Cut(tok, ".")
	require.True(t, ok)

	flipMid := func(s string) string {
		b := []byte(s)
		idx := len(b) / 2
		if b[idx] == 'A' {
			b[idx] = 'B'
		} else {
			b[idx] = 'A'
		}
		return string(b)
	}
	for _, tampered := range []string{
		recordingstore.MediaRoutePrefix + flipMid(payloadSeg) + "." + sigSeg,
		recordingstore.MediaRoutePrefix + payloadSeg + "." + flipMid(sigSeg),
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tampered, nil))
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.NotContains(t, rec.Body.String(), key.String())
	}

	// Deleted message (authorizer denies) -> 404 immediately.
	authz.allowed[key.String()] = false
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, mediaURL, nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.NotContains(t, rec.Body.String(), key.String())

	// Expired token -> 404 even if authorizer allows.
	authz.allowed[key.String()] = true
	now = now.Add(3 * time.Minute)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, mediaURL, nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestMediaRoute_CorruptObjectStopsWithText(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	signer, err := recordingstore.NewTokenSigner(bytes.Repeat([]byte{0x7c}, 32), func() time.Time { return now })
	require.NoError(t, err)

	store := newMemEncryptedStore()
	tenant := shareddomain.NewTenantID()
	key := recordingstore.VoicemailMessageKey(tenant, uuid.New(), uuid.New())
	secretAudio := []byte("RIFF\x24\x00\x00\x00WAVEfmt sensitive-voicemail-plaintext")
	_, err = store.Put(context.Background(), tenant, key, bytes.NewReader(secretAudio), recordingstore.PutOptions{})
	require.NoError(t, err)
	store.corrupt[key.String()] = true

	authz := &mapNamespaceAuthz{allowed: map[string]bool{key.String(): true}}
	handler := recordingstore.NewMediaHandler(store, signer, map[string]recordingstore.NamespaceAuthorizer{"voicemail": authz}, nil)

	urlFn := recordingstore.SignedURLFunc(signer)
	mediaURL, _, err := urlFn(context.Background(), tenant, recordingstore.PlatformLocal, key, 5*time.Minute)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, mediaURL, nil))
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), recordingstore.CorruptAudioMessage)
	assert.NotContains(t, rec.Body.String(), "sensitive-voicemail-plaintext")
	assert.NotContains(t, rec.Body.String(), key.String())
	assert.NotContains(t, rec.Body.String(), "platform:local")
}

// streamingCorruptStore streams chunk 1 cleanly through envelope.Decrypt and
// corrupts a ciphertext byte inside chunk 2, exercising the post-header
// io.Copy abort path of MediaHandler.ServeHTTP.
type streamingCorruptStore struct {
	memEncryptedStore
	corruptOffset int
}

func (s *streamingCorruptStore) Get(_ context.Context, tenant shareddomain.TenantID, _ recordingstore.StoreRef, key recordingstore.Key, _ *recordingstore.ByteRange) (io.ReadCloser, recordingstore.Info, error) {
	raw, ok := s.blobs[key.String()]
	if !ok {
		return nil, recordingstore.Info{}, recordingstore.ErrNotFound
	}
	data := append([]byte(nil), raw...)
	if s.corruptOffset > 0 && s.corruptOffset < len(data) {
		data[s.corruptOffset] ^= 0xff
	}
	hdr, err := envelope.ParseHeader(data[:envelope.HeaderSize])
	if err != nil {
		return nil, recordingstore.Info{}, err
	}
	plainSize, err := envelope.PlaintextSize(int64(len(data)), hdr.ChunkSize)
	if err != nil {
		return nil, recordingstore.Info{}, err
	}
	pr, pw := io.Pipe()
	dek := s.deks[key.String()]
	go func() {
		_, _, derr := envelope.Decrypt(pw, bytes.NewReader(data), dek, tenant.String(), key.String())
		_ = pw.CloseWithError(derr)
	}()
	return pr, recordingstore.Info{Size: plainSize}, nil
}

func TestMediaRoute_MidStreamCorruptChunkStopsStream(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	signer, err := recordingstore.NewTokenSigner(bytes.Repeat([]byte{0x7d}, 32), func() time.Time { return now })
	require.NoError(t, err)

	// Two full chunks + tail (140 KiB total): chunk 1 passes the 64 KiB
	// probe, chunk 2 carries a distinct marker and has a flipped byte.
	chunkSize := int(envelope.DefaultChunkSize)
	chunk1 := bytes.Repeat([]byte{'A'}, chunkSize)
	chunk2Marker := []byte("CHUNK2-CORRUPT-MARKER-MUST-NOT-LEAK")
	chunk2 := append(append([]byte(nil), chunk2Marker...), bytes.Repeat([]byte{'B'}, chunkSize)...)
	plain := append(append([]byte(nil), chunk1...), chunk2...)

	store := &streamingCorruptStore{
		memEncryptedStore: *newMemEncryptedStore(),
		// Offset well inside chunk 2's ciphertext (after header + chunk 1 + GCM tag).
		corruptOffset: envelope.HeaderSize + chunkSize + envelope.TagSize + 100,
	}
	tenant := shareddomain.NewTenantID()
	key := recordingstore.VoicemailMessageKey(tenant, uuid.New(), uuid.New())
	_, err = store.Put(context.Background(), tenant, key, bytes.NewReader(plain), recordingstore.PutOptions{Size: int64(len(plain))})
	require.NoError(t, err)

	authz := &mapNamespaceAuthz{allowed: map[string]bool{key.String(): true}}
	handler := recordingstore.NewMediaHandler(store, signer, map[string]recordingstore.NamespaceAuthorizer{"voicemail": authz}, nil)

	urlFn := recordingstore.SignedURLFunc(signer)
	mediaURL, _, err := urlFn(context.Background(), tenant, recordingstore.PlatformLocal, key, 5*time.Minute)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, mediaURL, nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, fmt.Sprintf("%d", len(plain)), rec.Header().Get("Content-Length"))
	assert.Less(t, rec.Body.Len(), len(plain), "stream must abort before full Content-Length")
	assert.Equal(t, chunk1, rec.Body.Bytes(), "only verified chunk 1 plaintext may be written")
	assert.NotContains(t, rec.Body.Bytes(), chunk2Marker, "corrupt chunk 2 plaintext must never be released")
}
