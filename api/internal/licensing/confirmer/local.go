// Package confirmer holds the adapters behind ports.EntitlementConfirmer
// (D1, D2 of licensing-daily-confirmation).
package confirmer

import (
	"context"
	"errors"
	"fmt"
	"time"

	"atsap-api/internal/licensing/domain"
	"atsap-api/internal/licensing/ports"
)

// ErrNotConfirmed is returned when the stored licence verifies but may
// not be confirmed: it has expired, or it was issued to another instance.
var ErrNotConfirmed = errors.New("licensing: entitlement not confirmed")

// Local confirms by re-verifying the stored signed token offline. Until a
// remote confirmer exists, grace ends only on expiry or tamper (D-102).
type Local struct {
	store ports.Store
	keys  domain.KeySet
	now   func() time.Time
}

// NewLocal returns a Local reading from store, trusting keys, at the
// clock now.
func NewLocal(store ports.Store, keys domain.KeySet, now func() time.Time) *Local {
	return &Local{store: store, keys: keys, now: now}
}

// Confirm re-verifies the stored licence's signature (domain.ErrUntrusted
// on failure), its expiry at now, and that it was issued to instanceID.
func (l *Local) Confirm(ctx context.Context, instanceID, fingerprint string) error {
	stored, err := l.store.Load(ctx)
	if err != nil {
		return fmt.Errorf("licensing: load stored licence: %w", err)
	}
	tok, err := domain.VerifyToken(stored.SignedPayload, stored.Signature, l.keys)
	if err != nil {
		return err
	}
	if tok.Entitlement(l.now()).Reason == domain.ReasonExpired {
		return fmt.Errorf("%w: licence expired", ErrNotConfirmed)
	}
	if instanceID == "" || tok.InstanceID != instanceID {
		return fmt.Errorf("%w: licence issued to another instance", ErrNotConfirmed)
	}
	// Pending: the 3-of-5 fingerprint comparison lands here when hardware
	// fingerprinting ships (D2). Until then fingerprint is not checked.
	_ = fingerprint
	return nil
}
