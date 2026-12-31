package application_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

// A trial tenant's concurrent-call limit in Screening (self-signup-google
// design D6; spec telephony-core/call-lifecycle). The lock and the count
// live in the postgres store (TestScreen_TenantLimitConcurrentSetups);
// here a stand-in admits up to the limit per tenant.

type fixedCallLimit struct {
	limit int
	err   error
}

func (f fixedCallLimit) MaxConcurrentCalls(context.Context, shareddomain.TenantID) (int, error) {
	return f.limit, f.err
}

type fakeAdmissions struct {
	mu       sync.Mutex
	admitted map[shareddomain.TenantID]int
	calls    int
	released []shareddomain.CallID
}

func newFakeAdmissions() *fakeAdmissions {
	return &fakeAdmissions{admitted: map[shareddomain.TenantID]int{}}
}

func (f *fakeAdmissions) AdmitUnderLimit(_ context.Context, tenant shareddomain.TenantID, _ shareddomain.CallID, limit int) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.admitted[tenant] >= limit {
		return false, nil
	}
	f.admitted[tenant]++
	return true, nil
}

func (f *fakeAdmissions) ReleaseAdmission(_ context.Context, tenant shareddomain.TenantID, call shareddomain.CallID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.admitted[tenant]--
	f.released = append(f.released, call)
	return nil
}

func (f *fakeAdmissions) releasedCalls() []shareddomain.CallID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]shareddomain.CallID(nil), f.released...)
}

func (f *fakeAdmissions) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// limitedHarness is a harness whose tenants are capped at limit live
// calls, with full of them already in progress for tenant.
func limitedHarness(limit int, tenant shareddomain.TenantID, full int) (*harness, *fakeAdmissions) {
	h := newHarness()
	adm := newFakeAdmissions()
	adm.admitted[tenant] = full
	h.svc.SetTenantCallLimit(fixedCallLimit{limit: limit})
	h.svc.SetCallAdmissions(adm)
	return h, adm
}

func initiateFor(t *testing.T, h *harness, tenant shareddomain.TenantID, bypass bool) shareddomain.CallID {
	t.Helper()
	callID, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID: tenant, Direction: domain.Outbound, SourceNumber: "1000", DestNumber: "1001",
		SourceEndpointURI: "PJSIP/1000", DestEndpointURI: "PJSIP/1001", BypassScreening: bypass,
	})
	require.NoError(t, err)
	return callID
}

func TestScreen_TenantLimitRefusesWithoutReservation(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	h, _ := limitedHarness(2, tenant, 2)

	callID := initiateFor(t, h, tenant, false)

	saved := h.callStore.get(callID)
	require.NotNil(t, saved)
	assert.Equal(t, domain.CallTerminated, saved.State)
	assert.Equal(t, ports.ReasonTenantLimit, saved.TerminationReason, "the refusal names the tenant limit")
	reserved, _ := h.license.counts(callID.String())
	assert.Zero(t, reserved, "no licensed channel is reserved for a refused call")
	assert.Empty(t, h.mediaGW.originateCalls, "the engine is never contacted")
}

func TestScreen_TenantLimitAdmitsUnderTheLimit(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	h, adm := limitedHarness(2, tenant, 1)

	callID := initiateFor(t, h, tenant, false)

	assert.NotEqual(t, domain.CallTerminated, h.callStore.get(callID).State)
	reserved, _ := h.license.counts(callID.String())
	assert.Equal(t, 1, reserved, "the installation's capacity still applies")
	assert.Equal(t, 1, adm.count())
	assert.Len(t, h.mediaGW.originateCalls, 2)
}

func TestScreen_TenantLimitEmergencyExempt(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	h, adm := limitedHarness(2, tenant, 2)

	callID := initiateFor(t, h, tenant, true)

	assert.NotEqual(t, domain.CallTerminated, h.callStore.get(callID).State, "an emergency call is placed at the limit")
	assert.Zero(t, adm.count(), "and never consults the limit")
	assert.Len(t, h.mediaGW.originateCalls, 2)
}

func TestScreen_NoLimitSkipsLock(t *testing.T) {
	h := newHarness()
	adm := newFakeAdmissions()
	h.svc.SetCallAdmissions(adm) // wired, but the default limit is "none"

	callID := initiateTestCall(t, h)

	assert.Zero(t, adm.count(), "a tenant without a limit never takes the lock")
	reserved, _ := h.license.counts(callID.String())
	assert.Equal(t, 1, reserved)
}

// An unreadable limit refuses the setup rather than reading as "no limit",
// as a refusal (the call ends with a reason), never an error, so placement
// does not lay it at a trunk's door.
func TestScreen_TenantLimitReadFailureFailsClosed(t *testing.T) {
	h := newHarness()
	h.svc.SetTenantCallLimit(fixedCallLimit{err: errors.New("trial row unreadable")})
	h.svc.SetCallAdmissions(newFakeAdmissions())

	callID := initiateFor(t, h, shareddomain.NewTenantID(), false)

	saved := h.callStore.get(callID)
	assert.Equal(t, domain.CallTerminated, saved.State)
	assert.Equal(t, ports.ReasonTenantLimitUnchecked, saved.TerminationReason)
	reserved, _ := h.license.counts(callID.String())
	assert.Zero(t, reserved)
	assert.Empty(t, h.mediaGW.originateCalls)
}

// A cap with no admissions store wired cannot be enforced, so it refuses.
func TestScreen_TenantLimitWithoutAdmissionsFailsClosed(t *testing.T) {
	h := newHarness()
	h.svc.SetTenantCallLimit(fixedCallLimit{limit: 2})

	callID := initiateFor(t, h, shareddomain.NewTenantID(), false)

	assert.Equal(t, ports.ReasonTenantLimitUnchecked, h.callStore.get(callID).TerminationReason)
	assert.Empty(t, h.mediaGW.originateCalls)
}

// A setup that fails after its call was admitted gives the slot back.
func TestScreen_TenantLimitFailureAfterAdmissionReleasesTheSlot(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	h, adm := limitedHarness(2, tenant, 0)
	h.mediaGW.failOriginate = errors.New("engine unreachable")

	_, err := h.svc.InitiateCall(context.Background(), ports.InitiateCallCommand{
		TenantID: tenant, Direction: domain.Outbound, SourceNumber: "1000", DestNumber: "1001",
		SourceEndpointURI: "PJSIP/1000", DestEndpointURI: "PJSIP/1001",
	})
	require.Error(t, err)
	assert.Len(t, adm.releasedCalls(), 1, "the failed setup's slot is released")
}

// A setup that succeeds keeps its slot, and a refused one never took one.
func TestScreen_TenantLimitSuccessKeepsTheSlot(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	h, adm := limitedHarness(1, tenant, 0)
	initiateFor(t, h, tenant, false)
	refused := initiateFor(t, h, tenant, false)

	assert.Equal(t, ports.ReasonTenantLimit, h.callStore.get(refused).TerminationReason)
	assert.Empty(t, adm.releasedCalls())
}

func TestCallArrived_TenantLimitRefusesUnavailable(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	h := arrivedHarness(&fakeInboundRouter{decision: connectDecision()})
	adm := newFakeAdmissions()
	adm.admitted[tenant] = 2
	h.svc.SetTenantCallLimit(fixedCallLimit{limit: 2})
	h.svc.SetCallAdmissions(adm)

	arriveTestCall(t, h, tenant.String())

	require.Len(t, h.mediaGW.rejectedChans, 1)
	assert.Equal(t, ports.RefusalUnavailable, h.mediaGW.rejectedChans[0].cause)
	saved := lastSavedCall(t, h)
	assert.Equal(t, domain.CallTerminated, saved.State)
	assert.Equal(t, ports.ReasonTenantLimit, saved.TerminationReason)
	assert.Empty(t, h.mediaGW.originateCalls)
	reserved, _ := h.license.counts(saved.ID.String())
	assert.Zero(t, reserved)
}

// A desk phone dialling an emergency number arrives through CallArrived:
// at the cap, it is still connected and never consults the limit.
func TestCallArrived_TenantLimitEmergencyExempt(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	router := &fakeInboundRouter{decision: ports.InboundDecision{
		DestinationURI: "PJSIP/112", Direction: domain.Outbound, BypassScreening: true,
	}}
	h := arrivedHarness(router)
	adm := newFakeAdmissions()
	adm.admitted[tenant] = 2
	h.svc.SetTenantCallLimit(fixedCallLimit{limit: 2})
	h.svc.SetCallAdmissions(adm)

	arriveTestCall(t, h, tenant.String())

	assert.Empty(t, h.mediaGW.rejectedChans)
	assert.Equal(t, domain.CallPresenting, lastSavedCall(t, h).State)
	assert.Len(t, h.mediaGW.originateCalls, 1)
	assert.Zero(t, adm.count(), "an emergency call never consults the limit")
}

// An arriving call whose setup fails after admission gives the slot back.
func TestCallArrived_TenantLimitFailureAfterAdmissionReleasesTheSlot(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	h := arrivedHarness(&fakeInboundRouter{decision: connectDecision()})
	h.mediaGW.failCreateBridge = errors.New("engine unreachable")
	adm := newFakeAdmissions()
	h.svc.SetTenantCallLimit(fixedCallLimit{limit: 2})
	h.svc.SetCallAdmissions(adm)

	err := h.svc.CallArrived(context.Background(), tenant.String(), "e_caller", "", "2000", "+1555000111", "chan-arriving")
	require.Error(t, err)
	assert.Len(t, adm.releasedCalls(), 1)
}
