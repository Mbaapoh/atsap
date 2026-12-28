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
