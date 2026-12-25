//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbxdomain "atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpostgres "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

func mustStoreSchedule(t *testing.T, zone string, ranges ...pbxdomain.ScheduleRange) pbxdomain.Schedule {
	t.Helper()
	s, err := pbxdomain.NewSchedule(zone, ranges)
	require.NoError(t, err)
	return s
}

// Scenario "Weekends are closed unless a range covers them" (task 2.2):
// the ranges are stored as JSONB per weekday and read back equal, a
// cross-midnight range included; update replaces them and the name.
func TestScheduleStore_WeekdayRangesRoundTrip(t *testing.T) {
	h := newStore(t)
	store := pbxpostgres.NewScheduleStore()
	now := time.Now().UTC().Truncate(time.Microsecond)
	ranges := []pbxdomain.ScheduleRange{
		{Weekday: time.Monday, StartMinute: 480, EndMinute: 720},
		{Weekday: time.Monday, StartMinute: 780, EndMinute: 1020},
		{Weekday: time.Friday, StartMinute: 1320, EndMinute: 120},
		{Weekday: time.Saturday, StartMinute: 600, EndMinute: 1440},
	}
	rec := ports.ScheduleRecord{ID: uuid.New(), Name: "Office", Schedule: mustStoreSchedule(t, "Africa/Douala", ranges...), CreatedAt: now, UpdatedAt: now}
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Create(ctx, tx, h.tenantA, rec)
	}))

	var got ports.ScheduleRecord
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		got, err = store.Get(ctx, tx, h.tenantA, rec.ID)
		return err
	}))
	assert.Equal(t, rec.ID, got.ID)
	assert.Equal(t, "Office", got.Name)
	assert.Equal(t, "Africa/Douala", got.Schedule.Zone())
	assert.Equal(t, ranges, got.Schedule.Ranges())
	assert.Equal(t, pbxdomain.OverrideNone, got.Schedule.Override())
	assert.True(t, now.Equal(got.CreatedAt))

	empty := ports.ScheduleRecord{ID: uuid.New(), Name: "Never", Schedule: mustStoreSchedule(t, "UTC"), CreatedAt: now, UpdatedAt: now}
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Create(ctx, tx, h.tenantA, empty)
	}))

	updated := rec
	updated.Name = "Office hours"
	updated.Schedule = mustStoreSchedule(t, "Europe/Paris", pbxdomain.ScheduleRange{Weekday: time.Sunday, StartMinute: 0, EndMinute: 60})
	updated.UpdatedAt = now.Add(time.Minute)
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Update(ctx, tx, h.tenantA, updated)
	}))

	var list []ports.ScheduleRecord
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		list, err = store.List(ctx, tx, h.tenantA)
		return err
	}))
	require.Len(t, list, 2)
	assert.Equal(t, "Never", list[0].Name, "listed by name")
	assert.Empty(t, list[0].Schedule.Ranges())
	assert.Equal(t, "Office hours", list[1].Name)
	assert.Equal(t, "Europe/Paris", list[1].Schedule.Zone())
	assert.Equal(t, updated.Schedule.Ranges(), list[1].Schedule.Ranges())

	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Delete(ctx, tx, h.tenantA, empty.ID)
	}))
	assert.ErrorIs(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.Get(ctx, tx, h.tenantA, empty.ID)
		return err
	}), ports.ErrNotFound)
	assert.ErrorIs(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Delete(ctx, tx, h.tenantA, empty.ID)
	}), ports.ErrNotFound)
	assert.ErrorIs(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Update(ctx, tx, h.tenantA, empty)
	}), ports.ErrNotFound)
}

// An override and its end are stored and restored through the validating
// constructor; clearing returns the schedule to none.
func TestScheduleStore_SetAndClearOverride(t *testing.T) {
	h := newStore(t)
	store := pbxpostgres.NewScheduleStore()
	now := time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC)
	s := mustStoreSchedule(t, "UTC", pbxdomain.ScheduleRange{Weekday: time.Monday, StartMinute: 480, EndMinute: 1020})
	rec := ports.ScheduleRecord{ID: uuid.New(), Name: "Hours", Schedule: s, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Create(ctx, tx, h.tenantA, rec)
	}))

	forced, err := s.SetOverride(pbxdomain.OverrideClosedUntilNext, now)
	require.NoError(t, err)
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.SetOverride(ctx, tx, h.tenantA, rec.ID, forced.Override(), forced.OverrideUntil(), now)
	}))
	get := func() ports.ScheduleRecord {
		var got ports.ScheduleRecord
		require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			got, err = store.Get(ctx, tx, h.tenantA, rec.ID)
			return err
		}))
		return got
	}
	got := get()
	assert.Equal(t, pbxdomain.OverrideClosedUntilNext, got.Schedule.Override())
	assert.True(t, time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC).Equal(got.Schedule.OverrideUntil()))
	assert.Equal(t, pbxdomain.ScheduleClosed, got.Schedule.Evaluate(time.Date(2026, 12, 28, 7, 59, 0, 0, time.UTC), nil))

	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.ClearOverride(ctx, tx, h.tenantA, rec.ID, now)
	}))
	got = get()
	assert.Equal(t, pbxdomain.OverrideNone, got.Schedule.Override())
	assert.True(t, got.Schedule.OverrideUntil().IsZero())

	assert.ErrorIs(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.SetOverride(ctx, tx, h.tenantA, uuid.New(), pbxdomain.OverrideOpen, time.Time{}, now)
	}), ports.ErrNotFound)
}

// RLS on ivr_schedules: under tenant B's scope, tenant A's schedule is
// invisible and immovable, even when the store is handed tenant A's id.
func TestScheduleStore_IsolatedPerTenantByRLS(t *testing.T) {
	h := newStore(t)
	store := pbxpostgres.NewScheduleStore()
	now := time.Now().UTC()
	rec := ports.ScheduleRecord{ID: uuid.New(), Name: "A hours", Schedule: mustStoreSchedule(t, "UTC"), CreatedAt: now, UpdatedAt: now}
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Create(ctx, tx, h.tenantA, rec)
	}))

	for name, tenantArg := range map[string]shareddomain.TenantID{
		"tenant B's id":                 h.tenantB,
		"tenant A's id under B's scope": h.tenantA,
	} {
		t.Run(name, func(t *testing.T) {
			err := h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
				_, err := store.Get(ctx, tx, tenantArg, rec.ID)
				return err
			})
			assert.ErrorIs(t, err, ports.ErrNotFound)
			assert.ErrorIs(t, h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
				return store.Update(ctx, tx, tenantArg, ports.ScheduleRecord{ID: rec.ID, Name: "stolen", Schedule: rec.Schedule, UpdatedAt: now})
			}), ports.ErrNotFound)
			assert.ErrorIs(t, h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
				return store.SetOverride(ctx, tx, tenantArg, rec.ID, pbxdomain.OverrideOpen, time.Time{}, now)
			}), ports.ErrNotFound)
			assert.ErrorIs(t, h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
				return store.Delete(ctx, tx, tenantArg, rec.ID)
			}), ports.ErrNotFound)
			var list []ports.ScheduleRecord
			require.NoError(t, h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
				var err error
				list, err = store.List(ctx, tx, tenantArg)
				return err
			}))
			assert.Empty(t, list)
		})
	}

	var visible int
	require.NoError(t, h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT COUNT(*) FROM ivr_schedules WHERE id=$1`, rec.ID).Scan(&visible)
	}))
	assert.Zero(t, visible, "a direct query under B's scope sees none of A's rows")
	assert.Error(t, h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO ivr_schedules (tenant_id, id, name, time_zone) VALUES ($1, $2, 'x', 'UTC')`, h.tenantA.String(), uuid.New())
		return err
	}), "B cannot write a row as A")

	var got ports.ScheduleRecord
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		got, err = store.Get(ctx, tx, h.tenantA, rec.ID)
		return err
	}))
	assert.Equal(t, "A hours", got.Name, "A's schedule is untouched")
	assert.Equal(t, pbxdomain.OverrideNone, got.Schedule.Override())
}
