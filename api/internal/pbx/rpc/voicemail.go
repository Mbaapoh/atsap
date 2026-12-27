package rpc

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
)

// The mailbox, phone PIN and voicemail settings RPCs (pbx-voicemail task
// 1.0c) are the frozen contract the console builds its Voicemail screens
// against while the backend is written. Each answers UNIMPLEMENTED until
// task 1.4 implements it over the mailbox service; the wire test in
// voicemail_contract_test.go flips with them.
var errVoicemailNotYet = errors.New("not implemented yet")

func voicemailNotYet() error {
	return connect.NewError(connect.CodeUnimplemented, errVoicemailNotYet)
}

func (h *PbxHandler) ListMailboxes(context.Context, *connect.Request[atsapbxv1.ListMailboxesRequest]) (*connect.Response[atsapbxv1.ListMailboxesResponse], error) {
	return nil, voicemailNotYet()
}

func (h *PbxHandler) GetMailbox(context.Context, *connect.Request[atsapbxv1.GetMailboxRequest]) (*connect.Response[atsapbxv1.GetMailboxResponse], error) {
	return nil, voicemailNotYet()
}

func (h *PbxHandler) UpdateMailbox(context.Context, *connect.Request[atsapbxv1.UpdateMailboxRequest]) (*connect.Response[atsapbxv1.UpdateMailboxResponse], error) {
	return nil, voicemailNotYet()
}

func (h *PbxHandler) SetPhonePin(context.Context, *connect.Request[atsapbxv1.SetPhonePinRequest]) (*connect.Response[atsapbxv1.SetPhonePinResponse], error) {
	return nil, voicemailNotYet()
}

func (h *PbxHandler) GetVoicemailSettings(context.Context, *connect.Request[atsapbxv1.GetVoicemailSettingsRequest]) (*connect.Response[atsapbxv1.GetVoicemailSettingsResponse], error) {
	return nil, voicemailNotYet()
}

func (h *PbxHandler) UpdateVoicemailSettings(context.Context, *connect.Request[atsapbxv1.UpdateVoicemailSettingsRequest]) (*connect.Response[atsapbxv1.UpdateVoicemailSettingsResponse], error) {
	return nil, voicemailNotYet()
}
