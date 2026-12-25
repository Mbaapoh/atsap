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
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// Publish/activate validation across aggregates (task 3.1, design D6).
//
// PublishFlow still takes the v1 request until task 3.3 puts graphs on
// the wire, so a v2 candidate is published here by publishCandidate: it is
// written as a new, inactive revision and then made active through
// RollbackFlow, which runs the same validator as PublishFlow on the graph
// being activated. Task 3.3 switches publishCandidate to PublishFlow.

// flowHarness adds schedules and the fraud guard (the outbound policy an
// external destination is screened against) to the inbound harness.
type flowHarness struct {
	*scheduleHarness
}

func newFlowHarness(t *testing.T) *flowHarness {
	t.Helper()
	sh := newScheduleHarness(t)
	sh.svc = sh.svc.WithFraudGuard(pbxpg.NewOutboundPolicyStore(), pbxpg.NewSpendStore(), pbxpg.NewAttemptStore(), nil)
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

// publishCandidate publishes a v2 graph document as the flow's next
// revision (see the file comment) and returns the publish error.
func (h *flowHarness) publishCandidate(t *testing.T, flowID shareddomain.FlowID, graph string) error {
	t.Helper()
	var version int
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM ivr_flow_versions WHERE flow_id=$1`, flowID.String()).Scan(&version); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, business_start_minute, business_end_minute, schema_version, graph, published_by)
			VALUES ($1, $2, $3, 0, 0, 2, $4::jsonb, $5)`, h.tenant.String(), flowID.String(), version, graph, uuid.New())
		return err
	}))
	_, err := h.svc.RollbackFlow(h.ctx, h.tenant, flowID, version)
	return err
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
	_, err := h.svc.PublishFlow(h.ctx, h.tenant, f.ID, domain.FlowConfig{OpenExtensionID: &ghost})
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
	_, err = h.svc.PublishFlow(h.ctx, h.tenant, f.ID, domain.FlowConfig{OpenExtensionID: &second.Extension.ID})
	require.NoError(t, err)
	require.NoError(t, h.svc.DeleteExtension(h.ctx, h.tenant, first.Extension.ID))

	_, err = h.svc.RollbackFlow(h.ctx, h.tenant, f.ID, 1)
	h.requireRefusedKeepingPrevious(t, err, domain.ErrGraphExtensionNotFound, "ext-"+first.Extension.ID.String(), f.ID, 2)

	third := h.createExtension(t, "1603")
	_, err = h.svc.PublishFlow(h.ctx, h.tenant, f.ID, domain.FlowConfig{OpenExtensionID: &third.Extension.ID})
	require.NoError(t, err)
	got, err := h.svc.RollbackFlow(h.ctx, h.tenant, f.ID, 2)
	require.NoError(t, err, "a revision whose targets exist rolls back")
	assert.Equal(t, 2, got.ActiveVersion)
}

// Scenario "A reserved destination kind is refused".
func TestPublishFlow_QueueDestinationRefused(t *testing.T) {
	h := newFlowHarness(t)
	f := h.createFlow(t, "4505")
	err := h.publishCandidate(t, f.ID, graphDoc("main", map[string]string{
		"main":  menuNode(`"1":"sales"`),
		"sales": gotoNode("queue", "sales"),
	}))
	h.requireRefusedKeepingPrevious(t, err, domain.ErrDestinationKindNotAvailable, "sales", f.ID, 1)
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
