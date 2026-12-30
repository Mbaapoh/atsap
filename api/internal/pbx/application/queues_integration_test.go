//go:build integration

package application_test

import (
	"context"
	"errors"
	"fmt"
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

// queueHarness is the flow harness (which wires queues, as production
// does) plus people to make members of.
type queueHarness struct {
	*flowHarness
}

func newQueueHarness(t *testing.T) *queueHarness {
	t.Helper()
	return &queueHarness{flowHarness: newFlowHarness(t)}
}

func newQueueConfig(name string) domain.QueueConfig {
	c := domain.DefaultQueueConfig()
	c.Name = name
	c.Overflow = &domain.FlowDestination{Kind: domain.FlowDestHangup}
	return c
}

func queueDest(id uuid.UUID, priority int) *domain.FlowDestination {
	return &domain.FlowDestination{Kind: domain.FlowDestQueue, Ref: domain.QueueRef{QueueID: id, Priority: priority}.String()}
}

func (h *queueHarness) createQueue(t *testing.T, cfg domain.QueueConfig) ports.QueueView {
	t.Helper()
	q, err := h.svc.CreateQueue(h.ctx, ports.CreateQueueCommand{TenantID: h.tenant, Config: cfg})
	require.NoError(t, err)
	return q
}

// person creates a membership of the tenant named name.
func (h *queueHarness) person(t *testing.T, name string) shareddomain.PrincipalID {
	t.Helper()
	user := identitydomain.User{ID: identitydomain.NewUserID(), Email: uuid.NewString() + "@example.test", DisplayName: name,
		Status: identitydomain.UserActive, CreatedAt: time.Now().UTC()}
	require.NoError(t, h.identity.CreateUser(context.Background(), user))
	p := identitydomain.Principal{ID: shareddomain.NewPrincipalID(), TenantID: h.tenant, UserID: user.ID, Role: "AGENT",
		Status: identitydomain.PrincipalActive, CreatedAt: time.Now().UTC()}
	require.NoError(t, h.identity.CreatePrincipal(context.Background(), p))
	return p.ID
}

// withExtension gives p an extension of their own.
func (h *queueHarness) withExtension(t *testing.T, p shareddomain.PrincipalID, number string) shareddomain.ExtensionID {
	t.Helper()
	ext := h.createExtension(t, number)
	require.NoError(t, h.svc.AssignExtension(h.ctx, ports.AssignExtensionCommand{TenantID: h.tenant, ExtensionID: ext.Extension.ID, PrincipalID: p}))
	return ext.Extension.ID
}

func (h *queueHarness) addMember(p shareddomain.PrincipalID, q uuid.UUID, position int) (ports.QueueMemberView, error) {
	return h.svc.AddQueueMember(h.ctx, ports.QueueMemberCommand{TenantID: h.tenant, QueueID: q, PrincipalID: p, Position: position, Enabled: true})
}

func (h *queueHarness) auditCount(t *testing.T, action string) int {
	t.Helper()
	return h.countTenantRow(t, `SELECT count(*) FROM audit_logs WHERE action = $1`, action)
}

// Queue CRUD (task 2.3): create, read, list, update and delete, each write
// audited; an update replaces the settings and moves the etag.
func TestQueues_CRUDIsAudited(t *testing.T) {
	h := newQueueHarness(t)
	cfg := newQueueConfig("Support")
	cfg.Number = "600"
	q := h.createQueue(t, cfg)
	assert.Equal(t, cfg, q.Config)
	assert.NotEmpty(t, q.ETag)
	assert.Equal(t, 1, h.auditCount(t, "queue.created"))

	got, members, err := h.svc.GetQueue(h.ctx, h.tenant, q.ID)
	require.NoError(t, err)
	assert.Equal(t, q, got)
	assert.Empty(t, members)

	cfg.Name, cfg.RingSeconds = "Support desk", 25
	updated, err := h.svc.UpdateQueue(h.ctx, ports.UpdateQueueCommand{TenantID: h.tenant, QueueID: q.ID, Config: cfg, ETag: q.ETag})
	require.NoError(t, err)
	assert.Equal(t, "Support desk", updated.Config.Name)
	assert.NotEqual(t, q.ETag, updated.ETag, "the etag moves with the settings")
	assert.Equal(t, 1, h.auditCount(t, "queue.updated"))

	h.createQueue(t, newQueueConfig("Billing"))
	list, err := h.svc.ListQueues(h.ctx, h.tenant)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "Billing", list[0].Config.Name, "ordered by name")

	require.NoError(t, h.svc.DeleteQueue(h.ctx, h.tenant, q.ID))
	assert.Equal(t, 1, h.auditCount(t, "queue.deleted"))
	_, _, err = h.svc.GetQueue(h.ctx, h.tenant, q.ID)
	assert.ErrorIs(t, err, ports.ErrNotFound)

	// Refusals change nothing and are not audited.
	_, err = h.svc.CreateQueue(h.ctx, ports.CreateQueueCommand{TenantID: h.tenant, Config: newQueueConfig("Billing")})
	assert.ErrorIs(t, err, ports.ErrQueueNameTaken)
	bad := newQueueConfig("Bad")
	bad.Overflow = nil
	_, err = h.svc.CreateQueue(h.ctx, ports.CreateQueueCommand{TenantID: h.tenant, Config: bad})
	assert.ErrorIs(t, err, ports.ErrInvalidInput)
	assert.ErrorIs(t, err, domain.ErrQueueOverflowRequired)
	assert.Equal(t, 2, h.auditCount(t, "queue.created"), "refused creates are not audited")
}

// Scenario "Concurrent edits are detected", through the service.
func TestUpdateQueue_StaleEtagRefused(t *testing.T) {
	h := newQueueHarness(t)
	q := h.createQueue(t, newQueueConfig("Support"))
	cfg := q.Config
	cfg.Name = "First"
	_, err := h.svc.UpdateQueue(h.ctx, ports.UpdateQueueCommand{TenantID: h.tenant, QueueID: q.ID, Config: cfg, ETag: q.ETag})
	require.NoError(t, err)
	cfg.Name = "Second"
	_, err = h.svc.UpdateQueue(h.ctx, ports.UpdateQueueCommand{TenantID: h.tenant, QueueID: q.ID, Config: cfg, ETag: q.ETag})
	assert.ErrorIs(t, err, ports.ErrQueueStale)
	_, err = h.svc.UpdateQueue(h.ctx, ports.UpdateQueueCommand{TenantID: h.tenant, QueueID: q.ID, Config: cfg, ETag: "garbage"})
	assert.ErrorIs(t, err, ports.ErrQueueStale)
	_, err = h.svc.UpdateQueue(h.ctx, ports.UpdateQueueCommand{TenantID: h.tenant, QueueID: q.ID, Config: cfg, ETag: ""})
	assert.ErrorIs(t, err, ports.ErrInvalidInput)
	got, _, err := h.svc.GetQueue(h.ctx, h.tenant, q.ID)
	require.NoError(t, err)
	assert.Equal(t, "First", got.Config.Name)
}

// Scenario "A queue cannot overflow to itself": itself, and a chain across
// queues that closes a cycle, are refused at save and nothing is saved.
func TestUpdateQueue_OverflowCycleAcrossQueuesRefusedNothingSaved(t *testing.T) {
	h := newQueueHarness(t)
	a := h.createQueue(t, newQueueConfig("A"))
	bCfg := newQueueConfig("B")
	bCfg.Overflow = queueDest(a.ID, 0)
	b := h.createQueue(t, bCfg)

	self := a.Config
	self.Overflow = queueDest(a.ID, 3)
	_, err := h.svc.UpdateQueue(h.ctx, ports.UpdateQueueCommand{TenantID: h.tenant, QueueID: a.ID, Config: self, ETag: a.ETag})
	assert.ErrorIs(t, err, domain.ErrQueueSelfOverflow)

	cycle := a.Config
	cycle.Full = queueDest(b.ID, 0)
	_, err = h.svc.UpdateQueue(h.ctx, ports.UpdateQueueCommand{TenantID: h.tenant, QueueID: a.ID, Config: cycle, ETag: a.ETag})
	assert.ErrorIs(t, err, domain.ErrQueueOverflowCycle)

	got, _, err := h.svc.GetQueue(h.ctx, h.tenant, a.ID)
	require.NoError(t, err)
	assert.Equal(t, a, got, "nothing is saved")
	assert.Zero(t, h.auditCount(t, "queue.updated"))
}

// Design D3: a queue's destinations get the same per-aggregate checks as
// a flow's goto. A missing, disabled or other tenant's queue, a missing
// extension or flow, and an external number the outbound policy refuses
// are refused naming the destination; nothing is saved.
func TestQueueDestinations_MissingDisabledOrForeignRefused(t *testing.T) {
	h := newQueueHarness(t)
	disabledCfg := newQueueConfig("Closed")
	disabledCfg.Enabled = false
	disabled := h.createQueue(t, disabledCfg)

	other := identitydomain.Tenant{ID: shareddomain.NewTenantID(), Name: "Globex", Status: identitydomain.TenantActive, ResidencyZone: "EU"}
	require.NoError(t, h.identity.CreateTenant(context.Background(), other, 0))
	otherCtx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: other.ID, PrincipalID: shareddomain.NewPrincipalID()})
	foreign, err := h.svc.CreateQueue(otherCtx, ports.CreateQueueCommand{TenantID: other.ID, Config: newQueueConfig("Globex queue")})
	require.NoError(t, err)

	policy := domain.DefaultOutboundPolicy()
	policy.BlockedPrefixes = []string{"+44"}
	require.NoError(t, h.svc.SetOutboundPolicy(h.ctx, ports.SetOutboundPolicyCommand{TenantID: h.tenant, Policy: policy}))

	cases := map[string]struct {
		dest  *domain.FlowDestination
		cause error
	}{
		"missing queue":  {queueDest(uuid.New(), 0), domain.ErrGraphQueueNotFound},
		"disabled queue": {queueDest(disabled.ID, 0), domain.ErrGraphQueueDisabled},
		"foreign queue":  {queueDest(foreign.ID, 0), domain.ErrGraphQueueNotFound},
		"extension":      {&domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: shareddomain.NewExtensionID().String()}, domain.ErrGraphExtensionNotFound},
		"flow":           {&domain.FlowDestination{Kind: domain.FlowDestFlow, Ref: shareddomain.NewFlowID().String()}, domain.ErrGraphFlowNotFound},
		"external":       {&domain.FlowDestination{Kind: domain.FlowDestExternal, Ref: "+442079460000"}, domain.ErrGraphExternalRefused},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := newQueueConfig("Q " + name)
			cfg.NoAgents = tc.dest
			_, err := h.svc.CreateQueue(h.ctx, ports.CreateQueueCommand{TenantID: h.tenant, Config: cfg})
			require.ErrorIs(t, err, tc.cause)
			var de *ports.QueueDestinationError
			require.True(t, errors.As(err, &de))
			assert.Equal(t, "no_agents_destination", de.Field)
			assert.NotContains(t, err.Error(), "Globex")
		})
	}
	list, err := h.svc.ListQueues(h.ctx, h.tenant)
	require.NoError(t, err)
	assert.Len(t, list, 1, "only the disabled queue exists")

	// Existing targets are accepted.
	ext := h.createExtension(t, "1300")
	ok := newQueueConfig("Good")
	ok.Overflow = &domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: ext.Extension.ID.String()}
	ok.Full = &domain.FlowDestination{Kind: domain.FlowDestExternal, Ref: "+237670000000"}
	enabled := h.createQueue(t, newQueueConfig("Open"))
	ok.NoAgents = queueDest(enabled.ID, 9)
	h.createQueue(t, ok)
}

// Scenario "Adding a member creates their agent profile": the member is
// listed with the penalty and position, has a LoggedOut agent profile,
// and the tenant's five reason codes and settings row are seeded.
func TestAddQueueMember_CreatesLoggedOutAgentAndSeedsReasons(t *testing.T) {
	h := newQueueHarness(t)
	q := h.createQueue(t, newQueueConfig("Support"))
	ana := h.person(t, "Ana Ndip")
	h.withExtension(t, ana, "1001")
	assert.Zero(t, h.countTenantRow(t, `SELECT count(*) FROM agent_reason_codes`))

	m, err := h.svc.AddQueueMember(h.ctx, ports.QueueMemberCommand{TenantID: h.tenant, QueueID: q.ID, PrincipalID: ana, Position: 2, Penalty: 3, Enabled: true})
	require.NoError(t, err)
	assert.Equal(t, "Ana Ndip", m.DisplayName)
	assert.Equal(t, 2, m.Position)
	assert.Equal(t, 3, m.Penalty)
	assert.Equal(t, 1, h.auditCount(t, "queue.member_added"))

	_, members, err := h.svc.GetQueue(h.ctx, h.tenant, q.ID)
	require.NoError(t, err)
	require.Len(t, members, 1)
	assert.Equal(t, ports.QueueMemberView{DisplayName: "Ana Ndip", QueueMemberRecord: ports.QueueMemberRecord{PrincipalID: ana, Position: 2, Penalty: 3, Enabled: true}}, members[0])

	var state string
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT state FROM agents WHERE principal_id = $1`, ana.String()).Scan(&state)
	}))
	assert.Equal(t, "LoggedOut", state)
	assert.Equal(t, 5, h.countTenantRow(t, `SELECT count(*) FROM agent_reason_codes`))
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM tenant_agent_settings`))

	// A second queue reuses the profile and seeds nothing twice.
	q2 := h.createQueue(t, newQueueConfig("Sales"))
	_, err = h.addMember(ana, q2.ID, 1)
	require.NoError(t, err)
	assert.Equal(t, 5, h.countTenantRow(t, `SELECT count(*) FROM agent_reason_codes`))

	// Already a member; position taken; member update and removal, audited.
	_, err = h.addMember(ana, q.ID, 9)
	var me *ports.QueueMemberError
	require.True(t, errors.As(err, &me))
	assert.ErrorIs(t, err, ports.ErrQueueMemberExists)
	assert.Equal(t, "Ana Ndip", me.Name)
	ben := h.person(t, "Ben Tabe")
	h.withExtension(t, ben, "1002")
	_, err = h.addMember(ben, q.ID, 2)
	assert.ErrorIs(t, err, ports.ErrQueuePositionTaken)

	updated, err := h.svc.UpdateQueueMember(h.ctx, ports.QueueMemberCommand{TenantID: h.tenant, QueueID: q.ID, PrincipalID: ana, Position: 4, Penalty: 0, Enabled: false})
	require.NoError(t, err)
	assert.Equal(t, 4, updated.Position)
	assert.False(t, updated.Enabled)
	assert.Equal(t, 1, h.auditCount(t, "queue.member_updated"))
	require.NoError(t, h.svc.RemoveQueueMember(h.ctx, h.tenant, q.ID, ana))
	assert.Equal(t, 1, h.auditCount(t, "queue.member_removed"))
	assert.ErrorIs(t, h.svc.RemoveQueueMember(h.ctx, h.tenant, q.ID, ana), ports.ErrQueueMemberNotFound)
	_, err = h.svc.UpdateQueueMember(h.ctx, ports.QueueMemberCommand{TenantID: h.tenant, QueueID: q.ID, PrincipalID: ana, Position: 4})
	assert.ErrorIs(t, err, ports.ErrQueueMemberNotFound)

	// Ranges are refused naming the field.
	for _, cmd := range []ports.QueueMemberCommand{
		{TenantID: h.tenant, QueueID: q.ID, PrincipalID: ben, Position: 0},
		{TenantID: h.tenant, QueueID: q.ID, PrincipalID: ben, Position: 501},
		{TenantID: h.tenant, QueueID: q.ID, PrincipalID: ben, Position: 3, Penalty: 10},
	} {
		_, err := h.svc.AddQueueMember(h.ctx, cmd)
		var fe *domain.QueueFieldError
		assert.True(t, errors.As(err, &fe), "%+v: %v", cmd, err)
	}
}

// Scenario "A member without an extension is refused": the refusal names
// the person and nothing is created; an unknown person and an unknown
// queue are not found.
func TestAddQueueMember_NoOwnedExtensionRefusedNamingPerson(t *testing.T) {
	h := newQueueHarness(t)
	q := h.createQueue(t, newQueueConfig("Support"))
	ana := h.person(t, "Ana Ndip")

	_, err := h.addMember(ana, q.ID, 1)
	require.ErrorIs(t, err, ports.ErrQueueMemberNoExtension)
	var me *ports.QueueMemberError
	require.True(t, errors.As(err, &me))
	assert.Equal(t, "Ana Ndip", me.Name)
	assert.Zero(t, h.countTenantRow(t, `SELECT count(*) FROM agents`), "no agent profile")
	assert.Zero(t, h.countTenantRow(t, `SELECT count(*) FROM agent_reason_codes`), "nothing seeded")
	assert.Zero(t, h.auditCount(t, "queue.member_added"))

	_, err = h.addMember(shareddomain.NewPrincipalID(), q.ID, 1)
	assert.ErrorIs(t, err, ports.ErrQueueUserNotFound)
	h.withExtension(t, ana, "1001")
	_, err = h.addMember(ana, uuid.New(), 1)
	assert.ErrorIs(t, err, ports.ErrQueueNotFound)
}

// The 1.3 as-built note, completed: AgentMemberships reads queue_members,
// so login refuses a person in no queue, the acd_wake payload names the
// member's real queues, and an agent left in no queue is logged out by
// the sweeper.
func TestQueueMemberships_DriveLoginWakeAndSweep(t *testing.T) {
	h := newQueueHarness(t)
	regs := &fakeRegistrations{registered: map[shareddomain.ExtensionID]bool{}}
	queues := pbxpg.NewQueueStore()
	agentStore := pbxpg.NewAgentStore()
	agents := application.NewAgentService(h.pool, application.AgentDeps{
		Agents: agentStore, Extensions: pbxpg.NewStore(), Assignments: pbxpg.NewAssignmentStore(),
		Registrations: regs, Principals: h.identity, Authz: h.authz, Audit: h.identity, Memberships: queues,
	})

	ana := h.person(t, "Ana Ndip")
	ext := h.withExtension(t, ana, "1001")
	regs.registered[ext] = true
	anaCtx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: h.tenant, PrincipalID: ana})

	// A profile with no membership (left over from a removed queue).
	q := h.createQueue(t, newQueueConfig("Support"))
	_, err := h.addMember(ana, q.ID, 1)
	require.NoError(t, err)
	require.NoError(t, h.svc.RemoveQueueMember(h.ctx, h.tenant, q.ID, ana))
	_, err = agents.LoginAgent(anaCtx, h.tenant, "")
	require.ErrorIs(t, err, domain.ErrAgentNotInAnyQueue)

	q2 := h.createQueue(t, newQueueConfig("Sales"))
	_, err = h.addMember(ana, q.ID, 1)
	require.NoError(t, err)
	_, err = h.addMember(ana, q2.ID, 1)
	require.NoError(t, err)

	conn, err := pgx.Connect(context.Background(), testDatabaseURL(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	_, err = conn.Exec(context.Background(), `LISTEN acd_wake`)
	require.NoError(t, err)

	view, err := agents.LoginAgent(anaCtx, h.tenant, "")
	require.NoError(t, err)
	assert.Equal(t, domain.AgentReady, view.Record.Agent.State)
	var payloads []string
	for range 2 {
		p, ok := nextWake(t, conn)
		require.True(t, ok)
		payloads = append(payloads, p)
	}
	assert.ElementsMatch(t, []string{h.tenant.String() + ":" + q.ID.String(), h.tenant.String() + ":" + q2.ID.String()}, payloads)

	// Removed from both queues: the sweeper logs the idle agent out.
	require.NoError(t, h.svc.RemoveQueueMember(h.ctx, h.tenant, q.ID, ana))
	sweeper := application.NewAgentSweeper(agents, pbxpg.NewAgentSweepStore(h.pool), quiet())
	require.NoError(t, sweeper.Sweep(context.Background(), time.Now()))
	got, err := agents.GetMyAgent(anaCtx, h.tenant)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentReady, got.Record.Agent.State, "still a member of Sales")
	require.NoError(t, h.svc.RemoveQueueMember(h.ctx, h.tenant, q2.ID, ana))
	require.NoError(t, sweeper.Sweep(context.Background(), time.Now()))
	got, err = agents.GetMyAgent(anaCtx, h.tenant)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentLoggedOut, got.Record.Agent.State, "in no queue")
}

// Scenario "Deleting a queue a flow uses" (task 2.4, design D3): refused
// naming the flows whose active revision enters it, at any priority; an
// inactive revision does not block. The queue remains.
func TestDeleteQueue_UsedByActiveRevisionRefusedNamingFlow(t *testing.T) {
	h := newQueueHarness(t)
	q := h.createQueue(t, newQueueConfig("Support"))
	user := h.createFlow(t, "4701")
	require.NoError(t, h.publishCandidate(t, user.ID, graphDoc("main", map[string]string{
		"main": menuNode(`"1":"q"`),
		"q":    gotoNode("queue", domain.QueueRef{QueueID: q.ID, Priority: 3}.String()),
	})))
	old := h.createFlow(t, "4702")
	require.NoError(t, h.publishCandidate(t, old.ID, graphDoc("q", map[string]string{"q": gotoNode("queue", domain.QueueRef{QueueID: q.ID}.String())})))
	_, err := h.svc.RollbackFlow(h.ctx, h.tenant, old.ID, 1)
	require.NoError(t, err)

	err = h.svc.DeleteQueue(h.ctx, h.tenant, q.ID)
	require.ErrorIs(t, err, ports.ErrQueueInUse)
	var inUse *ports.QueueInUseError
	require.True(t, errors.As(err, &inUse))
	assert.Equal(t, []string{"Flow 4701"}, inUse.Flows)
	assert.Zero(t, inUse.Waiting)
	assert.Empty(t, inUse.Queues)
	_, _, err = h.svc.GetQueue(h.ctx, h.tenant, q.ID)
	require.NoError(t, err, "the queue remains")
	assert.Zero(t, h.auditCount(t, "queue.deleted"))

	require.NoError(t, h.publishCandidate(t, user.ID, graphDoc("bye", map[string]string{"bye": hangupNode})))
	require.NoError(t, h.svc.DeleteQueue(h.ctx, h.tenant, q.ID))
}

// 2.0c contract note: a queue another queue's overflow, no-agents or full
// destination names cannot be deleted; the refusal names those queues.
func TestDeleteQueue_OtherQueuesSendingCallersRefusedNamingThem(t *testing.T) {
	h := newQueueHarness(t)
	target := h.createQueue(t, newQueueConfig("Target"))
	viaOverflow := newQueueConfig("Sales")
	viaOverflow.Overflow = queueDest(target.ID, 0)
	h.createQueue(t, viaOverflow)
	viaFull := newQueueConfig("Billing")
	viaFull.Full = queueDest(target.ID, 5)
	h.createQueue(t, viaFull)
	h.createQueue(t, newQueueConfig("Unrelated"))

	err := h.svc.DeleteQueue(h.ctx, h.tenant, target.ID)
	var inUse *ports.QueueInUseError
	require.True(t, errors.As(err, &inUse), "%v", err)
	assert.Equal(t, []string{"Billing", "Sales"}, inUse.Queues)
	assert.Empty(t, inUse.Flows)
}

// pbx-queues review (integrity): an extension or flow a queue's overflow,
// no-agents or full destination names cannot be deleted; the refusal names
// the queues, and the delete goes through once no queue names it. Queue
// saves read each target FOR KEY SHARE and the deletes lock the row FOR
// UPDATE first, so the two serialize on the target row.
func TestDeleteExtensionAndFlow_NamedByQueueDestinationRefusedNamingQueues(t *testing.T) {
	h := newQueueHarness(t)
	ext := h.createExtension(t, "1400")
	flow := h.createFlow(t, "4801")
	extDest := &domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: ext.Extension.ID.String()}
	flowDest := &domain.FlowDestination{Kind: domain.FlowDestFlow, Ref: flow.ID.String()}

	sales := newQueueConfig("Sales")
	sales.Overflow = extDest
	salesQ := h.createQueue(t, sales)
	billing := newQueueConfig("Billing")
	billing.Full = extDest
	billing.NoAgents = flowDest
	billingQ := h.createQueue(t, billing)
	h.createQueue(t, newQueueConfig("Unrelated"))

	err := h.svc.DeleteExtension(h.ctx, h.tenant, ext.Extension.ID)
	require.ErrorIs(t, err, ports.ErrExtensionInUse)
	var extInUse *ports.ExtensionInUseError
	require.True(t, errors.As(err, &extInUse))
	assert.Equal(t, []string{"Billing", "Sales"}, extInUse.Queues)
	assert.Empty(t, extInUse.Flows)
	_, err = h.svc.GetExtension(h.ctx, h.tenant, ext.Extension.ID)
	require.NoError(t, err, "the extension remains")

	err = h.svc.DeleteFlow(h.ctx, h.tenant, flow.ID)
	require.ErrorIs(t, err, ports.ErrFlowInUse)
	var flowInUse *ports.FlowInUseError
	require.True(t, errors.As(err, &flowInUse))
	assert.Equal(t, []string{"Billing"}, flowInUse.Queues)
	assert.Empty(t, flowInUse.Flows)

	// Pointing the queues elsewhere releases both.
	for _, q := range []struct {
		view ports.QueueView
		cfg  domain.QueueConfig
	}{{salesQ, newQueueConfig("Sales")}, {billingQ, newQueueConfig("Billing")}} {
		_, err := h.svc.UpdateQueue(h.ctx, ports.UpdateQueueCommand{TenantID: h.tenant, QueueID: q.view.ID, Config: q.cfg, ETag: q.view.ETag})
		require.NoError(t, err)
	}
	require.NoError(t, h.svc.DeleteFlow(h.ctx, h.tenant, flow.ID))
	require.NoError(t, h.svc.DeleteExtension(h.ctx, h.tenant, ext.Extension.ID))
}

// pbx-queues review: the 200-queue limit is counted under a per-tenant
// advisory lock, so two concurrent creates cannot both pass the count.
// The holder takes the lock and inserts the 200th queue; the other create
// waits on the lock, then sees 200 and is refused.
func TestCreateQueue_LimitCountSerializesOnTheTenantLock(t *testing.T) {
	h := newQueueHarness(t)
	queues := pbxpg.NewQueueStore()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		for i := range domain.MaxQueuesPerTenant - 1 {
			cfg := newQueueConfig(fmt.Sprintf("Q%03d", i))
			if err := queues.CreateQueue(ctx, tx, h.tenant, ports.QueueRecord{ID: uuid.New(), Config: cfg, Version: 1}); err != nil {
				return err
			}
		}
		return nil
	}))

	done := make(chan error, 1)
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		if err := queues.LockQueueCount(ctx, tx, h.tenant); err != nil {
			return err
		}
		if err := queues.CreateQueue(ctx, tx, h.tenant, ports.QueueRecord{ID: uuid.New(), Config: newQueueConfig("Last"), Version: 1}); err != nil {
			return err
		}
		go func() {
			_, err := h.svc.CreateQueue(h.ctx, ports.CreateQueueCommand{TenantID: h.tenant, Config: newQueueConfig("One too many")})
			done <- err
		}()
		h.waitForLockWaiter(t, done)
		return nil
	}))
	require.ErrorIs(t, receive(t, done), ports.ErrQueueLimit)
	list, err := h.svc.ListQueues(h.ctx, h.tenant)
	require.NoError(t, err)
	assert.Len(t, list, domain.MaxQueuesPerTenant)
}

// Scenario "A queue with waiting callers cannot be deleted": the count of
// live (waiting or offered) entries refuses the delete; an ended entry
// does not count; once none is live the delete goes through.
func TestDeleteQueue_LiveEntriesRefusedWithCount(t *testing.T) {
	h := newQueueHarness(t)
	q := h.createQueue(t, newQueueConfig("Support"))
	entries := pbxpg.NewQueueEntryStore()
	join := func() uuid.UUID {
		id := uuid.New()
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			e := ports.QueueEntry{QueueID: q.ID, CallID: uuid.New()}
			e.ID = id
			_, err := entries.JoinEntry(ctx, tx, h.tenant, e)
			return err
		}))
		return id
	}
	closeEntry := func(id uuid.UUID) {
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := entries.CloseEntry(ctx, tx, h.tenant, id, ports.QueueEntryClose{Status: domain.EntryAbandoned, EndReason: domain.EndReasonAbandoned})
			return err
		}))
	}
	waiting, offered, ended := join(), join(), join()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := entries.ClaimEntry(ctx, tx, h.tenant, offered, uuid.New(), []shareddomain.PrincipalID{shareddomain.NewPrincipalID()})
		return err
	}))
	closeEntry(ended)
	other := join()

	err := h.svc.DeleteQueue(h.ctx, h.tenant, q.ID)
	require.ErrorIs(t, err, ports.ErrQueueInUse)
	var inUse *ports.QueueInUseError
	require.True(t, errors.As(err, &inUse), "%v", err)
	assert.Equal(t, 3, inUse.Waiting, "waiting and offered entries count; the ended one does not")
	assert.Empty(t, inUse.Flows)
	assert.Empty(t, inUse.Queues)
	_, _, err = h.svc.GetQueue(h.ctx, h.tenant, q.ID)
	require.NoError(t, err, "the queue remains")
	assert.Zero(t, h.auditCount(t, "queue.deleted"))

	for _, id := range []uuid.UUID{waiting, offered, other} {
		closeEntry(id)
	}
	require.NoError(t, h.svc.DeleteQueue(h.ctx, h.tenant, q.ID))
	assert.Equal(t, 1, h.auditCount(t, "queue.deleted"))
}

// A deleted queue keeps its members' agent profiles, and an unknown or
// other tenant's queue is not found.
func TestDeleteQueue_KeepsAgentProfiles(t *testing.T) {
	h := newQueueHarness(t)
	q := h.createQueue(t, newQueueConfig("Support"))
	ana := h.person(t, "Ana Ndip")
	h.withExtension(t, ana, "1001")
	_, err := h.addMember(ana, q.ID, 1)
	require.NoError(t, err)
	require.NoError(t, h.svc.DeleteQueue(h.ctx, h.tenant, q.ID))
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM agents`))
	assert.Zero(t, h.countTenantRow(t, `SELECT count(*) FROM queue_members`))
	assert.ErrorIs(t, h.svc.DeleteQueue(h.ctx, h.tenant, q.ID), ports.ErrNotFound)
}

// Design D10: writes need pbx.queue.write, reads pbx.queue.read or
// pbx.queue.write; a refused caller changes nothing.
func TestQueues_PermissionsChecked(t *testing.T) {
	h := newQueueHarness(t)
	q := h.createQueue(t, newQueueConfig("Support"))
	h.authz.calls = nil
	h.authz.deny = identityports.ErrPermissionDenied

	_, err := h.svc.CreateQueue(h.ctx, ports.CreateQueueCommand{TenantID: h.tenant, Config: newQueueConfig("Sales")})
	assert.ErrorIs(t, err, identityports.ErrPermissionDenied)
	assert.ErrorIs(t, h.svc.DeleteQueue(h.ctx, h.tenant, q.ID), identityports.ErrPermissionDenied)
	_, err = h.svc.ListQueues(h.ctx, h.tenant)
	assert.ErrorIs(t, err, identityports.ErrPermissionDenied)
	assert.Contains(t, h.authz.calls, "pbx.queue.write on "+h.tenant.String())
	assert.Contains(t, h.authz.calls, "pbx.queue.read on "+h.tenant.String())

	h.authz.deny = nil
	list, err := h.svc.ListQueues(h.ctx, h.tenant)
	require.NoError(t, err)
	assert.Len(t, list, 1, "nothing was created or deleted")
}

// Spec "Queues are isolated per tenant", through the service: another
// tenant's queue id is not found for read, update, delete and members.
func TestQueues_OtherTenantQueueIsNotFound(t *testing.T) {
	h := newQueueHarness(t)
	q := h.createQueue(t, newQueueConfig("Support"))
	other := identitydomain.Tenant{ID: shareddomain.NewTenantID(), Name: "Globex", Status: identitydomain.TenantActive, ResidencyZone: "EU"}
	require.NoError(t, h.identity.CreateTenant(context.Background(), other, 0))
	otherCtx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: other.ID, PrincipalID: shareddomain.NewPrincipalID()})

	_, _, err := h.svc.GetQueue(otherCtx, other.ID, q.ID)
	assert.ErrorIs(t, err, ports.ErrNotFound)
	_, err = h.svc.UpdateQueue(otherCtx, ports.UpdateQueueCommand{TenantID: other.ID, QueueID: q.ID, Config: newQueueConfig("X"), ETag: q.ETag})
	assert.ErrorIs(t, err, ports.ErrNotFound)
	assert.ErrorIs(t, h.svc.DeleteQueue(otherCtx, other.ID, q.ID), ports.ErrNotFound)
	assert.ErrorIs(t, h.svc.RemoveQueueMember(otherCtx, other.ID, q.ID, shareddomain.NewPrincipalID()), ports.ErrNotFound)
	list, err := h.svc.ListQueues(otherCtx, other.ID)
	require.NoError(t, err)
	assert.Empty(t, list)
}

// Design D3 lock pattern: DeleteQueue locks the queue FOR UPDATE before
// its in-use check, and publish validation reads an entered queue FOR KEY
// SHARE, so the two serialize on the queue row.
func TestQueueDeleteAndPublish_SerializeOnTheQueueRow(t *testing.T) {
	h := newQueueHarness(t)
	queues := pbxpg.NewQueueStore()

	t.Run("a delete waits for a publish holding the key-share lock, then refuses", func(t *testing.T) {
		q := h.createQueue(t, newQueueConfig("Q1"))
		referrer := h.createFlow(t, "4721")
		done := make(chan error, 1)
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := queues.GetQueueForKeyShare(ctx, tx, h.tenant, q.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_start_minute, business_end_minute, schema_version, graph, published_by)
				VALUES ($1, $2, 2, 0, 0, 2, $3::jsonb, $4)`, h.tenant.String(), referrer.ID.String(),
				graphDoc("q", map[string]string{"q": gotoNode("queue", domain.QueueRef{QueueID: q.ID}.String())}), uuid.New()); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE ivr_flows SET active_version = 2 WHERE id = $1`, referrer.ID.String()); err != nil {
				return err
			}
			go func() { done <- h.svc.DeleteQueue(h.ctx, h.tenant, q.ID) }()
			h.waitForLockWaiter(t, done)
			return nil
		}))
		err := receive(t, done)
		require.ErrorIs(t, err, ports.ErrQueueInUse, "the delete re-checks after the publish commits")
	})

	t.Run("a publish entering the queue waits for a delete holding it, then refuses", func(t *testing.T) {
		q := h.createQueue(t, newQueueConfig("Q2"))
		referrer := h.createFlow(t, "4722")
		done := make(chan error, 1)
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := queues.GetQueueForUpdate(ctx, tx, h.tenant, q.ID); err != nil {
				return err
			}
			go func() {
				done <- h.publishCandidate(t, referrer.ID, graphDoc("q", map[string]string{"q": gotoNode("queue", domain.QueueRef{QueueID: q.ID}.String())}))
			}()
			h.waitForLockWaiter(t, done)
			return queues.DeleteQueue(ctx, tx, h.tenant, q.ID)
		}))
		err := receive(t, done)
		require.ErrorIs(t, err, ports.ErrInvalidInput, "validation re-reads after the delete commits")
		assert.ErrorIs(t, err, domain.ErrGraphQueueNotFound)
	})
}

// GetMyAgent lists the agent's member queues by name, with the callers
// waiting in each (0 until queue entries exist, task 3.2) and whether the
// membership is enabled (the 2.0c GetMyAgentResponse.queues field).
func TestGetMyAgent_ListsMemberQueuesByName(t *testing.T) {
	h := newQueueHarness(t)
	agents := application.NewAgentService(h.pool, application.AgentDeps{
		Agents: pbxpg.NewAgentStore(), Extensions: pbxpg.NewStore(), Assignments: pbxpg.NewAssignmentStore(),
		Registrations: &fakeRegistrations{registered: map[shareddomain.ExtensionID]bool{}},
		Principals:    h.identity, Authz: h.authz, Audit: h.identity, Memberships: pbxpg.NewQueueStore(),
	})
	ana := h.person(t, "Ana Ndip")
	h.withExtension(t, ana, "1001")
	anaCtx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: h.tenant, PrincipalID: ana})

	support := h.createQueue(t, newQueueConfig("Support"))
	sales := h.createQueue(t, newQueueConfig("Sales"))
	h.createQueue(t, newQueueConfig("Billing"))
	_, err := h.addMember(ana, support.ID, 1)
	require.NoError(t, err)
	_, err = h.svc.AddQueueMember(h.ctx, ports.QueueMemberCommand{TenantID: h.tenant, QueueID: sales.ID, PrincipalID: ana, Position: 1, Penalty: 0, Enabled: false})
	require.NoError(t, err)

	got, err := agents.GetMyAgent(anaCtx, h.tenant)
	require.NoError(t, err)
	assert.Equal(t, []ports.AgentQueueView{
		{QueueID: sales.ID, Name: "Sales", Waiting: 0, Enabled: false},
		{QueueID: support.ID, Name: "Support", Waiting: 0, Enabled: true},
	}, got.Queues)
}

// pbx-voicemail 3.4 (coverage.md, "A queue's mailbox destination must exist"):
// saving a queue whose overflow, no-agents or full destination names a missing,
// disabled or other-tenant mailbox is refused naming the field; an enabled
// mailbox saves cleanly and blocks DeleteExtension with MailboxInUse.
func TestSaveQueue_MissingOrOtherTenantMailboxRefusedNamingField(t *testing.T) {
	h := newQueueHarness(t)
	ext := h.createExtension(t, "1530")
	mbStore := pbxpg.NewMailboxStore()

	var mb ports.MailboxRecord
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		mb, err = mbStore.GetMailboxByExtension(ctx, tx, h.tenant, ext.Extension.ID)
		return err
	}))

	// Missing mailbox in overflow -> refused naming overflow_destination.
	cfg := newQueueConfig("VM Missing")
	cfg.Overflow = &domain.FlowDestination{
		Kind: domain.FlowDestVoicemail,
		Ref:  domain.VoicemailRef{MailboxID: uuid.New()}.String(),
	}
	_, err := h.svc.CreateQueue(h.ctx, ports.CreateQueueCommand{TenantID: h.tenant, Config: cfg})
	var destErr *ports.QueueDestinationError
	require.ErrorAs(t, err, &destErr)
	assert.Equal(t, "overflow_destination", destErr.Field)
	assert.ErrorIs(t, destErr.Err, domain.ErrGraphMailboxNotFound)

	// Other tenant's mailbox in no_agents -> refused identically naming no_agents_destination.
	otherID, otherCtx := h.otherTenant(t)
	theirExt, err := h.svc.CreateExtension(otherCtx, ports.CreateExtensionCommand{
		TenantID: otherID, Number: "1531", DisplayName: "OtherQ", DeviceType: domain.DeviceSIP,
	})
	require.NoError(t, err)
	var theirMB ports.MailboxRecord
	require.NoError(t, h.pool.WithTenant(context.Background(), otherID, func(ctx context.Context, tx pgx.Tx) error {
		var rerr error
		theirMB, rerr = mbStore.GetMailboxByExtension(ctx, tx, otherID, theirExt.Extension.ID)
		return rerr
	}))
	cfg = newQueueConfig("VM Foreign")
	cfg.NoAgents = &domain.FlowDestination{
		Kind: domain.FlowDestVoicemail,
		Ref:  domain.VoicemailRef{MailboxID: theirMB.Mailbox.ID}.String(),
	}
	_, err = h.svc.CreateQueue(h.ctx, ports.CreateQueueCommand{TenantID: h.tenant, Config: cfg})
	require.ErrorAs(t, err, &destErr)
	assert.Equal(t, "no_agents_destination", destErr.Field)
	assert.ErrorIs(t, destErr.Err, domain.ErrGraphMailboxNotFound)

	// Enabled mailbox saves cleanly and blocks DeleteExtension with MailboxInUse.
	cfg = newQueueConfig("VM Enabled")
	cfg.Overflow = &domain.FlowDestination{
		Kind: domain.FlowDestVoicemail,
		Ref:  domain.VoicemailRef{MailboxID: mb.Mailbox.ID}.String(),
	}
	q, err := h.svc.CreateQueue(h.ctx, ports.CreateQueueCommand{TenantID: h.tenant, Config: cfg})
	require.NoError(t, err)
	assert.Equal(t, domain.FlowDestVoicemail, q.Config.Overflow.Kind)

	err = h.svc.DeleteExtension(h.ctx, h.tenant, ext.Extension.ID)
	require.ErrorIs(t, err, ports.ErrMailboxInUse)
	var inUse *ports.MailboxInUseError
	require.ErrorAs(t, err, &inUse)
	assert.Equal(t, []string{"VM Enabled"}, inUse.Queues)

	// Disabled mailbox in full_destination -> refused naming full_destination.
	disabledCfg := mb.Mailbox.Config
	disabledCfg.Enabled = false
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return mbStore.UpdateMailboxConfig(ctx, tx, h.tenant, mb.Mailbox.ID, disabledCfg, time.Now().UTC())
	}))
	cfg = newQueueConfig("VM Disabled")
	cfg.Full = &domain.FlowDestination{
		Kind: domain.FlowDestVoicemail,
		Ref:  domain.VoicemailRef{MailboxID: mb.Mailbox.ID}.String(),
	}
	_, err = h.svc.CreateQueue(h.ctx, ports.CreateQueueCommand{TenantID: h.tenant, Config: cfg})
	require.ErrorAs(t, err, &destErr)
	assert.Equal(t, "full_destination", destErr.Field)
	assert.ErrorIs(t, destErr.Err, domain.ErrGraphMailboxDisabled)
}
