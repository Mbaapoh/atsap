//go:build integration

package application_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// agentEvents reads p's queue_events rows, oldest first.
func (h *agentHarness) agentEvents(t *testing.T, p shareddomain.PrincipalID) []ports.QueueEvent {
	t.Helper()
	var out []ports.QueueEvent
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = pbxpg.NewQueueEventStore().ListEvents(ctx, tx, h.tenant, ports.QueueEventFilter{PrincipalID: p})
		return err
	}))
	return out
}

func eventKinds(evs []ports.QueueEvent) []ports.QueueEventKind {
	out := make([]ports.QueueEventKind, 0, len(evs))
	for _, ev := range evs {
		out = append(out, ev.Kind)
	}
	return out
}

// Design D7: every agent transition the agent makes appends its event in
// the transition's transaction: login, pause with the reason, a reason
// change, ready again and logout. A no-op and a refusal append nothing.
func TestAgentEvents_SelfTransitionsAppendEvents(t *testing.T) {
	h := newAgentHarness(t)
	p, pctx, _ := h.loggedIn(t, "Ana Ndip", "1001")

	_, err := h.agents.SetAgentState(pctx, ports.SetAgentStateCommand{TenantID: h.tenant, Ready: true})
	require.NoError(t, err, "Ready while Ready is a no-op")
	_, err = h.agents.SetAgentState(pctx, ports.SetAgentStateCommand{TenantID: h.tenant, Reason: "NOPE"})
	require.Error(t, err, "an unknown reason is refused")
	_, err = h.agents.SetAgentState(pctx, ports.SetAgentStateCommand{TenantID: h.tenant, Reason: "LUNCH"})
	require.NoError(t, err)
	_, err = h.agents.SetAgentState(pctx, ports.SetAgentStateCommand{TenantID: h.tenant, Reason: "BREAK"})
	require.NoError(t, err)
	_, err = h.agents.SetAgentState(pctx, ports.SetAgentStateCommand{TenantID: h.tenant, Ready: true})
	require.NoError(t, err)
	_, err = h.agents.LogoutAgent(pctx, h.tenant, shareddomain.PrincipalID{})
	require.NoError(t, err)

	evs := h.agentEvents(t, p)
	assert.Equal(t, []ports.QueueEventKind{
		ports.EventAgentLogin, ports.EventAgentPause, ports.EventAgentPause, ports.EventAgentReady, ports.EventAgentLogout,
	}, eventKinds(evs))
	require.Len(t, evs, 5)
	assert.Equal(t, "LUNCH", evs[1].Data.ReasonCode)
	assert.Equal(t, "BREAK", evs[2].Data.ReasonCode, "a reason change is logged")
	for _, ev := range evs {
		assert.Equal(t, p, ev.PrincipalID)
		assert.Equal(t, uuid.Nil, ev.QueueID, "an agent transition names no queue")
	}
}

// A supervisor's force appends the target's event; while the agent is on
// a call the force is pending (no event), and it is logged when the
// pending state applies at the end of the call.
func TestAgentEvents_ForcedChangesAppendTheTargetsEvents(t *testing.T) {
	h := newAgentHarness(t)
	_, adminCtx := h.member(t, "Admin", "TENANT_ADMIN")
	ana, _, _ := h.loggedIn(t, "Ana Ndip", "1001")
	ben, benCtx := h.member(t, "Ben Tabe", "AGENT")
	h.agent(t, ben)
	h.owned(t, "1002", ben, true)
	ref := h.busy(benCtx, t, ben)

	_, err := h.agents.SetAgentState(adminCtx, ports.SetAgentStateCommand{TenantID: h.tenant, Target: ana, Reason: "LUNCH"})
	require.NoError(t, err)
	_, err = h.agents.LogoutAgent(adminCtx, h.tenant, ana)
	require.NoError(t, err)
	assert.Equal(t, []ports.QueueEventKind{ports.EventAgentLogin, ports.EventAgentPause, ports.EventAgentLogout},
		eventKinds(h.agentEvents(t, ana)))

	_, err = h.agents.LogoutAgent(adminCtx, h.tenant, ben)
	require.NoError(t, err)
	assert.Equal(t, []ports.QueueEventKind{ports.EventAgentLogin}, eventKinds(h.agentEvents(t, ben)),
		"a pending logout is not a transition")
	_, err = h.agents.Apply(context.Background(), h.tenant, ben, domain.AgentEvent{Kind: domain.EvWorkEnded, Ref: ref.String()}, application.ApplyOptions{})
	require.NoError(t, err)
	assert.Equal(t, []ports.QueueEventKind{ports.EventAgentLogin, ports.EventAgentLogout}, eventKinds(h.agentEvents(t, ben)),
		"the pending logout is logged when it applies")
}

// System events: a missed offer is RINGNOANSWER naming the offer, the
// autopause is AGENT_PAUSE reason missed, wrap-up is AGENT_WRAPUP and its
// end is AGENT_READY.
func TestAgentEvents_OfferOutcomesAndWrapUpAppendEvents(t *testing.T) {
	h := newAgentHarness(t)
	p, pctx, _ := h.loggedIn(t, "Ana Ndip", "1001")
	reserve := func() uuid.UUID {
		ref := uuid.New()
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, ok, err := h.store.Reserve(ctx, tx, h.tenant, p, ports.AgentReservation{ID: uuid.New(), Kind: "queue", Ref: ref, TTL: time.Minute})
			require.True(t, ok)
			return err
		}))
		return ref
	}
	autopause := application.ApplyOptions{AutopauseAfter: 2}

	first := reserve()
	_, err := h.agents.Apply(context.Background(), h.tenant, p, domain.AgentEvent{Kind: domain.EvOfferMissed, Ref: first.String()}, autopause)
	require.NoError(t, err)
	second := reserve()
	_, err = h.agents.Apply(context.Background(), h.tenant, p, domain.AgentEvent{Kind: domain.EvOfferMissed, Ref: second.String()}, autopause)
	require.NoError(t, err)
	_, err = h.agents.SetAgentState(pctx, ports.SetAgentStateCommand{TenantID: h.tenant, Ready: true})
	require.NoError(t, err)

	call := reserve()
	_, err = h.agents.Apply(context.Background(), h.tenant, p, domain.AgentEvent{Kind: domain.EvOfferAnswered, Ref: call.String()}, application.ApplyOptions{})
	require.NoError(t, err)
	_, err = h.agents.Apply(context.Background(), h.tenant, p, domain.AgentEvent{Kind: domain.EvWorkEnded, Ref: call.String()}, application.ApplyOptions{WrapUpSeconds: 15})
	require.NoError(t, err)
	_, err = h.agents.FinishWrapUp(pctx, h.tenant)
	require.NoError(t, err)

	evs := h.agentEvents(t, p)
	assert.Equal(t, []ports.QueueEventKind{
		ports.EventAgentLogin, ports.EventRingNoAnswer, ports.EventAgentPause, ports.EventAgentReady,
		ports.EventAgentWrapUp, ports.EventAgentReady,
	}, eventKinds(evs))
	require.Len(t, evs, 6)
	assert.Equal(t, first.String(), evs[1].Data.OfferID)
	assert.Equal(t, domain.ReasonMissed, evs[2].Data.ReasonCode)
}

// Scenario "An orphaned reservation is released": the sweeper's release
// appends RESERVATION_EXPIRED naming the reservation.
func TestAgentEvents_SweeperReservationExpiryAppendsEvent(t *testing.T) {
	h := newAgentHarness(t)
	p, _, _ := h.loggedIn(t, "Ana Ndip", "1001")
	ref := uuid.New()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, ok, err := h.store.Reserve(ctx, tx, h.tenant, p, ports.AgentReservation{ID: uuid.New(), Kind: "queue", Ref: ref, TTL: 30 * time.Second})
		require.True(t, ok)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE agents SET reserved_until = NOW() - interval '1 second' WHERE principal_id = $1`, p.String())
		return err
	}))

	require.NoError(t, h.sweeper().Sweep(context.Background(), time.Now().UTC()))

	evs := h.agentEvents(t, p)
	assert.Equal(t, []ports.QueueEventKind{ports.EventAgentLogin, ports.EventReservationExpired}, eventKinds(evs))
	require.Len(t, evs, 2)
	assert.Equal(t, ref.String(), evs[1].Data.OfferID)
}
