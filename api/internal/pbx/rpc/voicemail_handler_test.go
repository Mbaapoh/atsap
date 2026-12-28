package rpc_test

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

type fakeMailboxService struct {
	view     ports.MailboxView
	views    []ports.MailboxView
	settings domain.VoicemailSettings
	err      error

	gotList   ports.ListMailboxesQuery
	gotUpdate ports.UpdateMailboxCommand
	gotPin    ports.SetPhonePinCommand
	gotSet    domain.VoicemailSettings
}

func (f *fakeMailboxService) ListMailboxes(_ context.Context, q ports.ListMailboxesQuery) ([]ports.MailboxView, error) {
	f.gotList = q
	return f.views, f.err
}

func (f *fakeMailboxService) GetMailbox(_ context.Context, _ shareddomain.TenantID, _ uuid.UUID) (ports.MailboxView, error) {
	return f.view, f.err
}

func (f *fakeMailboxService) UpdateMailbox(_ context.Context, cmd ports.UpdateMailboxCommand) (ports.MailboxView, error) {
	f.gotUpdate = cmd
	return f.view, f.err
}

func (f *fakeMailboxService) SetPhonePin(_ context.Context, cmd ports.SetPhonePinCommand) (ports.MailboxView, error) {
	f.gotPin = cmd
	return f.view, f.err
}

func (f *fakeMailboxService) GetVoicemailSettings(_ context.Context, _ shareddomain.TenantID) (domain.VoicemailSettings, error) {
	return f.settings, f.err
}

func (f *fakeMailboxService) UpdateVoicemailSettings(_ context.Context, _ shareddomain.TenantID, s domain.VoicemailSettings) (domain.VoicemailSettings, error) {
	f.gotSet = s
	return f.settings, f.err
}

func sampleMailboxView() ports.MailboxView {
	owner := shareddomain.NewPrincipalID()
	return ports.MailboxView{
		Mailbox: domain.Mailbox{
			ID:          uuid.New(),
			ExtensionID: shareddomain.NewExtensionID(),
			Number:      "1001",
			Name:        "Ana Ndip",
			Config: domain.MailboxConfig{
				Enabled:           true,
				NotifyEmail:       "ana@example.com",
				MaxMessages:       100,
				MaxMessageSeconds: 180,
			},
		},
		Greetings:        domain.MailboxGreetings{Unavailable: true, Temporary: true},
		PinSet:           true,
		PinLocked:        false,
		OwnerID:          owner,
		OwnerDisplayName: "Ana Ndip",
		NewCount:         2,
		SavedCount:       1,
	}
}

func TestVoicemailRPC_ListGetUpdatePinAndSettings(t *testing.T) {
	e := newEnv(t)
	v := sampleMailboxView()
	fake := &fakeMailboxService{
		view:     v,
		views:    []ports.MailboxView{v},
		settings: domain.DefaultVoicemailSettings(),
	}
	h := e.h.WithMailboxes(fake)
	tenant := e.tenant.String()

	// List clamps limit <= 0 -> 50 and > 200 -> 200; rejects negative offset.
	resp, err := h.ListMailboxes(e.ctx, connect.NewRequest(&atsapbxv1.ListMailboxesRequest{
		TenantId: tenant, Limit: 0, Offset: 3, OwnedOnly: true,
	}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.GetMailboxes(), 1)
	assert.Equal(t, 50, fake.gotList.Page.Limit)
	assert.Equal(t, 3, fake.gotList.Page.Offset)
	assert.True(t, fake.gotList.OwnedOnly)
	assert.Equal(t, "1001", resp.Msg.GetMailboxes()[0].GetExtensionNumber())
	assert.True(t, resp.Msg.GetMailboxes()[0].GetGreetings().GetTemporary())
	assert.True(t, resp.Msg.GetMailboxes()[0].GetPinSet())

	_, err = h.ListMailboxes(e.ctx, connect.NewRequest(&atsapbxv1.ListMailboxesRequest{TenantId: tenant, Limit: 500}))
	require.NoError(t, err)
	assert.Equal(t, 200, fake.gotList.Page.Limit)

	_, err = h.ListMailboxes(e.ctx, connect.NewRequest(&atsapbxv1.ListMailboxesRequest{TenantId: tenant, Offset: -1}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	// GetMailbox.
	getResp, err := h.GetMailbox(e.ctx, connect.NewRequest(&atsapbxv1.GetMailboxRequest{
		TenantId: tenant, MailboxId: v.Mailbox.ID.String(),
	}))
	require.NoError(t, err)
	assert.Equal(t, v.Mailbox.ID.String(), getResp.Msg.GetMailbox().GetMailboxId())

	_, err = h.GetMailbox(e.ctx, connect.NewRequest(&atsapbxv1.GetMailboxRequest{TenantId: tenant, MailboxId: "not-a-uuid"}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	// UpdateMailbox preserves optional field presence.
	updResp, err := h.UpdateMailbox(e.ctx, connect.NewRequest(&atsapbxv1.UpdateMailboxRequest{
		TenantId: tenant, MailboxId: v.Mailbox.ID.String(),
		Enabled: proto.Bool(false), NotifyEmail: proto.String(""),
		MaxMessages: proto.Int32(50), MaxMessageSeconds: proto.Int32(120),
	}))
	require.NoError(t, err)
	assert.Equal(t, v.Mailbox.ID.String(), updResp.Msg.GetMailbox().GetMailboxId())
	require.NotNil(t, fake.gotUpdate.Update.Enabled)
	assert.False(t, *fake.gotUpdate.Update.Enabled)
	require.NotNil(t, fake.gotUpdate.Update.NotifyEmail)
	assert.Equal(t, "", *fake.gotUpdate.Update.NotifyEmail)
	require.NotNil(t, fake.gotUpdate.Update.MaxMessages)
	assert.Equal(t, 50, *fake.gotUpdate.Update.MaxMessages)
	require.NotNil(t, fake.gotUpdate.Update.MaxMessageSeconds)
	assert.Equal(t, 120, *fake.gotUpdate.Update.MaxMessageSeconds)

	// SetPhonePin.
	pinResp, err := h.SetPhonePin(e.ctx, connect.NewRequest(&atsapbxv1.SetPhonePinRequest{
		TenantId: tenant, ExtensionId: v.Mailbox.ExtensionID.String(), Pin: "480917",
	}))
	require.NoError(t, err)
	assert.True(t, pinResp.Msg.GetMailbox().GetPinSet())
	assert.Equal(t, "480917", fake.gotPin.Pin)

	_, err = h.SetPhonePin(e.ctx, connect.NewRequest(&atsapbxv1.SetPhonePinRequest{
		TenantId: tenant, ExtensionId: "bad", Pin: "480917",
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	// GetVoicemailSettings & UpdateVoicemailSettings.
	gsResp, err := h.GetVoicemailSettings(e.ctx, connect.NewRequest(&atsapbxv1.GetVoicemailSettingsRequest{TenantId: tenant}))
	require.NoError(t, err)
	assert.Equal(t, int32(180), gsResp.Msg.GetSettings().GetRetentionDays())

	_, err = h.UpdateVoicemailSettings(e.ctx, connect.NewRequest(&atsapbxv1.UpdateVoicemailSettingsRequest{TenantId: tenant}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	_, err = h.UpdateVoicemailSettings(e.ctx, connect.NewRequest(&atsapbxv1.UpdateVoicemailSettingsRequest{
		TenantId: tenant,
		Settings: &atsapbxv1.VoicemailSettings{RetentionDays: 30, EmailLinkDays: 3, RequirePinOwnDevice: false},
	}))
	require.NoError(t, err)
	assert.Equal(t, domain.VoicemailSettings{RetentionDays: 30, EmailLinkDays: 3, RequirePinOwnDevice: false}, fake.gotSet)
}

func TestVoicemailRPC_ErrorMapping(t *testing.T) {
	e := newEnv(t)
	v := sampleMailboxView()
	cases := []struct {
		name string
		err  error
		code connect.Code
		msg  string
	}{
		{"mailbox not found", ports.ErrMailboxNotFound, connect.CodeNotFound, "Mailbox not found"},
		{"extension not found", ports.ErrNoSuchExtension, connect.CodeNotFound, "No such extension"},
		{"permission denied", identityports.ErrPermissionDenied, connect.CodePermissionDenied, "permission denied"},
		{"invalid input", errors.Join(ports.ErrInvalidInput, domain.ErrPinEasy), connect.CodeInvalidArgument, domain.ErrPinEasy.Error()},
		{"internal", errors.New("db boom"), connect.CodeInternal, "Voicemail can't be changed right now; calls are not affected"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := e.h.WithMailboxes(&fakeMailboxService{err: tc.err})
			_, err := h.GetMailbox(e.ctx, connect.NewRequest(&atsapbxv1.GetMailboxRequest{
				TenantId: e.tenant.String(), MailboxId: v.Mailbox.ID.String(),
			}))
			require.Error(t, err)
			assert.Equal(t, tc.code, connect.CodeOf(err))
			assert.Contains(t, err.Error(), tc.msg)
		})
	}
}
