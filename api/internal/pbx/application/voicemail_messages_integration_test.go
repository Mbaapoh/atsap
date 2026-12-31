//go:build integration

package application_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identityapp "atsap-api/internal/identity/application"
	identityports "atsap-api/internal/identity/ports"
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

type vmMWIUpdate struct {
	Name       string
	NewCount   int
	SavedCount int
}

type stubVMMWISetter struct {
	mu      sync.Mutex
	updates []vmMWIUpdate
}

func (m *stubVMMWISetter) SetMailboxCounts(_ context.Context, name string, newCount, savedCount int) error {
	m.mu.Lock()
	m.updates = append(m.updates, vmMWIUpdate{Name: name, NewCount: newCount, SavedCount: savedCount})
	m.mu.Unlock()
	return nil
}

func (m *stubVMMWISetter) Updates() []vmMWIUpdate {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]vmMWIUpdate, len(m.updates))
	copy(out, m.updates)
	return out
}

type voicemailMessagesHarness struct {
	*mailboxHarness
	store    *rspg.Store
	signer   *recordingstore.TokenSigner
	media    http.Handler
	mwi      *stubVMMWISetter
	msgStore *pbxpg.VoicemailMessageStore
	vm       *application.VoicemailMessageService
}

func newVoicemailMessagesHarness(t *testing.T) *voicemailMessagesHarness {
	t.Helper()
	h := newMailboxHarness(t)

	backend, err := local.New(t.TempDir())
	require.NoError(t, err)
	kek := make([]byte, envelope.DEKSize)
	_, err = rand.Read(kek)
	require.NoError(t, err)
	wrapper, err := envelope.NewLocalKeyring("kek-vm42-1", kek, "", nil)
	require.NoError(t, err)

	signer, err := recordingstore.NewTokenSigner(bytes.Repeat([]byte{0x5a}, 32), h.clock.Now)
	require.NoError(t, err)

	recStore, err := rspg.NewStore(rspg.StoreConfig{
		Pool:       h.pool,
		Wrapper:    wrapper,
		DefaultRef: recordingstore.PlatformLocal,
		Backends:   map[recordingstore.StoreRef]recordingstore.Backend{recordingstore.PlatformLocal: backend},
		Signer:     recordingstore.SignedURLFunc(signer),
	})
	require.NoError(t, err)

	msgStore := pbxpg.NewVoicemailMessageStore()
	mwi := &stubVMMWISetter{}
	vm := application.NewVoicemailMessageService(h.pool, application.VoicemailMessageDeps{
		Messages:  msgStore,
		Mailboxes: pbxpg.NewMailboxStore(),
		Settings:  pbxpg.NewVoicemailSettingsStore(),
		Signer:    recStore,
		Authz:     h.roles,
		Audit:     h.identity,
		Outbox:    pbxpg.NewOutboxStore(),
		MWI:       mwi,
		Now:       h.clock.Now,
	})
	authz := application.NewVoicemailNamespaceAuthorizer(h.pool, msgStore)
	media := recordingstore.NewMediaHandler(recStore, signer, map[string]recordingstore.NamespaceAuthorizer{
		"voicemail": authz,
	}, nil)

	return &voicemailMessagesHarness{
		mailboxHarness: h,
		store:          recStore,
		signer:         signer,
		media:          media,
		mwi:            mwi,
		msgStore:       msgStore,
		vm:             vm,
	}
}

func (h *voicemailMessagesHarness) seedMessage(t *testing.T, mbID uuid.UUID, folder domain.MessageFolder, receivedAt time.Time, audio []byte) (pbxpg.VoicemailMessage, recordingstore.Key) {
	t.Helper()
	msgID := uuid.New()
	key := recordingstore.VoicemailMessageKey(h.tenant, mbID, msgID)
	if len(audio) == 0 {
		audio = []byte("RIFF\x24\x00\x00\x00WAVEfmt test-voicemail-audio")
	}
	stored, err := h.store.Put(context.Background(), h.tenant, key, bytes.NewReader(audio), recordingstore.PutOptions{
		ContentType: "audio/wav",
		Size:        int64(len(audio)),
	})
	require.NoError(t, err)

	var out pbxpg.VoicemailMessage
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var derr error
		out, _, derr = h.msgStore.Deposit(ctx, tx, pbxpg.VoicemailMessage{
			ID:           msgID,
			TenantID:     h.tenant,
			MailboxID:    mbID,
			Folder:       string(folder),
			CallerNumber: "+237699001122",
			CallerName:   "Pauline",
			DurationMS:   8000,
			StorageKey:   key.String(),
			StoreRef:     stored.Ref.String(),
			ReceivedAt:   receivedAt,
			ExpiresAt:    receivedAt.Add(180 * 24 * time.Hour),
			NextNotifyAt: receivedAt,
		})
		return derr
	}))
	return out, key
}

func TestListVoicemails_FolderFilterNewestFirst(t *testing.T) {
	h := newVoicemailMessagesHarness(t)
	ana, anaCtx := h.member(t, "Ana List", "AGENT")
	ext := h.owned(t, "1020", ana, false)
	mbID := h.mailboxID(t, ext)

	t1 := h.clock.Now().Add(-3 * time.Hour)
	t2 := h.clock.Now().Add(-2 * time.Hour)
	t3 := h.clock.Now().Add(-1 * time.Hour)

	m1, _ := h.seedMessage(t, mbID, domain.FolderNew, t1, nil)
	m2, _ := h.seedMessage(t, mbID, domain.FolderSaved, t2, nil)
	m3, _ := h.seedMessage(t, mbID, domain.FolderNew, t3, nil)

	newList, err := h.vm.ListVoicemails(anaCtx, ports.ListVoicemailsQuery{
		TenantID: h.tenant, MailboxID: mbID, Folder: domain.FolderNew, Page: ports.Page{Limit: 10},
	})
	require.NoError(t, err)
	require.Len(t, newList, 2)
	assert.Equal(t, m3.ID, newList[0].ID, "newest first")
	assert.Equal(t, m1.ID, newList[1].ID)

	savedList, err := h.vm.ListVoicemails(anaCtx, ports.ListVoicemailsQuery{
		TenantID: h.tenant, MailboxID: mbID, Folder: domain.FolderSaved, Page: ports.Page{Limit: 10},
	})
	require.NoError(t, err)
	require.Len(t, savedList, 1)
	assert.Equal(t, m2.ID, savedList[0].ID)
}

func TestMarkVoicemail_MovesFolderEmitsEventAndPublishesMWI(t *testing.T) {
	h := newVoicemailMessagesHarness(t)
	ana, anaCtx := h.member(t, "Ana Mark", "AGENT")
	ext := h.owned(t, "1021", ana, false)
	mbID := h.mailboxID(t, ext)

	m, _ := h.seedMessage(t, mbID, domain.FolderNew, h.clock.Now(), nil)

	view, err := h.vm.MarkVoicemail(anaCtx, h.tenant, m.ID, domain.FolderSaved)
	require.NoError(t, err)
	assert.Equal(t, domain.FolderSaved, view.Folder)

	// Outbox event carries ids and folder only.
	var payload string
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT payload::text FROM outbox
			WHERE tenant_id = $1 AND event_type = $2 AND aggregate_id = $3`,
			h.tenant.String(), application.OutboxVoicemailFolderChanged, m.ID.String()).Scan(&payload)
	}))
	assert.Contains(t, payload, `"folder": "saved"`)
	assert.NotContains(t, payload, m.StorageKey)

	// MWI published outside tx: 0 new, 1 saved.
	updates := h.mwi.Updates()
	require.Len(t, updates, 1)
	assert.Equal(t, "vm_"+strings.ReplaceAll(mbID.String(), "-", ""), updates[0].Name)
	assert.Equal(t, 0, updates[0].NewCount)
	assert.Equal(t, 1, updates[0].SavedCount)

	// Move back to New -> 1 new, 0 saved.
	view, err = h.vm.MarkVoicemail(anaCtx, h.tenant, m.ID, domain.FolderNew)
	require.NoError(t, err)
	assert.Equal(t, domain.FolderNew, view.Folder)
	updates = h.mwi.Updates()
	require.Len(t, updates, 2)
	assert.Equal(t, 1, updates[1].NewCount)
	assert.Equal(t, 0, updates[1].SavedCount)
}

func TestDeleteVoicemail_RemovesRowQueuesAudioAndAuditsUser(t *testing.T) {
	h := newVoicemailMessagesHarness(t)
	ana, anaCtx := h.member(t, "Ana Delete", "AGENT")
	ext := h.owned(t, "1022", ana, false)
	mbID := h.mailboxID(t, ext)

	m, _ := h.seedMessage(t, mbID, domain.FolderNew, h.clock.Now(), nil)

	require.NoError(t, h.vm.DeleteVoicemail(anaCtx, h.tenant, m.ID))

	// Row is gone.
	_, err := h.vm.GetVoicemail(anaCtx, h.tenant, m.ID)
	require.ErrorIs(t, err, ports.ErrVoicemailNotFound)

	// Purge queue holds the deleted message's audio.
	var queued int
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM voicemail_purge_queue WHERE tenant_id = $1 AND storage_key = $2`,
			h.tenant.String(), m.StorageKey).Scan(&queued)
	}))
	assert.Equal(t, 1, queued)

	// Audit row records user actor and reason "user", never storage key.
	audits := h.auditRows(t, "voicemail.deleted")
	require.Len(t, audits, 1)
	assert.True(t, strings.HasPrefix(audits[0], ana.String()))
	assert.Contains(t, audits[0], `"reason": "user"`)
	assert.NotContains(t, audits[0], m.StorageKey)

	// MWI updated to 0/0.
	updates := h.mwi.Updates()
	require.Len(t, updates, 1)
	assert.Equal(t, 0, updates[0].NewCount)
	assert.Equal(t, 0, updates[0].SavedCount)
}

func TestGetVoicemailPlaybackURL_ReasonWritesOneAuditRow(t *testing.T) {
	h := newVoicemailMessagesHarness(t)
	ana, anaCtx := h.member(t, "Ana Owner", "AGENT")
	admin, adminCtx := h.member(t, "Admin Reader", "TENANT_ADMIN")
	ext := h.owned(t, "1023", ana, false)
	mbID := h.mailboxID(t, ext)

	wav := []byte("RIFF\x24\x00\x00\x00WAVEfmt owner-and-admin-playback")
	m, _ := h.seedMessage(t, mbID, domain.FolderNew, h.clock.Now(), wav)

	// Owner mints URL without a reason -> succeeds, writes NO audit row, streams audio.
	ownerURL, err := h.vm.GetVoicemailPlaybackURL(anaCtx, h.tenant, m.ID, "")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(ownerURL.URL, recordingstore.MediaRoutePrefix))
	assert.NotContains(t, ownerURL.URL, m.StorageKey)
	assert.Empty(t, h.auditRows(t, "voicemail.listened"))

	rec := httptest.NewRecorder()
	h.media.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, ownerURL.URL, nil))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, wav, rec.Body.Bytes())

	// Non-owner admin without reason -> refused with ErrListenReasonRequired, zero audit rows.
	_, err = h.vm.GetVoicemailPlaybackURL(adminCtx, h.tenant, m.ID, "   ")
	require.ErrorIs(t, err, domain.ErrListenReasonRequired)
	assert.Empty(t, h.auditRows(t, "voicemail.listened"))

	// Non-owner admin with reason -> succeeds and writes exactly ONE BR-04 audit row.
	adminURL, err := h.vm.GetVoicemailPlaybackURL(adminCtx, h.tenant, m.ID, "Customer dispute #77")
	require.NoError(t, err)
	audits := h.auditRows(t, "voicemail.listened")
	require.Len(t, audits, 1)
	assert.True(t, strings.HasPrefix(audits[0], admin.String()))
	assert.Contains(t, audits[0], "Customer dispute #77")
	assert.Contains(t, audits[0], m.ID.String())
	assert.NotContains(t, audits[0], m.StorageKey)

	// Deleting the message immediately stops the minted URL from playing.
	require.NoError(t, h.vm.DeleteVoicemail(anaCtx, h.tenant, m.ID))
	recAfterDel := httptest.NewRecorder()
	h.media.ServeHTTP(recAfterDel, httptest.NewRequest(http.MethodGet, adminURL.URL, nil))
	assert.Equal(t, http.StatusNotFound, recAfterDel.Code)
}

func TestDeleteMailboxGreeting_TemporaryQueuesAudioAndRestoresKindGreeting(t *testing.T) {
	h := newVoicemailMessagesHarness(t)
	ana, anaCtx := h.member(t, "Ana Greet", "AGENT")
	ext := h.owned(t, "1024", ana, false)
	mbID := h.mailboxID(t, ext)

	unavailKey, err := recordingstore.VoicemailGreetingKey(h.tenant, mbID, recordingstore.GreetingUnavailable, uuid.New())
	require.NoError(t, err)
	tempKey, err := recordingstore.VoicemailGreetingKey(h.tenant, mbID, recordingstore.GreetingTemporary, uuid.New())
	require.NoError(t, err)

	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO voicemail_greetings (tenant_id, mailbox_id, kind, storage_key, store_ref, duration_ms)
			VALUES ($1, $2, 'unavailable', $3, 'platform:local', 3000),
			       ($1, $2, 'temporary', $4, 'platform:local', 4000)`,
			h.tenant.String(), mbID, unavailKey.String(), tempKey.String())
		return err
	}))

	require.NoError(t, h.vm.DeleteMailboxGreeting(anaCtx, h.tenant, mbID, recordingstore.GreetingTemporary))

	// Temporary greeting removed; unavailable greeting remains.
	var rec ports.MailboxRecord
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var rerr error
		rec, rerr = pbxpg.NewMailboxStore().GetMailbox(ctx, tx, h.tenant, mbID)
		return rerr
	}))
	assert.False(t, rec.Greetings.Temporary)
	assert.True(t, rec.Greetings.Unavailable)

	// Deleted temporary greeting audio is queued for purge.
	var queued int
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM voicemail_purge_queue WHERE tenant_id = $1 AND storage_key = $2`,
			h.tenant.String(), tempKey.String()).Scan(&queued)
	}))
	assert.Equal(t, 1, queued)

	audits := h.auditRows(t, "voicemail.greeting_deleted")
	require.Len(t, audits, 1)
	assert.Contains(t, audits[0], `"kind": "temporary"`)
}

func TestVoicemailMessages_RLSOtherTenantIsNotFound(t *testing.T) {
	h := newVoicemailMessagesHarness(t)
	ana, _ := h.member(t, "Ana TenantA", "AGENT")
	ext := h.owned(t, "1025", ana, false)
	mbID := h.mailboxID(t, ext)
	m, _ := h.seedMessage(t, mbID, domain.FolderNew, h.clock.Now(), nil)

	// Create tenant B with a TENANT_ADMIN principal.
	tenantB := shareddomain.NewTenantID()
	_, err := h.pool.Unwrap().Exec(context.Background(), `INSERT INTO tenants (id, name) VALUES ($1, $2)`, tenantB.String(), "vm-other-"+tenantB.String())
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = h.pool.Unwrap().Exec(context.Background(), `DELETE FROM tenants WHERE id = $1`, tenantB.String())
	})
	otherAdmin := shareddomain.NewPrincipalID()
	otherCtx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{
		TenantID: tenantB, PrincipalID: otherAdmin,
	})
	h.roles.mu.Lock()
	h.roles.roles[otherAdmin] = "TENANT_ADMIN"
	h.roles.mu.Unlock()

	// Under tenant B's RLS, tenant A's message and mailbox are NotFound.
	_, err = h.vm.GetVoicemail(otherCtx, tenantB, m.ID)
	require.ErrorIs(t, err, ports.ErrVoicemailNotFound)

	_, err = h.vm.GetVoicemailPlaybackURL(otherCtx, tenantB, m.ID, "audit")
	require.ErrorIs(t, err, ports.ErrVoicemailNotFound)

	err = h.vm.DeleteVoicemail(otherCtx, tenantB, m.ID)
	require.ErrorIs(t, err, ports.ErrVoicemailNotFound)

	_, err = h.vm.ListVoicemails(otherCtx, ports.ListVoicemailsQuery{
		TenantID: tenantB, MailboxID: mbID, Page: ports.Page{Limit: 10},
	})
	require.ErrorIs(t, err, ports.ErrMailboxNotFound)
}

func TestVoicemailMessages_SameTenantNonOwnerAgentRefused(t *testing.T) {
	h := newVoicemailMessagesHarness(t)
	ana, _ := h.member(t, "Ana Owner2", "AGENT")
	_, bobCtx := h.member(t, "Bob NonOwner", "AGENT")
	ext := h.owned(t, "1026", ana, false)
	mbID := h.mailboxID(t, ext)
	m, _ := h.seedMessage(t, mbID, domain.FolderNew, h.clock.Now(), nil)

	_, err := h.vm.ListVoicemails(bobCtx, ports.ListVoicemailsQuery{
		TenantID: h.tenant, MailboxID: mbID, Page: ports.Page{Limit: 10},
	})
	require.ErrorIs(t, err, ports.ErrMailboxNotFound)

	_, err = h.vm.GetVoicemail(bobCtx, h.tenant, m.ID)
	require.ErrorIs(t, err, ports.ErrVoicemailNotFound)

	_, err = h.vm.GetVoicemailPlaybackURL(bobCtx, h.tenant, m.ID, "curious")
	require.ErrorIs(t, err, ports.ErrVoicemailNotFound)

	_, err = h.vm.MarkVoicemail(bobCtx, h.tenant, m.ID, domain.FolderSaved)
	require.ErrorIs(t, err, ports.ErrVoicemailNotFound)

	err = h.vm.DeleteVoicemail(bobCtx, h.tenant, m.ID)
	require.ErrorIs(t, err, ports.ErrVoicemailNotFound)

	err = h.vm.DeleteMailboxGreeting(bobCtx, h.tenant, mbID, recordingstore.GreetingUnavailable)
	require.ErrorIs(t, err, ports.ErrMailboxNotFound)
}
