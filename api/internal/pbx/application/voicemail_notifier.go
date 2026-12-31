package application

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// VoicemailNotifyInterval is how often VoicemailNotifier polls for due
// voicemail email notices (pbx-voicemail design D7, task 6.2).
const (
	VoicemailNotifyInterval = 5 * time.Second
	defaultNotifyBatchSize  = 50
)

// VoicemailNotifierDeps are the ports VoicemailNotifier orchestrates.
type VoicemailNotifierDeps struct {
	Scanner    ports.VoicemailNoticeScanner
	Notices    ports.VoicemailNoticeStore
	Mailboxes  ports.MailboxStore
	Principals PrincipalReader
	Zones      ports.TenantZones
	Mailer     ports.VoicemailMailer
	ConsoleURL string
	BatchSize  int
	Logger     *slog.Logger
}

// VoicemailNotifier polls voicemail_due_notices across tenants (D-101) and
// sends plain-text email notices under per-tenant RLS and FOR UPDATE SKIP
// LOCKED, plus once-per-day mailbox-full emails (design D7, task 6.2).
type VoicemailNotifier struct {
	pool *corepostgres.Pool
	d    VoicemailNotifierDeps
}

// NewVoicemailNotifier constructs a VoicemailNotifier.
func NewVoicemailNotifier(pool *corepostgres.Pool, d VoicemailNotifierDeps) *VoicemailNotifier {
	if d.BatchSize <= 0 {
		d.BatchSize = defaultNotifyBatchSize
	}
	if d.Logger == nil {
		d.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &VoicemailNotifier{pool: pool, d: d}
}

// Run polls every interval until ctx ends.
func (n *VoicemailNotifier) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = VoicemailNotifyInterval
	}
	for {
		if err := n.Sweep(ctx, time.Now().UTC()); err != nil && ctx.Err() == nil {
			n.d.Logger.Error("pbx: voicemail notice sweep failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// Sweep processes one batch of due voicemail notices at now.
func (n *VoicemailNotifier) Sweep(ctx context.Context, now time.Time) error {
	if n.d.Mailer == nil {
		return nil
	}
	refs, err := n.d.Scanner.DueNotices(ctx, n.d.BatchSize)
	if err != nil {
		return err
	}
	var failed []error
	for _, ref := range refs {
		if err := n.processMessage(ctx, ref, now); err != nil {
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

func (n *VoicemailNotifier) processMessage(ctx context.Context, ref ports.VoicemailScanRef, now time.Time) error {
	loc := n.tenantLocation(ctx, ref.TenantID)
	return n.pool.WithTenant(ctx, ref.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		msg, locked, err := n.d.Notices.LockMessageForNotify(ctx, tx, ref.TenantID, ref.ID)
		if err != nil || !locked {
			return err
		}
		if msg.NotifiedAt != nil || msg.NotifyFailed || msg.NextNotifyAt.After(now) {
			return nil
		}
		mb, err := n.d.Mailboxes.GetMailbox(ctx, tx, ref.TenantID, msg.MailboxID)
		if errors.Is(err, ports.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		to, ok, err := n.resolveRecipient(ctx, ref.TenantID, mb)
		if err != nil {
			return err
		}
		if !ok {
			n.d.Logger.Info("pbx: voicemail notice skipped; no recipient",
				"tenant_id", ref.TenantID.String(), "mailbox_id", msg.MailboxID.String(),
				"message_id", msg.ID.String(), "reason", "no_recipient")
			return n.d.Notices.MarkNotifyFailed(ctx, tx, ref.TenantID, msg.ID, msg.NotifyAttempts)
		}
		subject, body := domain.BuildVoicemailNotice(domain.VoicemailNoticeInput{
			MailboxNumber: mb.Mailbox.Number,
			CallerNumber:  msg.CallerNumber,
			CallerName:    msg.CallerName,
			ReceivedAt:    msg.ReceivedAt,
			Location:      loc,
			DurationMS:    msg.DurationMS,
			ConsoleURL:    n.d.ConsoleURL,
			MessageID:     msg.ID.String(),
		})
		if sendErr := n.d.Mailer.Send(ctx, to, subject, body); sendErr != nil {
			return n.handleSendFailure(ctx, tx, ref.TenantID, msg, now, sendErr)
		}
		return n.d.Notices.MarkNotified(ctx, tx, ref.TenantID, msg.ID, now)
	})
}

func (n *VoicemailNotifier) handleSendFailure(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, msg ports.VoicemailMessage, now time.Time, sendErr error) error {
	attempt := msg.NotifyAttempts + 1
	if delay, retry := domain.VoicemailNoticeRetryDelay(attempt); retry {
		n.d.Logger.Warn("pbx: voicemail notice send failed; backing off",
			"tenant_id", tenantID.String(), "message_id", msg.ID.String(),
			"attempt", attempt, "next_in", delay.String(), "error", sendErr)
		return n.d.Notices.RecordNotifyRetry(ctx, tx, tenantID, msg.ID, attempt, now.Add(delay))
	}
	n.d.Logger.Warn("pbx: voicemail notice send failed; giving up",
		"tenant_id", tenantID.String(), "message_id", msg.ID.String(),
		"attempt", attempt, "error", sendErr)
	return n.d.Notices.MarkNotifyFailed(ctx, tx, tenantID, msg.ID, attempt)
}

// NotifyMailboxFull sends the once-per-day "mailbox full" email for
// mailboxID in the tenant's time zone (design D7, LLD-03 §3.4 item 2).
func (n *VoicemailNotifier) NotifyMailboxFull(ctx context.Context, tenantID shareddomain.TenantID, mailboxID uuid.UUID, now time.Time) error {
	if n.d.Mailer == nil {
		return nil
	}
	loc := n.tenantLocation(ctx, tenantID)
	tenantDate := now.In(loc).Format("2006-01-02")
	return n.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		mb, err := n.d.Mailboxes.GetMailbox(ctx, tx, tenantID, mailboxID)
		if errors.Is(err, ports.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		to, ok, err := n.resolveRecipient(ctx, tenantID, mb)
		if err != nil || !ok {
			return err
		}
		claimed, err := n.d.Notices.ClaimMailboxFullNotice(ctx, tx, tenantID, mailboxID, tenantDate)
		if err != nil || !claimed {
			return err
		}
		subject, body := domain.BuildMailboxFullNotice(mb.Mailbox.Number, mb.Mailbox.Name)
		return n.d.Mailer.Send(ctx, to, subject, body)
	})
}

func (n *VoicemailNotifier) resolveRecipient(ctx context.Context, tenantID shareddomain.TenantID, mb ports.MailboxRecord) (string, bool, error) {
	if to, ok := domain.ResolveNoticeRecipient(mb.Mailbox.Config.NotifyEmail, ""); ok {
		return to, true, nil
	}
	var ownerEmail string
	if !mb.Owner.IsZero() && n.d.Principals != nil {
		p, err := n.d.Principals.GetPrincipal(ctx, tenantID, mb.Owner)
		switch {
		case err == nil:
			ownerEmail = p.Email
		case errors.Is(err, identityports.ErrNotFound):
			// Extension owner no longer exists; fall through to no_recipient.
		default:
			return "", false, err
		}
	}
	to, ok := domain.ResolveNoticeRecipient(mb.Mailbox.Config.NotifyEmail, ownerEmail)
	return to, ok, nil
}

func (n *VoicemailNotifier) tenantLocation(ctx context.Context, tenantID shareddomain.TenantID) *time.Location {
	if n.d.Zones == nil {
		return time.UTC
	}
	tz, err := n.d.Zones.TenantTimeZone(ctx, tenantID)
	if err != nil || tz == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}
