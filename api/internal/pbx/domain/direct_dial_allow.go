package domain

import (
	"errors"
	"fmt"
	"strings"
)

// MaxDirectDialAllowEntries caps the optional per-menu direct-dial allow
// list (D-104 IVR F4).
const MaxDirectDialAllowEntries = 64

// ErrGraphDirectDialAllow refuses a menu whose direct_dial_allow list
// exceeds the entry cap or contains a malformed or non-ascending entry.
var ErrGraphDirectDialAllow = errors.New("direct dial allow list is invalid")

// ValidateDirectDialAllow validates a menu's optional direct_dial_allow
// entries. An empty slice allows all tenant extensions. Each entry must be
// a numeric extension (1-16 ASCII digits, leading zeros preserved) or an
// ascending inclusive same-length numeric range (start-end with
// len(start) == len(end) and start <= end).
func ValidateDirectDialAllow(entries []string) error {
	if len(entries) > MaxDirectDialAllowEntries {
		return fmt.Errorf("%w: at most %d entries", ErrGraphDirectDialAllow, MaxDirectDialAllowEntries)
	}
	for _, entry := range entries {
		if _, _, ok := parseAllowEntry(entry); !ok {
			return fmt.Errorf("%w: %q", ErrGraphDirectDialAllow, entry)
		}
	}
	return nil
}

// AllowsDirectDial reports whether number matches m's direct-dial allow
// list. An empty list allows every number.
func (m MenuNode) AllowsDirectDial(number string) bool {
	if len(m.DirectDialAllow) == 0 {
		return true
	}
	for _, entry := range m.DirectDialAllow {
		start, end, ok := parseAllowEntry(entry)
		if !ok {
			continue
		}
		if len(number) == len(start) && number >= start && number <= end {
			return true
		}
	}
	return false
}

// AllowsDirectDialPrefix reports whether prefix could still complete to a
// number allowed by m's direct-dial allow list. An empty list allows every
// prefix.
func (m MenuNode) AllowsDirectDialPrefix(prefix string) bool {
	if len(m.DirectDialAllow) == 0 {
		return true
	}
	k := len(prefix)
	for _, entry := range m.DirectDialAllow {
		start, end, ok := parseAllowEntry(entry)
		if !ok || k > len(start) {
			continue
		}
		if prefix >= start[:k] && prefix <= end[:k] {
			return true
		}
	}
	return false
}

// parseAllowEntry parses a single extension ("200") or same-length
// ascending range ("200-299") into inclusive bounds [start, end].
func parseAllowEntry(entry string) (start, end string, ok bool) {
	if entry == "" {
		return "", "", false
	}
	before, after, hasDash := strings.Cut(entry, "-")
	if !hasDash {
		if !isASCIIDigits(entry) || len(entry) > 16 {
			return "", "", false
		}
		return entry, entry, true
	}
	if !isASCIIDigits(before) || !isASCIIDigits(after) {
		return "", "", false
	}
	if len(before) > 16 || len(before) != len(after) || before > after {
		return "", "", false
	}
	return before, after, true
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
