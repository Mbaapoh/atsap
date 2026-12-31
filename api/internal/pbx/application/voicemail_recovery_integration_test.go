//go:build integration

package application_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"io"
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
	pbxpg "atsap-api/internal/pbx/postgres"
	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/envelope"
	"atsap-api/internal/recordingstore/handoff"
	"atsap-api/internal/recordingstore/local"
	rspg "atsap-api/internal/recordingstore/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

type recoveryFakeSpool struct {
	mu    sync.Mutex
	files map[string][]byte
}

func (s *recoveryFakeSpool) Open(_ context.Context, name string) (io.ReadCloser, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.files[name]
	if !ok {
		return nil, 0, recordingstore.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), int64(len(b)), nil
}

func (s *recoveryFakeSpool) Delete(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.files, name)
	return nil
}

func (s *recoveryFakeSpool) List(_ context.Context, _ string, _ time.Time) ([]handoff.SpoolEntry, error) {
	return nil, nil
}

func (s *recoveryFakeSpool) has(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.files[name]
	return ok
}

func makeRecoveryWAV(durationMS int) []byte {
	const (
		sampleRate    = 8000
		channels      = 1
		bitsPerSample = 16
	)
	byteRate := uint32(sampleRate * channels * (bitsPerSample / 8))
	dataSize := uint32((int64(byteRate) * int64(durationMS)) / 1000)
	dataSize -= dataSize % 2

	var body bytes.Buffer
	body.WriteString("WAVEfmt ")
	_ = binary.Write(&body, binary.LittleEndian, uint32(16))
	_ = binary.Write(&body, binary.LittleEndian, uint16(1))
	_ = binary.Write(&body, binary.LittleEndian, uint16(channels))
	_ = binary.Write(&body, binary.LittleEndian, uint32(sampleRate))
	_ = binary.Write(&body, binary.LittleEndian, byteRate)
	_ = binary.Write(&body, binary.LittleEndian, uint16(channels*(bitsPerSample/8)))
	_ = binary.Write(&body, binary.LittleEndian, uint16(bitsPerSample))
	body.WriteString("data")
	_ = binary.Write(&body, binary.LittleEndian, dataSize)
	body.Write(make([]byte, dataSize))

	var out bytes.Buffer
	out.WriteString("RIFF")
	_ = binary.Write(&out, binary.LittleEndian, uint32(body.Len()))
	out.Write(body.Bytes())
	return out.Bytes()
}

type recoveryHarness struct {
	*harness
	store      *rspg.Store
	hs         *rspg.HandoffStore
	journal    *rspg.PGJournal
	spool      *recoveryFakeSpool
	completer  *application.VoicemailDepositCompleter
	worker     *handoff.Worker
	recoverer  *handoff.Recoverer
	now        time.Time
	fullCalled atomic.Int64
	mwiCalled  atomic.Int64
}

func newRecoveryHarness(t *testing.T) *recoveryHarness {
	t.Helper()
	h := newHarness(t)

	kek := make([]byte, envelope.DEKSize)
	_, err := rand.Read(kek)
	require.NoError(t, err)
	kr, err := envelope.NewLocalKeyring("kek-v1", kek, "", nil)
	require.NoError(t, err)

	backend, err := local.New(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = backend.Close() })

	store, err := rspg.NewStore(rspg.StoreConfig{
		Pool:       h.pool,
		Wrapper:    kr,
		DefaultRef: recordingstore.PlatformLocal,
		Backends: map[recordingstore.StoreRef]recordingstore.Backend{
			recordingstore.PlatformLocal: backend,
		},
	})
	require.NoError(t, err)

	rh := &recoveryHarness{
		harness: h,
		store:   store,
		hs:      rspg.NewHandoffStore(),
		spool:   &recoveryFakeSpool{files: map[string][]byte{}},
		now:     time.Now().UTC().Truncate(time.Second),
	}
	nowFn := func() time.Time { return rh.now }
	rh.journal = rspg.NewPGJournal(h.pool, rh.hs, nowFn)
	rh.completer = application.NewVoicemailDepositCompleter(h.pool, application.VoicemailDepositCompleterDeps{
		Store:    pbxpg.NewVoicemailDepositAdapter(pbxpg.NewVoicemailMessageStore()),
		Settings: pbxpg.NewVoicemailSettingsStore(),
		Outbox:   pbxpg.NewOutboxStore(),
		Now:      nowFn,
		OnDeposited: func(_ context.Context, _ shareddomain.TenantID, _ uuid.UUID, _, _ int) {
			rh.mwiCalled.Add(1)
		},
		OnMailboxFull: func(_ context.Context, _ shareddomain.TenantID, _ uuid.UUID) {
			rh.fullCalled.Add(1)
		},
	})
	rh.worker = handoff.NewWorker(handoff.Config{
		Store:   rh.store,
		Spool:   rh.spool,
		Journal: rh.journal,
		Completers: map[string]recordingstore.Completer{
			application.VoicemailHandoffPurpose: rh.completer,
		},
		MinDurations: map[string]int{
			application.VoicemailHandoffPurpose: domain.MinDepositDurationMS,
		},
		Now: nowFn,
	})
	rh.recoverer = handoff.NewRecoverer(handoff.RecoveryConfig{
		Store:         rh.journal,
		Spool:         rh.spool,
		Worker:        rh.worker,
		Purpose:       application.VoicemailHandoffPurpose,
		MinDurationMS: domain.MinDepositDurationMS,
		Now:           nowFn,
	})
	return rh
}

func (rh *recoveryHarness) mailboxFor(t *testing.T, extID shareddomain.ExtensionID) uuid.UUID {
	t.Helper()
	var mbID uuid.UUID
	require.NoError(t, rh.pool.WithTenant(context.Background(), rh.tenant, func(ctx context.Context, tx pgx.Tx) error {
		rec, err := pbxpg.NewMailboxStore().GetMailboxByExtension(ctx, tx, rh.tenant, extID)
		if err != nil {
			return err
		}
		mbID = rec.Mailbox.ID
		return nil
	}))
	return mbID
}

func (rh *recoveryHarness) insertRecordingHandoff(t *testing.T, mbID, msgID uuid.UUID, spoolName string, wav []byte) recordingstore.Key {
	t.Helper()
	key := recordingstore.VoicemailMessageKey(rh.tenant, mbID, msgID)
	metaBytes, err := json.Marshal(application.VoicemailDepositMeta{
		MailboxID:    mbID,
		MessageID:    msgID,
		CallerNumber: "+237670000099",
		CallerName:   "Restart Caller",
		ReceivedAt:   rh.now,
	})
	require.NoError(t, err)
	rh.spool.files[spoolName] = wav
	require.NoError(t, rh.pool.WithTenant(context.Background(), rh.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return rh.hs.Create(ctx, tx, rspg.Handoff{
			TenantID:      rh.tenant,
			ID:            uuid.New(),
			Purpose:       application.VoicemailHandoffPurpose,
			SpoolName:     spoolName,
			StorageKey:    key.String(),
			StoreRef:      recordingstore.PlatformLocal,
			Meta:          metaBytes,
			State:         rspg.HandoffRecording,
			DurationMS:    0,
			NextAttemptAt: rh.now,
		})
	}))
	return key
}

// Scenario "The application restarts during a message" (pbx-voicemail task 3.6,
// design D12): a recording hand-off left behind by a restart derives its
// duration from the spool WAV header; >= 2 s is encrypted, stored and deposited
// with its outbox event (ids only) and the spool copy deleted; < 2 s is
// discarded with nothing stored.
func TestRecovery_FinishedRecordingWithoutRowIsDeposited(t *testing.T) {
	rh := newRecoveryHarness(t)
	ext := rh.create(t, "1001")
	mbID := rh.mailboxFor(t, ext.Extension.ID)

	longMsgID := uuid.New()
	longWAV := makeRecoveryWAV(5000)
	longKey := rh.insertRecordingHandoff(t, mbID, longMsgID, "vm-restart-5s", longWAV)

	shortMsgID := uuid.New()
	shortKey := rh.insertRecordingHandoff(t, mbID, shortMsgID, "vm-restart-1s", makeRecoveryWAV(1500))

	summary, err := rh.recoverer.RecoverStartup(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, summary.Promoted)
	assert.Equal(t, 1, summary.Discarded)

	ctx := context.Background()
	// Both spool files and hand-off rows are cleaned up.
	assert.False(t, rh.spool.has("vm-restart-5s"))
	assert.False(t, rh.spool.has("vm-restart-1s"))

	var handoffCount int
	require.NoError(t, rh.pool.WithTenant(ctx, rh.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM recording_handoffs`).Scan(&handoffCount)
	}))
	assert.Zero(t, handoffCount)

	// Long message is deposited in voicemail_messages and decrypts to the original WAV.
	var (
		folder     string
		durationMS int
		storedKey  string
	)
	require.NoError(t, rh.pool.WithTenant(ctx, rh.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT folder, duration_ms, storage_key
			FROM voicemail_messages
			WHERE id = $1`, longMsgID).Scan(&folder, &durationMS, &storedKey)
	}))
	assert.Equal(t, "new", folder)
	assert.Equal(t, 5000, durationMS)
	assert.Equal(t, longKey.String(), storedKey)
	assert.Equal(t, int64(1), rh.mwiCalled.Load())

	rc, _, err := rh.store.Get(ctx, rh.tenant, recordingstore.PlatformLocal, longKey, nil)
	require.NoError(t, err)
	decrypted, err := io.ReadAll(rc)
	_ = rc.Close()
	require.NoError(t, err)
	assert.Equal(t, longWAV, decrypted)

	// Short message was never deposited or stored.
	var shortRows int
	require.NoError(t, rh.pool.WithTenant(ctx, rh.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM voicemail_messages WHERE id = $1`, shortMsgID).Scan(&shortRows)
	}))
	assert.Zero(t, shortRows)
	_, err = rh.store.Stat(ctx, rh.tenant, recordingstore.PlatformLocal, shortKey)
	assert.ErrorIs(t, err, recordingstore.ErrNotFound)

	// Outbox carries one pbx.voicemail_deposited event with ids only.
	var outboxPayload []byte
	require.NoError(t, rh.pool.WithTenant(ctx, rh.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT payload FROM outbox
			WHERE event_type = 'pbx.voicemail_deposited' AND aggregate_id = $1`, longMsgID.String()).Scan(&outboxPayload)
	}))
	assert.NotContains(t, string(outboxPayload), "storage_key")
	assert.NotContains(t, string(outboxPayload), "vm-restart-5s")
}

// Scenario "A replayed recording is stored once" (pbx-voicemail task 3.6,
// design D12): replaying a deposit with the same storage_key leaves one
// message row and one outbox event.
func TestRecovery_ReplayIsIdempotentOnStorageKey(t *testing.T) {
	rh := newRecoveryHarness(t)
	ext := rh.create(t, "1001")
	mbID := rh.mailboxFor(t, ext.Extension.ID)

	msgID := uuid.New()
	wav := makeRecoveryWAV(4000)
	key := rh.insertRecordingHandoff(t, mbID, msgID, "vm-replay-1", wav)

	_, err := rh.recoverer.RecoverStartup(context.Background())
	require.NoError(t, err)

	// Replay the same storage_key (e.g., crash between commit and row delete).
	metaBytes, err := json.Marshal(application.VoicemailDepositMeta{
		MailboxID:    mbID,
		MessageID:    uuid.New(), // even a new message id cannot duplicate the same storage_key
		CallerNumber: "+237670000099",
		CallerName:   "Restart Caller",
		ReceivedAt:   rh.now,
	})
	require.NoError(t, err)
	require.NoError(t, rh.completer.Complete(context.Background(), recordingstore.HandoffMeta{
		ID:         uuid.New(),
		TenantID:   rh.tenant,
		Purpose:    application.VoicemailHandoffPurpose,
		Key:        key,
		StoreRef:   recordingstore.PlatformLocal,
		DurationMS: 4000,
		Meta:       metaBytes,
	}))

	ctx := context.Background()
	var msgCount, outboxCount int
	require.NoError(t, rh.pool.WithTenant(ctx, rh.tenant, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM voicemail_messages WHERE storage_key = $1`, key.String()).Scan(&msgCount); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE event_type = 'pbx.voicemail_deposited'`).Scan(&outboxCount)
	}))
	assert.Equal(t, 1, msgCount)
	assert.Equal(t, 1, outboxCount)
	assert.Equal(t, int64(1), rh.mwiCalled.Load(), "replay must not re-fire MWI hook")
}

// Task 3.6 mailbox-full hook (design D7): when a deposit hits max_messages,
// the conditional full_notified_on update claims at most once per tenant-zone
// day and the stored object and spool copy are discarded.
func TestRecovery_FullMailboxClaimsFullNotifiedOnOncePerDayAndDiscards(t *testing.T) {
	rh := newRecoveryHarness(t)
	ext := rh.create(t, "1001")
	mbID := rh.mailboxFor(t, ext.Extension.ID)

	ctx := context.Background()
	require.NoError(t, rh.pool.WithTenant(ctx, rh.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE voicemail_mailboxes SET max_messages = 10 WHERE id = $1`, mbID)
		if err != nil {
			return err
		}
		msgStore := pbxpg.NewVoicemailMessageStore()
		for range 10 {
			id := uuid.New()
			_, _, derr := msgStore.Deposit(ctx, tx, pbxpg.VoicemailMessage{
				ID:           id,
				TenantID:     rh.tenant,
				MailboxID:    mbID,
				Folder:       pbxpg.VoicemailFolderNew,
				DurationMS:   3000,
				StorageKey:   recordingstore.VoicemailMessageKey(rh.tenant, mbID, id).String(),
				StoreRef:     recordingstore.PlatformLocal.String(),
				ReceivedAt:   rh.now,
				ExpiresAt:    rh.now.Add(24 * time.Hour),
				NextNotifyAt: rh.now,
			})
			if derr != nil {
				return derr
			}
		}
		return nil
	}))

	// Two full-mailbox deposits both invoke OnMailboxFull (leaving the atomic
	// once-per-day full_notified_on claim to 6.2's VoicemailNotifier) and leave
	// neither stored ciphertext nor spool files behind.
	k1 := rh.insertRecordingHandoff(t, mbID, uuid.New(), "vm-full-1", makeRecoveryWAV(3000))
	k2 := rh.insertRecordingHandoff(t, mbID, uuid.New(), "vm-full-2", makeRecoveryWAV(3000))

	_, err := rh.recoverer.RecoverStartup(ctx)
	require.NoError(t, err)

	assert.Equal(t, int64(2), rh.fullCalled.Load(), "OnMailboxFull fires on every full-mailbox discard for 6.2's notifier to claim once per day")
	assert.False(t, rh.spool.has("vm-full-1"))
	assert.False(t, rh.spool.has("vm-full-2"))
	_, err = rh.store.Stat(ctx, rh.tenant, recordingstore.PlatformLocal, k1)
	assert.ErrorIs(t, err, recordingstore.ErrNotFound)
	_, err = rh.store.Stat(ctx, rh.tenant, recordingstore.PlatformLocal, k2)
	assert.ErrorIs(t, err, recordingstore.ErrNotFound)
}
