package application

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// GetQueueLive (pbx-queues task 5.1, design D8) builds a status snapshot of
// each asked queue, ordered by name, from the tenant's rows under RLS: the
// holding entries, the members with their agent rows, and the database
// clock, read in one transaction so the counts agree with each other.
// Empty ids reads every queue of the tenant; a repeated id is answered
// once; an id the tenant has no queue for (missing or another tenant's) is
// ErrQueueNotFound for the whole call, so no refusal reveals a queue.
func (s *Service) GetQueueLive(ctx context.Context, tenantID shareddomain.TenantID, ids []uuid.UUID) ([]domain.QueueSnapshot, error) {
	if _, err := s.authorizeQueues(ctx, tenantID, false); err != nil {
		return nil, err
	}
	if len(ids) > ports.MaxQueueLiveIDs {
		return nil, &ports.InputError{Message: "at most 200 queue_ids"}
	}
	if s.queues == nil {
		if len(ids) > 0 {
			return nil, ports.ErrQueueNotFound
		}
		return nil, nil
	}
	var (
		chosen  []ports.QueueRecord
		entries []ports.QueueEntry
		members []ports.QueueLiveMember
		codes   []ports.ReasonCode
		now     time.Time
	)
	err := s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		all, err := s.queues.ListQueues(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		if chosen, err = chooseQueues(all, ids); err != nil {
			return err
		}
		if len(chosen) == 0 {
			return nil
		}
		queueIDs := make([]uuid.UUID, 0, len(chosen))
		for _, q := range chosen {
			queueIDs = append(queueIDs, q.ID)
		}
		if now, err = s.queues.LiveClock(ctx, tx); err != nil {
			return err
		}
		if entries, err = s.queues.HoldingEntries(ctx, tx, tenantID, queueIDs); err != nil {
			return err
		}
		if members, err = s.queues.LiveMembers(ctx, tx, tenantID, queueIDs); err != nil {
			return err
		}
		if s.agents != nil && needsTenantReasons(members) {
			codes, err = s.agents.ListReasonCodes(ctx, tx, tenantID)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.buildSnapshots(ctx, tenantID, chosen, entries, members, codes, now), nil
}

// chooseQueues picks ids from all (ordered by name), keeping that order;
// empty ids picks every queue. An id not in all is ErrQueueNotFound.
func chooseQueues(all []ports.QueueRecord, ids []uuid.UUID) ([]ports.QueueRecord, error) {
	if len(ids) == 0 {
		return all, nil
	}
	want := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	out := make([]ports.QueueRecord, 0, len(want))
	for _, q := range all {
		if want[q.ID] {
			out = append(out, q)
		}
	}
	if len(out) != len(want) {
		return nil, ports.ErrQueueNotFound
	}
	return out, nil
}

// needsTenantReasons reports whether any member agent is NotReady with a
// tenant reason (a system reason's label is fixed).
func needsTenantReasons(members []ports.QueueLiveMember) bool {
	for _, m := range members {
		if m.Agent.State == domain.AgentNotReady && m.Agent.Reason != "" && !domain.IsSystemReason(m.Agent.Reason) {
			return true
		}
	}
	return false
}

// buildSnapshots groups the rows by queue, names each member agent once,
// and labels its reason, then builds each queue's snapshot.
func (s *Service) buildSnapshots(ctx context.Context, tenantID shareddomain.TenantID, queues []ports.QueueRecord,
	entries []ports.QueueEntry, members []ports.QueueLiveMember, codes []ports.ReasonCode, now time.Time) []domain.QueueSnapshot {
	callers := map[uuid.UUID][]domain.SnapshotCaller{}
	for _, e := range entries {
		callers[e.QueueID] = append(callers[e.QueueID], domain.SnapshotCaller{View: e.EntryView, CallerNumber: e.CallerNumber})
	}
	labels := make(map[string]string, len(codes))
	for _, c := range codes {
		labels[c.Code] = c.Label
	}
	names := map[shareddomain.PrincipalID]string{}
	byQueue := map[uuid.UUID][]domain.SnapshotMember{}
	for _, m := range members {
		name, ok := names[m.PrincipalID]
		if !ok {
			name = s.memberName(ctx, tenantID, m.PrincipalID)
			names[m.PrincipalID] = name
		}
		label, system := domain.SystemReasonLabel(m.Agent.Reason)
		if !system {
			label = labels[m.Agent.Reason]
		}
		byQueue[m.QueueID] = append(byQueue[m.QueueID], domain.SnapshotMember{Member: m.MemberSnapshot, DisplayName: name, ReasonLabel: label})
	}
	out := make([]domain.QueueSnapshot, 0, len(queues))
	for _, q := range queues {
		out = append(out, domain.BuildQueueSnapshot(q.ID, q.Config.Name, callers[q.ID], byQueue[q.ID], now))
	}
	return out
}
