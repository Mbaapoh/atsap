//go:build integration

package application_test

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identitydomain "atsap-api/internal/identity/domain"
	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

func (h *agentHarness) sweeper() *application.AgentSweeper {
	return application.NewAgentSweeper(h.agents, pbxpg.NewAgentSweepStore(h.pool), slog.New(slog.NewTextHandler(io.Discard, nil)))
}

// loggedIn makes a Ready agent at a registered, owned extension.
func (h *agentHarness) loggedIn(t *testing.T, name, number string) (shareddomain.PrincipalID, context.Context, shareddomain.ExtensionID) {
	t.Helper()
	p, pctx := h.member(t, name, "AGENT")
	h.agent(t, p)
	ext := h.owned(t, number, p, true)
	_, err := h.agents.LoginAgent(pctx, h.tenant, "")
	require.NoError(t, err)
	return p, pctx, ext
}

// Scenario "An orphaned reservation is released": past reserved_until the
// sweeper returns the agent to Ready (the entry's return is task 3.6).
func TestSweep_ExpiredReservationReturnsReady(t *testing.T) {
	h := newAgentHarness(t)
	p, _, _ := h.loggedIn(t, "Ana Ndip", "1001")
	fresh, _, _ := h.loggedIn(t, "Ben Tabe", "1002")
	for _, who := range []shareddomain.PrincipalID{p, fresh} {
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, ok, err := h.store.Reserve(ctx, tx, h.tenant, who, ports.AgentReservation{ID: uuid.New(), Kind: "queue", Ref: uuid.New(), TTL: 30 * time.Second})
			require.True(t, ok)
			return err
		}))
	}
	// Only Ana's deadline has passed.
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE agents SET reserved_until = NOW() - interval '1 second' WHERE principal_id = $1`, p.String())
		return err
	}))
	conn := h.listen(t)

	require.NoError(t, h.sweeper().Sweep(context.Background(), time.Now().UTC()))

	assert.Equal(t, domain.AgentReady, h.record(t, p).Agent.State)
	assert.Equal(t, domain.AgentReserved, h.record(t, fresh).Agent.State, "a live reservation is left alone")
	payload, ok := nextWake(t, conn)
	require.True(t, ok, "the released agent wakes the dispatchers")
	assert.Equal(t, h.tenant.String()+":*", payload)
}

// Scenario "Wrap-up follows a queue call": wrap-up ends by itself at
// wrapup_until.
func TestSweep_WrapUpExpiresToReady(t *testing.T) {
	h := newAgentHarness(t)
	p, _, _ := h.loggedIn(t, "Ana Ndip", "1001")
	ref := uuid.New()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := h.store.Reserve(ctx, tx, h.tenant, p, ports.AgentReservation{ID: uuid.New(), Kind: "queue", Ref: ref, TTL: time.Minute})
		return err
	}))
	_, err := h.agents.Apply(context.Background(), h.tenant, p, domain.AgentEvent{Kind: domain.EvOfferAnswered, Ref: ref.String()}, application.ApplyOptions{})
	require.NoError(t, err)
	_, err = h.agents.Apply(context.Background(), h.tenant, p, domain.AgentEvent{Kind: domain.EvWorkEnded, Ref: ref.String()}, application.ApplyOptions{WrapUpSeconds: 15})
	require.NoError(t, err)

	sw := h.sweeper()
	require.NoError(t, sw.Sweep(context.Background(), h.clock.Now().Add(10*time.Second)))
	assert.Equal(t, domain.AgentWrapUp, h.record(t, p).Agent.State, "inside wrap-up nothing changes")

	require.NoError(t, sw.Sweep(context.Background(), h.clock.Now().Add(16*time.Second)))
	assert.Equal(t, domain.AgentReady, h.record(t, p).Agent.State)
}

// Scenario "A device that stays offline makes the agent not ready": the
// grace runs from the first sweep that saw no registered device (the
// registration read is faked at the port); registering again inside the
// grace keeps the agent Ready, and coming back afterwards does not
// restore Ready.
func TestSweep_OfflineGraceSetsNotReadyOffline(t *testing.T) {
	h := newAgentHarness(t)
	p, _, ext := h.loggedIn(t, "Ana Ndip", "1001")
	sw := h.sweeper()

	h.regs.set(ext, false)
	require.NoError(t, sw.Sweep(context.Background(), h.clock.Now()))
	h.clock.advance(30 * time.Second)
	h.regs.set(ext, true)
	require.NoError(t, sw.Sweep(context.Background(), h.clock.Now()))
	h.regs.set(ext, false)
	h.clock.advance(30 * time.Second)
	require.NoError(t, sw.Sweep(context.Background(), h.clock.Now()))
	h.clock.advance(45 * time.Second)
	require.NoError(t, sw.Sweep(context.Background(), h.clock.Now()))
	assert.Equal(t, domain.AgentReady, h.record(t, p).Agent.State, "a reboot inside the grace is absorbed")

	h.clock.advance(20 * time.Second) // 65 s since this outage began
	require.NoError(t, sw.Sweep(context.Background(), h.clock.Now()))
	rec := h.record(t, p)
	assert.Equal(t, domain.AgentNotReady, rec.Agent.State)
	assert.Equal(t, domain.ReasonOffline, rec.Agent.Reason)

	h.regs.set(ext, true)
	require.NoError(t, sw.Sweep(context.Background(), h.clock.Now()))
	assert.Equal(t, domain.AgentNotReady, h.record(t, p).Agent.State, "no flapping back to Ready")
}

// The tenant's offline_grace_seconds applies.
func TestSweep_OfflineGraceIsTheTenantSetting(t *testing.T) {
	h := newAgentHarness(t)
	p, _, ext := h.loggedIn(t, "Ana Ndip", "1001")
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return h.store.UpdateAgentSettings(ctx, tx, h.tenant, ports.AgentSettings{OfflineGraceSeconds: 15})
	}))
	sw := h.sweeper()
	h.regs.set(ext, false)
	require.NoError(t, sw.Sweep(context.Background(), h.clock.Now()))
	h.clock.advance(16 * time.Second)
	require.NoError(t, sw.Sweep(context.Background(), h.clock.Now()))
	assert.Equal(t, domain.AgentNotReady, h.record(t, p).Agent.State)
}

// An agent whose membership is no longer Active is logged out by the
// sweeper (design D1, until the identity hook): at once when idle,
// pending while on a call (INV-03).
func TestSweep_InactiveMembershipLogsOut(t *testing.T) {
	h := newAgentHarness(t)
	idle, _, _ := h.loggedIn(t, "Ana Ndip", "1001")
	onCall, onCallCtx := h.member(t, "Ben Tabe", "AGENT")
	h.agent(t, onCall)
	h.owned(t, "1002", onCall, true)
	h.busy(onCallCtx, t, onCall)
	stays, _, _ := h.loggedIn(t, "Cleo Mbah", "1003")
	for _, p := range []shareddomain.PrincipalID{idle, onCall} {
		require.NoError(t, h.identity.SetPrincipalStatus(context.Background(), h.tenant, p, identitydomain.PrincipalDisabled))
	}

	require.NoError(t, h.sweeper().Sweep(context.Background(), h.clock.Now()))

	assert.Equal(t, domain.AgentLoggedOut, h.record(t, idle).Agent.State)
	rec := h.record(t, onCall)
	assert.Equal(t, domain.AgentBusy, rec.Agent.State, "the call continues")
	assert.Equal(t, domain.AgentLoggedOut, rec.Agent.PendingState)
	assert.Equal(t, domain.AgentReady, h.record(t, stays).Agent.State)
}

// --- task 3.6: an expired queue reservation returns its entry -----------

// queueSweeper is a sweeper wired to the queue outcomes, as production
// wires it, so an expired queue reservation also returns its entry.
func (h *outcomeHarness) queueSweeper() *application.AgentSweeper {
	return application.NewAgentSweeper(h.agents, pbxpg.NewAgentSweepStore(h.pool), slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithQueueOutcomes(h.outcomes)
}

// expire moves the agents' reservation deadlines into the past.
func (h *outcomeHarness) expire(t *testing.T, agents ...shareddomain.PrincipalID) {
	t.Helper()
	for _, p := range agents {
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE agents SET reserved_until = NOW() - interval '1 second' WHERE principal_id = $1`, p.String())
			return err
		}))
	}
}

// Scenario "An orphaned reservation is released": the agent returns to
// Ready, the entry (found by the offer id, the reserved_ref) returns to
// waiting, and RESERVATION_EXPIRED is recorded for both, naming the
// offer. With ring_all the entry returns only when its last agent's
// reservation has expired.
func TestSweep_ExpiredQueueReservationReturnsEntryToWaiting(t *testing.T) {
	t.Run("one agent", func(t *testing.T) {
		h := newOutcomeHarness(t, nil)
		ana := h.readyAgent(t, "Ana", "2101")
		entry := h.join(t)
		offer := h.offer(t, entry, ana)
		h.expire(t, ana)

		require.NoError(t, h.queueSweeper().Sweep(context.Background(), time.Now().UTC()))

		rec := h.agentRec(t, ana)
		assert.Equal(t, domain.AgentReady, rec.Agent.State)
		assert.Zero(t, rec.Agent.MissedInRow, "an expiry is not a miss")
		e := h.entryRow(t, entry)
		assert.Equal(t, domain.EntryWaiting, e.Status)
		assert.Equal(t, uuid.Nil, e.OfferID)
		evs := h.entryEvents(t, entry)
		require.Len(t, evs, 2)
		assert.Equal(t, ports.EventReservationExpired, evs[1].Kind)
		assert.Equal(t, offer.String(), evs[1].Data.OfferID)
		var agentExpired []ports.QueueEvent
		for _, ev := range h.agentEvents(t, ana) {
			if ev.Kind == ports.EventReservationExpired {
				agentExpired = append(agentExpired, ev)
			}
		}
		require.Len(t, agentExpired, 1)
		assert.Equal(t, offer.String(), agentExpired[0].Data.OfferID)

		// A second pass changes nothing.
		require.NoError(t, h.queueSweeper().Sweep(context.Background(), time.Now().UTC()))
		assert.Len(t, h.entryEvents(t, entry), 2)
	})

	t.Run("ring all", func(t *testing.T) {
		h := newOutcomeHarness(t, func(c *domain.QueueConfig) { c.Strategy = domain.StrategyRingAll })
		ana := h.readyAgent(t, "Ana", "2101")
		ben := h.readyAgent(t, "Ben", "2102")
		entry := h.join(t)
		h.offer(t, entry, ana, ben)

		h.expire(t, ana)
		require.NoError(t, h.queueSweeper().Sweep(context.Background(), time.Now().UTC()))
		assert.Equal(t, domain.AgentReady, h.agentRec(t, ana).Agent.State)
		assert.Equal(t, domain.AgentReserved, h.agentRec(t, ben).Agent.State)
		assert.Equal(t, domain.EntryOffered, h.entryRow(t, entry).Status, "Ben still rings")

		h.expire(t, ben)
		require.NoError(t, h.queueSweeper().Sweep(context.Background(), time.Now().UTC()))
		assert.Equal(t, domain.AgentReady, h.agentRec(t, ben).Agent.State)
		assert.Equal(t, domain.EntryWaiting, h.entryRow(t, entry).Status)
	})

	t.Run("a live reservation is left alone", func(t *testing.T) {
		h := newOutcomeHarness(t, nil)
		ana := h.readyAgent(t, "Ana", "2101")
		entry := h.join(t)
		h.offer(t, entry, ana)
		require.NoError(t, h.queueSweeper().Sweep(context.Background(), time.Now().UTC()))
		assert.Equal(t, domain.AgentReserved, h.agentRec(t, ana).Agent.State)
		assert.Equal(t, domain.EntryOffered, h.entryRow(t, entry).Status)
	})
}

// Lock order (tasks.md 3.6): the sweeper locks the entry before its agent,
// as every outcome does, so a sweep and an outcome on the same entry at
// the same moment never deadlock. Each round races an expiry against the
// caller leaving; both succeed and the entry ends abandoned with the agent
// Ready, whichever ran first.
func TestSweep_ExpiryAndOutcomeOnOneEntryDoNotDeadlock(t *testing.T) {
	h := newOutcomeHarness(t, nil)
	ana := h.readyAgent(t, "Ana", "2101")
	for round := range 15 {
		entry := h.join(t)
		h.offer(t, entry, ana)
		h.expire(t, ana)

		start := make(chan struct{})
		errs := make(chan error, 2)
		go func() {
			<-start
			errs <- h.queueSweeper().Sweep(context.Background(), time.Now().UTC())
		}()
		go func() {
			<-start
			errs <- h.outcomes.CallerLeft(context.Background(), entryID(entry))
		}()
		close(start)
		for range 2 {
			select {
			case err := <-errs:
				require.NoError(t, err, "round %d", round)
			case <-time.After(15 * time.Second):
				t.Fatalf("round %d: a sweep and an outcome blocked each other", round)
			}
		}
		assert.Equal(t, domain.EntryAbandoned, h.entryRow(t, entry).Status, "round %d", round)
		require.Equal(t, domain.AgentReady, h.agentRec(t, ana).Agent.State, "round %d", round)
	}
}
