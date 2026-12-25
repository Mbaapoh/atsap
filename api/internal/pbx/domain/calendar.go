package domain

import "time"

// FlowCalendar is the production Calendar a pinned revision is stepped
// with (design D3, D5). It answers a converted v1 row's synthetic schedule
// exactly as the v1 router did, through EvaluateV1Schedule: the tenant's
// holiday first, then the UTC window on every day. Stored schedules come
// with task 2; until then any other id is closed, never open by accident.
type FlowCalendar struct {
	// IsHoliday says whether now falls on one of the tenant's holidays.
	// Nil means no holidays.
	IsHoliday func(now time.Time) bool
}

var _ Calendar = FlowCalendar{}

// Evaluate answers the schedule at now.
func (c FlowCalendar) Evaluate(scheduleID string, now time.Time) ScheduleAnswer {
	holiday := c.IsHoliday != nil && c.IsHoliday(now)
	if answer, ok := EvaluateV1Schedule(scheduleID, now, holiday); ok {
		return answer
	}
	return ScheduleClosed
}
