// Package envelope implements streaming, ranged AES-256-GCM envelope
// encryption for recordingstore objects (pbx-voicemail task 2.1, design D13).
//
// Format v1:
//
//	header (45 bytes):
//	  magic      [4]byte   "ATSR"
//	  version    byte      1
//	  dekVersion uint32    big-endian
//	  salt       [32]byte  random per object
//	  chunkSize  uint32    big-endian (default 64 KiB)
//
//	chunks:
//	  AES-256-GCM(objectKey, nonce, plaintextChunk, AAD=header)
//	  nonce (12 bytes) = chunkIndex (11 bytes big-endian) | lastFlag (0x00 or 0x01)
//
// Per-object key: HKDF-SHA256(DEK, salt, "atsapbx-rec-v1|<tenant>|<key>").
// Empty plaintext encodes as one empty final chunk (lastFlag=0x01, 16-byte tag)
// so truncation of empty objects is also detected.
package envelope

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"atsap-api/internal/recordingstore"
)

const (
	// Magic identifies format v1 encrypted recording objects.
	Magic = "ATSR"
	// FormatVersion is the only supported envelope format version.
	FormatVersion byte = 1
	// HeaderSize is len(Magic) + 1 + 4 + 32 + 4 = 45 bytes.
	HeaderSize = 45
	// DefaultChunkSize is 64 KiB plaintext per chunk.
	DefaultChunkSize uint32 = 64 * 1024
	// MaxChunkSize bounds header chunk sizes to avoid unbounded allocations.
	MaxChunkSize uint32 = 4 * 1024 * 1024
	// DEKSize is the required tenant data-key length (AES-256).
	DEKSize = 32
	// SaltSize is the per-object HKDF salt length.
	SaltSize = 32
	// NonceSize is the AES-GCM nonce length (11-byte counter + 1-byte final flag).
	NonceSize = 12
	// TagSize is the AES-GCM authentication tag length.
	TagSize = 16

	lastChunkFlag byte = 0x01
)

// Header is the parsed 45-byte format v1 header.
type Header struct {
	DEKVersion uint32
	Salt       [SaltSize]byte
	ChunkSize  uint32
	Raw        [HeaderSize]byte
}

// NewHeader creates a format v1 header with a fresh random 32-byte salt.
func NewHeader(dekVersion, chunkSize uint32) (Header, error) {
	if chunkSize == 0 {
		chunkSize = DefaultChunkSize
	}
	if chunkSize > MaxChunkSize {
		return Header{}, fmt.Errorf("chunk size %d exceeds max %d: %w", chunkSize, MaxChunkSize, recordingstore.ErrRefused)
	}
	var h Header
	h.DEKVersion = dekVersion
	h.ChunkSize = chunkSize
	if _, err := rand.Read(h.Salt[:]); err != nil {
		return Header{}, fmt.Errorf("generate object salt: %w", err)
	}
	copy(h.Raw[0:4], Magic)
	h.Raw[4] = FormatVersion
	binary.BigEndian.PutUint32(h.Raw[5:9], h.DEKVersion)
	copy(h.Raw[9:41], h.Salt[:])
	binary.BigEndian.PutUint32(h.Raw[41:45], h.ChunkSize)
	return h, nil
}

// ParseHeader validates and decodes a 45-byte format v1 header.
func ParseHeader(raw []byte) (Header, error) {
	if len(raw) != HeaderSize {
		return Header{}, fmt.Errorf("invalid header length %d: %w", len(raw), recordingstore.ErrCorrupt)
	}
	if string(raw[0:4]) != Magic {
		return Header{}, fmt.Errorf("invalid magic: %w", recordingstore.ErrCorrupt)
	}
	if raw[4] != FormatVersion {
		return Header{}, fmt.Errorf("unsupported version %d: %w", raw[4], recordingstore.ErrCorrupt)
	}
	chunkSize := binary.BigEndian.Uint32(raw[41:45])
	if chunkSize == 0 || chunkSize > MaxChunkSize {
		return Header{}, fmt.Errorf("invalid chunk size %d: %w", chunkSize, recordingstore.ErrCorrupt)
	}
	var h Header
	h.DEKVersion = binary.BigEndian.Uint32(raw[5:9])
	copy(h.Salt[:], raw[9:41])
	h.ChunkSize = chunkSize
	copy(h.Raw[:], raw)
	return h, nil
}

// DeriveObjectKey derives the 32-byte AES-256 object key from dek, salt,
// tenant ID, and object key path using HKDF-SHA256.
func DeriveObjectKey(dek []byte, salt [SaltSize]byte, tenantID, keyPath string) ([]byte, error) {
	if len(dek) != DEKSize {
		return nil, fmt.Errorf("invalid DEK length %d: %w", len(dek), recordingstore.ErrRefused)
	}
	info := "atsapbx-rec-v1|" + tenantID + "|" + keyPath
	return hkdf.Key(sha256.New, dek, salt[:], info, DEKSize)
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func makeNonce(chunkIndex uint64, final bool) [NonceSize]byte {
	var nonce [NonceSize]byte
	// 11-byte big-endian counter (bytes 0..10); byte 11 is last-chunk flag.
	binary.BigEndian.PutUint64(nonce[3:11], chunkIndex)
	if final {
		nonce[11] = lastChunkFlag
	}
	return nonce
}

// Encrypt writes a format v1 encrypted stream of r to w and returns the
// plaintext byte count and ciphertext byte count written.
func Encrypt(w io.Writer, h Header, dek []byte, tenantID, keyPath string, r io.Reader) (plainBytes, cipherBytes int64, err error) {
	objKey, err := DeriveObjectKey(dek, h.Salt, tenantID, keyPath)
	if err != nil {
		return 0, 0, err
	}
	aead, err := newAEAD(objKey)
	if err != nil {
		return 0, 0, err
	}
	if _, err := w.Write(h.Raw[:]); err != nil {
		return 0, 0, err
	}
	cipherBytes = int64(HeaderSize)

	buf := make([]byte, h.ChunkSize)
	dst := make([]byte, 0, int(h.ChunkSize)+TagSize)

	var (
		idx   uint64
		eof   bool
		carry []byte
	)
	readFullChunk := func() (int, bool, error) {
		if len(carry) > 0 {
			n := copy(buf, carry)
			carry = carry[n:]
			if len(carry) == 0 {
				carry = nil
			}
			return n, eof, nil
		}
		if eof {
			return 0, true, nil
		}
		n, rerr := io.ReadFull(r, buf)
		switch {
		case rerr == nil:
			return n, false, nil
		case errors.Is(rerr, io.EOF), errors.Is(rerr, io.ErrUnexpectedEOF):
			eof = true
			return n, true, nil
		default:
			return 0, false, rerr
		}
	}

	// Read one chunk ahead so we know whether the current chunk is final.
	n, isEOF, rerr := readFullChunk()
	if rerr != nil {
		return 0, 0, rerr
	}
	for {
		var nextBuf []byte
		nextN := 0
		final := isEOF
		if !isEOF {
			next := make([]byte, h.ChunkSize)
			nn, nrerr := io.ReadFull(r, next)
			switch {
			case nrerr == nil:
				nextBuf = next[:nn]
				nextN = nn
			case errors.Is(nrerr, io.EOF):
				eof = true
				final = true
			case errors.Is(nrerr, io.ErrUnexpectedEOF):
				eof = true
				nextBuf = next[:nn]
				nextN = nn
			default:
				return 0, 0, nrerr
			}
		}

		nonce := makeNonce(idx, final)
		dst = aead.Seal(dst[:0], nonce[:], buf[:n], h.Raw[:])
		if _, err := w.Write(dst); err != nil {
			return 0, 0, err
		}
		plainBytes += int64(n)
		cipherBytes += int64(len(dst))
		idx++

		if final {
			break
		}
		n = copy(buf, nextBuf[:nextN])
		isEOF = eof
	}
	return plainBytes, cipherBytes, nil
}

// Decrypt verifies and decrypts a complete format v1 stream from r into w.
// No plaintext chunk is written to w until its GCM tag verifies.
func Decrypt(w io.Writer, r io.Reader, dek []byte, tenantID, keyPath string) (Header, int64, error) {
	var rawHeader [HeaderSize]byte
	if _, err := io.ReadFull(r, rawHeader[:]); err != nil {
		return Header{}, 0, fmt.Errorf("read header: %w", recordingstore.ErrCorrupt)
	}
	h, err := ParseHeader(rawHeader[:])
	if err != nil {
		return Header{}, 0, err
	}
	objKey, err := DeriveObjectKey(dek, h.Salt, tenantID, keyPath)
	if err != nil {
		return Header{}, 0, err
	}
	aead, err := newAEAD(objKey)
	if err != nil {
		return Header{}, 0, err
	}

	fullCipherChunk := int(h.ChunkSize) + TagSize
	ctBuf := make([]byte, fullCipherChunk)
	var plainBuf []byte
	var (
		idx   uint64
		total int64
	)

	// Read one chunk ahead to know which chunk is final.
	n, rerr := io.ReadFull(r, ctBuf)
	if rerr != nil && !errors.Is(rerr, io.ErrUnexpectedEOF) {
		// Empty body after header is truncated (missing empty final chunk).
		return Header{}, 0, fmt.Errorf("missing final chunk: %w", recordingstore.ErrCorrupt)
	}
	isEOF := errors.Is(rerr, io.ErrUnexpectedEOF)
	for {
		var nextBuf []byte
		final := isEOF
		if !isEOF {
			next := make([]byte, fullCipherChunk)
			nn, nrerr := io.ReadFull(r, next)
			switch {
			case nrerr == nil:
				nextBuf = next[:nn]
			case errors.Is(nrerr, io.EOF):
				final = true
			case errors.Is(nrerr, io.ErrUnexpectedEOF):
				nextBuf = next[:nn]
			default:
				return Header{}, 0, nrerr
			}
		}
		if n < TagSize {
			return Header{}, 0, fmt.Errorf("truncated chunk %d: %w", idx, recordingstore.ErrCorrupt)
		}
		nonce := makeNonce(idx, final)
		plainBuf, err = aead.Open(plainBuf[:0], nonce[:], ctBuf[:n], h.Raw[:])
		if err != nil {
			return Header{}, 0, fmt.Errorf("authenticate chunk %d: %w", idx, recordingstore.ErrCorrupt)
		}
		if len(plainBuf) > 0 {
			if _, err := w.Write(plainBuf); err != nil {
				return Header{}, 0, err
			}
			total += int64(len(plainBuf))
		}
		idx++
		if final {
			break
		}
		n = copy(ctBuf, nextBuf)
		isEOF = len(nextBuf) < fullCipherChunk
	}
	return h, total, nil
}

// DecryptRange decrypts a plaintext byte range from a format v1 ciphertext
// object accessed via io.ReaderAt (e.g. local file or S3 ranged GET). It
// authenticates every touched chunk before releasing any bytes of that chunk.
func DecryptRange(ct io.ReaderAt, cipherSize int64, dek []byte, tenantID, keyPath string, rng *recordingstore.ByteRange) ([]byte, int64, error) {
	if cipherSize < HeaderSize+TagSize {
		return nil, 0, fmt.Errorf("ciphertext too short (%d bytes): %w", cipherSize, recordingstore.ErrCorrupt)
	}
	var rawHeader [HeaderSize]byte
	if _, err := ct.ReadAt(rawHeader[:], 0); err != nil {
		return nil, 0, fmt.Errorf("read header: %w", recordingstore.ErrCorrupt)
	}
	h, err := ParseHeader(rawHeader[:])
	if err != nil {
		return nil, 0, err
	}
	plainSize, numChunks, err := cipherLayout(cipherSize, h.ChunkSize)
	if err != nil {
		return nil, 0, err
	}
	start := int64(0)
	end := plainSize
	if rng != nil {
		if rng.Offset < 0 || rng.Offset > plainSize {
			return nil, 0, fmt.Errorf("range offset %d out of bounds for size %d: %w", rng.Offset, plainSize, recordingstore.ErrRefused)
		}
		start = rng.Offset
		if rng.Length > 0 && start+rng.Length < end {
			end = start + rng.Length
		}
	}
	if start == end && plainSize == 0 {
		// Still authenticate the empty final chunk so tampering is caught.
		if _, err := readAndOpenChunk(ct, h, cipherSize, 0, 1, dek, tenantID, keyPath); err != nil {
			return nil, 0, err
		}
		return []byte{}, 0, nil
	}
	if start == end {
		return []byte{}, 0, nil
	}

	chunkSize := int64(h.ChunkSize)
	firstChunk := uint64(start / chunkSize)    //nolint:gosec // start >= 0
	lastChunk := uint64((end - 1) / chunkSize) //nolint:gosec // end > start >= 0
	out := make([]byte, 0, end-start)
	for idx := firstChunk; idx <= lastChunk; idx++ {
		plain, err := readAndOpenChunk(ct, h, cipherSize, idx, numChunks, dek, tenantID, keyPath)
		if err != nil {
			return nil, 0, err
		}
		cStart := int64(idx) * chunkSize //nolint:gosec // bounded by file size
		lo := max(start-cStart, 0)
		hi := min(end-cStart, int64(len(plain)))
		out = append(out, plain[lo:hi]...)
	}
	return out, plainSize, nil
}

// PlaintextSize computes the plaintext byte length of a format v1 ciphertext
// object of size cipherSize using chunkSize.
func PlaintextSize(cipherSize int64, chunkSize uint32) (int64, error) {
	if chunkSize == 0 || chunkSize > MaxChunkSize {
		return 0, fmt.Errorf("invalid chunk size %d: %w", chunkSize, recordingstore.ErrCorrupt)
	}
	plainSize, _, err := cipherLayout(cipherSize, chunkSize)
	return plainSize, err
}

func cipherLayout(cipherSize int64, chunkSize uint32) (plainSize int64, numChunks uint64, err error) {
	body := cipherSize - HeaderSize
	if body < TagSize {
		return 0, 0, fmt.Errorf("truncated body: %w", recordingstore.ErrCorrupt)
	}
	fullCipherChunk := int64(chunkSize) + TagSize
	numChunks = uint64((body + fullCipherChunk - 1) / fullCipherChunk) //nolint:gosec // body >= TagSize
	plainSize = body - int64(numChunks)*TagSize                        //nolint:gosec // bounded by cipherSize
	if plainSize < 0 {
		return 0, 0, fmt.Errorf("invalid ciphertext size: %w", recordingstore.ErrCorrupt)
	}
	return plainSize, numChunks, nil
}

func readAndOpenChunk(ct io.ReaderAt, h Header, cipherSize int64, idx, numChunks uint64, dek []byte, tenantID, keyPath string) ([]byte, error) {
	objKey, err := DeriveObjectKey(dek, h.Salt, tenantID, keyPath)
	if err != nil {
		return nil, err
	}
	aead, err := newAEAD(objKey)
	if err != nil {
		return nil, err
	}
	fullCipherChunk := int64(h.ChunkSize) + TagSize
	offset := int64(HeaderSize) + int64(idx)*fullCipherChunk //nolint:gosec // bounded by cipherSize
	size := min(fullCipherChunk, cipherSize-offset)
	if size < TagSize {
		return nil, fmt.Errorf("truncated chunk %d: %w", idx, recordingstore.ErrCorrupt)
	}
	buf := make([]byte, size)
	if _, err := ct.ReadAt(buf, offset); err != nil {
		return nil, fmt.Errorf("read chunk %d: %w", idx, recordingstore.ErrCorrupt)
	}
	final := idx == numChunks-1
	nonce := makeNonce(idx, final)
	plain, err := aead.Open(nil, nonce[:], buf, h.Raw[:])
	if err != nil {
		return nil, fmt.Errorf("authenticate chunk %d: %w", idx, recordingstore.ErrCorrupt)
	}
	return plain, nil
}
