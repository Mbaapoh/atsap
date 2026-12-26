package application

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	identitydomain "atsap-api/internal/identity/domain"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// The agent actions (pbx-queues design D10).
const (
	actionAgentSelf   = "pbx.agent.self"
	actionAgentManage = "pbx.agent.manage"

	auditAgentStateForced  = "agent.state_forced"
	auditAgentLogoutForced = "agent.logout_forced"
)

// AgentDeps are the ports AgentService orchestrates. Waker defaults to
// Agents when the store also implements ports.AcdWaker; Memberships is the
// queue store in production (task 2.3), see ports.AgentMemberships.
type AgentDeps struct {
	Agents        ports.AgentStore
	Waker         ports.AcdWaker
	Extensions    ports.ExtensionStore
	Assignments   ports.AssignmentStore
	Registrations ports.RegistrationReader
	Principals    PrincipalReader
	Authz         Authorizer
	Audit         AuditAppender
	Memberships   ports.AgentMemberships
	// Events is the queue event log every transition appends to (design
	// D7); nil appends nothing.
	Events ports.QueueEventStore
	Now    func() time.Time
}

// AgentService runs every agent transition as one lock-compute-write-
// notify transaction (LLD-03 §3.1.1 item 3, design D1 and D2).
type AgentService struct {
	pool *corepostgres.Pool
	d    AgentDeps
}

// NewAgentService wires the agent use cases.
func NewAgentService(pool *corepostgres.Pool, d AgentDeps) *AgentService {
	if d.Waker == nil {
		if w, ok := d.Agents.(ports.AcdWaker); ok {
			d.Waker = w
		}
	}
	if d.Now == nil {
		d.Now = func() time.Time { return time.Now().UTC() }
	}
	return &AgentService{pool: pool, d: d}
}

// ApplyOptions carries what a caller adds to an event: the optimistic
// version a console request read, and the dispatching queue's policy
// (wrap-up and autopause, from task 3.4 on).
type ApplyOptions struct {
	ExpectedVersion *int64
	WrapUpSeconds   int
	AutopauseAfter  int
}

// Apply runs one system event (offer outcomes, work ended, timers) through
// NextAgentState under the row lock. It authorizes nothing: only the
// platform's own components call it. Refusals are domain errors.
func (s *AgentService) Apply(ctx context.Context, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID, ev domain.AgentEvent, opts ApplyOptions) (ports.AgentRecord, error) {
	var out ports.AgentRecord
	err := s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		_, after, err := s.applyTx(ctx, tx, tenantID, principal, ev, opts)
		out = after
		return err
	})
	return out, err
}

// applyTx locks the agent, computes the transition and writes it under the
// version check. Moving into Ready sends acd_wake for the member queues.
// It returns the row before and after; they are equal for a no-op.
func (s *AgentService) applyTx(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID, ev domain.AgentEvent, opts ApplyOptions) (before, after ports.AgentRecord, err error) {
	before, err = s.d.Agents.GetAgentForUpdate(ctx, tx, tenantID, principal)
	if err != nil {
		return before, before, err
	}
	if opts.ExpectedVersion != nil && *opts.ExpectedVersion != before.Version {
		return before, before, fmt.Errorf("agent version %d, expected %d: %w", before.Version, *opts.ExpectedVersion, ports.ErrAgentStale)
	}
	policy, err := s.policy(ctx, tx, tenantID, opts)
	if err != nil {
		return before, before, err
	}
	tr, err := domain.NextAgentState(before.Agent, ev, policy, s.d.Now())
	if err != nil || !tr.Changed {
		return before, before, err
	}
	next := before
	next.Agent = tr.Next
	if _, err := s.d.Agents.SaveAgent(ctx, tx, tenantID, next); err != nil {
		return before, before, err
	}
	if err := s.appendEvent(ctx, tx, tenantID, principal, before.Agent, tr); err != nil {
		return before, before, err
	}
	if tr.Next.State == domain.AgentReady && before.Agent.State != domain.AgentReady {
		if err := s.wake(ctx, tx, tenantID, principal); err != nil {
			return before, before, err
		}
	}
	after, err = s.d.Agents.GetAgent(ctx, tx, tenantID, principal)
	return before, after, err
}

// appendEvent appends the transition's queue_events row in its
// transaction (design D7). The kind is the domain's effect (LLD-03
// §3.1.1 item 4), else AGENT_WRAPUP on entering wrap-up and AGENT_READY on
// becoming Ready from Not ready or wrap-up; a reservation, an answer or a
// cancelled offer is the entry's event (OFFER, CONNECT), not the agent's.
func (s *AgentService) appendEvent(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID, from domain.AgentSnapshot, tr domain.AgentTransition) error {
	if s.d.Events == nil {
		return nil
	}
	kind, ok := agentEventKind(from, tr)
	if !ok {
		return nil
	}
	ev := ports.QueueEvent{Kind: kind, PrincipalID: principal}
	switch kind {
	case ports.EventAgentPause:
		ev.Data.ReasonCode = tr.Next.Reason
	case ports.EventRingNoAnswer, ports.EventReservationExpired:
		ev.Data.OfferID = from.ReservedRef
	}
	return s.d.Events.AppendEvent(ctx, tx, tenantID, ev)
}

func agentEventKind(from domain.AgentSnapshot, tr domain.AgentTransition) (ports.QueueEventKind, bool) {
	switch {
	case tr.Effect != "":
		return ports.QueueEventKind(tr.Effect), true
	case tr.Next.State == domain.AgentWrapUp && from.State != domain.AgentWrapUp:
		return ports.EventAgentWrapUp, true
	case tr.Next.State == domain.AgentReady && (from.State == domain.AgentNotReady || from.State == domain.AgentWrapUp):
		return ports.EventAgentReady, true
	}
	return "", false
}

func (s *AgentService) policy(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, opts ApplyOptions) (domain.AgentPolicy, error) {
	codes, err := s.d.Agents.ListReasonCodes(ctx, tx, tenantID)
	if err != nil {
		return domain.AgentPolicy{}, err
	}
	settings, err := s.d.Agents.GetAgentSettings(ctx, tx, tenantID)
	if err != nil {
		return domain.AgentPolicy{}, err
	}
	reasons := make([]domain.AgentReason, 0, len(codes))
	for _, c := range codes {
		reasons = append(reasons, domain.AgentReason{Code: c.Code, Enabled: c.Enabled})
	}
	return domain.AgentPolicy{
		LoginNotReady:       settings.LoginNotReady,
		OfflineGraceSeconds: settings.OfflineGraceSeconds,
		AutopauseAfter:      opts.AutopauseAfter,
		WrapUpSeconds:       opts.WrapUpSeconds,
		Reasons:             domain.PolicyReasons(reasons),
	}, nil
}

// memberQueues names the agent's queues; without the memberships port the
// profile stands for one membership of every queue ("*").
func (s *AgentService) memberQueues(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID) ([]string, error) {
	if s.d.Memberships == nil {
		return []string{"*"}, nil
	}
	return s.d.Memberships.MemberQueues(ctx, tx, tenantID, principal)
}

func (s *AgentService) wake(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID) error {
	if s.d.Waker == nil {
		return nil
	}
	queues, err := s.memberQueues(ctx, tx, tenantID, principal)
	if err != nil {
		return err
	}
	return s.d.Waker.NotifyAcdWake(ctx, tx, tenantID, queues)
}

// target resolves who a request acts on. The caller acting on themself
// needs pbx.agent.self; acting on another agent is a force and needs
// pbx.agent.manage.
func (s *AgentService) target(ctx context.Context, tenantID shareddomain.TenantID, target shareddomain.PrincipalID) (Actor, shareddomain.PrincipalID, bool, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return Actor{}, shareddomain.PrincipalID{}, false, err
	}
	if target.IsZero() || target == actor.PrincipalID {
		if err := s.d.Authz.AuthorizeAction(ctx, actor.PrincipalID, actionAgentSelf, tenantID.String()); err != nil {
			return Actor{}, shareddomain.PrincipalID{}, false, err
		}
		return actor, actor.PrincipalID, false, nil
	}
	if err := s.d.Authz.AuthorizeAction(ctx, actor.PrincipalID, actionAgentManage, tenantID.String()); err != nil {
		return Actor{}, shareddomain.PrincipalID{}, false, ports.ErrAgentNotSupervised
	}
	return actor, target, true, nil
}

// LoginAgent logs the caller in at extensionID (empty: the only extension
// they own) after the LLD-03 §3.1.1 item 2 preconditions.
func (s *AgentService) LoginAgent(ctx context.Context, tenantID shareddomain.TenantID, extensionID string) (ports.AgentView, error) {
	_, self, _, err := s.target(ctx, tenantID, shareddomain.PrincipalID{})
	if err != nil {
		return ports.AgentView{}, err
	}
	member, err := s.d.Principals.GetPrincipal(ctx, tenantID, self)
	if err != nil {
		return ports.AgentView{}, err
	}
	if member.Status != identitydomain.PrincipalActive {
		return ports.AgentView{}, fmt.Errorf("%w: the membership is not active", identityports.ErrPermissionDenied)
	}
	var requested *shareddomain.ExtensionID
	if extensionID != "" {
		id, err := shareddomain.ParseExtensionID(extensionID)
		if err != nil {
			return ports.AgentView{}, fmt.Errorf("%w: extension_id", ports.ErrInvalidInput)
		}
		requested = &id
	}

	var view ports.AgentView
	var holder shareddomain.PrincipalID
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		view, holder, err = s.loginTx(ctx, tx, tenantID, self, requested)
		return err
	})
	var taken *ports.AgentExtensionError
	if !holder.IsZero() && errors.As(err, &taken) {
		if p, perr := s.d.Principals.GetPrincipal(ctx, tenantID, holder); perr == nil {
			taken.Holder = p.DisplayName
		}
	}
	if err != nil {
		return ports.AgentView{}, err
	}
	view.DisplayName = member.DisplayName
	return view, nil
}

// loginTx is the login transaction: lock the profile, check membership,
// extension, registration and the extension's other agent, then apply
// Login. holder is the other agent when the extension is taken.
func (s *AgentService) loginTx(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, self shareddomain.PrincipalID, requested *shareddomain.ExtensionID) (ports.AgentView, shareddomain.PrincipalID, error) {
	none := shareddomain.PrincipalID{}
	rec, err := s.d.Agents.GetAgentForUpdate(ctx, tx, tenantID, self)
	if err != nil {
		return ports.AgentView{}, none, err
	}
	if rec.Agent.State != domain.AgentLoggedOut {
		return ports.AgentView{}, none, fmt.Errorf("%w: You are already logged in", domain.ErrIllegalTransition)
	}
	queues, err := s.memberQueues(ctx, tx, tenantID, self)
	if err != nil {
		return ports.AgentView{}, none, err
	}
	if len(queues) == 0 {
		return ports.AgentView{}, none, domain.ErrAgentNotInAnyQueue
	}
	ext, err := s.loginExtension(ctx, tx, tenantID, self, requested)
	if err != nil {
		return ports.AgentView{}, none, err
	}
	status, err := s.d.Registrations.RegistrationStatus(ctx, []shareddomain.ExtensionID{ext.ID})
	if err != nil {
		return ports.AgentView{}, none, err
	}
	if status[ext.ID] != domain.StatusRegistered {
		return ports.AgentView{}, none, &ports.AgentExtensionError{Err: ports.ErrExtensionNotRegistered, Number: ext.Number}
	}
	holder, ok, err := s.d.Agents.AgentAtExtension(ctx, tx, tenantID, ext.ID.String())
	if err != nil {
		return ports.AgentView{}, none, err
	}
	if ok && holder != self {
		return ports.AgentView{}, holder, &ports.AgentExtensionError{Err: ports.ErrAgentExtensionTaken, Number: ext.Number}
	}
	_, after, err := s.applyTx(ctx, tx, tenantID, self, domain.AgentEvent{
		Kind: domain.EvLogin, ExtensionID: ext.ID.String(), Memberships: len(queues),
	}, ApplyOptions{})
	if errors.Is(err, ports.ErrAgentExtensionTaken) {
		// Another login won the extension between the check and the write.
		return ports.AgentView{}, none, &ports.AgentExtensionError{Err: ports.ErrAgentExtensionTaken, Number: ext.Number}
	}
	if err != nil {
		return ports.AgentView{}, none, err
	}
	view, err := s.viewTx(ctx, tx, tenantID, after)
	return view, none, err
}

// loginExtension picks the login extension among those the member owns.
func (s *AgentService) loginExtension(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, self shareddomain.PrincipalID, requested *shareddomain.ExtensionID) (domain.Extension, error) {
	owned, err := s.d.Assignments.ListByPrincipal(ctx, tx, tenantID, self)
	if err != nil {
		return domain.Extension{}, err
	}
	var id shareddomain.ExtensionID
	switch {
	case requested != nil:
		id = *requested
		mine := false
		for _, a := range owned {
			mine = mine || a.ExtensionID == id
		}
		if !mine {
			refusal := &ports.AgentExtensionError{Err: ports.ErrExtensionNotOwned}
			if ext, err := s.d.Extensions.Get(ctx, tx, tenantID, id); err == nil {
				refusal.Number = ext.Number
			}
			return domain.Extension{}, refusal
		}
	case len(owned) == 0:
		return domain.Extension{}, &ports.AgentExtensionError{Err: ports.ErrExtensionNotOwned}
	case len(owned) > 1:
		return domain.Extension{}, ports.ErrAgentChooseExtension
	default:
		id = owned[0].ExtensionID
	}
	return s.d.Extensions.Get(ctx, tx, tenantID, id)
}

// SetAgentState sets an agent Ready or Not ready. A force on another agent
// is Not ready only, and audited.
func (s *AgentService) SetAgentState(ctx context.Context, cmd ports.SetAgentStateCommand) (ports.AgentView, error) {
	actor, principal, forced, err := s.target(ctx, cmd.TenantID, cmd.Target)
	if err != nil {
		return ports.AgentView{}, err
	}
	ev := domain.AgentEvent{Kind: domain.EvSetNotReady, Reason: cmd.Reason}
	if cmd.Ready {
		if forced {
			return ports.AgentView{}, ports.ErrAgentReadyByOther
		}
		ev = domain.AgentEvent{Kind: domain.EvSetReady}
	}
	return s.change(ctx, cmd.TenantID, actor, principal, forced, ev, ApplyOptions{ExpectedVersion: cmd.ExpectedVersion}, auditAgentStateForced)
}

// LogoutAgent logs an agent out, or stores the logout as pending while
// the agent is on a call (INV-03). target zero means the caller.
func (s *AgentService) LogoutAgent(ctx context.Context, tenantID shareddomain.TenantID, target shareddomain.PrincipalID) (ports.AgentView, error) {
	actor, principal, forced, err := s.target(ctx, tenantID, target)
	if err != nil {
		return ports.AgentView{}, err
	}
	return s.change(ctx, tenantID, actor, principal, forced, domain.AgentEvent{Kind: domain.EvLogout}, ApplyOptions{}, auditAgentLogoutForced)
}

// FinishWrapUp ends the caller's wrap-up early.
func (s *AgentService) FinishWrapUp(ctx context.Context, tenantID shareddomain.TenantID) (ports.AgentView, error) {
	actor, principal, _, err := s.target(ctx, tenantID, shareddomain.PrincipalID{})
	if err != nil {
		return ports.AgentView{}, err
	}
	view, err := s.change(ctx, tenantID, actor, principal, false, domain.AgentEvent{Kind: domain.EvWrapUpEnded}, ApplyOptions{}, "")
	if errors.Is(err, domain.ErrIllegalTransition) {
		return ports.AgentView{}, ports.ErrAgentNotInWrapUp
	}
	return view, err
}

// GetMyAgent reads the caller's own agent.
func (s *AgentService) GetMyAgent(ctx context.Context, tenantID shareddomain.TenantID) (ports.AgentView, error) {
	_, principal, _, err := s.target(ctx, tenantID, shareddomain.PrincipalID{})
	if err != nil {
		return ports.AgentView{}, err
	}
	var view ports.AgentView
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		rec, err := s.d.Agents.GetAgent(ctx, tx, tenantID, principal)
		if err != nil {
			return err
		}
		if view, err = s.viewTx(ctx, tx, tenantID, rec); err != nil {
			return err
		}
		view.Queues, err = s.agentQueues(ctx, tx, tenantID, principal)
		return err
	})
	if err != nil {
		return ports.AgentView{}, err
	}
	return s.named(ctx, tenantID, view), nil
}

// agentQueues lists the agent's member queues for GetMyAgent; empty when
// the memberships port cannot name them.
func (s *AgentService) agentQueues(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID) ([]ports.AgentQueueView, error) {
	r, ok := s.d.Memberships.(ports.AgentQueueReader)
	if !ok {
		return nil, nil
	}
	return r.AgentQueues(ctx, tx, tenantID, principal)
}

// change applies a console event and, for a force that changed the row,
// appends the audit record in the same transaction (design D10).
func (s *AgentService) change(ctx context.Context, tenantID shareddomain.TenantID, actor Actor, principal shareddomain.PrincipalID, forced bool, ev domain.AgentEvent, opts ApplyOptions, auditAction string) (ports.AgentView, error) {
	var view ports.AgentView
	err := s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		before, after, err := s.applyTx(ctx, tx, tenantID, principal, ev, opts)
		if err != nil {
			return err
		}
		if forced && after.Version != before.Version {
			if err := s.audit(ctx, tx, actor, tenantID, auditAction, "agent", principal.String(), agentAuditState(before), agentAuditState(after)); err != nil {
				return err
			}
		}
		view, err = s.viewTx(ctx, tx, tenantID, after)
		return err
	})
	if err != nil {
		return ports.AgentView{}, err
	}
	return s.named(ctx, tenantID, view), nil
}

// audit appends an audit record in tx, so it commits with the change.
func (s *AgentService) audit(ctx context.Context, tx pgx.Tx, actor Actor, tenantID shareddomain.TenantID, action, resourceType, resourceID string, before, after map[string]any) error {
	if s.d.Audit == nil {
		return errors.New("agent audit is not configured")
	}
	entry := identitydomain.NewAuditEntry(tenantID, uuid.UUID(actor.PrincipalID), identitydomain.ActorPrincipal,
		action, resourceType, resourceID, before, after, nil, s.d.Now())
	return s.d.Audit.AppendAuditTx(ctx, tx, entry)
}

func agentAuditState(r ports.AgentRecord) map[string]any {
	return map[string]any{
		"state":          string(r.Agent.State),
		"reason_code":    r.Agent.Reason,
		"pending_state":  string(r.Agent.PendingState),
		"pending_reason": r.Agent.PendingReason,
	}
}

// viewTx adds the login extension's number and the reason's label.
func (s *AgentService) viewTx(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, rec ports.AgentRecord) (ports.AgentView, error) {
	view := ports.AgentView{Record: rec}
	if rec.Agent.ExtensionID != "" {
		id, err := shareddomain.ParseExtensionID(rec.Agent.ExtensionID)
		if err != nil {
			return view, err
		}
		ext, err := s.d.Extensions.Get(ctx, tx, tenantID, id)
		if err != nil {
			return view, err
		}
		view.ExtensionNumber = ext.Number
	}
	if rec.Agent.Reason == "" {
		return view, nil
	}
	if label, ok := domain.SystemReasonLabel(rec.Agent.Reason); ok {
		view.ReasonLabel = label
		return view, nil
	}
	codes, err := s.d.Agents.ListReasonCodes(ctx, tx, tenantID)
	if err != nil {
		return view, err
	}
	for _, c := range codes {
		if c.Code == rec.Agent.Reason {
			view.ReasonLabel = c.Label
		}
	}
	return view, nil
}

// named adds the agent's display name; a membership that cannot be read
// leaves it empty rather than failing a state change that committed.
func (s *AgentService) named(ctx context.Context, tenantID shareddomain.TenantID, view ports.AgentView) ports.AgentView {
	if p, err := s.d.Principals.GetPrincipal(ctx, tenantID, view.Record.PrincipalID); err == nil {
		view.DisplayName = p.DisplayName
	}
	return view
}
