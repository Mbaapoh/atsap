package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// QueueStore persists queues and their members (pbx-queues design D3) in
// FORCE RLS tables: every statement runs on the caller's tenant-scoped
// transaction and also filters on tenant_id.
type QueueStore struct{}

// NewQueueStore returns the store.
func NewQueueStore() *QueueStore { return &QueueStore{} }

var (
	_ ports.QueueStore       = (*QueueStore)(nil)
	_ ports.AgentMemberships = (*QueueStore)(nil)
)

// destinationDoc is a flow destination as stored in a JSONB column.
type destinationDoc struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref,omitempty"`
}

func encodeDestination(d *domain.FlowDestination) ([]byte, error) {
	if d == nil {
		return nil, nil
	}
	b, err := json.Marshal(destinationDoc{Kind: string(d.Kind), Ref: d.Ref})
	if err != nil {
		return nil, fmt.Errorf("encode destination: %w", err)
	}
	return b, nil
}

func decodeDestination(b []byte) (*domain.FlowDestination, error) {
	if b == nil {
		return nil, nil
	}
	var doc destinationDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("decode destination: %w", err)
	}
	return &domain.FlowDestination{Kind: domain.FlowDestinationKind(doc.Kind), Ref: doc.Ref}, nil
}

// queueParams are the settings columns in queueSettingsColumns order.
func queueParams(c domain.QueueConfig) ([]any, error) {
	overflow, err := encodeDestination(c.Overflow)
	if err != nil {
		return nil, err
	}
	noAgents, err := encodeDestination(c.NoAgents)
	if err != nil {
		return nil, err
	}
	full, err := encodeDestination(c.Full)
	if err != nil {
		return nil, err
	}
	return []any{
		nullable(c.Number), c.Name, string(c.Strategy), c.Weight, c.RingSeconds, c.RetrySeconds, c.RingInUse,
		c.AutopauseAfterMissed, c.WrapUpSeconds, c.MaxWaitSeconds, c.MaxWaiting, string(c.JoinWhen),
		string(c.LeaveWhen), c.LeaveGraceSeconds, overflow, noAgents, full, nullable(c.JoinPrompt),
		string(c.AnnounceMode), c.AnnounceFirstSeconds, c.AnnounceEverySeconds, nullable(c.PeriodicPrompt),
		c.PeriodicEverySeconds, nullable(c.AgentAnnouncePrompt), c.SLThresholdSeconds, c.ShortAbandonSeconds, c.Enabled,
	}, nil
}

// queueSettingColumns are the settings columns in queueParams order.
var queueSettingColumns = []string{
	"number", "name", "strategy", "weight", "ring_seconds", "retry_seconds", "ring_in_use",
	"autopause_after_missed", "wrapup_seconds", "max_wait_seconds", "max_waiting", "join_when",
	"leave_when", "leave_grace_seconds", "overflow_destination", "no_agents_destination", "full_destination", "join_prompt",
	"announce_mode", "announce_first_seconds", "announce_every_seconds", "periodic_prompt",
	"periodic_every_seconds", "agent_announce_prompt", "sl_threshold_seconds", "short_abandon_seconds", "enabled",
}

var (
	queueSettingsColumns = strings.Join(queueSettingColumns, ", ")
	selectQueue          = `SELECT q.id::text, ` + queueSettingsColumns + `, q.version,
	(SELECT count(*) FROM queue_members m WHERE m.tenant_id = q.tenant_id AND m.queue_id = q.id)
	FROM queues q`
)

// CreateQueue inserts the queue at version 1.
func (s *QueueStore) CreateQueue(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, q ports.QueueRecord) error {
	params, err := queueParams(q.Config)
	if err != nil {
		return err
	}
	placeholders := ""
	for i := range queueSettingColumns {
		placeholders += ", $" + strconv.Itoa(i+3)
	}
	args := append([]any{q.ID.String(), tenantID.String()}, params...)
	_, err = tx.Exec(ctx, `INSERT INTO queues (id, tenant_id, `+queueSettingsColumns+`)
		VALUES ($1, $2`+placeholders+`)`, args...)
	if taken := queueTaken(err, q.Config); taken != nil {
		return taken
	}
	if err != nil {
		return fmt.Errorf("create queue: %w", err)
	}
	return nil
}

// queueTaken maps a unique violation on the name or number to a
// *QueueTakenError naming the value; nil for anything else.
func queueTaken(err error, c domain.QueueConfig) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return nil
	}
	switch pgErr.ConstraintName {
	case "queues_tenant_name_key":
		return &ports.QueueTakenError{Err: ports.ErrQueueNameTaken, Value: c.Name}
	case "queues_tenant_number_key":
		return &ports.QueueTakenError{Err: ports.ErrQueueNumberTaken, Value: c.Number}
	}
	return nil
}

func (s *QueueStore) GetQueue(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ports.QueueRecord, error) {
	return getQueue(ctx, tx, tenantID, id, "")
}

func (s *QueueStore) GetQueueForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ports.QueueRecord, error) {
	return getQueue(ctx, tx, tenantID, id, " FOR UPDATE OF q")
}

// GetQueueForKeyShare holds a key-share lock: a publish or a queue naming
// this one as a destination keeps a concurrent delete waiting until it
// commits; a plain UPDATE of the queue's settings is not blocked.
func (s *QueueStore) GetQueueForKeyShare(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ports.QueueRecord, error) {
	return getQueue(ctx, tx, tenantID, id, " FOR KEY SHARE OF q")
}

func getQueue(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID, lock string) (ports.QueueRecord, error) {
	row := tx.QueryRow(ctx, selectQueue+` WHERE q.tenant_id = $1 AND q.id = $2`+lock, tenantID.String(), id.String())
	q, err := scanQueue(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.QueueRecord{}, ports.ErrQueueNotFound
	}
	if err != nil {
		return ports.QueueRecord{}, fmt.Errorf("get queue: %w", err)
	}
	return q, nil
}

// LockQueueCount serializes the tenant's queue creates on the 200-queue
// count (ports.QueueStore).
func (s *QueueStore) LockQueueCount(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('pbx.queues:' || $1, 0))`, tenantID.String()); err != nil {
		return fmt.Errorf("lock queue count: %w", err)
	}
	return nil
}

func (s *QueueStore) ListQueues(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) ([]ports.QueueRecord, error) {
	rows, err := tx.Query(ctx, selectQueue+` WHERE q.tenant_id = $1 ORDER BY q.name`, tenantID.String())
	if err != nil {
		return nil, fmt.Errorf("list queues: %w", err)
	}
	defer rows.Close()
	var out []ports.QueueRecord
	for rows.Next() {
		q, err := scanQueue(rows)
		if err != nil {
			return nil, fmt.Errorf("list queues: %w", err)
		}
		out = append(out, q)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list queues: %w", err)
	}
	return out, nil
}

func scanQueue(row pgx.Row) (ports.QueueRecord, error) {
	var (
		q                                         ports.QueueRecord
		id, strategy, joinWhen, leaveWhen, mode   string
		number, joinPrompt, periodic, agentPrompt *string
		overflow, noAgents, full                  []byte
		members                                   int64
	)
	c := &q.Config
	if err := row.Scan(&id, &number, &c.Name, &strategy, &c.Weight, &c.RingSeconds, &c.RetrySeconds, &c.RingInUse,
		&c.AutopauseAfterMissed, &c.WrapUpSeconds, &c.MaxWaitSeconds, &c.MaxWaiting, &joinWhen,
		&leaveWhen, &c.LeaveGraceSeconds, &overflow, &noAgents, &full, &joinPrompt,
		&mode, &c.AnnounceFirstSeconds, &c.AnnounceEverySeconds, &periodic,
		&c.PeriodicEverySeconds, &agentPrompt, &c.SLThresholdSeconds, &c.ShortAbandonSeconds, &c.Enabled,
		&q.Version, &members); err != nil {
		return ports.QueueRecord{}, err
	}
	parsed, err := uuid.Parse(id)
	if err != nil {
		return ports.QueueRecord{}, err
	}
	q.ID, q.MemberCount = parsed, int(members)
	c.Strategy, c.JoinWhen, c.LeaveWhen, c.AnnounceMode =
		domain.QueueStrategy(strategy), domain.QueueJoinWhen(joinWhen), domain.QueueLeaveWhen(leaveWhen), domain.QueueAnnounceMode(mode)
	c.Number, c.JoinPrompt, c.PeriodicPrompt, c.AgentAnnouncePrompt = deref(number), deref(joinPrompt), deref(periodic), deref(agentPrompt)
	if c.Overflow, err = decodeDestination(overflow); err != nil {
		return ports.QueueRecord{}, err
	}
	if c.NoAgents, err = decodeDestination(noAgents); err != nil {
		return ports.QueueRecord{}, err
	}
	if c.Full, err = decodeDestination(full); err != nil {
		return ports.QueueRecord{}, err
	}
	return q, nil
}

// UpdateQueue replaces the settings under the optimistic version. Zero
// rows is ErrQueueStale when the queue is still visible, ErrNotFound when
// it is not.
func (s *QueueStore) UpdateQueue(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID, cfg domain.QueueConfig, expected int64) (int64, error) {
	params, err := queueParams(cfg)
	if err != nil {
		return 0, err
	}
	set := ""
	for i, col := range queueSettingColumns {
		set += col + " = $" + strconv.Itoa(i+4) + ", "
	}
	args := append([]any{tenantID.String(), id.String(), expected}, params...)
	var version int64
	err = tx.QueryRow(ctx, `UPDATE queues SET `+set+`version = version + 1, updated_at = NOW()
		WHERE tenant_id = $1 AND id = $2 AND version = $3 RETURNING version`, args...).Scan(&version)
	if taken := queueTaken(err, cfg); taken != nil {
		return 0, taken
	}
	if errors.Is(err, pgx.ErrNoRows) {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM queues WHERE tenant_id = $1 AND id = $2)`,
			tenantID.String(), id.String()).Scan(&exists); err != nil {
			return 0, fmt.Errorf("update queue: %w", err)
		}
		if !exists {
			return 0, ports.ErrQueueNotFound
		}
		return 0, ports.ErrQueueStale
	}
	if err != nil {
		return 0, fmt.Errorf("update queue: %w", err)
	}
	return version, nil
}

func (s *QueueStore) DeleteQueue(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM queues WHERE tenant_id = $1 AND id = $2`, tenantID.String(), id.String())
	if err != nil {
		return fmt.Errorf("delete queue: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ports.ErrQueueNotFound
	}
	return nil
}

// memberErr maps a member write's constraint violations to the port's
// refusals; nil when err is nil.
func memberErr(err error, m ports.QueueMemberRecord, op string) error {
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "queue_members_position_key":
		return &ports.QueuePositionTakenError{Position: m.Position}
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		return ports.ErrQueueMemberExists
	case isForeignKeyViolation(err):
		// The queue or the agent profile is not the tenant's (INV-10).
		return fmt.Errorf("%s: %w", op, ports.ErrNotFound)
	default:
		return fmt.Errorf("%s: %w", op, err)
	}
}

func (s *QueueStore) AddMember(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID, m ports.QueueMemberRecord) error {
	_, err := tx.Exec(ctx, `INSERT INTO queue_members (tenant_id, queue_id, principal_id, penalty, position, enabled)
		VALUES ($1, $2, $3, $4, $5, $6)`, tenantID.String(), queueID.String(), m.PrincipalID.String(), m.Penalty, m.Position, m.Enabled)
	return memberErr(err, m, "add queue member")
}

func (s *QueueStore) UpdateMember(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID, m ports.QueueMemberRecord) error {
	tag, err := tx.Exec(ctx, `UPDATE queue_members SET penalty = $4, position = $5, enabled = $6
		WHERE tenant_id = $1 AND queue_id = $2 AND principal_id = $3`,
		tenantID.String(), queueID.String(), m.PrincipalID.String(), m.Penalty, m.Position, m.Enabled)
	if err := memberErr(err, m, "update queue member"); err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ports.ErrQueueMemberNotFound
	}
	return nil
}

func (s *QueueStore) RemoveMember(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID, principal shareddomain.PrincipalID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM queue_members WHERE tenant_id = $1 AND queue_id = $2 AND principal_id = $3`,
		tenantID.String(), queueID.String(), principal.String())
	if err != nil {
		return fmt.Errorf("remove queue member: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ports.ErrQueueMemberNotFound
	}
	return nil
}

const selectMember = `SELECT principal_id::text, position, penalty, enabled FROM queue_members`

func scanMember(row pgx.Row) (ports.QueueMemberRecord, error) {
	var (
		m         ports.QueueMemberRecord
		principal string
	)
	if err := row.Scan(&principal, &m.Position, &m.Penalty, &m.Enabled); err != nil {
		return ports.QueueMemberRecord{}, err
	}
	id, err := shareddomain.ParsePrincipalID(principal)
	if err != nil {
		return ports.QueueMemberRecord{}, err
	}
	m.PrincipalID = id
	return m, nil
}

func (s *QueueStore) GetMember(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID, principal shareddomain.PrincipalID) (ports.QueueMemberRecord, error) {
	m, err := scanMember(tx.QueryRow(ctx, selectMember+` WHERE tenant_id = $1 AND queue_id = $2 AND principal_id = $3`,
		tenantID.String(), queueID.String(), principal.String()))
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.QueueMemberRecord{}, ports.ErrQueueMemberNotFound
	}
	if err != nil {
		return ports.QueueMemberRecord{}, fmt.Errorf("get queue member: %w", err)
	}
	return m, nil
}

func (s *QueueStore) ListMembers(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID) ([]ports.QueueMemberRecord, error) {
	rows, err := tx.Query(ctx, selectMember+` WHERE tenant_id = $1 AND queue_id = $2 ORDER BY position`,
		tenantID.String(), queueID.String())
	if err != nil {
		return nil, fmt.Errorf("list queue members: %w", err)
	}
	defer rows.Close()
	var out []ports.QueueMemberRecord
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, fmt.Errorf("list queue members: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list queue members: %w", err)
	}
	return out, nil
}

// WaitingCallers counts the queue's open (non-terminal) entries.
func (s *QueueStore) WaitingCallers(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID) (int, error) {
	var n int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM queue_entries
		WHERE tenant_id = $1 AND queue_id = $2 AND status IN ('waiting', 'offered', 'connected')`,
		tenantID.String(), queueID).Scan(&n); err != nil {
		return 0, fmt.Errorf("waiting callers: %w", err)
	}
	return n, nil
}

// MemberQueues names, ordered, every queue the principal is a member of,
// enabled or not: a disabled membership still makes the person an agent
// of the queue (it only stops offers), so it counts for login and wakes
// the queue's dispatcher harmlessly.
func (s *QueueStore) MemberQueues(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT queue_id::text FROM queue_members WHERE tenant_id = $1 AND principal_id = $2 ORDER BY queue_id`,
		tenantID.String(), principal.String())
	if err != nil {
		return nil, fmt.Errorf("member queues: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("member queues: %w", err)
	}
	return out, nil
}

var _ ports.AgentQueueReader = (*QueueStore)(nil)

// AgentQueues lists, by name, every queue the principal is a member of,
// with the callers waiting in each and whether the membership is enabled
// (GetMyAgentResponse.queues).
func (s *QueueStore) AgentQueues(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID) ([]ports.AgentQueueView, error) {
	rows, err := tx.Query(ctx, `SELECT q.id, q.name, m.enabled FROM queue_members m
		JOIN queues q ON q.tenant_id = m.tenant_id AND q.id = m.queue_id
		WHERE m.tenant_id = $1 AND m.principal_id = $2 ORDER BY q.name, q.id`,
		tenantID.String(), principal.String())
	if err != nil {
		return nil, fmt.Errorf("agent queues: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ports.AgentQueueView, error) {
		var v ports.AgentQueueView
		return v, r.Scan(&v.QueueID, &v.Name, &v.Enabled)
	})
	if err != nil {
		return nil, fmt.Errorf("agent queues: %w", err)
	}
	for i := range out {
		if out[i].Waiting, err = s.WaitingCallers(ctx, tx, tenantID, out[i].QueueID); err != nil {
			return nil, err
		}
	}
	return out, nil
}
