package rpc_test

import (
	"context"
	"errors"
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

func (f *fakeVoicemailMessageService) ListVoicemails(_ context.Context, q ports.ListVoicemailsQuery) ([]ports.VoicemailMessageView, error) {
	f.gotList = q
	return f.views, f.err
}

func (f *fakeVoicemailMessageService) GetVoicemail(_ context.Context, _ shareddomain.TenantID, id uuid.UUID) (ports.VoicemailMessageView, error) {
	f.gotGetID = id
	return f.view, f.err
}

func (f *fakeVoicemailMessageService) GetVoicemailPlaybackURL(_ context.Context, _ shareddomain.TenantID, id uuid.UUID, reason string) (ports.VoicemailPlaybackURL, error) {
	f.gotPlayID = id
	f.gotPlayReason = reason
	return f.playback, f.err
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
	h := e.h.WithVoicemailMessages(fake)

	resp, err := h.ListVoicemails(e.ctx, connect.NewRequest(&atsapbxv1.ListVoicemailsRequest{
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
	_, err = h.ListVoicemails(e.ctx, connect.NewRequest(&atsapbxv1.ListVoicemailsRequest{
		TenantId: e.tenant.String(), MailboxId: v.MailboxID.String(), Limit: 500,
	}))
	require.NoError(t, err)
	assert.Equal(t, 200, fake.gotList.Page.Limit)

	_, err = h.ListVoicemails(e.ctx, connect.NewRequest(&atsapbxv1.ListVoicemailsRequest{
		TenantId: e.tenant.String(), MailboxId: v.MailboxID.String(), Offset: -1,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	_, err = h.ListVoicemails(e.ctx, connect.NewRequest(&atsapbxv1.ListVoicemailsRequest{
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
	h := e.h.WithVoicemailMessages(fake)

	resp, err := h.GetVoicemail(e.ctx, connect.NewRequest(&atsapbxv1.GetVoicemailRequest{
		TenantId: e.tenant.String(), MessageId: v.ID.String(),
	}))
	require.NoError(t, err)
	assert.Equal(t, v.ID, fake.gotGetID)
	assert.Equal(t, atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_SAVED, resp.Msg.GetMessage().GetFolder())
	assert.True(t, resp.Msg.GetMessage().GetLinkExpired())

	_, err = h.GetVoicemail(e.ctx, connect.NewRequest(&atsapbxv1.GetVoicemailRequest{
		TenantId: e.tenant.String(), MessageId: "bad-id",
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

// pbx-voicemail task 4.4 (coverage.md, LLD-03 §3.4 test W).
func TestGetVoicemailPlaybackURL_NonOwnerWithoutReasonIsInvalidArgument(t *testing.T) {
	e := newEnv(t)
	fake := &fakeVoicemailMessageService{err: domain.ErrListenReasonRequired}
	h := e.h.WithVoicemailMessages(fake)

	_, err := h.GetVoicemailPlaybackURL(e.ctx, connect.NewRequest(&atsapbxv1.GetVoicemailPlaybackURLRequest{
		TenantId: e.tenant.String(), MessageId: uuid.NewString(),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "Give a reason to listen to someone else's voicemail")
}

// pbx-voicemail task 4.4 (coverage.md, TestGetVoicemailPlaybackURL_IsPlatformOriginOpaqueAndExpiring).
func TestGetVoicemailPlaybackURL_IsPlatformOriginOpaqueAndExpiring(t *testing.T) {
	e := newEnv(t)
	exp := time.Now().UTC().Add(5 * time.Minute).Truncate(time.Second)
	msgID := uuid.New()
	fake := &fakeVoicemailMessageService{
		playback: ports.VoicemailPlaybackURL{
			URL:       "/media/rec/opaque-hmac-token-xyz",
			ExpiresAt: exp,
		},
	}
	h := e.h.WithVoicemailMessages(fake)

	resp, err := h.GetVoicemailPlaybackURL(e.ctx, connect.NewRequest(&atsapbxv1.GetVoicemailPlaybackURLRequest{
		TenantId: e.tenant.String(), MessageId: msgID.String(), Reason: proto.String("Support ticket #9"),
	}))
	require.NoError(t, err)
	assert.Equal(t, msgID, fake.gotPlayID)
	assert.Equal(t, "Support ticket #9", fake.gotPlayReason)
	assert.True(t, strings.HasPrefix(resp.Msg.GetUrl(), recordingstore.MediaRoutePrefix))
	assert.NotContains(t, resp.Msg.GetUrl(), "://")
	assert.NotContains(t, resp.Msg.GetUrl(), msgID.String())
	assert.True(t, resp.Msg.GetExpiresAt().AsTime().Equal(exp))
}

// pbx-voicemail task 4.4 (coverage.md, TestListVoicemails_SupervisorNonOwnerIsPermissionDenied).
func TestListVoicemails_SupervisorNonOwnerIsPermissionDenied(t *testing.T) {
	e := newEnv(t)
	fake := &fakeVoicemailMessageService{err: identityports.ErrPermissionDenied}
	h := e.h.WithVoicemailMessages(fake)

	_, err := h.ListVoicemails(e.ctx, connect.NewRequest(&atsapbxv1.ListVoicemailsRequest{
		TenantId: e.tenant.String(), MailboxId: uuid.NewString(),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
}

// pbx-voicemail task 4.4 (coverage.md, TestGetVoicemail_OtherTenantIsNotFound).
func TestGetVoicemail_OtherTenantIsNotFound(t *testing.T) {
	e := newEnv(t)
	fake := &fakeVoicemailMessageService{err: ports.ErrVoicemailNotFound}
	h := e.h.WithVoicemailMessages(fake)

	// Same-tenant token asking for another tenant's message id -> NOT_FOUND.
	_, err := h.GetVoicemail(e.ctx, connect.NewRequest(&atsapbxv1.GetVoicemailRequest{
		TenantId: e.tenant.String(), MessageId: uuid.NewString(),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	assert.Contains(t, err.Error(), "Voicemail message not found")

	// Cross-tenant tenant_id in request body is rejected before hitting service.
	_, err = h.GetVoicemail(e.ctx, connect.NewRequest(&atsapbxv1.GetVoicemailRequest{
		TenantId: shareddomain.NewTenantID().String(), MessageId: uuid.NewString(),
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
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
	h := e.h.WithVoicemailMessages(fake)

	// MarkVoicemail.
	_, err := h.MarkVoicemail(e.ctx, connect.NewRequest(&atsapbxv1.MarkVoicemailRequest{
		TenantId: e.tenant.String(), MessageIds: []string{id1.String(), id2.String()},
		Folder: atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_SAVED,
	}))
	require.NoError(t, err)
	require.Len(t, fake.gotMarked, 2)
	assert.Equal(t, domain.FolderSaved, fake.gotMarked[0].folder)

	// Empty message_ids or unspecified folder rejected.
	_, err = h.MarkVoicemail(e.ctx, connect.NewRequest(&atsapbxv1.MarkVoicemailRequest{
		TenantId: e.tenant.String(), Folder: atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_NEW,
	}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	_, err = h.MarkVoicemail(e.ctx, connect.NewRequest(&atsapbxv1.MarkVoicemailRequest{
		TenantId: e.tenant.String(), MessageIds: []string{id1.String()},
	}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	// DeleteVoicemail.
	_, err = h.DeleteVoicemail(e.ctx, connect.NewRequest(&atsapbxv1.DeleteVoicemailRequest{
		TenantId: e.tenant.String(), MessageIds: []string{id1.String()},
	}))
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{id1}, fake.gotDeleted)

	_, err = h.DeleteVoicemail(e.ctx, connect.NewRequest(&atsapbxv1.DeleteVoicemailRequest{
		TenantId: e.tenant.String(), MessageIds: []string{"bad"},
	}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	// DeleteMailboxGreeting for all 4 kinds + unspecified rejection.
	for protoKind, wantKind := range map[atsapbxv1.VoicemailGreetingKind]string{
		atsapbxv1.VoicemailGreetingKind_VOICEMAIL_GREETING_KIND_UNAVAILABLE: "unavailable",
		atsapbxv1.VoicemailGreetingKind_VOICEMAIL_GREETING_KIND_BUSY:        "busy",
		atsapbxv1.VoicemailGreetingKind_VOICEMAIL_GREETING_KIND_NAME:        "name",
		atsapbxv1.VoicemailGreetingKind_VOICEMAIL_GREETING_KIND_TEMPORARY:   "temporary",
	} {
		_, err = h.DeleteMailboxGreeting(e.ctx, connect.NewRequest(&atsapbxv1.DeleteMailboxGreetingRequest{
			TenantId: e.tenant.String(), MailboxId: mbID.String(), Kind: protoKind,
		}))
		require.NoError(t, err)
		assert.Equal(t, mbID, fake.gotDeleteGreetMB)
		assert.Equal(t, wantKind, fake.gotDeleteGreetK)
	}
	_, err = h.DeleteMailboxGreeting(e.ctx, connect.NewRequest(&atsapbxv1.DeleteMailboxGreetingRequest{
		TenantId: e.tenant.String(), MailboxId: mbID.String(),
	}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	// Error mappings: greeting not found, mailbox not found, unavailable, invalid input, internal.
	for _, tc := range []struct {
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
		t.Run(tc.name, func(t *testing.T) {
			hh := e.h.WithVoicemailMessages(&fakeVoicemailMessageService{err: tc.err})
			_, err := hh.DeleteMailboxGreeting(e.ctx, connect.NewRequest(&atsapbxv1.DeleteMailboxGreetingRequest{
				TenantId: e.tenant.String(), MailboxId: mbID.String(),
				Kind: atsapbxv1.VoicemailGreetingKind_VOICEMAIL_GREETING_KIND_TEMPORARY,
			}))
			require.Error(t, err)
			assert.Equal(t, tc.code, connect.CodeOf(err))
			assert.Contains(t, err.Error(), tc.msg)
		})
	}
}
