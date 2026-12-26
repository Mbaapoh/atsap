package application

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
)

// The outbox facts of a queue entry (LLD-03 §3.3.1 item 10, design D5).
// pbx.queue_entry_offered is the dispatcher's (task 3.5) and
// pbx.queue_entry_overflowed the overflow's (task 4.3).
const (
	OutboxQueueEntryJoined    = "pbx.queue_entry_joined"
	OutboxQueueEntryConnected = "pbx.queue_entry_connected"
	OutboxQueueEntryAbandoned = "pbx.queue_entry_abandoned"
	OutboxQueueEntryCompleted = "pbx.queue_entry_completed"
)

// QueueEntryDeps are the ports a join writes through.
type QueueEntryDeps struct {
	Entries ports.QueueEntryStore
	Events  ports.QueueEventStore
	Outbox  ports.OutboxWriter
	Waker   ports.AcdWaker
}

// WithQueueEntries wires queue entries, so a goto queue joins the caller
// (design D5). Without it a flow that reaches a queue takes RouteFailed.
func (s *Service) WithQueueEntries(d QueueEntryDeps) *Service {
	clone := *s
	clone.queueEntries = &d
	return &clone
}

// JoinQueue is QueueService.Join (design D5): in one transaction it reads
// the queue (key-share, so it cannot be deleted under the join), inserts
// the waiting entry, appends ENTERQUEUE and the outbox
// pbx.queue_entry_joined fact, and sends acd_wake for the queue, which
// Postgres delivers when the transaction commits. A call that already has
// a live entry goes to the queue's overflow destination; a call that has
// passed through ports.MaxRoutingHops queues is refused queue_loop. A
// missing, disabled or other tenant's queue is an error. It authorizes
// nothing: only the call path calls it.
//
// The join rules (full, join-empty; LLD-03 §3.3.2) are task 4.3's.
func (s *Service) JoinQueue(ctx context.Context, cmd ports.QueueJoinCommand) (ports.QueueJoinResult, error) {
	d := s.queueEntries
	if d == nil || s.queues == nil {
		return ports.QueueJoinResult{}, errors.New("queue entries are not configured")
	}
	if cmd.RoutingHops >= ports.MaxRoutingHops {
		return ports.QueueJoinResult{Refused: ports.RefusedQueueLoop}, nil
	}
	var out ports.QueueJoinResult
	err := s.pool.WithTenant(ctx, cmd.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		q, err := s.queues.GetQueueForKeyShare(ctx, tx, cmd.TenantID, cmd.Queue.QueueID)
		if err != nil {
			return err
		}
		if !q.Config.Enabled {
			return ports.ErrQueueDisabled
		}
		view, effects, err := domain.NextEntryState(domain.EntryView{ID: uuid.New()},
			domain.EntryEvent{Kind: domain.EvEntryJoin, Priority: cmd.Queue.Priority}, q.Config, s.now())
		if err != nil {
			return err
		}
		entry, err := d.Entries.JoinEntry(ctx, tx, cmd.TenantID, ports.QueueEntry{
			EntryView: view, QueueID: q.ID, CallID: uuid.UUID(cmd.CallID),
			CallerNumber: cmd.CallerNumber, DialledNumber: cmd.DialledNumber, RoutingHops: cmd.RoutingHops,
		})
		if errors.Is(err, ports.ErrQueueEntryLive) {
			// One live entry per call: a second join is overflow (design D5).
			out = ports.QueueJoinResult{Next: q.Config.Overflow}
			return nil
		}
		if err != nil {
			return err
		}
		for _, e := range effects {
			if err := d.Events.AppendEvent(ctx, tx, cmd.TenantID, ports.QueueEvent{
				Kind: ports.QueueEventKind(e.Event), QueueID: q.ID, EntryID: entry.ID, CallID: entry.CallID,
			}); err != nil {
				return err
			}
		}
		if err := d.Outbox.AppendOutbox(ctx, tx, cmd.TenantID, OutboxQueueEntryJoined, entry.ID.String(), queueEntryJoinedFact{
			EntryID: entry.ID.String(), QueueID: q.ID.String(), CallID: entry.CallID.String(), Priority: entry.Priority,
		}); err != nil {
			return err
		}
		if err := d.Waker.NotifyAcdWake(ctx, tx, cmd.TenantID, []string{q.ID.String()}); err != nil {
			return err
		}
		out = ports.QueueJoinResult{Joined: &ports.QueueJoined{
			EntryID: entry.ID, JoinPrompt: q.Config.JoinPrompt, MOHClass: ports.DefaultMOHClass,
		}}
		return nil
	})
	if err != nil {
		return ports.QueueJoinResult{}, fmt.Errorf("join queue %s: %w", cmd.Queue.QueueID, err)
	}
	return out, nil
}

// The outbox payloads (LLD-03 §3.3.1 events). Ids only, no engine
// identifier.
type queueEntryJoinedFact struct {
	EntryID  string `json:"entry_id"`
	QueueID  string `json:"queue_id"`
	CallID   string `json:"call_id"`
	Priority int    `json:"priority"`
}

type queueEntryConnectedFact struct {
	EntryID     string `json:"entry_id"`
	PrincipalID string `json:"principal_id"`
	WaitedMS    int64  `json:"waited_ms"`
}

type queueEntryAbandonedFact struct {
	EntryID  string `json:"entry_id"`
	WaitedMS int64  `json:"waited_ms"`
}

type queueEntryCompletedFact struct {
	EntryID string `json:"entry_id"`
	TalkMS  int64  `json:"talk_ms"`
	Reason  string `json:"reason"`
}

// sinceMS is the whole milliseconds from t to now, never negative.
func sinceMS(t, now time.Time) int64 {
	if t.IsZero() || now.Before(t) {
		return 0
	}
	return now.Sub(t).Milliseconds()
}
