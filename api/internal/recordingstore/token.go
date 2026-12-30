package recordingstore

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	shareddomain "atsap-api/internal/shared/domain"
)

// MaxMediaTokenTTL is the longest lifetime permitted for a signed media
// playback token (pbx-voicemail design D5).
const MaxMediaTokenTTL = 5 * time.Minute

// Signed media token errors.
var (
	ErrTokenInvalid = errors.New("media token is invalid")
	ErrTokenExpired = errors.New("media token has expired")
)

// MediaTokenClaims are the verified, decrypted claims of a /media/rec token.
type MediaTokenClaims struct {
	TenantID  shareddomain.TenantID
	Ref       StoreRef
	Key       Key
	ExpiresAt time.Time
}

const mediaTokenPurpose = "browser-media"

type tokenPayload struct {
	Purpose string `json:"p"`
	Tenant  string `json:"t"`
	Ref     string `json:"r"`
	Key     string `json:"k"`
	Exp     int64  `json:"e"`
	Nonce   []byte `json:"n"`
}

// TokenSigner seals and signs short-lived opaque playback tokens for
// /media/rec/{token} using AES-256-GCM and HMAC-SHA256 (stdlib only, D5).
type TokenSigner struct {
	encKey [32]byte
	macKey [32]byte
	now    func() time.Time
}

// NewTokenSigner constructs a signer from secret (at least 32 bytes).
// Separate encryption and MAC keys are derived via SHA-256 domain tags.
func NewTokenSigner(secret []byte, now func() time.Time) (*TokenSigner, error) {
	if len(secret) < 32 {
		return nil, fmt.Errorf("media signing key must be at least 32 bytes: %w", ErrRefused)
	}
	if now == nil {
		now = time.Now
	}
	s := &TokenSigner{now: now}
	s.encKey = deriveSubkey(secret, "atsapbx-media-token-enc-v1")
	s.macKey = deriveSubkey(secret, "atsapbx-media-token-mac-v1")
	return s, nil
}

func deriveSubkey(secret []byte, label string) [32]byte {
	h := sha256.New()
	_, _ = h.Write([]byte(label))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(secret)
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// Sign mints an opaque token for exactly one recording, expiring in ttl
// (clamped to MaxMediaTokenTTL).
func (s *TokenSigner) Sign(tenant shareddomain.TenantID, ref StoreRef, key Key, ttl time.Duration) (string, time.Time, error) {
	if tenant.IsZero() || key.IsZero() || key.TenantID() != tenant {
		return "", time.Time{}, fmt.Errorf("invalid token target: %w", ErrRefused)
	}
	if ttl <= 0 {
		return "", time.Time{}, fmt.Errorf("token ttl must be positive: %w", ErrRefused)
	}
	if ttl > MaxMediaTokenTTL {
		ttl = MaxMediaTokenTTL
	}
	exp := s.now().Add(ttl).UTC()
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return "", time.Time{}, fmt.Errorf("generate token nonce: %w", err)
	}
	raw, err := json.Marshal(tokenPayload{
		Purpose: mediaTokenPurpose,
		Tenant:  tenant.String(),
		Ref:     ref.String(),
		Key:     key.String(),
		Exp:     exp.Unix(),
		Nonce:   nonce,
	})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("encode token payload: %w", err)
	}
	block, err := aes.NewCipher(s.encKey[:])
	if err != nil {
		return "", time.Time{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", time.Time{}, err
	}
	sealed := gcm.Seal(nonce, nonce, raw, nil)
	encoded := base64.RawURLEncoding.EncodeToString(sealed)
	mac := hmac.New(sha256.New, s.macKey[:])
	_, _ = mac.Write([]byte(encoded))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return encoded + "." + sig, exp, nil
}

// Verify checks the canonical HMAC in constant time (preventing base64
// padding-bit malleability), decrypts the opaque payload, verifies the
// purpose claim and expiry, and reconstructs the typed MediaTokenClaims.
func (s *TokenSigner) Verify(token string) (MediaTokenClaims, error) {
	encoded, sigB64, ok := strings.Cut(token, ".")
	if !ok || encoded == "" || sigB64 == "" || strings.Contains(sigB64, ".") {
		return MediaTokenClaims{}, ErrTokenInvalid
	}
	mac := hmac.New(sha256.New, s.macKey[:])
	_, _ = mac.Write([]byte(encoded))
	expectedSigB64 := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sigB64), []byte(expectedSigB64)) {
		return MediaTokenClaims{}, ErrTokenInvalid
	}
	sealed, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(sealed) < 12+16 {
		return MediaTokenClaims{}, ErrTokenInvalid
	}
	block, err := aes.NewCipher(s.encKey[:])
	if err != nil {
		return MediaTokenClaims{}, ErrTokenInvalid
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return MediaTokenClaims{}, ErrTokenInvalid
	}
	plain, err := gcm.Open(nil, sealed[:12], sealed[12:], nil)
	if err != nil {
		return MediaTokenClaims{}, ErrTokenInvalid
	}
	var p tokenPayload
	if err := json.Unmarshal(plain, &p); err != nil {
		return MediaTokenClaims{}, ErrTokenInvalid
	}
	if p.Purpose != mediaTokenPurpose {
		return MediaTokenClaims{}, ErrTokenInvalid
	}
	if s.now().Unix() > p.Exp {
		return MediaTokenClaims{}, ErrTokenExpired
	}
	tenant, err := shareddomain.ParseTenantID(p.Tenant)
	if err != nil {
		return MediaTokenClaims{}, ErrTokenInvalid
	}
	key, err := ParseKey(tenant, p.Key)
	if err != nil {
		return MediaTokenClaims{}, ErrTokenInvalid
	}
	return MediaTokenClaims{
		TenantID:  tenant,
		Ref:       StoreRef(p.Ref),
		Key:       key,
		ExpiresAt: time.Unix(p.Exp, 0).UTC(),
	}, nil
}
