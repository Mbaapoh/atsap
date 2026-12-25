package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	"atsap-api/internal/pbx/postgres/flowdoc"
	shareddomain "atsap-api/internal/shared/domain"
)

// FlowStore persists IVR flows and their versions.
type FlowStore struct{}

// NewFlowStore returns the store.
func NewFlowStore() *FlowStore { return &FlowStore{} }

var _ ports.FlowStore = (*FlowStore)(nil)

func (s *FlowStore) Create(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, f domain.Flow, v domain.FlowVersion) error {
	_, err := tx.Exec(ctx, `INSERT INTO ivr_flows (id, tenant_id, number, name, active_version, created_at, updated_at)
		VALUES ($1,$2,$3,$4,1,$5,$5)`, f.ID.String(), tenantID.String(), f.Number, f.Name, f.CreatedAt)
	if err != nil {
		if isUniqueViolation(err) {
			return &ports.NumberTakenError{Number: f.Number, UsedBy: ports.NumberHeldByFlow}
		}
		return fmt.Errorf("create flow: %w", err)
	}
	if err := insertVersion(ctx, tx, tenantID, f.ID, v.Version, v.Graph, v1Form(v.Config), v.PublishedBy, v.PublishedAt); err != nil {
		return fmt.Errorf("create flow version: %w", err)
	}
	return nil
}

func (s *FlowStore) Get(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID) (domain.Flow, domain.FlowVersion, error) {
	return s.get(ctx, tx, tenantID, id, "")
}

// GetForUpdate reads the flow and locks its row until tx ends, so a
// delete's in-use check cannot race a publish entering it
// (pbx-ivr-flow-graph design D7): a publish holding the key-share lock makes
// it wait.
func (s *FlowStore) GetForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID) (domain.Flow, domain.FlowVersion, error) {
	return s.get(ctx, tx, tenantID, id, " FOR UPDATE")
}

// GetForKeyShare reads the flow and holds a key-share lock on its row
// until tx ends: publish validation takes it for every flow a revision
// enters, so a concurrent delete (FOR UPDATE, then DELETE) waits for the
// publish (design D7). KEY SHARE, not SHARE: the plain UPDATE a publish
// makes of its own row does not wait on it, so two publishes entering
// each other cannot deadlock.
func (s *FlowStore) GetForKeyShare(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID) (domain.Flow, domain.FlowVersion, error) {
	return s.get(ctx, tx, tenantID, id, " FOR KEY SHARE")
}

// LockNumber takes a transaction-scoped advisory lock keyed by tenant
// and number, the same pattern as Store.CountForCreate. A unique
// violation covers one table only; this lock serializes a flow create
// against an inbound-number create on the same number.
func (s *FlowStore) LockNumber(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, number string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('pbx.number:' || $1 || ':' || $2, 0))`,
		tenantID.String(), number); err != nil {
		return fmt.Errorf("lock number: %w", err)
	}
	return nil
}

func (s *FlowStore) get(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID, lock string) (domain.Flow, domain.FlowVersion, error) {
	var (
		f                   domain.Flow
		rawID, number, name string
		active              int
		created, updated    time.Time
	)
	err := tx.QueryRow(ctx, `SELECT id, number, name, active_version, created_at, updated_at
		FROM ivr_flows WHERE tenant_id=$1 AND id=$2`+lock, tenantID.String(), id.String()).
		Scan(&rawID, &number, &name, &active, &created, &updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return f, domain.FlowVersion{}, ports.ErrNotFound
	}
	if err != nil {
		return f, domain.FlowVersion{}, fmt.Errorf("get flow: %w", err)
	}
	f = domain.Flow{ID: id, TenantID: tenantID, Number: number, Name: name, ActiveVersion: active, CreatedAt: created, UpdatedAt: updated}
	v, err := s.version(ctx, tx, tenantID, id, active)
	return f, v, err
}

func (s *FlowStore) FindByNumber(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, number string) (domain.Flow, domain.FlowVersion, error) {
	var rawID string
	err := tx.QueryRow(ctx, `SELECT id FROM ivr_flows WHERE tenant_id=$1 AND number=$2`, tenantID.String(), number).Scan(&rawID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Flow{}, domain.FlowVersion{}, ports.ErrNotFound
	}
	if err != nil {
		return domain.Flow{}, domain.FlowVersion{}, fmt.Errorf("find flow: %w", err)
	}
	id, err := shareddomain.ParseFlowID(rawID)
	if err != nil {
		return domain.Flow{}, domain.FlowVersion{}, err
	}
	return s.Get(ctx, tx, tenantID, id)
}

// Revision loads one published revision by its version, whether or not it
// is active, so a call keeps the revision it started on (design D3). A
// version never published, or another tenant's flow, is not found.
func (s *FlowStore) Revision(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, flowID shareddomain.FlowID, version int) (domain.FlowVersion, error) {
	return s.version(ctx, tx, tenantID, flowID, version)
}

func (s *FlowStore) List(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) ([]ports.FlowView, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM ivr_flows WHERE tenant_id=$1 ORDER BY number`, tenantID.String())
	if err != nil {
		return nil, err
	}
	var ids []shareddomain.FlowID
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return nil, err
		}
		id, err := shareddomain.ParseFlowID(raw)
		if err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	out := make([]ports.FlowView, 0, len(ids))
	for _, id := range ids {
		f, v, err := s.Get(ctx, tx, tenantID, id)
		if err != nil {
			return nil, err
		}
		out = append(out, flowView(f, v))
	}
	return out, nil
}

func (s *FlowStore) Publish(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID, graph domain.FlowGraph, v1 *domain.FlowConfig, by shareddomain.PrincipalID, at time.Time) (int, error) {
	var next int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(version),0)+1 FROM ivr_flow_versions WHERE tenant_id=$1 AND flow_id=$2`,
		tenantID.String(), id.String()).Scan(&next); err != nil {
		return 0, err
	}
	if err := insertVersion(ctx, tx, tenantID, id, next, graph, v1, by, at); err != nil {
		return 0, fmt.Errorf("publish flow: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE ivr_flows SET active_version=$2, updated_at=$3 WHERE tenant_id=$1 AND id=$4`,
		tenantID.String(), next, at, id.String()); err != nil {
		return 0, err
	}
	return next, nil
}

// insertVersion writes a revision in the v2 form (design D5): the graph
// stored whole with schema_version 2. A revision published from a
// deprecated v1 request (v1 set) keeps its v1 columns too, so its config
// round-trips until the console publishes graphs (task 3.4). A graph
// publish (v1 nil) is graph-only (migration 0029): the v1 columns keep
// their defaults and the hours are NULL; it is never read from them.
func insertVersion(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, flowID shareddomain.FlowID, version int,
	graph domain.FlowGraph, v1 *domain.FlowConfig, by shareddomain.PrincipalID, at time.Time) error {
	doc, err := flowdoc.Encode(graph)
	if err != nil {
		return err
	}
	if v1 == nil {
		_, err = tx.Exec(ctx, `INSERT INTO ivr_flow_versions
			(tenant_id, flow_id, version, published_at, published_by, schema_version, graph)
			VALUES ($1,$2,$3,$4,$5,$6,$7)`,
			tenantID.String(), flowID.String(), version, at, by.String(), flowdoc.SchemaV2, doc)
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO ivr_flow_versions
		(tenant_id, flow_id, version, open_extension_id, closed_extension_id, business_start_minute, business_end_minute, prompt, menu, menu_timeout_seconds, no_input_extension_id, invalid_extension_id, published_at, published_by, schema_version, graph)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`,
		tenantID.String(), flowID.String(), version, nullableExtension(v1.OpenExtensionID), nullableExtension(v1.ClosedExtensionID),
		v1.BusinessStartMinute, v1.BusinessEndMinute, v1.Prompt, menuJSON(v1.Menu),
		v1.MenuTimeoutSeconds, nullableExtension(v1.NoInputExtensionID), nullableExtension(v1.InvalidExtensionID),
		at, by.String(), flowdoc.SchemaV2, doc)
	return err
}

// v1Form is a revision's v1 config to store beside its graph, or nil when
// it has none (a graph publish).
func v1Form(c domain.FlowConfig) *domain.FlowConfig {
	if !c.IsSet() {
		return nil
	}
	return &c
}

func (s *FlowStore) Rollback(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID, version int) error {
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM ivr_flow_versions WHERE tenant_id=$1 AND flow_id=$2 AND version=$3)`,
		tenantID.String(), id.String(), version).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ports.ErrNotFound
	}
	_, err := tx.Exec(ctx, `UPDATE ivr_flows SET active_version=$2, updated_at=NOW() WHERE tenant_id=$1 AND id=$3`,
		tenantID.String(), version, id.String())
	return err
}

func (s *FlowStore) Versions(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID) ([]ports.FlowVersionView, error) {
	rows, err := tx.Query(ctx, `SELECT `+flowVersionColumns+`
		FROM ivr_flow_versions WHERE tenant_id=$1 AND flow_id=$2 ORDER BY version DESC`, tenantID.String(), id.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ports.FlowVersionView
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *FlowStore) Delete(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM ivr_flows WHERE tenant_id=$1 AND id=$2`, tenantID.String(), id.String())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ports.ErrNotFound
	}
	return nil
}

func (s *FlowStore) ListHolidays(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) (map[string]string, error) {
	rows, err := tx.Query(ctx, `SELECT day::text, name FROM ivr_holidays WHERE tenant_id=$1 ORDER BY day`, tenantID.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var day, name string
		if err := rows.Scan(&day, &name); err != nil {
			return nil, err
		}
		out[day] = name
	}
	return out, rows.Err()
}

func (s *FlowStore) AddHoliday(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, day, name string) error {
	_, err := tx.Exec(ctx, `INSERT INTO ivr_holidays (tenant_id, day, name) VALUES ($1,$2,$3)
		ON CONFLICT (tenant_id, day) DO UPDATE SET name=EXCLUDED.name`, tenantID.String(), day, name)
	return err
}

func (s *FlowStore) DeleteHoliday(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, day string) error {
	_, err := tx.Exec(ctx, `DELETE FROM ivr_holidays WHERE tenant_id=$1 AND day=$2`, tenantID.String(), day)
	return err
}

func (s *FlowStore) IsHoliday(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, day string) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM ivr_holidays WHERE tenant_id=$1 AND day=$2)`, tenantID.String(), day).Scan(&exists)
	return exists, err
}

func (s *FlowStore) version(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID, version int) (domain.FlowVersion, error) {
	row := tx.QueryRow(ctx, `SELECT `+flowVersionColumns+`
		FROM ivr_flow_versions WHERE tenant_id=$1 AND flow_id=$2 AND version=$3`, tenantID.String(), id.String(), version)
	vv, err := scanVersion(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.FlowVersion{}, ports.ErrNotFound
		}
		return domain.FlowVersion{}, err
	}
	return domain.FlowVersion{FlowID: id, Version: vv.Version, Config: vv.Config, Graph: vv.Graph, PublishedAt: vv.PublishedAt, PublishedBy: vv.PublishedBy}, nil
}

// flowVersionColumns is the column list scanVersion reads, in scan order.
// Every query that feeds scanVersion selects exactly these columns.
const flowVersionColumns = `version, open_extension_id, closed_extension_id, business_start_minute, business_end_minute, prompt,
	menu, menu_timeout_seconds, no_input_extension_id, invalid_extension_id, published_at, published_by, schema_version, graph`

func scanVersion(row pgx.Row) (ports.FlowVersionView, error) {
	var (
		v                              ports.FlowVersionView
		open, closed, noInput, invalid *string
		menuRaw, graphRaw              []byte
		schemaVersion                  int
		start, end                     *int
	)
	if err := row.Scan(&v.Version, &open, &closed, &start, &end,
		&v.Config.Prompt, &menuRaw, &v.Config.MenuTimeoutSeconds, &noInput, &invalid,
		&v.PublishedAt, &v.PublishedBy, &schemaVersion, &graphRaw); err != nil {
		return v, err
	}
	if start == nil || end == nil {
		// A graph-only revision (migration 0029) has no v1 form.
		v.Config = domain.FlowConfig{}
		graph, err := flowdoc.Revision(schemaVersion, graphRaw, v.Config)
		if err != nil {
			return v, fmt.Errorf("flow revision %d: %w", v.Version, err)
		}
		v.Graph = graph
		return v, nil
	}
	v.Config.BusinessStartMinute, v.Config.BusinessEndMinute = *start, *end
	if open != nil {
		id, err := shareddomain.ParseExtensionID(*open)
		if err != nil {
			return v, err
		}
		v.Config.OpenExtensionID = &id
	}
	if closed != nil {
		id, err := shareddomain.ParseExtensionID(*closed)
		if err != nil {
			return v, err
		}
		v.Config.ClosedExtensionID = &id
	}
	if noInput != nil {
		id, err := shareddomain.ParseExtensionID(*noInput)
		if err != nil {
			return v, err
		}
		v.Config.NoInputExtensionID = &id
	}
	if invalid != nil {
		id, err := shareddomain.ParseExtensionID(*invalid)
		if err != nil {
			return v, err
		}
		v.Config.InvalidExtensionID = &id
	}
	v.Config.Menu = map[string]shareddomain.ExtensionID{}
	var raw map[string]string
	if len(menuRaw) > 0 {
		if err := json.Unmarshal(menuRaw, &raw); err != nil {
			return v, err
		}
	}
	for digit, id := range raw {
		ext, err := shareddomain.ParseExtensionID(id)
		if err != nil {
			return v, err
		}
		v.Config.Menu[digit] = ext
	}
	graph, err := flowdoc.Revision(schemaVersion, graphRaw, v.Config)
	if err != nil {
		return v, fmt.Errorf("flow revision %d: %w", v.Version, err)
	}
	v.Graph = graph
	return v, nil
}

func menuJSON(menu map[string]shareddomain.ExtensionID) []byte {
	raw := map[string]string{}
	for digit, ext := range menu {
		raw[digit] = ext.String()
	}
	b, _ := json.Marshal(raw)
	return b
}

func nullableExtension(id *shareddomain.ExtensionID) *string {
	if id == nil {
		return nil
	}
	v := id.String()
	return &v
}

func flowView(f domain.Flow, v domain.FlowVersion) ports.FlowView {
	return ports.FlowView{ID: f.ID, Number: f.Number, Name: f.Name, ActiveVersion: f.ActiveVersion, Config: v.Config, Graph: v.Graph}
}

// DecodeFlowGraph reads a graph written in the stored v2 document format,
// with the same refusals as a stored row. Integration tests use it to
// publish a graph written as its document.
func DecodeFlowGraph(raw []byte) (domain.FlowGraph, error) { return flowdoc.Decode(raw) }
