package domain

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	shareddomain "atsap-api/internal/shared/domain"
)

// Mailboxes, the tenant's voicemail settings and the phone PIN
// (pbx-voicemail design D2, D9; LLD-03 §3.4 items 4, 7 and 8). Every
// extension has exactly one mailbox, numbered and named after it; there
// are no shared mailboxes (VQ-6).

// Mailbox limits and the tenant settings' ranges (LLD-03 §3.4 item 8).
const (
	MinMailboxMessages     = 10
	MaxMailboxMessages     = 1000
	DefaultMailboxMessages = 100

	MinMessageSeconds     = 10
	MaxMessageSeconds     = 600
	DefaultMessageSeconds = 180

	MinRetentionDays     = 7
	MaxRetentionDays     = 3650
	DefaultRetentionDays = 180

	MinEmailLinkDays     = 1
	MaxEmailLinkDays     = 30
	DefaultEmailLinkDays = 7

	// MaxNotifyEmailLength is the column width and RFC 5321's path limit.
	MaxNotifyEmailLength = 254
)

// The voicemail refusals. Their texts are contract (pbx-voicemail 1.0c,
// docs/API.md): the console maps them from one table.
var (
	ErrMailboxMessageSeconds = errors.New("Between 10 and 600 seconds")                 //nolint:staticcheck // user-facing refusal text
	ErrMailboxMessages       = errors.New("Between 10 and 1000 messages")               //nolint:staticcheck // user-facing refusal text
	ErrNotifyEmailInvalid    = errors.New("Enter a valid email address")                //nolint:staticcheck // user-facing refusal text
	ErrRetentionDays         = errors.New("Keep messages between 7 and 3650 days")      //nolint:staticcheck // user-facing refusal text
	ErrEmailLinkDays         = errors.New("Links last between 1 and 30 days")           //nolint:staticcheck // user-facing refusal text
	ErrPinEasy               = errors.New("Use 4–10 digits that are not easy to guess") //nolint:staticcheck // user-facing refusal text

	// ErrMailboxNotVisible is a mailbox the caller neither owns nor may
	// read: answered as not found (design D9).
	ErrMailboxNotVisible = errors.New("mailbox is not visible to the caller")
	// ErrMailboxUpdateNotPermitted is a change the caller may not make: an
	// owner sending enabled or a limit, or a reader without write.
	ErrMailboxUpdateNotPermitted = errors.New("only an administrator changes this mailbox setting")
)

// VoicemailFieldError refuses one setting, naming the wire field. Its
// text is the wrapped refusal's.
type VoicemailFieldError struct {
	Field string
	Err   error
}

func (e *VoicemailFieldError) Error() string { return e.Err.Error() }
func (e *VoicemailFieldError) Unwrap() error { return e.Err }

func voicemailFieldErr(field string, err error) error {
	return &VoicemailFieldError{Field: field, Err: err}
}

// MailboxConfig is what may be configured on a mailbox. An empty
// NotifyEmail sends notices to the owner's sign-in email.
type MailboxConfig struct {
	Enabled           bool
	NotifyEmail       string
	MaxMessages       int
	MaxMessageSeconds int
}

// DefaultMailboxConfig is a new mailbox's: enabled, 100 messages of at
// most 180 seconds, no notify email.
func DefaultMailboxConfig() MailboxConfig {
	return MailboxConfig{Enabled: true, MaxMessages: DefaultMailboxMessages, MaxMessageSeconds: DefaultMessageSeconds}
}

// Validate refuses a value outside its range with the contract text.
func (c MailboxConfig) Validate() error {
	if c.MaxMessageSeconds < MinMessageSeconds || c.MaxMessageSeconds > MaxMessageSeconds {
		return voicemailFieldErr("max_message_seconds", ErrMailboxMessageSeconds)
	}
	if c.MaxMessages < MinMailboxMessages || c.MaxMessages > MaxMailboxMessages {
		return voicemailFieldErr("max_messages", ErrMailboxMessages)
	}
	if c.NotifyEmail != "" && !validNotifyEmail(c.NotifyEmail) {
		return voicemailFieldErr("notify_email", ErrNotifyEmailInvalid)
	}
	return nil
}

// validNotifyEmail accepts one plain address: local@domain.tld, no
// spaces, one @, a dot in the domain, at most 254 characters. It is the
// console's rule; deliverability is the mail server's to judge.
func validNotifyEmail(s string) bool {
	if len(s) > MaxNotifyEmailLength || strings.ContainsFunc(s, isSpaceOrControl) {
		return false
	}
	local, host, ok := strings.Cut(s, "@")
	if !ok || local == "" || strings.Contains(host, "@") {
		return false
	}
	dot := strings.LastIndexByte(host, '.')
	return dot > 0 && dot < len(host)-1
}

func isSpaceOrControl(r rune) bool {
	return r <= ' ' || r == 0x7f || r == 0x85 || r == 0xa0 || r == 0x2028 || r == 0x2029
}

// MailboxUpdate is a partial change: a nil field is left as it is, and an
// empty NotifyEmail clears it.
type MailboxUpdate struct {
	Enabled           *bool
	NotifyEmail       *string
	MaxMessages       *int
	MaxMessageSeconds *int
}

// IsEmpty reports an update that changes nothing.
func (u MailboxUpdate) IsEmpty() bool {
	return u.Enabled == nil && u.NotifyEmail == nil && u.MaxMessages == nil && u.MaxMessageSeconds == nil
}

// adminOnly reports a change to a field only pbx.voicemail.write may make.
func (u MailboxUpdate) adminOnly() bool {
	return u.Enabled != nil || u.MaxMessages != nil || u.MaxMessageSeconds != nil
}

// Apply returns c with the present fields changed.
func (u MailboxUpdate) Apply(c MailboxConfig) MailboxConfig {
	if u.Enabled != nil {
		c.Enabled = *u.Enabled
	}
	if u.NotifyEmail != nil {
		c.NotifyEmail = *u.NotifyEmail
	}
	if u.MaxMessages != nil {
		c.MaxMessages = *u.MaxMessages
	}
	if u.MaxMessageSeconds != nil {
		c.MaxMessageSeconds = *u.MaxMessageSeconds
	}
	return c
}

// VoicemailAccess is what one caller may do with one mailbox (design D9):
// Owner holds pbx.self.voicemail and owns the extension (D-87
// ExtensionAssignment); ReadAny holds pbx.voicemail.read_any; Write holds
// pbx.voicemail.write.
type VoicemailAccess struct {
	Owner   bool
	ReadAny bool
	Write   bool
}

// MaySee reports whether the mailbox is visible at all.
func (a VoicemailAccess) MaySee() bool { return a.Owner || a.ReadAny || a.Write }

// MaySetPin reports whether the caller may set the extension's phone PIN.
func (a VoicemailAccess) MaySetPin() bool { return a.Owner || a.Write }

// AuthorizeUpdate applies the owner-versus-administrator field rule:
// write changes every field, the owner only the notify email, and a
// caller who cannot see the mailbox gets ErrMailboxNotVisible.
func (a VoicemailAccess) AuthorizeUpdate(u MailboxUpdate) error {
	switch {
	case a.Write:
		return nil
	case !a.MaySee():
		return ErrMailboxNotVisible
	case !a.Owner, u.adminOnly():
		return ErrMailboxUpdateNotPermitted
	}
	return nil
}

// Mailbox is an extension's mailbox: its number is the extension's number
// and its name the extension's display name (design D2).
type Mailbox struct {
	ID          uuid.UUID
	ExtensionID shareddomain.ExtensionID
	Number      string
	Name        string
	Config      MailboxConfig
}

// NewMailbox is the mailbox created with ext, with the default settings.
func NewMailbox(id uuid.UUID, ext Extension) Mailbox {
	return Mailbox{ID: id, ExtensionID: ext.ID, Number: ext.Number, Name: ext.DisplayName, Config: DefaultMailboxConfig()}
}

// FollowExtension keeps the mailbox's number and name in step with ext;
// its id and settings are its own.
func (m Mailbox) FollowExtension(ext Extension) Mailbox {
	m.Number, m.Name = ext.Number, ext.DisplayName
	return m
}

// MailboxGreetings says which greetings a mailbox has recorded.
type MailboxGreetings struct {
	Unavailable bool
	Busy        bool
	Name        bool
	Temporary   bool
}

// VoicemailSettings is the tenant's voicemail policy.
type VoicemailSettings struct {
	RetentionDays       int
	EmailLinkDays       int
	RequirePinOwnDevice bool
}

// DefaultVoicemailSettings is the policy until a tenant saves one.
func DefaultVoicemailSettings() VoicemailSettings {
	return VoicemailSettings{RetentionDays: DefaultRetentionDays, EmailLinkDays: DefaultEmailLinkDays, RequirePinOwnDevice: true}
}

// Validate refuses a value outside its range with the contract text.
func (s VoicemailSettings) Validate() error {
	if s.RetentionDays < MinRetentionDays || s.RetentionDays > MaxRetentionDays {
		return voicemailFieldErr("retention_days", ErrRetentionDays)
	}
	if s.EmailLinkDays < MinEmailLinkDays || s.EmailLinkDays > MaxEmailLinkDays {
		return voicemailFieldErr("email_link_days", ErrEmailLinkDays)
	}
	return nil
}

// The phone PIN rules (design D9, LLD-03 §3.4 item 8).
const (
	MinPinLength       = 4
	MaxPinLength       = 10
	PinAttemptsPerCall = 3
	PinLockFailures    = 5
	PinFailureWindow   = 15 * time.Minute
	PinLockDuration    = 15 * time.Minute
)

// ValidatePin refuses a PIN that is not 4-10 ASCII digits, is an
// ascending or descending run (1234, 9876), one repeated digit (0000) or
// the extension number.
func ValidatePin(pin, extensionNumber string) error {
	if len(pin) < MinPinLength || len(pin) > MaxPinLength || pin == extensionNumber {
		return ErrPinEasy
	}
	for i := range len(pin) {
		if pin[i] < '0' || pin[i] > '9' {
			return ErrPinEasy
		}
	}
	step := int(pin[1]) - int(pin[0])
	if step < -1 || step > 1 {
		return nil
	}
	for i := 2; i < len(pin); i++ {
		if int(pin[i])-int(pin[i-1]) != step {
			return nil
		}
	}
	return ErrPinEasy
}

// PinLock is an extension's failure window (extension_pins): failures
// since WindowStartedAt, and LockedUntil while five within 15 minutes
// keep the PIN locked.
type PinLock struct {
	Failures        int
	WindowStartedAt time.Time
	LockedUntil     time.Time
}

// Locked reports whether the PIN is locked at now.
func (l PinLock) Locked(now time.Time) bool { return now.Before(l.LockedUntil) }

// PinOutcome is what an attempt answers. A locked PIN answers PinWrong or
// PinWrongHangUp exactly as a wrong one.
type PinOutcome string

// The outcomes.
const (
	PinAccepted    PinOutcome = "accepted"
	PinWrong       PinOutcome = "wrong"
	PinWrongHangUp PinOutcome = "wrong_hang_up"
)

// PinAttemptResult is an attempt's outcome, the extension's next window
// and the call's failures so far.
type PinAttemptResult struct {
	Outcome      PinOutcome
	Lock         PinLock
	CallFailures int
}

// PinAttempt applies one PIN entry. correct is whether the entry matched
// the stored hash; callFailures counts this call's earlier failures. A
// correct PIN on an unlocked extension is accepted and clears the window.
// Otherwise the attempt fails: on an unlocked extension it counts in the
// 15-minute window and the fifth locks the PIN for 15 minutes; on a locked
// one the window is left as it is, so the answer is the same whether the
// entry was right or wrong. The third failure in a call hangs up.
func PinAttempt(lock PinLock, callFailures int, correct bool, now time.Time) PinAttemptResult {
	locked := lock.Locked(now)
	if correct && !locked {
		return PinAttemptResult{Outcome: PinAccepted, CallFailures: callFailures}
	}
	if !locked {
		if lock.WindowStartedAt.IsZero() || now.Sub(lock.WindowStartedAt) >= PinFailureWindow {
			lock = PinLock{WindowStartedAt: now}
		}
		lock.Failures++
		if lock.Failures >= PinLockFailures {
			lock.LockedUntil = now.Add(PinLockDuration)
		}
	}
	callFailures++
	out := PinWrong
	if callFailures >= PinAttemptsPerCall {
		out = PinWrongHangUp
	}
	return PinAttemptResult{Outcome: out, Lock: lock, CallFailures: callFailures}
}
