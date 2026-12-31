//go:build integration

package application_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
)

type sentVoicemailEmail struct {
	To      string
	Subject string
	Body    string
}

type stubVoicemailMailer struct {
	mu     sync.Mutex
	sent   []sentVoicemailEmail
	err    error
	onSend func(to, subject, body string) error
}

func (m *stubVoicemailMailer) Send(_ context.Context, to, subject, body string) error {
	m.mu.Lock()
	hook := m.onSend
	retErr := m.err
	m.mu.Unlock()
	if hook != nil {
		if err := hook(to, subject, body); err != nil {
			return err
		}
	}
	if retErr != nil {
		return retErr
	}
	m.mu.Lock()
	m.sent = append(m.sent, sentVoicemailEmail{To: to, Subject: subject, Body: body})
	m.mu.Unlock()
	return nil
}

func (m *stubVoicemailMailer) Sent() []sentVoicemailEmail {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]sentVoicemailEmail, len(m.sent))
	copy(out, m.sent)
	return out
}

type notifierHarness struct {
	*mailboxHarness
	mailer   *stubVoicemailMailer
	notifier *application.VoicemailNotifier
	messages *pbxpg.VoicemailMessageStore
}

func newNotifierHarness(t *testing.T) *notifierHarness {
	t.Helper()
	h := newMailboxHarness(t)
	mailer := &stubVoicemailMailer{}
	msgStore := pbxpg.NewVoicemailMessageStore()
	notifier := application.NewVoicemailNotifier(h.pool, application.VoicemailNotifierDeps{
		Scanner:    pbxpg.NewVoicemailScanStore(h.pool),
		Notices:    msgStore,
		Mailboxes:  pbxpg.NewMailboxStore(),
		Principals: h.identity,
		Zones:      h.identity,
		Mailer:     mailer,
		ConsoleURL: "https://console.example.test",
	})
	return &notifierHarness{
		mailboxHarness: h,
		mailer:         mailer,
		notifier:       notifier,
		messages:       msgStore,
	}
}

func (h *notifierHarness) depositMessage(t *testing.T, mbID uuid.UUID, receivedAt time.Time) ports.VoicemailMessage {
	t.Helper()
	msgID := uuid.New()
	key := h.tenant.String() + "/voicemail/" + mbID.String() + "/" + msgID.String()
	var out ports.VoicemailMessage
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, _, err = h.messages.Deposit(ctx, tx, ports.VoicemailMessage{
			ID:           msgID,
			TenantID:     h.tenant,
			MailboxID:    mbID,
			CallerNumber: "+237677001122",
			CallerName:   "Jean Paul",
			DurationMS:   15000,
			StorageKey:   key,
			StoreRef:     "platform:local",
			ReceivedAt:   receivedAt,
			ExpiresAt:    receivedAt.Add(30 * 24 * time.Hour),
			NextNotifyAt: receivedAt,
		})
		return err
	}))
	return out
}

func (h *notifierHarness) readMessageState(t *testing.T, msgID uuid.UUID) (notifiedAt *time.Time, failed bool, attempts int, nextAt time.Time) {
	t.Helper()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT notified_at, notify_failed, notify_attempts, next_notify_at
			FROM voicemail_messages
			WHERE tenant_id = $1 AND id = $2`,
			h.tenant.String(), msgID).Scan(&notifiedAt, &failed, &attempts, &nextAt)
	}))
	return
}

func (h *notifierHarness) setTenantTimezone(t *testing.T, tz string) {
	t.Helper()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tenants SET time_zone = $2 WHERE id = $1`, h.tenant.String(), tz)
		return err
	}))
}

func TestNotifier_SendsOnceAndSetsNotifiedAt(t *testing.T) {
	h := newNotifierHarness(t)
	ana, _ := h.member(t, "Ana Ndip", "AGENT")
	ext := h.owned(t, "1001", ana, false)
	mbID := h.mailboxID(t, ext)

	now := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	msg := h.depositMessage(t, mbID, now)

	require.NoError(t, h.notifier.Sweep(context.Background(), now))

	sent := h.mailer.Sent()
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0].Subject, "1001")
	assert.Contains(t, sent[0].Subject, "Jean Paul")
	assert.Contains(t, sent[0].Body, "https://console.example.test/voicemail/"+msg.ID.String())
	assert.NotContains(t, sent[0].Body, msg.StorageKey)
	assert.NotContains(t, sent[0].Body, "platform:local")

	notifiedAt, failed, attempts, _ := h.readMessageState(t, msg.ID)
	require.NotNil(t, notifiedAt)
	assert.False(t, failed)
	assert.Equal(t, 0, attempts)

	// Second sweep does not send again.
	require.NoError(t, h.notifier.Sweep(context.Background(), now.Add(5*time.Second)))
	assert.Len(t, h.mailer.Sent(), 1)
}

func TestNotifier_RedeliveryAndTwoWorkersSendOneEmail(t *testing.T) {
	h := newNotifierHarness(t)
	ana, _ := h.member(t, "Ana Race", "AGENT")
	ext := h.owned(t, "1002", ana, false)
	mbID := h.mailboxID(t, ext)

	now := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	msg := h.depositMessage(t, mbID, now)

	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	h.mailer.onSend = func(_, _, _ string) error {
		entered <- struct{}{}
		<-release
		return nil
	}

	workerB := application.NewVoicemailNotifier(h.pool, application.VoicemailNotifierDeps{
		Scanner:    pbxpg.NewVoicemailScanStore(h.pool),
		Notices:    pbxpg.NewVoicemailMessageStore(),
		Mailboxes:  pbxpg.NewMailboxStore(),
		Principals: h.identity,
		Zones:      h.identity,
		Mailer:     h.mailer,
		ConsoleURL: "https://console.example.test",
	})

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = h.notifier.Sweep(context.Background(), now)
	}()

	// Wait until worker A holds the FOR UPDATE SKIP LOCKED lock inside Send.
	<-entered

	// Worker B sweeps concurrently; SKIP LOCKED must skip the locked message.
	require.NoError(t, workerB.Sweep(context.Background(), now))
	assert.Empty(t, h.mailer.Sent())

	close(release)
	wg.Wait()

	require.Len(t, h.mailer.Sent(), 1)

	// Redelivery after notified_at is set sends nothing.
	h.mailer.onSend = nil
	require.NoError(t, h.notifier.Sweep(context.Background(), now.Add(10*time.Second)))
	assert.Len(t, h.mailer.Sent(), 1)

	notifiedAt, failed, _, _ := h.readMessageState(t, msg.ID)
	require.NotNil(t, notifiedAt)
	assert.False(t, failed)
}

func TestNotifier_RefusingMailerBacksOffThenMarksNotifyFailed(t *testing.T) {
	h := newNotifierHarness(t)
	ana, _ := h.member(t, "Ana Backoff", "AGENT")
	ext := h.owned(t, "1003", ana, false)
	mbID := h.mailboxID(t, ext)

	// Anchor fake clock 3 hours in the past so every backoff step stays
	// <= Postgres NOW() while the worker enforces msg.NextNotifyAt <= now.
	t0 := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	msg := h.depositMessage(t, mbID, t0)

	var calls int
	h.mailer.onSend = func(_, _, _ string) error {
		calls++
		return errors.New("smtp 451 temporary failure")
	}

	// Attempt 1 at t0 -> backoff 30s.
	require.NoError(t, h.notifier.Sweep(context.Background(), t0))
	assert.Equal(t, 1, calls)
	notifiedAt, failed, attempts, nextAt := h.readMessageState(t, msg.ID)
	assert.Nil(t, notifiedAt)
	assert.False(t, failed)
	assert.Equal(t, 1, attempts)
	assert.True(t, nextAt.Equal(t0.Add(30*time.Second)))

	// Before 30s elapses, sweep skips it.
	require.NoError(t, h.notifier.Sweep(context.Background(), t0.Add(29*time.Second)))
	assert.Equal(t, 1, calls)

	// Attempt 2 at t0+30s -> backoff 2m.
	t1 := t0.Add(30 * time.Second)
	require.NoError(t, h.notifier.Sweep(context.Background(), t1))
	assert.Equal(t, 2, calls)
	_, failed, attempts, nextAt = h.readMessageState(t, msg.ID)
	assert.False(t, failed)
	assert.Equal(t, 2, attempts)
	assert.True(t, nextAt.Equal(t1.Add(2*time.Minute)))

	// Attempt 3 at t1+2m -> backoff 10m.
	t2 := t1.Add(2 * time.Minute)
	require.NoError(t, h.notifier.Sweep(context.Background(), t2))
	assert.Equal(t, 3, calls)
	_, failed, attempts, nextAt = h.readMessageState(t, msg.ID)
	assert.False(t, failed)
	assert.Equal(t, 3, attempts)
	assert.True(t, nextAt.Equal(t2.Add(10*time.Minute)))

	// Attempt 4 at t2+10m -> backoff 1h.
	t3 := t2.Add(10 * time.Minute)
	require.NoError(t, h.notifier.Sweep(context.Background(), t3))
	assert.Equal(t, 4, calls)
	_, failed, attempts, nextAt = h.readMessageState(t, msg.ID)
	assert.False(t, failed)
	assert.Equal(t, 4, attempts)
	assert.True(t, nextAt.Equal(t3.Add(time.Hour)))

	// Attempt 5 at t3+1h -> gives up and marks notify_failed.
	t4 := t3.Add(time.Hour)
	require.NoError(t, h.notifier.Sweep(context.Background(), t4))
	assert.Equal(t, 5, calls)
	notifiedAt, failed, attempts, _ = h.readMessageState(t, msg.ID)
	assert.Nil(t, notifiedAt)
	assert.True(t, failed)
	assert.Equal(t, 5, attempts)

	// Further sweeps never retry a failed message.
	require.NoError(t, h.notifier.Sweep(context.Background(), t4.Add(2*time.Hour)))
	assert.Equal(t, 5, calls)
}

func TestNotifier_NoRecipientMarksNotifyFailed(t *testing.T) {
	h := newNotifierHarness(t)
	// Unassigned extension with empty notify_email -> no recipient.
	ext := h.create(t, "1004").Extension.ID
	mbID := h.mailboxID(t, ext)

	now := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	msg := h.depositMessage(t, mbID, now)

	require.NoError(t, h.notifier.Sweep(context.Background(), now))
	assert.Empty(t, h.mailer.Sent())

	notifiedAt, failed, _, _ := h.readMessageState(t, msg.ID)
	assert.Nil(t, notifiedAt)
	assert.True(t, failed)
}

func TestNotifier_MailboxFullTwiceInADaySendsOne(t *testing.T) {
	h := newNotifierHarness(t)
	ana, _ := h.member(t, "Ana Full", "AGENT")
	ext := h.owned(t, "1005", ana, false)
	mbID := h.mailboxID(t, ext)

	// America/New_York in winter is UTC-5:
	// 2026-12-30 04:30 UTC is 2026-12-29 23:30 EST;
	// 2026-12-30 04:45 UTC is 2026-12-29 23:45 EST (same tenant day);
	// 2026-12-30 05:15 UTC is 2026-12-30 00:15 EST (next tenant day, same UTC day!).
	h.setTenantTimezone(t, "America/New_York")

	day1A := time.Date(2026, 12, 30, 4, 30, 0, 0, time.UTC)
	day1B := time.Date(2026, 12, 30, 4, 45, 0, 0, time.UTC)
	day2 := time.Date(2026, 12, 30, 5, 15, 0, 0, time.UTC)

	require.NoError(t, h.notifier.NotifyMailboxFull(context.Background(), h.tenant, mbID, day1A))
	require.NoError(t, h.notifier.NotifyMailboxFull(context.Background(), h.tenant, mbID, day1B))

	sent := h.mailer.Sent()
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0].Subject, "1005")
	assert.Contains(t, sent[0].Subject, "full")

	// Crossing midnight in the tenant's time zone sends one for the new day.
	require.NoError(t, h.notifier.NotifyMailboxFull(context.Background(), h.tenant, mbID, day2))
	assert.Len(t, h.mailer.Sent(), 2)
}
