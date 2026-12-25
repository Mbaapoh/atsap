package domain

import "time"

// FlowCalendar is the production Calendar a pinned revision is stepped
// with (design D3, D4, D5). It answers a converted v1 row's synthetic
// schedule exactly as the v1 router did, through EvaluateV1Schedule: the
// tenant's holiday on the UTC date first, then the UTC window on every
// day. Any other id is a stored schedule, answered from Schedules in the
// schedule's own zone with holidays matched on its local date. The
// application loads Schedules when the call arrives, so they are pinned
// for the call like the revision and the domain does no I/O. An id it was
// not given (deleted, foreign or unknown) is closed, never open by
// accident.
type FlowCalendar struct {
	// IsHoliday says whether now falls on one of the tenant's holidays by
	// its UTC date, as the v1 router judged it. Nil means no holidays.
	IsHoliday func(now time.Time) bool
	// Schedules are the stored schedules the revision names, by id.
	Schedules map[string]Schedule
	// IsHolidayOn says whether a local date (YYYY-MM-DD) is one of the
	// tenant's holidays. Nil means no holidays.
	IsHolidayOn func(localDate string) bool
}

var _ Calendar = FlowCalendar{}

// Evaluate answers the schedule at now.
func (c FlowCalendar) Evaluate(scheduleID string, now time.Time) ScheduleAnswer {
	if _, _, ok := parseV1ScheduleID(scheduleID); ok {
		holiday := c.IsHoliday != nil && c.IsHoliday(now)
		answer, _ := EvaluateV1Schedule(scheduleID, now, holiday)
		return answer
	}
	if s, ok := c.Schedules[scheduleID]; ok {
		return s.Evaluate(now, c.IsHolidayOn)
	}
	return ScheduleClosed
}
