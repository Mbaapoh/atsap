// Package application wires licensing's pure domain to its persistence.
//
// It owns one rule the layers either side cannot enforce alone: the
// entitlement in force is derived by VERIFYING the stored payload, every
// time it is loaded, and never by reading the claim columns (D-53).
package application

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"atsap-api/internal/licensing/domain"
	"atsap-api/internal/licensing/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// Service implements ports.LicenseManager.
type Service struct {
	store  ports.Store
	keys   domain.KeySet
	logger *slog.Logger

	counter   *domain.Counter
	now       func() time.Time
	confirmer ports.EntitlementConfirmer

	// mu guards cached.
	//
	// What is cached is the VERIFIED LICENCE, never the entitlement it
	// implies. The distinction is the whole point: signature
	// verification is expensive and its result does not change, so it is
	// cached to keep cryptography out of the call path (AC-06.3, and
	// D-56 permits caching verified state). Expiry and the grace period
	// are cheap arithmetic over the clock and DO change, so they are
	// recomputed on every read.
	//
	// Caching the computed entitlement instead was the first
	// implementation and it was wrong in a way no unit test caught: once
	// a Valid entitlement was cached, time could pass without the
	// installation ever noticing. A process whose grace period elapsed
	// would keep serving full capacity indefinitely — the 7-day window
	// silently unbounded, and D-12's degradation unreachable in a
	// running system. Found by the e2e licence-transition test on
	// 2026-09-09.
	mu     sync.RWMutex
	cached *verifiedLicense
}

// verifiedLicense is a licence whose signature has been checked, held
// with the confirmation timestamp that drives the grace period. It is
// what the cache holds; the entitlement is derived from it per read.
type verifiedLicense struct {
	token           domain.LicenseToken
	lastConfirmedAt time.Time
}

var _ ports.LicenseManager = (*Service)(nil)

// NewService returns a Service verifying against keys.
func NewService(store ports.Store, keys domain.KeySet, logger *slog.Logger) *Service {
	return &Service{
		store:   store,
		keys:    keys,
		logger:  logger,
		counter: domain.NewCounter(),
		now:     func() time.Time { return time.Now().UTC() },
	}
}

// WithClock injects a clock, for tests that need to drive the grace
// period without waiting seven days.
func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

// WithConfirmer injects the EntitlementConfirmer VerifyDailyEntitlement
// consults before advancing the last-confirmation time (design D1 of
// licensing-daily-confirmation). Without one, confirmation never
// succeeds: the service fails safe and lets grace run.
func (s *Service) WithConfirmer(c ports.EntitlementConfirmer) *Service {
	s.confirmer = c
	return s
}

// Entitlement reports what the installation may currently do.
//
// This is the only place an entitlement comes from, and it is always the
// result of verifying the stored payload. Four outcomes, and only one of
// them is an error:
//
//   - no licence      → Setup. No call path, not an error, not the floor.
//   - fails to verify → Degraded at the floor, reported as tampering.
//   - expired         → Degraded at the floor, reported as expired.
//   - grace elapsed   → Degraded at the floor, reported as expired.
//
// A store failure is the error case, and it fails closed: an
// installation that cannot read its licence gets Setup rather than an
// assumption.
func (s *Service) Entitlement(ctx context.Context) (domain.Entitlement, error) {
	s.mu.RLock()
	cached := s.cached
	s.mu.RUnlock()
	if cached != nil {
		// Verification is reused; expiry and grace are re-evaluated
		// against the clock, so time passing is enough to degrade this
		// installation without anything having to invalidate a cache.
		return s.entitlementAt(*cached, s.now()), nil
	}

	lic, err := s.load(ctx)
	if err != nil {
		return domain.SetupEntitlement(), err
	}
	if lic == nil {
		// No licence, or one that no longer verifies. Neither is cached:
		// Setup must notice the moment a token is applied, and a
		// tampered row must be re-read rather than remembered.
		return s.uncachedEntitlement(ctx)
	}

	s.mu.Lock()
	s.cached = lic
	s.mu.Unlock()
	return s.entitlementAt(*lic, s.now()), nil
}

// entitlementAt derives what the installation may do at a given moment
// from an already-verified licence. Pure arithmetic over the clock.
func (s *Service) entitlementAt(lic verifiedLicense, now time.Time) domain.Entitlement {
	return domain.ApplyGrace(lic.token.Entitlement(now), now, lic.lastConfirmedAt)
}

// uncachedEntitlement answers for the two states that must never be
// remembered: no licence at all, and a stored licence that fails
// verification.
func (s *Service) uncachedEntitlement(ctx context.Context) (domain.Entitlement, error) {
	stored, err := s.store.Load(ctx)
	if errors.Is(err, ports.ErrNoLicense) {
		return domain.SetupEntitlement(), nil
	}
	if err != nil {
		return domain.SetupEntitlement(), err
	}
	if _, verr := domain.VerifyToken(stored.SignedPayload, stored.Signature, s.keys); verr != nil {
		s.logger.Warn("licensing: stored licence failed verification, degrading",
			"instance_id", stored.InstanceID)
		return domain.DegradedEntitlement(domain.Entitlement{}, domain.ReasonTampered), nil //nolint:nilerr // a stored licence that fails verification degrades; it is a state, not an error (BR-LIC-02)
	}
	return domain.SetupEntitlement(), nil
}

// load reads the stored licence and verifies it, returning nil when
// there is nothing cacheable — no licence, or one that does not verify.
// Never reads a claim column: ports.StoredLicense does not carry them
// back from Load, so there is nothing to read.
func (s *Service) load(ctx context.Context) (*verifiedLicense, error) {
	stored, err := s.store.Load(ctx)
	if errors.Is(err, ports.ErrNoLicense) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	tok, err := domain.VerifyToken(stored.SignedPayload, stored.Signature, s.keys)
	if err != nil {
		// The row exists but does not verify: someone edited it, the
		// keys rotated, or it was written by a build we do not trust.
		// Not cached — the next read re-checks, so restoring a good
		// licence takes effect without a restart.
		return nil, nil //nolint:nilerr // nothing cacheable is the answer, not a failure
	}

	return &verifiedLicense{token: tok, lastConfirmedAt: stored.LastConfirmedAt}, nil
}

// ValidateCapacity reserves a channel for callID.
func (s *Service) ValidateCapacity(ctx context.Context, _ shareddomain.TenantID, callID string, _ int) (domain.CapacityVerdict, error) {
	e, err := s.Entitlement(ctx)
	if err != nil {
		// Fail closed: an installation that cannot establish what it is
		// licensed for does not get to assume.
		return domain.CapacityVerdict{Permitted: false, Reason: domain.ReasonNotActivated}, err
	}
	return s.counter.Reserve(callID, e, s.now()), nil
}

// ChannelsInUse reports how many channels currently hold a reservation.
//
// US-06.3 — "I see channel usage against my licence so I know when to
// upgrade" — needs this, and so does the Capacity Warning state at 80%
// of entitlement (PRD §11.2). It is also what makes a capacity problem
// diagnosable: without it, "calls are being refused" and "the counter
// drifted" look identical from outside.
//
// Reads the same counter ValidateCapacity writes, under the same lock,
// so the number is consistent rather than approximate.
func (s *Service) ChannelsInUse() int { return s.counter.InUse() }

// ReleaseCapacity returns callID's reservation, idempotently (D-58).
func (s *Service) ReleaseCapacity(_ context.Context, callID string) error {
	s.counter.Release(callID)
	return nil
}

// ApplyLicenseKey verifies token and stores it.
//
// Idempotent (D-58): applying the identical token again writes nothing
// and, critically, does not move last_confirmed_at. Startup intake runs
// on every boot, so a re-application that refreshed the confirmation
// time would restart the 7-day grace clock on every restart — an
// installation could then sit disconnected indefinitely and never
// degrade.
func (s *Service) ApplyLicenseKey(ctx context.Context, token string) error {
	payload, signature, err := domain.SplitToken(token)
	if err != nil {
		return err
	}
	tok, err := domain.VerifyToken(payload, signature, s.keys)
	if err != nil {
		return err
	}

	existing, err := s.store.Load(ctx)
	switch {
	case err == nil && bytes.Equal(existing.SignedPayload, payload) && bytes.Equal(existing.Signature, signature):
		// The same licence, already applied. Nothing to write, and
		// nothing to invalidate.
		return nil
	case err != nil && !errors.Is(err, ports.ErrNoLicense):
		return err
	}

	now := s.now()
	if err := s.store.Save(ctx, ports.StoredLicense{
		InstanceID:      tok.InstanceID,
		SignedPayload:   payload,
		Signature:       signature,
		LastConfirmedAt: now,
		Display: ports.DisplayClaims{
			Edition:       tok.Edition,
			Capacity:      tok.Capacity,
			MaxTenants:    tok.MaxTenants,
			MaxExtensions: tok.MaxExtensions,
			Fingerprint:   tok.Fingerprint[:],
			Status:        string(domain.StateValid),
		},
	}); err != nil {
		return err
	}

	s.invalidate()
	return nil
}

// VerifyDailyEntitlement performs the scheduled confirmation.
//
// With no licence it does nothing. Otherwise it asks the configured
// EntitlementConfirmer to confirm the stored licence and, only when
// Confirm succeeds, advances the last-confirmation time and returns
// Valid. A refused confirmation, a failed touch or a missing confirmer
// is logged at WARN and the elapsed-time state is returned unchanged:
// not an error to the caller, because the grace period exists precisely
// so that failure is survivable (design D1).
//
// Never called during call setup (AC-06.3): it is invoked by a
// scheduler, and a call never waits on it, so an unreachable or hanging
// entitlement service cannot affect a call.
func (s *Service) VerifyDailyEntitlement(ctx context.Context) (domain.State, error) {
	e, err := s.Entitlement(ctx)
	if err != nil {
		return domain.StateSetup, err
	}
	if e.State == domain.StateSetup {
		// Nothing to confirm: there is no licence.
		return domain.StateSetup, nil
	}

	if s.confirmer == nil {
		// Fail safe: an unconfigured confirmer must never count as a
		// confirmation, or grace would never run.
		s.logger.Warn("licensing: no entitlement confirmer configured, not confirming")
		return e.State, nil
	}

	stored, err := s.store.Load(ctx)
	if err != nil {
		s.logger.Warn("licensing: loading the licence for confirmation failed", "error", err)
		return e.State, nil
	}

	// Interim: stored.InstanceID stands in for the installation identity
	// until an independent one exists. No fingerprint is collected yet,
	// so none is sent.
	if err := s.confirmer.Confirm(ctx, stored.InstanceID, ""); err != nil {
		s.logger.Warn("licensing: entitlement confirmation refused", "error", err)
		return e.State, nil
	}

	if err := s.store.TouchConfirmed(ctx, s.now()); err != nil {
		s.logger.Warn("licensing: recording entitlement confirmation failed", "error", err)
		return e.State, nil
	}

	s.invalidate()
	return domain.StateValid, nil
}

// invalidate drops the cached entitlement so the next read re-verifies.
func (s *Service) invalidate() {
	s.mu.Lock()
	s.cached = nil
	s.mu.Unlock()
}

// Status is the licence as an administrator sees it (console-apis-phase-a
// design D2). Setup is a status, never an error: a fresh installation
// must be able to show "not activated" so someone can activate it.
func (s *Service) Status(ctx context.Context) (ports.LicenseStatus, error) {
	e, err := s.Entitlement(ctx)
	if err != nil {
		return ports.LicenseStatus{}, err
	}
	inUse := s.ChannelsInUse()
	st := ports.LicenseStatus{Entitlement: e, ChannelsInUse: inUse, Conditions: domain.Conditions(e, inUse)}

	// Entitlement caches the verified licence when one is in force; the
	// dates come from it, never from the unverified display columns.
	s.mu.RLock()
	cached := s.cached
	s.mu.RUnlock()
	if cached != nil {
		if exp := cached.token.ExpiresAt; !exp.IsZero() {
			e := exp.UTC()
			st.ExpiresAt = &e
		}
		lc := cached.lastConfirmedAt.UTC()
		st.LastConfirmedAt = &lc
	}
	return st, nil
}
