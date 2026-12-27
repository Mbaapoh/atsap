package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

// Scenario "An easy PIN is refused" (task 1.1, LLD-03 §3.4 item 11): 4-10
// digits that are not an ascending or descending run, not one repeated
// digit and not the extension number; the refusal is the frozen text.
func TestValidatePin_RefusesRunsRepeatsExtensionAndLength(t *testing.T) {
	const ext = "1001"
	for _, bad := range []string{
		"1234", "4321", "0123", "3456789", "9876543210", "0000", "7777777", // runs and repeats
		ext,                              // the extension number
		"123",                            // 3 digits
		"48091736251",                    // 11 digits
		"", "48a917", "4809 17", "١٢٣٤٥", // not ASCII digits
	} {
		err := domain.ValidatePin(bad, ext)
		require.Error(t, err, "%q is refused", bad)
		assert.True(t, errors.Is(err, domain.ErrPinEasy), "%q: %v", bad, err)
		assert.Equal(t, "Use 4–10 digits that are not easy to guess", err.Error())
	}
	for _, ok := range []string{"4809", "48091", "480917", "1357", "1243", "2001", "1002", "4809173625", "0001"} {
		assert.NoError(t, domain.ValidatePin(ok, ext), "%q is accepted", ok)
	}
	assert.Error(t, domain.ValidatePin("480917", "480917"), "a longer extension number is refused too")
}

// Scenario "Repeated failures lock the PIN" (task 1.1, design D9): five
// wrong PINs within 15 minutes lock the PIN for 15 minutes; while locked
// the correct PIN answers exactly as a wrong one (same outcome, same
// per-call count), so the lock is not an oracle; once the lock has passed
// the correct PIN is accepted and the count starts again.
func TestPinAttempt_FiveIn15MinutesLocksAndLockLooksLikeWrongPin(t *testing.T) {
	t0 := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	var lock domain.PinLock
	for i := range 4 {
		r := domain.PinAttempt(lock, 0, false, t0.Add(time.Duration(i)*time.Minute))
		assert.Equal(t, domain.PinWrong, r.Outcome)
		lock = r.Lock
		assert.False(t, lock.Locked(t0.Add(time.Duration(i)*time.Minute)), "%d failures do not lock", i+1)
	}
	assert.Equal(t, 4, lock.Failures)
	assert.Equal(t, t0, lock.WindowStartedAt, "the window starts at the first failure")

	fifth := t0.Add(14 * time.Minute)
	r := domain.PinAttempt(lock, 0, false, fifth)
	assert.Equal(t, domain.PinWrong, r.Outcome)
	lock = r.Lock
	require.True(t, lock.Locked(fifth), "the fifth failure within 15 minutes locks")
	assert.Equal(t, fifth.Add(15*time.Minute), lock.LockedUntil)

	during := fifth.Add(10 * time.Minute)
	right := domain.PinAttempt(lock, 1, true, during)
	wrong := domain.PinAttempt(lock, 1, false, during)
	assert.Equal(t, wrong, right, "while locked the correct PIN is indistinguishable from a wrong one")
	assert.Equal(t, domain.PinWrong, right.Outcome)
	assert.Equal(t, 2, right.CallFailures, "and counts against the call the same way")

	after := fifth.Add(15 * time.Minute)
	assert.False(t, lock.Locked(after), "the lock lasts 15 minutes")
	ok := domain.PinAttempt(lock, 0, true, after)
	assert.Equal(t, domain.PinAccepted, ok.Outcome)
	assert.Equal(t, domain.PinLock{}, ok.Lock, "a correct PIN clears the failures")
}

// Failures spread over more than 15 minutes never lock: a failure after
// the window has passed starts a new window.
func TestPinAttempt_WindowExpiresAfter15Minutes(t *testing.T) {
	t0 := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	var lock domain.PinLock
	for i := range 4 {
		lock = domain.PinAttempt(lock, 0, false, t0.Add(time.Duration(i)*time.Minute)).Lock
	}
	late := t0.Add(15 * time.Minute)
	lock = domain.PinAttempt(lock, 0, false, late).Lock
	assert.False(t, lock.Locked(late))
	assert.Equal(t, 1, lock.Failures)
	assert.Equal(t, late, lock.WindowStartedAt)
}

// Three wrong PINs in one call end it (design D9; the phone menu of slice
// 5 hangs up with pin_failed on PinWrongHangUp).
func TestPinAttempt_ThirdWrongInACallHangsUp(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	var lock domain.PinLock
	calls := 0
	var r domain.PinAttemptResult
	for range 3 {
		r = domain.PinAttempt(lock, calls, false, now)
		lock, calls = r.Lock, r.CallFailures
	}
	assert.Equal(t, domain.PinWrongHangUp, r.Outcome)
	assert.Equal(t, 3, calls)
	assert.Equal(t, domain.PinAttemptsPerCall, 3)
	assert.Equal(t, domain.PinLockFailures, 5)
}
