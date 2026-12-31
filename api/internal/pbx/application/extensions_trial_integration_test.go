//go:build integration

package application_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// A trial's extension limit inside the installation's cap
// (self-signup-google design D5; spec pbx-core/extension-management).
// identity's read of the trial row is covered by its own suite
// (TestTenantLimits_*); here the limits come from a stand-in so each
// scenario sets them directly.

type trialLimitsStub struct {
	maxExtensions atomic.Int64
	trial         atomic.Bool
	approved      atomic.Bool // outbound calling approved (design D5)
	reads         atomic.Int64
	err           error
}

func (s *trialLimitsStub) TrialLimits(_ context.Context, tx pgx.Tx, _ shareddomain.TenantID) (ports.TrialLimits, error) {
	s.reads.Add(1)
	if tx == nil {
		return ports.TrialLimits{}, errors.New("trial limits must be read inside the creation transaction")
	}
	if s.err != nil {
		return ports.TrialLimits{}, s.err
	}
	if !s.trial.Load() {
		return ports.TrialLimits{OutboundApproved: true}, nil
	}
	return ports.TrialLimits{Trial: true, MaxExtensions: int(s.maxExtensions.Load()), OutboundApproved: s.approved.Load()}, nil
}

// withTrial wires a trial allowing maxExtensions into the harness.
func (h *harness) withTrial(maxExtensions int) *trialLimitsStub {
	stub := &trialLimitsStub{}
	stub.trial.Store(true)
	stub.maxExtensions.Store(int64(maxExtensions))
	h.svc = h.svc.WithTrialLimits(stub)
	return stub
}

func TestCreateExtension_TrialLimitRefused(t *testing.T) {
	h := newHarness(t)
	h.extCap.Store(0) // an uncapped installation: the trial's limit alone binds
	h.withTrial(5)
	for i := range 5 {
		h.create(t, fmt.Sprintf("30%02d", i))
	}
	auditBefore := h.countTenantRow(t, `SELECT count(*) FROM audit_logs`)

	_, err := h.tryCreate("3005")
	var te *ports.TrialExtensionLimitError
	require.ErrorAs(t, err, &te)
	assert.Equal(t, 5, te.Max)
	require.ErrorIs(t, err, ports.ErrEntitlementExceeded, "a trial refusal is an entitlement refusal")
	assert.NotErrorIs(t, err, identityports.ErrPermissionDenied)

	assert.Equal(t, 5, h.countTenantRow(t, `SELECT count(*) FROM extensions`), "nothing is created")
	assert.Equal(t, auditBefore, h.countTenantRow(t, `SELECT count(*) FROM audit_logs`), "nor audited as created")
}

func TestCreateExtension_TrialLimitConcurrent(t *testing.T) {
	h := newHarness(t)
	h.extCap.Store(0)
	h.withTrial(5)
	for i := range 4 {
		h.create(t, fmt.Sprintf("31%02d", i))
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = h.tryCreate(fmt.Sprintf("31%02d", 10+i))
		}()
	}
	wg.Wait()

	succeeded, refused := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			succeeded++
		case errors.As(err, new(*ports.TrialExtensionLimitError)):
			refused++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	assert.Equal(t, 1, succeeded, "exactly one creation wins")
	assert.Equal(t, 1, refused)
	assert.Equal(t, 5, h.countTenantRow(t, `SELECT count(*) FROM extensions`))
}

func TestCreateExtension_ConvertedTrialUsesInstallationCap(t *testing.T) {
	h := newHarness(t)
	h.extCap.Store(7)
	stub := h.withTrial(5)
	for i := range 5 {
		h.create(t, fmt.Sprintf("32%02d", i))
	}
	_, err := h.tryCreate("3205")
	require.ErrorAs(t, err, new(*ports.TrialExtensionLimitError))

	stub.trial.Store(false) // converted: no trial limits
	h.create(t, "3205")
	h.create(t, "3206")
	_, err = h.tryCreate("3207")
	require.ErrorIs(t, err, ports.ErrEntitlementExceeded, "the installation's cap still applies")
	assert.NotErrorAs(t, err, new(*ports.TrialExtensionLimitError), "and is named as the licence's, not the trial's")
	assert.Equal(t, 7, h.countTenantRow(t, `SELECT count(*) FROM extensions`))
}

func TestCreateExtension_InstallationCapBelowTrialWins(t *testing.T) {
	h := newHarness(t)
	h.extCap.Store(3)
	h.withTrial(5)
	for i := range 3 {
		h.create(t, fmt.Sprintf("33%02d", i))
	}
	_, err := h.tryCreate("3303")
	require.ErrorIs(t, err, ports.ErrEntitlementExceeded)
	assert.NotErrorAs(t, err, new(*ports.TrialExtensionLimitError), "the licence's cap is the one that binds")
	assert.Equal(t, 3, h.countTenantRow(t, `SELECT count(*) FROM extensions`))
}

// Equal caps: the trial's is the one named, since the trial binds at or
// below the installation's.
func TestCreateExtension_EqualCapsNameTheTrial(t *testing.T) {
	h := newHarness(t)
	h.extCap.Store(5)
	h.withTrial(5)
	for i := range 5 {
		h.create(t, fmt.Sprintf("35%02d", i))
	}
	_, err := h.tryCreate("3505")
	var te *ports.TrialExtensionLimitError
	require.ErrorAs(t, err, &te)
	assert.Equal(t, 5, te.Max)
	assert.Equal(t, 5, h.countTenantRow(t, `SELECT count(*) FROM extensions`))
}

// An unreadable trial limit fails closed, like an unreadable licence.
func TestCreateExtension_TrialLimitReadFailureFailsClosed(t *testing.T) {
	h := newHarness(t)
	h.extCap.Store(0)
	stub := h.withTrial(5)
	stub.err = errors.New("trial row unreadable")
	_, err := h.tryCreate("3400")
	require.Error(t, err)
	assert.Zero(t, h.countTenantRow(t, `SELECT count(*) FROM extensions`))
}
