package application

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

const (
	// DefaultMWIReconcileInterval is the 60 s cadence at which the MWI
	// reconciler republishes changed mailboxes (pbx-voicemail design D8).
	DefaultMWIReconcileInterval = 60 * time.Second

	// DefaultMWIReconcileWindow is the 10-minute look-back passed to
	// voicemail_mwi_changed(now - 10 min) on each periodic tick (design D8).
	DefaultMWIReconcileWindow = 10 * time.Minute
)

// VoicemailMWIDeps configures VoicemailMWI.
type VoicemailMWIDeps struct {
	Store     ports.VoicemailMWIStore
	Scanner   ports.VoicemailMWIScanner
	Publisher ports.MailboxPublisher
	Logger    *slog.Logger
	Now       func() time.Time
	Interval  time.Duration
	Window    time.Duration
}

// VoicemailMWI publishes message-waiting indicator counts to the media
// engine strictly outside database transactions and runs the start-up and
// 60 s reconciler over voicemail_mwi_changed (pbx-voicemail task 4.3,
// design D8).
type VoicemailMWI struct {
	pool *corepostgres.Pool
	d    VoicemailMWIDeps
}

// NewVoicemailMWI constructs a VoicemailMWI coordinator.
func NewVoicemailMWI(pool *corepostgres.Pool, d VoicemailMWIDeps) *VoicemailMWI {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Now == nil {
		d.Now = func() time.Time { return time.Now().UTC() }
	}
	if d.Interval <= 0 {
		d.Interval = DefaultMWIReconcileInterval
	}
	if d.Window <= 0 {
		d.Window = DefaultMWIReconcileWindow
	}
	return &VoicemailMWI{pool: pool, d: d}
}

// RunCountChange runs mutate inside a tenant transaction, bumps
// voicemail_mailboxes.updated_at and reads the post-mutation counts before
// commit, commits the transaction, and only after commit publishes the
// updated MWI counts to the media engine (design D8).
//
// A publish failure is logged and left for the 60 s reconciler; it never
// fails or rolls back an already-committed mutation.
func (m *VoicemailMWI) RunCountChange(
	ctx context.Context,
	tenantID shareddomain.TenantID,
	mailboxID uuid.UUID,
	mutate func(ctx context.Context, tx pgx.Tx) (changed bool, err error),
) error {
	now := m.d.Now()
	var (
		changed    bool
		newCount   int
		savedCount int
	)
	if err := m.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		changed, err = mutate(ctx, tx)
		if err != nil || !changed {
			return err
		}
		if err := m.d.Store.TouchMailboxUpdatedAt(ctx, tx, tenantID, mailboxID, now); err != nil {
			return err
		}
		newCount, savedCount, err = m.d.Store.CountByMailbox(ctx, tx, tenantID, mailboxID)
		return err
	}); err != nil {
		return err
	}
	if !changed {
		return nil
	}
	_ = m.PublishCounts(ctx, tenantID, mailboxID, newCount, savedCount)
	return nil
}

// PublishCounts pushes newCount and savedCount for mailboxID to the media
// engine outside any database transaction and records last_mwi_at on
// success. On failure, last_mwi_at is left untouched so the 60 s
// reconciler republishes it. If two concurrent count changes on one
// mailbox publish out of order, the 60 s reconciler's 10-minute look-back
// window (updated_at >= now - 10 min) is the ordering backstop that
// converges Asterisk to the authoritative DB counts.
func (m *VoicemailMWI) PublishCounts(ctx context.Context, tenantID shareddomain.TenantID, mailboxID uuid.UUID, newCount, savedCount int) error {
	if m.d.Publisher == nil {
		return nil
	}
	name := domain.MailboxMWIName(mailboxID)
	if err := m.d.Publisher.Set(ctx, name, newCount, savedCount); err != nil {
		m.d.Logger.Warn("voicemail mwi publish failed; will retry on reconcile",
			"mailbox_id", mailboxID.String(),
			"err", err)
		return err
	}
	if m.d.Store == nil || m.pool == nil {
		return nil
	}
	now := m.d.Now()
	if err := m.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return m.d.Store.RecordMailboxMWI(ctx, tx, tenantID, mailboxID, now)
	}); err != nil {
		m.d.Logger.Warn("voicemail mwi record timestamp failed",
			"mailbox_id", mailboxID.String(),
			"err", err)
		return err
	}
	return nil
}

// PublishMailbox reads mailboxID's current counts in a short tenant
// transaction, closes the transaction, and publishes the counts to the
// media engine.
func (m *VoicemailMWI) PublishMailbox(ctx context.Context, tenantID shareddomain.TenantID, mailboxID uuid.UUID) error {
	if m.d.Publisher == nil {
		return nil
	}
	var newCount, savedCount int
	if err := m.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		newCount, savedCount, err = m.d.Store.CountByMailbox(ctx, tx, tenantID, mailboxID)
		return err
	}); err != nil {
		return err
	}
	return m.PublishCounts(ctx, tenantID, mailboxID, newCount, savedCount)
}

// DeleteMailbox removes the mailbox from the media engine outside any
// transaction (best-effort; failures are logged).
func (m *VoicemailMWI) DeleteMailbox(ctx context.Context, mailboxID uuid.UUID) error {
	if m.d.Publisher == nil {
		return nil
	}
	if err := m.d.Publisher.Delete(ctx, domain.MailboxMWIName(mailboxID)); err != nil {
		m.d.Logger.Warn("voicemail mwi delete failed",
			"mailbox_id", mailboxID.String(),
			"err", err)
		return err
	}
	return nil
}

// ReconcileStartup publishes every mailbox across all tenants at API
// start-up (design D8: "on start, every mailbox").
func (m *VoicemailMWI) ReconcileStartup(ctx context.Context) (int, error) {
	return m.reconcileSince(ctx, time.Unix(0, 0).UTC())
}

// ReconcileOnce runs one periodic reconciliation pass via
// voicemail_mwi_changed(now - 10 min) (design D8).
func (m *VoicemailMWI) ReconcileOnce(ctx context.Context) (int, error) {
	return m.reconcileSince(ctx, m.d.Now().Add(-m.d.Window))
}

func (m *VoicemailMWI) reconcileSince(ctx context.Context, since time.Time) (int, error) {
	if m.d.Scanner == nil || m.d.Publisher == nil {
		return 0, nil
	}
	refs, err := m.d.Scanner.ChangedMailboxes(ctx, since)
	if err != nil {
		return 0, err
	}
	published := 0
	for _, ref := range refs {
		if ctx.Err() != nil {
			return published, ctx.Err()
		}
		if err := m.PublishMailbox(ctx, ref.TenantID, ref.MailboxID); err == nil {
			published++
		}
	}
	return published, nil
}

// Run performs the start-up publish and then reconciles on m.d.Interval
// (default 60 s) until ctx is cancelled.
func (m *VoicemailMWI) Run(ctx context.Context) {
	if _, err := m.ReconcileStartup(ctx); err != nil && ctx.Err() == nil {
		m.d.Logger.Warn("voicemail mwi startup publish failed", "err", err)
	}
	ticker := time.NewTicker(m.d.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := m.ReconcileOnce(ctx); err != nil && ctx.Err() == nil {
				m.d.Logger.Warn("voicemail mwi reconcile failed", "err", err)
			}
		}
	}
}
