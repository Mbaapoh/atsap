//go:build integration

package application_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/application"
)

func TestPinHasher_HashAndVerify(t *testing.T) {
	h := application.NewPinHasher()
	hash1, err := h.Hash("480917")
	require.NoError(t, err)
	hash2, err := h.Hash("480917")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(hash1, "$argon2id$v=19$"))
	assert.NotEqual(t, hash1, hash2, "fresh random salt per hash")
	assert.NotContains(t, hash1, "480917")

	ok, err := h.Verify("480917", hash1)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = h.Verify("480918", hash1)
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestPinHasher_VerifyRejectsMalformedHashes(t *testing.T) {
	h := application.NewPinHasher()
	for _, bad := range []string{
		"",
		"$argon2i$v=19$m=19456,t=2,p=1$c2FsdA$ZGlnZXN0",
		"$argon2id$v=18$m=19456,t=2,p=1$c2FsdA$ZGlnZXN0",
		"$argon2id$v=19$badparams$c2FsdA$ZGlnZXN0",
		"$argon2id$v=19$m=19456,t=2,p=1$!!!$ZGlnZXN0",
		"$argon2id$v=19$m=19456,t=2,p=1$c2FsdA$!!!",
		"$argon2id$v=19$m=19456,t=2,p=1$c2FsdA$",
	} {
		ok, err := h.Verify("480917", bad)
		assert.False(t, ok, bad)
		assert.ErrorIs(t, err, application.ErrPinHashFormat, bad)
	}
}
