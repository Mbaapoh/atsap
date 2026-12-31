package rpc_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/genproto/atsapbx/v1/atsapbxv1connect"
	identityapp "atsap-api/internal/identity/application"
	identitydomain "atsap-api/internal/identity/domain"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
)

type fakeVoicemailMessageService struct {
	views    []ports.VoicemailMessageView
	view     ports.VoicemailMessageView
	playback ports.VoicemailPlaybackURL
	err      error

	// Optional domain-rule hooks: when set, these run the real domain
	// access / signing logic instead of returning canned values.
	roleBindings map[shareddomain.PrincipalID][]identitydomain.RoleBinding
	mailboxOwner map[uuid.UUID]shareddomain.PrincipalID
	messageMB    map[uuid.UUID]uuid.UUID
	signedURL    func(ctx context.Context, tenant shareddomain.TenantID, ref recordingstore.StoreRef, key recordingstore.Key, ttl time.Duration) (string, time.Time, error)
	signTTL      time.Duration

	gotList       ports.ListVoicemailsQuery
	gotGetID      uuid.UUID
	gotPlayID     uuid.UUID
	gotPlayReason string
	gotMarked     []struct {
		id     uuid.UUID
		folder domain.MessageFolder
	}
	gotDeleted       []uuid.UUID
	gotDeleteGreetMB uuid.UUID
	gotDeleteGreetK  string
}

func (f *fakeVoicemailMessageService) accessFor(ctx context.Context, tenant shareddomain.TenantID, mailboxID uuid.UUID) (domain.VoicemailAccess, bool) {
	if f.roleBindings == nil {
		return domain.VoicemailAccess{}, false
	}
	tc, ok := identityapp.TenantContextFrom(ctx)
	if !ok || tc == nil {
		return domain.VoicemailAccess{}, true
	}
	bindings := f.roleBindings[tc.PrincipalID]
	may := func(action string) bool {
		return identitydomain.IsAuthorized(bindings, action, tenant, identityapp.DefaultPermissions)
	}
	owner := f.mailboxOwner[mailboxID]
	return domain.VoicemailAccess{
		Owner:   may("pbx.self.voicemail") && !owner.IsZero() && owner == tc.PrincipalID,
		ReadAny: may("pbx.voicemail.read_any"),
		Write:   may("pbx.voicemail.write"),
	}, true
}

func (f *fakeVoicemailMessageService) ListVoicemails(ctx context.Context, q ports.ListVoicemailsQuery) ([]ports.VoicemailMessageView, error) {
	f.gotList = q
	if access, enforce := f.accessFor(ctx, q.TenantID, q.MailboxID); enforce {
		if !access.MaySee() {
			return nil, identityports.ErrPermissionDenied
		}
	}
	return f.views, f.err
}

func (f *fakeVoicemailMessageService) GetVoicemail(_ context.Context, _ shareddomain.TenantID, id uuid.UUID) (ports.VoicemailMessageView, error) {
	f.gotGetID = id
	return f.view, f.err
}

func (f *fakeVoicemailMessageService) GetVoicemailPlaybackURL(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID, reason string) (ports.VoicemailPlaybackURL, error) {
	f.gotPlayID = id
	f.gotPlayReason = reason
	mbID := f.view.MailboxID
	if mapped, ok := f.messageMB[id]; ok {
		mbID = mapped
	}
	if access, enforce := f.accessFor(ctx, tenantID, mbID); enforce {
		if err := domain.AuthorizeMessageRead(access, reason); err != nil {
			if errors.Is(err, domain.ErrMailboxNotVisible) {
				return ports.VoicemailPlaybackURL{}, identityports.ErrPermissionDenied
			}
			return ports.VoicemailPlaybackURL{}, err
		}
	}
	if f.err != nil {
		return ports.VoicemailPlaybackURL{}, f.err
	}
	if f.signedURL != nil {
		ttl := f.signTTL
		if ttl <= 0 {
			ttl = recordingstore.MaxMediaTokenTTL
		}
		key := recordingstore.VoicemailMessageKey(tenantID, mbID, id)
		u, exp, err := f.signedURL(ctx, tenantID, recordingstore.PlatformLocal, key, ttl)
		if err != nil {
			return ports.VoicemailPlaybackURL{}, err
		}
		return ports.VoicemailPlaybackURL{URL: u, ExpiresAt: exp}, nil
	}
	return f.playback, nil
}

func (f *fakeVoicemailMessageService) MarkVoicemail(_ context.Context, _ shareddomain.TenantID, id uuid.UUID, folder domain.MessageFolder) (ports.VoicemailMessageView, error) {
	f.gotMarked = append(f.gotMarked, struct {
		id     uuid.UUID
		folder domain.MessageFolder
	}{id: id, folder: folder})
	return f.view, f.err
}

func (f *fakeVoicemailMessageService) DeleteVoicemail(_ context.Context, _ shareddomain.TenantID, id uuid.UUID) error {
	f.gotDeleted = append(f.gotDeleted, id)
	return f.err
}

func (f *fakeVoicemailMessageService) DeleteMailboxGreeting(_ context.Context, _ shareddomain.TenantID, mailboxID uuid.UUID, kind string) error {
	f.gotDeleteGreetMB = mailboxID
	f.gotDeleteGreetK = kind
	return f.err
}

func newVoicemailWireClient(t *testing.T, handler atsapbxv1connect.PbxServiceHandler, tc *identityports.TenantContext) atsapbxv1connect.PbxServiceClient {
	t.Helper()
	mux := http.NewServeMux()
	path, served := atsapbxv1connect.NewPbxServiceHandler(handler)
	mux.Handle(path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tc != nil {
			r = r.WithContext(identityapp.WithTenantContext(r.Context(), tc))
		}
		served.ServeHTTP(w, r)
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return atsapbxv1connect.NewPbxServiceClient(srv.Client(), srv.URL)
}

func sampleMessageView() ports.VoicemailMessageView {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	return ports.VoicemailMessageView{
		ID:           uuid.New(),
		MailboxID:    uuid.New(),
		Folder:       domain.FolderNew,
		CallerNumber: "+237670000011",
		CallerName:   "Marie Tchoumi",
		DurationMS:   14200,
		ReceivedAt:   now,
		ExpiresAt:    now.Add(180 * 24 * time.Hour),
		LinkExpired:  false,
	}
}

// pbx-voicemail task 4.4 (coverage.md, TestListVoicemails_Wire).
func TestListVoicemails_Wire(t *testing.T) {
	e := newEnv(t)
	v := sampleMessageView()
	fake := &fakeVoicemailMessageService{views: []ports.VoicemailMessageView{v}}
	client := newVoicemailWireClient(t, e.h.WithVoicemailMessages(fake), &identityports.TenantContext{
		TenantID: e.tenant, PrincipalID: shareddomain.NewPrincipalID(),
	})
	ctx := context.Background()

	resp, err := client.ListVoicemails(ctx, connect.NewRequest(&atsapbxv1.ListVoicemailsRequest{
		TenantId:  e.tenant.String(),
		MailboxId: v.MailboxID.String(),
		Folder:    atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_NEW,
		Limit:     0,
		Offset:    2,
	}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.GetMessages(), 1)
	assert.Equal(t, 50, fake.gotList.Page.Limit)
	assert.Equal(t, 2, fake.gotList.Page.Offset)
	assert.Equal(t, domain.FolderNew, fake.gotList.Folder)
	msg := resp.Msg.GetMessages()[0]
	assert.Equal(t, v.ID.String(), msg.GetMessageId())
	assert.Equal(t, v.MailboxID.String(), msg.GetMailboxId())
	assert.Equal(t, atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_NEW, msg.GetFolder())
	assert.Equal(t, "+237670000011", msg.GetCallerNumber())
	assert.Equal(t, "Marie Tchoumi", msg.GetCallerName())
	assert.Equal(t, int32(14200), msg.GetDurationMs())
	assert.False(t, msg.GetLinkExpired())

	// Limit > 200 clamps to 200; negative offset and malformed mailbox_id refused.
	_, err = client.ListVoicemails(ctx, connect.NewRequest(&atsapbxv1.ListVoicemailsRequest{
		TenantId: e.tenant.String(), MailboxId: v.MailboxID.String(), Limit: 500,
	}))
	require.NoError(t, err)
	assert.Equal(t, 200, fake.gotList.Page.Limit)

	_, err = client.ListVoicemails(ctx, connect.NewRequest(&atsapbxv1.ListVoicemailsRequest{
		TenantId: e.tenant.String(), MailboxId: v.MailboxID.String(), Offset: -1,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	_, err = client.ListVoicemails(ctx, connect.NewRequest(&atsapbxv1.ListVoicemailsRequest{
		TenantId: e.tenant.String(), MailboxId: "not-a-uuid",
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

// pbx-voicemail task 4.4 (coverage.md, TestGetVoicemail_Wire).
func TestGetVoicemail_Wire(t *testing.T) {
	e := newEnv(t)
	v := sampleMessageView()
	v.Folder = domain.FolderSaved
	v.LinkExpired = true
	fake := &fakeVoicemailMessageService{view: v}
	client := newVoicemailWireClient(t, e.h.WithVoicemailMessages(fake), &identityports.TenantContext{
		TenantID: e.tenant, PrincipalID: shareddomain.NewPrincipalID(),
	})
	ctx := context.Background()

	resp, err := client.GetVoicemail(ctx, connect.NewRequest(&atsapbxv1.GetVoicemailRequest{
		TenantId: e.tenant.String(), MessageId: v.ID.String(),
	}))
	require.NoError(t, err)
	assert.Equal(t, v.ID, fake.gotGetID)
	assert.Equal(t, atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_SAVED, resp.Msg.GetMessage().GetFolder())
	assert.True(t, resp.Msg.GetMessage().GetLinkExpired())

	_, err = client.GetVoicemail(ctx, connect.NewRequest(&atsapbxv1.GetVoicemailRequest{
		TenantId: e.tenant.String(), MessageId: "bad-id",
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

// pbx-voicemail task 4.4 (coverage.md, LLD-03 §3.4 test W): runs over
// httptest with real TENANT_ADMIN role bindings and domain.AuthorizeMessageRead.
func TestGetVoicemailPlaybackURL_NonOwnerWithoutReasonIsInvalidArgument(t *testing.T) {
	e := newEnv(t)
	ownerID := shareddomain.NewPrincipalID()
	adminID := shareddomain.NewPrincipalID()
	v := sampleMessageView()

	signer, err := recordingstore.NewTokenSigner(bytes.Repeat([]byte{0x42}, 32), func() time.Time {
		return time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	})
	require.NoError(t, err)

	fake := &fakeVoicemailMessageService{
		view: v,
		roleBindings: map[shareddomain.PrincipalID][]identitydomain.RoleBinding{
			adminID: {{PrincipalID: adminID, TenantID: e.tenant, Role: "TENANT_ADMIN", Scope: identitydomain.ScopeTenant}},
		},
		mailboxOwner: map[uuid.UUID]shareddomain.PrincipalID{v.MailboxID: ownerID},
		messageMB:    map[uuid.UUID]uuid.UUID{v.ID: v.MailboxID},
		signedURL:    recordingstore.SignedURLFunc(signer),
	}
	client := newVoicemailWireClient(t, e.h.WithVoicemailMessages(fake), &identityports.TenantContext{
		TenantID: e.tenant, PrincipalID: adminID,
	})
	ctx := context.Background()

	// Missing or whitespace-only reason is refused with the LLD refusal text.
	for _, reason := range []*string{nil, proto.String(""), proto.String("   ")} {
		_, err := client.GetVoicemailPlaybackURL(ctx, connect.NewRequest(&atsapbxv1.GetVoicemailPlaybackURLRequest{
			TenantId: e.tenant.String(), MessageId: v.ID.String(), Reason: reason,
		}))
		require.Error(t, err)
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "Give a reason to listen to someone else's voicemail")
	}

	// Supplying a reason succeeds through the same real access rule and signer.
	resp, err := client.GetVoicemailPlaybackURL(ctx, connect.NewRequest(&atsapbxv1.GetVoicemailPlaybackURLRequest{
		TenantId: e.tenant.String(), MessageId: v.ID.String(), Reason: proto.String("Audit ticket #42"),
	}))
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(resp.Msg.GetUrl(), recordingstore.MediaRoutePrefix))
}

// pbx-voicemail task 4.4 (coverage.md, TestGetVoicemailPlaybackURL_IsPlatformOriginOpaqueAndExpiring):
// runs over httptest with a real recordingstore.TokenSigner and SignedURLFunc
// so opacity, platform origin, and the <= 5 minute TTL are genuinely verified.
func TestGetVoicemailPlaybackURL_IsPlatformOriginOpaqueAndExpiring(t *testing.T) {
	e := newEnv(t)
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	signer, err := recordingstore.NewTokenSigner(bytes.Repeat([]byte{0x7f}, 32), clock)
	require.NoError(t, err)

	v := sampleMessageView()
	fake := &fakeVoicemailMessageService{
		view:      v,
		messageMB: map[uuid.UUID]uuid.UUID{v.ID: v.MailboxID},
		signedURL: recordingstore.SignedURLFunc(signer),
		// Ask for longer than 5 min to prove TokenSigner clamps TTL <= 5 min.
		signTTL: 15 * time.Minute,
	}
	client := newVoicemailWireClient(t, e.h.WithVoicemailMessages(fake), &identityports.TenantContext{
		TenantID: e.tenant, PrincipalID: shareddomain.NewPrincipalID(),
	})
	ctx := context.Background()

	resp, err := client.GetVoicemailPlaybackURL(ctx, connect.NewRequest(&atsapbxv1.GetVoicemailPlaybackURLRequest{
		TenantId: e.tenant.String(), MessageId: v.ID.String(), Reason: proto.String("Support ticket #9"),
	}))
	require.NoError(t, err)
	assert.Equal(t, v.ID, fake.gotPlayID)
	assert.Equal(t, "Support ticket #9", fake.gotPlayReason)

	gotURL := resp.Msg.GetUrl()
	assert.True(t, strings.HasPrefix(gotURL, recordingstore.MediaRoutePrefix), "URL must be platform-origin /media/rec/")
	assert.NotContains(t, gotURL, "://", "URL must not carry a storage backend scheme or host")

	wantKey := recordingstore.VoicemailMessageKey(e.tenant, v.MailboxID, v.ID)
	token := strings.TrimPrefix(gotURL, recordingstore.MediaRoutePrefix)
	assert.NotContains(t, token, "/", "token must be a single opaque path segment")
	for _, secretPart := range []string{wantKey.String(), e.tenant.String(), v.MailboxID.String(), v.ID.String(), "platform:local", ".wav", "voicemail"} {
		assert.NotContains(t, token, secretPart, "token must stay opaque and never expose %q", secretPart)
	}

	exp := resp.Msg.GetExpiresAt().AsTime()
	assert.True(t, exp.After(now), "expires_at must be in the future")
	assert.False(t, exp.After(now.Add(recordingstore.MaxMediaTokenTTL)), "TTL must be capped at <= 5 minutes")

	// Token verifies back to the exact tenant, store ref, and storage key.
	claims, err := signer.Verify(token)
	require.NoError(t, err)
	assert.Equal(t, e.tenant, claims.TenantID)
	assert.Equal(t, recordingstore.PlatformLocal, claims.Ref)
	assert.Equal(t, wantKey, claims.Key)

	// Advancing the clock past MaxMediaTokenTTL expires the token.
	now = now.Add(recordingstore.MaxMediaTokenTTL + time.Second)
	_, err = signer.Verify(token)
	assert.ErrorIs(t, err, recordingstore.ErrTokenExpired)
}

// pbx-voicemail task 4.4 (coverage.md, TestListVoicemails_SupervisorNonOwnerIsPermissionDenied):
// runs over httptest with a real SUPERVISOR principal evaluated against
// identityapp.DefaultPermissions and domain.VoicemailAccess / AuthorizeMessageRead.
func TestListVoicemails_SupervisorNonOwnerIsPermissionDenied(t *testing.T) {
	e := newEnv(t)
	ownerID := shareddomain.NewPrincipalID()
	supervisorID := shareddomain.NewPrincipalID()
	otherMsg := sampleMessageView()
	ownMsg := sampleMessageView()

	fake := &fakeVoicemailMessageService{
		views: []ports.VoicemailMessageView{ownMsg},
		view:  otherMsg,
		roleBindings: map[shareddomain.PrincipalID][]identitydomain.RoleBinding{
			supervisorID: {{PrincipalID: supervisorID, TenantID: e.tenant, Role: "SUPERVISOR", Scope: identitydomain.ScopeTenant}},
		},
		mailboxOwner: map[uuid.UUID]shareddomain.PrincipalID{
			otherMsg.MailboxID: ownerID,
			ownMsg.MailboxID:   supervisorID,
		},
		messageMB: map[uuid.UUID]uuid.UUID{
			otherMsg.ID: otherMsg.MailboxID,
			ownMsg.ID:   ownMsg.MailboxID,
		},
	}
	client := newVoicemailWireClient(t, e.h.WithVoicemailMessages(fake), &identityports.TenantContext{
		TenantID: e.tenant, PrincipalID: supervisorID,
	})
	ctx := context.Background()

	// Listing someone else's mailbox as SUPERVISOR is refused as PERMISSION_DENIED.
	_, err := client.ListVoicemails(ctx, connect.NewRequest(&atsapbxv1.ListVoicemailsRequest{
		TenantId: e.tenant.String(), MailboxId: otherMsg.MailboxID.String(),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))

	// Playing someone else's voicemail as SUPERVISOR (even with a reason) is also refused.
	_, err = client.GetVoicemailPlaybackURL(ctx, connect.NewRequest(&atsapbxv1.GetVoicemailPlaybackURLRequest{
		TenantId: e.tenant.String(), MessageId: otherMsg.ID.String(), Reason: proto.String("checking"),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))

	// Control: the same SUPERVISOR principal CAN list their own owned mailbox.
	resp, err := client.ListVoicemails(ctx, connect.NewRequest(&atsapbxv1.ListVoicemailsRequest{
		TenantId: e.tenant.String(), MailboxId: ownMsg.MailboxID.String(),
	}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.GetMessages(), 1)
}

// pbx-voicemail task 4.4 (coverage.md, TestGetVoicemail_OtherTenantIsNotFound).
func TestGetVoicemail_OtherTenantIsNotFound(t *testing.T) {
	e := newEnv(t)
	fake := &fakeVoicemailMessageService{err: ports.ErrVoicemailNotFound}
	client := newVoicemailWireClient(t, e.h.WithVoicemailMessages(fake), &identityports.TenantContext{
		TenantID: e.tenant, PrincipalID: shareddomain.NewPrincipalID(),
	})
	ctx := context.Background()

	// Same-tenant token asking for another tenant's message id -> NOT_FOUND.
	_, err := client.GetVoicemail(ctx, connect.NewRequest(&atsapbxv1.GetVoicemailRequest{
		TenantId: e.tenant.String(), MessageId: uuid.NewString(),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "Voicemail message not found")

	// Cross-tenant tenant_id in request body is rejected before hitting service.
	_, err = client.GetVoicemail(ctx, connect.NewRequest(&atsapbxv1.GetVoicemailRequest{
		TenantId: shareddomain.NewTenantID().String(), MessageId: uuid.NewString(),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))

	// Unauthenticated request is rejected with UNAUTHENTICATED.
	anonClient := newVoicemailWireClient(t, e.h.WithVoicemailMessages(fake), nil)
	_, err = anonClient.GetVoicemail(ctx, connect.NewRequest(&atsapbxv1.GetVoicemailRequest{
		TenantId: e.tenant.String(), MessageId: uuid.NewString(),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

// pbx-voicemail task 4.4 (coverage.md, TestVoicemailResponses_HaveNoEngineOrStorageFields):
// reflection over every slice-1 and slice-4 voicemail response message
// asserting no field carries a PIN/hash, storage key/bucket/path, media file
// name, or engine identifier.
func TestVoicemailResponses_HaveNoEngineOrStorageFields(t *testing.T) {
	banned := []string{
		"hash", "secret", "password", "media", "file", "sound", "recording",
		"storage", "store", "key", "object", "path", "bucket",
		"endpoint", "channel", "bridge", "asterisk", "sip", "pjsip", "aor", "vm",
	}
	pinFlags := []string{"pin_set", "pin_locked", "require_pin_own_device"}
	seen := map[protoreflect.FullName]bool{}
	var walk func(md protoreflect.MessageDescriptor)
	walk = func(md protoreflect.MessageDescriptor) {
		if seen[md.FullName()] || md.FullName().Parent() != "atsapbx.v1" {
			return
		}
		seen[md.FullName()] = true
		fields := md.Fields()
		for i := range fields.Len() {
			f := fields.Get(i)
			name := string(f.Name())
			tokens := strings.Split(name, "_")
			for _, b := range banned {
				assert.NotContains(t, tokens, b, "%s.%s must never be exposed on the wire", md.FullName(), name)
			}
			if slices.Contains(tokens, "pin") {
				assert.Contains(t, pinFlags, name)
				assert.Equal(t, protoreflect.BoolKind, f.Kind())
			}
			if slices.Contains(tokens, "url") {
				assert.Equal(t, protoreflect.FullName("atsapbx.v1.GetVoicemailPlaybackURLResponse"), md.FullName())
			}
			if f.Message() != nil {
				walk(f.Message())
			}
		}
	}
	for _, resp := range []proto.Message{
		&atsapbxv1.ListMailboxesResponse{},
		&atsapbxv1.GetMailboxResponse{},
		&atsapbxv1.UpdateMailboxResponse{},
		&atsapbxv1.SetPhonePinResponse{},
		&atsapbxv1.GetVoicemailSettingsResponse{},
		&atsapbxv1.UpdateVoicemailSettingsResponse{},
		&atsapbxv1.ListVoicemailsResponse{},
		&atsapbxv1.GetVoicemailResponse{},
		&atsapbxv1.GetVoicemailPlaybackURLResponse{},
		&atsapbxv1.MarkVoicemailResponse{},
		&atsapbxv1.DeleteVoicemailResponse{},
		&atsapbxv1.DeleteMailboxGreetingResponse{},
	} {
		walk(resp.ProtoReflect().Descriptor())
	}
	assert.True(t, seen["atsapbx.v1.Mailbox"])
	assert.True(t, seen["atsapbx.v1.VoicemailMessage"])
}

func TestVoicemailMessagesRPC_MarkDeleteGreetingAndErrorMapping(t *testing.T) {
	e := newEnv(t)
	id1, id2, mbID := uuid.New(), uuid.New(), uuid.New()
	fake := &fakeVoicemailMessageService{view: sampleMessageView()}
	tc := &identityports.TenantContext{TenantID: e.tenant, PrincipalID: shareddomain.NewPrincipalID()}
	client := newVoicemailWireClient(t, e.h.WithVoicemailMessages(fake), tc)
	ctx := context.Background()

	// MarkVoicemail.
	_, err := client.MarkVoicemail(ctx, connect.NewRequest(&atsapbxv1.MarkVoicemailRequest{
		TenantId: e.tenant.String(), MessageIds: []string{id1.String(), id2.String()},
		Folder: atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_SAVED,
	}))
	require.NoError(t, err)
	require.Len(t, fake.gotMarked, 2)
	assert.Equal(t, domain.FolderSaved, fake.gotMarked[0].folder)

	// Empty message_ids, > 200 batch size, or unspecified folder rejected.
	_, err = client.MarkVoicemail(ctx, connect.NewRequest(&atsapbxv1.MarkVoicemailRequest{
		TenantId: e.tenant.String(), Folder: atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_NEW,
	}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	tooMany := make([]string, 201)
	for i := range tooMany {
		tooMany[i] = uuid.NewString()
	}
	_, err = client.MarkVoicemail(ctx, connect.NewRequest(&atsapbxv1.MarkVoicemailRequest{
		TenantId: e.tenant.String(), MessageIds: tooMany, Folder: atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_SAVED,
	}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	_, err = client.MarkVoicemail(ctx, connect.NewRequest(&atsapbxv1.MarkVoicemailRequest{
		TenantId: e.tenant.String(), MessageIds: []string{id1.String()},
	}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	// DeleteVoicemail.
	_, err = client.DeleteVoicemail(ctx, connect.NewRequest(&atsapbxv1.DeleteVoicemailRequest{
		TenantId: e.tenant.String(), MessageIds: []string{id1.String()},
	}))
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{id1}, fake.gotDeleted)

	_, err = client.DeleteVoicemail(ctx, connect.NewRequest(&atsapbxv1.DeleteVoicemailRequest{
		TenantId: e.tenant.String(), MessageIds: []string{"bad"},
	}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	_, err = client.DeleteVoicemail(ctx, connect.NewRequest(&atsapbxv1.DeleteVoicemailRequest{
		TenantId: e.tenant.String(), MessageIds: tooMany,
	}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	// DeleteMailboxGreeting for all 4 kinds + unspecified rejection.
	for protoKind, wantKind := range map[atsapbxv1.VoicemailGreetingKind]string{
		atsapbxv1.VoicemailGreetingKind_VOICEMAIL_GREETING_KIND_UNAVAILABLE: "unavailable",
		atsapbxv1.VoicemailGreetingKind_VOICEMAIL_GREETING_KIND_BUSY:        "busy",
		atsapbxv1.VoicemailGreetingKind_VOICEMAIL_GREETING_KIND_NAME:        "name",
		atsapbxv1.VoicemailGreetingKind_VOICEMAIL_GREETING_KIND_TEMPORARY:   "temporary",
	} {
		_, err = client.DeleteMailboxGreeting(ctx, connect.NewRequest(&atsapbxv1.DeleteMailboxGreetingRequest{
			TenantId: e.tenant.String(), MailboxId: mbID.String(), Kind: protoKind,
		}))
		require.NoError(t, err)
		assert.Equal(t, mbID, fake.gotDeleteGreetMB)
		assert.Equal(t, wantKind, fake.gotDeleteGreetK)
	}
	_, err = client.DeleteMailboxGreeting(ctx, connect.NewRequest(&atsapbxv1.DeleteMailboxGreetingRequest{
		TenantId: e.tenant.String(), MailboxId: mbID.String(),
	}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	// Error mappings: greeting not found, mailbox not found, unavailable, invalid input, internal (logs via injected logger).
	for _, tcCase := range []struct {
		name string
		err  error
		code connect.Code
		msg  string
	}{
		{"greeting not found", ports.ErrNotFound, connect.CodeNotFound, "Greeting not found"},
		{"mailbox not found", ports.ErrMailboxNotFound, connect.CodeNotFound, "Mailbox not found"},
		{"unavailable", recordingstore.ErrUnavailable, connect.CodeUnavailable, "temporarily unavailable"},
		{"invalid input", ports.ErrInvalidInput, connect.CodeInvalidArgument, "invalid input"},
		{"internal", errors.New("boom"), connect.CodeInternal, "Voicemail can't be changed right now"},
	} {
		t.Run(tcCase.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logBuf, nil))
			hh := e.h.WithLogger(logger).WithVoicemailMessages(&fakeVoicemailMessageService{err: tcCase.err})
			errClient := newVoicemailWireClient(t, hh, tc)
			_, err := errClient.DeleteMailboxGreeting(ctx, connect.NewRequest(&atsapbxv1.DeleteMailboxGreetingRequest{
				TenantId: e.tenant.String(), MailboxId: mbID.String(),
				Kind: atsapbxv1.VoicemailGreetingKind_VOICEMAIL_GREETING_KIND_TEMPORARY,
			}))
			require.Error(t, err)
			assert.Equal(t, tcCase.code, connect.CodeOf(err))
			assert.Contains(t, err.Error(), tcCase.msg)
			if tcCase.code == connect.CodeInternal {
				assert.Contains(t, logBuf.String(), "voicemail message rpc failed")
			}
		})
	}
}
