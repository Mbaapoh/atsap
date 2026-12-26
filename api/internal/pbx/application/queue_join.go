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
	OutboxQueueEntryJoined     = "pbx.queue_entry_joined"
	OutboxQueueEntryConnected  = "pbx.queue_entry_connected"
	OutboxQueueEntryAbandoned  = "pbx.queue_entry_abandoned"
	OutboxQueueEntryCompleted  = "pbx.queue_entry_completed"
	OutboxQueueEntryOverflowed = "pbx.queue_entry_overflowed"
)

// QueueEntryDeps are the ports a join writes through. Members reads the
// queue's members for the join-empty rule.
type QueueEntryDeps struct {
	Entries ports.QueueEntryStore
	Events  ports.QueueEventStore
	Outbox  ports.OutboxWriter
	Waker   ports.AcdWaker
	Members ports.DispatchStore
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
// The join rules come first (LLD-03 §3.3.2 rows 2-3, JoinAllowed): a full
// queue sends the call to its full destination, or refuses it busy
// (queue_full); a queue nobody can answer (join_when) sends it to the
// no-agents destination, else the overflow. Either appends FULL or
// JOINEMPTY naming the queue and the call; no entry is made.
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
		if refused, err := s.refuseJoin(ctx, tx, cmd, q); err != nil || refused != nil {
			if refused != nil {
				out = *refused
			}
			return err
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

// refuseJoin applies JoinAllowed to q's holding callers and members: nil
// when the caller may join, else the refusal, with its FULL or JOINEMPTY
// event appended. The queue's join lock is taken first, so concurrent
// joins count the holding callers one at a time and cannot pass
// max_waiting together.
func (s *Service) refuseJoin(ctx context.Context, tx pgx.Tx, cmd ports.QueueJoinCommand, q ports.QueueRecord) (*ports.QueueJoinResult, error) {
	d := s.queueEntries
	if err := d.Entries.LockJoins(ctx, tx, cmd.TenantID, q.ID); err != nil {
		return nil, err
	}
	holding, err := d.Entries.CountHolding(ctx, tx, cmd.TenantID, q.ID)
	if err != nil {
		return nil, err
	}
	var members []domain.MemberSnapshot
	if q.Config.JoinWhen != domain.JoinAlways && holding < q.Config.MaxWaiting {
		if members, err = d.Members.DispatchMembers(ctx, tx, cmd.TenantID, q.ID, q.Config.Weight); err != nil {
			return nil, err
		}
	}
	ok, exit := domain.JoinAllowed(q.Config, holding, members)
	if ok {
		return nil, nil
	}
	if err := d.Events.AppendEvent(ctx, tx, cmd.TenantID, ports.QueueEvent{
		Kind: ports.QueueEventKind(exit.Event), QueueID: q.ID, CallID: uuid.UUID(cmd.CallID),
	}); err != nil {
		return nil, err
	}
	if exit.Destination != nil {
		return &ports.QueueJoinResult{Next: exit.Destination}, nil
	}
	if exit.Reason == domain.EndReasonFull {
		return &ports.QueueJoinResult{Refused: ports.RefusedQueueFull, Busy: true}, nil
	}
	// An overflow destination is required, so this is not reached.
	return &ports.QueueJoinResult{Refused: domain.EndReasonJoinEmpty}, nil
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

type queueEntryOverflowedFact struct {
	EntryID         string `json:"entry_id"`
	Reason          string `json:"reason"`
	DestinationKind string `json:"destination_kind"`
	WaitedMS        int64  `json:"waited_ms"`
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
