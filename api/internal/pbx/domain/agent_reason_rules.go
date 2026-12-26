package domain

import (
	"errors"
	"regexp"
	"unicode/utf8"
)

// MaxReasonCodes is the number of tenant reason codes a tenant may have.
const MaxReasonCodes = 30

// ReasonCodeFields are the parts of a tenant reason code a person sets.
type ReasonCodeFields struct {
	Code              string
	Label             string
	PhoneDigits       string
	AlertAfterMinutes int
}

var reasonCodePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,23}$`)
var reasonDigitsPattern = regexp.MustCompile(`^[0-9]{1,2}$`)

// ValidateReasonCode applies UpsertReasonCode's field rules; the error
// text is the console's.
func ValidateReasonCode(f ReasonCodeFields) error {
	switch {
	case !reasonCodePattern.MatchString(f.Code):
		return errors.New("Use capital letters, digits and _") //nolint:staticcheck // user-facing refusal text
	case f.Label == "" || utf8.RuneCountInString(f.Label) > 60:
		return errors.New("label must be 1 to 60 characters")
	case f.PhoneDigits != "" && !reasonDigitsPattern.MatchString(f.PhoneDigits):
		return errors.New("phone_digits must be one or two digits")
	case f.AlertAfterMinutes < 0 || f.AlertAfterMinutes > 480:
		return errors.New("alert_after_minutes must be 0 (none) or 1 to 480")
	}
	return nil
}

// ValidateOfflineGrace checks offline_grace_seconds (LLD-03 §3.1.1 item 8).
func ValidateOfflineGrace(seconds int) error {
	if seconds < 15 || seconds > 600 {
		return errors.New("offline_grace_seconds must be 15 to 600")
	}
	return nil
}
