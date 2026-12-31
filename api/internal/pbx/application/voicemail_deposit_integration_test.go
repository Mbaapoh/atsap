//go:build integration

package application_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	pbxpg "atsap-api/internal/pbx/postgres"
	"atsap-api/internal/recordingstore"
	rspg "atsap-api/internal/recordingstore/postgres"
	telephonyports "atsap-api/internal/telephony/ports"
)

type stubSpoolDeleter struct {
	mu      sync.Mutex
	deleted []string
}

func (s *stubSpoolDeleter) Delete(_ context.Context, name string) error {
	s.mu.Lock()
	s.deleted = append(s.deleted, name)
	s.mu.Unlock()
	return nil
}

func (s *stubSpoolDeleter) Deleted() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.deleted))
	copy(out, s.deleted)
	return out
}

func newDepositSessionForTest(
	h *mailboxHarness,
	mbID uuid.UUID,
	reason domain.DepositReason,
	spool *stubSpoolDeleter,
	wake func(),
) *application.VoicemailDepositSession {
	return application.NewVoicemailDepositSession(
		h.pool,
		pbxpg.NewMailboxStore(),
		application.VoicemailDepositDeps{
			Counts:      pbxpg.NewVoicemailMessageStore(),
			Handoffs:    rspg.NewHandoffStore(),
			Spool:       spool,
			DefaultRef:  recordingstore.PlatformLocal,
			WakeHandoff: wake,
		},
		h.tenant,
		mbID,
		reason,
		"+237699000111",
		"Caller One",
		h.clock.Now,
	)
}

func countHandoffs(t *testing.T, h *mailboxHarness) int {
	t.Helper()
	var n int
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM recording_handoffs WHERE tenant_id = $1`, h.tenant.String()).Scan(&n)
	}))
	return n
}

// pbx-voicemail 3.4 (coverage.md, "A message shorter than 2 seconds is
// discarded", LLD-03 §3.4 test I1): a 1.5 s recording leaves no hand-off row,
// stores no message, and deletes the spool file.
func TestDeposit_UnderTwoSecondsStoresNothingAndDeletesAudio(t *testing.T) {
	h := newMailboxHarness(t)
	ana, _ := h.member(t, "Ana Short", "AGENT")
	ext := h.owned(t, "1540", ana, false)
	mbID := h.mailboxID(t, ext)
	spool := &stubSpoolDeleter{}

	sess := newDepositSessionForTest(h, mbID, domain.DepositReasonUnavailable, spool, nil)
	cmds, err := sess.Start(context.Background())
	require.NoError(t, err)
	require.Len(t, cmds, 2)
	assert.Equal(t, telephonyports.MediaCommandAnswer, cmds[0].Kind)
	assert.Equal(t, telephonyports.MediaCommandPlay, cmds[1].Kind)

	// Greeting finishes -> beep.
	cmds, err = sess.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventPlaybackFinished})
	require.NoError(t, err)
	require.Len(t, cmds, 1)
	assert.Equal(t, telephonyports.MediaCommandPlay, cmds[0].Kind)

	// Beep finishes -> handoff row opened BEFORE Record command.
	cmds, err = sess.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventPlaybackFinished})
	require.NoError(t, err)
	require.Len(t, cmds, 1)
	require.Equal(t, telephonyports.MediaCommandRecord, cmds[0].Kind)
	spoolName := cmds[0].Name
	assert.Equal(t, 1, countHandoffs(t, h), "handoff row opened before Record")

	// Recording finishes at 1.5 s -> discarded, handoff row deleted, spool deleted.
	cmds, err = sess.On(context.Background(), telephonyports.MediaEvent{
		Kind:     telephonyports.MediaEventRecordingFinished,
		Name:     spoolName,
		Duration: 1500 * time.Millisecond,
		Cause:    "hangup",
	})
	require.NoError(t, err)
	require.Len(t, cmds, 1)
	assert.Equal(t, telephonyports.MediaCommandHangup, cmds[0].Kind)
	assert.Equal(t, domain.DepositDiscarded, sess.State())
	assert.Equal(t, 0, countHandoffs(t, h), "short recording leaves no hand-off row")
	assert.Equal(t, []string{spoolName}, spool.Deleted(), "short recording deletes spool audio")
}

// pbx-voicemail 3.4 (coverage.md, "A caller who hangs up during the greeting
// leaves nothing"): CallerLeft before the beep opens no handoff row, writes
// no outbox event, and stores nothing.
func TestDepositSession_CallerLeftBeforeBeepWritesNoEvent(t *testing.T) {
	h := newMailboxHarness(t)
	ana, _ := h.member(t, "Ana Early", "AGENT")
	ext := h.owned(t, "1541", ana, false)
	mbID := h.mailboxID(t, ext)
	spool := &stubSpoolDeleter{}

	sess := newDepositSessionForTest(h, mbID, domain.DepositReasonUnavailable, spool, nil)
	_, err := sess.Start(context.Background())
	require.NoError(t, err)

	cmds, err := sess.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCallerLeft})
	require.NoError(t, err)
	assert.Empty(t, cmds)
	assert.Equal(t, domain.DepositDiscarded, sess.State())
	assert.Equal(t, 0, countHandoffs(t, h))
	assert.Empty(t, spool.Deleted())

	var outboxCount int
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE tenant_id = $1 AND event_type LIKE 'pbx.voicemail%'`, h.tenant.String()).Scan(&outboxCount)
	}))
	assert.Equal(t, 0, outboxCount)
}

// pbx-voicemail 3.4 (coverage.md, "A full mailbox is announced"): when
// currentMessages == max_messages, the session plays vm-mailboxfull and
// hangs up with reason voicemail_full without ever recording.
func TestDeposit_FullMailboxRefusedAndCallEndsVoicemailFull(t *testing.T) {
	h := newMailboxHarness(t)
	ana, _ := h.member(t, "Ana Full", "AGENT")
	ext := h.owned(t, "1542", ana, false)
	mbID := h.mailboxID(t, ext)

	// Set max_messages to 10 (domain min) and seed 10 messages.
	mbStore := pbxpg.NewMailboxStore()
	msgStore := pbxpg.NewVoicemailMessageStore()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		mb, err := mbStore.GetMailbox(ctx, tx, h.tenant, mbID)
		if err != nil {
			return err
		}
		cfg := mb.Mailbox.Config
		cfg.MaxMessages = 10
		if err := mbStore.UpdateMailboxConfig(ctx, tx, h.tenant, mbID, cfg, h.clock.Now()); err != nil {
			return err
		}
		for range 10 {
			id := uuid.New()
			key := recordingstore.VoicemailMessageKey(h.tenant, mbID, id)
			_, _, err := msgStore.Deposit(ctx, tx, pbxpg.VoicemailMessage{
				ID: id, TenantID: h.tenant, MailboxID: mbID,
				DurationMS: 4000, StorageKey: key.String(), StoreRef: recordingstore.PlatformLocal.String(),
				ReceivedAt: h.clock.Now(), ExpiresAt: h.clock.Now().Add(24 * time.Hour),
			})
			if err != nil {
				return err
			}
		}
		return nil
	}))

	sess := newDepositSessionForTest(h, mbID, domain.DepositReasonUnavailable, &stubSpoolDeleter{}, nil)
	cmds, err := sess.Start(context.Background())
	require.NoError(t, err)
	require.Len(t, cmds, 2)
	assert.Equal(t, telephonyports.MediaCommandAnswer, cmds[0].Kind)
	assert.Equal(t, telephonyports.MediaCommandPlay, cmds[1].Kind)
	assert.Equal(t, []string{"sound:vm-mailboxfull"}, cmds[1].Media)

	cmds, err = sess.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventPlaybackFinished})
	require.NoError(t, err)
	require.Len(t, cmds, 1)
	assert.Equal(t, telephonyports.MediaCommandHangup, cmds[0].Kind)
	assert.Equal(t, "voicemail_full", cmds[0].Reason)
	assert.Equal(t, 0, countHandoffs(t, h))
}

func TestDepositSession_HappyPathOpensAndFinishesHandoffWithHashSkipAndStoredGreeting(t *testing.T) {
	h := newMailboxHarness(t)
	ana, _ := h.member(t, "Ana Happy", "AGENT")
	ext := h.owned(t, "1543", ana, false)
	mbID := h.mailboxID(t, ext)

	greetKey, err := recordingstore.VoicemailGreetingKey(h.tenant, mbID, recordingstore.GreetingUnavailable, uuid.New())
	require.NoError(t, err)
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO voicemail_greetings (tenant_id, mailbox_id, kind, storage_key, store_ref, duration_ms)
			VALUES ($1, $2, 'unavailable', $3, 'platform:local', 3000)`,
			h.tenant.String(), mbID, greetKey.String())
		return err
	}))

	woken := 0
	spool := &stubSpoolDeleter{}
	sess := newDepositSessionForTest(h, mbID, domain.DepositReasonUnavailable, spool, func() { woken++ })

	// Start plays stored greeting.
	cmds, err := sess.Start(context.Background())
	require.NoError(t, err)
	require.Len(t, cmds, 2)
	assert.Equal(t, telephonyports.MediaCommandPlayStored, cmds[1].Kind)
	assert.Equal(t, greetKey, cmds[1].Key)

	// Caller presses '#' to skip greeting straight to beep.
	cmds, err = sess.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "#"})
	require.NoError(t, err)
	require.Len(t, cmds, 2)
	assert.Equal(t, telephonyports.MediaCommandStopPlayback, cmds[0].Kind)
	assert.Equal(t, telephonyports.MediaCommandPlay, cmds[1].Kind)
	assert.Equal(t, []string{"sound:beep"}, cmds[1].Media)

	// Beep ends -> handoff row opened in state "recording" before Record.
	cmds, err = sess.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventPlaybackFinished})
	require.NoError(t, err)
	require.Len(t, cmds, 1)
	require.Equal(t, telephonyports.MediaCommandRecord, cmds[0].Kind)
	spoolName := cmds[0].Name

	// Caller hangs up mid-recording -> session stays open until RecordingFinished.
	cmds, err = sess.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCallerLeft})
	require.NoError(t, err)
	assert.Empty(t, cmds)

	// RecordingFinished arrives with 5.5 s -> handoff marked "finished", worker woken.
	cmds, err = sess.On(context.Background(), telephonyports.MediaEvent{
		Kind:     telephonyports.MediaEventRecordingFinished,
		Name:     spoolName,
		Duration: 5500 * time.Millisecond,
		Cause:    "hangup",
	})
	require.NoError(t, err)
	assert.Empty(t, cmds, "caller already left so no Hangup needed")
	assert.Equal(t, domain.DepositStored, sess.State())
	assert.Equal(t, 1, woken)
	assert.Empty(t, spool.Deleted())

	var (
		state      string
		durationMS int
		rawMeta    []byte
	)
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT state, duration_ms, meta FROM recording_handoffs
			WHERE tenant_id = $1 AND spool_name = $2`,
			h.tenant.String(), spoolName).Scan(&state, &durationMS, &rawMeta)
	}))
	assert.Equal(t, rspg.HandoffFinished, state)
	assert.Equal(t, 5500, durationMS)

	var meta map[string]any
	require.NoError(t, json.Unmarshal(rawMeta, &meta))
	assert.Equal(t, mbID.String(), meta["mailbox_id"])
	assert.NotEmpty(t, meta["message_id"])
	assert.Equal(t, "+237699000111", meta["caller_number"])
}
