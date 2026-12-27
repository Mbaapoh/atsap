package application

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// PinHasher hashes and verifies phone PINs (pbx-voicemail design D9): the
// PIN is stored only as an Argon2id hash in the PHC string format, so the
// parameters travel with it. The parameters are the OWASP minimum, the
// same as identity's passwords: a PIN has few digits, so the hash's cost
// and the attempt window (domain.PinAttempt) together are what slow a
// guesser. The PIN itself is never logged, audited or returned.
type PinHasher struct {
	memory      uint32
	iterations  uint32
	parallelism uint8
	saltLength  int
	keyLength   uint32
}

// ErrPinHashFormat is a stored hash this hasher cannot parse.
var ErrPinHashFormat = errors.New("stored PIN hash is not in the expected format")

// NewPinHasher returns a hasher at 19 MiB, 2 iterations, parallelism 1.
func NewPinHasher() *PinHasher {
	return &PinHasher{memory: 19 * 1024, iterations: 2, parallelism: 1, saltLength: 16, keyLength: 32}
}

// Hash returns $argon2id$v=19$m=…,t=…,p=…$<salt>$<hash> with a fresh salt.
func (h *PinHasher) Hash(pin string) (string, error) {
	salt := make([]byte, h.saltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("generate salt: %w", err)
	}
	key := argon2.IDKey([]byte(pin), salt, h.iterations, h.memory, h.parallelism, h.keyLength)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, h.memory, h.iterations, h.parallelism,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

// Verify reports, in constant time, whether pin matches encoded, using the
// parameters encoded with it.
func (h *PinHasher) Verify(pin, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return false, ErrPinHashFormat
	}
	var (
		memory, iterations uint32
		parallelism        uint8
	)
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &parallelism); err != nil {
		return false, fmt.Errorf("%w: parameters", ErrPinHashFormat)
	}
	salt, err := base64.RawStdEncoding.Strict().DecodeString(parts[4])
	if err != nil {
		return false, fmt.Errorf("%w: salt", ErrPinHashFormat)
	}
	want, err := base64.RawStdEncoding.Strict().DecodeString(parts[5])
	if err != nil || len(want) == 0 || len(want) > 64 {
		return false, fmt.Errorf("%w: digest", ErrPinHashFormat)
	}
	got := argon2.IDKey([]byte(pin), salt, iterations, memory, parallelism, uint32(len(want))) //nolint:gosec // len(want) is at most 64, checked above
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}
