package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

// From the 2.1 review (task 2.2): a stored override is restored through a
// validating constructor, and an expired "until next" override is never
// reported as active (AC-10.9).

func TestRestoreSchedule_RestoresAValidStoredOverride(t *testing.T) {
	ranges := mondayToFriday(hm(8, 0), hm(17, 0))
	until := utc(2026, 12, 28, 7, 0) // Monday 08:00 in Paris
	s, err := domain.RestoreSchedule("Europe/Paris", ranges, domain.OverrideClosedUntilNext, until)
	require.NoError(t, err)
	assert.Equal(t, "Europe/Paris", s.Zone())
	assert.Equal(t, ranges, s.Ranges())
	assert.Equal(t, domain.OverrideClosedUntilNext, s.Override())
	assert.True(t, until.Equal(s.OverrideUntil()))

	for _, o := range []domain.ScheduleOverride{domain.OverrideNone, domain.OverrideOpen, domain.OverrideClosed} {
		got, err := domain.RestoreSchedule("UTC", nil, o, time.Time{})
		require.NoError(t, err, o)
		assert.Equal(t, o, got.Override())
		assert.True(t, got.OverrideUntil().IsZero())
	}
}

func TestRestoreSchedule_RefusesAnInconsistentStoredOverride(t *testing.T) {
	until := utc(2026, 12, 28, 7, 0)
	cases := []struct {
		name     string
		zone     string
		ranges   []domain.ScheduleRange
		override domain.ScheduleOverride
		until    time.Time
		want     error
	}{
		{"bad zone", "Mars/Olympus", nil, domain.OverrideNone, time.Time{}, domain.ErrScheduleZoneInvalid},
		{"bad range", "UTC", []domain.ScheduleRange{rng(time.Monday, 0, 2000)}, domain.OverrideNone, time.Time{}, domain.ErrScheduleRangeInvalid},
		{"unknown override", "UTC", nil, "sometimes", time.Time{}, domain.ErrScheduleOverrideInvalid},
		{"until next without an end", "UTC", nil, domain.OverrideClosedUntilNext, time.Time{}, domain.ErrScheduleOverrideInvalid},
		{"open until next without an end", "UTC", nil, domain.OverrideOpenUntilNext, time.Time{}, domain.ErrScheduleOverrideInvalid},
		{"a fixed override with an end", "UTC", nil, domain.OverrideClosed, until, domain.ErrScheduleOverrideInvalid},
		{"none with an end", "UTC", nil, domain.OverrideNone, until, domain.ErrScheduleOverrideInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := domain.RestoreSchedule(tc.zone, tc.ranges, tc.override, tc.until)
			assert.ErrorIs(t, err, tc.want)
		})
	}
}

func TestSchedule_ActiveOverrideNeverReportsAnExpiredUntilNext(t *testing.T) {
	s := mustSchedule(t, "UTC", rng(time.Monday, hm(8, 0), hm(17, 0)))
	setAt := utc(2026, 12, 21, 18, 0) // Monday after closing
	closed, err := s.SetOverride(domain.OverrideClosedUntilNext, setAt)
	require.NoError(t, err)
	nextOpen := utc(2026, 12, 28, 8, 0)

	o, until := closed.ActiveOverride(setAt)
	assert.Equal(t, domain.OverrideClosedUntilNext, o)
	assert.True(t, nextOpen.Equal(until))

	o, until = closed.ActiveOverride(nextOpen.Add(-time.Second))
	assert.Equal(t, domain.OverrideClosedUntilNext, o, "still active a second before")
	assert.True(t, nextOpen.Equal(until))

	o, until = closed.ActiveOverride(nextOpen)
	assert.Equal(t, domain.OverrideNone, o, "expired at the transition")
	assert.True(t, until.IsZero())

	fixed, err := s.SetOverride(domain.OverrideOpen, setAt)
	require.NoError(t, err)
	o, until = fixed.ActiveOverride(setAt.Add(365 * 24 * time.Hour))
	assert.Equal(t, domain.OverrideOpen, o, "a fixed override never expires")
	assert.True(t, until.IsZero())
}

// The zero Schedule was never validated: it is closed, reports no
// override and refuses an "until next" override rather than guessing.
func TestSchedule_ZeroValueIsClosedWithNoOverride(t *testing.T) {
	var s domain.Schedule
	now := utc(2026, 12, 21, 9, 0)
	assert.Equal(t, domain.ScheduleClosed, s.Evaluate(now, nil))
	assert.Equal(t, domain.ScheduleClosed, s.Evaluate(now, func(string) bool { return true }), "no holiday on an unvalidated schedule")
	assert.Equal(t, domain.OverrideNone, s.Override())
	o, until := s.ActiveOverride(now)
	assert.Equal(t, domain.OverrideNone, o)
	assert.True(t, until.IsZero())
	assert.Empty(t, s.Zone())
	assert.Empty(t, s.Ranges())
	_, err := s.SetOverride(domain.OverrideClosedUntilNext, now)
	assert.ErrorIs(t, err, domain.ErrScheduleNoTransition)
}

// closed_until_next set inside a range that crossed midnight from the
// previous day (Friday 22:00 to Saturday 02:00, set at Saturday 01:00)
// does not clear at the 02:00 closing: it clears at the next opening.
func TestSchedule_ClosedUntilNextInsideARangeFromThePreviousDay(t *testing.T) {
	s := mustSchedule(t, "UTC", rng(time.Friday, hm(22, 0), hm(2, 0)), rng(time.Saturday, hm(9, 0), hm(17, 0)))
	setAt := utc(2026, 12, 26, 1, 0) // Saturday 01:00, inside Friday's range
	require.Equal(t, domain.ScheduleOpen, s.Evaluate(setAt, noHolidays))

	closed, err := s.SetOverride(domain.OverrideClosedUntilNext, setAt)
	require.NoError(t, err)
	assert.True(t, utc(2026, 12, 26, 9, 0).Equal(closed.OverrideUntil()), "clears at Saturday's 09:00 opening")
	assert.Equal(t, domain.ScheduleClosed, closed.Evaluate(utc(2026, 12, 26, 1, 30), noHolidays))
	assert.Equal(t, domain.ScheduleClosed, closed.Evaluate(utc(2026, 12, 26, 8, 59), noHolidays))
	assert.Equal(t, domain.ScheduleOpen, closed.Evaluate(utc(2026, 12, 26, 9, 0), noHolidays))
}
