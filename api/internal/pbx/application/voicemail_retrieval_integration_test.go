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

func setupRetrievalHarness(t *testing.T) (*inboundHarness, *retrievalMWIRecorder, *pbxpg.VoicemailMessageStore, *pbxpg.PhonePinStore, *pbxpg.VoicemailSettingsStore) {
	t.Helper()
	h := newInboundHarness(t)
	mwi := &retrievalMWIRecorder{}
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
	})
	return h, mwi, msgStore, pinStore, settingsStore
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

// pbx-voicemail 5.3 (coverage.md, "Repeated failures lock the PIN"):
// VerifyPhonePin updates extension_pins with one atomic conditional UPDATE ...
// RETURNING so two concurrent failures count twice, five failures within 15 min
// lock for 15 min, a locked PIN is indistinguishable from a wrong PIN, and
// after 15 min it unlocks.
func TestVerifyPin_LockWindowIsOneConditionalUpdate(t *testing.T) {
	h, _, _, pinStore, _ := setupRetrievalHarness(t)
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

	// Failures 3, 4, 5 lock for 15 minutes.
	for i := 3; i <= 5; i++ {
		res, err := application.VerifyPhonePin(context.Background(), h.pool, pinStore, hasher, h.tenant, ext.Extension.ID, "999999", 0, base.Add(time.Duration(i)*time.Second))
		require.NoError(t, err)
		assert.Equal(t, domain.PinWrong, res.Outcome)
		assert.Equal(t, i, res.Lock.Failures)
		if i == 5 {
			assert.True(t, res.Lock.Locked(base.Add(6*time.Second)))
		}
	}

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
// *97 + PIN -> 1 plays newest NEW message via PlayStored; PlaybackFinished
// marks it SAVED and publishes MWI (0 new, 1 saved); 7 deletes it, queues audio
// in voicemail_purge_queue, and publishes MWI (0 new, 0 saved); 0 -> 5 changes
// the PIN with ValidatePin and redacted audit.
func TestRetrievalSession_PlayedToEndMarksSavedAndPublishesMWI(t *testing.T) {
	h, mwi, msgStore, pinStore, _ := setupRetrievalHarness(t)
	ext := h.createExtension(t, "1001")
	mb := getMailboxForExt(t, h, ext.Extension.ID)
	now := time.Now().UTC().Truncate(time.Second)
	seedMailboxPin(t, h, pinStore, ext.Extension.ID, "849201", now)

	msgID := uuid.New()
	key := seedVoicemailMessage(t, h, mb.Mailbox.ID, msgID, now)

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

	// Press 1 -> PlayStored for our NEW message.
	playCmds, err := decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "1"})
	require.NoError(t, err)
	require.Len(t, playCmds, 1)
	assert.Equal(t, telephonyports.MediaCommandPlayStored, playCmds[0].Kind)
	assert.Equal(t, key, playCmds[0].Key)

	// Playback finishes to end -> marked SAVED + MWI published (0 new, 1 saved).
	_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventPlaybackFinished})
	require.NoError(t, err)

	var stored ports.VoicemailMessageRecord
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		stored, err = msgStore.GetMessage(ctx, tx, h.tenant, msgID)
		return err
	}))
	assert.Equal(t, domain.FolderSaved, stored.Folder)
	_, newCnt, savedCnt, callCnt := mwi.last()
	assert.Equal(t, 1, callCnt)
	assert.Equal(t, 0, newCnt)
	assert.Equal(t, 1, savedCnt)

	// Press 7 -> deletes message, queues purge, publishes MWI (0 new, 0 saved).
	_, err = decision.Voicemail.On(context.Background(), telephonyports.MediaEvent{Kind: telephonyports.MediaEventDigit, Digit: "7"})
	require.NoError(t, err)

	_, newCnt, savedCnt, callCnt = mwi.last()
	assert.Equal(t, 2, callCnt)
	assert.Equal(t, 0, newCnt)
	assert.Equal(t, 0, savedCnt)
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM voicemail_purge_queue WHERE storage_key = $1`, key.String()))

	// Press 0 -> 5 -> change PIN (easy PIN refused, valid PIN entered twice saved & audited redacted).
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

	// New PIN verifies and audit row contains no plaintext PIN.
	res, err := application.VerifyPhonePin(context.Background(), h.pool, pinStore, application.NewPinHasher(), h.tenant, ext.Extension.ID, "739104", 0, now.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, domain.PinAccepted, res.Outcome)
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM audit_logs WHERE action = 'voicemail.pin_changed' AND after_state::text NOT LIKE '%739104%'`))
}

// pbx-voicemail 5.3 (coverage.md, "A greeting is recorded by phone"):
// Recording and accepting a greeting stores it in voicemail_greetings;
// recording and accepting a replacement queues the old greeting's audio in
// voicemail_purge_queue via the AFTER DELETE trigger.
func TestRetrievalSession_GreetingReplaceQueuesOldAudio(t *testing.T) {
	h, _, msgStore, pinStore, _ := setupRetrievalHarness(t)
	handoffStore := rspg.NewHandoffStore()
	h.svc = h.svc.WithVoicemailRetrieval(application.VoicemailRetrievalDeps{
		Messages: msgStore,
		Settings: pbxpg.NewVoicemailSettingsStore(),
		Pins:     pinStore,
		Hasher:   application.NewPinHasher(),
		Handoffs: handoffStore,
		Audit:    h.identity,
	})

	ext := h.createExtension(t, "1001")
	mb := getMailboxForExt(t, h, ext.Extension.ID)
	now := time.Now().UTC().Truncate(time.Second)
	seedMailboxPin(t, h, pinStore, ext.Extension.ID, "849201", now)
	completer := application.NewVoicemailGreetingCompleter(h.pool, msgStore, nil)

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

		// Run the greeting completer over the finished handoff row.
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
// Options 0 -> 4 records temporary greeting, main menu warns vm-tempgreetactive,
// and 0 -> 4 -> 2 removes it and queues its audio in voicemail_purge_queue.
func TestRetrievalSession_TemporaryGreetingSaveAndRemoveQueuesAudio(t *testing.T) {
	h, _, _, pinStore, _ := setupRetrievalHarness(t)
	ext := h.createExtension(t, "1001")
	mb := getMailboxForExt(t, h, ext.Extension.ID)
	now := time.Now().UTC().Truncate(time.Second)
	seedMailboxPin(t, h, pinStore, ext.Extension.ID, "849201", now)

	// Record temporary greeting (no async handoff wired -> saves directly).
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

	var tempKey string
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT storage_key FROM voicemail_greetings WHERE mailbox_id = $1 AND kind = 'temporary'`, mb.Mailbox.ID).Scan(&tempKey)
	}))
	require.NotEmpty(t, tempKey)

	// New call warns vm-tempgreetactive, and 0 -> 4 -> 2 removes it and queues purge.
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
}

// pbx-voicemail 5.3: require_pin_own_device=false skips PIN on *97, *98 1001
// from another phone still requires PIN, and emergency 112 still wins first.
func TestRetrievalSession_Star97NoPinSettingStar98NeedsPinAndEmergencyFirst(t *testing.T) {
	h, _, _, pinStore, settingsStore := setupRetrievalHarness(t)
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
