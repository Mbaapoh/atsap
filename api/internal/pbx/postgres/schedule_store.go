package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// ScheduleStore persists IVR schedules (design D4) in ivr_schedules, a
// FORCE RLS table: every statement runs on the caller's tenant-scoped
// transaction and also filters on tenant_id.
type ScheduleStore struct{}

// NewScheduleStore returns the store.
func NewScheduleStore() *ScheduleStore { return &ScheduleStore{} }

var _ ports.ScheduleStore = (*ScheduleStore)(nil)

// rangeDoc is one range as stored in the ranges JSONB array.
type rangeDoc struct {
	Weekday     int `json:"weekday"`
	StartMinute int `json:"start_minute"`
	EndMinute   int `json:"end_minute"`
}

func encodeRanges(rs []domain.ScheduleRange) ([]byte, error) {
	docs := make([]rangeDoc, 0, len(rs))
	for _, r := range rs {
		docs = append(docs, rangeDoc{Weekday: int(r.Weekday), StartMinute: r.StartMinute, EndMinute: r.EndMinute})
	}
	return json.Marshal(docs)
}

func decodeRanges(raw []byte) ([]domain.ScheduleRange, error) {
	var docs []rangeDoc
	if err := json.Unmarshal(raw, &docs); err != nil {
		return nil, err
	}
	out := make([]domain.ScheduleRange, 0, len(docs))
	for _, d := range docs {
		out = append(out, domain.ScheduleRange{Weekday: time.Weekday(d.Weekday), StartMinute: d.StartMinute, EndMinute: d.EndMinute})
	}
	return out, nil
}

func (s *ScheduleStore) Create(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, rec ports.ScheduleRecord) error {
	ranges, err := encodeRanges(rec.Schedule.Ranges())
	if err != nil {
		return fmt.Errorf("encode schedule ranges: %w", err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO ivr_schedules (tenant_id, id, name, time_zone, ranges, override, override_until, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		tenantID.String(), rec.ID, rec.Name, rec.Schedule.Zone(), ranges,
		string(rec.Schedule.Override()), nullableTime(rec.Schedule.OverrideUntil()), rec.CreatedAt, rec.UpdatedAt)
	if err != nil {
		return fmt.Errorf("create schedule: %w", err)
	}
	return nil
}

const scheduleColumns = `id, name, time_zone, ranges, override, override_until, created_at, updated_at`

func (s *ScheduleStore) Get(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ports.ScheduleRecord, error) {
	return getSchedule(ctx, tx, tenantID, id, "")
}

// GetForUpdate reads the schedule and locks its row until tx ends, so a
// delete's in-use check cannot race a publish naming it (pbx-ivr-flow-graph
// design D7): a publish holding the key-share lock makes it wait.
func (s *ScheduleStore) GetForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ports.ScheduleRecord, error) {
	return getSchedule(ctx, tx, tenantID, id, " FOR UPDATE")
}

// GetForKeyShare reads the schedule and holds a key-share lock on its
// row until tx ends: publish validation takes it for every schedule a
// revision names, so a concurrent delete waits for the publish (design
// D7). KEY SHARE does not block a plain UPDATE (UpdateSchedule,
// SetOverride).
func (s *ScheduleStore) GetForKeyShare(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ports.ScheduleRecord, error) {
	return getSchedule(ctx, tx, tenantID, id, " FOR KEY SHARE")
}

func getSchedule(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID, lock string) (ports.ScheduleRecord, error) {
	row := tx.QueryRow(ctx, `SELECT `+scheduleColumns+` FROM ivr_schedules WHERE tenant_id=$1 AND id=$2`+lock, tenantID.String(), id)
	rec, err := scanSchedule(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.ScheduleRecord{}, ports.ErrNotFound
	}
	return rec, err
}

func (s *ScheduleStore) List(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) ([]ports.ScheduleRecord, error) {
	rows, err := tx.Query(ctx, `SELECT `+scheduleColumns+` FROM ivr_schedules WHERE tenant_id=$1 ORDER BY name, id`, tenantID.String())
	if err != nil {
		return nil, fmt.Errorf("list schedules: %w", err)
	}
	defer rows.Close()
	var out []ports.ScheduleRecord
	for rows.Next() {
		rec, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *ScheduleStore) Update(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, rec ports.ScheduleRecord) error {
	ranges, err := encodeRanges(rec.Schedule.Ranges())
	if err != nil {
		return fmt.Errorf("encode schedule ranges: %w", err)
	}
	tag, err := tx.Exec(ctx, `UPDATE ivr_schedules SET name=$3, time_zone=$4, ranges=$5, updated_at=$6
		WHERE tenant_id=$1 AND id=$2`, tenantID.String(), rec.ID, rec.Name, rec.Schedule.Zone(), ranges, rec.UpdatedAt)
	return affectedOne(tag.RowsAffected(), err, "update schedule")
}

func (s *ScheduleStore) SetOverride(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID, override domain.ScheduleOverride, until, at time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE ivr_schedules SET override=$3, override_until=$4, updated_at=$5
		WHERE tenant_id=$1 AND id=$2`, tenantID.String(), id, string(override), nullableTime(until), at)
	return affectedOne(tag.RowsAffected(), err, "set schedule override")
}

func (s *ScheduleStore) ClearOverride(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID, at time.Time) error {
	return s.SetOverride(ctx, tx, tenantID, id, domain.OverrideNone, time.Time{}, at)
}

func (s *ScheduleStore) Delete(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM ivr_schedules WHERE tenant_id=$1 AND id=$2`, tenantID.String(), id)
	return affectedOne(tag.RowsAffected(), err, "delete schedule")
}

// scanSchedule reads scheduleColumns and restores the domain value, so a
// row the domain would refuse (a zone the zone database no longer knows,
// an inconsistent override) is an error, never a silently wrong schedule.
func scanSchedule(row pgx.Row) (ports.ScheduleRecord, error) {
	var (
		rec       ports.ScheduleRecord
		zone      string
		rangesRaw []byte
		override  string
		until     *time.Time
	)
	if err := row.Scan(&rec.ID, &rec.Name, &zone, &rangesRaw, &override, &until, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
		return ports.ScheduleRecord{}, err
	}
	ranges, err := decodeRanges(rangesRaw)
	if err != nil {
		return ports.ScheduleRecord{}, fmt.Errorf("schedule %s ranges: %w", rec.ID, err)
	}
	var end time.Time
	if until != nil {
		end = *until
	}
	rec.Schedule, err = domain.RestoreSchedule(zone, ranges, domain.ScheduleOverride(override), end)
	if err != nil {
		return ports.ScheduleRecord{}, fmt.Errorf("restore schedule %s: %w", rec.ID, err)
	}
	return rec, nil
}

func nullableTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func affectedOne(rows int64, err error, what string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if rows == 0 {
		return ports.ErrNotFound
	}
	return nil
}
