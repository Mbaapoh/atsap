package rpc

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/shared/wire"
)

// Schedules (pbx-ivr-flow-graph design D4). Errors map through
// mapConfigErr, so an invalid input names the offending field (a zone
// that is not an IANA name, an overlapping range) and a schedule of
// another tenant answers exactly as one that does not exist (INV-10).

func (h *PbxHandler) CreateSchedule(ctx context.Context, req *connect.Request[atsapbxv1.CreateScheduleRequest]) (*connect.Response[atsapbxv1.CreateScheduleResponse], error) {
	tenantID, err := h.tenantOf(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	view, err := h.svc.CreateSchedule(ctx, ports.ScheduleCommand{
		TenantID: tenantID, Name: req.Msg.GetName(), Zone: req.Msg.GetTimeZone(),
		Ranges: scheduleRangesFromProto(req.Msg.GetRanges()),
	})
	if err != nil {
		return nil, mapConfigErr(err)
	}
	return connect.NewResponse(&atsapbxv1.CreateScheduleResponse{Schedule: toProtoSchedule(view)}), nil
}

func (h *PbxHandler) GetSchedule(ctx context.Context, req *connect.Request[atsapbxv1.GetScheduleRequest]) (*connect.Response[atsapbxv1.GetScheduleResponse], error) {
	tenantID, id, err := h.scheduleOf(ctx, req.Msg.GetTenantId(), req.Msg.GetScheduleId())
	if err != nil {
		return nil, err
	}
	view, err := h.svc.GetSchedule(ctx, tenantID, id)
	if err != nil {
		return nil, mapConfigErr(err)
	}
	return connect.NewResponse(&atsapbxv1.GetScheduleResponse{Schedule: toProtoSchedule(view)}), nil
}

func (h *PbxHandler) ListSchedules(ctx context.Context, req *connect.Request[atsapbxv1.ListSchedulesRequest]) (*connect.Response[atsapbxv1.ListSchedulesResponse], error) {
	tenantID, err := h.tenantOf(ctx, req.Msg.GetTenantId())
	if err != nil {
		return nil, err
	}
	views, err := h.svc.ListSchedules(ctx, tenantID)
	if err != nil {
		return nil, mapConfigErr(err)
	}
	out := make([]*atsapbxv1.Schedule, 0, len(views))
	for _, v := range views {
		out = append(out, toProtoSchedule(v))
	}
	return connect.NewResponse(&atsapbxv1.ListSchedulesResponse{Schedules: out}), nil
}

func (h *PbxHandler) UpdateSchedule(ctx context.Context, req *connect.Request[atsapbxv1.UpdateScheduleRequest]) (*connect.Response[atsapbxv1.UpdateScheduleResponse], error) {
	tenantID, id, err := h.scheduleOf(ctx, req.Msg.GetTenantId(), req.Msg.GetScheduleId())
	if err != nil {
		return nil, err
	}
	view, err := h.svc.UpdateSchedule(ctx, tenantID, id, ports.ScheduleCommand{
		TenantID: tenantID, Name: req.Msg.GetName(), Zone: req.Msg.GetTimeZone(),
		Ranges: scheduleRangesFromProto(req.Msg.GetRanges()),
	})
	if err != nil {
		return nil, mapConfigErr(err)
	}
	return connect.NewResponse(&atsapbxv1.UpdateScheduleResponse{Schedule: toProtoSchedule(view)}), nil
}

func (h *PbxHandler) DeleteSchedule(ctx context.Context, req *connect.Request[atsapbxv1.DeleteScheduleRequest]) (*connect.Response[atsapbxv1.DeleteScheduleResponse], error) {
	tenantID, id, err := h.scheduleOf(ctx, req.Msg.GetTenantId(), req.Msg.GetScheduleId())
	if err != nil {
		return nil, err
	}
	if err := h.svc.DeleteSchedule(ctx, tenantID, id); err != nil {
		return nil, mapConfigErr(err)
	}
	return connect.NewResponse(&atsapbxv1.DeleteScheduleResponse{}), nil
}

func (h *PbxHandler) SetScheduleOverride(ctx context.Context, req *connect.Request[atsapbxv1.SetScheduleOverrideRequest]) (*connect.Response[atsapbxv1.SetScheduleOverrideResponse], error) {
	tenantID, id, err := h.scheduleOf(ctx, req.Msg.GetTenantId(), req.Msg.GetScheduleId())
	if err != nil {
		return nil, err
	}
	override, ok := overrideFromProto(req.Msg.GetOverride())
	if !ok {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("override is required"))
	}
	view, err := h.svc.SetScheduleOverride(ctx, tenantID, id, override)
	if err != nil {
		return nil, mapConfigErr(err)
	}
	return connect.NewResponse(&atsapbxv1.SetScheduleOverrideResponse{Schedule: toProtoSchedule(view)}), nil
}

func (h *PbxHandler) scheduleOf(ctx context.Context, requested, rawID string) (shareddomain.TenantID, uuid.UUID, error) {
	tenantID, err := h.tenantOf(ctx, requested)
	if err != nil {
		return shareddomain.TenantID{}, uuid.UUID{}, err
	}
	id, err := uuid.Parse(rawID)
	if err != nil {
		return shareddomain.TenantID{}, uuid.UUID{}, connect.NewError(connect.CodeInvalidArgument, errors.New("invalid schedule_id"))
	}
	return tenantID, id, nil
}

func scheduleRangesFromProto(in []*atsapbxv1.ScheduleRange) []domain.ScheduleRange {
	out := make([]domain.ScheduleRange, 0, len(in))
	for _, r := range in {
		// Out-of-range values are passed through for the domain to refuse
		// with its own reason, rather than clamped here.
		out = append(out, domain.ScheduleRange{
			Weekday: time.Weekday(r.GetWeekday()), StartMinute: int(r.GetStartMinute()), EndMinute: int(r.GetEndMinute()),
		})
	}
	return out
}

func toProtoSchedule(v ports.ScheduleView) *atsapbxv1.Schedule {
	ranges := make([]*atsapbxv1.ScheduleRange, 0, len(v.Ranges))
	for _, r := range v.Ranges {
		ranges = append(ranges, &atsapbxv1.ScheduleRange{
			Weekday: wire.Int32(int64(r.Weekday)), StartMinute: wire.Int32(int64(r.StartMinute)), EndMinute: wire.Int32(int64(r.EndMinute)),
		})
	}
	s := &atsapbxv1.Schedule{
		ScheduleId: v.ID.String(), Name: v.Name, TimeZone: v.Zone, Ranges: ranges,
		Override: overrideToProto(v.Override),
	}
	if v.OverrideUntil != nil {
		s.OverrideUntil = timestamppb.New(*v.OverrideUntil)
	}
	if !v.CreatedAt.IsZero() {
		s.CreatedAt = timestamppb.New(v.CreatedAt)
	}
	if !v.UpdatedAt.IsZero() {
		s.UpdatedAt = timestamppb.New(v.UpdatedAt)
	}
	return s
}

func overrideFromProto(o atsapbxv1.ScheduleOverride) (domain.ScheduleOverride, bool) {
	switch o {
	case atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_NONE:
		return domain.OverrideNone, true
	case atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_OPEN:
		return domain.OverrideOpen, true
	case atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_CLOSED:
		return domain.OverrideClosed, true
	case atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_OPEN_UNTIL_NEXT:
		return domain.OverrideOpenUntilNext, true
	case atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_CLOSED_UNTIL_NEXT:
		return domain.OverrideClosedUntilNext, true
	default:
		return "", false
	}
}

func overrideToProto(o domain.ScheduleOverride) atsapbxv1.ScheduleOverride {
	switch o {
	case domain.OverrideNone, "":
		return atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_NONE
	case domain.OverrideOpen:
		return atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_OPEN
	case domain.OverrideClosed:
		return atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_CLOSED
	case domain.OverrideOpenUntilNext:
		return atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_OPEN_UNTIL_NEXT
	case domain.OverrideClosedUntilNext:
		return atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_CLOSED_UNTIL_NEXT
	default:
		return atsapbxv1.ScheduleOverride_SCHEDULE_OVERRIDE_UNSPECIFIED
	}
}
