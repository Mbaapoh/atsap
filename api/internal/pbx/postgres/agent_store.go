package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// AgentStore persists agent profiles, reason codes and agent settings
// (pbx-queues design D1, D2) in FORCE RLS tables: every statement runs on
// the caller's tenant-scoped transaction and also filters on tenant_id.
type AgentStore struct{}

// NewAgentStore returns the store.
func NewAgentStore() *AgentStore { return &AgentStore{} }

var (
	_ ports.AgentStore = (*AgentStore)(nil)
	_ ports.AcdWaker   = (*AgentStore)(nil)
)

// seededReasonCodes are the five tenant codes of the LLD-03 §3.1.1
// catalogue, with their default phone digits; BREAK is the default.
var seededReasonCodes = []ports.ReasonCode{
	{Code: "BREAK", Label: "Break", PhoneDigits: "1", IsDefault: true, Enabled: true},
	{Code: "LUNCH", Label: "Lunch", PhoneDigits: "2", Enabled: true},
	{Code: "MEETING", Label: "Meeting", PhoneDigits: "3", Enabled: true},
	{Code: "TRAINING", Label: "Training", PhoneDigits: "4", Enabled: true},
	{Code: "ADMIN", Label: "Admin", PhoneDigits: "5", Enabled: true},
}

// EnsureAgent creates a LoggedOut profile. The composite key to principals
// refuses another tenant's principal, reported as not found.
func (s *AgentStore) EnsureAgent(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID) error {
	_, err := tx.Exec(ctx, `INSERT INTO agents (tenant_id, principal_id) VALUES ($1, $2)
		ON CONFLICT (tenant_id, principal_id) DO NOTHING`, tenantID.String(), principal.String())
	if isForeignKeyViolation(err) {
		return fmt.Errorf("agent principal: %w", ports.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("ensure agent: %w", err)
	}
	return nil
}

const agentColumns = `principal_id::text, state, COALESCE(reason_code, ''), COALESCE(extension_id::text, ''),
	COALESCE(pending_state, ''), COALESCE(pending_reason, ''), reservation_id, COALESCE(reserved_kind, ''),
	COALESCE(reserved_ref::text, ''), reserved_until, missed_in_row, calls_since_login,
	logged_in_at, last_call_ended_at, wrapup_until, state_since, version`

func (s *AgentStore) GetAgent(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID) (ports.AgentRecord, error) {
	return getAgent(ctx, tx, tenantID, principal, "")
}

func (s *AgentStore) GetAgentForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID) (ports.AgentRecord, error) {
	return getAgent(ctx, tx, tenantID, principal, " FOR UPDATE")
}

func getAgent(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID, lock string) (ports.AgentRecord, error) {
	row := tx.QueryRow(ctx, `SELECT `+agentColumns+` FROM agents WHERE tenant_id = $1 AND principal_id = $2`+lock,
		tenantID.String(), principal.String())
	rec, err := scanAgent(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.AgentRecord{}, fmt.Errorf("agent: %w", ports.ErrNotFound)
	}
	if err != nil {
		return ports.AgentRecord{}, fmt.Errorf("get agent: %w", err)
	}
	return rec, nil
}

func scanAgent(row pgx.Row) (ports.AgentRecord, error) {
	var (
		rec                                        ports.AgentRecord
		principal, state, pending                  string
		reservation                                *uuid.UUID
		reservedUntil, loggedIn, lastEnded, wrapUp *time.Time
		missed, calls                              int
	)
	a := &rec.Agent
	if err := row.Scan(&principal, &state, &a.Reason, &a.ExtensionID, &pending, &a.PendingReason, &reservation,
		&a.ReservedKind, &a.ReservedRef, &reservedUntil, &missed, &calls, &loggedIn, &lastEnded, &wrapUp,
		&rec.StateSince, &rec.Version); err != nil {
		return ports.AgentRecord{}, err
	}
	id, err := shareddomain.ParsePrincipalID(principal)
	if err != nil {
		return ports.AgentRecord{}, err
	}
	rec.PrincipalID = id
	a.State, a.PendingState = domain.AgentState(state), domain.AgentState(pending)
	a.MissedInRow, a.CallsSinceLogin = missed, calls
	a.ReservedUntil, a.LoggedInAt, a.LastCallEndedAt, a.WrapUpUntil =
		timeOrZero(reservedUntil), timeOrZero(loggedIn), timeOrZero(lastEnded), timeOrZero(wrapUp)
	if reservation != nil {
		rec.ReservationID = *reservation
	}
	return rec, nil
}

// SaveAgent writes the state machine's snapshot under the optimistic
// version. The reservation id is kept only in Reserved and Busy, and the
// deadline only in Reserved, so a caller cannot leave a stale one behind.
func (s *AgentStore) SaveAgent(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, rec ports.AgentRecord) (int64, error) {
	a := rec.Agent
	var reservation *uuid.UUID
	if (a.State == domain.AgentReserved || a.State == domain.AgentBusy) && rec.ReservationID != uuid.Nil {
		reservation = &rec.ReservationID
	}
	reservedUntil := time.Time{}
	if a.State == domain.AgentReserved {
		reservedUntil = a.ReservedUntil
	}
	var version int64
	err := tx.QueryRow(ctx, `UPDATE agents SET
			state = $4::varchar, reason_code = NULLIF($5, ''), extension_id = NULLIF($6, '')::uuid,
			pending_state = NULLIF($7, ''), pending_reason = NULLIF($8, ''),
			reservation_id = $9, reserved_kind = NULLIF($10, ''), reserved_ref = NULLIF($11, '')::uuid,
			reserved_until = $12, missed_in_row = $13, calls_since_login = $14,
			logged_in_at = $15, last_call_ended_at = $16, wrapup_until = $17,
			state_since = CASE WHEN state <> $4::varchar THEN NOW() ELSE state_since END,
			version = version + 1
		WHERE tenant_id = $1 AND principal_id = $2 AND version = $3
		RETURNING version`,
		tenantID.String(), rec.PrincipalID.String(), rec.Version,
		string(a.State), a.Reason, a.ExtensionID, string(a.PendingState), a.PendingReason,
		reservation, a.ReservedKind, a.ReservedRef, nullableTime(reservedUntil), a.MissedInRow, a.CallsSinceLogin,
		nullableTime(a.LoggedInAt), nullableTime(a.LastCallEndedAt), nullableTime(a.WrapUpUntil),
	).Scan(&version)
	switch {
	case err == nil:
		return version, nil
	case isUniqueViolation(err):
		return 0, fmt.Errorf("agent extension: %w", ports.ErrAgentExtensionTaken)
	case isForeignKeyViolation(err):
		return 0, fmt.Errorf("agent extension: %w", ports.ErrNotFound)
	case isInvalidText(err):
		return 0, fmt.Errorf("agent ids: %w", ports.ErrInvalidInput)
	case !errors.Is(err, pgx.ErrNoRows):
		return 0, fmt.Errorf("save agent: %w", err)
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agents WHERE tenant_id = $1 AND principal_id = $2)`,
		tenantID.String(), rec.PrincipalID.String()).Scan(&exists); err != nil {
		return 0, fmt.Errorf("save agent: %w", err)
	}
	if exists {
		return 0, fmt.Errorf("agent version %d: %w", rec.Version, ports.ErrAgentStale)
	}
	return 0, fmt.Errorf("agent: %w", ports.ErrNotFound)
}

func (s *AgentStore) AgentAtExtension(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, extensionID string) (shareddomain.PrincipalID, bool, error) {
	var raw string
	err := tx.QueryRow(ctx, `SELECT principal_id::text FROM agents WHERE tenant_id = $1 AND extension_id = $2::uuid`,
		tenantID.String(), extensionID).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return shareddomain.PrincipalID{}, false, nil
	}
	if isInvalidText(err) {
		return shareddomain.PrincipalID{}, false, fmt.Errorf("extension id: %w", ports.ErrInvalidInput)
	}
	if err != nil {
		return shareddomain.PrincipalID{}, false, fmt.Errorf("agent at extension: %w", err)
	}
	id, err := shareddomain.ParsePrincipalID(raw)
	if err != nil {
		return shareddomain.PrincipalID{}, false, err
	}
	return id, true, nil
}

// Reserve is the LLD-03 §3.1.1 reservation SQL, unchanged: no FOR UPDATE;
// a concurrent reservation waits on the row lock, re-evaluates the WHERE
// and matches zero rows.
func (s *AgentStore) Reserve(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID, r ports.AgentReservation) (int64, bool, error) {
	var version int64
	err := tx.QueryRow(ctx, `UPDATE agents
		   SET state = 'Reserved', reservation_id = $3, reserved_kind = $4, reserved_ref = $5,
		       reserved_until = NOW() + make_interval(secs => $6), state_since = NOW(), version = version + 1
		 WHERE tenant_id = $1 AND principal_id = $2
		   AND state = 'Ready' AND pending_state IS NULL
		RETURNING version`,
		tenantID.String(), principal.String(), r.ID, r.Kind, r.Ref, r.TTL.Seconds()).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("reserve agent: %w", err)
	}
	return version, true, nil
}

// Release undoes a reservation that is still the agent's own. A pending
// request stored while Reserved wins over Ready, as the state machine's
// settle does: pending NotReady takes its reason, pending LoggedOut frees
// the extension and resets the session counters.
func (s *AgentStore) Release(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID, reservationID uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE agents SET
			state = COALESCE(pending_state, 'Ready'),
			reason_code = CASE WHEN pending_state = 'NotReady' THEN pending_reason END,
			extension_id = CASE WHEN pending_state = 'LoggedOut' THEN NULL ELSE extension_id END,
			logged_in_at = CASE WHEN pending_state = 'LoggedOut' THEN NULL ELSE logged_in_at END,
			last_call_ended_at = CASE WHEN pending_state = 'LoggedOut' THEN NULL ELSE last_call_ended_at END,
			missed_in_row = CASE WHEN pending_state = 'LoggedOut' THEN 0 ELSE missed_in_row END,
			calls_since_login = CASE WHEN pending_state = 'LoggedOut' THEN 0 ELSE calls_since_login END,
			pending_state = NULL, pending_reason = NULL,
			reservation_id = NULL, reserved_kind = NULL, reserved_ref = NULL, reserved_until = NULL,
			state_since = NOW(), version = version + 1
		WHERE tenant_id = $1 AND principal_id = $2 AND state = 'Reserved' AND reservation_id = $3`,
		tenantID.String(), principal.String(), reservationID)
	if err != nil {
		return false, fmt.Errorf("release agent: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// NotifyAcdWake queues one acd_wake notification per queue; Postgres
// delivers them when tx commits, and drops them if it rolls back.
func (s *AgentStore) NotifyAcdWake(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queues []string) error {
	for _, q := range queues {
		if _, err := tx.Exec(ctx, `SELECT pg_notify('acd_wake', $1)`, tenantID.String()+":"+q); err != nil {
			return fmt.Errorf("notify acd_wake: %w", err)
		}
	}
	return nil
}

// --- reason codes and settings -------------------------------------

func (s *AgentStore) SeedAgentDefaults(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) error {
	for _, rc := range seededReasonCodes {
		if _, err := tx.Exec(ctx, `INSERT INTO agent_reason_codes (tenant_id, code, label, phone_digits, is_default, enabled)
			VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`,
			tenantID.String(), rc.Code, rc.Label, rc.PhoneDigits, rc.IsDefault, rc.Enabled); err != nil {
			return fmt.Errorf("seed reason code %s: %w", rc.Code, err)
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO tenant_agent_settings (tenant_id) VALUES ($1) ON CONFLICT DO NOTHING`,
		tenantID.String()); err != nil {
		return fmt.Errorf("seed agent settings: %w", err)
	}
	return nil
}

func (s *AgentStore) ListReasonCodes(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) ([]ports.ReasonCode, error) {
	rows, err := tx.Query(ctx, `SELECT code, label, COALESCE(phone_digits, ''), productive, COALESCE(alert_after_minutes, 0), is_default, enabled
		FROM agent_reason_codes WHERE tenant_id = $1 ORDER BY code`, tenantID.String())
	if err != nil {
		return nil, fmt.Errorf("list reason codes: %w", err)
	}
	defer rows.Close()
	var out []ports.ReasonCode
	for rows.Next() {
		var rc ports.ReasonCode
		if err := rows.Scan(&rc.Code, &rc.Label, &rc.PhoneDigits, &rc.Productive, &rc.AlertAfterMinutes, &rc.IsDefault, &rc.Enabled); err != nil {
			return nil, fmt.Errorf("scan reason code: %w", err)
		}
		out = append(out, rc)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list reason codes: %w", err)
	}
	return out, nil
}

// UpsertReasonCode creates or replaces a code. A new default takes the
// flag from the previous one, so the tenant always has at most one.
func (s *AgentStore) UpsertReasonCode(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, rc ports.ReasonCode) error {
	if rc.IsDefault {
		if _, err := tx.Exec(ctx, `UPDATE agent_reason_codes SET is_default = FALSE
			WHERE tenant_id = $1 AND is_default AND code <> $2`, tenantID.String(), rc.Code); err != nil {
			return fmt.Errorf("clear default reason code: %w", err)
		}
	}
	var alert *int
	if rc.AlertAfterMinutes != 0 {
		alert = &rc.AlertAfterMinutes
	}
	_, err := tx.Exec(ctx, `INSERT INTO agent_reason_codes (tenant_id, code, label, phone_digits, productive, alert_after_minutes, is_default, enabled)
		VALUES ($1, $2, $3, NULLIF($4, ''), $5, $6, $7, $8)
		ON CONFLICT (tenant_id, code) DO UPDATE SET
			label = EXCLUDED.label, phone_digits = EXCLUDED.phone_digits, productive = EXCLUDED.productive,
			alert_after_minutes = EXCLUDED.alert_after_minutes, is_default = EXCLUDED.is_default, enabled = EXCLUDED.enabled`,
		tenantID.String(), rc.Code, rc.Label, rc.PhoneDigits, rc.Productive, alert, rc.IsDefault, rc.Enabled)
	if isUniqueViolation(err) {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.ConstraintName == "agent_reason_codes_one_default" {
			return fmt.Errorf("reason code %s: %w", rc.Code, ports.ErrReasonDefaultConflict)
		}
		return fmt.Errorf("reason code %s digits %s: %w", rc.Code, rc.PhoneDigits, ports.ErrReasonDigitsTaken)
	}
	if isCheckViolation(err) {
		return fmt.Errorf("reason code %s: %w", rc.Code, ports.ErrInvalidInput)
	}
	if err != nil {
		return fmt.Errorf("upsert reason code: %w", err)
	}
	return nil
}

func (s *AgentStore) DisableReasonCode(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, code string) error {
	tag, err := tx.Exec(ctx, `UPDATE agent_reason_codes SET enabled = FALSE, is_default = FALSE WHERE tenant_id = $1 AND code = $2`,
		tenantID.String(), code)
	if err != nil {
		return fmt.Errorf("disable reason code: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("reason code %s: %w", code, ports.ErrNotFound)
	}
	return nil
}

func (s *AgentStore) GetAgentSettings(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) (ports.AgentSettings, error) {
	var login string
	var grace int
	err := tx.QueryRow(ctx, `SELECT login_state, offline_grace_seconds FROM tenant_agent_settings WHERE tenant_id = $1`,
		tenantID.String()).Scan(&login, &grace)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.DefaultAgentSettings, nil
	}
	if err != nil {
		return ports.AgentSettings{}, fmt.Errorf("get agent settings: %w", err)
	}
	return ports.AgentSettings{LoginNotReady: login == "not_ready", OfflineGraceSeconds: grace}, nil
}

func (s *AgentStore) UpdateAgentSettings(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, set ports.AgentSettings) error {
	login := "ready"
	if set.LoginNotReady {
		login = "not_ready"
	}
	_, err := tx.Exec(ctx, `INSERT INTO tenant_agent_settings (tenant_id, login_state, offline_grace_seconds) VALUES ($1, $2, $3)
		ON CONFLICT (tenant_id) DO UPDATE SET login_state = EXCLUDED.login_state, offline_grace_seconds = EXCLUDED.offline_grace_seconds`,
		tenantID.String(), login, set.OfflineGraceSeconds)
	if isCheckViolation(err) {
		return fmt.Errorf("agent settings: %w", ports.ErrInvalidInput)
	}
	if err != nil {
		return fmt.Errorf("update agent settings: %w", err)
	}
	return nil
}

func timeOrZero(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func isInvalidText(err error) bool {
	var pgErr interface{ SQLState() string }
	return err != nil && errors.As(err, &pgErr) && pgErr.SQLState() == "22P02"
}

func isCheckViolation(err error) bool {
	var pgErr interface{ SQLState() string }
	return err != nil && errors.As(err, &pgErr) && pgErr.SQLState() == "23514"
}
