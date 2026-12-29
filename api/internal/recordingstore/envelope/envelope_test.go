package envelope_test

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/envelope"
)

func randomKey(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, envelope.DEKSize)
	_, err := rand.Read(k)
	require.NoError(t, err)
	return k
}

func TestEnvelope_RoundTripSizes(t *testing.T) {
	dek := randomKey(t)
	chunk := int(envelope.DefaultChunkSize)
	sizes := []int{0, 1, chunk - 1, chunk, chunk + 1, 10 * 1024 * 1024}

	for _, sz := range sizes {
		t.Run("size", func(t *testing.T) {
			plain := make([]byte, sz)
			if sz > 0 {
				_, err := rand.Read(plain)
				require.NoError(t, err)
			}
			hdr, err := envelope.NewHeader(1, envelope.DefaultChunkSize)
			require.NoError(t, err)

			var ct bytes.Buffer
			pn, _, err := envelope.Encrypt(&ct, hdr, dek, "tenant-a", "tenant-a/voicemail/m1/msg1", bytes.NewReader(plain))
			require.NoError(t, err)
			assert.Equal(t, int64(sz), pn)
			assert.Equal(t, envelope.Magic, string(ct.Bytes()[:4]))

			var out bytes.Buffer
			gotHdr, dn, err := envelope.Decrypt(&out, bytes.NewReader(ct.Bytes()), dek, "tenant-a", "tenant-a/voicemail/m1/msg1")
			require.NoError(t, err)
			assert.Equal(t, hdr.DEKVersion, gotHdr.DEKVersion)
			assert.Equal(t, int64(sz), dn)
			if sz == 0 {
				assert.Empty(t, out.Bytes())
			} else {
				assert.Equal(t, plain, out.Bytes())
			}
		})
	}
}

func TestEnvelope_RangedDecrypt(t *testing.T) {
	dek := randomKey(t)
	const chunk uint32 = 16
	plain := []byte("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")

	hdr, err := envelope.NewHeader(3, chunk)
	require.NoError(t, err)
	var ct bytes.Buffer
	_, cn, err := envelope.Encrypt(&ct, hdr, dek, "t1", "t1/voicemail/m/1", bytes.NewReader(plain))
	require.NoError(t, err)
	ra := bytes.NewReader(ct.Bytes())

	ranges := []struct {
		name string
		rng  *recordingstore.ByteRange
		want []byte
	}{
		{"nil full", nil, plain},
		{"head", &recordingstore.ByteRange{Offset: 0, Length: 5}, plain[0:5]},
		{"cross chunk", &recordingstore.ByteRange{Offset: 12, Length: 25}, plain[12:37]},
		{"tail open", &recordingstore.ByteRange{Offset: 55, Length: 0}, plain[55:]},
		{"single last byte", &recordingstore.ByteRange{Offset: int64(len(plain) - 1), Length: 1}, plain[len(plain)-1:]},
		{"zero length inside", &recordingstore.ByteRange{Offset: 10, Length: 0}, plain[10:]},
	}
	for _, tc := range ranges {
		t.Run(tc.name, func(t *testing.T) {
			got, total, err := envelope.DecryptRange(ra, cn, dek, "t1", "t1/voicemail/m/1", tc.rng)
			require.NoError(t, err)
			assert.Equal(t, int64(len(plain)), total)
			assert.Equal(t, tc.want, got)
		})
	}

	// Out of bounds range is refused.
	_, _, err = envelope.DecryptRange(ra, cn, dek, "t1", "t1/voicemail/m/1", &recordingstore.ByteRange{Offset: 999, Length: 1})
	require.ErrorIs(t, err, recordingstore.ErrRefused)

	// Empty object ranged decrypt succeeds and detects tampering.
	var emptyCT bytes.Buffer
	_, ecn, err := envelope.Encrypt(&emptyCT, hdr, dek, "t1", "t1/voicemail/m/empty", bytes.NewReader(nil))
	require.NoError(t, err)
	got, total, err := envelope.DecryptRange(bytes.NewReader(emptyCT.Bytes()), ecn, dek, "t1", "t1/voicemail/m/empty", &recordingstore.ByteRange{Offset: 0, Length: 0})
	require.NoError(t, err)
	assert.Equal(t, int64(0), total)
	assert.Empty(t, got)
	badEmpty := append([]byte(nil), emptyCT.Bytes()...)
	badEmpty[len(badEmpty)-1] ^= 0xff
	_, _, err = envelope.DecryptRange(bytes.NewReader(badEmpty), ecn, dek, "t1", "t1/voicemail/m/empty", &recordingstore.ByteRange{Offset: 0, Length: 0})
	require.ErrorIs(t, err, recordingstore.ErrCorrupt)
}

func TestEnvelope_TamperTruncationReorderAndMove(t *testing.T) {
	dek := randomKey(t)
	const chunk uint32 = 16
	plain := bytes.Repeat([]byte("A"), 40) // 3 chunks: 16, 16, 8

	hdr, err := envelope.NewHeader(1, chunk)
	require.NoError(t, err)
	var ct bytes.Buffer
	_, _, err = envelope.Encrypt(&ct, hdr, dek, "t1", "t1/voicemail/m/1", bytes.NewReader(plain))
	require.NoError(t, err)
	orig := ct.Bytes()

	// Bit flip in header, salt, chunk size, ciphertext, and tag.
	for _, pos := range []int{0, 4, 6, 15, 42, envelope.HeaderSize + 1, len(orig) - 1} {
		corrupt := append([]byte(nil), orig...)
		corrupt[pos] ^= 0x01
		var out bytes.Buffer
		_, _, err := envelope.Decrypt(&out, bytes.NewReader(corrupt), dek, "t1", "t1/voicemail/m/1")
		require.ErrorIs(t, err, recordingstore.ErrCorrupt, "pos %d", pos)
	}

	// Truncation (dropped final chunk, chopped header, mid-chunk).
	for _, cut := range []int{10, envelope.HeaderSize, envelope.HeaderSize + int(chunk) + envelope.TagSize, len(orig) - 1} {
		var out bytes.Buffer
		_, _, err := envelope.Decrypt(&out, bytes.NewReader(orig[:cut]), dek, "t1", "t1/voicemail/m/1")
		require.ErrorIs(t, err, recordingstore.ErrCorrupt, "cut %d", cut)
	}

	// Reorder chunks 0 and 1.
	reordered := append([]byte(nil), orig...)
	cLen := int(chunk) + envelope.TagSize
	c0 := append([]byte(nil), reordered[envelope.HeaderSize:envelope.HeaderSize+cLen]...)
	c1 := append([]byte(nil), reordered[envelope.HeaderSize+cLen:envelope.HeaderSize+2*cLen]...)
	copy(reordered[envelope.HeaderSize:], c1)
	copy(reordered[envelope.HeaderSize+cLen:], c0)
	var out bytes.Buffer
	_, _, err = envelope.Decrypt(&out, bytes.NewReader(reordered), dek, "t1", "t1/voicemail/m/1")
	require.ErrorIs(t, err, recordingstore.ErrCorrupt)

	// Moved to another tenant or key path.
	_, _, err = envelope.Decrypt(&bytes.Buffer{}, bytes.NewReader(orig), dek, "t2", "t1/voicemail/m/1")
	require.ErrorIs(t, err, recordingstore.ErrCorrupt)
	_, _, err = envelope.Decrypt(&bytes.Buffer{}, bytes.NewReader(orig), dek, "t1", "t1/voicemail/m/2")
	require.ErrorIs(t, err, recordingstore.ErrCorrupt)

	// Trailing garbage.
	withTail := append(append([]byte(nil), orig...), 0x42)
	_, _, err = envelope.Decrypt(&bytes.Buffer{}, bytes.NewReader(withTail), dek, "t1", "t1/voicemail/m/1")
	require.ErrorIs(t, err, recordingstore.ErrCorrupt)
}

func TestLocalKeyring_WrapUnwrapAndEnvValidation(t *testing.T) {
	kA := randomKey(t)
	kB := randomKey(t)
	dek := randomKey(t)

	krA, err := envelope.NewLocalKeyring("kek-a", kA, "", nil)
	require.NoError(t, err)
	assert.Equal(t, "kek-a", krA.CurrentID())
	assert.True(t, krA.HasID("kek-a"))
	assert.False(t, krA.HasID("kek-b"))

	idA, wrappedA, err := krA.Wrap("t1", 1, dek)
	require.NoError(t, err)
	assert.Equal(t, "kek-a", idA)

	// Rotation window: B current, A previous.
	krBA, err := envelope.NewLocalKeyring("kek-b", kB, "kek-a", kA)
	require.NoError(t, err)
	got, err := krBA.Unwrap(idA, "t1", 1, wrappedA)
	require.NoError(t, err)
	assert.Equal(t, dek, got)

	// Wrong tenant or version AAD fails.
	_, err = krBA.Unwrap(idA, "t2", 1, wrappedA)
	require.ErrorIs(t, err, recordingstore.ErrCorrupt)
	_, err = krBA.Unwrap(idA, "t1", 2, wrappedA)
	require.ErrorIs(t, err, recordingstore.ErrCorrupt)

	// Unknown kek_id refused.
	_, err = krA.Unwrap("kek-z", "t1", 1, wrappedA)
	require.ErrorIs(t, err, recordingstore.ErrRefused)

	// Env validation never leaks key material.
	b64B := base64.StdEncoding.EncodeToString(kB)
	env := map[string]string{
		"ATSAPBX_STORAGE_KEK_ID": "kek-b",
		"ATSAPBX_STORAGE_KEK":    b64B,
	}
	loaded, err := envelope.LoadKeyringFromEnv(func(k string) string { return env[k] })
	require.NoError(t, err)
	assert.Equal(t, "kek-b", loaded.CurrentID())

	for _, badEnv := range []map[string]string{
		{"ATSAPBX_STORAGE_KEK_ID": "kek-b"},
		{"ATSAPBX_STORAGE_KEK_ID": "kek-b", "ATSAPBX_STORAGE_KEK": "not-base64!!!"},
		{"ATSAPBX_STORAGE_KEK_ID": "kek-b", "ATSAPBX_STORAGE_KEK": base64.StdEncoding.EncodeToString([]byte("short"))},
		{"ATSAPBX_STORAGE_KEK_ID": "kek-b", "ATSAPBX_STORAGE_KEK": b64B, "ATSAPBX_STORAGE_KEK_PREVIOUS_ID": "kek-a"},
		{"ATSAPBX_STORAGE_KEK_ID": "kek-b", "ATSAPBX_STORAGE_KEK": b64B, "ATSAPBX_STORAGE_KEK_PREVIOUS_ID": "kek-a", "ATSAPBX_STORAGE_KEK_PREVIOUS": "not-base64!!!"},
		{"ATSAPBX_STORAGE_KEK_ID": "kek-b", "ATSAPBX_STORAGE_KEK": b64B, "ATSAPBX_STORAGE_KEK_PREVIOUS_ID": "kek-b", "ATSAPBX_STORAGE_KEK_PREVIOUS": base64.StdEncoding.EncodeToString(kA)},
	} {
		_, err := envelope.LoadKeyringFromEnv(func(k string) string { return badEnv[k] })
		require.ErrorIs(t, err, recordingstore.ErrRefused)
		assert.NotContains(t, err.Error(), b64B)
	}

	_, err = krA.Unwrap("kek-a", "t1", 1, []byte("short"))
	require.ErrorIs(t, err, recordingstore.ErrCorrupt)
	_, _, err = krA.Wrap("t1", 1, []byte("short"))
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	_, err = envelope.NewHeader(1, envelope.MaxChunkSize+1)
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	_, err = envelope.DeriveObjectKey([]byte("short"), [envelope.SaltSize]byte{}, "t1", "k")
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	_, err = envelope.ParseHeader([]byte("short"))
	require.ErrorIs(t, err, recordingstore.ErrCorrupt)
	_, err = envelope.PlaintextSize(envelope.HeaderSize+envelope.TagSize, 0)
	require.ErrorIs(t, err, recordingstore.ErrCorrupt)
	ps, err := envelope.PlaintextSize(envelope.HeaderSize+envelope.TagSize, envelope.DefaultChunkSize)
	require.NoError(t, err)
	assert.Equal(t, int64(0), ps)
}

func FuzzParseHeader(f *testing.F) {
	hdr, err := envelope.NewHeader(1, envelope.DefaultChunkSize)
	if err == nil {
		f.Add(hdr.Raw[:])
	}
	f.Add([]byte("short"))
	f.Add(make([]byte, envelope.HeaderSize))
	f.Fuzz(func(_ *testing.T, data []byte) {
		_, _ = envelope.ParseHeader(data)
	})
}
