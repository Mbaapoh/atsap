package application

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	identitydomain "atsap-api/internal/identity/domain"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// AgentSweeper runs the agent timers (pbx-queues design D1; LLD-03
// §3.1.1 item 6 Sweep): expired reservations, expired wrap-up, the offline
// grace, and the logout of an agent whose membership is no longer Active.
// Any instance may run it: each change goes through AgentService.Apply,
// whose row lock and state machine make a second instance's attempt a
// refused or no-op transition. An expired queue reservation goes through
// the queue outcomes, which also return its entry to waiting (task 3.6).
type AgentSweeper struct {
	svc        *AgentService
	candidates ports.AgentSweepCandidates
	logger     *slog.Logger

	queues *QueueOutcomes

	mu      sync.Mutex
	offline *domain.OfflineTracker
}

// WithQueueOutcomes returns the entry of an expired queue reservation to
// waiting through the queue outcomes (task 3.6).
func (w *AgentSweeper) WithQueueOutcomes(o *QueueOutcomes) *AgentSweeper {
	w.queues = o
	return w
}

// NewAgentSweeper returns a sweeper over svc.
func NewAgentSweeper(svc *AgentService, candidates ports.AgentSweepCandidates, logger *slog.Logger) *AgentSweeper {
	return &AgentSweeper{svc: svc, candidates: candidates, logger: logger, offline: domain.NewOfflineTracker()}
}

// Run sweeps every interval until ctx ends.
func (w *AgentSweeper) Run(ctx context.Context, interval time.Duration) {
	for {
		if err := w.Sweep(ctx, time.Now().UTC()); err != nil && ctx.Err() == nil {
			w.logger.Error("pbx: agent sweep failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

type sweepItem struct {
	key   ports.AgentKey
	rec   ports.AgentRecord
	grace time.Duration
}

// Sweep runs one pass at now. Candidates are read across tenants by id;
// each agent is then read and changed under its own tenant's RLS.
func (w *AgentSweeper) Sweep(ctx context.Context, now time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	keys, err := w.candidates.SweepCandidates(ctx)
	if err != nil {
		return err
	}
	items, err := w.read(ctx, keys)
	if err != nil {
		return err
	}
	registered, err := w.registered(ctx, items)
	if err != nil {
		return err
	}
	view := map[string]bool{}
	for _, it := range items {
		if k, ok := offlineKey(it); ok {
			view[k] = registered[it.rec.Agent.ExtensionID]
		}
	}
	since := w.offline.Observe(view, now)

	var failed []error
	for _, it := range items {
		in := domain.SweepInput{
			Agent:            it.rec.Agent,
			MembershipActive: w.membershipActive(ctx, it.key),
			Registered:       true,
			OfflineGrace:     it.grace,
		}
		if k, ok := offlineKey(it); ok {
			in.Registered = view[k]
			in.UnregisteredSince = since[k]
		}
		ev, ok := domain.SweepEvent(in, now)
		if !ok {
			continue
		}
		var err error
		if ev.Kind == domain.EvReservationExpired && w.queues != nil && it.rec.Agent.ReservedKind == queueReservationKind {
			err = w.queues.expireReservation(ctx, it.key.TenantID, it.key.PrincipalID, it.rec.Agent.ReservedRef, now)
		} else {
			_, err = w.svc.Apply(ctx, it.key.TenantID, it.key.PrincipalID, ev, ApplyOptions{})
		}
		switch {
		case err == nil, errors.Is(err, domain.ErrIllegalTransition), errors.Is(err, ports.ErrNotFound):
			// Applied, or the agent moved on since it was read.
		default:
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

// read loads each candidate and its tenant's grace, one transaction per
// tenant. An agent that logged out or vanished since is skipped.
func (w *AgentSweeper) read(ctx context.Context, keys []ports.AgentKey) ([]sweepItem, error) {
	var tenants []shareddomain.TenantID
	byTenant := map[shareddomain.TenantID][]shareddomain.PrincipalID{}
	for _, k := range keys {
		if _, ok := byTenant[k.TenantID]; !ok {
			tenants = append(tenants, k.TenantID)
		}
		byTenant[k.TenantID] = append(byTenant[k.TenantID], k.PrincipalID)
	}
	agents := w.svc.d.Agents
	var items []sweepItem
	for _, tenant := range tenants {
		err := w.svc.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
			settings, err := agents.GetAgentSettings(ctx, tx, tenant)
			if err != nil {
				return err
			}
			grace := time.Duration(settings.OfflineGraceSeconds) * time.Second
			for _, p := range byTenant[tenant] {
				rec, err := agents.GetAgent(ctx, tx, tenant, p)
				if errors.Is(err, ports.ErrNotFound) {
					continue
				}
				if err != nil {
					return err
				}
				items = append(items, sweepItem{key: ports.AgentKey{TenantID: tenant, PrincipalID: p}, rec: rec, grace: grace})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return items, nil
}

// registered reads the observed registration of every Ready agent's
// login extension in one call, keyed by the extension id string.
func (w *AgentSweeper) registered(ctx context.Context, items []sweepItem) (map[string]bool, error) {
	var ids []shareddomain.ExtensionID
	for _, it := range items {
		if _, ok := offlineKey(it); !ok {
			continue
		}
		id, err := shareddomain.ParseExtensionID(it.rec.Agent.ExtensionID)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	out := map[string]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	status, err := w.svc.d.Registrations.RegistrationStatus(ctx, ids)
	if err != nil {
		return nil, err
	}
	for id, s := range status {
		out[id.String()] = s == domain.StatusRegistered
	}
	return out, nil
}

// offlineKey is the tracker key of a Ready agent at an extension; the
// grace restarts if the agent changes extension.
func offlineKey(it sweepItem) (string, bool) {
	if it.rec.Agent.State != domain.AgentReady || it.rec.Agent.ExtensionID == "" {
		return "", false
	}
	return it.key.TenantID.String() + "/" + it.key.PrincipalID.String() + "/" + it.rec.Agent.ExtensionID, true
}

// membershipActive reads the membership through identity's port. A read
// that fails for another reason than "not found" keeps the agent: a
// transient identity error must not log agents out.
func (w *AgentSweeper) membershipActive(ctx context.Context, k ports.AgentKey) bool {
	p, err := w.svc.d.Principals.GetPrincipal(ctx, k.TenantID, k.PrincipalID)
	switch {
	case err == nil:
		return p.Status == identitydomain.PrincipalActive && w.inAnyQueue(ctx, k)
	case errors.Is(err, identityports.ErrNotFound):
		return false
	default:
		w.logger.Warn("pbx: agent sweep could not read a membership", "tenant_id", k.TenantID.String(), "error", err)
		return true
	}
}

// inAnyQueue reports whether the agent is still a member of a queue
// (design D1: removal from the agent's last queue logs them out, pending
// while on a call). Without the memberships port every profile counts as
// one; a failed read keeps the agent.
func (w *AgentSweeper) inAnyQueue(ctx context.Context, k ports.AgentKey) bool {
	if w.svc.d.Memberships == nil {
		return true
	}
	var queues []string
	err := w.svc.pool.WithTenant(ctx, k.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		queues, err = w.svc.d.Memberships.MemberQueues(ctx, tx, k.TenantID, k.PrincipalID)
		return err
	})
	if err != nil {
		w.logger.Warn("pbx: agent sweep could not read queue memberships", "tenant_id", k.TenantID.String(), "error", err)
		return true
	}
	return len(queues) > 0
}
