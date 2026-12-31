package application

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ivrflow"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// CreateFlow publishes the first revision of an IVR flow.
func (s *Service) CreateFlow(ctx context.Context, cmd ports.CreateFlowCommand) (ports.FlowView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return ports.FlowView{}, err
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionManageFlows, cmd.TenantID.String()); err != nil {
		return ports.FlowView{}, err
	}
	if s.flows == nil {
		return ports.FlowView{}, fmt.Errorf("%w: flows are not configured", ports.ErrInvalidInput)
	}
	number := domain.NormalizeFlowNumber(cmd.Number)
	flow := domain.Flow{ID: shareddomain.NewFlowID(), TenantID: cmd.TenantID, Number: number, Name: cmd.Name, ActiveVersion: 1, CreatedAt: s.now(), UpdatedAt: s.now()}
	if err := flow.Validate(); err != nil {
		return ports.FlowView{}, fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	var graph domain.FlowGraph
	if cmd.Graph != nil {
		graph = *cmd.Graph
	} else {
		// A v1 request (deprecated): translated into its graph (design D5).
		if graph, err = domain.TranslateV1Request(cmd.Config); err != nil {
			return ports.FlowView{}, fmt.Errorf("%w: %w", ports.ErrInvalidInput, err)
		}
	}
	graph.SchemaVersion = revisionSchemaGraph
	version := domain.FlowVersion{FlowID: flow.ID, Version: 1, Graph: graph, PublishedAt: s.now(), PublishedBy: actor.PrincipalID}
	if cmd.Config.IsSet() {
		// A v1 request keeps its config beside the graph until the console
		// publishes graphs (design D5, task 3.4), so it round-trips.
		version.Config = cmd.Config
	}
	err = s.pool.WithTenant(ctx, cmd.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.flows.LockNumber(ctx, tx, cmd.TenantID, number); err != nil {
			return err
		}
		if err := s.numberFreeForFlow(ctx, tx, cmd.TenantID, number); err != nil {
			return err
		}
		if err := s.flowGraphs.Validate(ctx, s.graphRefs(tx, cmd.TenantID), flow.ID, graph); err != nil {
			return err
		}
		if err := s.flows.Create(ctx, tx, cmd.TenantID, flow, version); err != nil {
			return err
		}
		return s.appendAuditEntry(ctx, tx, actor, cmd.TenantID, "flow.created", "flow", flow.ID.String(), nil,
			map[string]any{"number": flow.Number, "name": flow.Name, "version": 1})
	})
	if err != nil {
		return ports.FlowView{}, err
	}
	return flowView(flow, version), nil
}

// numberFreeForFlow refuses a flow number the tenant already uses, as a
// flow or as an inbound number, naming the holder (flow-number-refusal
// design D2). Both lookups run in the caller's tenant transaction, so
// another tenant's number is never seen. The caller holds the number's
// advisory lock (FlowStore.LockNumber), so a concurrent flow or
// inbound-number create waits and then sees this row: a unique violation
// only covers one table, the lock covers both.
func (s *Service) numberFreeForFlow(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, number string) error {
	if _, _, err := s.flows.FindByNumber(ctx, tx, tenantID, number); err == nil {
		return &ports.NumberTakenError{Number: number, UsedBy: ports.NumberHeldByFlow}
	} else if !errors.Is(err, ports.ErrNotFound) {
		return err
	}
	if s.inbound.Numbers == nil {
		return nil
	}
	if _, err := s.inbound.Numbers.FindByNumber(ctx, tx, number); err == nil {
		return &ports.NumberTakenError{Number: number, UsedBy: ports.NumberHeldByInboundNumber}
	} else if !errors.Is(err, ports.ErrNotFound) {
		return err
	}
	return nil
}

// GetFlow reads the active revision.
func (s *Service) GetFlow(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.FlowID) (ports.FlowView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return ports.FlowView{}, err
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionManageFlows, tenantID.String()); err != nil {
		return ports.FlowView{}, err
	}
	if s.flows == nil {
		return ports.FlowView{}, ports.ErrNotFound
	}
	var f domain.Flow
	var v domain.FlowVersion
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		f, v, err = s.flows.Get(ctx, tx, tenantID, id)
		return err
	})
	if err != nil {
		return ports.FlowView{}, err
	}
	return flowView(f, v), nil
}

// ListFlows reads every flow with its active revision.
func (s *Service) ListFlows(ctx context.Context, tenantID shareddomain.TenantID) ([]ports.FlowView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionManageFlows, tenantID.String()); err != nil {
		return nil, err
	}
	if s.flows == nil {
		return nil, nil
	}
	var out []ports.FlowView
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.flows.List(ctx, tx, tenantID)
		return err
	})
	return out, err
}

// PublishFlow appends a revision, the graph, and makes it active. The
// graph is validated by the same GraphValidator as create and rollback
// (design D6); a deprecated v1 request reaches here already translated,
// with its config as v1, which is stored beside the graph so it
// round-trips until the console publishes graphs (design D5, task 3.4).
func (s *Service) PublishFlow(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.FlowID, graph domain.FlowGraph, v1 *domain.FlowConfig) (ports.FlowView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return ports.FlowView{}, err
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionManageFlows, tenantID.String()); err != nil {
		return ports.FlowView{}, err
	}
	if s.flows == nil {
		return ports.FlowView{}, ports.ErrNotFound
	}
	graph.SchemaVersion = revisionSchemaGraph
	var f domain.Flow
	var v domain.FlowVersion
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		f, _, err = s.flows.Get(ctx, tx, tenantID, id)
		if err != nil {
			return err
		}
		if err := s.flowGraphs.Validate(ctx, s.graphRefs(tx, tenantID), id, graph); err != nil {
			return err
		}
		version, err := s.flows.Publish(ctx, tx, tenantID, id, graph, v1, actor.PrincipalID, s.now())
		if err != nil {
			return err
		}
		f.ActiveVersion = version
		v = domain.FlowVersion{FlowID: id, Version: version, Graph: graph, PublishedAt: s.now(), PublishedBy: actor.PrincipalID}
		if v1 != nil {
			v.Config = *v1
		}
		return s.appendAuditEntry(ctx, tx, actor, tenantID, "flow.published", "flow", id.String(), nil, map[string]any{"version": version})
	})
	if err != nil {
		return ports.FlowView{}, err
	}
	return flowView(f, v), nil
}

// RollbackFlow makes an earlier revision active.
func (s *Service) RollbackFlow(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.FlowID, version int) (ports.FlowView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return ports.FlowView{}, err
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionManageFlows, tenantID.String()); err != nil {
		return ports.FlowView{}, err
	}
	var f domain.Flow
	var v domain.FlowVersion
	if s.flows == nil {
		return ports.FlowView{}, ports.ErrNotFound
	}
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		// Activation re-runs publish validation on the revision being
		// activated: a target deleted since it was published refuses the
		// rollback, and the active revision stays (design D6, D7).
		target, err := s.flows.Revision(ctx, tx, tenantID, id, version)
		if err != nil {
			return err
		}
		if err := s.flowGraphs.Validate(ctx, s.graphRefs(tx, tenantID), id, target.Graph); err != nil {
			return err
		}
		if err := s.flows.Rollback(ctx, tx, tenantID, id, version); err != nil {
			return err
		}
		f, v, err = s.flows.Get(ctx, tx, tenantID, id)
		if err != nil {
			return err
		}
		return s.appendAuditEntry(ctx, tx, actor, tenantID, "flow.rolled_back", "flow", id.String(), nil, map[string]any{"version": version})
	})
	if err != nil {
		return ports.FlowView{}, err
	}
	return flowView(f, v), nil
}

// DeleteFlow removes a flow and its revisions.
func (s *Service) DeleteFlow(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.FlowID) error {
	actor, err := actorFrom(ctx)
	if err != nil {
		return err
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionManageFlows, tenantID.String()); err != nil {
		return err
	}
	if s.flows == nil {
		return ports.ErrNotFound
	}
	return s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		// Locked first: a publish entering the flow holds a key-share lock
		// until it commits, so the in-use check below sees its revision.
		if _, _, err := s.flows.GetForUpdate(ctx, tx, tenantID, id); err != nil {
			return err
		}
		// A flow another active revision hops to stays (design D7); its
		// own active revision and inactive revisions do not count. So does
		// one a queue's destination names (pbx-queues D3).
		target := domain.FlowDestination{Kind: domain.FlowDestFlow, Ref: id.String()}
		names, err := s.activeFlowsWhere(ctx, tx, tenantID, func(f shareddomain.FlowID, g domain.FlowGraph) bool {
			return f != id && g.RoutesTo(target)
		})
		if err != nil {
			return err
		}
		queues, err := s.queuesRoutingTo(ctx, tx, tenantID, target)
		if err != nil {
			return err
		}
		if len(names)+len(queues) > 0 {
			return &ports.FlowInUseError{Flows: names, Queues: queues}
		}
		if err := s.flows.Delete(ctx, tx, tenantID, id); err != nil {
			return err
		}
		return s.appendAuditEntry(ctx, tx, actor, tenantID, "flow.deleted", "flow", id.String(), nil, nil)
	})
}

// activeFlowsWhere names, sorted, every flow of the tenant whose active
// revision satisfies uses: the deletion guards' lookup (design D7). The
// flow store reads under the caller's RLS scope, so only the tenant's own
// flows are seen and named. Revisions are read converted (D5).
func (s *Service) activeFlowsWhere(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, uses func(shareddomain.FlowID, domain.FlowGraph) bool) ([]string, error) {
	if s.flows == nil {
		return nil, nil
	}
	flows, err := s.flows.List(ctx, tx, tenantID)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, f := range flows {
		_, active, err := s.flows.Get(ctx, tx, tenantID, f.ID)
		if err != nil {
			return nil, err
		}
		if uses(f.ID, active.Graph) {
			names = append(names, f.Name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// ListFlowVersions reads published revisions, newest first.
func (s *Service) ListFlowVersions(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.FlowID) ([]ports.FlowVersionView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionManageFlows, tenantID.String()); err != nil {
		return nil, err
	}
	var out []ports.FlowVersionView
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.flows.Versions(ctx, tx, tenantID, id)
		return err
	})
	return out, err
}

// ListHolidays returns the tenant's holiday calendar.
func (s *Service) ListHolidays(ctx context.Context, tenantID shareddomain.TenantID) (map[string]string, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionManageFlows, tenantID.String()); err != nil {
		return nil, err
	}
	var out map[string]string
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.flows.ListHolidays(ctx, tx, tenantID)
		return err
	})
	return out, err
}

// AddHoliday adds or renames a closed day.
func (s *Service) AddHoliday(ctx context.Context, tenantID shareddomain.TenantID, day, name string) error {
	actor, err := actorFrom(ctx)
	if err != nil {
		return err
	}
	if _, err := time.Parse("2006-01-02", day); err != nil {
		return fmt.Errorf("%w: day must be YYYY-MM-DD", ports.ErrInvalidInput)
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionManageFlows, tenantID.String()); err != nil {
		return err
	}
	return s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.flows.AddHoliday(ctx, tx, tenantID, day, name); err != nil {
			return err
		}
		return s.appendAuditEntry(ctx, tx, actor, tenantID, "holiday.added", "holiday", day, nil, map[string]any{"name": name})
	})
}

// DeleteHoliday removes a closed day.
func (s *Service) DeleteHoliday(ctx context.Context, tenantID shareddomain.TenantID, day string) error {
	actor, err := actorFrom(ctx)
	if err != nil {
		return err
	}
	if _, err := time.Parse("2006-01-02", day); err != nil {
		return fmt.Errorf("%w: day must be YYYY-MM-DD", ports.ErrInvalidInput)
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionManageFlows, tenantID.String()); err != nil {
		return err
	}
	return s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.flows.DeleteHoliday(ctx, tx, tenantID, day); err != nil {
			return err
		}
		return s.appendAuditEntry(ctx, tx, actor, tenantID, "holiday.removed", "holiday", day, nil, nil)
	})
}

// revisionSchemaGraph is the schema version of a published graph (design
// D1).
const revisionSchemaGraph = 2

// graphRefs answers the validator's lookups inside tx, the publishing
// tenant's RLS scope, through each aggregate's own store.
func (s *Service) graphRefs(tx pgx.Tx, tenantID shareddomain.TenantID) ivrflow.GraphRefs {
	return txGraphRefs{s: s, tx: tx, tenant: tenantID}
}

type txGraphRefs struct {
	s      *Service
	tx     pgx.Tx
	tenant shareddomain.TenantID
}

// Extension holds a key-share lock on the row until the publish commits, so a
// concurrent delete waits and then sees the revision (design D7).
func (r txGraphRefs) Extension(ctx context.Context, id shareddomain.ExtensionID) error {
	_, err := r.s.store.GetForKeyShare(ctx, r.tx, r.tenant, id)
	return err
}

// Schedule holds a key-share lock on the row until the publish commits, so a
// concurrent schedule delete waits and then sees the revision (design D7).
func (r txGraphRefs) Schedule(ctx context.Context, id uuid.UUID) error {
	if r.s.schedules == nil {
		return ports.ErrNotFound
	}
	_, err := r.s.schedules.GetForKeyShare(ctx, r.tx, r.tenant, id)
	return err
}

// ActiveFlow holds a key-share lock on every flow the walk enters until the
// publish commits, so a concurrent delete of one waits and then sees the
// revision (design D7).
func (r txGraphRefs) ActiveFlow(ctx context.Context, id shareddomain.FlowID) (domain.FlowGraph, error) {
	_, v, err := r.s.flows.GetForKeyShare(ctx, r.tx, r.tenant, id)
	return v.Graph, err
}

// ExternalAllowed applies the number rule of the fraud guard placement
// uses (domain.OutboundPolicy.Blocks). Suspension and spend caps are
// states, not rules about the number: they are re-checked when the call is
// placed (design D9).
func (r txGraphRefs) ExternalAllowed(ctx context.Context, number string) (bool, error) {
	if r.s.policies == nil {
		return true, nil
	}
	policy, err := r.s.policies.Get(ctx, r.tx, r.tenant)
	if err != nil {
		return false, err
	}
	return !policy.Blocks(number), nil
}

// Queue holds a key-share lock on the queue until the write commits, so a
// concurrent queue delete waits and then sees the revision or the queue
// naming it (pbx-queues design D3). Another tenant's queue is not found.
func (r txGraphRefs) Queue(ctx context.Context, id uuid.UUID) (bool, error) {
	if r.s.queues == nil {
		return false, ports.ErrNotFound
	}
	q, err := r.s.queues.GetQueueForKeyShare(ctx, r.tx, r.tenant, id)
	if err != nil {
		return false, err
	}
	return q.Config.Enabled, nil
}

// Mailbox holds a key-share lock on the mailbox until the write commits,
// so a concurrent DeleteExtension waits and then sees the revision or the
// queue naming its mailbox (pbx-voicemail design D3). Another tenant's
// mailbox is not found under RLS.
func (r txGraphRefs) Mailbox(ctx context.Context, id uuid.UUID) (bool, error) {
	if r.s.mailboxes == nil {
		return false, ports.ErrNotFound
	}
	mb, err := r.s.mailboxes.GetMailboxForKeyShare(ctx, r.tx, r.tenant, id)
	if err != nil {
		return false, err
	}
	return mb.Mailbox.Config.Enabled, nil
}

func flowView(f domain.Flow, v domain.FlowVersion) ports.FlowView {
	return ports.FlowView{ID: f.ID, Number: f.Number, Name: f.Name, ActiveVersion: f.ActiveVersion, Config: v.Config, Graph: v.Graph}
}
