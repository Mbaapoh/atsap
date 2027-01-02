package application

import (
	"crypto/ed25519"
	"time"
)

// WithVerifyCounter returns an issuer whose signature check increments
// *n, so a test can prove a token was refused before any signature work.
func (i *TokenIssuer) WithVerifyCounter(n *int) *TokenIssuer {
	clone := *i
	clone.verify = func(k ed25519.PublicKey, msg, sig []byte) bool {
		*n++
		return ed25519.Verify(k, msg, sig)
	}
	return &clone
}

// WithObserverAttemptTimeout replaces the per-attempt observer deadline.
func (s *Service) WithObserverAttemptTimeout(d time.Duration) *Service {
	clone := *s
	clone.observerAttemptTimeout = d
	return &clone
}

// WithObserverBackoff replaces the tenant-status observer's retry waits
// and records each wait instead of sleeping.
func (s *Service) WithObserverBackoff(waits []time.Duration, slept *[]time.Duration) *Service {
	clone := *s
	clone.observerBackoff = waits
	clone.sleep = func(d time.Duration) { *slept = append(*slept, d) }
	return &clone
}
