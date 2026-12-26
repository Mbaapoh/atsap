//go:build integration

package application_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identityapp "atsap-api/internal/identity/application"
	identitydomain "atsap-api/internal/identity/domain"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// roleAuthorizer decides by the default role table (identity
// DefaultPermissions), so these tests exercise the D10 grants rather than
// a yes-or-no fake.
type roleAuthorizer struct {
	mu    sync.Mutex
	roles map[shareddomain.PrincipalID]string
}

func (r *roleAuthorizer) AuthorizeAction(_ context.Context, p shareddomain.PrincipalID, action, _ string) error {
	r.mu.Lock()
	role := r.roles[p]
	r.mu.Unlock()
	for _, perm := range identityapp.DefaultPermissions[role] {
		if perm == action || perm == identitydomain.Wildcard {
			return nil
		}
	}
	return identityports.ErrPermissionDenied
}

// fakeRegistrations is the observed registration read, faked at the port.
type fakeRegistrations struct {
	mu         sync.Mutex
	registered map[shareddomain.ExtensionID]bool
}

func (f *fakeRegistrations) set(id shareddomain.ExtensionID, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.registered[id] = on
}

func (f *fakeRegistrations) RegistrationStatus(_ context.Context, ids []shareddomain.ExtensionID) (map[shareddomain.ExtensionID]domain.RegistrationStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[shareddomain.ExtensionID]domain.RegistrationStatus{}
	for _, id := range ids {
		if f.registered[id] {
			out[id] = domain.StatusRegistered
		}
	}
	return out, nil
}

type agentHarness struct {
	*harness
	agents *application.AgentService
	store  *pbxpg.AgentStore
	roles  *roleAuthorizer
	regs   *fakeRegistrations
	clock  *testClock
}

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newAgentHarness(t *testing.T) *agentHarness {
	t.Helper()
	h := newHarness(t)
	roles := &roleAuthorizer{roles: map[shareddomain.PrincipalID]string{}}
	regs := &fakeRegistrations{registered: map[shareddomain.ExtensionID]bool{}}
	clock := &testClock{now: time.Now().UTC()}
	store := pbxpg.NewAgentStore()
	svc := application.NewAgentService(h.pool, application.AgentDeps{
		Agents:        store,
		Extensions:    pbxpg.NewStore(),
		Assignments:   pbxpg.NewAssignmentStore(),
		Registrations: regs,
		Principals:    h.identity,
		Authz:         roles,
		Audit:         h.identity,
		Events:        pbxpg.NewQueueEventStore(),
		Now:           clock.Now,
	})
	return &agentHarness{harness: h, agents: svc, store: store, roles: roles, regs: regs, clock: clock}
}

// member creates a membership with role and returns its id and a request
// context authenticated as it.
func (h *agentHarness) member(t *testing.T, name, role string) (shareddomain.PrincipalID, context.Context) {
	t.Helper()
	user := identitydomain.User{ID: identitydomain.NewUserID(), Email: uuid.NewString() + "@example.test", DisplayName: name,
		Status: identitydomain.UserActive, CreatedAt: time.Now().UTC()}
	require.NoError(t, h.identity.CreateUser(context.Background(), user))
	p := identitydomain.Principal{ID: shareddomain.NewPrincipalID(), TenantID: h.tenant, UserID: user.ID, Role: role,
		Status: identitydomain.PrincipalActive, CreatedAt: time.Now().UTC()}
	require.NoError(t, h.identity.CreatePrincipal(context.Background(), p))
	h.roles.mu.Lock()
	h.roles.roles[p.ID] = role
	h.roles.mu.Unlock()
	ctx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: h.tenant, PrincipalID: p.ID})
	return p.ID, ctx
}

// agent makes p an agent profile with the tenant's seeded reasons, as
// AddQueueMember will (task 2.3).
func (h *agentHarness) agent(t *testing.T, p shareddomain.PrincipalID) {
	t.Helper()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		if err := h.store.SeedAgentDefaults(ctx, tx, h.tenant); err != nil {
			return err
		}
		return h.store.EnsureAgent(ctx, tx, h.tenant, p)
	}))
}

// owned creates an extension owned by p, registered or not.
func (h *agentHarness) owned(t *testing.T, number string, p shareddomain.PrincipalID, registered bool) shareddomain.ExtensionID {
	t.Helper()
	ext := h.create(t, number)
	require.NoError(t, h.svc.AssignExtension(h.ctx, ports.AssignExtensionCommand{
		TenantID: h.tenant, ExtensionID: ext.Extension.ID, PrincipalID: p,
	}))
	h.regs.set(ext.Extension.ID, registered)
	return ext.Extension.ID
}

func (h *agentHarness) record(t *testing.T, p shareddomain.PrincipalID) ports.AgentRecord {
	t.Helper()
	var rec ports.AgentRecord
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		rec, err = h.store.GetAgent(ctx, tx, h.tenant, p)
		return err
	}))
	return rec
}

// busy logs p in and moves them Reserved then Busy, as the dispatcher and
// QueueOutcome.Answered will.
func (h *agentHarness) busy(pctx context.Context, t *testing.T, p shareddomain.PrincipalID) uuid.UUID {
	t.Helper()
	_, err := h.agents.LoginAgent(pctx, h.tenant, "")
	require.NoError(t, err)
	ref := uuid.New()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, ok, err := h.store.Reserve(ctx, tx, h.tenant, p, ports.AgentReservation{ID: uuid.New(), Kind: "queue", Ref: ref, TTL: time.Minute})
		require.True(t, ok)
		return err
	}))
	_, err = h.agents.Apply(context.Background(), h.tenant, p, domain.AgentEvent{Kind: domain.EvOfferAnswered, Ref: ref.String()}, application.ApplyOptions{})
	require.NoError(t, err)
	return ref
}

func (h *agentHarness) auditCount(t *testing.T, action string) int {
	t.Helper()
	return h.countTenantRow(t, `SELECT count(*) FROM audit_logs WHERE action = $1`, action)
}

// listen subscribes to acd_wake on a dedicated connection.
func (h *agentHarness) listen(t *testing.T) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), testDatabaseURL(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	_, err = conn.Exec(context.Background(), `LISTEN acd_wake`)
	require.NoError(t, err)
	return conn
}

func nextWake(t *testing.T, conn *pgx.Conn) (string, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	n, err := conn.WaitForNotification(ctx)
	if err != nil {
		return "", false
	}
	return n.Payload, true
}

// Scenario "Logging in makes the agent ready": the owned, registered
// extension is the login extension; the row carries it and logged_in_at,
// and the commit wakes the tenant's dispatchers (design D2; the payload is
// tenant:* until queue memberships exist in task 2.3).
func TestLoginAgent_OwnedRegisteredExtensionIsReady(t *testing.T) {
	h := newAgentHarness(t)
	p, pctx := h.member(t, "Ana Ndip", "AGENT")
	h.agent(t, p)
	ext := h.owned(t, "1001", p, true)
	conn := h.listen(t)

	view, err := h.agents.LoginAgent(pctx, h.tenant, "")
	require.NoError(t, err)
	assert.Equal(t, domain.AgentReady, view.Record.Agent.State)
	assert.Equal(t, "1001", view.ExtensionNumber)
	assert.Equal(t, "Ana Ndip", view.DisplayName)

	rec := h.record(t, p)
	assert.Equal(t, ext.String(), rec.Agent.ExtensionID)
	assert.False(t, rec.Agent.LoggedInAt.IsZero())
	assert.Equal(t, domain.AgentReady, rec.Agent.State)

	payload, ok := nextWake(t, conn)
	require.True(t, ok, "moving into Ready sends acd_wake on commit")
	assert.Equal(t, h.tenant.String()+":*", payload)
}

// login_state = not_ready lands in NotReady(login), with no wake.
func TestLoginAgent_TenantLoginNotReadyIsNotReadyLogin(t *testing.T) {
	h := newAgentHarness(t)
	p, pctx := h.member(t, "Ana Ndip", "AGENT")
	h.agent(t, p)
	h.owned(t, "1001", p, true)
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return h.store.UpdateAgentSettings(ctx, tx, h.tenant, ports.AgentSettings{LoginNotReady: true, OfflineGraceSeconds: 60})
	}))
	conn := h.listen(t)

	view, err := h.agents.LoginAgent(pctx, h.tenant, "")
	require.NoError(t, err)
	assert.Equal(t, domain.AgentNotReady, view.Record.Agent.State)
	assert.Equal(t, domain.ReasonLogin, view.Record.Agent.Reason)
	assert.NotEmpty(t, view.ReasonLabel)
	_, woke := nextWake(t, conn)
	assert.False(t, woke, "only a move into Ready wakes the dispatchers")
}

// Scenario "An extension with no phone connected is refused": the refusal
// names the extension and nothing is written.
func TestLoginAgent_UnregisteredExtensionRefusedNamingIt(t *testing.T) {
	h := newAgentHarness(t)
	p, pctx := h.member(t, "Ana Ndip", "AGENT")
	h.agent(t, p)
	h.owned(t, "1001", p, false)

	_, err := h.agents.LoginAgent(pctx, h.tenant, "")
	require.ErrorIs(t, err, ports.ErrExtensionNotRegistered)
	var refusal *ports.AgentExtensionError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, "1001", refusal.Number)
	assert.Equal(t, domain.AgentLoggedOut, h.record(t, p).Agent.State)
}

// Several owned extensions need a choice; one the caller does not own is
// refused naming it.
func TestLoginAgent_ChoiceAndOwnership(t *testing.T) {
	h := newAgentHarness(t)
	p, pctx := h.member(t, "Ana Ndip", "AGENT")
	other, _ := h.member(t, "Ben Tabe", "AGENT")
	h.agent(t, p)
	h.owned(t, "1001", p, true)
	second := h.owned(t, "1002", p, true)
	foreign := h.owned(t, "1003", other, true)

	_, err := h.agents.LoginAgent(pctx, h.tenant, "")
	require.ErrorIs(t, err, ports.ErrAgentChooseExtension)

	_, err = h.agents.LoginAgent(pctx, h.tenant, foreign.String())
	require.ErrorIs(t, err, ports.ErrExtensionNotOwned)
	require.ErrorIs(t, err, identityports.ErrPermissionDenied)
	var refusal *ports.AgentExtensionError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, "1003", refusal.Number)

	view, err := h.agents.LoginAgent(pctx, h.tenant, second.String())
	require.NoError(t, err)
	assert.Equal(t, "1002", view.ExtensionNumber)
}

// Scenario "One extension serves one logged-in agent": the refusal names
// the agent already logged in there.
func TestLoginAgent_ExtensionInUseNamesTheAgent(t *testing.T) {
	h := newAgentHarness(t)
	ana, anaCtx := h.member(t, "Ana Ndip", "AGENT")
	ben, benCtx := h.member(t, "Ben Tabe", "AGENT")
	h.agent(t, ana)
	h.agent(t, ben)
	ext := h.owned(t, "1001", ana, true)
	_, err := h.agents.LoginAgent(anaCtx, h.tenant, "")
	require.NoError(t, err)
	// The extension changes owner while Ana is still logged in at it.
	require.NoError(t, h.svc.AssignExtension(h.ctx, ports.AssignExtensionCommand{TenantID: h.tenant, ExtensionID: ext, PrincipalID: ben}))

	_, err = h.agents.LoginAgent(benCtx, h.tenant, "")
	require.ErrorIs(t, err, ports.ErrAgentExtensionTaken)
	var refusal *ports.AgentExtensionError
	require.ErrorAs(t, err, &refusal)
	assert.Equal(t, "1001", refusal.Number)
	assert.Equal(t, "Ana Ndip", refusal.Holder)
}

// A disabled membership cannot log in; a member with no agent profile is
// not an agent; a member without pbx.agent.self is refused.
func TestLoginAgent_PreconditionsOnTheMember(t *testing.T) {
	h := newAgentHarness(t)
	p, pctx := h.member(t, "Ana Ndip", "AGENT")
	h.owned(t, "1001", p, true)

	_, err := h.agents.LoginAgent(pctx, h.tenant, "")
	require.ErrorIs(t, err, ports.ErrNotFound, "no agent profile")

	h.agent(t, p)
	require.NoError(t, h.identity.SetPrincipalStatus(context.Background(), h.tenant, p, identitydomain.PrincipalDisabled))
	_, err = h.agents.LoginAgent(pctx, h.tenant, "")
	require.ErrorIs(t, err, identityports.ErrPermissionDenied)

	nobody, nctx := h.member(t, "No Role", "")
	h.agent(t, nobody)
	_, err = h.agents.LoginAgent(nctx, h.tenant, "")
	require.ErrorIs(t, err, identityports.ErrPermissionDenied)
}

// An agent's own changes: not ready with a tenant reason, ready, logout.
// None of them is audited (D-65), and the stale version is refused.
func TestSetAgentState_SelfChangesAreNotAudited(t *testing.T) {
	h := newAgentHarness(t)
	p, pctx := h.member(t, "Ana Ndip", "AGENT")
	h.agent(t, p)
	h.owned(t, "1001", p, true)
	_, err := h.agents.LoginAgent(pctx, h.tenant, "")
	require.NoError(t, err)

	view, err := h.agents.SetAgentState(pctx, ports.SetAgentStateCommand{TenantID: h.tenant, Reason: "LUNCH"})
	require.NoError(t, err)
	assert.Equal(t, domain.AgentNotReady, view.Record.Agent.State)
	assert.Equal(t, "Lunch", view.ReasonLabel)

	stale := view.Record.Version - 1
	_, err = h.agents.SetAgentState(pctx, ports.SetAgentStateCommand{TenantID: h.tenant, Ready: true, ExpectedVersion: &stale})
	require.ErrorIs(t, err, ports.ErrAgentStale)

	_, err = h.agents.SetAgentState(pctx, ports.SetAgentStateCommand{TenantID: h.tenant, Reason: "NOPE"})
	require.ErrorIs(t, err, domain.ErrAgentReasonNotSelectable)
	_, err = h.agents.SetAgentState(pctx, ports.SetAgentStateCommand{TenantID: h.tenant, Reason: domain.ReasonMissed})
	require.ErrorIs(t, err, domain.ErrAgentReasonNotSelectable, "a system reason is never selectable")

	current := view.Record.Version
	view, err = h.agents.SetAgentState(pctx, ports.SetAgentStateCommand{TenantID: h.tenant, Ready: true, ExpectedVersion: &current})
	require.NoError(t, err)
	assert.Equal(t, domain.AgentReady, view.Record.Agent.State)

	_, err = h.agents.FinishWrapUp(pctx, h.tenant)
	require.ErrorIs(t, err, ports.ErrAgentNotInWrapUp)

	view, err = h.agents.LogoutAgent(pctx, h.tenant, shareddomain.PrincipalID{})
	require.NoError(t, err)
	assert.Equal(t, domain.AgentLoggedOut, view.Record.Agent.State)
	assert.Empty(t, view.ExtensionNumber)

	got, err := h.agents.GetMyAgent(pctx, h.tenant)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentLoggedOut, got.Record.Agent.State)
	assert.Zero(t, h.auditCount(t, "agent.state_forced")+h.auditCount(t, "agent.logout_forced"))
}

// Scenario "An agent cannot change another agent".
func TestApply_AgentRoleCannotTargetAnotherPrincipal(t *testing.T) {
	h := newAgentHarness(t)
	ana, anaCtx := h.member(t, "Ana Ndip", "AGENT")
	ben, benCtx := h.member(t, "Ben Tabe", "AGENT")
	h.agent(t, ana)
	h.agent(t, ben)
	h.owned(t, "1002", ben, true)
	_, err := h.agents.LoginAgent(benCtx, h.tenant, "")
	require.NoError(t, err)
	before := h.record(t, ben)

	_, err = h.agents.SetAgentState(anaCtx, ports.SetAgentStateCommand{TenantID: h.tenant, Target: ben, Reason: "LUNCH"})
	require.ErrorIs(t, err, ports.ErrAgentNotSupervised)
	require.ErrorIs(t, err, identityports.ErrPermissionDenied)
	_, err = h.agents.LogoutAgent(anaCtx, h.tenant, ben)
	require.ErrorIs(t, err, ports.ErrAgentNotSupervised)

	assert.Equal(t, before.Version, h.record(t, ben).Version, "nothing was written")
}

// Scenario "An administrator forces an agent not ready": while Busy it is
// pending, the call continues, and the force is audited with actor,
// target, from and to. Ready is never forced.
func TestApply_AdminForceNotReadyWhileBusyIsPendingAndAudited(t *testing.T) {
	h := newAgentHarness(t)
	admin, adminCtx := h.member(t, "Admin", "TENANT_ADMIN")
	ben, benCtx := h.member(t, "Ben Tabe", "AGENT")
	h.agent(t, ben)
	h.owned(t, "1002", ben, true)
	h.busy(benCtx, t, ben)

	view, err := h.agents.SetAgentState(adminCtx, ports.SetAgentStateCommand{TenantID: h.tenant, Target: ben, Reason: "LUNCH"})
	require.NoError(t, err)
	assert.Equal(t, domain.AgentBusy, view.Record.Agent.State, "INV-03: the call continues")
	assert.Equal(t, domain.AgentNotReady, view.Record.Agent.PendingState)
	assert.Equal(t, "LUNCH", view.Record.Agent.PendingReason)

	var actor, resource string
	var before, after map[string]any
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT actor_id::text, resource_id, before_state, after_state FROM audit_logs
			WHERE action = 'agent.state_forced'`).Scan(&actor, &resource, &before, &after)
	}))
	assert.Equal(t, admin.String(), actor)
	assert.Equal(t, ben.String(), resource)
	assert.Equal(t, "Busy", before["state"])
	assert.Equal(t, "NotReady", after["pending_state"])

	_, err = h.agents.SetAgentState(adminCtx, ports.SetAgentStateCommand{TenantID: h.tenant, Target: ben, Ready: true})
	require.ErrorIs(t, err, ports.ErrAgentReadyByOther)

	view, err = h.agents.LogoutAgent(adminCtx, h.tenant, ben)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentLoggedOut, view.Record.Agent.PendingState)
	assert.Equal(t, 1, h.auditCount(t, "agent.logout_forced"))

	_, err = h.agents.LogoutAgent(adminCtx, h.tenant, shareddomain.NewPrincipalID())
	require.ErrorIs(t, err, ports.ErrNotFound)
}

// Apply is the one lock-compute-write path for system events: a stale
// reservation reference is refused and the row is unchanged.
func TestApply_SystemEventsUseTheStateMachine(t *testing.T) {
	h := newAgentHarness(t)
	ben, benCtx := h.member(t, "Ben Tabe", "AGENT")
	h.agent(t, ben)
	h.owned(t, "1002", ben, true)
	ref := h.busy(benCtx, t, ben)

	_, err := h.agents.Apply(context.Background(), h.tenant, ben, domain.AgentEvent{Kind: domain.EvWorkEnded, Ref: uuid.NewString()}, application.ApplyOptions{})
	require.ErrorIs(t, err, domain.ErrIllegalTransition)

	rec, err := h.agents.Apply(context.Background(), h.tenant, ben, domain.AgentEvent{Kind: domain.EvWorkEnded, Ref: ref.String()},
		application.ApplyOptions{WrapUpSeconds: 15})
	require.NoError(t, err)
	assert.Equal(t, domain.AgentWrapUp, rec.Agent.State)

	view, err := h.agents.FinishWrapUp(benCtx, h.tenant)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentReady, view.Record.Agent.State)
}
