package ports

import "context"

// MailboxPublisher pushes message-waiting indicator counts to the media
// engine (LLD-03 §3.5.1, pbx-voicemail design D8). Mailbox names are
// opaque identifiers ("vm_<hex>") carrying no tenant or extension number.
type MailboxPublisher interface {
	Set(ctx context.Context, name string, newMessages, oldMessages int) error
	Delete(ctx context.Context, name string) error
}
