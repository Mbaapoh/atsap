//go:build integration

package application_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
	telephonyports "atsap-api/internal/telephony/ports"
)

// Publish/activate validation across aggregates (task 3.1, design D6).
// A v2 candidate is published through PublishFlow (task 3.3), which runs
// the same validator as CreateFlow and RollbackFlow.

// flowHarness adds schedules and the fraud guard (the outbound policy an
// external destination is screened against) to the inbound harness.
type flowHarness struct {
	*scheduleHarness
}

func newFlowHarness(t *testing.T) *flowHarness {
	t.Helper()
	sh := newScheduleHarness(t)
	sh.svc = sh.svc.WithFraudGuard(pbxpg.NewOutboundPolicyStore(), pbxpg.NewSpendStore(), pbxpg.NewAttemptStore(), nil).
		WithQueues(pbxpg.NewQueueStore(), pbxpg.NewAgentStore())
	return &flowHarness{scheduleHarness: sh}
}

// createFlow makes a v1 flow whose open branch rings a fresh extension; it
// is the "previous" revision a refused publish must leave active.
func (h *flowHarness) createFlow(t *testing.T, number string) ports.FlowView {
	t.Helper()
	ext := h.createExtension(t, "1"+number[1:])
	f, err := h.svc.CreateFlow(h.ctx, ports.CreateFlowCommand{TenantID: h.tenant, Number: number, Name: "Flow " + number,
		Config: domain.FlowConfig{OpenExtensionID: &ext.Extension.ID}})
	require.NoError(t, err)
	return f
}

// publishCandidate publishes a graph, written as its stored document,
// through PublishFlow and returns the publish error.
func (h *flowHarness) publishCandidate(t *testing.T, flowID shareddomain.FlowID, graph string) error {
	t.Helper()
	g, err := pbxpg.DecodeFlowGraph([]byte(graph))
	require.NoError(t, err)
	_, err = h.svc.PublishFlow(h.ctx, h.tenant, flowID, g, nil)
	return err
}

// publishV1 publishes a deprecated v1 request the way the API does
// (design D5): translated into its graph, with the v1 config passed
// alongside so it is stored and round-trips.
func publishV1(ctx context.Context, t *testing.T, svc *application.Service, tenant shareddomain.TenantID, id shareddomain.FlowID, c domain.FlowConfig) (ports.FlowView, error) {
	t.Helper()
	g, err := domain.TranslateV1Request(c)
	require.NoError(t, err)
	return svc.PublishFlow(ctx, tenant, id, g, &c)
}

// requireRefusedKeepingPrevious asserts a refusal naming node and that the
// flow's active revision did not move.
func (h *flowHarness) requireRefusedKeepingPrevious(t *testing.T, err error, cause error, node string, flowID shareddomain.FlowID, previous int) {
	t.Helper()
	require.Error(t, err)
	assert.ErrorIs(t, err, ports.ErrInvalidInput)
	assert.ErrorIs(t, err, cause)
	var ge *domain.GraphError
	require.True(t, errors.As(err, &ge), "the refusal names the node: %v", err)
	assert.Equal(t, domain.NodeID(node), ge.Node)
	assert.Contains(t, err.Error(), fmt.Sprintf("%q", node))
	got, gerr := h.svc.GetFlow(h.ctx, h.tenant, flowID)
	require.NoError(t, gerr)
	assert.Equal(t, previous, got.ActiveVersion, "the previous revision stays active")
}

const hangupNode = `{"kind":"hangup","hangup":{"reason":"bye"}}`

func gotoNode(kind, ref string) string {
	return fmt.Sprintf(`{"kind":"goto","goto":{"destination":{"kind":%q,"ref":%q}}}`, kind, ref)
}

func menuNode(options string) string {
	return fmt.Sprintf(`{"kind":"menu","menu":{"prompt":"sound:press","timeout_s":5,"retries":2,"direct_dial":false,"options":{%s}}}`, options)
}

// graphDoc is a v2 graph document entering at entry.
func graphDoc(entry string, nodes map[string]string) string {
	parts := make([]string, 0, len(nodes))
	for id, n := range nodes {
		parts = append(parts, fmt.Sprintf("%q:%s", id, n))
	}
	return fmt.Sprintf(`{"schema_version":2,"entry":%q,"nodes":{%s}}`, entry, strings.Join(parts, ","))
}

// Scenarios "An unreachable node is refused", "A dead end is refused" and
// "A cycle without caller input is refused", through publish.
func TestPublishFlow_StructuralRefusalsKeepPreviousActive(t *testing.T) {
	h := newFlowHarness(t)
	f := h.createFlow(t, "4501")
	cases := []struct {
		name  string
		graph string
		cause error
		node  string
	}{
		{name: "unreachable", graph: graphDoc("start", map[string]string{"start": hangupNode, "orphan": hangupNode}),
			cause: domain.ErrGraphNodeUnreachable, node: "orphan"},
		{name: "dead end", graph: graphDoc("intro", map[string]string{"intro": `{"kind":"play","play":{"prompt":"sound:hi","next":""}}`}),
			cause: domain.ErrGraphDeadEnd, node: "intro"},
		{name: "input-free cycle", graph: graphDoc("a", map[string]string{
			"a": `{"kind":"play","play":{"prompt":"sound:a","next":"b"}}`,
			"b": `{"kind":"play","play":{"prompt":"sound:b","next":"a"}}`}),
			cause: domain.ErrGraphInputFreeCycle, node: "a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h.requireRefusedKeepingPrevious(t, h.publishCandidate(t, f.ID, tc.graph), tc.cause, tc.node, f.ID, 1)
		})
	}
}

// Scenario "A closed flow with no destination refuses", now a publish-time
// dead-end refusal.
func TestPublishFlow_ScheduleWithoutClosedRefusedAsDeadEndAndPreviousStaysActive(t *testing.T) {
	h := newFlowHarness(t)
	f := h.createFlow(t, "4502")
	s, err := h.svc.CreateSchedule(h.ctx, ports.ScheduleCommand{TenantID: h.tenant, Name: "Hours", Ranges: allWeek()})
	require.NoError(t, err)
	err = h.publishCandidate(t, f.ID, graphDoc("hours", map[string]string{
		"hours": fmt.Sprintf(`{"kind":"schedule","schedule":{"schedule_id":%q,"open":"bye","closed":""}}`, s.ID),
		"bye":   hangupNode,
	}))
	h.requireRefusedKeepingPrevious(t, err, domain.ErrGraphDeadEnd, "hours", f.ID, 1)
}

// Scenario "A bad destination is refused": a missing extension through
// the v1 publish, and a missing schedule and flow through a graph.
func TestPublishFlow_MissingExtensionRefusedNamingNodeAndPreviousStaysActive(t *testing.T) {
	h := newFlowHarness(t)
	f := h.createFlow(t, "4503")
	ghost := shareddomain.NewExtensionID()
	_, err := publishV1(h.ctx, t, h.svc, h.tenant, f.ID, domain.FlowConfig{OpenExtensionID: &ghost})
	h.requireRefusedKeepingPrevious(t, err, domain.ErrGraphExtensionNotFound, "ext-"+ghost.String(), f.ID, 1)

	err = h.publishCandidate(t, f.ID, graphDoc("hours", map[string]string{
		"hours": fmt.Sprintf(`{"kind":"schedule","schedule":{"schedule_id":%q,"open":"bye","closed":"bye"}}`, uuid.New()),
		"bye":   hangupNode,
	}))
	h.requireRefusedKeepingPrevious(t, err, domain.ErrGraphScheduleNotFound, "hours", f.ID, 1)

	// A flow always has an active revision (CreateFlow publishes one), so
	// "missing or inactive" is one case: no flow the tenant can enter.
	err = h.publishCandidate(t, f.ID, graphDoc("hop", map[string]string{"hop": gotoNode("flow", shareddomain.NewFlowID().String())}))
	h.requireRefusedKeepingPrevious(t, err, domain.ErrGraphFlowNotFound, "hop", f.ID, 1)
}

// Design D7: activation re-runs validation, so rolling back to a revision
// whose extension has since been deleted is refused.
func TestActivateFlow_RollbackRerunsValidation(t *testing.T) {
	h := newFlowHarness(t)
	first := h.createExtension(t, "1601")
	second := h.createExtension(t, "1602")
	f, err := h.svc.CreateFlow(h.ctx, ports.CreateFlowCommand{TenantID: h.tenant, Number: "4504", Name: "Rollback",
		Config: domain.FlowConfig{OpenExtensionID: &first.Extension.ID}})
	require.NoError(t, err)
	_, err = publishV1(h.ctx, t, h.svc, h.tenant, f.ID, domain.FlowConfig{OpenExtensionID: &second.Extension.ID})
	require.NoError(t, err)
	require.NoError(t, h.svc.DeleteExtension(h.ctx, h.tenant, first.Extension.ID))

	_, err = h.svc.RollbackFlow(h.ctx, h.tenant, f.ID, 1)
	h.requireRefusedKeepingPrevious(t, err, domain.ErrGraphExtensionNotFound, "ext-"+first.Extension.ID.String(), f.ID, 2)

	third := h.createExtension(t, "1603")
	_, err = publishV1(h.ctx, t, h.svc, h.tenant, f.ID, domain.FlowConfig{OpenExtensionID: &third.Extension.ID})
	require.NoError(t, err)
	got, err := h.svc.RollbackFlow(h.ctx, h.tenant, f.ID, 2)
	require.NoError(t, err, "a revision whose targets exist rolls back")
	assert.Equal(t, 2, got.ActiveVersion)
}

// Scenario "A reserved destination kind is refused": ring_group is the
// example now that queue is enabled at start-up (pbx-queues task 2.4).
func TestPublishFlow_ReservedDestinationKindRefused(t *testing.T) {
	h := newFlowHarness(t)
	f := h.createFlow(t, "4505")
	err := h.publishCandidate(t, f.ID, graphDoc("main", map[string]string{
		"main":  menuNode(`"1":"sales"`),
		"sales": gotoNode("ring_group", "sales"),
	}))
	h.requireRefusedKeepingPrevious(t, err, domain.ErrDestinationKindNotAvailable, "sales", f.ID, 1)
}

// Scenario "A missing or disabled queue is refused" (pbx-queues task 2.4):
// a goto naming a missing, disabled or other tenant's queue is refused
// naming the node, another tenant's queue exactly as a missing one, and
// the previous revision stays active. A bad ref or priority is refused by
// the registry. An enabled queue publishes.
func TestPublishFlow_QueueMissingDisabledOrForeignRefusedNamingNode(t *testing.T) {
	h := newFlowHarness(t)
	f := h.createFlow(t, "4515")
	disabledCfg := domain.DefaultQueueConfig()
	disabledCfg.Name, disabledCfg.Overflow, disabledCfg.Enabled = "Closed", &domain.FlowDestination{Kind: domain.FlowDestHangup}, false
	disabled, err := h.svc.CreateQueue(h.ctx, ports.CreateQueueCommand{TenantID: h.tenant, Config: disabledCfg})
	require.NoError(t, err)

	other := identitydomain.Tenant{ID: shareddomain.NewTenantID(), Name: "Globex", Status: identitydomain.TenantActive, ResidencyZone: "EU"}
	require.NoError(t, h.identity.CreateTenant(context.Background(), other, 0))
	otherCtx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: other.ID, PrincipalID: shareddomain.NewPrincipalID()})
	foreignCfg := domain.DefaultQueueConfig()
	foreignCfg.Name, foreignCfg.Overflow = "Globex queue", &domain.FlowDestination{Kind: domain.FlowDestHangup}
	foreign, err := h.svc.CreateQueue(otherCtx, ports.CreateQueueCommand{TenantID: other.ID, Config: foreignCfg})
	require.NoError(t, err)

	doc := func(ref string) string {
		return graphDoc("main", map[string]string{"main": menuNode(`"1":"q"`), "q": gotoNode("queue", ref)})
	}
	missingErr := h.publishCandidate(t, f.ID, doc(domain.QueueRef{QueueID: uuid.New()}.String()))
	h.requireRefusedKeepingPrevious(t, missingErr, domain.ErrGraphQueueNotFound, "q", f.ID, 1)
	foreignErr := h.publishCandidate(t, f.ID, doc(domain.QueueRef{QueueID: foreign.ID}.String()))
	h.requireRefusedKeepingPrevious(t, foreignErr, domain.ErrGraphQueueNotFound, "q", f.ID, 1)
	assert.NotContains(t, foreignErr.Error(), foreign.ID.String())
	assert.NotContains(t, foreignErr.Error(), "Globex")
	err = h.publishCandidate(t, f.ID, doc(domain.QueueRef{QueueID: disabled.ID, Priority: 3}.String()))
	h.requireRefusedKeepingPrevious(t, err, domain.ErrGraphQueueDisabled, "q", f.ID, 1)
	err = h.publishCandidate(t, f.ID, doc(`{"queue_id":"`+disabled.ID.String()+`","priority":10}`))
	h.requireRefusedKeepingPrevious(t, err, domain.ErrDestinationRefInvalid, "q", f.ID, 1)

	openCfg := disabledCfg
	openCfg.Name, openCfg.Enabled = "Open", true
	open, err := h.svc.CreateQueue(h.ctx, ports.CreateQueueCommand{TenantID: h.tenant, Config: openCfg})
	require.NoError(t, err)
	require.NoError(t, h.publishCandidate(t, f.ID, doc(domain.QueueRef{QueueID: open.ID, Priority: 3}.String())))
}

// nestedMenus is depth menus m1..m<depth>, the last one's option 1 going
// to leaf.
func nestedMenus(depth int, leaf string) map[string]string {
	n := map[string]string{"leaf": leaf}
	for i := 1; i <= depth; i++ {
		next := "leaf"
		if i < depth {
			next = fmt.Sprintf("m%d", i+1)
		}
		n[fmt.Sprintf("m%d", i)] = menuNode(fmt.Sprintf(`"1":%q`, next))
	}
	return n
}

// Scenario "Too deep a menu is refused", counting flow hops; and a flow-hop
// cycle (design D2).
func TestPublishFlow_DepthCountsFlowHops(t *testing.T) {
	h := newFlowHarness(t)
	outer := h.createFlow(t, "4506")
	inner := h.createFlow(t, "4507")
	require.NoError(t, h.publishCandidate(t, inner.ID, graphDoc("m1", nestedMenus(3, hangupNode))))

	err := h.publishCandidate(t, outer.ID, graphDoc("m1", nestedMenus(3, gotoNode("flow", inner.ID.String()))))
	h.requireRefusedKeepingPrevious(t, err, domain.ErrGraphTooDeep, "leaf", outer.ID, 1)

	require.NoError(t, h.publishCandidate(t, outer.ID, graphDoc("m1", nestedMenus(2, gotoNode("flow", inner.ID.String())))),
		"two menus here and three there is five")
	active, err := h.svc.GetFlow(h.ctx, h.tenant, outer.ID)
	require.NoError(t, err)

	// inner -> outer would close outer -> inner -> outer.
	innerActive, err := h.svc.GetFlow(h.ctx, h.tenant, inner.ID)
	require.NoError(t, err)
	err = h.publishCandidate(t, inner.ID, graphDoc("back", map[string]string{"back": gotoNode("flow", outer.ID.String())}))
	h.requireRefusedKeepingPrevious(t, err, domain.ErrGraphFlowCycle, "back", inner.ID, innerActive.ActiveVersion)

	got, err := h.svc.GetFlow(h.ctx, h.tenant, outer.ID)
	require.NoError(t, err)
	assert.Equal(t, active.ActiveVersion, got.ActiveVersion)
}

// Scenario "A menu without a prompt is refused", naming the menu.
func TestPublishFlow_MenuWithoutPromptRefusedNamingNodeAndPreviousStaysActive(t *testing.T) {
	h := newFlowHarness(t)
	f := h.createFlow(t, "4508")
	err := h.publishCandidate(t, f.ID, graphDoc("main", map[string]string{
		"main": `{"kind":"menu","menu":{"prompt":"","timeout_s":5,"retries":2,"direct_dial":false,"options":{"1":"bye"}}}`,
		"bye":  hangupNode,
	}))
	h.requireRefusedKeepingPrevious(t, err, domain.ErrGraphMenuPromptMissing, "main", f.ID, 1)
}

// Scenario "A reference to another tenant's object is refused as not
// found" (D6, INV-10): under RLS another tenant's flow, schedule or
// extension reads exactly as a nonexistent one. The message names the
// publishing tenant's node and carries nothing of the other tenant's
// object.
func TestPublishFlow_OtherTenantsFlowScheduleOrExtensionIsNotFound(t *testing.T) {
	h := newFlowHarness(t)
	f := h.createFlow(t, "4509")

	other := identitydomain.Tenant{ID: shareddomain.NewTenantID(), Name: "Globex", Status: identitydomain.TenantActive, ResidencyZone: "EU"}
	require.NoError(t, h.identity.CreateTenant(context.Background(), other, 0))
	otherCtx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: other.ID, PrincipalID: shareddomain.NewPrincipalID()})
	theirExt, err := h.svc.CreateExtension(otherCtx, ports.CreateExtensionCommand{TenantID: other.ID, Number: "1777", DisplayName: "Globex desk", DeviceType: domain.DeviceSIP})
	require.NoError(t, err)
	theirSched, err := h.svc.CreateSchedule(otherCtx, ports.ScheduleCommand{TenantID: other.ID, Name: "Globex hours", Ranges: allWeek()})
	require.NoError(t, err)
	theirFlow, err := h.svc.CreateFlow(otherCtx, ports.CreateFlowCommand{TenantID: other.ID, Number: "4777", Name: "Globex main",
		Config: domain.FlowConfig{OpenExtensionID: &theirExt.Extension.ID}})
	require.NoError(t, err)

	scheduleDoc := func(id string) string {
		return graphDoc("target", map[string]string{
			"target": fmt.Sprintf(`{"kind":"schedule","schedule":{"schedule_id":%q,"open":"bye","closed":"bye"}}`, id),
			"bye":    hangupNode,
		})
	}
	cases := []struct {
		name            string
		foreign, absent string
		secrets         []string
		cause           error
	}{
		{name: "extension", cause: domain.ErrGraphExtensionNotFound,
			foreign: graphDoc("target", map[string]string{"target": gotoNode("extension", theirExt.Extension.ID.String())}),
			absent:  graphDoc("target", map[string]string{"target": gotoNode("extension", shareddomain.NewExtensionID().String())}),
			secrets: []string{theirExt.Extension.ID.String(), "1777", "Globex"}},
		{name: "schedule", cause: domain.ErrGraphScheduleNotFound,
			foreign: scheduleDoc(theirSched.ID.String()), absent: scheduleDoc(uuid.NewString()),
			secrets: []string{theirSched.ID.String(), "Globex"}},
		{name: "flow", cause: domain.ErrGraphFlowNotFound,
			foreign: graphDoc("target", map[string]string{"target": gotoNode("flow", theirFlow.ID.String())}),
			absent:  graphDoc("target", map[string]string{"target": gotoNode("flow", shareddomain.NewFlowID().String())}),
			secrets: []string{theirFlow.ID.String(), "4777", "Globex"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			foreignErr := h.publishCandidate(t, f.ID, tc.foreign)
			h.requireRefusedKeepingPrevious(t, foreignErr, tc.cause, "target", f.ID, 1)
			absentErr := h.publishCandidate(t, f.ID, tc.absent)
			require.Error(t, absentErr)
			assert.Equal(t, absentErr.Error(), foreignErr.Error(), "foreign and nonexistent read the same")
			for _, s := range tc.secrets {
				assert.NotContains(t, foreignErr.Error(), s)
			}
		})
	}
}

// Scenario "An external destination obeys the outbound policy" (S15): the
// tenant's policy is national-only for the UK, so +44 is refused naming
// the node, and the shipped fraud guard's blocked-prefix rule decides.
func TestPublishFlow_ExternalInternationalRefusedForNationalTenant(t *testing.T) {
	h := newFlowHarness(t)
	f := h.createFlow(t, "4510")
	policy := domain.DefaultOutboundPolicy()
	policy.BlockedPrefixes = []string{"+44"}
	require.NoError(t, h.svc.SetOutboundPolicy(h.ctx, ports.SetOutboundPolicyCommand{TenantID: h.tenant, Policy: policy}))

	err := h.publishCandidate(t, f.ID, graphDoc("main", map[string]string{
		"main":   menuNode(`"1":"london"`),
		"london": gotoNode("external", "+442071234567"),
	}))
	h.requireRefusedKeepingPrevious(t, err, domain.ErrGraphExternalRefused, "london", f.ID, 1)

	require.NoError(t, h.publishCandidate(t, f.ID, graphDoc("main", map[string]string{
		"main":   menuNode(`"1":"douala"`),
		"douala": gotoNode("external", "+237699000000"),
	})), "a number the policy allows publishes")
}

// scheduleGraph is a v2 graph document whose entry is a schedule node
// naming scheduleID; every branch hangs up.
func scheduleGraph(scheduleID string) string {
	return graphDoc("hours", map[string]string{
		"hours": fmt.Sprintf(`{"kind":"schedule","schedule":{"schedule_id":%q,"open":"bye","closed":"bye"}}`, scheduleID),
		"bye":   hangupNode,
	})
}

// activateUnvalidated writes graph as the flow's next revision and makes
// it active without publish validation: the state a revision is in when
// validation cannot refuse it (a hop to itself, for instance).
func (h *flowHarness) activateUnvalidated(t *testing.T, flowID shareddomain.FlowID, graph string) {
	t.Helper()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var version int
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM ivr_flow_versions WHERE flow_id=$1`, flowID.String()).Scan(&version); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_start_minute, business_end_minute, schema_version, graph, published_by)
			VALUES ($1, $2, $3, 0, 0, 2, $4::jsonb, $5)`, h.tenant.String(), flowID.String(), version, graph, uuid.New()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE ivr_flows SET active_version=$2 WHERE id=$1`, flowID.String(), version)
		return err
	}))
}

// pbx-ivr-flow-graph 5.2 (design D7), scenario "Deleting a flow another
// flow enters": a flow another flow's active revision hops to is refused,
// naming the referring flows, and remains. The flow's own active revision
// and an inactive revision of another flow do not block.
func TestDeleteFlow_RefusedWhileAnotherActiveRevisionEntersIt(t *testing.T) {
	h := newFlowHarness(t)
	target := h.createFlow(t, "4611")
	hop := gotoNode("flow", target.ID.String())

	direct := h.createFlow(t, "4612")
	require.NoError(t, h.publishCandidate(t, direct.ID, graphDoc("hop", map[string]string{"hop": hop})))
	viaMenu := h.createFlow(t, "4613")
	require.NoError(t, h.publishCandidate(t, viaMenu.ID, graphDoc("menu", map[string]string{
		"menu": menuNode(`"1":"hop"`),
		"hop":  hop,
	})))
	// An old revision of this flow hopped to target; v1 is active again.
	old := h.createFlow(t, "4614")
	require.NoError(t, h.publishCandidate(t, old.ID, graphDoc("hop", map[string]string{"hop": hop})))
	_, err := h.svc.RollbackFlow(h.ctx, h.tenant, old.ID, 1)
	require.NoError(t, err)
	// Target's own active revision hops to itself.
	h.activateUnvalidated(t, target.ID, graphDoc("hop", map[string]string{"hop": hop}))

	err = h.svc.DeleteFlow(h.ctx, h.tenant, target.ID)
	require.ErrorIs(t, err, ports.ErrFlowInUse)
	var inUse *ports.FlowInUseError
	require.True(t, errors.As(err, &inUse))
	assert.Equal(t, []string{"Flow 4612", "Flow 4613"}, inUse.Flows, "the referring flows, sorted; not itself, not an old revision")
	_, err = h.svc.GetFlow(h.ctx, h.tenant, target.ID)
	require.NoError(t, err, "the flow remains")

	// Once the referring flows move away, only its own and an old
	// revision name it, and neither blocks.
	for _, f := range []ports.FlowView{direct, viaMenu} {
		require.NoError(t, h.publishCandidate(t, f.ID, graphDoc("bye", map[string]string{"bye": hangupNode})))
	}
	require.NoError(t, h.svc.DeleteFlow(h.ctx, h.tenant, target.ID))
	_, err = h.svc.GetFlow(h.ctx, h.tenant, target.ID)
	assert.ErrorIs(t, err, ports.ErrNotFound)
}

// pbx-ivr-flow-graph 5.2 (design D7): a delete and a publish naming the
// same flow serialize on its row. The delete locks it FOR UPDATE before
// the in-use check; publish validation reads an entered flow FOR KEY SHARE.
func TestFlowDeleteAndPublish_SerializeOnTheFlowRow(t *testing.T) {
	h := newFlowHarness(t)
	store := pbxpg.NewFlowStore()

	t.Run("a delete waits for a publish holding the key-share lock, then refuses", func(t *testing.T) {
		target := h.createFlow(t, "4631")
		referrer := h.createFlow(t, "4632")
		done := make(chan error, 1)
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			if _, _, err := store.GetForKeyShare(ctx, tx, h.tenant, target.ID); err != nil {
				return err
			}
			// What the publish then writes: an active revision entering target.
			if _, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_start_minute, business_end_minute, schema_version, graph, published_by)
				VALUES ($1, $2, 2, 0, 0, 2, $3::jsonb, $4)`, h.tenant.String(), referrer.ID.String(),
				graphDoc("hop", map[string]string{"hop": gotoNode("flow", target.ID.String())}), uuid.New()); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE ivr_flows SET active_version = 2 WHERE id = $1`, referrer.ID.String()); err != nil {
				return err
			}
			go func() { done <- h.svc.DeleteFlow(h.ctx, h.tenant, target.ID) }()
			h.waitForLockWaiter(t, done)
			return nil
		}))
		err := receive(t, done)
		require.ErrorIs(t, err, ports.ErrFlowInUse, "the delete re-checks after the publish commits")
		_, gerr := h.svc.GetFlow(h.ctx, h.tenant, target.ID)
		assert.NoError(t, gerr, "the flow remains")
	})

	t.Run("a publish entering the flow waits for a delete holding it, then refuses", func(t *testing.T) {
		target := h.createFlow(t, "4633")
		referrer := h.createFlow(t, "4634")
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_start_minute, business_end_minute, schema_version, graph, published_by)
				VALUES ($1, $2, 2, 0, 0, 2, $3::jsonb, $4)`, h.tenant.String(), referrer.ID.String(),
				graphDoc("hop", map[string]string{"hop": gotoNode("flow", target.ID.String())}), uuid.New())
			return err
		}))
		done := make(chan error, 1)
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			if _, _, err := store.GetForUpdate(ctx, tx, h.tenant, target.ID); err != nil {
				return err
			}
			go func() {
				_, err := h.svc.RollbackFlow(h.ctx, h.tenant, referrer.ID, 2)
				done <- err
			}()
			h.waitForLockWaiter(t, done)
			return store.Delete(ctx, tx, h.tenant, target.ID)
		}))
		err := receive(t, done)
		require.ErrorIs(t, err, ports.ErrInvalidInput, "validation re-reads after the delete commits")
		assert.ErrorIs(t, err, domain.ErrGraphFlowNotFound)
	})
}

// pbx-ivr-flow-graph 5.2 review: publish validation key-share locks the
// flows it enters, which a plain UPDATE of active_version does not wait
// on, so two publishes entering each other (A enters B, B enters A) both
// commit. A FOR SHARE lock made them deadlock.
func TestPublishFlow_MutualEntriesDoNotDeadlock(t *testing.T) {
	h := newFlowHarness(t)
	store := pbxpg.NewFlowStore()
	a := h.createFlow(t, "4641")
	b := h.createFlow(t, "4642")
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_start_minute, business_end_minute, schema_version, graph, published_by)
			VALUES ($1, $2, 2, 0, 0, 2, $3::jsonb, $4)`, h.tenant.String(), b.ID.String(),
			graphDoc("hop", map[string]string{"hop": gotoNode("flow", a.ID.String())}), uuid.New())
		return err
	}))

	done := make(chan error, 1)
	var publishB error
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		// Publish A: validation locks B, the flow A enters.
		if _, _, err := store.GetForKeyShare(ctx, tx, h.tenant, b.ID); err != nil {
			return err
		}
		// Publish B, entering A, runs to completion meanwhile.
		go func() {
			_, err := h.svc.RollbackFlow(h.ctx, h.tenant, b.ID, 2)
			done <- err
		}()
		select {
		case publishB = <-done:
		case <-time.After(3 * time.Second):
			publishB = errors.New("publish B waited on publish A's validation lock")
		}
		// Publish A then moves its own active revision.
		_, err := tx.Exec(ctx, `UPDATE ivr_flows SET active_version = 1, updated_at = NOW() WHERE id = $1`, a.ID.String())
		return err
	}), "publish A commits without a deadlock")
	require.NoError(t, publishB, "publish B commits without waiting on A")
	got, err := h.svc.GetFlow(h.ctx, h.tenant, b.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, got.ActiveVersion)
}

// --- Call-time routing to flow destinations (task 3.2) ----------------------

// arriveAt routes a carrier call to number and steps the pinned flow's
// entry, returning the flow and the route target its entry node emits.
func (h *flowHarness) arriveAt(t *testing.T, number string, callID shareddomain.CallID) (telephonyports.IVRFlow, telephonyports.IVRTarget) {
	t.Helper()
	decision, err := h.svc.ResolveInbound(h.ctx, telephonyports.InboundRequest{
		TenantID: h.tenant, CallID: callID,
		SourceEndpoint: domain.TrunkEndpointIdentifier(shareddomain.NewTrunkID()), Dialled: number,
	})
	require.NoError(t, err)
	require.NotNil(t, decision.Flow, "the number enters a flow")
	_, _, cmds := decision.Flow.Step(decision.Flow.Entry(), 0, telephonyports.IVREvent{Kind: telephonyports.IVREventEntered}, time.Now().UTC())
	for _, c := range cmds {
		if c.Kind == telephonyports.IVRCommandRoute {
			return decision.Flow, c.Target
		}
	}
	t.Fatalf("the entry routes nowhere: %+v", cmds)
	return nil, telephonyports.IVRTarget{}
}

// enteredHangupReason enters a resolved flow and returns the hang-up
// reason its entry node states.
func enteredHangupReason(t *testing.T, f telephonyports.IVRFlow) string {
	t.Helper()
	_, _, cmds := f.Step(f.Entry(), 0, telephonyports.IVREvent{Kind: telephonyports.IVREventEntered}, time.Now().UTC())
	for _, c := range cmds {
		if c.Kind == telephonyports.IVRCommandHangup {
			return c.Reason
		}
	}
	t.Fatalf("no hangup in %+v", cmds)
	return ""
}

// Scenario "A menu option enters a second-level flow": a flow destination
// resolves, at call time, to the target flow's ACTIVE revision — not its
// latest — and that revision is entered at its own entry node.
func TestResolveFlowDestination_UsesActiveRevision(t *testing.T) {
	h := newFlowHarness(t)
	second := h.createFlow(t, "4521")
	require.NoError(t, h.publishCandidate(t, second.ID, graphDoc("bye", map[string]string{"bye": `{"kind":"hangup","hangup":{"reason":"second_v2"}}`})))
	require.NoError(t, h.publishCandidate(t, second.ID, graphDoc("bye", map[string]string{"bye": `{"kind":"hangup","hangup":{"reason":"second_v3"}}`})))
	_, err := h.svc.RollbackFlow(h.ctx, h.tenant, second.ID, 2)
	require.NoError(t, err, "v2 is active again; v3 is the latest")

	main := h.createFlow(t, "4520")
	require.NoError(t, h.publishCandidate(t, main.ID, graphDoc("go", map[string]string{"go": gotoNode("flow", second.ID.String())})))

	flow, target := h.arriveAt(t, "4520", shareddomain.NewCallID())
	assert.Equal(t, telephonyports.IVRTarget{Kind: "flow", Ref: second.ID.String()}, target)
	res, err := flow.Resolve(h.ctx, target)
	require.NoError(t, err)
	require.NotNil(t, res.Flow, "a flow destination resolves to a flow to enter")
	assert.Nil(t, res.Destination)
	assert.Empty(t, res.Refused)
	assert.Equal(t, "second_v2", enteredHangupReason(t, res.Flow), "the active revision is entered, not the latest")
}

// A flow target with no active revision at call time (removed after
// publish despite D7) resolves to a refusal, never an empty route, so the
// session ends the call ivr_unroutable.
func TestResolveFlowDestination_InactiveFlowIsUnroutable(t *testing.T) {
	h := newFlowHarness(t)
	main := h.createFlow(t, "4522")
	gone := shareddomain.NewFlowID()
	// Publish validation refuses a missing flow, so the revision is written
	// the way a later deletion would leave it: active, naming a flow that
	// no longer exists.
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_start_minute, business_end_minute, schema_version, graph, published_by)
			VALUES ($1, $2, 2, 0, 0, 2, $3::jsonb, $4)`, h.tenant.String(), main.ID.String(),
			graphDoc("go", map[string]string{"go": gotoNode("flow", gone.String())}), uuid.New()); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE ivr_flows SET active_version=2 WHERE id=$1`, main.ID.String())
		return err
	}))

	flow, target := h.arriveAt(t, "4522", shareddomain.NewCallID())
	res, err := flow.Resolve(h.ctx, target)
	require.Error(t, err, "a flow with no active revision is unroutable")
	assert.Nil(t, res.Flow)
	assert.Nil(t, res.Destination)
}

// Until the console publishes graphs (task 3.4), a revision published from
// a deprecated v1 config keeps its v1 columns beside the graph (design D5
// as built), so Get, List and ListFlowVersions answer the config it was
// published with and the console's republish keeps the menu.
func TestPublishFlow_V1ConfigRoundTripsThroughGetAndVersions(t *testing.T) {
	h := newFlowHarness(t)
	open := h.createExtension(t, "1701")
	closed := h.createExtension(t, "1702")
	sales := h.createExtension(t, "1703")
	first := domain.FlowConfig{OpenExtensionID: &open.Extension.ID, ClosedExtensionID: &closed.Extension.ID,
		BusinessStartMinute: 480, BusinessEndMinute: 1080, Menu: map[string]shareddomain.ExtensionID{}}
	created, err := h.svc.CreateFlow(h.ctx, ports.CreateFlowCommand{TenantID: h.tenant, Number: "4510", Name: "Round trip", Config: first})
	require.NoError(t, err)
	assert.Equal(t, first, created.Config, "create answers its config")

	second := domain.FlowConfig{OpenExtensionID: &open.Extension.ID, ClosedExtensionID: &closed.Extension.ID,
		BusinessStartMinute: 540, BusinessEndMinute: 1020, Prompt: "sound:welcome",
		Menu:               map[string]shareddomain.ExtensionID{"1": sales.Extension.ID, "2": open.Extension.ID},
		MenuTimeoutSeconds: 7, NoInputExtensionID: &closed.Extension.ID, InvalidExtensionID: &sales.Extension.ID}
	published, err := publishV1(h.ctx, t, h.svc, h.tenant, created.ID, second)
	require.NoError(t, err)
	assert.Equal(t, second, published.Config, "publish answers its config")

	got, err := h.svc.GetFlow(h.ctx, h.tenant, created.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, got.ActiveVersion)
	assert.Equal(t, second, got.Config, "get answers the menu prompt, options, fallbacks, hours and closed extension")
	want, err := domain.ConvertV1(second)
	require.NoError(t, err)
	assert.Equal(t, want, got.Graph, "and the graph it was translated into")

	listed, err := h.svc.ListFlows(h.ctx, h.tenant)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, second, listed[0].Config)

	versions, err := h.svc.ListFlowVersions(h.ctx, h.tenant, created.ID)
	require.NoError(t, err)
	require.Len(t, versions, 2)
	byVersion := map[int]domain.FlowConfig{}
	for _, v := range versions {
		byVersion[v.Version] = v.Config
	}
	assert.Equal(t, first, byVersion[1])
	assert.Equal(t, second, byVersion[2])

	// A graph publish still stores no v1 columns and answers no config.
	require.NoError(t, h.publishCandidate(t, created.ID, graphDoc("bye", map[string]string{"bye": hangupNode})))
	got, err = h.svc.GetFlow(h.ctx, h.tenant, created.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.FlowConfig{}, got.Config)
}

// createFlowOn makes a flow on number whose open branch rings ext, in the
// tenant of ctx, and returns the create error.
func createFlowOn(ctx context.Context, svc *application.Service, tenant shareddomain.TenantID, number string, ext shareddomain.ExtensionID) error {
	_, err := svc.CreateFlow(ctx, ports.CreateFlowCommand{TenantID: tenant, Number: number, Name: "Flow " + number,
		Config: domain.FlowConfig{OpenExtensionID: &ext}})
	return err
}

// requireNumberTaken asserts err is a *ports.NumberTakenError naming the
// normalised number and its holder.
func requireNumberTaken(t *testing.T, err error, number string, holder ports.NumberHolder) {
	t.Helper()
	require.ErrorIs(t, err, ports.ErrInboundNumberTaken)
	var taken *ports.NumberTakenError
	require.True(t, errors.As(err, &taken), "a typed NumberTakenError, got %v", err)
	assert.Equal(t, number, taken.Number)
	assert.Equal(t, holder, taken.UsedBy)
}

// flow-number-refusal 1.1, scenario "A number already used is refused and
// named": a flow on a number already a flow or an inbound number of the
// same tenant is refused naming the holder, with or without "+".
func TestCreateFlow_NumberTakenNamesKind(t *testing.T) {
	h := newFlowHarness(t)
	ext := h.createExtension(t, "1001")
	require.NoError(t, createFlowOn(h.ctx, h.svc, h.tenant, "442071230001", ext.Extension.ID))
	_, err := h.svc.CreateInboundNumber(h.ctx, ports.CreateInboundNumberCommand{
		TenantID: h.tenant, Number: "442071230002", ExtensionID: ext.Extension.ID,
	})
	require.NoError(t, err)

	t.Run("flow", func(t *testing.T) {
		requireNumberTaken(t, createFlowOn(h.ctx, h.svc, h.tenant, "+442071230001", ext.Extension.ID), "442071230001", ports.NumberHeldByFlow)
	})
	t.Run("inbound number", func(t *testing.T) {
		requireNumberTaken(t, createFlowOn(h.ctx, h.svc, h.tenant, "+442071230002", ext.Extension.ID), "442071230002", ports.NumberHeldByInboundNumber)
	})
}

// flow-number-refusal 1.1, scenario "Adding an inbound number on a flow's
// number is named".
func TestCreateInboundNumber_FlowNumberNamesFlow(t *testing.T) {
	h := newFlowHarness(t)
	ext := h.createExtension(t, "1001")
	require.NoError(t, createFlowOn(h.ctx, h.svc, h.tenant, "442071230003", ext.Extension.ID))

	_, err := h.svc.CreateInboundNumber(h.ctx, ports.CreateInboundNumberCommand{
		TenantID: h.tenant, Number: "+442071230003", ExtensionID: ext.Extension.ID,
	})
	requireNumberTaken(t, err, "442071230003", ports.NumberHeldByFlow)
}

// flow-number-refusal 1.1 (design D2), scenario "A number used by another
// tenant is not disclosed": uniqueness is per tenant under RLS, so a
// number another tenant holds as a flow or an inbound number is not a
// conflict, and the add succeeds with nothing about that tenant.
func TestCreateFlow_NumberInOtherTenantIsAllowed(t *testing.T) {
	h := newFlowHarness(t)
	otherID, otherCtx := h.otherTenant(t)
	theirExt, err := h.svc.CreateExtension(otherCtx, ports.CreateExtensionCommand{TenantID: otherID, Number: "1777", DisplayName: "Globex desk", DeviceType: domain.DeviceSIP})
	require.NoError(t, err)
	require.NoError(t, createFlowOn(otherCtx, h.svc, otherID, "442071230004", theirExt.Extension.ID))
	_, err = h.svc.CreateInboundNumber(otherCtx, ports.CreateInboundNumberCommand{
		TenantID: otherID, Number: "442071230005", ExtensionID: theirExt.Extension.ID,
	})
	require.NoError(t, err)

	ours := h.createExtension(t, "1001")
	require.NoError(t, createFlowOn(h.ctx, h.svc, h.tenant, "442071230004", ours.Extension.ID),
		"another tenant's flow number is not a conflict here")
	require.NoError(t, createFlowOn(h.ctx, h.svc, h.tenant, "442071230005", ours.Extension.ID),
		"another tenant's inbound number is not a conflict here")

	ours2 := h.createExtension(t, "1002")
	theirFlowAsInbound := "442071230006"
	require.NoError(t, createFlowOn(otherCtx, h.svc, otherID, theirFlowAsInbound, theirExt.Extension.ID))
	_, err = h.svc.CreateInboundNumber(h.ctx, ports.CreateInboundNumberCommand{
		TenantID: h.tenant, Number: theirFlowAsInbound, ExtensionID: ours2.Extension.ID,
	})
	require.NoError(t, err, "another tenant's flow number is not a conflict for an inbound number either")
}

// flow-number-refusal 1.1 review: no constraint spans ivr_flows.number and
// inbound_numbers.number, so a flow and an inbound number on the same
// number, created concurrently, must serialize on the per-number advisory
// lock. The holder takes the lock and inserts its row; the other create
// waits on the lock, then sees the committed row and is refused by name.
func TestCreateFlowAndInboundNumber_SameNumberSerializeOnTheNumberLock(t *testing.T) {
	h := newFlowHarness(t)
	ext := h.createExtension(t, "1001")
	flows := pbxpg.NewFlowStore()

	t.Run("an inbound number waits for a flow holding the number, then is refused", func(t *testing.T) {
		const number = "442071230010"
		graph, err := domain.TranslateV1Request(domain.FlowConfig{OpenExtensionID: &ext.Extension.ID})
		require.NoError(t, err)
		flow := domain.Flow{ID: shareddomain.NewFlowID(), TenantID: h.tenant, Number: number, Name: "Held", ActiveVersion: 1, CreatedAt: time.Now(), UpdatedAt: time.Now()}
		done := make(chan error, 1)
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			if err := flows.LockNumber(ctx, tx, h.tenant, number); err != nil {
				return err
			}
			if err := flows.Create(ctx, tx, h.tenant, flow, domain.FlowVersion{FlowID: flow.ID, Version: 1, Graph: graph, PublishedAt: time.Now(), PublishedBy: shareddomain.PrincipalID(uuid.New())}); err != nil {
				return err
			}
			go func() {
				_, err := h.svc.CreateInboundNumber(h.ctx, ports.CreateInboundNumberCommand{TenantID: h.tenant, Number: number, ExtensionID: ext.Extension.ID})
				done <- err
			}()
			h.waitForLockWaiter(t, done)
			return nil
		}))
		requireNumberTaken(t, receive(t, done), number, ports.NumberHeldByFlow)
	})

	t.Run("a flow waits for an inbound number holding the number, then is refused", func(t *testing.T) {
		const number = "442071230011"
		done := make(chan error, 1)
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			if err := flows.LockNumber(ctx, tx, h.tenant, number); err != nil {
				return err
			}
			if err := pbxpg.NewInboundNumberStore().Insert(ctx, tx, domain.InboundNumber{ID: uuid.New(), TenantID: h.tenant, Number: number, ExtensionID: ext.Extension.ID}); err != nil {
				return err
			}
			go func() { done <- createFlowOn(h.ctx, h.svc, h.tenant, number, ext.Extension.ID) }()
			h.waitForLockWaiter(t, done)
			return nil
		}))
		requireNumberTaken(t, receive(t, done), number, ports.NumberHeldByInboundNumber)
	})
}

// pbx-voicemail 5.3 (coverage.md, "A flow's voicemail menu asks for the mailbox"):
// voicemail_main is enabled once WithVoicemailRetrieval is wired, requires no
// ref, and resolves at call time to a VoicemailRetrievalSession asking for the
// mailbox number.
func TestIVRResolve_VoicemailMainReturnsRetrievalSession(t *testing.T) {
	h := newFlowHarness(t)
	h.svc = h.svc.WithVoicemailRetrieval(application.VoicemailRetrievalDeps{
		Messages: pbxpg.NewVoicemailMessageStore(),
		Settings: pbxpg.NewVoicemailSettingsStore(),
		Pins:     pbxpg.NewPhonePinStore(),
		Hasher:   application.NewPinHasher(),
	})
	f := h.createFlow(t, "4530")
	require.NoError(t, h.publishCandidate(t, f.ID, graphDoc("vmm", map[string]string{
		"vmm": gotoNode("voicemail_main", ""),
	})))

	flow, target := h.arriveAt(t, f.Number, shareddomain.NewCallID())
	res, err := flow.Resolve(context.Background(), target)
	require.NoError(t, err)
	require.NotNil(t, res.Voicemail)
	assert.Empty(t, res.Refused)

	cmds, err := res.Voicemail.Start(context.Background())
	require.NoError(t, err)
	require.Len(t, cmds, 3)
	assert.Equal(t, telephonyports.MediaCommandAnswer, cmds[0].Kind)
	assert.Equal(t, telephonyports.MediaCommandPlay, cmds[1].Kind)
	assert.Contains(t, cmds[1].Media, "sound:vm-login")
	assert.Equal(t, telephonyports.MediaCommandCollect, cmds[2].Kind)
}

// pbx-voicemail 3.4 (coverage.md, "A missing or disabled mailbox is refused"):
// missing, disabled, and other-tenant mailboxes are refused naming the node
// (another tenant's identically to a missing one); an enabled mailbox publishes
// and holds FOR KEY SHARE on the mailbox row until the publish commits.
func TestPublish_MissingDisabledOrOtherTenantMailboxRefusedNamingNode(t *testing.T) {
	h := newFlowHarness(t)
	f := h.createFlow(t, "4520")
	ext := h.createExtension(t, "2520")
	mbStore := pbxpg.NewMailboxStore()

	var mb ports.MailboxRecord
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		mb, err = mbStore.GetMailboxByExtension(ctx, tx, h.tenant, ext.Extension.ID)
		return err
	}))

	// Enabled mailbox publishes cleanly.
	vmRef := domain.VoicemailRef{MailboxID: mb.Mailbox.ID}.String()
	require.NoError(t, h.publishCandidate(t, f.ID, graphDoc("main", map[string]string{
		"main":  menuNode(`"1":"leave"`),
		"leave": gotoNode("voicemail", vmRef),
	})))

	// Missing mailbox refused naming node "leave".
	missingRef := domain.VoicemailRef{MailboxID: uuid.New()}.String()
	err := h.publishCandidate(t, f.ID, graphDoc("main", map[string]string{
		"main":  menuNode(`"1":"leave"`),
		"leave": gotoNode("voicemail", missingRef),
	}))
	h.requireRefusedKeepingPrevious(t, err, domain.ErrGraphMailboxNotFound, "leave", f.ID, 2)

	// Other tenant's mailbox refused identically as ErrGraphMailboxNotFound.
	otherID, otherCtx := h.otherTenant(t)
	theirExt, err := h.svc.CreateExtension(otherCtx, ports.CreateExtensionCommand{
		TenantID: otherID, Number: "1521", DisplayName: "Other", DeviceType: domain.DeviceSIP,
	})
	require.NoError(t, err)
	var theirMB ports.MailboxRecord
	require.NoError(t, h.pool.WithTenant(context.Background(), otherID, func(ctx context.Context, tx pgx.Tx) error {
		var rerr error
		theirMB, rerr = mbStore.GetMailboxByExtension(ctx, tx, otherID, theirExt.Extension.ID)
		return rerr
	}))
	err = h.publishCandidate(t, f.ID, graphDoc("main", map[string]string{
		"main":  menuNode(`"1":"leave"`),
		"leave": gotoNode("voicemail", domain.VoicemailRef{MailboxID: theirMB.Mailbox.ID}.String()),
	}))
	h.requireRefusedKeepingPrevious(t, err, domain.ErrGraphMailboxNotFound, "leave", f.ID, 2)

	// Disabled mailbox refused naming node "leave" with ErrGraphMailboxDisabled.
	disabledCfg := mb.Mailbox.Config
	disabledCfg.Enabled = false
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return mbStore.UpdateMailboxConfig(ctx, tx, h.tenant, mb.Mailbox.ID, disabledCfg, time.Now().UTC())
	}))
	err = h.publishCandidate(t, f.ID, graphDoc("main", map[string]string{
		"main":  menuNode(`"1":"leave"`),
		"leave": gotoNode("voicemail", vmRef),
	}))
	h.requireRefusedKeepingPrevious(t, err, domain.ErrGraphMailboxDisabled, "leave", f.ID, 2)

	// voicemail_main stays disabled until WithVoicemailRetrieval is wired.
	err = h.publishCandidate(t, f.ID, graphDoc("main", map[string]string{
		"main": menuNode(`"9":"vmm"`),
		"vmm":  gotoNode("voicemail_main", ""),
	}))
	h.requireRefusedKeepingPrevious(t, err, domain.ErrDestinationKindNotAvailable, "vmm", f.ID, 2)
}

// pbx-voicemail 3.4 (coverage.md, "A mailbox disabled after publish ends the
// call with a stated reason"): resolving a voicemail goto whose mailbox was
// disabled after publish returns Refused: "voicemail_unavailable".
func TestIVRResolve_DisabledMailboxIsRefusedVoicemailUnavailable(t *testing.T) {
	h := newFlowHarness(t)
	f := h.createFlow(t, "4522")
	ext := h.createExtension(t, "2522")
	mbStore := pbxpg.NewMailboxStore()

	var mb ports.MailboxRecord
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		mb, err = mbStore.GetMailboxByExtension(ctx, tx, h.tenant, ext.Extension.ID)
		return err
	}))
	require.NoError(t, h.publishCandidate(t, f.ID, graphDoc("leave", map[string]string{
		"leave": gotoNode("voicemail", domain.VoicemailRef{MailboxID: mb.Mailbox.ID}.String()),
	})))

	// Disable the mailbox after publish.
	disabledCfg := mb.Mailbox.Config
	disabledCfg.Enabled = false
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return mbStore.UpdateMailboxConfig(ctx, tx, h.tenant, mb.Mailbox.ID, disabledCfg, time.Now().UTC())
	}))

	flow, target := h.arriveAt(t, f.Number, shareddomain.NewCallID())
	res, err := flow.Resolve(context.Background(), target)
	require.NoError(t, err)
	assert.Equal(t, domain.ReasonVoicemailUnavailable, res.Refused)
	assert.Nil(t, res.Voicemail)
}

// pbx-voicemail 3.4 (coverage.md, "Deleting an extension whose mailbox a flow
// uses"): DeleteExtension refuses with *ports.MailboxInUseError listing the
// flow while an active revision names its mailbox, and succeeds once removed.
func TestDeleteExtension_RefusedWhileAFlowNamesItsMailbox(t *testing.T) {
	h := newFlowHarness(t)
	f := h.createFlow(t, "4523")
	ext := h.createExtension(t, "2523")
	mbStore := pbxpg.NewMailboxStore()

	var mb ports.MailboxRecord
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		mb, err = mbStore.GetMailboxByExtension(ctx, tx, h.tenant, ext.Extension.ID)
		return err
	}))
	require.NoError(t, h.publishCandidate(t, f.ID, graphDoc("leave", map[string]string{
		"leave": gotoNode("voicemail", domain.VoicemailRef{MailboxID: mb.Mailbox.ID}.String()),
	})))

	err := h.svc.DeleteExtension(h.ctx, h.tenant, ext.Extension.ID)
	require.ErrorIs(t, err, ports.ErrMailboxInUse)
	var inUse *ports.MailboxInUseError
	require.ErrorAs(t, err, &inUse)
	assert.Equal(t, []string{f.Name}, inUse.Flows)

	// Repoint the flow to hangup; DeleteExtension now succeeds.
	require.NoError(t, h.publishCandidate(t, f.ID, graphDoc("bye", map[string]string{
		"bye": `{"kind":"hangup","hangup":{"reason":"done"}}`,
	})))
	require.NoError(t, h.svc.DeleteExtension(h.ctx, h.tenant, ext.Extension.ID))
}

// pbx-voicemail 3.5 (coverage.md, "A flow's extension destination falls back to
// the mailbox"): resolving an extension destination in an IVR flow populates
// NoAnswer and RingSeconds=20 when its mailbox is enabled, and omits them when
// disabled.
func TestIVRResolve_ExtensionResolutionCarriesNoAnswer(t *testing.T) {
	h := newFlowHarness(t)
	f := h.createFlow(t, "4524")
	ext := h.createExtension(t, "2524")
	mbStore := pbxpg.NewMailboxStore()

	var mb ports.MailboxRecord
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		mb, err = mbStore.GetMailboxByExtension(ctx, tx, h.tenant, ext.Extension.ID)
		return err
	}))
	require.NoError(t, h.publishCandidate(t, f.ID, graphDoc("ring", map[string]string{
		"ring": gotoNode("extension", ext.Extension.ID.String()),
	})))

	flow, target := h.arriveAt(t, f.Number, shareddomain.NewCallID())
	res, err := flow.Resolve(context.Background(), target)
	require.NoError(t, err)
	require.NotNil(t, res.Destination)
	require.NotNil(t, res.Destination.NoAnswer)
	assert.Equal(t, domain.VoicemailNoAnswerSeconds, res.Destination.RingSeconds)
	assert.Equal(t, string(domain.FlowDestVoicemail), res.Destination.NoAnswer.Kind)
	parsed, err := domain.ParseVoicemailRef(res.Destination.NoAnswer.Ref)
	require.NoError(t, err)
	assert.Equal(t, mb.Mailbox.ID, parsed.MailboxID)

	// Disabling the mailbox removes the fallback on subsequent calls.
	disabledCfg := mb.Mailbox.Config
	disabledCfg.Enabled = false
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return mbStore.UpdateMailboxConfig(ctx, tx, h.tenant, mb.Mailbox.ID, disabledCfg, time.Now().UTC())
	}))

	res2, err := flow.Resolve(context.Background(), target)
	require.NoError(t, err)
	require.NotNil(t, res2.Destination)
	assert.Nil(t, res2.Destination.NoAnswer)
	assert.Zero(t, res2.Destination.RingSeconds)
}

// ivr-menu-shortcuts 1.3: PublishFlow validates direct_dial_allow even when
// direct_dial is false and persists valid entries end-to-end.
func TestPublishFlow_DirectDialAllowValidatedAndPersisted(t *testing.T) {
	h := newFlowHarness(t)
	f := h.createFlow(t, "4540")

	bad := domain.FlowGraph{SchemaVersion: 2, Entry: "main", Nodes: map[domain.NodeID]domain.Node{
		"main": {Kind: domain.NodeMenu, Menu: &domain.MenuNode{
			Prompt: "sound:main", TimeoutSeconds: 5, Retries: 1,
			DirectDial: false, DirectDialAllow: []string{"300-200"},
			Options: map[string]domain.NodeID{"1": "bye"},
		}},
		"bye": {Kind: domain.NodeHangup, Hangup: &domain.HangupNode{Reason: "done"}},
	}}
	_, err := h.svc.PublishFlow(h.ctx, h.tenant, f.ID, bad, nil)
	require.ErrorIs(t, err, domain.ErrGraphDirectDialAllow)
	var ge *domain.GraphError
	require.ErrorAs(t, err, &ge)
	assert.Equal(t, domain.NodeID("main"), ge.Node)

	good := domain.FlowGraph{SchemaVersion: 2, Entry: "main", Nodes: map[domain.NodeID]domain.Node{
		"main": {Kind: domain.NodeMenu, Menu: &domain.MenuNode{
			Prompt: "sound:main", TimeoutSeconds: 5, Retries: 1,
			DirectDial: true, DirectDialAllow: []string{"100", "200-299"},
			Options: map[string]domain.NodeID{"1": "bye"},
		}},
		"bye": {Kind: domain.NodeHangup, Hangup: &domain.HangupNode{Reason: "done"}},
	}}
	published, err := h.svc.PublishFlow(h.ctx, h.tenant, f.ID, good, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"100", "200-299"}, published.Graph.Nodes["main"].Menu.DirectDialAllow)
}
