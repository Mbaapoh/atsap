package recordingstore_test

import (
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
)

func TestTokenSigner_SignVerifyExpiryAndTamper(t *testing.T) {
	secret := make([]byte, 32)
	_, err := rand.Read(secret)
	require.NoError(t, err)

	_, err = recordingstore.NewTokenSigner([]byte("short"), nil)
	require.ErrorIs(t, err, recordingstore.ErrRefused)

	now := time.Date(2026, 12, 30, 7, 0, 0, 0, time.UTC)
	signer, err := recordingstore.NewTokenSigner(secret, func() time.Time { return now })
	require.NoError(t, err)

	tenant := shareddomain.NewTenantID()
	key := recordingstore.VoicemailMessageKey(tenant, uuid.New(), uuid.New())

	// TTL clamped to MaxMediaTokenTTL.
	tok, exp, err := signer.Sign(tenant, recordingstore.PlatformLocal, key, time.Hour)
	require.NoError(t, err)
	assert.Equal(t, now.Add(recordingstore.MaxMediaTokenTTL), exp)
	assert.NotContains(t, tok, key.String(), "token must be opaque and never contain storage key")

	claims, err := signer.Verify(tok)
	require.NoError(t, err)
	assert.Equal(t, tenant, claims.TenantID)
	assert.Equal(t, recordingstore.PlatformLocal, claims.Ref)
	assert.Equal(t, key, claims.Key)

	// Tampered signature or body refused (including every last-character
	// base64url padding-bit variant so signature encoding is non-malleable).
	parts := strings.Split(tok, ".")
	require.Len(t, parts, 2)
	_, err = signer.Verify(parts[0] + ".tampered")
	require.ErrorIs(t, err, recordingstore.ErrTokenInvalid)
	_, err = signer.Verify("not-a-token")
	require.ErrorIs(t, err, recordingstore.ErrTokenInvalid)

	const b64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	lastChar := parts[1][len(parts[1])-1]
	for i := range len(b64Alphabet) {
		ch := b64Alphabet[i]
		if ch == lastChar {
			continue
		}
		variant := parts[0] + "." + parts[1][:len(parts[1])-1] + string(ch)
		_, err = signer.Verify(variant)
		require.ErrorIs(t, err, recordingstore.ErrTokenInvalid, "malleable last char %q must be refused", ch)
	}
	midPayload := []byte(parts[0])
	midPayload[len(midPayload)/2] ^= 0x01
	_, err = signer.Verify(string(midPayload) + "." + parts[1])
	require.ErrorIs(t, err, recordingstore.ErrTokenInvalid)
	midSig := []byte(parts[1])
	midSig[len(midSig)/2] ^= 0x01
	_, err = signer.Verify(parts[0] + "." + string(midSig))
	require.ErrorIs(t, err, recordingstore.ErrTokenInvalid)

	// Expired token refused.
	now = now.Add(recordingstore.MaxMediaTokenTTL + time.Minute)
	_, err = signer.Verify(tok)
	require.ErrorIs(t, err, recordingstore.ErrTokenExpired)

	// Validation refusals.
	_, _, err = signer.Sign(shareddomain.NewTenantID(), recordingstore.PlatformLocal, key, time.Minute)
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	_, _, err = signer.Sign(tenant, recordingstore.PlatformLocal, key, 0)
	require.ErrorIs(t, err, recordingstore.ErrRefused)
}
