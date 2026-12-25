package domain

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// ScheduleRange is one weekly opening in the schedule's zone (design D4):
// it opens on Weekday at StartMinute and closes at EndMinute, start
// inclusive and end exclusive, on the local wall clock. An EndMinute below
// StartMinute crosses midnight into the next weekday (Saturday runs into
// Sunday); 1440 closes at midnight.
type ScheduleRange struct {
	Weekday     time.Weekday
	StartMinute int
	EndMinute   int
}

// ScheduleOverride is an administrator's manual state (design D4).
type ScheduleOverride string

// Overrides. The "until next" forms clear themselves at the next scheduled
// transition that undoes them: closed_until_next at the next opening,
// open_until_next at the next closing.
const (
	OverrideNone            ScheduleOverride = "none"
	OverrideOpen            ScheduleOverride = "open"
	OverrideClosed          ScheduleOverride = "closed"
	OverrideOpenUntilNext   ScheduleOverride = "open_until_next"
	OverrideClosedUntilNext ScheduleOverride = "closed_until_next"
)

// Schedule refusals.
var (
	ErrScheduleZoneInvalid     = errors.New("schedule time zone must be an IANA zone name")
	ErrScheduleRangeInvalid    = errors.New("schedule range needs a weekday 0-6, a start minute 0-1439 and an end minute 0-1440")
	ErrScheduleRangeEmpty      = errors.New("schedule range is empty: start equals end")
	ErrScheduleRangesOverlap   = errors.New("schedule ranges overlap")
	ErrScheduleOverrideInvalid = errors.New("schedule override must be none, open, closed, open_until_next or closed_until_next")
	ErrScheduleNoTransition    = errors.New("schedule has no scheduled transition for the override to clear at")
)

const (
	minutesPerDay  = 1440
	minutesPerWeek = 7 * minutesPerDay
	// transitionHorizon bounds the search for the next transition: a weekly
	// schedule that has one has it within a week plus a DST shift.
	transitionHorizon = 8 * 24 * time.Hour
)

// Schedule is a weekly set of opening ranges in an IANA time zone with a
// manual override (design D4). Evaluation converts the instant into the
// zone, so DST is the zone database's business: a range is read on the
// local wall clock, so an hour lost in the spring gap is lost from the
// range and an hour repeated in the autumn overlap is open twice.
type Schedule struct {
	zoneName      string
	loc           *time.Location
	ranges        []ScheduleRange
	override      ScheduleOverride
	overrideUntil time.Time
}

// NewSchedule validates a schedule without an override. The zone is
// required: inheriting the tenant's zone is the caller's job. No ranges is
// allowed and is always closed.
func NewSchedule(zone string, ranges []ScheduleRange) (Schedule, error) {
	if zone == "" || zone == "Local" {
		return Schedule{}, fmt.Errorf("%w: %q", ErrScheduleZoneInvalid, zone)
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return Schedule{}, fmt.Errorf("%w: %q", ErrScheduleZoneInvalid, zone)
	}
	for i, r := range ranges {
		if r.Weekday < time.Sunday || r.Weekday > time.Saturday ||
			r.StartMinute < 0 || r.StartMinute >= minutesPerDay ||
			r.EndMinute < 0 || r.EndMinute > minutesPerDay {
			return Schedule{}, fmt.Errorf("%w: range %d", ErrScheduleRangeInvalid, i+1)
		}
		if r.StartMinute == r.EndMinute {
			return Schedule{}, fmt.Errorf("%w: range %d", ErrScheduleRangeEmpty, i+1)
		}
	}
	if i, j, ok := overlappingRanges(ranges); ok {
		return Schedule{}, fmt.Errorf("%w: ranges %d and %d", ErrScheduleRangesOverlap, i+1, j+1)
	}
	return Schedule{zoneName: zone, loc: loc, ranges: slices.Clone(ranges), override: OverrideNone}, nil
}

// RestoreSchedule rebuilds a stored schedule with its override (task 2.2).
// It validates like NewSchedule and also the stored override: one of the
// five states, and an end instant present exactly for the "until next"
// forms. It does not recompute the end: an expired "until next" is kept
// as stored and simply no longer applies (see ActiveOverride).
func RestoreSchedule(zone string, ranges []ScheduleRange, override ScheduleOverride, until time.Time) (Schedule, error) {
	s, err := NewSchedule(zone, ranges)
	if err != nil {
		return Schedule{}, err
	}
	switch override {
	case OverrideNone, OverrideOpen, OverrideClosed:
		if !until.IsZero() {
			return Schedule{}, fmt.Errorf("%w: %q has no end time", ErrScheduleOverrideInvalid, override)
		}
	case OverrideOpenUntilNext, OverrideClosedUntilNext:
		if until.IsZero() {
			return Schedule{}, fmt.Errorf("%w: %q needs an end time", ErrScheduleOverrideInvalid, override)
		}
	default:
		return Schedule{}, fmt.Errorf("%w: %q", ErrScheduleOverrideInvalid, override)
	}
	s.override, s.overrideUntil = override, until
	return s, nil
}

// ActiveOverride is the override in force at now and, for an "until
// next" form, when it clears. An "until next" override whose end has
// passed is reported as none (AC-10.9).
func (s Schedule) ActiveOverride(now time.Time) (ScheduleOverride, time.Time) {
	o := s.Override()
	if (o == OverrideOpenUntilNext || o == OverrideClosedUntilNext) && !now.Before(s.overrideUntil) {
		return OverrideNone, time.Time{}
	}
	return o, s.overrideUntil
}

// Zone is the schedule's IANA zone name.
func (s Schedule) Zone() string { return s.zoneName }

// Ranges returns a copy of the schedule's ranges.
func (s Schedule) Ranges() []ScheduleRange { return slices.Clone(s.ranges) }

// Override is the schedule's manual state.
func (s Schedule) Override() ScheduleOverride {
	if s.override == "" {
		return OverrideNone
	}
	return s.override
}

// OverrideUntil is when an "until next" override clears; zero otherwise.
func (s Schedule) OverrideUntil() time.Time { return s.overrideUntil }

// SetOverride returns the schedule with the override set at now. An
// "until next" form records the instant it clears: the next opening for
// closed_until_next, the next closing for open_until_next. It is refused
// when the ranges have no such transition ahead.
func (s Schedule) SetOverride(o ScheduleOverride, now time.Time) (Schedule, error) {
	s.overrideUntil = time.Time{}
	switch o {
	case OverrideNone, OverrideOpen, OverrideClosed:
	case OverrideOpenUntilNext, OverrideClosedUntilNext:
		until, ok := s.nextTransition(now, o == OverrideClosedUntilNext)
		if !ok {
			return Schedule{}, ErrScheduleNoTransition
		}
		s.overrideUntil = until
	default:
		return Schedule{}, fmt.Errorf("%w: %q", ErrScheduleOverrideInvalid, o)
	}
	s.override = o
	return s, nil
}

// Evaluate answers the schedule at now. An active override wins over the
// ranges and holidays; otherwise a holiday on the local date answers
// ScheduleHoliday, then the ranges decide. isHoliday is asked with the
// local date as YYYY-MM-DD; nil means no holidays.
func (s Schedule) Evaluate(now time.Time, isHoliday func(localDate string) bool) ScheduleAnswer {
	if s.loc == nil {
		return ScheduleClosed // the zero Schedule was never validated
	}
	switch s.override {
	case OverrideOpen:
		return ScheduleOpen
	case OverrideClosed:
		return ScheduleClosed
	case OverrideOpenUntilNext:
		if now.Before(s.overrideUntil) {
			return ScheduleOpen
		}
	case OverrideClosedUntilNext:
		if now.Before(s.overrideUntil) {
			return ScheduleClosed
		}
	}
	if isHoliday != nil && isHoliday(now.In(s.loc).Format(time.DateOnly)) {
		return ScheduleHoliday
	}
	if s.openAt(now) {
		return ScheduleOpen
	}
	return ScheduleClosed
}

// openAt says whether a range covers now on the local wall clock.
func (s Schedule) openAt(now time.Time) bool {
	local := now.In(s.loc)
	wd := local.Weekday()
	minute := local.Hour()*60 + local.Minute()
	for _, r := range s.ranges {
		if r.EndMinute > r.StartMinute {
			if wd == r.Weekday && minute >= r.StartMinute && minute < r.EndMinute {
				return true
			}
			continue
		}
		if (wd == r.Weekday && minute >= r.StartMinute) || (wd == (r.Weekday+1)%7 && minute < r.EndMinute) {
			return true
		}
	}
	return false
}

// nextTransition finds the first instant after now at which the schedule
// opens (toOpen) or closes. Candidates are every range edge on the local
// dates around the horizon plus the zone's offset changes, so an edge that
// falls in a DST gap is found at the first instant after the gap.
func (s Schedule) nextTransition(now time.Time, toOpen bool) (time.Time, bool) {
	if s.loc == nil {
		return time.Time{}, false
	}
	horizon := now.Add(transitionHorizon)
	var candidates []time.Time
	local := now.In(s.loc)
	for d := -1; d <= 9; d++ {
		day := time.Date(local.Year(), local.Month(), local.Day()+d, 0, 0, 0, 0, s.loc)
		for _, r := range s.ranges {
			if day.Weekday() != r.Weekday {
				continue
			}
			candidates = append(candidates, atMinute(day, 0, r.StartMinute, s.loc))
			endDay := 0
			if r.EndMinute < r.StartMinute {
				endDay = 1
			}
			candidates = append(candidates, atMinute(day, endDay, r.EndMinute, s.loc))
		}
	}
	for t := now.In(s.loc); t.Before(horizon); {
		_, end := t.ZoneBounds()
		if end.IsZero() || !end.After(t) {
			break
		}
		candidates = append(candidates, end)
		t = end
	}
	slices.SortFunc(candidates, func(a, b time.Time) int { return a.Compare(b) })
	for _, c := range candidates {
		if !c.After(now) || c.After(horizon) {
			continue
		}
		if s.openAt(c) == toOpen && s.openAt(c.Add(-time.Nanosecond)) != toOpen {
			return c, true
		}
	}
	return time.Time{}, false
}

// atMinute is the local wall-clock instant minute minutes into the day
// dayOffset days after day; time.Date normalises a time in a DST gap.
func atMinute(day time.Time, dayOffset, minute int, loc *time.Location) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day()+dayOffset, minute/60, minute%60, 0, 0, loc)
}

// overlappingRanges reports the first pair of ranges that share a minute of
// the week, a cross-midnight range wrapping Saturday into Sunday.
func overlappingRanges(ranges []ScheduleRange) (i, j int, ok bool) {
	type segment struct{ owner, from, to int }
	var segs []segment
	for k, r := range ranges {
		from := int(r.Weekday)*minutesPerDay + r.StartMinute
		to := int(r.Weekday)*minutesPerDay + r.EndMinute
		if r.EndMinute < r.StartMinute {
			to += minutesPerDay
		}
		if to > minutesPerWeek {
			segs = append(segs, segment{k, from, minutesPerWeek}, segment{k, 0, to - minutesPerWeek})
			continue
		}
		segs = append(segs, segment{k, from, to})
	}
	for a := range segs {
		for b := a + 1; b < len(segs); b++ {
			x, y := segs[a], segs[b]
			if x.owner != y.owner && x.from < y.to && y.from < x.to {
				return x.owner, y.owner, true
			}
		}
	}
	return 0, 0, false
}
