package rpc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/genproto/atsapbx/v1/atsapbxv1connect"
	identityapp "atsap-api/internal/identity/application"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// TestVoicemailContract_EveryRPCIsMountedAndUnimplemented is the
// contract-shape wire test of pbx-voicemail task 1.0c: each mailbox, PIN
// and settings RPC is reachable through the generated client at its public
// procedure path, over HTTP, and answers UNIMPLEMENTED (not NOT_FOUND for
// an unknown route) until task 1.4 implements it. Task 1.4 replaces each
// case with its real behaviour.
func TestVoicemailContract_EveryRPCIsMountedAndUnimplemented(t *testing.T) {
	e := newEnv(t)
	mux := http.NewServeMux()
	mux.Handle(atsapbxv1connect.NewPbxServiceHandler(e.h))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client := atsapbxv1connect.NewPbxServiceClient(srv.Client(), srv.URL)
	ctx := context.Background()
	tenant := e.tenant.String()
	const mailboxID = "00000000-0000-4000-8000-000000000c01"
	const extensionID = "00000000-0000-4000-8000-000000000e01"

	calls := map[string]struct {
		procedure string
		call      func() error
	}{
		"ListMailboxes": {atsapbxv1connect.PbxServiceListMailboxesProcedure, func() error {
			_, err := client.ListMailboxes(ctx, connect.NewRequest(&atsapbxv1.ListMailboxesRequest{TenantId: tenant, OwnedOnly: true}))
			return err
		}},
		"GetMailbox": {atsapbxv1connect.PbxServiceGetMailboxProcedure, func() error {
			_, err := client.GetMailbox(ctx, connect.NewRequest(&atsapbxv1.GetMailboxRequest{TenantId: tenant, MailboxId: mailboxID}))
			return err
		}},
		"UpdateMailbox": {atsapbxv1connect.PbxServiceUpdateMailboxProcedure, func() error {
			_, err := client.UpdateMailbox(ctx, connect.NewRequest(&atsapbxv1.UpdateMailboxRequest{
				TenantId: tenant, MailboxId: mailboxID, NotifyEmail: proto.String("ana@example.com"), MaxMessageSeconds: proto.Int32(120),
			}))
			return err
		}},
		"SetPhonePin": {atsapbxv1connect.PbxServiceSetPhonePinProcedure, func() error {
			_, err := client.SetPhonePin(ctx, connect.NewRequest(&atsapbxv1.SetPhonePinRequest{TenantId: tenant, ExtensionId: extensionID, Pin: "480917"}))
			return err
		}},
		"GetVoicemailSettings": {atsapbxv1connect.PbxServiceGetVoicemailSettingsProcedure, func() error {
			_, err := client.GetVoicemailSettings(ctx, connect.NewRequest(&atsapbxv1.GetVoicemailSettingsRequest{TenantId: tenant}))
			return err
		}},
		"UpdateVoicemailSettings": {atsapbxv1connect.PbxServiceUpdateVoicemailSettingsProcedure, func() error {
			_, err := client.UpdateVoicemailSettings(ctx, connect.NewRequest(&atsapbxv1.UpdateVoicemailSettingsRequest{
				TenantId: tenant, Settings: &atsapbxv1.VoicemailSettings{RetentionDays: 180, EmailLinkDays: 7, RequirePinOwnDevice: true},
			}))
			return err
		}},
	}

	for name, c := range calls {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, "/atsapbx.v1.PbxService/"+name, c.procedure, "the public procedure path")
			err := c.call()
			require.Error(t, err)
			assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err),
				"%s must be mounted and answer UNIMPLEMENTED until task 1.4", name)
		})
	}
	assert.Len(t, calls, 6, "the 1.0c contract has six mailbox, PIN and settings RPCs")
}

// TestVoicemailResponses_CarryNoPinHashMediaOrEndpoint pins design D9 and
// D10 and the 1.0c contract: no field of any slice-1 response, at any
// depth, carries the PIN or its hash, a stored object (key, store, path,
// bucket), a media file or an engine identifier (endpoint, channel). The
// mailbox says only whether a PIN is set and whether it is locked.
func TestVoicemailResponses_CarryNoPinHashMediaOrEndpoint(t *testing.T) {
	banned := []string{
		"hash", "secret", "password", "media", "file", "sound", "recording", "storage", "store", "key", "object",
		"path", "bucket", "url", "endpoint", "channel", "bridge", "asterisk", "sip", "pjsip", "aor", "vm",
	}
	// The only fields allowed to name the PIN: whether it is set or locked,
	// and the tenant's policy flag for the mailbox's own phone.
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
				assert.NotContains(t, tokens, b, "%s.%s names something a response must never carry", md.FullName(), name)
			}
			if slices.Contains(tokens, "pin") {
				assert.Contains(t, pinFlags, name, "%s.%s would carry the PIN", md.FullName(), name)
				assert.Equal(t, protoreflect.BoolKind, f.Kind(), "%s.%s is a flag, never a value", md.FullName(), name)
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
	} {
		walk(resp.ProtoReflect().Descriptor())
	}
	assert.True(t, seen["atsapbx.v1.Mailbox"])
	assert.True(t, seen["atsapbx.v1.MailboxGreetings"])
	assert.True(t, seen["atsapbx.v1.VoicemailSettings"])

	mailbox := (&atsapbxv1.Mailbox{}).ProtoReflect().Descriptor().Fields()
	for _, name := range []protoreflect.Name{"pin_set", "pin_locked", "extension_id", "extension_number", "new_count", "saved_count", "greetings", "owner_principal_id"} {
		assert.NotNil(t, mailbox.ByName(name), "Mailbox carries %s (design D10)", name)
	}
	greetings := (&atsapbxv1.MailboxGreetings{}).ProtoReflect().Descriptor().Fields()
	for _, name := range []protoreflect.Name{"unavailable", "busy", "name", "temporary"} {
		assert.Equal(t, protoreflect.BoolKind, greetings.ByName(name).Kind(), "greeting %s is a flag", name)
	}

	// UpdateMailbox is a partial update: every changeable field has
	// presence, so the owner's notify_email alone never touches the limits.
	update := (&atsapbxv1.UpdateMailboxRequest{}).ProtoReflect().Descriptor().Fields()
	for _, name := range []protoreflect.Name{"enabled", "notify_email", "max_messages", "max_message_seconds"} {
		assert.True(t, update.ByName(name).HasPresence(), "UpdateMailboxRequest.%s is optional", name)
	}
}

// TestVoicemailSlice4Contract_EveryRPCIsMountedAndImplemented is the
// contract-shape wire test of pbx-voicemail task 4.0c, updated by task 4.4:
// with WithVoicemailMessages wired, each of the six slice-4 procedures
// answers through the generated client over httptest and is never
// UNIMPLEMENTED. Unconfigured, each stays UNIMPLEMENTED.
func TestVoicemailSlice4Contract_EveryRPCIsMountedAndImplemented(t *testing.T) {
	e := newEnv(t)
	v := sampleMessageView()
	fake := &fakeVoicemailMessageService{
		views: []ports.VoicemailMessageView{v},
		view:  v,
		playback: ports.VoicemailPlaybackURL{
			URL:       "/media/rec/contract-token",
			ExpiresAt: v.ReceivedAt.Add(300_000_000_000),
		},
	}

	newClient := func(t *testing.T, handler atsapbxv1connect.PbxServiceHandler) atsapbxv1connect.PbxServiceClient {
		t.Helper()
		mux := http.NewServeMux()
		path, served := atsapbxv1connect.NewPbxServiceHandler(handler)
		mux.Handle(path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			served.ServeHTTP(w, r.WithContext(identityapp.WithTenantContext(r.Context(),
				&identityports.TenantContext{TenantID: e.tenant, PrincipalID: shareddomain.NewPrincipalID()})))
		}))
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return atsapbxv1connect.NewPbxServiceClient(srv.Client(), srv.URL)
	}

	ctx := context.Background()
	tenant := e.tenant.String()
	const mailboxID = "00000000-0000-4000-8000-000000000c01"
	const messageID = "00000000-0000-4000-8000-000000000d01"

	makeCalls := func(client atsapbxv1connect.PbxServiceClient) map[string]struct {
		procedure string
		call      func() error
	} {
		return map[string]struct {
			procedure string
			call      func() error
		}{
			"ListVoicemails": {atsapbxv1connect.PbxServiceListVoicemailsProcedure, func() error {
				_, err := client.ListVoicemails(ctx, connect.NewRequest(&atsapbxv1.ListVoicemailsRequest{
					TenantId: tenant, MailboxId: mailboxID, Folder: atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_NEW,
				}))
				return err
			}},
			"GetVoicemail": {atsapbxv1connect.PbxServiceGetVoicemailProcedure, func() error {
				_, err := client.GetVoicemail(ctx, connect.NewRequest(&atsapbxv1.GetVoicemailRequest{
					TenantId: tenant, MessageId: messageID,
				}))
				return err
			}},
			"GetVoicemailPlaybackURL": {atsapbxv1connect.PbxServiceGetVoicemailPlaybackURLProcedure, func() error {
				_, err := client.GetVoicemailPlaybackURL(ctx, connect.NewRequest(&atsapbxv1.GetVoicemailPlaybackURLRequest{
					TenantId: tenant, MessageId: messageID, Reason: proto.String("Support escalation #42"),
				}))
				return err
			}},
			"MarkVoicemail": {atsapbxv1connect.PbxServiceMarkVoicemailProcedure, func() error {
				_, err := client.MarkVoicemail(ctx, connect.NewRequest(&atsapbxv1.MarkVoicemailRequest{
					TenantId: tenant, MessageIds: []string{messageID}, Folder: atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_SAVED,
				}))
				return err
			}},
			"DeleteVoicemail": {atsapbxv1connect.PbxServiceDeleteVoicemailProcedure, func() error {
				_, err := client.DeleteVoicemail(ctx, connect.NewRequest(&atsapbxv1.DeleteVoicemailRequest{
					TenantId: tenant, MessageIds: []string{messageID},
				}))
				return err
			}},
			"DeleteMailboxGreeting": {atsapbxv1connect.PbxServiceDeleteMailboxGreetingProcedure, func() error {
				_, err := client.DeleteMailboxGreeting(ctx, connect.NewRequest(&atsapbxv1.DeleteMailboxGreetingRequest{
					TenantId: tenant, MailboxId: mailboxID, Kind: atsapbxv1.VoicemailGreetingKind_VOICEMAIL_GREETING_KIND_TEMPORARY,
				}))
				return err
			}},
		}
	}

	wiredCalls := makeCalls(newClient(t, e.h.WithVoicemailMessages(fake)))
	for name, c := range wiredCalls {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, "/atsapbx.v1.PbxService/"+name, c.procedure, "the public procedure path")
			err := c.call()
			require.NoError(t, err, "%s must be mounted and implemented when wired", name)
			assert.NotEqual(t, connect.CodeUnimplemented, connect.CodeOf(err))
		})
	}
	assert.Len(t, wiredCalls, 6, "the 4.0c contract has six slice-4 voicemail RPCs")

	t.Run("Unconfigured_IsUnimplemented", func(t *testing.T) {
		unwiredCalls := makeCalls(newClient(t, e.h))
		for name, c := range unwiredCalls {
			err := c.call()
			require.Error(t, err)
			assert.Equal(t, connect.CodeUnimplemented, connect.CodeOf(err),
				"%s without WithVoicemailMessages must answer UNIMPLEMENTED", name)
		}
	})
}

// TestVoicemailSlice4Responses_CarryNoStorageOrEngineFields pins design D5,
// D9 and D10 for slice 4: no slice-4 response field carries a storage key,
// store ref, bucket, file path, PIN, hash or engine identifier; only
// GetVoicemailPlaybackURLResponse carries url alongside expires_at, and
// GetVoicemailPlaybackURLRequest.reason is optional.
func TestVoicemailSlice4Responses_CarryNoStorageOrEngineFields(t *testing.T) {
	banned := []string{
		"pin", "hash", "secret", "password", "media", "file", "sound", "recording",
		"storage", "store", "key", "object", "path", "bucket",
		"endpoint", "channel", "bridge", "asterisk", "sip", "pjsip", "aor", "vm",
	}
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
				assert.NotContains(t, tokens, b, "%s.%s names something a response must never carry", md.FullName(), name)
			}
			if slices.Contains(tokens, "url") {
				assert.Equal(t, protoreflect.FullName("atsapbx.v1.GetVoicemailPlaybackURLResponse"), md.FullName(),
					"only GetVoicemailPlaybackURLResponse may carry a url field")
			}
			if f.Message() != nil {
				walk(f.Message())
			}
		}
	}
	for _, resp := range []proto.Message{
		&atsapbxv1.ListVoicemailsResponse{},
		&atsapbxv1.GetVoicemailResponse{},
		&atsapbxv1.GetVoicemailPlaybackURLResponse{},
		&atsapbxv1.MarkVoicemailResponse{},
		&atsapbxv1.DeleteVoicemailResponse{},
		&atsapbxv1.DeleteMailboxGreetingResponse{},
	} {
		walk(resp.ProtoReflect().Descriptor())
	}
	assert.True(t, seen["atsapbx.v1.VoicemailMessage"])

	msgFields := (&atsapbxv1.VoicemailMessage{}).ProtoReflect().Descriptor().Fields()
	for _, name := range []protoreflect.Name{
		"message_id", "mailbox_id", "folder", "caller_number", "caller_name",
		"duration_ms", "received_at", "expires_at", "link_expired",
	} {
		assert.NotNil(t, msgFields.ByName(name), "VoicemailMessage carries %s", name)
	}

	playbackReq := (&atsapbxv1.GetVoicemailPlaybackURLRequest{}).ProtoReflect().Descriptor().Fields()
	assert.True(t, playbackReq.ByName("reason").HasPresence(), "GetVoicemailPlaybackURLRequest.reason is optional")
	playbackResp := (&atsapbxv1.GetVoicemailPlaybackURLResponse{}).ProtoReflect().Descriptor().Fields()
	assert.NotNil(t, playbackResp.ByName("url"))
	assert.NotNil(t, playbackResp.ByName("expires_at"))
}
