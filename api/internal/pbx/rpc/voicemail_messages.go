package rpc

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
)

// The slice-4 voicemail message and greeting RPCs (pbx-voicemail design
// D5, D9, D10; task 4.4) implement the frozen 4.0c contract over
// ports.VoicemailMessageService. Refusals carry the LLD fixed texts;
// nothing in a response or error carries a storage key, store ref, bucket,
// file path, PIN, hash, or engine identifier (INV-10).

const (
	msgVoicemailNotFound     = "Voicemail message not found"
	msgGreetingNotFound      = "Greeting not found"
	msgVoicemailPlaybackUnav = "Voicemail playback is temporarily unavailable"
	msgListenReasonRequired  = "Give a reason to listen to someone else's voicemail"
	msgInvalidMessageID      = "invalid message_id"
	msgMessageIDsRequired    = "message_ids is required"
	msgTooManyMessageIDs     = "at most 200 message_ids per request"
	msgFolderRequired        = "folder is required"
	msgGreetingKindRequired  = "greeting kind is required"
)

// WithVoicemailMessages returns a copy of the handler serving the slice-4
// voicemail message and greeting RPCs over m. Without it they answer
// UNIMPLEMENTED.
func (h *PbxHandler) WithVoicemailMessages(m ports.VoicemailMessageService) *PbxHandler {
	clone := *h
	clone.voicemailMessages = m
	return &clone
}

func (h *PbxHandler) voicemailMessagesTenant(ctx context.Context, requested string) (shareddomain.TenantID, error) {
	if h.voicemailMessages == nil {
		return shareddomain.TenantID{}, connect.NewError(connect.CodeUnimplemented, errors.New("voicemail messages are not configured"))
	}
	return h.tenantOf(ctx, requested)
}

func parseMessageID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.UUID{}, connect.NewError(connect.CodeInvalidArgument, errors.New(msgInvalidMessageID))
	}
	return id, nil
}

func parseMessageIDs(raw []string) ([]uuid.UUID, error) {
	if len(raw) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New(msgMessageIDsRequired))
	}
	if len(raw) > maxPageLimit {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New(msgTooManyMessageIDs))
	}
	out := make([]uuid.UUID, len(raw))
	for i, s := range raw {
		id, err := parseMessageID(s)
		if err != nil {
			return nil, err
		}
		out[i] = id
	}
	return out, nil
}

func folderFromProto(f atsapbxv1.VoicemailFolder) (domain.MessageFolder, bool) {
	switch f {
	case atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_NEW:
		return domain.FolderNew, true
	case atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_SAVED:
		return domain.FolderSaved, true
	default:
		return "", false
	}
}

func folderToProto(f domain.MessageFolder) atsapbxv1.VoicemailFolder {
	if f == domain.FolderSaved {
		return atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_SAVED
	}
	return atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_NEW
}

func greetingKindFromProto(k atsapbxv1.VoicemailGreetingKind) (string, bool) {
	switch k {
	case atsapbxv1.VoicemailGreetingKind_VOICEMAIL_GREETING_KIND_UNAVAILABLE:
		return "unavailable", true
	case atsapbxv1.VoicemailGreetingKind_VOICEMAIL_GREETING_KIND_BUSY:
		return "busy", true
	case atsapbxv1.VoicemailGreetingKind_VOICEMAIL_GREETING_KIND_NAME:
		return "name", true
	case atsapbxv1.VoicemailGreetingKind_VOICEMAIL_GREETING_KIND_TEMPORARY:
		return "temporary", true
	default:
		return "", false
	}
}

func toProtoVoicemailMessage(v ports.VoicemailMessageView) *atsapbxv1.VoicemailMessage {
	return &atsapbxv1.VoicemailMessage{
		MessageId:    v.ID.String(),
		MailboxId:    v.MailboxID.String(),
		Folder:       folderToProto(v.Folder),
		CallerNumber: v.CallerNumber,
		CallerName:   v.CallerName,
		DurationMs:   int32(v.DurationMS), //nolint:gosec // bounded by max_message_seconds (<= 600 s)
		ReceivedAt:   timestamppb.New(v.ReceivedAt),
		ExpiresAt:    timestamppb.New(v.ExpiresAt),
		LinkExpired:  v.LinkExpired,
	}
}

func (h *PbxHandler) mapVoicemailMessageErr(err error, notFoundText string) error {
	switch {
	case errors.Is(err, ports.ErrVoicemailNotFound):
		return connect.NewError(connect.CodeNotFound, errors.New(msgVoicemailNotFound)) //nolint:staticcheck // user-facing refusal text
	case errors.Is(err, ports.ErrMailboxNotFound):
		return connect.NewError(connect.CodeNotFound, errors.New(msgMailboxNotFound)) //nolint:staticcheck // user-facing refusal text
	case errors.Is(err, ports.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, errors.New(notFoundText))
	case errors.Is(err, domain.ErrListenReasonRequired):
		return connect.NewError(connect.CodeInvalidArgument, errors.New(msgListenReasonRequired)) //nolint:staticcheck // user-facing refusal text
	case errors.Is(err, identityports.ErrPermissionDenied):
		return connect.NewError(connect.CodePermissionDenied, errors.New("permission denied"))
	case errors.Is(err, ports.ErrInvalidInput):
		return connect.NewError(connect.CodeInvalidArgument, errors.New(err.Error()))
	case errors.Is(err, recordingstore.ErrUnavailable):
		return connect.NewError(connect.CodeUnavailable, errors.New(msgVoicemailPlaybackUnav)) //nolint:staticcheck // user-facing refusal text
	default:
		h.log().Error("voicemail message rpc failed", "error", err)
		return connect.NewError(connect.CodeInternal, errors.New(msgVoicemailUnavail)) //nolint:staticcheck // user-facing refusal text
	}
}

func (h *PbxHandler) ListVoicemails(ctx context.Context, req *connect.Request[atsapbxv1.ListVoicemailsRequest]) (*connect.Response[atsapbxv1.ListVoicemailsResponse], error) {
	tenantID, err := h.voicemailMessagesTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	mailboxID, err := parseMailboxID(req.Msg.GetMailboxId())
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
	var folder domain.MessageFolder
	if req.Msg.GetFolder() != atsapbxv1.VoicemailFolder_VOICEMAIL_FOLDER_UNSPECIFIED {
		f, ok := folderFromProto(req.Msg.GetFolder())
		if !ok {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New(msgFolderRequired))
		}
		folder = f
	}
	views, err := h.voicemailMessages.ListVoicemails(ctx, ports.ListVoicemailsQuery{
		TenantID:  tenantID,
		MailboxID: mailboxID,
		Folder:    folder,
		Page:      ports.Page{Limit: limit, Offset: offset},
	})
	if err != nil {
		return nil, h.mapVoicemailMessageErr(err, msgMailboxNotFound)
	}
	out := make([]*atsapbxv1.VoicemailMessage, len(views))
	for i, v := range views {
		out[i] = toProtoVoicemailMessage(v)
	}
	return connect.NewResponse(&atsapbxv1.ListVoicemailsResponse{Messages: out}), nil
}

func (h *PbxHandler) GetVoicemail(ctx context.Context, req *connect.Request[atsapbxv1.GetVoicemailRequest]) (*connect.Response[atsapbxv1.GetVoicemailResponse], error) {
	tenantID, err := h.voicemailMessagesTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	id, err := parseMessageID(req.Msg.GetMessageId())
	if err != nil {
		return nil, err
	}
	view, err := h.voicemailMessages.GetVoicemail(ctx, tenantID, id)
	if err != nil {
		return nil, h.mapVoicemailMessageErr(err, msgVoicemailNotFound)
	}
	return connect.NewResponse(&atsapbxv1.GetVoicemailResponse{Message: toProtoVoicemailMessage(view)}), nil
}

func (h *PbxHandler) GetVoicemailPlaybackURL(ctx context.Context, req *connect.Request[atsapbxv1.GetVoicemailPlaybackURLRequest]) (*connect.Response[atsapbxv1.GetVoicemailPlaybackURLResponse], error) {
	tenantID, err := h.voicemailMessagesTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	id, err := parseMessageID(req.Msg.GetMessageId())
	if err != nil {
		return nil, err
	}
	playback, err := h.voicemailMessages.GetVoicemailPlaybackURL(ctx, tenantID, id, req.Msg.GetReason())
	if err != nil {
		return nil, h.mapVoicemailMessageErr(err, msgVoicemailNotFound)
	}
	return connect.NewResponse(&atsapbxv1.GetVoicemailPlaybackURLResponse{
		Url:       playback.URL,
		ExpiresAt: timestamppb.New(playback.ExpiresAt),
	}), nil
}

// MarkVoicemail moves up to maxPageLimit (200) messages to folder. Each
// message_id runs in its own service transaction (non-atomic across ids: a
// failure part-way leaves earlier ids applied and returns the error).
func (h *PbxHandler) MarkVoicemail(ctx context.Context, req *connect.Request[atsapbxv1.MarkVoicemailRequest]) (*connect.Response[atsapbxv1.MarkVoicemailResponse], error) {
	tenantID, err := h.voicemailMessagesTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	ids, err := parseMessageIDs(req.Msg.GetMessageIds())
	if err != nil {
		return nil, err
	}
	folder, ok := folderFromProto(req.Msg.GetFolder())
	if !ok {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New(msgFolderRequired))
	}
	for _, id := range ids {
		if _, err := h.voicemailMessages.MarkVoicemail(ctx, tenantID, id, folder); err != nil {
			return nil, h.mapVoicemailMessageErr(err, msgVoicemailNotFound)
		}
	}
	return connect.NewResponse(&atsapbxv1.MarkVoicemailResponse{}), nil
}

// DeleteVoicemail deletes up to maxPageLimit (200) messages. Each message_id
// runs in its own service transaction (non-atomic across ids: a failure
// part-way leaves earlier ids deleted and returns the error).
func (h *PbxHandler) DeleteVoicemail(ctx context.Context, req *connect.Request[atsapbxv1.DeleteVoicemailRequest]) (*connect.Response[atsapbxv1.DeleteVoicemailResponse], error) {
	tenantID, err := h.voicemailMessagesTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	ids, err := parseMessageIDs(req.Msg.GetMessageIds())
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if err := h.voicemailMessages.DeleteVoicemail(ctx, tenantID, id); err != nil {
			return nil, h.mapVoicemailMessageErr(err, msgVoicemailNotFound)
		}
	}
	return connect.NewResponse(&atsapbxv1.DeleteVoicemailResponse{}), nil
}

func (h *PbxHandler) DeleteMailboxGreeting(ctx context.Context, req *connect.Request[atsapbxv1.DeleteMailboxGreetingRequest]) (*connect.Response[atsapbxv1.DeleteMailboxGreetingResponse], error) {
	tenantID, err := h.voicemailMessagesTenant(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	mailboxID, err := parseMailboxID(req.Msg.GetMailboxId())
	if err != nil {
		return nil, err
	}
	kind, ok := greetingKindFromProto(req.Msg.GetKind())
	if !ok {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New(msgGreetingKindRequired))
	}
	if err := h.voicemailMessages.DeleteMailboxGreeting(ctx, tenantID, mailboxID, kind); err != nil {
		return nil, h.mapVoicemailMessageErr(err, msgGreetingNotFound)
	}
	return connect.NewResponse(&atsapbxv1.DeleteMailboxGreetingResponse{}), nil
}
