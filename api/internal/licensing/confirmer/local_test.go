package confirmer_test

// Task 1.1 of openspec/changes/licensing-daily-confirmation (design D1, D2).
// Spec scenarios: "An expired licence is not confirmed" and
// "A tampered licence is not confirmed".

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"atsap-api/internal/licensing/confirmer"
	"atsap-api/internal/licensing/domain"
	"atsap-api/internal/licensing/ports"
)

// D1: Local is the first adapter behind the EntitlementConfirmer port.
var _ ports.EntitlementConfirmer = (*confirmer.Local)(nil)

const instance = "inst-1"

var now = time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

// stubStore returns one stored licence; Save and TouchConfirmed must never
// be called by a confirmer (moving the clock is the service's job, D1).
type stubStore struct {
	t   *testing.T
	lic ports.StoredLicense
}

func (s stubStore) Load(context.Context) (ports.StoredLicense, error) { return s.lic, nil }
func (s stubStore) Save(context.Context, ports.StoredLicense) error {
	s.t.Fatal("confirmer must not Save")
	return nil
}
func (s stubStore) TouchConfirmed(context.Context, time.Time) error {
	s.t.Fatal("confirmer must not TouchConfirmed")
	return nil
}

// fixture mints a licence with an in-process key (no key material in the
// repo, D-39) and returns a Local that trusts that key at the fixed clock.
func fixture(t *testing.T, tok domain.LicenseToken, tamper bool) *confirmer.Local {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	payload, err := json.Marshal(tok)
	require.NoError(t, err)
	sig := ed25519.Sign(priv, payload)
	if tamper {
		payload = append([]byte(nil), payload...)
		payload[len(payload)-2] ^= 0x01
	}
	store := stubStore{t: t, lic: ports.StoredLicense{
		InstanceID: tok.InstanceID, SignedPayload: payload, Signature: sig,
		LastConfirmedAt: now.Add(-48 * time.Hour),
	}}
	return confirmer.NewLocal(store, domain.NewKeySet(pub), func() time.Time { return now })
}

func validToken() domain.LicenseToken {
	return domain.LicenseToken{
		Edition: "pro", Capacity: 30, MaxTenants: 1,
		ExpiresAt: now.Add(30 * 24 * time.Hour), InstanceID: instance,
	}
}

// Control for "A tampered licence is not confirmed".
func TestLocal_ConfirmsValidToken(t *testing.T) {
	c := fixture(t, validToken(), false)
	require.NoError(t, c.Confirm(context.Background(), instance, ""))
}

// Scenario: An expired licence is not confirmed.
func TestLocal_RefusesExpiredToken(t *testing.T) {
	tok := validToken()
	tok.ExpiresAt = now.Add(-time.Second)
	c := fixture(t, tok, false)
	require.ErrorIs(t, c.Confirm(context.Background(), instance, ""), confirmer.ErrNotConfirmed,
		"a validly signed but expired licence must not be confirmed")
}

// Scenario: A tampered licence is not confirmed (signature).
func TestLocal_RefusesBadSignature(t *testing.T) {
	c := fixture(t, validToken(), true)
	err := c.Confirm(context.Background(), instance, "")
	require.ErrorIs(t, err, domain.ErrUntrusted,
		"a stored payload that no longer matches its signature must not be confirmed")
}

// Scenario: A tampered licence is not confirmed (instance).
func TestLocal_RefusesInstanceMismatch(t *testing.T) {
	c := fixture(t, validToken(), false)
	require.ErrorIs(t, c.Confirm(context.Background(), "inst-other", ""), confirmer.ErrNotConfirmed,
		"a licence issued to another instance must not be confirmed")
}

// An empty instance never matches, even a token issued with no instance:
// otherwise an unwired caller would confirm any instance-less licence.
func TestLocal_RefusesEmptyInstance(t *testing.T) {
	tok := validToken()
	tok.InstanceID = ""
	c := fixture(t, tok, false)
	require.ErrorIs(t, c.Confirm(context.Background(), "", ""), confirmer.ErrNotConfirmed)
}
