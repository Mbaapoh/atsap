//go:build integration

package application_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	"atsap-api/internal/recordingstore"
	rspg "atsap-api/internal/recordingstore/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

type retrievalMWIRecorder struct {
	mu    sync.Mutex
	calls []struct {
		mailbox string
		newCnt  int
		saved   int
	}
}

func (m *retrievalMWIRecorder) SetMailboxCounts(_ context.Context, mailboxName string, newCount, savedCount int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, struct {
		mailbox string
		newCnt  int
		saved   int
	}{mailbox: mailboxName, newCnt: newCount, saved: savedCount})
	return nil
}

func (m *retrievalMWIRecorder) last() (mailbox string, newCnt, saved, count int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.calls) == 0 {
		return "", 0, 0, 0
	}
	c := m.calls[len(m.calls)-1]
	return c.mailbox, c.newCnt, c.saved, len(m.calls)
}

type retrievalSpoolRecorder struct {
	mu      sync.Mutex
	deleted []string
}

func (s *retrievalSpoolRecorder) Delete(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleted = append(s.deleted, name)
	return nil
}

func (s *retrievalSpoolRecorder) contains(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.deleted {
		if d == name {
			return true
		}
	}
	return false
}

// instrumentedPinStore wraps PhonePinStore to count RecordPinFailure calls and
// optionally synchronize the first GetPinForUpdate call in concurrency tests.
type instrumentedPinStore struct {
	ports.PhonePinStore
	failureCalls atomic.Int64
	onFirstLock  func()
	firstLocked  atomic.Bool
}

func (s *instrumentedPinStore) GetPinForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ext shareddomain.ExtensionID) (ports.PhonePin, error) {
	pin, err := s.PhonePinStore.GetPinForUpdate(ctx, tx, tenantID, ext)
	if err == nil && s.onFirstLock != nil && s.firstLocked.CompareAndSwap(false, true) {
		s.onFirstLock()
	}
	return pin, err
}

func (s *instrumentedPinStore) RecordPinFailure(
	ctx context.Context,
	tx pgx.Tx,
	tenantID shareddomain.TenantID,
	ext shareddomain.ExtensionID,
	now time.Time,
	window, lockDuration time.Duration,
	maxFailures int,
) (domain.PinLock, error) {
	s.failureCalls.Add(1)
	return s.PhonePinStore.RecordPinFailure(ctx, tx, tenantID, ext, now, window, lockDuration, maxFailures)
}

func setupRetrievalHarness(t *testing.T) (*inboundHarness, *retrievalMWIRecorder, *retrievalSpoolRecorder, *pbxpg.VoicemailMessageStore, *pbxpg.PhonePinStore, *pbxpg.VoicemailSettingsStore) {
	t.Helper()
	h := newInboundHarness(t)
	mwi := &retrievalMWIRecorder{}
	spool := &retrievalSpoolRecorder{}
	msgStore := pbxpg.NewVoicemailMessageStore()
	pinStore := pbxpg.NewPhonePinStore()
	settingsStore := pbxpg.NewVoicemailSettingsStore()
	h.svc = h.svc.WithVoicemailRetrieval(application.VoicemailRetrievalDeps{
		Messages: msgStore,
		Settings: settingsStore,
		Pins:     pinStore,
		Hasher:   application.NewPinHasher(),
		MWI:      mwi,
		Audit:    h.identity,
		Outbox:   pbxpg.NewOutboxStore(),
		Handoffs: rspg.NewHandoffStore(),
		Spool:    spool,
	})
	return h, mwi, spool, msgStore, pinStore, settingsStore
}

func seedMailboxPin(t *testing.T, h *inboundHarness, pinStore *pbxpg.PhonePinStore, extID shareddomain.ExtensionID, pin string, at time.Time) {
	t.Helper()
	hash, err := application.NewPinHasher().Hash(pin)
	require.NoError(t, err)
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return pinStore.SetPinHash(ctx, tx, h.tenant, extID, hash, at)
	}))
}

func getMailboxForExt(t *testing.T, h *inboundHarness, extID shareddomain.ExtensionID) ports.MailboxRecord {
	t.Helper()
	var mb ports.MailboxRecord
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		mb, err = pbxpg.NewMailboxStore().GetMailboxByExtension(ctx, tx, h.tenant, extID)
		return err
	}))
	return mb
}

func seedVoicemailMessage(t *testing.T, h *inboundHarness, mbID uuid.UUID, msgID uuid.UUID, now time.Time) recordingstore.Key {
	t.Helper()
	key := recordingstore.VoicemailMessageKey(h.tenant, mbID, msgID)
	msgStore := pbxpg.NewVoicemailMessageStore()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := msgStore.Deposit(ctx, tx, pbxpg.VoicemailMessage{
			ID:           msgID,
			TenantID:     h.tenant,
			MailboxID:    mbID,
			Folder:       pbxpg.VoicemailFolderNew,
			CallerNumber: "+15550001001",
			CallerName:   "Caller",
			DurationMS:   5000,
			StorageKey:   key.String(),
			StoreRef:     recordingstore.PlatformLocal.String(),
			ReceivedAt:   now,
			ExpiresAt:    now.Add(180 * 24 * time.Hour),
		})
		return err
	}))
	return key
}

func completeFinishedGreetingHandoff(t *testing.T, h *inboundHarness, msgStore *pbxpg.VoicemailMessageStore, spoolName string) string {
	t.Helper()
	completer := application.NewVoicemailGreetingCompleter(h.pool, msgStore, nil)
	var row rspg.Handoff
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var storageKey, storeRef, purpose string
		var meta []byte
		var dur int
		if err := tx.QueryRow(ctx, `
			SELECT id, storage_key, store_ref, purpose, meta, duration_ms
			FROM recording_handoffs
			WHERE tenant_id = $1 AND spool_name = $2 AND state = 'finished'`,
			h.tenant.String(), spoolName).Scan(&row.ID, &storageKey, &storeRef, &purpose, &meta, &dur); err != nil {
			return err
		}
		row.TenantID = h.tenant
		row.StorageKey = storageKey
		row.StoreRef = recordingstore.StoreRef(storeRef)
		row.Purpose = purpose
		row.Meta = json.RawMessage(meta)
		row.DurationMS = dur
		return nil
	}))
	key, err := recordingstore.ParseKey(h.tenant, row.StorageKey)
	require.NoError(t, err)
	require.NoError(t, completer.Complete(context.Background(), recordingstore.HandoffMeta{
		ID:         row.ID,
		TenantID:   h.tenant,
		Purpose:    row.Purpose,
		Key:        key,
		StoreRef:   row.StoreRef,
		DurationMS: row.DurationMS,
		Meta:       row.Meta,
	}))
	return row.StorageKey
}

// pbx-voicemail 5.3 (coverage.md, "Repeated failures lock the PIN"):
// VerifyPhonePin serializes concurrent attempts on the same extension via
// SELECT ... FOR UPDATE and updates extension_pins with one atomic conditional
// UPDATE ... RETURNING so concurrent guesses cannot bypass the 5-failure lock
// limit, a locked PIN is indistinguishable from a wrong PIN, and after 15 min
// it unlocks.
func TestVerifyPin_LockWindowIsOneConditionalUpdate(t *testing.T) {
	h, _, _, _, pinStore, _ := setupRetrievalHarness(t)
	ext := h.createExtension(t, "1001")
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	seedMailboxPin(t, h, pinStore, ext.Extension.ID, "849201", base)

	hasher := application.NewPinHasher()

	// Two concurrent failures count twice (no lost update).
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := application.VerifyPhonePin(context.Background(), h.pool, pinStore, hasher, h.tenant, ext.Extension.ID, "999999", 0, base.Add(time.Second))
			if err != nil {
				errs <- err
				return
			}
			if res.Outcome != domain.PinWrong {
				errs <- assert.AnError
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	var stored ports.PhonePin
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		stored, err = pinStore.GetPin(ctx, tx, h.tenant, ext.Extension.ID)
		return err
	}))
	assert.Equal(t, 2, stored.Lock.Failures, "two concurrent failures must count twice")
	assert.False(t, stored.Lock.Locked(base.Add(2*time.Second)))

	// Drive failures to 4.
	for i := 3; i <= 4; i++ {
		res, err := application.VerifyPhonePin(context.Background(), h.pool, pinStore, hasher, h.tenant, ext.Extension.ID, "999999", 0, base.Add(time.Duration(i)*time.Second))
		require.NoError(t, err)
		assert.Equal(t, domain.PinWrong, res.Outcome)
		assert.Equal(t, i, res.Lock.Failures)
	}

	// Deterministic concurrent race from failures=4: hold the 5th (wrong) attempt
	// right after it acquires FOR UPDATE while 10 concurrent attempts (9 wrong +
	// the correct PIN) queue behind it. Once the 5th wrong attempt commits the
	// lock, at most 1 attempt is evaluated past failures=4 and the correct PIN
	// MUST be refused.
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	spy := &instrumentedPinStore{
		PhonePinStore: pinStore,
		onFirstLock: func() {
			close(firstEntered)
			<-releaseFirst
		},
	}

	const queuedAttempts = 10
	type attemptOutcome struct {
		pin string
		res domain.PinAttemptResult
		err error
	}
	outcomes := make(chan attemptOutcome, queuedAttempts+1)
	var raceWG sync.WaitGroup

	// 1st goroutine: wrong PIN acquiring FOR UPDATE at failures=4.
	raceWG.Add(1)
	go func() {
		defer raceWG.Done()
		res, err := application.VerifyPhonePin(context.Background(), h.pool, spy, hasher, h.tenant, ext.Extension.ID, "999999", 0, base.Add(5*time.Second))
		outcomes <- attemptOutcome{pin: "999999", res: res, err: err}
	}()
	<-firstEntered

	// Launch 10 concurrent goroutines (including the correct PIN) while the 5th
	// attempt is still in flight.
	for i := range queuedAttempts {
		pin := "888888"
		if i == 0 {
			pin = "849201" // correct PIN must be refused once the lock lands
		}
		raceWG.Add(1)
		go func(p string) {
			defer raceWG.Done()
			res, err := application.VerifyPhonePin(context.Background(), h.pool, spy, hasher, h.tenant, ext.Extension.ID, p, 0, base.Add(5*time.Second))
			outcomes <- attemptOutcome{pin: p, res: res, err: err}
		}(pin)
	}
	// Give the 10 goroutines a moment to contend on FOR UPDATE, then release the 5th attempt.
	time.Sleep(40 * time.Millisecond)
	close(releaseFirst)
	raceWG.Wait()
	close(outcomes)

	var accepted int
	for o := range outcomes {
		require.NoError(t, o.err)
		if o.res.Outcome == domain.PinAccepted {
			accepted++
		} else {
			assert.Equal(t, domain.PinWrong, o.res.Outcome)
		}
	}
	assert.Zero(t, accepted, "correct PIN queued behind the locking 5th failure must be refused")
	assert.Equal(t, int64(1), spy.failureCalls.Load(), "at most one attempt may be evaluated past failures=4")

	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		stored, err = pinStore.GetPin(ctx, tx, h.tenant, ext.Extension.ID)
		return err
	}))
	assert.Equal(t, 5, stored.Lock.Failures)
	assert.True(t, stored.Lock.Locked(base.Add(6*time.Second)))

	// While locked, even the correct PIN is answered identically as wrong and does not extend lock.
	lockedRes, err := application.VerifyPhonePin(context.Background(), h.pool, pinStore, hasher, h.tenant, ext.Extension.ID, "849201", 2, base.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, domain.PinWrongHangUp, lockedRes.Outcome, "3rd call attempt hangs up even with right PIN while locked")

	// After 15 minutes the lock expires and the correct PIN is accepted, clearing failures.
	afterUnlock := base.Add(16 * time.Minute)
	okRes, err := application.VerifyPhonePin(context.Background(), h.pool, pinStore, hasher, h.tenant, ext.Extension.ID, "849201", 0, afterUnlock)
	require.NoError(t, err)
	assert.Equal(t, domain.PinAccepted, okRes.Outcome)

	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		stored, err = pinStore.GetPin(ctx, tx, h.tenant, ext.Extension.ID)
		return err
	}))
	assert.Zero(t, stored.Lock.Failures)
	assert.True(t, stored.Lock.LockedUntil.IsZero())
}

// pbx-voicemail 5.3 (coverage.md, "The owner hears a new message with their PIN"):
// *97 + PIN -> 1 plays newest NEW message via PlayStored; PlaybackFinished and
// key 9 mark messages SAVED with pbx.voicemail_folder_changed outbox + MWI;
// key 7 deletes with voicemail.deleted system/phone audit + pbx.voicemail_deleted
// outbox + purge queue + MWI; 0 -> 5 changes the PIN with ValidatePin and
// redacted system/phone audit.
func TestRetrievalSession_PlayedToEndMarksSavedAndPublishesMWI(t *testing.T) {
	h, mwi, _, msgStore, pinStore, _ := setupRetrievalHarness(t)
	ext := h.createExtension(t, "1001")
	mb := getMailboxForExt(t, h, ext.Extension.ID)
	now := time.Now().UTC().Truncate(time.Second)
	seedMailboxPin(t, h, pinStore, ext.Extension.ID, "849201", now)

	// Two NEW messages: msg2 (newer, played first, marked SAVED on PlaybackFinished)
	// and msg1 (older, marked SAVED via key 9).
	msg1ID := uuid.New()
	_ = seedVoicemailMessage(t, h, mb.Mailbox.ID, msg1ID, now.Add(-time.Minute))
	msg2ID := uuid.New()
	key2 := seedVoicemailMessage(t, h, mb.Mailbox.ID, msg2ID, now)

	// Dial *97 from extension 1001's desk phone.
	decision := h.route(t, extSource(ext.Extension.ID), "*97", extSource(ext.Extension.ID))
	assert.Equal(t, telephonyports.RefusalNone, decision.Refuse)
	require.NotNil(t, decision.Voicemail)

	// Start asks for PIN.
	startCmds, err := decision.Voicemail.Start(context.Background())
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(startCmds), 3)
	assert.Equal(t, telephonyports.MediaCommandAnswer, startCmds[0].Kind)
	assert.Equal(t, telephonyports.MediaCommandCollect, startCmds[len(startCmds)-1].Kind)

	// Enter PIN -> main menu.
	menuCmds, err := decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCollected, Digits: "849201"})
	require.NoError(t, err)
	require.Len(t, menuCmds, 1)
	assert.Equal(t, telephonyports.MediaCommandPlay, menuCmds[0].Kind)

	// Press 1 -> PlayStored for newest NEW message (msg2).
	playCmds, err := decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "1"})
	require.NoError(t, err)
	require.Len(t, playCmds, 1)
	assert.Equal(t, telephonyports.MediaCommandPlayStored, playCmds[0].Kind)
	assert.Equal(t, key2, playCmds[0].Key)

	// Playback finishes to end -> marked SAVED + outbox event + MWI published (1 new, 1 saved).
	_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventPlaybackFinished})
	require.NoError(t, err)

	var stored ports.VoicemailMessageRecord
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		stored, err = msgStore.GetMessage(ctx, tx, h.tenant, msg2ID)
		return err
	}))
	assert.Equal(t, domain.FolderSaved, stored.Folder)
	_, newCnt, savedCnt, callCnt := mwi.last()
	assert.Equal(t, 1, callCnt)
	assert.Equal(t, 1, newCnt)
	assert.Equal(t, 1, savedCnt)
	assert.Equal(t, 1, h.countTenantRow(t,
		`SELECT count(*) FROM outbox WHERE event_type = $1 AND aggregate_id = $2 AND payload->>'folder' = 'saved'`,
		application.OutboxVoicemailFolderChanged, msg2ID.String()))

	// Press 7 -> deletes msg2, writes system/phone audit + pbx.voicemail_deleted
	// outbox + queues purge + publishes MWI (1 new, 0 saved), and shifts to msg1.
	_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "7"})
	require.NoError(t, err)

	_, newCnt, savedCnt, callCnt = mwi.last()
	assert.Equal(t, 2, callCnt)
	assert.Equal(t, 1, newCnt)
	assert.Equal(t, 0, savedCnt)
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM voicemail_purge_queue WHERE storage_key = $1`, key2.String()))
	assert.Equal(t, 1, h.countTenantRow(t,
		`SELECT count(*) FROM audit_logs WHERE action = 'voicemail.deleted' AND actor_type = 'system' AND resource_type = 'voicemail_message' AND resource_id = $1 AND after_state->>'reason' = 'user' AND after_state->>'channel' = 'phone'`,
		msg2ID.String()))
	assert.Equal(t, 1, h.countTenantRow(t,
		`SELECT count(*) FROM outbox WHERE event_type = $1 AND aggregate_id = $2 AND payload->>'reason' = 'user'`,
		application.OutboxVoicemailMsgDeleted, msg2ID.String()))

	// Now msg1 is playing; press 9 -> explicitly saves msg1, emitting
	// pbx.voicemail_folder_changed outbox + MWI (0 new, 1 saved).
	_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "9"})
	require.NoError(t, err)
	assert.Equal(t, 1, h.countTenantRow(t,
		`SELECT count(*) FROM outbox WHERE event_type = $1 AND aggregate_id = $2 AND payload->>'folder' = 'saved'`,
		application.OutboxVoicemailFolderChanged, msg1ID.String()))
	_, newCnt, savedCnt, _ = mwi.last()
	assert.Equal(t, 0, newCnt)
	assert.Equal(t, 1, savedCnt)

	// Advance past last message (6 -> vm-nomore returns to main menu), then 0 -> 5 -> change PIN (easy PIN refused,
	// valid PIN entered twice saved & audited redacted as system/phone actor).
	_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "6"})
	require.NoError(t, err)
	_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "0"})
	require.NoError(t, err)
	pinCmds, err := decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "5"})
	require.NoError(t, err)
	assert.Equal(t, telephonyports.MediaCommandCollect, pinCmds[len(pinCmds)-1].Kind)

	// Easy PIN "1234" refused.
	easyCmds, err := decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCollected, Digits: "1234"})
	require.NoError(t, err)
	assert.Contains(t, easyCmds[0].Media, "sound:vm-invalid")

	// Valid PIN entered twice succeeds.
	_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "5"})
	require.NoError(t, err)
	_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCollected, Digits: "739104"})
	require.NoError(t, err)
	doneCmds, err := decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCollected, Digits: "739104"})
	require.NoError(t, err)
	assert.Contains(t, doneCmds[0].Media, "sound:vm-passchanged")

	// New PIN verifies and audit row uses system/phone actor with no plaintext PIN.
	res, err := application.VerifyPhonePin(context.Background(), h.pool, pinStore, application.NewPinHasher(), h.tenant, ext.Extension.ID, "739104", 0, now.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, domain.PinAccepted, res.Outcome)
	assert.Equal(t, 1, h.countTenantRow(t,
		`SELECT count(*) FROM audit_logs WHERE action = 'voicemail.pin_changed' AND actor_type = 'system' AND after_state->>'channel' = 'phone' AND after_state::text NOT LIKE '%739104%'`))
}

// pbx-voicemail 5.3 (coverage.md, "A greeting is recorded by phone"):
// Recording and accepting a greeting stores it in voicemail_greetings via
// recording_handoffs + VoicemailGreetingCompleter; replacing it queues the old
// greeting's audio in voicemail_purge_queue via the AFTER DELETE trigger.
func TestRetrievalSession_GreetingReplaceQueuesOldAudio(t *testing.T) {
	h, _, _, msgStore, pinStore, _ := setupRetrievalHarness(t)
	ext := h.createExtension(t, "1001")
	mb := getMailboxForExt(t, h, ext.Extension.ID)
	now := time.Now().UTC().Truncate(time.Second)
	seedMailboxPin(t, h, pinStore, ext.Extension.ID, "849201", now)

	recordAndAccept := func(kindDigit string) string {
		decision := h.route(t, extSource(ext.Extension.ID), "*97", extSource(ext.Extension.ID))
		require.NotNil(t, decision.Voicemail)
		_, err := decision.Voicemail.Start(context.Background())
		require.NoError(t, err)
		_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCollected, Digits: "849201"})
		require.NoError(t, err)
		_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "0"})
		require.NoError(t, err)
		recCmds, err := decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: kindDigit})
		require.NoError(t, err)
		require.Len(t, recCmds, 2)
		assert.Equal(t, telephonyports.MediaCommandRecord, recCmds[1].Kind)
		assert.Equal(t, 60, recCmds[1].MaxSeconds)
		spoolName := recCmds[1].Name

		_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{
			Kind:     telephonyports.MediaEventRecordingFinished,
			Name:     spoolName,
			Duration: 4 * time.Second,
			Cause:    "dtmf",
		})
		require.NoError(t, err)
		accCmds, err := decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "1"})
		require.NoError(t, err)
		assert.Contains(t, accCmds[0].Media, "sound:vm-msgsaved")

		return completeFinishedGreetingHandoff(t, h, msgStore, spoolName)
	}

	firstKey := recordAndAccept("1")
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM voicemail_greetings WHERE mailbox_id = $1 AND kind = 'unavailable' AND storage_key = $2`, mb.Mailbox.ID, firstKey))
	assert.Equal(t, 0, h.countTenantRow(t, `SELECT count(*) FROM voicemail_purge_queue`))

	secondKey := recordAndAccept("1")
	assert.NotEqual(t, firstKey, secondKey)
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM voicemail_greetings WHERE mailbox_id = $1 AND kind = 'unavailable' AND storage_key = $2`, mb.Mailbox.ID, secondKey))
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM voicemail_purge_queue WHERE storage_key = $1`, firstKey),
		"replacing a greeting must queue the old audio for purge")
}

// pbx-voicemail 5.3 (coverage.md, "A temporary greeting is recorded and removed by phone"):
// Options 0 -> 4 records temporary greeting through the hand-off journal, main
// menu warns vm-tempgreetactive, and 0 -> 4 -> 2 removes it, audits the
// deletion (voicemail.greeting_deleted, system/phone), and queues its audio in
// voicemail_purge_queue.
func TestRetrievalSession_TemporaryGreetingSaveAndRemoveQueuesAudio(t *testing.T) {
	h, _, _, msgStore, pinStore, _ := setupRetrievalHarness(t)
	ext := h.createExtension(t, "1001")
	mb := getMailboxForExt(t, h, ext.Extension.ID)
	now := time.Now().UTC().Truncate(time.Second)
	seedMailboxPin(t, h, pinStore, ext.Extension.ID, "849201", now)

	decision := h.route(t, extSource(ext.Extension.ID), "*97", extSource(ext.Extension.ID))
	require.NotNil(t, decision.Voicemail)
	_, err := decision.Voicemail.Start(context.Background())
	require.NoError(t, err)
	_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCollected, Digits: "849201"})
	require.NoError(t, err)
	_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "0"})
	require.NoError(t, err)
	recCmds, err := decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "4"})
	require.NoError(t, err)
	require.Len(t, recCmds, 2)
	assert.Equal(t, telephonyports.MediaCommandRecord, recCmds[1].Kind)

	_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{
		Kind: telephonyports.MediaEventRecordingFinished, Name: recCmds[1].Name, Duration: 5 * time.Second, Cause: "dtmf",
	})
	require.NoError(t, err)
	_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "1"})
	require.NoError(t, err)

	tempKey := completeFinishedGreetingHandoff(t, h, msgStore, recCmds[1].Name)
	require.NotEmpty(t, tempKey)

	// New call warns vm-tempgreetactive, and 0 -> 4 -> 2 removes it, audits it, and queues purge.
	d2 := h.route(t, extSource(ext.Extension.ID), "*97", extSource(ext.Extension.ID))
	_, err = d2.Voicemail.Start(context.Background())
	require.NoError(t, err)
	menuCmds, err := d2.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCollected, Digits: "849201"})
	require.NoError(t, err)
	assert.Contains(t, menuCmds[0].Media, "sound:vm-tempgreetactive")

	_, err = d2.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "0"})
	require.NoError(t, err)
	_, err = d2.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "4"})
	require.NoError(t, err)
	_, err = d2.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "2"})
	require.NoError(t, err)

	assert.Equal(t, 0, h.countTenantRow(t, `SELECT count(*) FROM voicemail_greetings WHERE mailbox_id = $1 AND kind = 'temporary'`, mb.Mailbox.ID))
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM voicemail_purge_queue WHERE storage_key = $1`, tempKey))
	assert.Equal(t, 1, h.countTenantRow(t,
		`SELECT count(*) FROM audit_logs WHERE action = 'voicemail.greeting_deleted' AND actor_type = 'system' AND resource_type = 'voicemail_greeting' AND resource_id = $1 AND after_state->>'kind' = 'temporary' AND after_state->>'channel' = 'phone'`,
		mb.Mailbox.ID.String()+":temporary"))
}

// pbx-voicemail 5.3 (review blocking item 4): hanging up mid-greeting (while
// recording or during review before pressing 1) deletes the recording_handoffs
// row and spool file so no orphan row or unaccepted greeting remains.
func TestRetrievalSession_CallerLeftMidGreetingCleansUpHandoffAndSpool(t *testing.T) {
	h, _, spool, _, pinStore, _ := setupRetrievalHarness(t)
	ext := h.createExtension(t, "1001")
	mb := getMailboxForExt(t, h, ext.Extension.ID)
	now := time.Now().UTC().Truncate(time.Second)
	seedMailboxPin(t, h, pinStore, ext.Extension.ID, "849201", now)

	startRecording := func() (telephonyports.VoicemailSession, string) {
		decision := h.route(t, extSource(ext.Extension.ID), "*97", extSource(ext.Extension.ID))
		require.NotNil(t, decision.Voicemail)
		_, err := decision.Voicemail.Start(context.Background())
		require.NoError(t, err)
		_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCollected, Digits: "849201"})
		require.NoError(t, err)
		_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "0"})
		require.NoError(t, err)
		recCmds, err := decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "1"})
		require.NoError(t, err)
		require.Len(t, recCmds, 2)
		return decision.Voicemail, recCmds[1].Name
	}

	// Case 1: caller hangs up during recording (retPhaseRecordGreeting).
	sess1, spool1 := startRecording()
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM recording_handoffs WHERE spool_name = $1`, spool1))
	_, err := sess1.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCallerLeft})
	require.NoError(t, err)
	assert.Equal(t, 0, h.countTenantRow(t, `SELECT count(*) FROM recording_handoffs WHERE spool_name = $1`, spool1),
		"CallerLeft during recording must remove the pending hand-off row")
	assert.True(t, spool.contains(spool1), "CallerLeft during recording must delete the spool file")

	// Case 2: caller finishes recording and hangs up during review (retPhaseReviewGreeting).
	sess2, spool2 := startRecording()
	_, err = sess2.On(context.Background(), telephonyports.MediaEvent{
		Kind: telephonyports.MediaEventRecordingFinished, Name: spool2, Duration: 3 * time.Second, Cause: "dtmf",
	})
	require.NoError(t, err)
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM recording_handoffs WHERE spool_name = $1`, spool2))
	_, err = sess2.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCallerLeft})
	require.NoError(t, err)
	assert.Equal(t, 0, h.countTenantRow(t, `SELECT count(*) FROM recording_handoffs WHERE spool_name = $1`, spool2),
		"CallerLeft during review must remove the pending hand-off row")
	assert.True(t, spool.contains(spool2), "CallerLeft during review must delete the spool file")
	assert.Equal(t, 0, h.countTenantRow(t, `SELECT count(*) FROM voicemail_greetings WHERE mailbox_id = $1`, mb.Mailbox.ID))
}

// pbx-voicemail 5.3: require_pin_own_device=false skips PIN on *97, *98 1001
// from another phone still requires PIN, and emergency 112 still wins first.
func TestRetrievalSession_Star97NoPinSettingStar98NeedsPinAndEmergencyFirst(t *testing.T) {
	h, _, _, _, pinStore, settingsStore := setupRetrievalHarness(t)
	ext1001 := h.createExtension(t, "1001")
	ext1002 := h.createExtension(t, "1002")
	now := time.Now().UTC()
	seedMailboxPin(t, h, pinStore, ext1001.Extension.ID, "849201", now)

	// Turn off require_pin_own_device for tenant.
	s := domain.DefaultVoicemailSettings()
	s.RequirePinOwnDevice = false
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return settingsStore.PutVoicemailSettings(ctx, tx, h.tenant, s)
	}))

	// 1001 dials *97 -> enters main menu immediately without PIN Collect.
	own := h.route(t, extSource(ext1001.Extension.ID), "*97", extSource(ext1001.Extension.ID))
	require.NotNil(t, own.Voicemail)
	ownCmds, err := own.Voicemail.Start(context.Background())
	require.NoError(t, err)
	require.Len(t, ownCmds, 2)
	assert.Equal(t, telephonyports.MediaCommandAnswer, ownCmds[0].Kind)
	assert.Contains(t, ownCmds[1].Media, "sound:vm-onefor")

	// 1002 dials *981001 -> STILL requires 1001's PIN even with require_pin_own_device=false.
	other := h.route(t, extSource(ext1002.Extension.ID), "*981001", extSource(ext1002.Extension.ID))
	require.NotNil(t, other.Voicemail)
	otherCmds, err := other.Voicemail.Start(context.Background())
	require.NoError(t, err)
	assert.Equal(t, telephonyports.MediaCommandCollect, otherCmds[len(otherCmds)-1].Kind)
	assert.Contains(t, otherCmds[1].Media, "sound:vm-password")

	// Emergency 112 from the same phone still routes emergency (never voicemail).
	trunk := h.createTrunk(t, "emerg", "203.0.113.99", 10)
	_, err = h.svc.CreateRoute(h.ctx, ports.CreateRouteCommand{
		TenantID: h.tenant, PrefixPattern: "112", Priority: 1, TrunkID: trunk.ID,
	})
	require.NoError(t, err)
	em := h.route(t, extSource(ext1001.Extension.ID), "112", extSource(ext1001.Extension.ID))
	assert.Nil(t, em.Voicemail)
	assert.True(t, em.BypassScreening)
}

// pbx-voicemail 5.3 (review non-blocking items):
// 1. *98 in tenant A cannot reach a mailbox number that exists only in tenant B.
// 2. Greeting recording refuses without Handoffs configured (no broken fallback).
// 3. playStoredCmd redacts ParseKey errors so raw storage keys never leak above Debug (D11).
// 4. Session-level: no PIN set hangs up no_pin_set; 3 wrong PINs hang up pin_failed.
func TestRetrievalSession_CrossTenantIsolationNoHandoffRefusalAndD11Redaction(t *testing.T) {
	h, _, _, msgStore, pinStore, settingsStore := setupRetrievalHarness(t)
	extA := h.createExtension(t, "1001")
	mbA := getMailboxForExt(t, h, extA.Extension.ID)
	now := time.Now().UTC().Truncate(time.Second)

	// No PIN set -> plays vm-nopassword and hangs up no_pin_set.
	noPinDec := h.route(t, extSource(extA.Extension.ID), "*97", extSource(extA.Extension.ID))
	require.NotNil(t, noPinDec.Voicemail)
	noPinCmds, err := noPinDec.Voicemail.Start(context.Background())
	require.NoError(t, err)
	assert.Contains(t, noPinCmds[1].Media, "sound:vm-nopassword")
	assert.Equal(t, telephonyports.MediaCommandHangup, noPinCmds[2].Kind)
	assert.Equal(t, "no_pin_set", noPinCmds[2].Reason)

	// Seed PIN on extA and test 3 wrong PINs -> pin_failed.
	seedMailboxPin(t, h, pinStore, extA.Extension.ID, "849201", now)
	wrongDec := h.route(t, extSource(extA.Extension.ID), "*97", extSource(extA.Extension.ID))
	_, err = wrongDec.Voicemail.Start(context.Background())
	require.NoError(t, err)
	for i := 1; i <= 2; i++ {
		cmds, err := wrongDec.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCollected, Digits: "999999"})
		require.NoError(t, err)
		assert.Contains(t, cmds[0].Media, "sound:vm-incorrect")
		assert.Equal(t, telephonyports.MediaCommandCollect, cmds[len(cmds)-1].Kind)
	}
	thirdCmds, err := wrongDec.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCollected, Digits: "999999"})
	require.NoError(t, err)
	assert.Equal(t, telephonyports.MediaCommandHangup, thirdCmds[len(thirdCmds)-1].Kind)
	assert.Equal(t, "pin_failed", thirdCmds[len(thirdCmds)-1].Reason)

	// Tenant B has extension "7777" with a PIN; tenant A dialling *987777 must
	// not reach tenant B's mailbox under RLS.
	tenantB, ctxB := h.otherTenant(t)
	extB, err := h.svc.CreateExtension(ctxB, ports.CreateExtensionCommand{
		TenantID: tenantB, Number: "7777", DisplayName: "Tenant B", DeviceType: domain.DeviceSIP,
	})
	require.NoError(t, err)
	hashB, err := application.NewPinHasher().Hash("618293")
	require.NoError(t, err)
	require.NoError(t, h.pool.WithTenant(context.Background(), tenantB, func(ctx context.Context, tx pgx.Tx) error {
		return pinStore.SetPinHash(ctx, tx, tenantB, extB.Extension.ID, hashB, now)
	}))

	crossDec := h.route(t, extSource(extA.Extension.ID), "*987777", extSource(extA.Extension.ID))
	require.NotNil(t, crossDec.Voicemail)
	crossCmds, err := crossDec.Voicemail.Start(context.Background())
	require.NoError(t, err)
	assert.Contains(t, crossCmds[1].Media, "sound:vm-incorrect-mailbox")
	assert.NotContains(t, crossCmds[1].Media, "sound:vm-password")

	// Greeting recording without Handoffs configured refuses instead of writing
	// an unbacked greeting row.
	noHandoffSess := application.NewVoicemailRetrievalSession(
		h.pool, pbxpg.NewMailboxStore(),
		application.VoicemailRetrievalDeps{
			Messages: msgStore, Settings: settingsStore, Pins: pinStore, Hasher: application.NewPinHasher(),
		},
		h.tenant, true, &extA.Extension.ID, extA.Extension.Number, nil,
	)
	_, err = noHandoffSess.Start(context.Background())
	require.NoError(t, err)
	_, err = noHandoffSess.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCollected, Digits: "849201"})
	require.NoError(t, err)
	_, err = noHandoffSess.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "0"})
	require.NoError(t, err)
	_, err = noHandoffSess.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "1"})
	require.Error(t, err, "recording a greeting without Handoffs must be refused")

	// D11: corrupt storage_key on a message must never leak raw key in returned
	// error or Warn logs; raw detail is emitted only at Debug.
	const badKey = "t/secret-tenant-leak/vm/secret-msg-key.enc"
	badMsgID := uuid.New()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, _, derr := msgStore.Deposit(ctx, tx, pbxpg.VoicemailMessage{
			ID:           badMsgID,
			TenantID:     h.tenant,
			MailboxID:    mbA.Mailbox.ID,
			Folder:       pbxpg.VoicemailFolderNew,
			CallerNumber: "+15550002222",
			DurationMS:   4000,
			StorageKey:   badKey,
			StoreRef:     recordingstore.PlatformLocal.String(),
			ReceivedAt:   now,
			ExpiresAt:    now.Add(24 * time.Hour),
		})
		return derr
	}))

	var warnBuf, debugBuf bytes.Buffer
	for _, tc := range []struct {
		buf   *bytes.Buffer
		level slog.Level
	}{
		{&warnBuf, slog.LevelWarn},
		{&debugBuf, slog.LevelDebug},
	} {
		sess := application.NewVoicemailRetrievalSession(
			h.pool, pbxpg.NewMailboxStore(),
			application.VoicemailRetrievalDeps{
				Messages: msgStore, Settings: settingsStore, Pins: pinStore, Hasher: application.NewPinHasher(),
				Logger: slog.New(slog.NewTextHandler(tc.buf, &slog.HandlerOptions{Level: tc.level})),
			},
			h.tenant, true, &extA.Extension.ID, extA.Extension.Number, nil,
		)
		_, err = sess.Start(context.Background())
		require.NoError(t, err)
		_, err = sess.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventCollected, Digits: "849201"})
		require.NoError(t, err)
		_, err = sess.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "1"})
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "secret-tenant-leak")
		assert.NotContains(t, err.Error(), "secret-msg-key")
	}
	assert.Empty(t, warnBuf.String())
	assert.Contains(t, debugBuf.String(), "level=DEBUG")
	assert.Contains(t, debugBuf.String(), "secret-msg-key")
}
