package acl

import (
	"context"
	"errors"
	"fmt"

	"atsap-api/internal/telephony/acl/ari"
	"atsap-api/internal/telephony/ports"
)

type ariMailboxClient interface {
	PutMailbox(ctx context.Context, name string, oldMessages, newMessages int) error
	DeleteMailbox(ctx context.Context, name string) error
}

// MailboxPublisher adapts ARI's /mailboxes endpoints to
// ports.MailboxPublisher (pbx-voicemail design D8).
type MailboxPublisher struct {
	ari ariMailboxClient
}

var _ ports.MailboxPublisher = (*MailboxPublisher)(nil)

// NewMailboxPublisher returns a MailboxPublisher backed by client.
func NewMailboxPublisher(client *ari.Client) *MailboxPublisher {
	return &MailboxPublisher{ari: client}
}

func newMailboxPublisher(client ariMailboxClient) *MailboxPublisher {
	return &MailboxPublisher{ari: client}
}

// Set pushes newMessages and oldMessages for the opaque mailbox name.
func (p *MailboxPublisher) Set(ctx context.Context, name string, newMessages, oldMessages int) error {
	if name == "" {
		return errors.New("mailbox publisher: name is required")
	}
	if newMessages < 0 || oldMessages < 0 {
		return fmt.Errorf("mailbox publisher: negative counts (new=%d, old=%d)", newMessages, oldMessages)
	}
	return p.ari.PutMailbox(ctx, name, oldMessages, newMessages)
}

// Delete removes the mailbox from the media engine (idempotent on 404).
func (p *MailboxPublisher) Delete(ctx context.Context, name string) error {
	if name == "" {
		return errors.New("mailbox publisher: name is required")
	}
	return p.ari.DeleteMailbox(ctx, name)
}
