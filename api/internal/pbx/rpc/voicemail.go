package rpc

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// The mailbox, phone PIN and voicemail settings RPCs (pbx-voicemail design
// D2, D9, D10; task 1.4) implement the frozen 1.0c contract over
// ports.MailboxService. Refusals carry the console's fixed texts; nothing
// in a response or error names a PIN, hash, stored object, media file,
// engine identifier, or another tenant's data (INV-10).

const (
	msgMailboxNotFound     = "Mailbox not found"
	msgNoSuchExtension     = "No such extension"
	msgVoicemailUnavail    = "Voicemail can't be changed right now; calls are not affected"
	msgInvalidMailboxID    = "invalid mailbox_id"
	msgInvalidOffset       = "offset must not be negative"
	msgMissingVoicemailSet = "settings are required"
)

// WithMailboxes returns a copy of the handler serving the slice-1 voicemail
// RPCs over m. Without it they answer UNIMPLEMENTED.
func (h *PbxHandler) WithMailboxes(m ports.MailboxService) *PbxHandler {
	clone := *h
	clone.mailboxes = m
	return &clone
}

func (h *PbxHandler) voicemailTenant(ctx context.Context, requested string) (shareddomain.TenantID, error) {
	if h.mailboxes == nil {
		return shareddomain.TenantID{}, connect.NewError(connect.CodeUnimplemented, errors.New("voicemail is not configured"))
	}
	return h.tenantOf(ctx, requested)
}

func parseMailboxID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.UUID{}, connect.NewError(connect.CodeInvalidArgument, errors.New(msgInvalidMailboxID))
	}
	return id, nil
}

func toProtoMailbox(v ports.MailboxView) *atsapbxv1.Mailbox {
	var ownerID string
	if !v.OwnerID.IsZero() {
		ownerID = v.OwnerID.String()
	}
	return &atsapbxv1.Mailbox{
		MailboxId:         v.Mailbox.ID.String(),
		ExtensionId:       v.Mailbox.ExtensionID.String(),
		ExtensionNumber:   v.Mailbox.Number,
		Name:              v.Mailbox.Name,
		Enabled:           v.Mailbox.Config.Enabled,
		NotifyEmail:       v.Mailbox.Config.NotifyEmail,
		MaxMessages:       int32(v.Mailbox.Config.MaxMessages),       //nolint:gosec // bounded 10-1000
		MaxMessageSeconds: int32(v.Mailbox.Config.MaxMessageSeconds), //nolint:gosec // bounded 10-600
		NewCount:          int32(v.NewCount),                         //nolint:gosec // bounded by mailbox limit
		SavedCount:        int32(v.SavedCount),                       //nolint:gosec // bounded by mailbox limit
		Greetings: &atsapbxv1.MailboxGreetings{
			Unavailable: v.Greetings.Unavailable,
			Busy:        v.Greetings.Busy,
			Name:        v.Greetings.Name,
			Temporary:   v.Greetings.Temporary,
		},
		PinSet:           v.PinSet,
		PinLocked:        v.PinLocked,
		OwnerPrincipalId: ownerID,
		OwnerDisplayName: v.OwnerDisplayName,
	}
}

func toProtoVoicemailSettings(s domain.VoicemailSettings) *atsapbxv1.VoicemailSettings {
	return &atsapbxv1.VoicemailSettings{
		RetentionDays:       int32(s.RetentionDays), //nolint:gosec // bounded 7-3650
		EmailLinkDays:       int32(s.EmailLinkDays), //nolint:gosec // bounded 1-30
		RequirePinOwnDevice: s.RequirePinOwnDevice,
	}
}

func mapVoicemailErr(err error) error {
	switch {
	case errors.Is(err, ports.ErrMailboxNotFound):
		return connect.NewError(connect.CodeNotFound, errors.New(msgMailboxNotFound)) //nolint:staticcheck // user-facing refusal text
	case errors.Is(err, ports.ErrNoSuchExtension):
		return connect.NewError(connect.CodeNotFound, errors.New(msgNoSuchExtension)) //nolint:staticcheck // user-facing refusal text
	case errors.Is(err, identityports.ErrPermissionDenied):
		return connect.NewError(connect.CodePermissionDenied, errors.New("permission denied"))
	case errors.Is(err, ports.ErrInvalidInput):
		return connect.NewError(connect.CodeInvalidArgument, errors.New(err.Error()))
	default:
		slog.Error("voicemail rpc failed", "error", err)
		return connect.NewError(connect.CodeInternal, errors.New(msgVoicemailUnavail)) //nolint:staticcheck // user-facing refusal text
	}
}

func (h *PbxHandler) ListMailboxes(ctx context.Context, req *connect.Request[atsapbxv1.ListMailboxesRequest]) (*connect.Response[atsapbxv1.ListMailboxesResponse], error) {
	tenantID, err := h.voicemailTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	offset := int(req.Msg.GetOffset())
	if offset < 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New(msgInvalidOffset))
	}
	limit := int(req.Msg.GetLimit())
	if limit <= 0 {
		limit = defaultPageLimit
	} else if limit > maxPageLimit {
		limit = maxPageLimit
	}
	views, err := h.mailboxes.ListMailboxes(ctx, ports.ListMailboxesQuery{
		TenantID:  tenantID,
		Page:      ports.Page{Limit: limit, Offset: offset},
		OwnedOnly: req.Msg.GetOwnedOnly(),
	})
	if err != nil {
		return nil, mapVoicemailErr(err)
	}
	out := make([]*atsapbxv1.Mailbox, len(views))
	for i, v := range views {
		out[i] = toProtoMailbox(v)
	}
	return connect.NewResponse(&atsapbxv1.ListMailboxesResponse{Mailboxes: out}), nil
}

func (h *PbxHandler) GetMailbox(ctx context.Context, req *connect.Request[atsapbxv1.GetMailboxRequest]) (*connect.Response[atsapbxv1.GetMailboxResponse], error) {
	tenantID, err := h.voicemailTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	id, err := parseMailboxID(req.Msg.GetMailboxId())
	if err != nil {
		return nil, err
	}
	view, err := h.mailboxes.GetMailbox(ctx, tenantID, id)
	if err != nil {
		return nil, mapVoicemailErr(err)
	}
	return connect.NewResponse(&atsapbxv1.GetMailboxResponse{Mailbox: toProtoMailbox(view)}), nil
}

func (h *PbxHandler) UpdateMailbox(ctx context.Context, req *connect.Request[atsapbxv1.UpdateMailboxRequest]) (*connect.Response[atsapbxv1.UpdateMailboxResponse], error) {
	tenantID, err := h.voicemailTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	id, err := parseMailboxID(req.Msg.GetMailboxId())
	if err != nil {
		return nil, err
	}
	var upd domain.MailboxUpdate
	if req.Msg.Enabled != nil {
		v := req.Msg.GetEnabled()
		upd.Enabled = &v
	}
	if req.Msg.NotifyEmail != nil {
		v := req.Msg.GetNotifyEmail()
		upd.NotifyEmail = &v
	}
	if req.Msg.MaxMessages != nil {
		v := int(req.Msg.GetMaxMessages())
		upd.MaxMessages = &v
	}
	if req.Msg.MaxMessageSeconds != nil {
		v := int(req.Msg.GetMaxMessageSeconds())
		upd.MaxMessageSeconds = &v
	}
	view, err := h.mailboxes.UpdateMailbox(ctx, ports.UpdateMailboxCommand{
		TenantID:  tenantID,
		MailboxID: id,
		Update:    upd,
	})
	if err != nil {
		return nil, mapVoicemailErr(err)
	}
	return connect.NewResponse(&atsapbxv1.UpdateMailboxResponse{Mailbox: toProtoMailbox(view)}), nil
}

func (h *PbxHandler) SetPhonePin(ctx context.Context, req *connect.Request[atsapbxv1.SetPhonePinRequest]) (*connect.Response[atsapbxv1.SetPhonePinResponse], error) {
	tenantID, err := h.voicemailTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	extID, err := parseExtensionID(req.Msg.GetExtensionId())
	if err != nil {
		return nil, err
	}
	view, err := h.mailboxes.SetPhonePin(ctx, ports.SetPhonePinCommand{
		TenantID:    tenantID,
		ExtensionID: extID,
		Pin:         req.Msg.GetPin(),
	})
	if err != nil {
		return nil, mapVoicemailErr(err)
	}
	return connect.NewResponse(&atsapbxv1.SetPhonePinResponse{Mailbox: toProtoMailbox(view)}), nil
}

func (h *PbxHandler) GetVoicemailSettings(ctx context.Context, req *connect.Request[atsapbxv1.GetVoicemailSettingsRequest]) (*connect.Response[atsapbxv1.GetVoicemailSettingsResponse], error) {
	tenantID, err := h.voicemailTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	settings, err := h.mailboxes.GetVoicemailSettings(ctx, tenantID)
	if err != nil {
		return nil, mapVoicemailErr(err)
	}
	return connect.NewResponse(&atsapbxv1.GetVoicemailSettingsResponse{Settings: toProtoVoicemailSettings(settings)}), nil
}

func (h *PbxHandler) UpdateVoicemailSettings(ctx context.Context, req *connect.Request[atsapbxv1.UpdateVoicemailSettingsRequest]) (*connect.Response[atsapbxv1.UpdateVoicemailSettingsResponse], error) {
	tenantID, err := h.voicemailTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	in := req.Msg.GetSettings()
	if in == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New(msgMissingVoicemailSet))
	}
	settings, err := h.mailboxes.UpdateVoicemailSettings(ctx, tenantID, domain.VoicemailSettings{
		RetentionDays:       int(in.GetRetentionDays()),
		EmailLinkDays:       int(in.GetEmailLinkDays()),
		RequirePinOwnDevice: in.GetRequirePinOwnDevice(),
	})
	if err != nil {
		return nil, mapVoicemailErr(err)
	}
	return connect.NewResponse(&atsapbxv1.UpdateVoicemailSettingsResponse{Settings: toProtoVoicemailSettings(settings)}), nil
}
