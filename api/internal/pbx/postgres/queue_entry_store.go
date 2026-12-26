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

// QueueEntryStore persists queue entries (pbx-queues design D5) in the
// FORCE RLS queue_entries table. Every change is one conditional UPDATE on
// the entry's current state, so racing dispatchers and outcomes cannot
// both move an entry; the loser gets ports.ErrQueueEntryMoved.
type QueueEntryStore struct{}

// NewQueueEntryStore returns the store.
func NewQueueEntryStore() *QueueEntryStore { return &QueueEntryStore{} }

var _ ports.QueueEntryStore = (*QueueEntryStore)(nil)

const entryColumns = `id, queue_id, call_id, status, priority, entered_at, caller_number, dialled_number,
	routing_hops, offer_id, offered_count, last_offer_at, last_offered_to::text[], agent_principal_id,
	connected_at, ended_at, COALESCE(end_reason, ''), overflow_destination, last_announced_at,
	last_periodic_at, version`

// JoinEntry inserts the waiting entry. A call with a live entry inserts
// nothing and leaves the transaction usable.
func (s *QueueEntryStore) JoinEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, e ports.QueueEntry) (ports.QueueEntry, error) {
	row := tx.QueryRow(ctx, `INSERT INTO queue_entries
			(id, tenant_id, queue_id, call_id, status, priority, caller_number, dialled_number, routing_hops)
		VALUES ($1, $2, $3, $4, 'waiting', $5, $6, $7, $8)
		ON CONFLICT (tenant_id, call_id) WHERE status IN ('waiting', 'offered', 'connected') DO NOTHING
		RETURNING `+entryColumns,
		e.ID, tenantID.String(), e.QueueID, e.CallID, e.Priority, e.CallerNumber, e.DialledNumber, e.RoutingHops)
	out, err := scanEntry(row)
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		return out, nil
	case errors.Is(err, pgx.ErrNoRows):
		// The live-call index matched: the conflict is absorbed, so the
		// caller's transaction stays usable for the overflow it decides.
		return ports.QueueEntry{}, ports.ErrQueueEntryLive
	case errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "queue_entries_live_call":
		return ports.QueueEntry{}, ports.ErrQueueEntryLive
	case isForeignKeyViolation(err):
		return ports.QueueEntry{}, ports.ErrQueueNotFound
	default:
		return ports.QueueEntry{}, fmt.Errorf("join queue entry: %w", err)
	}
}

// ClaimEntry offers a waiting entry.
func (s *QueueEntryStore) ClaimEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, entryID, offerID uuid.UUID, agents []shareddomain.PrincipalID) (ports.QueueEntry, error) {
	ids := make([]string, 0, len(agents))
	for _, a := range agents {
		ids = append(ids, a.String())
	}
	return moveEntry(ctx, tx, "claim", `UPDATE queue_entries SET status = 'offered', offer_id = $3,
			offered_count = offered_count + 1, last_offer_at = NOW(), last_offered_to = $4::uuid[], version = version + 1
		WHERE tenant_id = $1 AND id = $2 AND status = 'waiting'
		RETURNING `+entryColumns, tenantID.String(), entryID, offerID, ids)
}

// ConnectEntry connects the entry offered under offerID.
func (s *QueueEntryStore) ConnectEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, offerID uuid.UUID, agent shareddomain.PrincipalID) (ports.QueueEntry, error) {
	return moveEntry(ctx, tx, "connect", `UPDATE queue_entries SET status = 'connected', agent_principal_id = $3,
			connected_at = NOW(), version = version + 1
		WHERE tenant_id = $1 AND offer_id = $2 AND status = 'offered'
		RETURNING `+entryColumns, tenantID.String(), offerID, agent.String())
}

// ReturnEntry puts the entry offered under offerID back to waiting.
func (s *QueueEntryStore) ReturnEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, offerID uuid.UUID) (ports.QueueEntry, error) {
	return moveEntry(ctx, tx, "return", `UPDATE queue_entries SET status = 'waiting', offer_id = NULL, version = version + 1
		WHERE tenant_id = $1 AND offer_id = $2 AND status = 'offered'
		RETURNING `+entryColumns, tenantID.String(), offerID)
}

// UnconnectEntry puts the entry connected under offerID to agent back to
// waiting: the engine could not bridge them.
func (s *QueueEntryStore) UnconnectEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, offerID uuid.UUID, agent shareddomain.PrincipalID) (ports.QueueEntry, error) {
	return moveEntry(ctx, tx, "unconnect", `UPDATE queue_entries SET status = 'waiting', offer_id = NULL,
			agent_principal_id = NULL, connected_at = NULL, version = version + 1
		WHERE tenant_id = $1 AND offer_id = $2 AND status = 'connected' AND agent_principal_id = $3
		RETURNING `+entryColumns, tenantID.String(), offerID, agent.String())
}

// LockEntry reads one entry FOR UPDATE.
func (s *QueueEntryStore) LockEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, entryID uuid.UUID) (ports.QueueEntry, error) {
	out, err := scanEntry(tx.QueryRow(ctx, `SELECT `+entryColumns+` FROM queue_entries
		WHERE tenant_id = $1 AND id = $2 FOR UPDATE`, tenantID.String(), entryID))
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.QueueEntry{}, fmt.Errorf("queue entry: %w", ports.ErrNotFound)
	}
	if err != nil {
		return ports.QueueEntry{}, fmt.Errorf("lock queue entry: %w", err)
	}
	return out, nil
}

// LockEntryByOffer locks the entry whose ringing or connected offer is
// offerID.
func (s *QueueEntryStore) LockEntryByOffer(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, offerID uuid.UUID) (ports.QueueEntry, error) {
	return moveEntry(ctx, tx, "lock", `SELECT `+entryColumns+` FROM queue_entries
		WHERE tenant_id = $1 AND offer_id = $2 AND status IN ('offered', 'connected') FOR UPDATE`,
		tenantID.String(), offerID)
}

// closeFrom is the states each end may be reached from (LLD-03 §3.3.1
// item 4).
var closeFrom = map[domain.EntryStatus][]string{
	domain.EntryAbandoned:  {string(domain.EntryWaiting), string(domain.EntryOffered)},
	domain.EntryOverflowed: {string(domain.EntryWaiting), string(domain.EntryOffered)},
	domain.EntryCompleted:  {string(domain.EntryConnected)},
}

// CloseEntry ends the entry; a ringing offer is cleared.
func (s *QueueEntryStore) CloseEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, entryID uuid.UUID, c ports.QueueEntryClose) (ports.QueueEntry, error) {
	from, ok := closeFrom[c.Status]
	if !ok {
		return ports.QueueEntry{}, fmt.Errorf("%w: %s is not an end", ports.ErrQueueEntryMoved, c.Status)
	}
	overflow, err := encodeDestination(c.Overflow)
	if err != nil {
		return ports.QueueEntry{}, err
	}
	return moveEntry(ctx, tx, "close", `UPDATE queue_entries SET status = $3, end_reason = $4, overflow_destination = $5,
			ended_at = NOW(), offer_id = CASE WHEN status = 'offered' THEN NULL ELSE offer_id END, version = version + 1
		WHERE tenant_id = $1 AND id = $2 AND status = ANY($6)
		RETURNING `+entryColumns, tenantID.String(), entryID, string(c.Status), c.EndReason, overflow, from)
}

// GetEntry reads one entry.
func (s *QueueEntryStore) GetEntry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, entryID uuid.UUID) (ports.QueueEntry, error) {
	out, err := scanEntry(tx.QueryRow(ctx, `SELECT `+entryColumns+` FROM queue_entries WHERE tenant_id = $1 AND id = $2`,
		tenantID.String(), entryID))
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.QueueEntry{}, fmt.Errorf("queue entry: %w", ports.ErrNotFound)
	}
	if err != nil {
		return ports.QueueEntry{}, fmt.Errorf("get queue entry: %w", err)
	}
	return out, nil
}

// OpenEntries lists the queue's open entries in dispatch order.
func (s *QueueEntryStore) OpenEntries(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queueID uuid.UUID) ([]ports.QueueEntry, error) {
	rows, err := tx.Query(ctx, `SELECT `+entryColumns+` FROM queue_entries
		WHERE tenant_id = $1 AND queue_id = $2 AND status IN ('waiting', 'offered', 'connected')
		ORDER BY priority DESC, entered_at, id`, tenantID.String(), queueID)
	if err != nil {
		return nil, fmt.Errorf("open queue entries: %w", err)
	}
	defer rows.Close()
	var out []ports.QueueEntry
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, fmt.Errorf("scan queue entry: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("open queue entries: %w", err)
	}
	return out, nil
}

func moveEntry(ctx context.Context, tx pgx.Tx, what, query string, args ...any) (ports.QueueEntry, error) {
	out, err := scanEntry(tx.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.QueueEntry{}, ports.ErrQueueEntryMoved
	}
	if err != nil {
		return ports.QueueEntry{}, fmt.Errorf("%s queue entry: %w", what, err)
	}
	return out, nil
}

func scanEntry(row pgx.Row) (ports.QueueEntry, error) {
	var (
		e                                               ports.QueueEntry
		status                                          string
		offerID, agent                                  *uuid.UUID
		lastOffer, connected, ended, announced, periodc *time.Time
		lastOfferedTo                                   []string
		overflow                                        []byte
	)
	if err := row.Scan(&e.ID, &e.QueueID, &e.CallID, &status, &e.Priority, &e.EnteredAt, &e.CallerNumber,
		&e.DialledNumber, &e.RoutingHops, &offerID, &e.OfferedCount, &lastOffer, &lastOfferedTo, &agent,
		&connected, &ended, &e.EndReason, &overflow, &announced, &periodc, &e.Version); err != nil {
		return ports.QueueEntry{}, err
	}
	e.Status = domain.EntryStatus(status)
	if offerID != nil {
		e.OfferID = *offerID
	}
	if agent != nil {
		e.AgentPrincipalID = shareddomain.PrincipalID(*agent)
	}
	for _, s := range lastOfferedTo {
		id, err := shareddomain.ParsePrincipalID(s)
		if err != nil {
			return ports.QueueEntry{}, err
		}
		e.LastOfferedTo = append(e.LastOfferedTo, id)
	}
	e.LastOfferAt, e.ConnectedAt, e.EndedAt = timeOrZero(lastOffer), timeOrZero(connected), timeOrZero(ended)
	e.LastAnnouncedAt, e.LastPeriodicAt = timeOrZero(announced), timeOrZero(periodc)
	dest, err := decodeDestination(overflow)
	if err != nil {
		return ports.QueueEntry{}, err
	}
	e.Overflow = dest
	return e, nil
}
