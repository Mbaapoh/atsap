package application

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// auditResourceSchedule is the audit resource type for IVR schedules.
const auditResourceSchedule = "ivr_schedule"

// maxScheduleName matches ivr_schedules.name.
const maxScheduleName = 100

// WithSchedules wires stored IVR schedules (design D4) and the tenant
// zone a schedule saved without one takes. Without it, the schedule use
// cases refuse and a revision's stored schedule ids are closed.
func (s *Service) WithSchedules(store ports.ScheduleStore, zones ports.TenantZones) *Service {
	clone := *s
	clone.schedules, clone.zones = store, zones
	return &clone
}

// CreateSchedule saves a new schedule; an empty zone takes the tenant's.
func (s *Service) CreateSchedule(ctx context.Context, cmd ports.ScheduleCommand) (ports.ScheduleView, error) {
	actor, err := s.authorizeSchedules(ctx, cmd.TenantID)
	if err != nil {
		return ports.ScheduleView{}, err
	}
	name, sched, err := s.scheduleFromCommand(ctx, cmd)
	if err != nil {
		return ports.ScheduleView{}, err
	}
	now := s.now()
	rec := ports.ScheduleRecord{ID: uuid.New(), Name: name, Schedule: sched, CreatedAt: now, UpdatedAt: now}
	err = s.pool.WithTenant(ctx, cmd.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.schedules.Create(ctx, tx, cmd.TenantID, rec); err != nil {
			return err
		}
		return s.appendAuditEntry(ctx, tx, actor, cmd.TenantID, "schedule.created", auditResourceSchedule, rec.ID.String(),
			nil, scheduleAuditState(rec, now))
	})
	if err != nil {
		return ports.ScheduleView{}, err
	}
	return scheduleView(rec, now), nil
}

// GetSchedule reads one schedule.
func (s *Service) GetSchedule(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) (ports.ScheduleView, error) {
	if _, err := s.authorizeSchedules(ctx, tenantID); err != nil {
		return ports.ScheduleView{}, err
	}
	var rec ports.ScheduleRecord
	err := s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		rec, err = s.schedules.Get(ctx, tx, tenantID, id)
		return err
	})
	if err != nil {
		return ports.ScheduleView{}, err
	}
	return scheduleView(rec, s.now()), nil
}

// ListSchedules reads the tenant's schedules ordered by name.
func (s *Service) ListSchedules(ctx context.Context, tenantID shareddomain.TenantID) ([]ports.ScheduleView, error) {
	if _, err := s.authorizeSchedules(ctx, tenantID); err != nil {
		return nil, err
	}
	var recs []ports.ScheduleRecord
	err := s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		recs, err = s.schedules.List(ctx, tx, tenantID)
		return err
	})
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]ports.ScheduleView, 0, len(recs))
	for _, r := range recs {
		out = append(out, scheduleView(r, now))
	}
	return out, nil
}

// UpdateSchedule replaces a schedule's name, zone and ranges; an empty
// zone takes the tenant's. A fixed override is kept as it is. An active
// "until next" override is recomputed against the new ranges, so it ends
// at their next transition, not the old one; when they have none ahead
// it is cleared and the clear is audited.
func (s *Service) UpdateSchedule(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID, cmd ports.ScheduleCommand) (ports.ScheduleView, error) {
	actor, err := s.authorizeSchedules(ctx, tenantID)
	if err != nil {
		return ports.ScheduleView{}, err
	}
	cmd.TenantID = tenantID
	name, sched, err := s.scheduleFromCommand(ctx, cmd)
	if err != nil {
		return ports.ScheduleView{}, err
	}
	now := s.now()
	var after ports.ScheduleRecord
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		before, err := s.schedules.Get(ctx, tx, tenantID, id)
		if err != nil {
			return err
		}
		restored, err := domain.RestoreSchedule(sched.Zone(), sched.Ranges(), before.Schedule.Override(), before.Schedule.OverrideUntil())
		if err != nil {
			return fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
		}
		active, _ := before.Schedule.ActiveOverride(now)
		untilNext := active == domain.OverrideOpenUntilNext || active == domain.OverrideClosedUntilNext
		cleared := false
		if untilNext {
			recomputed, err := restored.SetOverride(active, now)
			switch {
			case errors.Is(err, domain.ErrScheduleNoTransition):
				restored, cleared = sched, true
			case err != nil:
				return fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
			default:
				restored = recomputed
			}
		}
		after = ports.ScheduleRecord{ID: id, Name: name, Schedule: restored, CreatedAt: before.CreatedAt, UpdatedAt: now}
		if err := s.schedules.Update(ctx, tx, tenantID, after); err != nil {
			return err
		}
		switch {
		case cleared:
			err = s.schedules.ClearOverride(ctx, tx, tenantID, id, now)
		case untilNext:
			err = s.schedules.SetOverride(ctx, tx, tenantID, id, restored.Override(), restored.OverrideUntil(), now)
		}
		if err != nil {
			return err
		}
		if err := s.appendAuditEntry(ctx, tx, actor, tenantID, "schedule.updated", auditResourceSchedule, id.String(),
			scheduleAuditState(before, now), scheduleAuditState(after, now)); err != nil {
			return err
		}
		if !cleared {
			return nil
		}
		return s.appendAuditEntry(ctx, tx, actor, tenantID, "schedule.override_cleared", auditResourceSchedule, id.String(),
			overrideAuditState(before.Schedule, now), overrideAuditState(restored, now))
	})
	if err != nil {
		return ports.ScheduleView{}, err
	}
	return scheduleView(after, now), nil
}

// DeleteSchedule removes a schedule. It refuses while an active revision
// branches on it, naming the flows (design D7). An inactive revision may
// still name it: activating that revision re-runs validation and refuses.
func (s *Service) DeleteSchedule(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) error {
	actor, err := s.authorizeSchedules(ctx, tenantID)
	if err != nil {
		return err
	}
	now := s.now()
	return s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		// Locked first: a publish naming the schedule holds a key-share lock
		// until it commits, so the in-use check below sees its revision.
		before, err := s.schedules.GetForUpdate(ctx, tx, tenantID, id)
		if err != nil {
			return err
		}
		names, err := s.activeFlowsWhere(ctx, tx, tenantID, func(_ shareddomain.FlowID, g domain.FlowGraph) bool {
			return g.UsesSchedule(id.String())
		})
		if err != nil {
			return err
		}
		if len(names) > 0 {
			return &ports.ScheduleInUseError{Flows: names}
		}
		if err := s.schedules.Delete(ctx, tx, tenantID, id); err != nil {
			return err
		}
		return s.appendAuditEntry(ctx, tx, actor, tenantID, "schedule.deleted", auditResourceSchedule, id.String(),
			scheduleAuditState(before, now), nil)
	})
}

// SetScheduleOverride sets an administrator's override; none clears it.
// An "until next" form records when it clears, and is refused when the
// ranges have no such transition ahead. Every set and clear is audited
// with the actor and the states before and after (design D4).
func (s *Service) SetScheduleOverride(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID, override domain.ScheduleOverride) (ports.ScheduleView, error) {
	actor, err := s.authorizeSchedules(ctx, tenantID)
	if err != nil {
		return ports.ScheduleView{}, err
	}
	now := s.now()
	var after ports.ScheduleRecord
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		before, err := s.schedules.Get(ctx, tx, tenantID, id)
		if err != nil {
			return err
		}
		next, err := before.Schedule.SetOverride(override, now)
		if err != nil {
			return fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
		}
		after = before
		after.Schedule, after.UpdatedAt = next, now
		action := "schedule.override_set"
		if override == domain.OverrideNone {
			action = "schedule.override_cleared"
			err = s.schedules.ClearOverride(ctx, tx, tenantID, id, now)
		} else {
			err = s.schedules.SetOverride(ctx, tx, tenantID, id, next.Override(), next.OverrideUntil(), now)
		}
		if err != nil {
			return err
		}
		return s.appendAuditEntry(ctx, tx, actor, tenantID, action, auditResourceSchedule, id.String(),
			overrideAuditState(before.Schedule, now), overrideAuditState(next, now))
	})
	if err != nil {
		return ports.ScheduleView{}, err
	}
	return scheduleView(after, now), nil
}

// authorizeSchedules checks the caller may manage flows, which schedules
// belong to, and that schedules are wired.
func (s *Service) authorizeSchedules(ctx context.Context, tenantID shareddomain.TenantID) (Actor, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return Actor{}, err
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionManageFlows, tenantID.String()); err != nil {
		return Actor{}, err
	}
	if s.schedules == nil || s.zones == nil {
		return Actor{}, fmt.Errorf("%w: schedules are not configured", ports.ErrInvalidInput)
	}
	return actor, nil
}

// scheduleFromCommand validates a command into a name and a schedule
// without an override, taking the tenant's zone when none is given.
func (s *Service) scheduleFromCommand(ctx context.Context, cmd ports.ScheduleCommand) (string, domain.Schedule, error) {
	name := strings.TrimSpace(cmd.Name)
	if name == "" || utf8.RuneCountInString(name) > maxScheduleName {
		return "", domain.Schedule{}, fmt.Errorf("%w: schedule name must be 1 to %d characters", ports.ErrInvalidInput, maxScheduleName)
	}
	zone := strings.TrimSpace(cmd.Zone)
	if zone == "" {
		var err error
		zone, err = s.zones.TenantTimeZone(ctx, cmd.TenantID)
		if err != nil {
			return "", domain.Schedule{}, fmt.Errorf("read tenant time zone: %w", err)
		}
	}
	sched, err := domain.NewSchedule(zone, cmd.Ranges)
	if err != nil {
		return "", domain.Schedule{}, fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	return name, sched, nil
}

// pinnedSchedules loads the stored schedules a revision names, inside the
// call's routing transaction, so the calendar is pinned for the call like
// the revision. v1 synthetic ids, ids that are not UUIDs and ids the
// tenant does not own are left out, and the calendar answers them closed.
func (s *Service) pinnedSchedules(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, g domain.FlowGraph) (map[string]domain.Schedule, error) {
	if s.schedules == nil {
		return nil, nil
	}
	out := map[string]domain.Schedule{}
	for _, n := range g.Nodes {
		if n.Kind != domain.NodeSchedule || n.Schedule == nil {
			continue
		}
		raw := n.Schedule.ScheduleID
		id, err := uuid.Parse(raw)
		if err != nil {
			continue
		}
		if _, done := out[raw]; done {
			continue
		}
		rec, err := s.schedules.Get(ctx, tx, tenantID, id)
		if errors.Is(err, ports.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[raw] = rec.Schedule
	}
	return out, nil
}

func scheduleView(r ports.ScheduleRecord, now time.Time) ports.ScheduleView {
	v := ports.ScheduleView{
		ID: r.ID, Name: r.Name, Zone: r.Schedule.Zone(), Ranges: r.Schedule.Ranges(),
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	o, until := r.Schedule.ActiveOverride(now)
	v.Override = o
	if !until.IsZero() {
		v.OverrideUntil = &until
	}
	return v
}

func scheduleAuditState(r ports.ScheduleRecord, now time.Time) map[string]any {
	ranges := make([]map[string]any, 0, len(r.Schedule.Ranges()))
	for _, x := range r.Schedule.Ranges() {
		ranges = append(ranges, map[string]any{"weekday": int(x.Weekday), "start_minute": x.StartMinute, "end_minute": x.EndMinute})
	}
	state := overrideAuditState(r.Schedule, now)
	state["name"], state["time_zone"], state["ranges"] = r.Name, r.Schedule.Zone(), ranges
	return state
}

func overrideAuditState(sched domain.Schedule, now time.Time) map[string]any {
	o, until := sched.ActiveOverride(now)
	state := map[string]any{"override": string(o)}
	if !until.IsZero() {
		state["override_until"] = until.UTC().Format(time.RFC3339)
	}
	return state
}
