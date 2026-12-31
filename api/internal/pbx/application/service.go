// Package application orchestrates pbx-core's use cases. It depends on
// pbx/domain and pbx/ports only — never on a concrete adapter
// (docs/hld/01-architecture.md §1.2) — and never on the media engine's
// vocabulary, which stops at pbx/acl/asterisk.
package application

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	identityapp "atsap-api/internal/identity/application"
	identitydomain "atsap-api/internal/identity/domain"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ivrflow"
	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// Actions this service authorizes against. They name what is being done,
// not who may do it — the role bindings decide that (LLD-02 §10.1,
// deny-by-default).
const (
	actionCreateExtension   = "extension.create"
	actionUpdateExtension   = "extension.update"
	actionDeleteExtension   = "extension.delete"
	actionReadExtension     = "extension.read"
	actionRotateSecret      = "extension.rotate_secret"
	actionAssignExtension   = "extension.assign"
	actionManageFlows       = "flow.manage"
	actionUnassignExtension = "extension.unassign"

	auditResourceType = "extension"
)

// PrincipalReader resolves a membership for an assignment. Identity's
// store implements it; pbx reads only the id, name and email it needs.
type PrincipalReader interface {
	GetPrincipal(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.PrincipalID) (identitydomain.Principal, error)
}

// Authorizer is the slice of identity this context needs: permission
// checks and audit writes. Narrower than the full IdentityService on
// purpose — pbx-core has no business issuing tokens.
type Authorizer interface {
	AuthorizeAction(ctx context.Context, principal shareddomain.PrincipalID, action, resource string) error
}

// AuditAppender writes an audit record inside a caller-owned
// transaction, so a mutation and the record of it commit together.
// Implemented by identity's store: audit_logs belongs to identity, and
// pbx-core must not write another context's table directly.
type AuditAppender interface {
	AppendAuditTx(ctx context.Context, tx pgx.Tx, entry identitydomain.AuditEntry) error
}

// Service implements ports.ConfigService.
type Service struct {
	pool        *corepostgres.Pool
	store       ports.ExtensionStore
	trunks      ports.TrunkStore
	routes      ports.RouteStore
	numbers     ports.InboundNumberStore
	emergency   ports.EmergencyStore
	extCap      ports.ExtensionCap
	trialLimits ports.TrialLimitsReader
	projector   ports.EndpointProjector
	authz       Authorizer
	audit       AuditAppender
	realm       string
	placement   *Placement
	inbound     *Inbound
	registrar   ports.SipRegistrar
	checker     ports.TrunkChecker
	alerter     ports.CarrierAlerter
	policies    ports.OutboundPolicyStore
	spend       ports.SpendStore
	attempts    ports.AttemptStore
	fraud       ports.FraudAlerter
	assignments ports.AssignmentStore
	principals  PrincipalReader
	flows       ports.FlowStore
	schedules   ports.ScheduleStore
	queues      ports.QueueStore
	agents      ports.AgentStore
	// queueEntries is set by WithQueueEntries: a goto queue joins the
	// caller (pbx-queues design D5).
	queueEntries *QueueEntryDeps
	zones        ports.TenantZones
	// mailboxes is set by WithMailboxes: every extension has a mailbox,
	// created and renamed with it (pbx-voicemail design D2).
	mailboxes ports.MailboxStore
	// vmDeposit is set by WithVoicemailDeposit: enables deposit sessions
	// when a flow or queue resolves a voicemail destination (task 3.4).
	vmDeposit *VoicemailDepositDeps
	// vmRetrieval is set by WithVoicemailRetrieval: enables phone retrieval
	// (*97/*98) and the voicemail_main flow destination kind (task 5.3).
	vmRetrieval *VoicemailRetrievalDeps
	flowGraphs  ivrflow.GraphValidator
	rand        io.Reader
	now         func() time.Time
}

var _ ports.ConfigService = (*Service)(nil)

// NewService wires the extension use cases.
//
// realm must be the SIP realm the engine is configured with: the
// credential digest is computed over it, so a mismatch produces
// credentials that can never authenticate (LLD-03 §7.3).
func NewService(
	pool *corepostgres.Pool,
	store ports.ExtensionStore,
	trunks ports.TrunkStore,
	routes ports.RouteStore,
	extCap ports.ExtensionCap,
	projector ports.EndpointProjector,
	authz Authorizer,
	audit AuditAppender,
	realm string,
) *Service {
	return &Service{
		pool:      pool,
		store:     store,
		trunks:    trunks,
		routes:    routes,
		extCap:    extCap,
		projector: projector,
		authz:     authz,
		audit:     audit,
		realm:     realm,
		// The kinds this release ships (design D2); a change that ships a
		// reserved kind enables it here.
		flowGraphs: ivrflow.NewGraphValidator(domain.NewDestinationRegistry()),
		rand:       rand.Reader,
		now:        func() time.Time { return time.Now().UTC() },
	}
}

// WithFlows wires IVR flow storage; without it, no DID routes to a flow.
func (s *Service) WithFlows(f ports.FlowStore) *Service {
	clone := *s
	clone.flows = f
	return &clone
}

// WithTrialLimits wires the self-signed-up trial limits
// (self-signup-google design D5). Unwired, no tenant has trial limits.
// Production always wires it.
func (s *Service) WithTrialLimits(r ports.TrialLimitsReader) *Service {
	clone := *s
	clone.trialLimits = r
	return &clone
}

// effectiveExtensionCap is the lower of the installation's cap and the
// tenant's trial cap, where 0 means none on that side, and whether the
// trial's is the one that binds. At equal caps the trial's is named: it
// is the limit the tenant can act on (by converting). Without trial
// limits wired, the installation's cap alone applies.
func (s *Service) effectiveExtensionCap(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, installation int) (int, bool, error) {
	if s.trialLimits == nil {
		return installation, false, nil
	}
	l, err := s.trialLimits.TrialLimits(ctx, tx, tenant)
	if err != nil {
		return 0, false, fmt.Errorf("read trial limits: %w", err)
	}
	if l.MaxExtensions > 0 && (installation == 0 || l.MaxExtensions <= installation) {
		return l.MaxExtensions, true, nil
	}
	return installation, false, nil
}

// trialOutbound reads the tenant's trial limits inside tx, for the
// outbound approval check of placement and trunk creation (design D5).
// Without trial limits wired, every tenant is approved.
func (s *Service) trialOutbound(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID) (ports.TrialLimits, error) {
	if s.trialLimits == nil {
		return ports.TrialLimits{OutboundApproved: true}, nil
	}
	l, err := s.trialLimits.TrialLimits(ctx, tx, tenant)
	if err != nil {
		return ports.TrialLimits{}, fmt.Errorf("read trial limits: %w", err)
	}
	return l, nil
}

// trialOutboundFor reads the trial limits only where they can matter: a
// trunk-bound destination that is not emergency. An emergency call or an
// internal one never reads the trial row, so a failure to read it can
// never refuse 112 (AC-08.3; self-signup-google design D5).
func (s *Service) trialOutboundFor(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, res domain.Resolution) (ports.TrialLimits, error) {
	if res.Emergency || res.Destination.Kind != domain.DestinationTrunk {
		return ports.TrialLimits{OutboundApproved: true}, nil
	}
	return s.trialOutbound(ctx, tx, tenant)
}

// WithMailboxes wires the voicemail mailbox store: CreateExtension then
// inserts the extension's mailbox in its own transaction, UpdateExtension
// keeps its name in step, and the `voicemail` flow destination kind is
// enabled (pbx-voicemail design D2, D3; task 3.4). `voicemail_main` is
// enabled once WithVoicemailRetrieval is also wired (task 5.3).
func (s *Service) WithMailboxes(m ports.MailboxStore) *Service {
	clone := *s
	clone.mailboxes = m
	clone.rebuildFlowGraphs()
	return &clone
}

// WithVoicemailDeposit wires the voicemail deposit session dependencies
// (message counts, hand-off journal, engine spool) used when a flow or
// queue routes a caller to a mailbox (pbx-voicemail task 3.4).
func (s *Service) WithVoicemailDeposit(d VoicemailDepositDeps) *Service {
	clone := *s
	cp := d
	clone.vmDeposit = &cp
	return &clone
}

// WithVoicemailRetrieval wires phone voicemail retrieval (*97/*98 and flow
// voicemail_main, pbx-voicemail task 5.3, design D1, D6, D9) and enables
// `voicemail_main` when mailboxes are also wired.
func (s *Service) WithVoicemailRetrieval(d VoicemailRetrievalDeps) *Service {
	clone := *s
	cp := d
	clone.vmRetrieval = &cp
	clone.rebuildFlowGraphs()
	return &clone
}

func (s *Service) rebuildFlowGraphs() {
	reg := domain.NewDestinationRegistry()
	if s.queues != nil {
		reg.Enable(domain.FlowDestQueue)
	}
	if s.mailboxes != nil {
		reg.Enable(domain.FlowDestVoicemail)
	}
	if s.mailboxes != nil && s.vmRetrieval != nil {
		reg.Enable(domain.FlowDestVoicemailMain)
	}
	s.flowGraphs = ivrflow.NewGraphValidator(reg)
}

// WithAssignments wires extension ownership (D-65).
func (s *Service) WithAssignments(a ports.AssignmentStore, p PrincipalReader) *Service {
	clone := *s
	clone.assignments, clone.principals = a, p
	return &clone
}

// WithFraudGuard wires the outbound fraud guard (D-85). Without it,
// placement keeps its configuration-only checks; production always wires
// it.
func (s *Service) WithFraudGuard(p ports.OutboundPolicyStore, sp ports.SpendStore, a ports.AttemptStore, alerter ports.FraudAlerter) *Service {
	clone := *s
	clone.policies, clone.spend, clone.attempts, clone.fraud = p, sp, a, alerter
	return &clone
}

// WithCarrierAlerter returns a copy that tells the operator when a
// call-driven health change fails a carrier (BR-08, D-80).
func (s *Service) WithCarrierAlerter(a ports.CarrierAlerter) *Service {
	clone := *s
	clone.alerter = a
	return &clone
}

// Actor is who is performing a mutation, for the audit trail.
type Actor struct {
	PrincipalID shareddomain.PrincipalID
}

// CreateExtension provisions an extension and makes it registrable.
//
// The domain row, the engine projection and the audit record are one
// transaction (design D1). If any of the three fails, none of them
// happened: the console cannot show an extension no phone could register
// to, and the engine cannot hold an endpoint the platform has no record
// of.
//
// Creation refuses with ports.ErrEntitlementExceeded once the tenant
// holds as many extensions as the licence allows. Only creation is
// capped: reads, updates, deletions, secret rotation and registration
// are never gated, and nothing existing is removed or deprovisioned when
// the cap falls below the count (AC-06.13).
func (s *Service) CreateExtension(ctx context.Context, cmd ports.CreateExtensionCommand) (ports.CreatedExtension, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return ports.CreatedExtension{}, err
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionCreateExtension, cmd.TenantID.String()); err != nil {
		return ports.CreatedExtension{}, err
	}

	now := s.now()
	ext := domain.Extension{
		ID:          shareddomain.NewExtensionID(),
		TenantID:    cmd.TenantID,
		Number:      cmd.Number,
		DisplayName: cmd.DisplayName,
		DeviceType:  cmd.DeviceType,
		Outbound:    domain.NormalizeOutboundClass(cmd.Outbound),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := ext.Validate(); err != nil {
		return ports.CreatedExtension{}, fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}

	// The identifier is derived from the extension id and serves as both
	// the engine object id and the SIP username, so the credential must
	// be computed over it (design D2).
	ext.AuthUsername = domain.EndpointIdentifier(ext.ID)
	secret, digest, err := domain.NewExtensionCredential(ext.AuthUsername, s.realm, s.rand)
	if err != nil {
		return ports.CreatedExtension{}, fmt.Errorf("generate credential: %w", err)
	}
	ext.SecretDigest = digest

	maxExtensions, err := s.extCap.MaxExtensions(ctx)
	if err != nil {
		return ports.CreatedExtension{}, fmt.Errorf("read extension cap: %w", err)
	}

	err = s.pool.WithTenant(ctx, cmd.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		// A trial's limit is read in this transaction, under a lock that
		// orders a concurrent conversion after it (self-signup-google
		// design D5). The effective cap is the lower of the two, where 0
		// means none on that side.
		limit, trialBinds, err := s.effectiveExtensionCap(ctx, tx, cmd.TenantID, maxExtensions)
		if err != nil {
			return err
		}
		// Inside the creation transaction, so the count and the insert
		// cannot be split by a concurrent creation (design Risks).
		if limit > 0 {
			count, err := s.store.CountForCreate(ctx, tx, cmd.TenantID)
			if err != nil {
				return err
			}
			if count >= limit {
				if trialBinds {
					return &ports.TrialExtensionLimitError{Max: limit}
				}
				return fmt.Errorf("extension cap %d reached: %w", limit, ports.ErrEntitlementExceeded)
			}
		}
		if err := s.store.Insert(ctx, tx, ext); err != nil {
			return err
		}
		if s.mailboxes != nil {
			mb := domain.NewMailbox(uuid.New(), ext)
			if err := s.mailboxes.InsertMailbox(ctx, tx, cmd.TenantID, mb); err != nil {
				return err
			}
			ext.MailboxID = mb.ID
		}
		if err := s.projector.ProjectExtension(ctx, tx, ext); err != nil {
			return err
		}
		return s.appendAudit(ctx, tx, actor, "extension.created", ext, nil, &ext)
	})
	if err != nil {
		return ports.CreatedExtension{}, err
	}

	// The plaintext is returned here and nowhere else, ever. It is not
	// persisted, not audited, and not retrievable by any later read — the
	// same contract IssueApiKey uses.
	return ports.CreatedExtension{
		Extension: viewOf(ext, domain.StatusNotRegistered),
		Secret:    secret,
	}, nil
}

// UpdateExtension changes an extension's mutable fields. The number is
// not among them: renumbering would silently orphan every device already
// provisioned against it, so it is a delete plus a create, visible to
// the operator.
func (s *Service) UpdateExtension(ctx context.Context, cmd ports.UpdateExtensionCommand) error {
	actor, err := actorFrom(ctx)
	if err != nil {
		return err
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionUpdateExtension, cmd.TenantID.String()); err != nil {
		return err
	}

	return s.pool.WithTenant(ctx, cmd.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		before, err := s.store.Get(ctx, tx, cmd.TenantID, cmd.ID)
		if err != nil {
			return err
		}

		after := before
		after.DisplayName = cmd.DisplayName
		after.DeviceType = cmd.DeviceType
		after.Outbound = domain.NormalizeOutboundClass(cmd.Outbound)
		after.UpdatedAt = s.now()
		if err := after.Validate(); err != nil {
			return fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
		}

		if err := s.store.Update(ctx, tx, after); err != nil {
			return err
		}
		if s.mailboxes != nil && after.DisplayName != before.DisplayName {
			if err := s.mailboxes.FollowExtension(ctx, tx, cmd.TenantID, after); err != nil {
				return err
			}
		}
		// Re-projected because device type selects the transport: a change
		// the engine never learns about is a change that did not happen.
		if err := s.projector.ProjectExtension(ctx, tx, after); err != nil {
			return err
		}
		return s.appendAudit(ctx, tx, actor, "extension.updated", after, &before, &after)
	})
}

// DeleteExtension removes an extension and deprovisions it.
//
// The store's delete runs first and fails closed on a row it did not
// remove (design D9). That ordering is the security control: the
// projection tables have no RLS, so RemoveExtension would happily delete
// another tenant's endpoint if it were ever reached with a foreign id.
// It is only reached after RLS has authorized the domain delete.
func (s *Service) DeleteExtension(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.ExtensionID) error {
	actor, err := actorFrom(ctx)
	if err != nil {
		return err
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionDeleteExtension, tenantID.String()); err != nil {
		return err
	}

	return s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		// Locked first: a publish naming the extension holds a key-share lock
		// until it commits, so the in-use check below sees its revision.
		before, err := s.store.GetForUpdate(ctx, tx, tenantID, id)
		if err != nil {
			return err
		}
		// An extension an active flow revision routes to stays (design
		// D7): deleting it would leave a published flow ringing nothing.
		// So does one a queue's destination names (pbx-queues D3).
		if err := s.refuseIfInUse(ctx, tx, tenantID, id); err != nil {
			return err
		}
		// The extension's DIDs leave with it, each audited, mirroring
		// trunk/route deletion (design D7). They go first: the
		// composite foreign key refuses the extension delete while a
		// number still points at it.
		if s.numbers != nil {
			removed, err := s.numbers.DeleteByExtension(ctx, tx, id)
			if err != nil {
				return err
			}
			for _, n := range removed {
				if err := s.appendAuditEntry(ctx, tx, actor, tenantID, "inbound_number.deleted",
					auditResourceInboundNumber, n.ID.String(), map[string]any{
						"number":       n.Number,
						"extension_id": n.ExtensionID.String(),
					}, nil); err != nil {
					return err
				}
			}
		}
		if err := s.store.Delete(ctx, tx, tenantID, id); err != nil {
			return err
		}
		if err := s.projector.RemoveExtension(ctx, tx, id); err != nil {
			return err
		}
		return s.appendAudit(ctx, tx, actor, "extension.deleted", before, &before, nil)
	})
}

// refuseIfInUse returns an *ports.ExtensionInUseError naming every flow
// whose active revision routes to the extension (design D7) and every
// queue whose overflow, no-agents or full destination is it (pbx-queues
// D3), or a *ports.MailboxInUseError when an active flow or queue routes
// to the extension's voicemail mailbox (pbx-voicemail design D3). A v1
// revision is read converted (D5), so its branches count too; inactive
// revisions are not consulted.
func (s *Service) refuseIfInUse(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.ExtensionID) error {
	target := domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: id.String()}
	flows, err := s.activeFlowsWhere(ctx, tx, tenantID, func(_ shareddomain.FlowID, g domain.FlowGraph) bool { return g.RoutesTo(target) })
	if err != nil {
		return err
	}
	queues, err := s.queuesRoutingTo(ctx, tx, tenantID, target)
	if err != nil {
		return err
	}
	if len(flows)+len(queues) > 0 {
		return &ports.ExtensionInUseError{Flows: flows, Queues: queues}
	}
	if s.mailboxes == nil {
		return nil
	}
	mb, err := s.mailboxes.GetMailboxByExtension(ctx, tx, tenantID, id)
	if errors.Is(err, ports.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	// Lock the mailbox row FOR UPDATE so a concurrent flow publish or queue
	// save holding FOR KEY SHARE on it commits before we check references.
	if _, err := s.mailboxes.GetMailboxForUpdate(ctx, tx, tenantID, mb.Mailbox.ID); err != nil {
		return err
	}
	mbFlows, err := s.activeFlowsWhere(ctx, tx, tenantID, func(_ shareddomain.FlowID, g domain.FlowGraph) bool {
		return g.RoutesToMailbox(mb.Mailbox.ID)
	})
	if err != nil {
		return err
	}
	mbQueues, err := s.queuesRoutingToMailbox(ctx, tx, tenantID, mb.Mailbox.ID)
	if err != nil || len(mbFlows)+len(mbQueues) == 0 {
		return err
	}
	return &ports.MailboxInUseError{Flows: mbFlows, Queues: mbQueues}
}

// GetExtension reads one extension, with its live registration state.
func (s *Service) GetExtension(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.ExtensionID) (ports.ExtensionView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return ports.ExtensionView{}, err
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionReadExtension, tenantID.String()); err != nil {
		return ports.ExtensionView{}, err
	}

	var ext domain.Extension
	if err := s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ext, err = s.store.Get(ctx, tx, tenantID, id)
		return err
	}); err != nil {
		return ports.ExtensionView{}, err
	}

	status, err := s.projector.RegistrationStatus(ctx, []shareddomain.ExtensionID{ext.ID})
	if err != nil {
		return ports.ExtensionView{}, err
	}
	view := viewOf(ext, statusOr(status, ext.ID))
	if err := s.attachAssignment(ctx, tenantID, &view); err != nil {
		return ports.ExtensionView{}, err
	}
	return view, nil
}

// ListExtensions returns one page of the tenant's extensions.
//
// Registration state is fetched for the whole page in one call, not per
// row: a per-row lookup would make one screen N queries against engine
// state.
func (s *Service) ListExtensions(ctx context.Context, tenantID shareddomain.TenantID, page ports.Page) ([]ports.ExtensionView, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionReadExtension, tenantID.String()); err != nil {
		return nil, err
	}

	var extensions []domain.Extension
	if err := s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		extensions, err = s.store.List(ctx, tx, tenantID, page)
		return err
	}); err != nil {
		return nil, err
	}
	if len(extensions) == 0 {
		return nil, nil
	}

	ids := make([]shareddomain.ExtensionID, 0, len(extensions))
	for _, e := range extensions {
		ids = append(ids, e.ID)
	}
	status, err := s.projector.RegistrationStatus(ctx, ids)
	if err != nil {
		return nil, err
	}

	views := make([]ports.ExtensionView, 0, len(extensions))
	for _, e := range extensions {
		views = append(views, viewOf(e, statusOr(status, e.ID)))
	}
	if err := s.attachAssignments(ctx, tenantID, views); err != nil {
		return nil, err
	}
	return views, nil
}

// RegenerateSecret issues a new credential for an existing extension.
// The previous secret stops authenticating the moment this commits —
// there is no grace period, because two live credentials for one
// extension is precisely the state a rotation exists to end.
func (s *Service) RegenerateSecret(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.ExtensionID) (ports.CreatedExtension, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return ports.CreatedExtension{}, err
	}
	if err := s.authz.AuthorizeAction(ctx, actor.PrincipalID, actionRotateSecret, tenantID.String()); err != nil {
		return ports.CreatedExtension{}, err
	}

	var (
		updated domain.Extension
		secret  string
	)
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		before, err := s.store.Get(ctx, tx, tenantID, id)
		if err != nil {
			return err
		}

		plaintext, digest, err := domain.NewExtensionCredential(before.AuthUsername, s.realm, s.rand)
		if err != nil {
			return fmt.Errorf("generate credential: %w", err)
		}

		updated = before
		updated.SecretDigest = digest
		updated.UpdatedAt = s.now()
		secret = plaintext

		if err := s.store.Update(ctx, tx, updated); err != nil {
			return err
		}
		if err := s.projector.ProjectExtension(ctx, tx, updated); err != nil {
			return err
		}
		return s.appendAudit(ctx, tx, actor, "extension.secret_rotated", updated, &before, &updated)
	})
	if err != nil {
		return ports.CreatedExtension{}, err
	}

	return ports.CreatedExtension{
		Extension: viewOf(updated, domain.StatusNotRegistered),
		Secret:    secret,
	}, nil
}

// --- helpers ---------------------------------------------------------

// appendAudit records one mutation inside the caller's transaction.
//
// Redaction happens HERE, at construction, not at the log sink: a filter
// applied on the way out only works if every call site remembers to use
// it, and the one that forgets is the one that leaks. auditState is the
// only thing that ever renders an Extension for audit, and it has no
// path to the digest.
func (s *Service) appendAudit(
	ctx context.Context, tx pgx.Tx, actor Actor,
	action string, subject domain.Extension,
	before, after *domain.Extension,
) error {
	return s.appendAuditEntry(ctx, tx, actor, subject.TenantID, action, auditResourceType,
		subject.ID.String(), auditState(before), auditState(after))
}

// appendAuditEntry writes one audit row from states already rendered by
// a redacting constructor (auditState, trunkAuditState, routeAuditState).
// It never renders a domain value itself, so it has no path to a secret.
func (s *Service) appendAuditEntry(
	ctx context.Context, tx pgx.Tx, actor Actor, tenantID shareddomain.TenantID,
	action, resourceType, resourceID string, before, after map[string]any,
) error {
	entry := identitydomain.NewAuditEntry(
		tenantID,
		uuid.UUID(actor.PrincipalID),
		identitydomain.ActorPrincipal,
		action, resourceType, resourceID,
		before, after,
		nil, s.now(),
	)
	return s.audit.AppendAuditTx(ctx, tx, entry)
}

// auditState renders the fields of an extension that may be recorded.
//
// SecretDigest is absent BY CONSTRUCTION — not filtered, absent. There is
// no branch here that could include it, so no future edit re-enables it
// by accident. identity's NewAuditEntry additionally redacts anything
// credential-shaped by key name, so this is belt and braces: the field
// never reaches the constructor, and the constructor would strip it if it
// did (LLD-03 §10.4).
func auditState(e *domain.Extension) map[string]any {
	if e == nil {
		return nil
	}
	return map[string]any{
		"extension_id":  e.ID.String(),
		"number":        e.Number,
		"display_name":  e.DisplayName,
		"auth_username": e.AuthUsername,
		"device_type":   string(e.DeviceType),
	}
}

// viewOf converts a domain extension into what a caller may see. The
// digest never crosses this boundary, and neither does the engine's own
// notion of the extension.
func viewOf(e domain.Extension, status domain.RegistrationStatus) ports.ExtensionView {
	return ports.ExtensionView{
		ID:           e.ID,
		Number:       e.Number,
		DisplayName:  e.DisplayName,
		AuthUsername: e.AuthUsername,
		DeviceType:   e.DeviceType,
		Outbound:     e.Outbound,
		Registration: status,
	}
}

// statusOr supplies the NOT_REGISTERED default. The projector reports
// only what is registered; absence means no current contact, and that
// default belongs here rather than in the ACL, which should not be
// guessing about extensions it was not asked about.
func statusOr(m map[shareddomain.ExtensionID]domain.RegistrationStatus, id shareddomain.ExtensionID) domain.RegistrationStatus {
	if s, ok := m[id]; ok {
		return s
	}
	return domain.StatusNotRegistered
}

// actorFrom reads the authenticated principal from the request context.
// A missing one is a programming error in the wiring, not a permission
// decision, so it fails loudly rather than defaulting to anonymous.
func actorFrom(ctx context.Context) (Actor, error) {
	tc, ok := identityapp.TenantContextFrom(ctx)
	if !ok || tc == nil {
		return Actor{}, fmt.Errorf("%w: no authenticated principal in context", identityports.ErrPermissionDenied)
	}
	return Actor{PrincipalID: tc.PrincipalID}, nil
}
