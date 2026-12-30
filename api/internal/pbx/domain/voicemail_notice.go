package domain

import (
	"fmt"
	"strings"
	"time"
)

// ResolveNoticeRecipient picks notify_email when set, otherwise the
// mailbox owner's sign-in email. Returns ("", false) when neither exists
// (notifier marks notify_failed, reason no_recipient, design D7).
func ResolveNoticeRecipient(notifyEmail, ownerEmail string) (string, bool) {
	if e := strings.TrimSpace(notifyEmail); e != "" {
		return e, true
	}
	if e := strings.TrimSpace(ownerEmail); e != "" {
		return e, true
	}
	return "", false
}

// VoicemailNoticeRetryDelay returns the retry backoff for attempt (1-based)
// per design D7: 30 s, 2 min, 10 min, 1 h, then (0, false) to give up.
func VoicemailNoticeRetryDelay(attempt int) (time.Duration, bool) {
	switch attempt {
	case 1:
		return 30 * time.Second, true
	case 2:
		return 2 * time.Minute, true
	case 3:
		return 10 * time.Minute, true
	case 4:
		return time.Hour, true
	default:
		return 0, false
	}
}

// VoicemailNoticeInput contains only the safe metadata allowed in a
// voicemail email notice (no audio, token, storage key, or engine id).
type VoicemailNoticeInput struct {
	MailboxNumber string
	CallerNumber  string
	CallerName    string
	ReceivedAt    time.Time
	Location      *time.Location
	DurationMS    int
	ConsoleURL    string
	MessageID     string
}

// BuildVoicemailNotice renders the plain-text subject and body for a new
// voicemail message email notice (design D7).
func BuildVoicemailNotice(in VoicemailNoticeInput) (subject, body string) {
	loc := in.Location
	if loc == nil {
		loc = time.UTC
	}
	when := in.ReceivedAt.In(loc).Format("2006-01-02 15:04 MST")
	caller := strings.TrimSpace(in.CallerNumber)
	if name := strings.TrimSpace(in.CallerName); name != "" {
		if caller != "" {
			caller = name + " (" + caller + ")"
		} else {
			caller = name
		}
	}
	if caller == "" {
		caller = "Unknown caller"
	}
	seconds := in.DurationMS / 1000
	link := strings.TrimRight(in.ConsoleURL, "/") + "/voicemail/" + in.MessageID
	subject = fmt.Sprintf("New voicemail for %s from %s", in.MailboxNumber, caller)
	body = fmt.Sprintf(
		"You have a new voicemail message.\n\nMailbox: %s\nFrom: %s\nReceived: %s\nLength: %d s\n\nListen in the console: %s\n",
		in.MailboxNumber, caller, when, seconds, link,
	)
	return subject, body
}

// BuildMailboxFullNotice renders the plain-text subject and body for the
// once-per-day mailbox full email (design D7).
func BuildMailboxFullNotice(mailboxNumber, mailboxName string) (subject, body string) {
	subject = fmt.Sprintf("Voicemail mailbox %s is full", mailboxNumber)
	label := strings.TrimSpace(mailboxName)
	if label == "" {
		label = mailboxNumber
	}
	body = fmt.Sprintf(
		"Mailbox %s (%s) has reached its message limit and cannot accept new voicemails.\nDelete saved messages or raise the limit in the console.\n",
		mailboxNumber, label,
	)
	return subject, body
}

// IsMessageRetentionDue reports whether a message with expiresAt is past
// retention as of now.
func IsMessageRetentionDue(expiresAt, now time.Time) bool {
	return !now.Before(expiresAt)
}
