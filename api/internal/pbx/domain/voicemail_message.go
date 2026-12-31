package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// MessageFolder identifies where a voicemail message lives (LLD-03 §3.4 item 4).
type MessageFolder string

// Supported voicemail message folders.
const (
	FolderNew   MessageFolder = "new"
	FolderSaved MessageFolder = "saved"
)

// Message access and folder errors.
var (
	ErrMessageFolderInvalid = errors.New("invalid voicemail message folder")
	ErrListenReasonRequired = errors.New("Enter a reason before listening to another person's message") //nolint:staticcheck // user-facing refusal text
)

// Valid reports whether f is a known message folder.
func (f MessageFolder) Valid() bool {
	return f == FolderNew || f == FolderSaved
}

// TransitionMessageFolder moves a message between New and Saved.
func TransitionMessageFolder(from, to MessageFolder) (MessageFolder, error) {
	if !from.Valid() {
		return "", fmt.Errorf("%w: %q", ErrMessageFolderInvalid, from)
	}
	if !to.Valid() {
		return "", fmt.Errorf("%w: %q", ErrMessageFolderInvalid, to)
	}
	return to, nil
}

// AuthorizeMessageRead enforces design D9: an owner listens freely, while
// an administrator with ReadAny must supply a non-empty audit reason.
func AuthorizeMessageRead(access VoicemailAccess, reason string) error {
	if access.Owner {
		return nil
	}
	if !access.ReadAny && !access.Write {
		return ErrMailboxNotVisible
	}
	if strings.TrimSpace(reason) == "" {
		return ErrListenReasonRequired
	}
	return nil
}

// IsEmailLinkExpired reports whether an email deep link to a message
// received at receivedAt has passed emailLinkDays as of now.
func IsEmailLinkExpired(receivedAt time.Time, emailLinkDays int, now time.Time) bool {
	if emailLinkDays <= 0 {
		return true
	}
	return !now.Before(receivedAt.Add(time.Duration(emailLinkDays) * 24 * time.Hour))
}

// MailboxMWIName returns the opaque ARI mailbox name ("vm_<hex>") for
// mailboxID, carrying no tenant name or extension number (design D8).
func MailboxMWIName(mailboxID uuid.UUID) string {
	return "vm_" + strings.ReplaceAll(mailboxID.String(), "-", "")
}
