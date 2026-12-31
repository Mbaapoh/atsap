package application

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ivrflow"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// Queue and member CRUD (pbx-queues design D3, D9, D10; tasks 2.3-2.4).

var _ ports.QueueService = (*Service)(nil)

const auditQueueResource = "queue"

// WithQueues wires queue storage and the agent profiles AddQueueMember
// creates, and enables the `queue` destination kind (design D3: the kind
// is turned on at start-up, with the store that answers it).
func (s *Service) WithQueues(q ports.QueueStore, agents ports.AgentStore) *Service {
	clone := *s
	clone.queues, clone.agents = q, agents
	clone.rebuildFlowGraphs()
	return &clone
}

func (s *Service) authorizeQueues(ctx context.Context, tenantID shareddomain.TenantID, write bool) (Actor, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return Actor{}, err
	}
	if write {
		return actor, s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionQueueWrite, tenantID.String())
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionQueueRead, tenantID.String()); err != nil {
		if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionQueueWrite, tenantID.String()); err != nil {
			return Actor{}, err
		}
	}
	return actor, nil
}

// validateQueue applies the domain rules; a refusal wraps ErrInvalidInput.
func validateQueue(cfg domain.QueueConfig) error {
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ports.ErrInvalidInput, err)
	}
	return nil
}

// CreateQueue creates a queue from complete settings, and audits it.
func (s *Service) CreateQueue(ctx context.Context, cmd ports.CreateQueueCommand) (ports.QueueView, error) {
	actor, err := s.authorizeQueues(ctx, cmd.TenantID, true)
	if err != nil {
		return ports.QueueView{}, err
	}
	if err := validateQueue(cmd.Config); err != nil {
		return ports.QueueView{}, err
	}
	if s.queues == nil {
		return ports.QueueView{}, fmt.Errorf("%w: queues are not configured", ports.ErrInvalidInput)
	}
	rec := ports.QueueRecord{ID: uuid.New(), Config: cmd.Config, Version: 1}
	err = s.pool.WithTenant(ctx, cmd.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		// Serialized per tenant: without the lock two creates could both
		// count 199 and both insert.
		if err := s.queues.LockQueueCount(ctx, tx, cmd.TenantID); err != nil {
			return err
		}
		all, err := s.queues.ListQueues(ctx, tx, cmd.TenantID)
		if err != nil {
			return err
		}
		if len(all) >= domain.MaxQueuesPerTenant {
			return ports.ErrQueueLimit
		}
		if err := s.checkQueueSave(ctx, tx, cmd.TenantID, rec.ID, cmd.Config, all); err != nil {
			return err
		}
		if err := s.queues.CreateQueue(ctx, tx, cmd.TenantID, rec); err != nil {
			return err
		}
		return s.appendAuditEntry(ctx, tx, actor, cmd.TenantID, "queue.created", auditQueueResource, rec.ID.String(), nil, queueAuditState(cmd.Config))
	})
	if err != nil {
		return ports.QueueView{}, err
	}
	return queueView(rec), nil
}

// checkQueueSave refuses a save whose overflow chain cycles or runs too
// deep, then applies a flow goto's checks to each destination, locking
// each named queue FOR KEY SHARE so a concurrent delete waits (design D3).
// all is the tenant's queues as stored.
func (s *Service) checkQueueSave(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, self uuid.UUID, cfg domain.QueueConfig, all []ports.QueueRecord) error {
	targets := map[uuid.UUID][]uuid.UUID{}
	for _, q := range all {
		targets[q.ID] = q.Config.QueueTargets()
	}
	targets[self] = cfg.QueueTargets()
	if err := domain.CheckQueueOverflow(self, targets); err != nil {
		return err
	}
	refs := s.graphRefs(tx, tenantID)
	for _, slot := range cfg.Destinations() {
		err := ivrflow.CheckQueueDestination(ctx, refs, slot.Destination())
		if isGraphRefusal(err) {
			return &ports.QueueDestinationError{Field: slot.Field(), Slot: slot.Label(), Err: err}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func isGraphRefusal(err error) bool {
	for _, cause := range []error{domain.ErrGraphExtensionNotFound, domain.ErrGraphFlowNotFound,
		domain.ErrGraphExternalRefused, domain.ErrGraphQueueNotFound, domain.ErrGraphQueueDisabled,
		domain.ErrGraphMailboxNotFound, domain.ErrGraphMailboxDisabled} {
		if errors.Is(err, cause) {
			return true
		}
	}
	return false
}

// UpdateQueue replaces a queue's settings when the etag is current, and
// audits the change.
func (s *Service) UpdateQueue(ctx context.Context, cmd ports.UpdateQueueCommand) (ports.QueueView, error) {
	actor, err := s.authorizeQueues(ctx, cmd.TenantID, true)
	if err != nil {
		return ports.QueueView{}, err
	}
	if cmd.ETag == "" {
		return ports.QueueView{}, &ports.InputError{Message: "etag is required"}
	}
	if err := validateQueue(cmd.Config); err != nil {
		return ports.QueueView{}, err
	}
	if s.queues == nil {
		return ports.QueueView{}, ports.ErrQueueNotFound
	}
	var out ports.QueueRecord
	err = s.pool.WithTenant(ctx, cmd.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		before, err := s.queues.GetQueueForUpdate(ctx, tx, cmd.TenantID, cmd.QueueID)
		if err != nil {
			return err
		}
		expected, err := strconv.ParseInt(cmd.ETag, 10, 64)
		if err != nil || expected != before.Version {
			return ports.ErrQueueStale
		}
		all, err := s.queues.ListQueues(ctx, tx, cmd.TenantID)
		if err != nil {
			return err
		}
		if err := s.checkQueueSave(ctx, tx, cmd.TenantID, cmd.QueueID, cmd.Config, all); err != nil {
			return err
		}
		version, err := s.queues.UpdateQueue(ctx, tx, cmd.TenantID, cmd.QueueID, cmd.Config, expected)
		if err != nil {
			return err
		}
		out = ports.QueueRecord{ID: cmd.QueueID, Config: cmd.Config, Version: version, MemberCount: before.MemberCount}
		return s.appendAuditEntry(ctx, tx, actor, cmd.TenantID, "queue.updated", auditQueueResource, cmd.QueueID.String(),
			queueAuditState(before.Config), queueAuditState(cmd.Config))
	})
	if err != nil {
		return ports.QueueView{}, err
	}
	return queueView(out), nil
}

// GetQueue reads a queue and its members ordered by position.
func (s *Service) GetQueue(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) (ports.QueueView, []ports.QueueMemberView, error) {
	if _, err := s.authorizeQueues(ctx, tenantID, false); err != nil {
		return ports.QueueView{}, nil, err
	}
	if s.queues == nil {
		return ports.QueueView{}, nil, ports.ErrQueueNotFound
	}
	var (
		q       ports.QueueRecord
		members []ports.QueueMemberRecord
	)
	err := s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if q, err = s.queues.GetQueue(ctx, tx, tenantID, id); err != nil {
			return err
		}
		members, err = s.queues.ListMembers(ctx, tx, tenantID, id)
		return err
	})
	if err != nil {
		return ports.QueueView{}, nil, err
	}
	out := make([]ports.QueueMemberView, 0, len(members))
	for _, m := range members {
		out = append(out, ports.QueueMemberView{QueueMemberRecord: m, DisplayName: s.memberName(ctx, tenantID, m.PrincipalID)})
	}
	return queueView(q), out, nil
}

// memberName is the member's display name; a membership that cannot be
// read leaves it empty rather than failing the read.
func (s *Service) memberName(ctx context.Context, tenantID shareddomain.TenantID, p shareddomain.PrincipalID) string {
	if s.principals == nil {
		return ""
	}
	if pr, err := s.principals.GetPrincipal(ctx, tenantID, p); err == nil {
		return pr.DisplayName
	}
	return ""
}

// ListQueues lists the tenant's queues ordered by name.
func (s *Service) ListQueues(ctx context.Context, tenantID shareddomain.TenantID) ([]ports.QueueView, error) {
	if _, err := s.authorizeQueues(ctx, tenantID, false); err != nil {
		return nil, err
	}
	if s.queues == nil {
		return nil, nil
	}
	var all []ports.QueueRecord
	err := s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		all, err = s.queues.ListQueues(ctx, tx, tenantID)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make([]ports.QueueView, 0, len(all))
	for _, q := range all {
		out = append(out, queueView(q))
	}
	return out, nil
}

// DeleteQueue removes a queue and its memberships, and audits it. It
// locks the row first, so a publish or a queue naming it (each holding a
// key-share lock until it commits) is seen by the in-use check; then it
// refuses while an active flow enters it, callers wait in it, or another
// queue's destination names it (design D3, the 2.0c contract).
func (s *Service) DeleteQueue(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) error {
	actor, err := s.authorizeQueues(ctx, tenantID, true)
	if err != nil {
		return err
	}
	if s.queues == nil {
		return ports.ErrQueueNotFound
	}
	return s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		q, err := s.queues.GetQueueForUpdate(ctx, tx, tenantID, id)
		if err != nil {
			return err
		}
		inUse, err := s.queueInUse(ctx, tx, tenantID, id)
		if err != nil {
			return err
		}
		if inUse != nil {
			return inUse
		}
		if err := s.queues.DeleteQueue(ctx, tx, tenantID, id); err != nil {
			return err
		}
		return s.appendAuditEntry(ctx, tx, actor, tenantID, "queue.deleted", auditQueueResource, id.String(), queueAuditState(q.Config), nil)
	})
}

// queuesRoutingTo names, sorted, the tenant's queues whose overflow,
// no-agents or full destination is d: the extension and flow delete
// guards' queue lookup, read under the caller's RLS scope. Queue saves
// read each destination's target FOR KEY SHARE, and those deletes lock the
// target FOR UPDATE before asking, so a concurrent save is seen.
func (s *Service) queuesRoutingTo(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, d domain.FlowDestination) ([]string, error) {
	if s.queues == nil {
		return nil, nil
	}
	all, err := s.queues.ListQueues(ctx, tx, tenantID)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, q := range all {
		if q.Config.RoutesTo(d) {
			names = append(names, q.Config.Name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// queuesRoutingToMailbox names, sorted, the tenant's queues whose overflow,
// no-agents or full destination deposits to mailbox id (pbx-voicemail D3).
func (s *Service) queuesRoutingToMailbox(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID) ([]string, error) {
	if s.queues == nil {
		return nil, nil
	}
	all, err := s.queues.ListQueues(ctx, tx, tenantID)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, q := range all {
		if q.Config.SendsToMailbox(mailboxID) {
			names = append(names, q.Config.Name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// queueInUse is the delete guard's lookup, under the caller's RLS scope:
// nil when nothing uses the queue.
func (s *Service) queueInUse(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (*ports.QueueInUseError, error) {
	flows, err := s.activeFlowsWhere(ctx, tx, tenantID, func(_ shareddomain.FlowID, g domain.FlowGraph) bool {
		return g.EntersQueue(id)
	})
	if err != nil {
		return nil, err
	}
	waiting, err := s.queues.WaitingCallers(ctx, tx, tenantID, id)
	if err != nil {
		return nil, err
	}
	all, err := s.queues.ListQueues(ctx, tx, tenantID)
	if err != nil {
		return nil, err
	}
	var queues []string
	for _, q := range all {
		if q.ID != id && q.Config.SendsTo(id) {
			queues = append(queues, q.Config.Name)
		}
	}
	slices.Sort(queues)
	if len(flows) == 0 && waiting == 0 && len(queues) == 0 {
		return nil, nil
	}
	return &ports.QueueInUseError{Flows: flows, Waiting: waiting, Queues: queues}, nil
}

// AddQueueMember adds a member who owns an extension, creating their
// LoggedOut agent profile (and the tenant's reason codes and agent
// settings the first time), and audits it (design D1, D3).
func (s *Service) AddQueueMember(ctx context.Context, cmd ports.QueueMemberCommand) (ports.QueueMemberView, error) {
	actor, err := s.authorizeQueues(ctx, cmd.TenantID, true)
	if err != nil {
		return ports.QueueMemberView{}, err
	}
	if err := domain.ValidateQueueMember(cmd.Position, cmd.Penalty); err != nil {
		return ports.QueueMemberView{}, fmt.Errorf("%w: %w", ports.ErrInvalidInput, err)
	}
	if s.queues == nil || s.agents == nil || s.principals == nil || s.assignments == nil {
		return ports.QueueMemberView{}, ports.ErrQueueNotFound
	}
	person, err := s.principals.GetPrincipal(ctx, cmd.TenantID, cmd.PrincipalID)
	if errors.Is(err, identityports.ErrNotFound) || errors.Is(err, ports.ErrNotFound) {
		return ports.QueueMemberView{}, ports.ErrQueueUserNotFound
	}
	if err != nil {
		return ports.QueueMemberView{}, err
	}
	m := ports.QueueMemberRecord{PrincipalID: cmd.PrincipalID, Position: cmd.Position, Penalty: cmd.Penalty, Enabled: cmd.Enabled}
	err = s.pool.WithTenant(ctx, cmd.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		q, err := s.queues.GetQueueForKeyShare(ctx, tx, cmd.TenantID, cmd.QueueID)
		if err != nil {
			return err
		}
		owned, err := s.assignments.ListByPrincipal(ctx, tx, cmd.TenantID, cmd.PrincipalID)
		if err != nil {
			return err
		}
		if len(owned) == 0 {
			return &ports.QueueMemberError{Err: ports.ErrQueueMemberNoExtension, Name: person.DisplayName}
		}
		if q.MemberCount >= domain.MaxMembersPerQueue {
			return ports.ErrQueueMemberLimit
		}
		if err := s.agents.SeedAgentDefaults(ctx, tx, cmd.TenantID); err != nil {
			return err
		}
		if err := s.agents.EnsureAgent(ctx, tx, cmd.TenantID, cmd.PrincipalID); err != nil {
			return err
		}
		err = s.queues.AddMember(ctx, tx, cmd.TenantID, cmd.QueueID, m)
		if errors.Is(err, ports.ErrQueueMemberExists) {
			return &ports.QueueMemberError{Err: ports.ErrQueueMemberExists, Name: person.DisplayName}
		}
		if err != nil {
			return err
		}
		return s.appendAuditEntry(ctx, tx, actor, cmd.TenantID, "queue.member_added", "queue_member",
			memberResource(cmd.QueueID, cmd.PrincipalID), nil, memberAuditState(m))
	})
	if err != nil {
		return ports.QueueMemberView{}, err
	}
	return ports.QueueMemberView{QueueMemberRecord: m, DisplayName: person.DisplayName}, nil
}

// UpdateQueueMember replaces a member's position, penalty and enabled
// flag, and audits it. pbx.queue.write may change all three; without it,
// pbx.agent.manage may change enabled alone (the 2.0c contract).
func (s *Service) UpdateQueueMember(ctx context.Context, cmd ports.QueueMemberCommand) (ports.QueueMemberView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return ports.QueueMemberView{}, err
	}
	enabledOnly := false
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionQueueWrite, cmd.TenantID.String()); err != nil {
		if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionAgentManage, cmd.TenantID.String()); err != nil {
			return ports.QueueMemberView{}, err
		}
		enabledOnly = true
	}
	if err := domain.ValidateQueueMember(cmd.Position, cmd.Penalty); err != nil {
		return ports.QueueMemberView{}, fmt.Errorf("%w: %w", ports.ErrInvalidInput, err)
	}
	if s.queues == nil {
		return ports.QueueMemberView{}, ports.ErrQueueMemberNotFound
	}
	m := ports.QueueMemberRecord{PrincipalID: cmd.PrincipalID, Position: cmd.Position, Penalty: cmd.Penalty, Enabled: cmd.Enabled}
	err = s.pool.WithTenant(ctx, cmd.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		before, err := s.queues.GetMember(ctx, tx, cmd.TenantID, cmd.QueueID, cmd.PrincipalID)
		if err != nil {
			return err
		}
		if enabledOnly && (before.Position != m.Position || before.Penalty != m.Penalty) {
			return fmt.Errorf("%w: only enabled may be changed without pbx.queue.write", identityports.ErrPermissionDenied)
		}
		if err := s.queues.UpdateMember(ctx, tx, cmd.TenantID, cmd.QueueID, m); err != nil {
			return err
		}
		return s.appendAuditEntry(ctx, tx, actor, cmd.TenantID, "queue.member_updated", "queue_member",
			memberResource(cmd.QueueID, cmd.PrincipalID), memberAuditState(before), memberAuditState(m))
	})
	if err != nil {
		return ports.QueueMemberView{}, err
	}
	return ports.QueueMemberView{QueueMemberRecord: m, DisplayName: s.memberName(ctx, cmd.TenantID, cmd.PrincipalID)}, nil
}

// RemoveQueueMember removes a member, and audits it. A call in progress
// continues; an agent left in no queue is logged out by the sweeper once
// idle (design D1).
func (s *Service) RemoveQueueMember(ctx context.Context, tenantID shareddomain.TenantID, queueID uuid.UUID, principal shareddomain.PrincipalID) error {
	actor, err := s.authorizeQueues(ctx, tenantID, true)
	if err != nil {
		return err
	}
	if s.queues == nil {
		return ports.ErrQueueMemberNotFound
	}
	return s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		before, err := s.queues.GetMember(ctx, tx, tenantID, queueID, principal)
		if err != nil {
			return err
		}
		if err := s.queues.RemoveMember(ctx, tx, tenantID, queueID, principal); err != nil {
			return err
		}
		return s.appendAuditEntry(ctx, tx, actor, tenantID, "queue.member_removed", "queue_member",
			memberResource(queueID, principal), memberAuditState(before), nil)
	})
}

func memberResource(queueID uuid.UUID, principal shareddomain.PrincipalID) string {
	return queueID.String() + "/" + principal.String()
}

func queueView(q ports.QueueRecord) ports.QueueView {
	return ports.QueueView{ID: q.ID, Config: q.Config, MemberCount: q.MemberCount, ETag: strconv.FormatInt(q.Version, 10)}
}

func destinationAudit(d *domain.FlowDestination) map[string]any {
	if d == nil {
		return nil
	}
	return map[string]any{"kind": string(d.Kind), "ref": d.Ref}
}

func queueAuditState(c domain.QueueConfig) map[string]any {
	return map[string]any{
		"name": c.Name, "number": c.Number, "strategy": string(c.Strategy), "weight": c.Weight,
		"ring_seconds": c.RingSeconds, "retry_seconds": c.RetrySeconds, "ring_in_use": c.RingInUse,
		"autopause_after_missed": c.AutopauseAfterMissed, "wrapup_seconds": c.WrapUpSeconds,
		"max_wait_seconds": c.MaxWaitSeconds, "max_waiting": c.MaxWaiting, "join_when": string(c.JoinWhen),
		"leave_when": string(c.LeaveWhen), "leave_grace_seconds": c.LeaveGraceSeconds,
		"overflow_destination": destinationAudit(c.Overflow), "no_agents_destination": destinationAudit(c.NoAgents),
		"full_destination": destinationAudit(c.Full), "join_prompt": c.JoinPrompt,
		"announce_mode": string(c.AnnounceMode), "announce_first_seconds": c.AnnounceFirstSeconds,
		"announce_every_seconds": c.AnnounceEverySeconds, "periodic_prompt": c.PeriodicPrompt,
		"periodic_every_seconds": c.PeriodicEverySeconds, "agent_announce_prompt": c.AgentAnnouncePrompt,
		"sl_threshold_seconds": c.SLThresholdSeconds, "short_abandon_seconds": c.ShortAbandonSeconds, "enabled": c.Enabled,
	}
}

func memberAuditState(m ports.QueueMemberRecord) map[string]any {
	return map[string]any{"principal_id": m.PrincipalID.String(), "position": m.Position, "penalty": m.Penalty, "enabled": m.Enabled}
}
