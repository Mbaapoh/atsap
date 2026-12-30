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
