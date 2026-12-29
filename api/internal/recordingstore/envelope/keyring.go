package envelope

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"atsap-api/internal/recordingstore"
)

// KeyWrapper wraps and unwraps per-tenant data keys (DEKs) under the
// platform key-encryption key (KEK) keyring (design D13).
type KeyWrapper interface {
	CurrentID() string
	HasID(kekID string) bool
	Wrap(tenantID string, version uint32, dek []byte) (kekID string, wrapped []byte, err error)
	Unwrap(kekID, tenantID string, version uint32, wrapped []byte) (dek []byte, err error)
}

// LocalKeyring holds the current KEK and an optional previous KEK for
// zero-downtime platform key rotation (design D13).
type LocalKeyring struct {
	currentID string
	current   [DEKSize]byte
	prevID    string
	prev      [DEKSize]byte
	hasPrev   bool
}

var _ KeyWrapper = (*LocalKeyring)(nil)

// NewLocalKeyring builds a keyring from a current key and optional previous
// key. Errors never contain key material.
func NewLocalKeyring(currentID string, currentKey []byte, prevID string, prevKey []byte) (*LocalKeyring, error) {
	currentID = strings.TrimSpace(currentID)
	if currentID == "" {
		return nil, fmt.Errorf("ATSAPBX_STORAGE_KEK_ID is required: %w", recordingstore.ErrRefused)
	}
	if len(currentKey) != DEKSize {
		return nil, fmt.Errorf("ATSAPBX_STORAGE_KEK must be %d bytes: %w", DEKSize, recordingstore.ErrRefused)
	}
	kr := &LocalKeyring{currentID: currentID}
	copy(kr.current[:], currentKey)

	prevID = strings.TrimSpace(prevID)
	if prevID != "" || len(prevKey) > 0 {
		if prevID == "" || len(prevKey) != DEKSize {
			return nil, fmt.Errorf("ATSAPBX_STORAGE_KEK_PREVIOUS and ATSAPBX_STORAGE_KEK_PREVIOUS_ID must both be set (%d bytes): %w", DEKSize, recordingstore.ErrRefused)
		}
		if prevID == currentID {
			return nil, fmt.Errorf("ATSAPBX_STORAGE_KEK_PREVIOUS_ID must differ from current id %q: %w", currentID, recordingstore.ErrRefused)
		}
		kr.prevID = prevID
		copy(kr.prev[:], prevKey)
		kr.hasPrev = true
	}
	return kr, nil
}

// LoadKeyringFromEnv reads ATSAPBX_STORAGE_KEK/_KEK_ID and optional
// ATSAPBX_STORAGE_KEK_PREVIOUS/_KEK_PREVIOUS_ID from getenv.
func LoadKeyringFromEnv(getenv func(string) string) (*LocalKeyring, error) {
	curID := getenv("ATSAPBX_STORAGE_KEK_ID")
	curRaw := getenv("ATSAPBX_STORAGE_KEK")
	if strings.TrimSpace(curRaw) == "" {
		return nil, fmt.Errorf("ATSAPBX_STORAGE_KEK is required: %w", recordingstore.ErrRefused)
	}
	curKey, err := base64.StdEncoding.DecodeString(strings.TrimSpace(curRaw))
	if err != nil {
		return nil, fmt.Errorf("ATSAPBX_STORAGE_KEK is not valid base64: %w", recordingstore.ErrRefused)
	}

	prevID := getenv("ATSAPBX_STORAGE_KEK_PREVIOUS_ID")
	prevRaw := strings.TrimSpace(getenv("ATSAPBX_STORAGE_KEK_PREVIOUS"))
	var prevKey []byte
	if prevRaw != "" {
		prevKey, err = base64.StdEncoding.DecodeString(prevRaw)
		if err != nil {
			return nil, fmt.Errorf("ATSAPBX_STORAGE_KEK_PREVIOUS is not valid base64: %w", recordingstore.ErrRefused)
		}
	}
	return NewLocalKeyring(curID, curKey, prevID, prevKey)
}

// CurrentID returns the active KEK identifier used for all new wraps.
func (kr *LocalKeyring) CurrentID() string { return kr.currentID }

// HasID reports whether kekID is present in the keyring.
func (kr *LocalKeyring) HasID(kekID string) bool {
	return kekID == kr.currentID || (kr.hasPrev && kekID == kr.prevID)
}

func dekAAD(tenantID string, version uint32) []byte {
	return []byte("atsapbx-dek-v1|" + tenantID + "|" + strconv.FormatUint(uint64(version), 10))
}

// Wrap encrypts dek with the current KEK, binding tenantID and version in AAD.
// Wire format: nonce (12 B) | AES-256-GCM ciphertext+tag.
func (kr *LocalKeyring) Wrap(tenantID string, version uint32, dek []byte) (string, []byte, error) {
	if len(dek) != DEKSize {
		return "", nil, fmt.Errorf("invalid DEK length %d: %w", len(dek), recordingstore.ErrRefused)
	}
	aead, err := newAEAD(kr.current[:])
	if err != nil {
		return "", nil, err
	}
	nonce := make([]byte, NonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return "", nil, fmt.Errorf("generate wrap nonce: %w", err)
	}
	out := make([]byte, NonceSize, NonceSize+len(dek)+TagSize)
	copy(out, nonce)
	out = aead.Seal(out, nonce, dek, dekAAD(tenantID, version))
	return kr.currentID, out, nil
}

// Unwrap decrypts a wrapped DEK using the KEK identified by kekID.
func (kr *LocalKeyring) Unwrap(kekID, tenantID string, version uint32, wrapped []byte) ([]byte, error) {
	var key []byte
	switch {
	case kekID == kr.currentID:
		key = kr.current[:]
	case kr.hasPrev && kekID == kr.prevID:
		key = kr.prev[:]
	default:
		return nil, fmt.Errorf("unknown kek_id %q: %w", kekID, recordingstore.ErrRefused)
	}
	if len(wrapped) < NonceSize+TagSize {
		return nil, fmt.Errorf("wrapped DEK too short: %w", recordingstore.ErrCorrupt)
	}
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	dek, err := aead.Open(nil, wrapped[:NonceSize], wrapped[NonceSize:], dekAAD(tenantID, version))
	if err != nil {
		return nil, fmt.Errorf("unwrap DEK failed: %w", recordingstore.ErrCorrupt)
	}
	if len(dek) != DEKSize {
		return nil, errors.New("unwrapped DEK has unexpected length")
	}
	return dek, nil
}
