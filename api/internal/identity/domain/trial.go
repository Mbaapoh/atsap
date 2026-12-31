package domain

import (
	"errors"
	"time"
)

// TrialState is where a signed-up tenant's trial stands (design D4).
type TrialState string

// Trial states.
const (
	TrialActive    TrialState = "TRIAL"
	TrialExpired   TrialState = "EXPIRED"
	TrialPurgeDue  TrialState = "PURGE_DUE"
	TrialConverted TrialState = "CONVERTED"
)

// Valid reports whether s is a recognised state.
func (s TrialState) Valid() bool {
	switch s {
	case TrialActive, TrialExpired, TrialPurgeDue, TrialConverted:
		return true
	}
	return false
}

// Bounds of the installation's trial settings, the same as the CHECK
// constraints on installation_signup_settings (design D3).
const (
	MinTrialDays            = 1
	MaxTrialDays            = 90
	MinTrialExtensions      = 1
	MaxTrialExtensions      = 50
	MinTrialConcurrentCalls = 1
	MaxTrialConcurrentCalls = 20
	DefaultTrialDays        = 14
	DefaultTrialExtensions  = 5
	DefaultTrialCalls       = 2
)

// ErrTrialTermsOutOfRange is returned for settings outside the bounds.
var ErrTrialTermsOutOfRange = errors.New("trial length or limits out of range")

// TrialTerms is what a new trial gets, read from the installation's
// sign-up settings at the moment of sign-up. A later change to the
// settings does not alter trials that already exist.
type TrialTerms struct {
	Days               int
	MaxExtensions      int
	MaxConcurrentCalls int
}

// DefaultTrialTerms is the default settings row: 14 days, 5 extensions,
// 2 concurrent calls.
func DefaultTrialTerms() TrialTerms {
	return TrialTerms{Days: DefaultTrialDays, MaxExtensions: DefaultTrialExtensions, MaxConcurrentCalls: DefaultTrialCalls}
}

// Validate checks the terms are within the settings' bounds.
func (t TrialTerms) Validate() error {
	if t.Days < MinTrialDays || t.Days > MaxTrialDays ||
		t.MaxExtensions < MinTrialExtensions || t.MaxExtensions > MaxTrialExtensions ||
		t.MaxConcurrentCalls < MinTrialConcurrentCalls || t.MaxConcurrentCalls > MaxTrialConcurrentCalls {
		return ErrTrialTermsOutOfRange
	}
	return nil
}

// Trial is a trial's state and limits as the creation path writes them.
// Outbound calling starts unapproved; MaxExtensions and
// MaxConcurrentCalls become nil on conversion.
type Trial struct {
	State              TrialState
	StartedAt          time.Time
	EndsAt             time.Time
	MaxExtensions      *int
	MaxConcurrentCalls *int
	OutboundApproved   bool
}

// NewTrial starts a trial under these terms at now. The end is now plus
// Days whole days (24 hours each, so it does not move with daylight
// saving).
func (t TrialTerms) NewTrial(now time.Time) (Trial, error) {
	if err := t.Validate(); err != nil {
		return Trial{}, err
	}
	ext, calls := t.MaxExtensions, t.MaxConcurrentCalls
	return Trial{
		State:              TrialActive,
		StartedAt:          now,
		EndsAt:             now.Add(time.Duration(t.Days) * 24 * time.Hour),
		MaxExtensions:      &ext,
		MaxConcurrentCalls: &calls,
	}, nil
}

// Lifecycle (design D4). NextTrialState is pure: the application applies
// the side effects (tenant status, mail, audit) for the transition it
// returns.

// Lifecycle bounds and offsets (design D4).
const (
	MinTrialExtendDays = 1
	MaxTrialExtendDays = 30
	// TrialReminderLead is how long before the end the reminder is due.
	TrialReminderLead = 3 * 24 * time.Hour
	// TrialPurgeDueAfter is how long after expiry a trial becomes purge-due.
	TrialPurgeDueAfter = 30 * 24 * time.Hour
)

// Lifecycle refusals. The API maps them to the contract's texts
// (identity.proto, Trial section): "This trial has been converted",
// "This trial has already ended", "Extend this trial before approving
// outbound calls" and "Extend by 1 to 30 days".
var (
	ErrTrialConverted         = errors.New("trial has been converted")
	ErrTrialAlreadyEnded      = errors.New("trial has already ended")
	ErrTrialApprovePurgeDue   = errors.New("purge-due trial must be extended before approving outbound calls")
	ErrTrialExtendOutOfRange  = errors.New("trial extension must be 1 to 30 days")
	ErrTrialEventNotDue       = errors.New("trial event is not due yet")
	ErrTrialTransitionRefused = errors.New("trial event not allowed from this state")
)

// TrialEventKind is a lifecycle event (design D4).
type TrialEventKind int

// Trial events: Remind, Expire and MarkPurgeDue come from the sweeper;
// the rest from a platform administrator.
const (
	TrialRemind TrialEventKind = iota + 1
	TrialExpire
	TrialMarkPurgeDue
	TrialExtend
	TrialEndNow
	TrialConvert
	TrialApproveOutbound
)

// TrialEvent is one event: Days for Extend, By (the platform
// administrator) for ApproveOutbound and Convert.
type TrialEvent struct {
	Kind TrialEventKind
	Days int
	By   *UserID
}

// TrialLifecycle is a trial row as the lifecycle reads and writes it.
type TrialLifecycle struct {
	Trial
	ExpiredAt          *time.Time
	PurgeDueAt         *time.Time
	ConvertedAt        *time.Time
	OutboundApprovedAt *time.Time
	OutboundApprovedBy *UserID
	RemindedAt         *time.Time
	ExpiryNotifiedAt   *time.Time
}

// Ended reports whether the trial has ended and not been extended or
// converted (EXPIRED or PURGE_DUE).
func (t TrialLifecycle) Ended() bool {
	return t.State == TrialExpired || t.State == TrialPurgeDue
}

// TenantActive reports whether the tenant should be ACTIVE in this state;
// an ended trial's tenant is SUSPENDED.
func (t TrialLifecycle) TenantActive() bool { return !t.Ended() }

// NextTrialState applies ev to cur at now and returns the next row. changed
// is false when the event changes nothing (approving an approved trial),
// which the caller does not audit again. A CONVERTED trial refuses every
// event with ErrTrialConverted.
func NextTrialState(cur TrialLifecycle, ev TrialEvent, now time.Time) (next TrialLifecycle, changed bool, err error) {
	if cur.State == TrialConverted {
		return cur, false, ErrTrialConverted
	}
	var step func(TrialLifecycle, TrialEvent, time.Time) (TrialLifecycle, error)
	switch ev.Kind {
	case TrialRemind:
		step = remind
	case TrialExpire, TrialEndNow:
		step = expire
	case TrialMarkPurgeDue:
		step = markPurgeDue
	case TrialExtend:
		step = extend
	case TrialConvert:
		step = convert
	case TrialApproveOutbound:
		if cur.State == TrialPurgeDue {
			return cur, false, ErrTrialApprovePurgeDue
		}
		if cur.OutboundApproved {
			return cur, false, nil
		}
		step = func(t TrialLifecycle, ev TrialEvent, now time.Time) (TrialLifecycle, error) {
			approve(&t, ev.By, now)
			return t, nil
		}
	default:
		return cur, false, ErrTrialTransitionRefused
	}
	next, err = step(cur, ev, now)
	if err != nil {
		return cur, false, err
	}
	return next, true, nil
}

func remind(t TrialLifecycle, _ TrialEvent, now time.Time) (TrialLifecycle, error) {
	if t.State != TrialActive {
		return t, ErrTrialTransitionRefused
	}
	if t.RemindedAt != nil || now.Before(t.EndsAt.Add(-TrialReminderLead)) {
		return t, ErrTrialEventNotDue
	}
	t.RemindedAt = &now
	return t, nil
}

// expire handles Expire (the end has passed) and EndNow (ended early by
// an administrator, "as Expire").
func expire(t TrialLifecycle, ev TrialEvent, now time.Time) (TrialLifecycle, error) {
	if t.State != TrialActive {
		if ev.Kind == TrialEndNow && t.Ended() {
			return t, ErrTrialAlreadyEnded
		}
		return t, ErrTrialTransitionRefused
	}
	if ev.Kind == TrialExpire && now.Before(t.EndsAt) {
		return t, ErrTrialEventNotDue
	}
	// Ending early moves the end to now, so a later extension counts from
	// now and not from the unused end (ends_at must stay after started_at).
	if ev.Kind == TrialEndNow && now.Before(t.EndsAt) && now.After(t.StartedAt) {
		t.EndsAt = now
	}
	t.State = TrialExpired
	t.ExpiredAt = &now
	return t, nil
}

func markPurgeDue(t TrialLifecycle, _ TrialEvent, now time.Time) (TrialLifecycle, error) {
	if t.State != TrialExpired || t.ExpiredAt == nil {
		return t, ErrTrialTransitionRefused
	}
	if now.Before(t.ExpiredAt.Add(TrialPurgeDueAfter)) {
		return t, ErrTrialEventNotDue
	}
	t.State = TrialPurgeDue
	t.PurgeDueAt = &now
	return t, nil
}

func extend(t TrialLifecycle, ev TrialEvent, now time.Time) (TrialLifecycle, error) {
	if ev.Days < MinTrialExtendDays || ev.Days > MaxTrialExtendDays {
		return t, ErrTrialExtendOutOfRange
	}
	base := t.EndsAt
	if now.After(base) {
		base = now
	}
	t.State = TrialActive
	t.EndsAt = base.Add(time.Duration(ev.Days) * 24 * time.Hour)
	// expired_at stays as history; the reminder, expiry mail and purge
	// marks are cleared so the next end runs them again.
	t.RemindedAt, t.ExpiryNotifiedAt, t.PurgeDueAt = nil, nil, nil
	return t, nil
}

func convert(t TrialLifecycle, ev TrialEvent, now time.Time) (TrialLifecycle, error) {
	t.State = TrialConverted
	t.ConvertedAt = &now
	t.MaxExtensions, t.MaxConcurrentCalls = nil, nil
	approve(&t, ev.By, now)
	return t, nil
}

func approve(t *TrialLifecycle, by *UserID, now time.Time) {
	if t.OutboundApproved {
		return
	}
	t.OutboundApproved = true
	t.OutboundApprovedAt = &now
	t.OutboundApprovedBy = by
}

// DueEvents lists the sweeper's events due for t at now, in the order to
// apply them: Expire (which makes a reminder moot) or Remind for an
// active trial, MarkPurgeDue for an expired one. An administrator's
// events are never due.
func DueEvents(t TrialLifecycle, now time.Time) []TrialEventKind {
	switch t.State {
	case TrialActive:
		if !now.Before(t.EndsAt) {
			return []TrialEventKind{TrialExpire}
		}
		if t.RemindedAt == nil && !now.Before(t.EndsAt.Add(-TrialReminderLead)) {
			return []TrialEventKind{TrialRemind}
		}
	case TrialExpired:
		if t.ExpiredAt != nil && !now.Before(t.ExpiredAt.Add(TrialPurgeDueAfter)) {
			return []TrialEventKind{TrialMarkPurgeDue}
		}
	}
	return nil
}
