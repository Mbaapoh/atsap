package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

// Scenarios (pbx-core/call-flows): "Closed hours and holidays use the closed
// destination" and "Rolling back to an old revision" (design D3, D5; task
// 1.5). The calendar the telephony session's pinned revision is stepped
// with answers a converted v1 row's synthetic schedule exactly as the v1
// router did, through domain.EvaluateV1Schedule: the UTC window on every
// day, the tenant's holiday first. An id that is not a v1 window is closed
// until stored schedules exist (task 2), never open by accident.
func TestFlowCalendar_V1WindowAndHolidayAnswerLikeTheV1Router(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 12, 24, h, m, 0, 0, time.UTC) }
	noHoliday := func(time.Time) bool { return false }
	holiday := func(now time.Time) bool { return now.UTC().Format("2006-01-02") == "2026-12-24" }

	cases := []struct {
		name      string
		id        string
		now       time.Time
		isHoliday func(time.Time) bool
		want      domain.ScheduleAnswer
	}{
		{"inside the day window", domain.V1ScheduleID(480, 1080), at(9, 0), noHoliday, domain.ScheduleOpen},
		{"window start is inclusive", domain.V1ScheduleID(480, 1080), at(8, 0), noHoliday, domain.ScheduleOpen},
		{"window end is exclusive", domain.V1ScheduleID(480, 1080), at(18, 0), noHoliday, domain.ScheduleClosed},
		{"overnight window after start", domain.V1ScheduleID(1320, 360), at(23, 0), noHoliday, domain.ScheduleOpen},
		{"overnight window before end", domain.V1ScheduleID(1320, 360), at(5, 59), noHoliday, domain.ScheduleOpen},
		{"overnight window midday", domain.V1ScheduleID(1320, 360), at(12, 0), noHoliday, domain.ScheduleClosed},
		{"start equals end is open all day", domain.V1ScheduleID(0, 0), at(3, 0), noHoliday, domain.ScheduleOpen},
		{"a holiday wins over open hours", domain.V1ScheduleID(480, 1080), at(9, 0), holiday, domain.ScheduleHoliday},
		{"a nil holiday function is no holiday", domain.V1ScheduleID(480, 1080), at(9, 0), nil, domain.ScheduleOpen},
		{"a non-v1 id is closed", "3f1c2b9e-0000-0000-0000-000000000000", at(9, 0), noHoliday, domain.ScheduleClosed},
		{"a non-canonical v1 spelling is closed", "v1-utc-480-1080", at(9, 0), noHoliday, domain.ScheduleClosed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var cal domain.Calendar = domain.FlowCalendar{IsHoliday: tc.isHoliday}
			assert.Equal(t, tc.want, cal.Evaluate(tc.id, tc.now))
			if want, ok := domain.EvaluateV1Schedule(tc.id, tc.now, tc.isHoliday != nil && tc.isHoliday(tc.now)); ok {
				assert.Equal(t, want, cal.Evaluate(tc.id, tc.now), "the calendar is EvaluateV1Schedule for a v1 id")
			}
		})
	}
}

// The empty-closed-branch case of D3 "as built", end to end through the
// production calendar: a v1 row with no closed extension, stepped at a
// closed instant, hangs up ivr_unroutable (it no longer refuses at the
// router), and on a holiday it does the same.
func TestFlowCalendar_ConvertedV1WithoutClosedHangsUpUnroutable(t *testing.T) {
	open := extID(t, "00000000-0000-0000-0000-0000000000a1")
	g, err := domain.ConvertV1(domain.FlowConfig{OpenExtensionID: &open, BusinessStartMinute: 480, BusinessEndMinute: 1080})
	if !assert.NoError(t, err) {
		return
	}
	for name, cal := range map[string]domain.FlowCalendar{
		"closed hours": {IsHoliday: func(time.Time) bool { return false }},
		"holiday":      {IsHoliday: func(time.Time) bool { return true }},
	} {
		t.Run(name, func(t *testing.T) {
			now := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)
			if name == "holiday" {
				now = time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
			}
			_, _, cmds := domain.Step(g, g.Entry, 0, domain.Event{Kind: domain.EventEntered}, now, noNumbers{cal})
			assert.Equal(t, []domain.Command{{Kind: domain.CommandHangup, Reason: domain.ReasonIVRUnroutable}}, cmds)
		})
	}
}

// Task 2.2: the calendar answers a stored schedule id with the schedule
// pinned for the call, holidays matched on the schedule's local date; an
// id it was not given is closed; v1 synthetic ids keep the UTC answer.
func TestFlowCalendar_StoredScheduleAnswersInItsZoneWithLocalHolidays(t *testing.T) {
	const id = "3f1c2b9e-0000-0000-0000-000000000001"
	douala, err := domain.NewSchedule("Africa/Douala", []domain.ScheduleRange{{Weekday: time.Thursday, StartMinute: 480, EndMinute: 1020}})
	require.NoError(t, err)
	// 2026-12-24 is a Thursday; Douala is UTC+1.
	christmas := func(local string) bool { return local == "2026-12-25" }
	cal := domain.FlowCalendar{
		Schedules:   map[string]domain.Schedule{id: douala},
		IsHolidayOn: christmas,
		IsHoliday:   func(now time.Time) bool { return now.UTC().Format(time.DateOnly) == "2026-12-25" },
	}
	at := func(h, m int) time.Time { return time.Date(2026, 12, 24, h, m, 0, 0, time.UTC) }

	assert.Equal(t, domain.ScheduleOpen, cal.Evaluate(id, at(7, 30)), "08:30 local is open")
	assert.Equal(t, domain.ScheduleClosed, cal.Evaluate(id, at(6, 30)), "07:30 local is closed")
	assert.Equal(t, domain.ScheduleHoliday, cal.Evaluate(id, at(23, 30)), "already the 25th locally")
	assert.Equal(t, domain.ScheduleClosed, cal.Evaluate("3f1c2b9e-0000-0000-0000-000000000002", at(9, 0)), "an id not pinned is closed")
	assert.Equal(t, domain.ScheduleOpen, cal.Evaluate(domain.V1ScheduleID(480, 1080), at(9, 0)), "v1 ids still work")
	assert.Equal(t, domain.ScheduleOpen, cal.Evaluate(domain.V1ScheduleID(0, 0), at(23, 30)), "v1 holidays stay on the UTC date")

	forced, err := douala.SetOverride(domain.OverrideClosed, at(7, 0))
	require.NoError(t, err)
	cal.Schedules[id] = forced
	assert.Equal(t, domain.ScheduleClosed, cal.Evaluate(id, at(9, 0)), "the override wins")
}
