//go:build integration

package application_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identityapp "atsap-api/internal/identity/application"
	identitydomain "atsap-api/internal/identity/domain"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// scheduleHarness wires schedules (task 2.2, design D4) onto the inbound
// harness: the tenant zone is read through identity's store, the owner
// of tenants (D-20).
type scheduleHarness struct {
	*inboundHarness
	svc *application.Service
}

func newScheduleHarness(t *testing.T) *scheduleHarness {
	t.Helper()
	ih := newInboundHarness(t)
	return &scheduleHarness{inboundHarness: ih, svc: ih.svc.WithSchedules(pbxpg.NewScheduleStore(), ih.identity)}
}

func (h *scheduleHarness) setTenantZone(t *testing.T, tenant shareddomain.TenantID, zone string) {
	t.Helper()
	// The tenant-zone RPC is task 2.3; until then the test sets the column.
	_, err := h.pool.Unwrap().Exec(context.Background(), `UPDATE tenants SET time_zone=$2 WHERE id=$1`, tenant.String(), zone)
	require.NoError(t, err)
}

func allWeek() []domain.ScheduleRange {
	var rs []domain.ScheduleRange
	for wd := time.Sunday; wd <= time.Saturday; wd++ {
		rs = append(rs, domain.ScheduleRange{Weekday: wd, StartMinute: 0, EndMinute: 1440})
	}
	return rs
}

// Scenario "The time zone decides the local time": tenants.time_zone
// defaults to UTC, and a schedule saved without a zone takes the tenant's.
func TestSchedules_DefaultZoneIsTheTenantZone(t *testing.T) {
	h := newScheduleHarness(t)
	ranges := []domain.ScheduleRange{{Weekday: time.Monday, StartMinute: 480, EndMinute: 1020}}

	utcSchedule, err := h.svc.CreateSchedule(h.ctx, ports.ScheduleCommand{TenantID: h.tenant, Name: "Default", Ranges: ranges})
	require.NoError(t, err)
	assert.Equal(t, "UTC", utcSchedule.Zone, "a new tenant is in UTC")
	assert.Equal(t, ranges, utcSchedule.Ranges)
	assert.Equal(t, domain.OverrideNone, utcSchedule.Override)

	h.setTenantZone(t, h.tenant, "Africa/Douala")
	inherited, err := h.svc.CreateSchedule(h.ctx, ports.ScheduleCommand{TenantID: h.tenant, Name: "Inherited", Ranges: ranges})
	require.NoError(t, err)
	assert.Equal(t, "Africa/Douala", inherited.Zone)

	explicit, err := h.svc.CreateSchedule(h.ctx, ports.ScheduleCommand{TenantID: h.tenant, Name: "Paris", Zone: "Europe/Paris", Ranges: ranges})
	require.NoError(t, err)
	assert.Equal(t, "Europe/Paris", explicit.Zone, "an explicit zone wins")

	updated, err := h.svc.UpdateSchedule(h.ctx, h.tenant, explicit.ID, ports.ScheduleCommand{TenantID: h.tenant, Name: "Paris again", Ranges: ranges})
	require.NoError(t, err)
	assert.Equal(t, "Africa/Douala", updated.Zone, "an update without a zone takes the tenant's")
	assert.Equal(t, "Paris again", updated.Name)

	got, err := h.svc.GetSchedule(h.ctx, h.tenant, utcSchedule.ID)
	require.NoError(t, err)
	assert.Equal(t, "UTC", got.Zone, "a saved schedule keeps its zone when the tenant's changes")

	for name, cmd := range map[string]ports.ScheduleCommand{
		"invalid zone":   {TenantID: h.tenant, Name: "Bad", Zone: "Mars/Olympus"},
		"empty name":     {TenantID: h.tenant, Name: "  "},
		"overlap ranges": {TenantID: h.tenant, Name: "Overlap", Ranges: append(ranges, ranges...)},
	} {
		_, err := h.svc.CreateSchedule(h.ctx, cmd)
		assert.ErrorIs(t, err, ports.ErrInvalidInput, name)
	}
	list, err := h.svc.ListSchedules(h.ctx, h.tenant)
	require.NoError(t, err)
	assert.Len(t, list, 3)
	assert.Contains(t, h.authz.calls[len(h.authz.calls)-1], "flow.manage", "schedules are managed with flows")
}

// Scenario "Schedules are isolated per tenant": list, get, update, delete
// and override of another tenant's id are not found, and RLS on
// ivr_schedules hides the row from a direct query under the other
// tenant's scope.
func TestSchedules_IsolatedPerTenant(t *testing.T) {
	h := newScheduleHarness(t)
	mine, err := h.svc.CreateSchedule(h.ctx, ports.ScheduleCommand{TenantID: h.tenant, Name: "A hours", Ranges: allWeek()})
	require.NoError(t, err)

	other := identitydomain.Tenant{ID: shareddomain.NewTenantID(), Name: "Globex", Status: identitydomain.TenantActive, ResidencyZone: "EU"}
	require.NoError(t, h.identity.CreateTenant(context.Background(), other, 0))
	otherCtx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: other.ID, PrincipalID: shareddomain.NewPrincipalID()})

	list, err := h.svc.ListSchedules(otherCtx, other.ID)
	require.NoError(t, err)
	assert.Empty(t, list)
	_, err = h.svc.GetSchedule(otherCtx, other.ID, mine.ID)
	assert.ErrorIs(t, err, ports.ErrNotFound)
	_, err = h.svc.UpdateSchedule(otherCtx, other.ID, mine.ID, ports.ScheduleCommand{TenantID: other.ID, Name: "stolen"})
	assert.ErrorIs(t, err, ports.ErrNotFound)
	_, err = h.svc.SetScheduleOverride(otherCtx, other.ID, mine.ID, domain.OverrideClosed)
	assert.ErrorIs(t, err, ports.ErrNotFound)
	assert.ErrorIs(t, h.svc.DeleteSchedule(otherCtx, other.ID, mine.ID), ports.ErrNotFound)

	var visible int
	require.NoError(t, h.pool.WithTenant(context.Background(), other.ID, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM ivr_schedules WHERE id=$1`, mine.ID).Scan(&visible)
	}))
	assert.Zero(t, visible, "RLS hides tenant A's row from tenant B's scope")

	got, err := h.svc.GetSchedule(h.ctx, h.tenant, mine.ID)
	require.NoError(t, err)
	assert.Equal(t, "A hours", got.Name, "untouched")
	assert.Equal(t, domain.OverrideNone, got.Override)

	require.NoError(t, h.svc.DeleteSchedule(h.ctx, h.tenant, mine.ID))
	_, err = h.svc.GetSchedule(h.ctx, h.tenant, mine.ID)
	assert.ErrorIs(t, err, ports.ErrNotFound)
}

// Scenario "Closed until the next transition": an audit row per set and
// clear, with the actor and the state.
func TestSetScheduleOverride_IsAudited(t *testing.T) {
	h := newScheduleHarness(t)
	s, err := h.svc.CreateSchedule(h.ctx, ports.ScheduleCommand{TenantID: h.tenant, Name: "Hours", Ranges: []domain.ScheduleRange{
		{Weekday: time.Monday, StartMinute: 480, EndMinute: 1020},
	}})
	require.NoError(t, err)
	tc, ok := identityapp.TenantContextFrom(h.ctx)
	require.True(t, ok)

	set, err := h.svc.SetScheduleOverride(h.ctx, h.tenant, s.ID, domain.OverrideClosedUntilNext)
	require.NoError(t, err)
	assert.Equal(t, domain.OverrideClosedUntilNext, set.Override)
	require.NotNil(t, set.OverrideUntil, "until next reports when it ends")
	assert.Equal(t, time.Monday, set.OverrideUntil.UTC().Weekday())

	cleared, err := h.svc.SetScheduleOverride(h.ctx, h.tenant, s.ID, domain.OverrideNone)
	require.NoError(t, err)
	assert.Equal(t, domain.OverrideNone, cleared.Override)
	assert.Nil(t, cleared.OverrideUntil)

	_, err = h.svc.SetScheduleOverride(h.ctx, h.tenant, s.ID, "sometimes")
	assert.ErrorIs(t, err, ports.ErrInvalidInput)
	empty, err := h.svc.CreateSchedule(h.ctx, ports.ScheduleCommand{TenantID: h.tenant, Name: "Never"})
	require.NoError(t, err)
	_, err = h.svc.SetScheduleOverride(h.ctx, h.tenant, empty.ID, domain.OverrideOpenUntilNext)
	assert.ErrorIs(t, err, ports.ErrInvalidInput, "no transition to clear at")

	type row struct {
		actor         string
		before, after map[string]any
	}
	read := func(action string) []row {
		var out []row
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT actor_id::text, COALESCE(before_state, 'null'), COALESCE(after_state, 'null')
				FROM audit_logs WHERE action=$1 AND resource_type='ivr_schedule' AND resource_id=$2 ORDER BY id`, action, s.ID.String())
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var r row
				var before, after []byte
				if err := rows.Scan(&r.actor, &before, &after); err != nil {
					return err
				}
				require.NoError(t, json.Unmarshal(before, &r.before))
				require.NoError(t, json.Unmarshal(after, &r.after))
				out = append(out, r)
			}
			return rows.Err()
		}))
		return out
	}
	sets := read("schedule.override_set")
	require.Len(t, sets, 1)
	assert.Equal(t, uuid.UUID(tc.PrincipalID).String(), sets[0].actor)
	assert.Equal(t, "none", sets[0].before["override"])
	assert.Equal(t, "closed_until_next", sets[0].after["override"])
	assert.NotEmpty(t, sets[0].after["override_until"])

	clears := read("schedule.override_cleared")
	require.Len(t, clears, 1)
	assert.Equal(t, uuid.UUID(tc.PrincipalID).String(), clears[0].actor)
	assert.Equal(t, "closed_until_next", clears[0].before["override"])
	assert.Equal(t, "none", clears[0].after["override"])

	assert.Len(t, read("schedule.created"), 1, "creation is audited too")
}

// FlowCalendar evaluates a real schedule id through the store at call
// time (task 2.2): the schedule is loaded when the call arrives, its
// override applies, and a holiday matches the schedule's local date.
func TestResolveInbound_StoredScheduleAnsweredAtCallTime(t *testing.T) {
	h := newScheduleHarness(t)
	// Kiritimati is UTC+14, so its local date is usually not the UTC one.
	s, err := h.svc.CreateSchedule(h.ctx, ports.ScheduleCommand{TenantID: h.tenant, Name: "Always", Zone: "Pacific/Kiritimati", Ranges: allWeek()})
	require.NoError(t, err)
	flow, err := h.svc.CreateFlow(h.ctx, ports.CreateFlowCommand{TenantID: h.tenant, Number: "4430", Name: "Graph",
		Config: domain.FlowConfig{BusinessStartMinute: 0, BusinessEndMinute: 0, OpenExtensionID: ptrExt(h.createExtension(t, "1001").Extension.ID)}})
	require.NoError(t, err)
	publishGraph(t, h, flow.ID, s.ID.String())

	answer := func() string {
		decision, err := h.svc.ResolveInbound(h.ctx, telephonyports.InboundRequest{
			TenantID: h.tenant, CallID: shareddomain.NewCallID(),
			SourceEndpoint: domain.TrunkEndpointIdentifier(shareddomain.NewTrunkID()), Dialled: "4430",
		})
		require.NoError(t, err)
		require.NotNil(t, decision.Flow)
		_, cmds := decision.Flow.Step(decision.Flow.Entry(), telephonyports.IVREvent{Kind: telephonyports.IVREventEntered}, time.Now().UTC())
		for _, c := range cmds {
			if c.Kind == telephonyports.IVRCommandHangup {
				return c.Reason
			}
		}
		t.Fatalf("no hangup in %+v", cmds)
		return ""
	}
	assert.Equal(t, "open_branch", answer(), "a stored schedule open all week is open")

	_, err = h.svc.SetScheduleOverride(h.ctx, h.tenant, s.ID, domain.OverrideClosed)
	require.NoError(t, err)
	assert.Equal(t, "closed_branch", answer(), "the override applies at call time")
	_, err = h.svc.SetScheduleOverride(h.ctx, h.tenant, s.ID, domain.OverrideNone)
	require.NoError(t, err)

	kiritimati, err := time.LoadLocation("Pacific/Kiritimati")
	require.NoError(t, err)
	localToday := time.Now().In(kiritimati).Format(time.DateOnly)
	require.NoError(t, h.svc.AddHoliday(h.ctx, h.tenant, localToday, "Local holiday"))
	assert.Equal(t, "holiday_branch", answer(), "a holiday on the schedule's local date")
	require.NoError(t, h.svc.DeleteHoliday(h.ctx, h.tenant, localToday))

	// The schedule delete refuses while this active revision uses it (D7),
	// so its row is removed under the guard, as a target lost after
	// publish would be: the revision still answers closed, never open.
	require.ErrorIs(t, h.svc.DeleteSchedule(h.ctx, h.tenant, s.ID), ports.ErrScheduleInUse)
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return pbxpg.NewScheduleStore().Delete(ctx, tx, h.tenant, s.ID)
	}))
	assert.Equal(t, "closed_branch", answer(), "a deleted schedule is closed, never open by accident")
}

func ptrExt(id shareddomain.ExtensionID) *shareddomain.ExtensionID { return &id }

// publishGraph stores a v2 revision whose schedule node names scheduleID
// and makes it active. Graph publishes through the use case arrive with
// task 3.3; the test writes the row the store would.
func publishGraph(t *testing.T, h *scheduleHarness, flowID shareddomain.FlowID, scheduleID string) {
	t.Helper()
	graph := fmt.Sprintf(`{"schema_version":2,"entry":"hours","nodes":{
		"hours":{"kind":"schedule","schedule":{"schedule_id":%q,"open":"open","closed":"closed","holiday":"holiday"}},
		"open":{"kind":"hangup","hangup":{"reason":"open_branch"}},
		"closed":{"kind":"hangup","hangup":{"reason":"closed_branch"}},
		"holiday":{"kind":"hangup","hangup":{"reason":"holiday_branch"}}}}`, scheduleID)
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_start_minute, business_end_minute, schema_version, graph, published_by)
			VALUES ($1, $2, 2, 0, 0, 2, $3::jsonb, $4)`, h.tenant.String(), flowID.String(), graph, uuid.New()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE ivr_flows SET active_version=2 WHERE id=$1`, flowID.String())
		return err
	}))
}

// auditRow is one ivr_schedule audit entry with its decoded states.
type auditRow struct {
	actor         string
	before, after map[string]any
}

// readScheduleAudit reads the audit rows of one action on one schedule,
// oldest first; a missing state decodes to nil.
func readScheduleAudit(t *testing.T, h *scheduleHarness, id uuid.UUID, action string) []auditRow {
	t.Helper()
	var out []auditRow
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT actor_id::text, COALESCE(before_state, 'null'), COALESCE(after_state, 'null')
			FROM audit_logs WHERE action=$1 AND resource_type='ivr_schedule' AND resource_id=$2 ORDER BY id`, action, id.String())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r auditRow
			var before, after []byte
			if err := rows.Scan(&r.actor, &before, &after); err != nil {
				return err
			}
			require.NoError(t, json.Unmarshal(before, &r.before))
			require.NoError(t, json.Unmarshal(after, &r.after))
			out = append(out, r)
		}
		return rows.Err()
	}))
	return out
}

// singleDayRange opens one weekday three days ahead, so the next opening
// is that day whatever the wall clock reads when the test runs.
func singleDayRange(startMinute int) (domain.ScheduleRange, time.Time) {
	day := time.Now().UTC().AddDate(0, 0, 3)
	midnight := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	return domain.ScheduleRange{Weekday: day.Weekday(), StartMinute: startMinute, EndMinute: 1020},
		midnight.Add(time.Duration(startMinute) * time.Minute)
}

// Review fix (task 2.2): an "until next" override is recomputed against
// the new ranges on update, so moving the opening earlier ends
// closed_until_next at the new opening, not the old one. The update is
// audited with the states before and after.
func TestUpdateSchedule_RecomputesUntilNextOverride(t *testing.T) {
	h := newScheduleHarness(t)
	at8, opens8 := singleDayRange(480)
	s, err := h.svc.CreateSchedule(h.ctx, ports.ScheduleCommand{TenantID: h.tenant, Name: "Hours", Zone: "UTC", Ranges: []domain.ScheduleRange{at8}})
	require.NoError(t, err)
	set, err := h.svc.SetScheduleOverride(h.ctx, h.tenant, s.ID, domain.OverrideClosedUntilNext)
	require.NoError(t, err)
	require.NotNil(t, set.OverrideUntil)
	require.True(t, opens8.Equal(*set.OverrideUntil), "closed until the 08:00 opening, got %s", set.OverrideUntil)

	at7, opens7 := singleDayRange(420)
	updated, err := h.svc.UpdateSchedule(h.ctx, h.tenant, s.ID, ports.ScheduleCommand{TenantID: h.tenant, Name: "Earlier", Zone: "UTC", Ranges: []domain.ScheduleRange{at7}})
	require.NoError(t, err)
	assert.Equal(t, domain.OverrideClosedUntilNext, updated.Override)
	require.NotNil(t, updated.OverrideUntil)
	assert.True(t, opens7.Equal(*updated.OverrideUntil), "ends at the new 07:00 opening, got %s", updated.OverrideUntil)

	got, err := h.svc.GetSchedule(h.ctx, h.tenant, s.ID)
	require.NoError(t, err)
	require.NotNil(t, got.OverrideUntil, "the recomputed end is stored")
	assert.True(t, opens7.Equal(*got.OverrideUntil), "stored end is the new opening, got %s", got.OverrideUntil)

	updates := readScheduleAudit(t, h, s.ID, "schedule.updated")
	require.Len(t, updates, 1)
	before, after := updates[0].before, updates[0].after
	assert.Equal(t, "Hours", before["name"])
	assert.Equal(t, "Earlier", after["name"])
	assert.Equal(t, "UTC", before["time_zone"])
	assert.Equal(t, []any{map[string]any{"weekday": float64(at8.Weekday), "start_minute": float64(480), "end_minute": float64(1020)}}, before["ranges"])
	assert.Equal(t, []any{map[string]any{"weekday": float64(at7.Weekday), "start_minute": float64(420), "end_minute": float64(1020)}}, after["ranges"])
	assert.Equal(t, "closed_until_next", before["override"])
	assert.Equal(t, opens8.Format(time.RFC3339), before["override_until"])
	assert.Equal(t, "closed_until_next", after["override"])
	assert.Equal(t, opens7.Format(time.RFC3339), after["override_until"])
	assert.Empty(t, readScheduleAudit(t, h, s.ID, "schedule.override_cleared"), "a recomputed override is not cleared")
}

// Review fix (task 2.2): an update that leaves no transition ahead clears
// an "until next" override and audits the clear; deleting the schedule is
// audited with its last state.
func TestUpdateSchedule_NoTransitionClearsUntilNextOverride(t *testing.T) {
	h := newScheduleHarness(t)
	tc, ok := identityapp.TenantContextFrom(h.ctx)
	require.True(t, ok)
	at8, opens8 := singleDayRange(480)
	s, err := h.svc.CreateSchedule(h.ctx, ports.ScheduleCommand{TenantID: h.tenant, Name: "Hours", Zone: "UTC", Ranges: []domain.ScheduleRange{at8}})
	require.NoError(t, err)
	_, err = h.svc.SetScheduleOverride(h.ctx, h.tenant, s.ID, domain.OverrideClosedUntilNext)
	require.NoError(t, err)

	updated, err := h.svc.UpdateSchedule(h.ctx, h.tenant, s.ID, ports.ScheduleCommand{TenantID: h.tenant, Name: "Never", Zone: "UTC"})
	require.NoError(t, err)
	assert.Equal(t, domain.OverrideNone, updated.Override)
	assert.Nil(t, updated.OverrideUntil)
	got, err := h.svc.GetSchedule(h.ctx, h.tenant, s.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.OverrideNone, got.Override, "the clear is stored")
	assert.Nil(t, got.OverrideUntil)

	clears := readScheduleAudit(t, h, s.ID, "schedule.override_cleared")
	require.Len(t, clears, 1)
	assert.Equal(t, uuid.UUID(tc.PrincipalID).String(), clears[0].actor)
	assert.Equal(t, "closed_until_next", clears[0].before["override"])
	assert.Equal(t, opens8.Format(time.RFC3339), clears[0].before["override_until"])
	assert.Equal(t, map[string]any{"override": "none"}, clears[0].after)

	updates := readScheduleAudit(t, h, s.ID, "schedule.updated")
	require.Len(t, updates, 1)
	assert.Equal(t, "closed_until_next", updates[0].before["override"])
	assert.Equal(t, "none", updates[0].after["override"])
	assert.NotContains(t, updates[0].after, "override_until")
	assert.Equal(t, []any{}, updates[0].after["ranges"])

	require.NoError(t, h.svc.DeleteSchedule(h.ctx, h.tenant, s.ID))
	deletes := readScheduleAudit(t, h, s.ID, "schedule.deleted")
	require.Len(t, deletes, 1)
	assert.Equal(t, uuid.UUID(tc.PrincipalID).String(), deletes[0].actor)
	assert.Equal(t, map[string]any{"name": "Never", "time_zone": "UTC", "ranges": []any{}, "override": "none"}, deletes[0].before)
	assert.Nil(t, deletes[0].after, "a deleted schedule has no state after")
}

// pbx-ivr-flow-graph 5.2 (design D7), scenario "Deleting a schedule a flow
// uses": a schedule an active revision's schedule node uses is refused,
// naming the flow, and remains. An inactive revision does not block.
func TestDeleteSchedule_RefusedWhileAnActiveRevisionUsesIt(t *testing.T) {
	h := newFlowHarness(t)
	used, err := h.svc.CreateSchedule(h.ctx, ports.ScheduleCommand{TenantID: h.tenant, Name: "Office", Ranges: allWeek()})
	require.NoError(t, err)
	oldOnly, err := h.svc.CreateSchedule(h.ctx, ports.ScheduleCommand{TenantID: h.tenant, Name: "Old hours", Ranges: allWeek()})
	require.NoError(t, err)

	active := h.createFlow(t, "4621")
	require.NoError(t, h.publishCandidate(t, active.ID, scheduleGraph(used.ID.String())))
	// An old revision of this flow used oldOnly; v1 is active again.
	old := h.createFlow(t, "4622")
	require.NoError(t, h.publishCandidate(t, old.ID, scheduleGraph(oldOnly.ID.String())))
	_, err = h.svc.RollbackFlow(h.ctx, h.tenant, old.ID, 1)
	require.NoError(t, err)

	err = h.svc.DeleteSchedule(h.ctx, h.tenant, used.ID)
	require.ErrorIs(t, err, ports.ErrScheduleInUse)
	var inUse *ports.ScheduleInUseError
	require.True(t, errors.As(err, &inUse))
	assert.Equal(t, []string{"Flow 4621"}, inUse.Flows, "the refusal names the referring flow")
	_, err = h.svc.GetSchedule(h.ctx, h.tenant, used.ID)
	require.NoError(t, err, "the schedule remains")

	require.NoError(t, h.svc.DeleteSchedule(h.ctx, h.tenant, oldOnly.ID), "an inactive revision does not block")
	_, err = h.svc.GetSchedule(h.ctx, h.tenant, oldOnly.ID)
	assert.ErrorIs(t, err, ports.ErrNotFound)
}

// pbx-ivr-flow-graph 5.2 (design D7): a delete and a publish naming the
// same schedule serialize on its row. The delete locks it FOR UPDATE
// before the in-use check; publish validation reads it FOR KEY SHARE.
func TestScheduleDeleteAndPublish_SerializeOnTheScheduleRow(t *testing.T) {
	h := newFlowHarness(t)
	store := pbxpg.NewScheduleStore()
	newSchedule := func(t *testing.T, name string) uuid.UUID {
		s, err := h.svc.CreateSchedule(h.ctx, ports.ScheduleCommand{TenantID: h.tenant, Name: name, Ranges: allWeek()})
		require.NoError(t, err)
		return s.ID
	}

	t.Run("a delete waits for a publish holding the key-share lock, then refuses", func(t *testing.T) {
		sched := newSchedule(t, "Locked by publish")
		f := h.createFlow(t, "4641")
		done := make(chan error, 1)
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := store.GetForKeyShare(ctx, tx, h.tenant, sched); err != nil {
				return err
			}
			// What the publish then writes: an active revision using sched.
			if _, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_start_minute, business_end_minute, schema_version, graph, published_by)
				VALUES ($1, $2, 2, 0, 0, 2, $3::jsonb, $4)`, h.tenant.String(), f.ID.String(), scheduleGraph(sched.String()), uuid.New()); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE ivr_flows SET active_version = 2 WHERE id = $1`, f.ID.String()); err != nil {
				return err
			}
			go func() { done <- h.svc.DeleteSchedule(h.ctx, h.tenant, sched) }()
			h.waitForLockWaiter(t, done)
			return nil
		}))
		err := receive(t, done)
		require.ErrorIs(t, err, ports.ErrScheduleInUse, "the delete re-checks after the publish commits")
		_, gerr := h.svc.GetSchedule(h.ctx, h.tenant, sched)
		assert.NoError(t, gerr, "the schedule remains")
	})

	t.Run("a publish using the schedule waits for a delete holding it, then refuses", func(t *testing.T) {
		sched := newSchedule(t, "Locked by delete")
		f := h.createFlow(t, "4642")
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_start_minute, business_end_minute, schema_version, graph, published_by)
				VALUES ($1, $2, 2, 0, 0, 2, $3::jsonb, $4)`, h.tenant.String(), f.ID.String(), scheduleGraph(sched.String()), uuid.New())
			return err
		}))
		done := make(chan error, 1)
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := store.GetForUpdate(ctx, tx, h.tenant, sched); err != nil {
				return err
			}
			go func() {
				_, err := h.svc.RollbackFlow(h.ctx, h.tenant, f.ID, 2)
				done <- err
			}()
			h.waitForLockWaiter(t, done)
			return store.Delete(ctx, tx, h.tenant, sched)
		}))
		err := receive(t, done)
		require.ErrorIs(t, err, ports.ErrInvalidInput, "validation re-reads after the delete commits")
		assert.ErrorIs(t, err, domain.ErrGraphScheduleNotFound)
	})
}
