package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

// Scenarios (pbx-core/call-flows): "Open hours ring the open destination",
// "Weekends are closed unless a range covers them", "The time zone decides
// the local time", "Closed hours and holidays use the closed destination"
// and "Closed until the next transition" (design D4, task 2.1).

func hm(h, m int) int { return h*60 + m }

func rng(wd time.Weekday, start, end int) domain.ScheduleRange {
	return domain.ScheduleRange{Weekday: wd, StartMinute: start, EndMinute: end}
}

func mustSchedule(t *testing.T, zone string, ranges ...domain.ScheduleRange) domain.Schedule {
	t.Helper()
	s, err := domain.NewSchedule(zone, ranges)
	require.NoError(t, err)
	return s
}

func noHolidays(string) bool { return false }

func utc(y int, mo time.Month, d, h, mi int) time.Time {
	return time.Date(y, mo, d, h, mi, 0, 0, time.UTC)
}

func mondayToFriday(start, end int) []domain.ScheduleRange {
	var rs []domain.ScheduleRange
	for wd := time.Monday; wd <= time.Friday; wd++ {
		rs = append(rs, rng(wd, start, end))
	}
	return rs
}

// 2026-12-28 is a Monday.
func TestSchedule_OpenInsideARangeOnItsLocalWeekday(t *testing.T) {
	single := mustSchedule(t, "UTC", rng(time.Monday, hm(8, 0), hm(17, 0)))
	split := mustSchedule(t, "UTC",
		rng(time.Monday, hm(8, 0), hm(12, 0)),
		rng(time.Monday, hm(13, 0), hm(17, 0)))

	cases := []struct {
		name string
		s    domain.Schedule
		now  time.Time
		want domain.ScheduleAnswer
	}{
		{"single range inside", single, utc(2026, 12, 28, 9, 0), domain.ScheduleOpen},
		{"start is inclusive", single, utc(2026, 12, 28, 8, 0), domain.ScheduleOpen},
		{"one minute before start", single, utc(2026, 12, 28, 7, 59), domain.ScheduleClosed},
		{"last minute is open", single, utc(2026, 12, 28, 16, 59), domain.ScheduleOpen},
		{"end is exclusive", single, utc(2026, 12, 28, 17, 0), domain.ScheduleClosed},
		{"same hours on another weekday", single, utc(2026, 12, 29, 9, 0), domain.ScheduleClosed},
		{"two ranges: morning", split, utc(2026, 12, 28, 11, 59), domain.ScheduleOpen},
		{"two ranges: lunch gap", split, utc(2026, 12, 28, 12, 30), domain.ScheduleClosed},
		{"two ranges: afternoon", split, utc(2026, 12, 28, 13, 0), domain.ScheduleOpen},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.s.Evaluate(tc.now, noHolidays))
		})
	}
}

func TestSchedule_MondayToFridayIsClosedOnLocalSaturdayAndSunday(t *testing.T) {
	// Africa/Douala is UTC+1: Friday 23:30 UTC is already Saturday locally,
	// and Sunday 23:30 UTC is Monday locally.
	s := mustSchedule(t, "Africa/Douala", mondayToFriday(hm(0, 0), 1440)...)

	cases := []struct {
		name string
		now  time.Time
		want domain.ScheduleAnswer
	}{
		{"local Friday noon", utc(2027, 1, 1, 11, 0), domain.ScheduleOpen},
		{"UTC Friday, local Saturday", utc(2027, 1, 1, 23, 30), domain.ScheduleClosed},
		{"local Saturday noon", utc(2027, 1, 2, 11, 0), domain.ScheduleClosed},
		{"local Sunday noon", utc(2027, 1, 3, 11, 0), domain.ScheduleClosed},
		{"UTC Sunday, local Monday", utc(2027, 1, 3, 23, 30), domain.ScheduleOpen},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, s.Evaluate(tc.now, noHolidays))
		})
	}
}

func TestSchedule_TimeZoneDecidesLocalTime(t *testing.T) {
	douala := mustSchedule(t, "Africa/Douala", mondayToFriday(hm(8, 0), hm(17, 0))...)
	// Europe/Paris: spring forward Sunday 2026-03-29 at 01:00 UTC (02:00
	// CET -> 03:00 CEST); fall back Sunday 2026-10-25 at 01:00 UTC (03:00
	// CEST -> 02:00 CET).
	parisNight := mustSchedule(t, "Europe/Paris",
		rng(time.Sunday, hm(2, 0), hm(4, 0)),
		rng(time.Saturday, hm(8, 0), hm(17, 0)))
	parisOverlap := mustSchedule(t, "Europe/Paris", rng(time.Sunday, hm(2, 0), hm(3, 0)))
	parisDay := mustSchedule(t, "Europe/Paris", rng(time.Sunday, hm(8, 0), hm(17, 0)))
	// Pacific/Kiritimati is UTC+14: a local Monday morning is the UTC Sunday.
	kiritimati := mustSchedule(t, "Pacific/Kiritimati", rng(time.Monday, hm(8, 0), hm(17, 0)))
	// Pacific/Pago_Pago is UTC-11: a local Sunday evening is the UTC Monday.
	pagoPago := mustSchedule(t, "Pacific/Pago_Pago", rng(time.Sunday, hm(18, 0), hm(22, 0)))

	cases := []struct {
		name string
		s    domain.Schedule
		now  time.Time
		want domain.ScheduleAnswer
	}{
		{"Douala 07:30 UTC is 08:30 local", douala, utc(2026, 12, 28, 7, 30), domain.ScheduleOpen},
		{"Douala 06:59 UTC is 07:59 local", douala, utc(2026, 12, 28, 6, 59), domain.ScheduleClosed},
		{"Douala 16:00 UTC is 17:00 local", douala, utc(2026, 12, 28, 16, 0), domain.ScheduleClosed},

		{"Paris Saturday before the change is CET", parisNight, utc(2026, 3, 28, 7, 0), domain.ScheduleOpen},
		{"Paris Saturday 06:59 UTC is 07:59 CET", parisNight, utc(2026, 3, 28, 6, 59), domain.ScheduleClosed},
		{"spring: 01:59 CET is before the range", parisNight, utc(2026, 3, 29, 0, 59), domain.ScheduleClosed},
		{"spring: the gap jumps into the range at 03:00 CEST", parisNight, utc(2026, 3, 29, 1, 0), domain.ScheduleOpen},
		{"spring: 03:59 CEST is open", parisNight, utc(2026, 3, 29, 1, 59), domain.ScheduleOpen},
		{"spring: 04:00 CEST closes after one real hour", parisNight, utc(2026, 3, 29, 2, 0), domain.ScheduleClosed},
		{"spring: 08:30 CEST is 06:30 UTC", parisDay, utc(2026, 3, 29, 6, 30), domain.ScheduleOpen},
		{"spring: 07:30 CEST is 05:30 UTC", parisDay, utc(2026, 3, 29, 5, 30), domain.ScheduleClosed},

		{"autumn: 01:59 CEST is before the range", parisOverlap, utc(2026, 10, 24, 23, 59), domain.ScheduleClosed},
		{"autumn: first 02:00 (CEST) opens", parisOverlap, utc(2026, 10, 25, 0, 0), domain.ScheduleOpen},
		{"autumn: first 02:59 (CEST) is open", parisOverlap, utc(2026, 10, 25, 0, 59), domain.ScheduleOpen},
		{"autumn: second 02:00 (CET) is open again", parisOverlap, utc(2026, 10, 25, 1, 0), domain.ScheduleOpen},
		{"autumn: second 02:59 (CET) is open", parisOverlap, utc(2026, 10, 25, 1, 59), domain.ScheduleOpen},
		{"autumn: 03:00 CET closes after two real hours", parisOverlap, utc(2026, 10, 25, 2, 0), domain.ScheduleClosed},
		{"autumn: 08:00 CET is 07:00 UTC", parisDay, utc(2026, 10, 25, 7, 0), domain.ScheduleOpen},
		{"autumn: 07:59 CET is 06:59 UTC", parisDay, utc(2026, 10, 25, 6, 59), domain.ScheduleClosed},

		{"Kiritimati: UTC Sunday 19:00 is local Monday 09:00", kiritimati, utc(2026, 12, 27, 19, 0), domain.ScheduleOpen},
		{"Kiritimati: UTC Monday 09:00 is local Monday 23:00", kiritimati, utc(2026, 12, 28, 9, 0), domain.ScheduleClosed},
		{"Pago Pago: UTC Monday 06:00 is local Sunday 19:00", pagoPago, utc(2026, 12, 28, 6, 0), domain.ScheduleOpen},
		{"Pago Pago: UTC Sunday 19:00 is local Sunday 08:00", pagoPago, utc(2026, 12, 27, 19, 0), domain.ScheduleClosed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.s.Evaluate(tc.now, noHolidays))
		})
	}
}

func TestSchedule_HolidayMatchesTheLocalDate(t *testing.T) {
	// Africa/Douala is UTC+1, open around the clock on every weekday.
	var all []domain.ScheduleRange
	for wd := time.Sunday; wd <= time.Saturday; wd++ {
		all = append(all, rng(wd, 0, 1440))
	}
	s := mustSchedule(t, "Africa/Douala", all...)
	var asked []string
	christmas := func(date string) bool {
		asked = append(asked, date)
		return date == "2026-12-25"
	}

	assert.Equal(t, domain.ScheduleHoliday, s.Evaluate(utc(2026, 12, 24, 23, 30), christmas),
		"23:30 UTC on the 24th is 00:30 on the 25th locally")
	assert.Equal(t, "2026-12-25", asked[len(asked)-1], "the holiday is asked for the local date")
	assert.Equal(t, domain.ScheduleOpen, s.Evaluate(utc(2026, 12, 25, 23, 30), christmas),
		"23:30 UTC on the 25th is already the 26th locally")
	assert.Equal(t, domain.ScheduleHoliday, s.Evaluate(utc(2026, 12, 25, 12, 0), christmas))

	closedHours := mustSchedule(t, "Africa/Douala", rng(time.Friday, hm(8, 0), hm(17, 0)))
	assert.Equal(t, domain.ScheduleHoliday, closedHours.Evaluate(utc(2026, 12, 25, 20, 0), christmas),
		"a holiday answers holiday outside open hours too")
	assert.Equal(t, domain.ScheduleOpen, s.Evaluate(utc(2026, 12, 25, 12, 0), nil), "nil holidays is no holiday")
}

func TestSchedule_CrossMidnightRangeOpensIntoNextWeekday(t *testing.T) {
	// Friday 22:00 to 02:00: it opens on Friday and runs into Saturday.
	// 2027-01-01 is a Friday.
	s := mustSchedule(t, "UTC", rng(time.Friday, hm(22, 0), hm(2, 0)))
	// Saturday 22:00 to 01:00 wraps the week into Sunday.
	wrap := mustSchedule(t, "UTC", rng(time.Saturday, hm(22, 0), hm(1, 0)))

	cases := []struct {
		name string
		s    domain.Schedule
		now  time.Time
		want domain.ScheduleAnswer
	}{
		{"Friday 21:59", s, utc(2027, 1, 1, 21, 59), domain.ScheduleClosed},
		{"Friday 22:00", s, utc(2027, 1, 1, 22, 0), domain.ScheduleOpen},
		{"Friday 23:59", s, utc(2027, 1, 1, 23, 59), domain.ScheduleOpen},
		{"Saturday 00:00", s, utc(2027, 1, 2, 0, 0), domain.ScheduleOpen},
		{"Saturday 01:59", s, utc(2027, 1, 2, 1, 59), domain.ScheduleOpen},
		{"Saturday 02:00", s, utc(2027, 1, 2, 2, 0), domain.ScheduleClosed},
		{"Friday 01:00 belongs to Thursday night", s, utc(2027, 1, 1, 1, 0), domain.ScheduleClosed},
		{"Saturday 22:00", wrap, utc(2027, 1, 2, 22, 0), domain.ScheduleOpen},
		{"Sunday 00:30 across the week end", wrap, utc(2027, 1, 3, 0, 30), domain.ScheduleOpen},
		{"Sunday 01:00", wrap, utc(2027, 1, 3, 1, 0), domain.ScheduleClosed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.s.Evaluate(tc.now, noHolidays))
		})
	}
}

func TestSchedule_OverrideStates(t *testing.T) {
	// Europe/Paris, Monday to Friday 08:00-17:00. 2026-03-27 is a Friday;
	// the clocks spring forward on Sunday 2026-03-29, so Monday 08:00 CEST
	// is 06:00 UTC while Friday 08:00 CET was 07:00 UTC.
	base := mustSchedule(t, "Europe/Paris", mondayToFriday(hm(8, 0), hm(17, 0))...)
	christmas := func(date string) bool { return date == "2026-03-27" }

	fridayOpen := utc(2026, 3, 27, 9, 0)    // 10:00 CET, open
	fridayClosed := utc(2026, 3, 27, 18, 0) // 19:00 CET, closed
	saturday := utc(2026, 3, 28, 12, 0)
	mondayBefore := utc(2026, 3, 30, 5, 59) // 07:59 CEST
	mondayOpening := utc(2026, 3, 30, 6, 0) // 08:00 CEST
	mondayClosing := utc(2026, 3, 30, 15, 0)

	t.Run("none follows the ranges", func(t *testing.T) {
		s, err := base.SetOverride(domain.OverrideNone, fridayOpen)
		require.NoError(t, err)
		assert.Equal(t, domain.OverrideNone, s.Override())
		assert.True(t, s.OverrideUntil().IsZero())
		assert.Equal(t, domain.ScheduleOpen, s.Evaluate(fridayOpen, noHolidays))
		assert.Equal(t, domain.ScheduleClosed, s.Evaluate(saturday, noHolidays))
	})

	t.Run("open wins over ranges and holidays and does not expire", func(t *testing.T) {
		s, err := base.SetOverride(domain.OverrideOpen, fridayOpen)
		require.NoError(t, err)
		assert.True(t, s.OverrideUntil().IsZero())
		for _, now := range []time.Time{fridayClosed, saturday, mondayBefore, mondayClosing.AddDate(0, 1, 0)} {
			assert.Equal(t, domain.ScheduleOpen, s.Evaluate(now, noHolidays), now)
		}
		assert.Equal(t, domain.ScheduleOpen, s.Evaluate(fridayOpen, christmas))
	})

	t.Run("closed wins over ranges and holidays and does not expire", func(t *testing.T) {
		s, err := base.SetOverride(domain.OverrideClosed, fridayOpen)
		require.NoError(t, err)
		for _, now := range []time.Time{fridayOpen, mondayOpening, mondayOpening.AddDate(0, 1, 0)} {
			assert.Equal(t, domain.ScheduleClosed, s.Evaluate(now, noHolidays), now)
		}
		assert.Equal(t, domain.ScheduleClosed, s.Evaluate(fridayOpen, christmas))
	})

	t.Run("closed_until_next clears at the next opening across a weekend and a DST change", func(t *testing.T) {
		s, err := base.SetOverride(domain.OverrideClosedUntilNext, fridayOpen)
		require.NoError(t, err)
		assert.Equal(t, domain.OverrideClosedUntilNext, s.Override())
		assert.True(t, s.OverrideUntil().Equal(mondayOpening), "until %s", s.OverrideUntil())
		assert.Equal(t, domain.ScheduleClosed, s.Evaluate(fridayOpen, noHolidays), "closed during open hours")
		assert.Equal(t, domain.ScheduleClosed, s.Evaluate(fridayOpen, christmas), "closed wins over a holiday")
		assert.Equal(t, domain.ScheduleClosed, s.Evaluate(saturday, noHolidays))
		assert.Equal(t, domain.ScheduleClosed, s.Evaluate(mondayBefore, noHolidays))
		assert.Equal(t, domain.ScheduleOpen, s.Evaluate(mondayOpening, noHolidays), "the schedule applies again")
		assert.Equal(t, domain.ScheduleClosed, s.Evaluate(utc(2026, 3, 30, 15, 0), noHolidays), "and closes as scheduled")
	})

	t.Run("open_until_next set in closed hours stays open until the next closing", func(t *testing.T) {
		s, err := base.SetOverride(domain.OverrideOpenUntilNext, fridayClosed)
		require.NoError(t, err)
		assert.True(t, s.OverrideUntil().Equal(mondayClosing), "until %s", s.OverrideUntil())
		assert.Equal(t, domain.ScheduleOpen, s.Evaluate(fridayClosed, noHolidays))
		assert.Equal(t, domain.ScheduleOpen, s.Evaluate(saturday, noHolidays))
		assert.Equal(t, domain.ScheduleOpen, s.Evaluate(mondayClosing.Add(-time.Minute), noHolidays))
		assert.Equal(t, domain.ScheduleClosed, s.Evaluate(mondayClosing, noHolidays), "the schedule applies again")
	})

	t.Run("open_until_next set in open hours clears at today's closing", func(t *testing.T) {
		s, err := base.SetOverride(domain.OverrideOpenUntilNext, fridayOpen)
		require.NoError(t, err)
		fridayClosing := utc(2026, 3, 27, 16, 0) // 17:00 CET
		assert.True(t, s.OverrideUntil().Equal(fridayClosing), "until %s", s.OverrideUntil())
		assert.Equal(t, domain.ScheduleOpen, s.Evaluate(fridayOpen, christmas), "open wins over a holiday")
		assert.Equal(t, domain.ScheduleClosed, s.Evaluate(fridayClosing, noHolidays))
	})

	t.Run("an opening that falls in the spring gap clears at the first instant after it", func(t *testing.T) {
		gap := mustSchedule(t, "Europe/Paris", rng(time.Sunday, hm(2, 30), hm(10, 0)))
		s, err := gap.SetOverride(domain.OverrideClosedUntilNext, utc(2026, 3, 28, 12, 0))
		require.NoError(t, err)
		assert.True(t, s.OverrideUntil().Equal(utc(2026, 3, 29, 1, 0)), "until %s (03:00 CEST)", s.OverrideUntil())
	})

	t.Run("an until form with no transition ahead is refused", func(t *testing.T) {
		empty := mustSchedule(t, "UTC")
		_, err := empty.SetOverride(domain.OverrideOpenUntilNext, fridayOpen)
		require.ErrorIs(t, err, domain.ErrScheduleNoTransition)
		_, err = empty.SetOverride(domain.OverrideClosedUntilNext, fridayOpen)
		require.ErrorIs(t, err, domain.ErrScheduleNoTransition)
	})

	t.Run("an unknown override is refused", func(t *testing.T) {
		_, err := base.SetOverride(domain.ScheduleOverride("maybe"), fridayOpen)
		require.ErrorIs(t, err, domain.ErrScheduleOverrideInvalid)
	})
}

func TestNewSchedule_RefusesInvalidInput(t *testing.T) {
	cases := []struct {
		name   string
		zone   string
		ranges []domain.ScheduleRange
		err    error
	}{
		{"empty zone", "", nil, domain.ErrScheduleZoneInvalid},
		{"Local is not a zone", "Local", nil, domain.ErrScheduleZoneInvalid},
		{"unknown zone", "Mars/Olympus_Mons", nil, domain.ErrScheduleZoneInvalid},
		{"weekday below 0", "UTC", []domain.ScheduleRange{rng(-1, 0, 60)}, domain.ErrScheduleRangeInvalid},
		{"weekday above 6", "UTC", []domain.ScheduleRange{rng(7, 0, 60)}, domain.ErrScheduleRangeInvalid},
		{"negative start", "UTC", []domain.ScheduleRange{rng(time.Monday, -1, 60)}, domain.ErrScheduleRangeInvalid},
		{"start at 1440", "UTC", []domain.ScheduleRange{rng(time.Monday, 1440, 60)}, domain.ErrScheduleRangeInvalid},
		{"end past 1440", "UTC", []domain.ScheduleRange{rng(time.Monday, 0, 1441)}, domain.ErrScheduleRangeInvalid},
		{"empty range", "UTC", []domain.ScheduleRange{rng(time.Monday, 480, 480)}, domain.ErrScheduleRangeEmpty},
		{"overlap on a weekday", "UTC", []domain.ScheduleRange{
			rng(time.Monday, hm(8, 0), hm(12, 0)), rng(time.Monday, hm(11, 0), hm(13, 0)),
		}, domain.ErrScheduleRangesOverlap},
		{"cross-midnight overlaps the next weekday", "UTC", []domain.ScheduleRange{
			rng(time.Monday, hm(22, 0), hm(2, 0)), rng(time.Tuesday, hm(1, 0), hm(3, 0)),
		}, domain.ErrScheduleRangesOverlap},
		{"Saturday night overlaps Sunday across the week end", "UTC", []domain.ScheduleRange{
			rng(time.Saturday, hm(23, 0), hm(1, 0)), rng(time.Sunday, hm(0, 30), hm(2, 0)),
		}, domain.ErrScheduleRangesOverlap},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := domain.NewSchedule(tc.zone, tc.ranges)
			require.ErrorIs(t, err, tc.err)
		})
	}

	t.Run("abutting ranges, a midnight end and no ranges are accepted", func(t *testing.T) {
		s, err := domain.NewSchedule("Europe/Paris", []domain.ScheduleRange{
			rng(time.Monday, hm(8, 0), hm(12, 0)), rng(time.Monday, hm(12, 0), 1440),
			rng(time.Tuesday, hm(22, 0), 0),
		})
		require.NoError(t, err)
		assert.Equal(t, "Europe/Paris", s.Zone())
		assert.Len(t, s.Ranges(), 3)
		_, err = domain.NewSchedule("UTC", nil)
		require.NoError(t, err)
	})
}
