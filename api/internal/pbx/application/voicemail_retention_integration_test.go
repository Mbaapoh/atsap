//go:build integration

package application_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identitydomain "atsap-api/internal/identity/domain"
	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/envelope"
	"atsap-api/internal/recordingstore/local"
	rspg "atsap-api/internal/recordingstore/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

type mwiCall struct {
	MailboxName string
	NewCount    int
	SavedCount  int
}

type stubMWIPublisher struct {
	mu    sync.Mutex
	calls []mwiCall
}

func (p *stubMWIPublisher) SetMailboxCounts(_ context.Context, mailboxName string, newCount, savedCount int) error {
	p.mu.Lock()
	p.calls = append(p.calls, mwiCall{MailboxName: mailboxName, NewCount: newCount, SavedCount: savedCount})
	p.mu.Unlock()
	return nil
}

func (p *stubMWIPublisher) Calls() []mwiCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]mwiCall, len(p.calls))
	copy(out, p.calls)
	return out
}

type flakyAudioDeleter struct {
	inner   recordingstore.RecordingStore
	mu      sync.Mutex
	err     error
	deletes int
}

func (d *flakyAudioDeleter) Delete(ctx context.Context, tenant shareddomain.TenantID, ref recordingstore.StoreRef, key recordingstore.Key) error {
	d.mu.Lock()
	d.deletes++
	retErr := d.err
	d.mu.Unlock()
	if retErr != nil {
		return retErr
	}
	return d.inner.Delete(ctx, tenant, ref, key)
}

func (d *flakyAudioDeleter) Deletes() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.deletes
}

type retentionHarness struct {
	*mailboxHarness
	store    *rspg.Store
	audio    *flakyAudioDeleter
	mwi      *stubMWIPublisher
	messages *pbxpg.VoicemailMessageStore
	sweeper  *application.VoicemailRetentionSweeper
}

func newRetentionHarness(t *testing.T) *retentionHarness {
	t.Helper()
	h := newMailboxHarness(t)

	backend, err := local.New(t.TempDir())
	require.NoError(t, err)
	kek := make([]byte, envelope.DEKSize)
	_, err = rand.Read(kek)
	require.NoError(t, err)
	wrapper, err := envelope.NewLocalKeyring("kek-ret-1", kek, "", nil)
	require.NoError(t, err)

	recStore, err := rspg.NewStore(rspg.StoreConfig{
		Pool:       h.pool,
		Wrapper:    wrapper,
		DefaultRef: recordingstore.PlatformLocal,
		Backends:   map[recordingstore.StoreRef]recordingstore.Backend{recordingstore.PlatformLocal: backend},
	})
	require.NoError(t, err)

	audio := &flakyAudioDeleter{inner: recStore}
	mwi := &stubMWIPublisher{}
	msgStore := pbxpg.NewVoicemailMessageStore()
	sweeper := application.NewVoicemailRetentionSweeper(h.pool, application.VoicemailRetentionDeps{
		Scanner: pbxpg.NewVoicemailScanStore(h.pool),
		Store:   msgStore,
		Audio:   audio,
		Audit:   h.identity,
		Outbox:  pbxpg.NewOutboxStore(),
		MWI:     mwi,
	})
	return &retentionHarness{
		mailboxHarness: h,
		store:          recStore,
		audio:          audio,
		mwi:            mwi,
		messages:       msgStore,
		sweeper:        sweeper,
	}
}

func (h *retentionHarness) depositWithAudio(t *testing.T, mbID uuid.UUID, receivedAt, expiresAt time.Time) (ports.VoicemailMessage, recordingstore.Key) {
	t.Helper()
	msgID := uuid.New()
	key := recordingstore.VoicemailMessageKey(h.tenant, mbID, msgID)

	payload := []byte("RIFF\x24\x00\x00\x00WAVEfmt voicemail-audio-payload")
	stored, err := h.store.Put(context.Background(), h.tenant, key, bytes.NewReader(payload), recordingstore.PutOptions{
		ContentType: "audio/wav",
		Size:        int64(len(payload)),
	})
	require.NoError(t, err)

	var out ports.VoicemailMessage
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var derr error
		out, _, derr = h.messages.Deposit(ctx, tx, ports.VoicemailMessage{
			ID:           msgID,
			TenantID:     h.tenant,
			MailboxID:    mbID,
			CallerNumber: "+237677000111",
			DurationMS:   6000,
			StorageKey:   key.String(),
			StoreRef:     stored.Ref.String(),
			ReceivedAt:   receivedAt,
			ExpiresAt:    expiresAt,
			NextNotifyAt: receivedAt,
		})
		return derr
	}))
	return out, key
}

func (h *retentionHarness) countMessages(t *testing.T, mbID uuid.UUID) int {
	t.Helper()
	var n int
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM voicemail_messages WHERE tenant_id = $1 AND mailbox_id = $2`,
			h.tenant.String(), mbID).Scan(&n)
	}))
	return n
}

func (h *retentionHarness) countPurgeQueue(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM voicemail_purge_queue WHERE tenant_id = $1`,
			h.tenant.String()).Scan(&n)
	}))
	return n
}

func TestRetention_ExpiredRowAndAudioDeletedAuditedAndMWI(t *testing.T) {
	h := newRetentionHarness(t)
	ext := h.create(t, "1010").Extension.ID
	mbID := h.mailboxID(t, ext)

	// Anchor expired message slightly in the past so Postgres voicemail_expired
	// sees it while our fake clock controls when IsMessageRetentionDue fires.
	expireAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	expiredMsg, expiredKey := h.depositWithAudio(t, mbID, expireAt.Add(-30*24*time.Hour), expireAt)
	freshMsg, freshKey := h.depositWithAudio(t, mbID, time.Now().UTC(), time.Now().UTC().Add(30*24*time.Hour))

	// Before expires_at on the fake clock: nothing is deleted.
	require.NoError(t, h.sweeper.Sweep(context.Background(), expireAt.Add(-time.Second)))
	assert.Equal(t, 2, h.countMessages(t, mbID))
	_, err := h.store.Stat(context.Background(), h.tenant, recordingstore.PlatformLocal, expiredKey)
	require.NoError(t, err)

	// At expires_at on the fake clock: expired row + audio go; fresh stays.
	require.NoError(t, h.sweeper.Sweep(context.Background(), expireAt))
	assert.Equal(t, 1, h.countMessages(t, mbID))
	assert.Equal(t, 0, h.countPurgeQueue(t))

	_, err = h.store.Stat(context.Background(), h.tenant, recordingstore.PlatformLocal, expiredKey)
	require.ErrorIs(t, err, recordingstore.ErrNotFound)

	_, err = h.store.Stat(context.Background(), h.tenant, recordingstore.PlatformLocal, freshKey)
	require.NoError(t, err)

	// Audit row: voicemail.deleted by system with reason retention and no storage key.
	audits := h.auditRows(t, "voicemail.deleted")
	require.Len(t, audits, 1)
	assert.Contains(t, audits[0], identitydomain.SystemActorID.String())
	assert.Contains(t, audits[0], `"reason": "retention"`)
	assert.Contains(t, audits[0], mbID.String())
	assert.NotContains(t, audits[0], expiredKey.String())

	// Outbox event: pbx.voicemail_deleted with ids and reason only.
	var payload string
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT payload::text FROM outbox
			WHERE tenant_id = $1 AND event_type = $2 AND aggregate_id = $3`,
			h.tenant.String(), application.OutboxVoicemailDeleted, expiredMsg.ID.String()).Scan(&payload)
	}))
	assert.Contains(t, payload, `"reason": "retention"`)
	assert.Contains(t, payload, expiredMsg.ID.String())
	assert.NotContains(t, payload, expiredKey.String())
	assert.NotContains(t, payload, freshMsg.ID.String())

	// MWI updated with remaining counts (1 new, 0 saved).
	mwiCalls := h.mwi.Calls()
	require.Len(t, mwiCalls, 1)
	assert.Equal(t, domain.MailboxMWIName(mbID), mwiCalls[0].MailboxName)
	assert.Equal(t, 1, mwiCalls[0].NewCount)
	assert.Equal(t, 0, mwiCalls[0].SavedCount)
}

func TestRetention_PurgeQueueDeletesAudioOfCascadedMessages(t *testing.T) {
	h := newRetentionHarness(t)
	extDel := h.create(t, "1011").Extension.ID
	mbDel := h.mailboxID(t, extDel)
	extKeep := h.create(t, "1012").Extension.ID
	mbKeep := h.mailboxID(t, extKeep)

	now := time.Now().UTC()
	_, key1 := h.depositWithAudio(t, mbDel, now, now.Add(30*24*time.Hour))
	_, key2 := h.depositWithAudio(t, mbDel, now, now.Add(30*24*time.Hour))
	_, keepKey := h.depositWithAudio(t, mbKeep, now, now.Add(30*24*time.Hour))

	// Deleting the extension cascades its mailbox & messages into voicemail_purge_queue.
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM extensions WHERE tenant_id = $1 AND id = $2`, h.tenant.String(), extDel.String())
		return err
	}))
	assert.Equal(t, 2, h.countPurgeQueue(t))

	require.NoError(t, h.sweeper.Sweep(context.Background(), now))
	assert.Equal(t, 0, h.countPurgeQueue(t))

	_, err := h.store.Stat(context.Background(), h.tenant, recordingstore.PlatformLocal, key1)
	require.ErrorIs(t, err, recordingstore.ErrNotFound)
	_, err = h.store.Stat(context.Background(), h.tenant, recordingstore.PlatformLocal, key2)
	require.ErrorIs(t, err, recordingstore.ErrNotFound)

	// Other extension's message and audio are untouched.
	assert.Equal(t, 1, h.countMessages(t, mbKeep))
	_, err = h.store.Stat(context.Background(), h.tenant, recordingstore.PlatformLocal, keepKey)
	require.NoError(t, err)
}

func TestRetention_MissingObjectIsNotAnError(t *testing.T) {
	h := newRetentionHarness(t)
	ext := h.create(t, "1013").Extension.ID
	mbID := h.mailboxID(t, ext)
	missingKey := recordingstore.VoicemailMessageKey(h.tenant, mbID, uuid.New())

	// Enqueue a purge item whose backing object does not exist.
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO voicemail_purge_queue (tenant_id, storage_key, store_ref, reason)
			VALUES ($1, $2, $3, 'deleted')`,
			h.tenant.String(), missingKey.String(), recordingstore.PlatformLocal.String())
		return err
	}))
	assert.Equal(t, 1, h.countPurgeQueue(t))

	require.NoError(t, h.sweeper.Sweep(context.Background(), time.Now().UTC()))
	assert.Equal(t, 0, h.countPurgeQueue(t))
}

func TestRetention_StorageUnavailableSkipsBatchAndRetries(t *testing.T) {
	h := newRetentionHarness(t)
	ext := h.create(t, "1014").Extension.ID
	mbID := h.mailboxID(t, ext)

	now := time.Now().UTC()
	_, key1 := h.depositWithAudio(t, mbID, now, now.Add(30*24*time.Hour))
	_, key2 := h.depositWithAudio(t, mbID, now, now.Add(30*24*time.Hour))

	// Cascade both into the purge queue.
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM extensions WHERE tenant_id = $1 AND id = $2`, h.tenant.String(), ext.String())
		return err
	}))
	assert.Equal(t, 2, h.countPurgeQueue(t))

	// Storage unreachable -> skips the rest of the batch after first failure.
	h.audio.mu.Lock()
	h.audio.err = recordingstore.ErrUnavailable
	h.audio.mu.Unlock()

	err := h.sweeper.Sweep(context.Background(), now)
	require.ErrorIs(t, err, recordingstore.ErrUnavailable)
	assert.Equal(t, 1, h.audio.Deletes(), "must skip rest of batch on ErrUnavailable")
	assert.Equal(t, 2, h.countPurgeQueue(t), "queue rows remain for retry")

	// Storage recovers -> next sweep purges both objects and clears queue.
	h.audio.mu.Lock()
	h.audio.err = nil
	h.audio.mu.Unlock()

	require.NoError(t, h.sweeper.Sweep(context.Background(), now.Add(10*time.Minute)))
	assert.Equal(t, 0, h.countPurgeQueue(t))
	_, err = h.store.Stat(context.Background(), h.tenant, recordingstore.PlatformLocal, key1)
	require.ErrorIs(t, err, recordingstore.ErrNotFound)
	_, err = h.store.Stat(context.Background(), h.tenant, recordingstore.PlatformLocal, key2)
	require.ErrorIs(t, err, recordingstore.ErrNotFound)
}
