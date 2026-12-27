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

	identityapp "atsap-api/internal/identity/application"
	identitydomain "atsap-api/internal/identity/domain"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// Scenario "A supervisor reads a queue's status" (I, task 5.1, design D8):
// GetQueueLive builds each snapshot from the tenant's own rows under RLS.
// Holding callers (waiting, offered) are ranked priority first, then join
// time; connected and ended callers are left out; every member agent is
// counted and listed with its name, state and reason label. Empty
// queue_ids reads every queue by name; a missing or another tenant's id
// is not found for the whole call; the read needs pbx.queue.read.
func TestGetQueueLive_SnapshotUnderRLS(t *testing.T) {
	h := newQueueHarness(t)
	support := h.createQueue(t, newQueueConfig("Support"))
	billing := h.createQueue(t, newQueueConfig("Billing"))
	ana, ben := h.person(t, "Ana Ndip"), h.person(t, "Ben Tabe")
	h.withExtension(t, ana, "1001")
	h.withExtension(t, ben, "1002")
	_, err := h.addMember(ben, support.ID, 1)
	require.NoError(t, err)
	_, err = h.addMember(ana, support.ID, 2)
	require.NoError(t, err)
	_, err = h.svc.AddQueueMember(h.ctx, ports.QueueMemberCommand{TenantID: h.tenant, QueueID: billing.ID, PrincipalID: ana, Position: 1, Enabled: false})
	require.NoError(t, err)

	inTenant := func(fn func(ctx context.Context, tx pgx.Tx) error) {
		t.Helper()
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, fn))
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		inTenant(func(ctx context.Context, tx pgx.Tx) error { _, err := tx.Exec(ctx, sql, args...); return err })
	}
	exec(`UPDATE agents SET state = 'NotReady', reason_code = 'LUNCH' WHERE principal_id = $1`, ana.String())
	var lunch string
	inTenant(func(ctx context.Context, tx pgx.Tx) error {
		codes, err := pbxpg.NewAgentStore().ListReasonCodes(ctx, tx, h.tenant)
		for _, c := range codes {
			if c.Code == "LUNCH" {
				lunch = c.Label
			}
		}
		return err
	})
	require.NotEmpty(t, lunch, "LUNCH is a seeded tenant code")

	entries := pbxpg.NewQueueEntryStore()
	join := func(queue uuid.UUID, priority int, number string, ago time.Duration) uuid.UUID {
		id := uuid.New()
		inTenant(func(ctx context.Context, tx pgx.Tx) error {
			e := ports.QueueEntry{QueueID: queue, CallID: uuid.New(), CallerNumber: number}
			e.ID, e.Priority = id, priority
			if _, err := entries.JoinEntry(ctx, tx, h.tenant, e); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE queue_entries SET entered_at = now() - make_interval(secs => $2) WHERE id = $1`, id, ago.Seconds())
			return err
		})
		return id
	}
	low := join(support.ID, 0, "+237670000001", 90*time.Second)
	high := join(support.ID, 5, "", 20*time.Second)
	connected := join(support.ID, 9, "+237670000003", 300*time.Second)
	ended := join(support.ID, 9, "+237670000004", 400*time.Second)
	inTenant(func(ctx context.Context, tx pgx.Tx) error {
		offer := uuid.New()
		if _, err := entries.ClaimEntry(ctx, tx, h.tenant, high, uuid.New(), []shareddomain.PrincipalID{ben}); err != nil {
			return err
		}
		if _, err := entries.ClaimEntry(ctx, tx, h.tenant, connected, offer, []shareddomain.PrincipalID{ben}); err != nil {
			return err
		}
		if _, err := entries.ConnectEntry(ctx, tx, h.tenant, offer, ben); err != nil {
			return err
		}
		_, err := entries.CloseEntry(ctx, tx, h.tenant, ended, ports.QueueEntryClose{Status: domain.EntryAbandoned, EndReason: domain.EndReasonAbandoned})
		return err
	})

	before := time.Now()
	all, err := h.svc.GetQueueLive(h.ctx, h.tenant, nil)
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, "Billing", all[0].Name, "ordered by queue name")
	snap := all[1]
	assert.Equal(t, support.ID, snap.QueueID)
	assert.WithinDuration(t, before, snap.GeneratedAt, 5*time.Second, "generated_at is the database clock")
	assert.Equal(t, 2, snap.Waiting, "waiting and offered hold; connected and ended do not")
	assert.InDelta(t, 90, snap.LongestWait.Seconds(), 3)
	require.Len(t, snap.Entries, 2)
	assert.Equal(t, high, snap.Entries[0].EntryID, "priority 5 is offered before priority 0")
	assert.Equal(t, domain.EntryOffered, snap.Entries[0].Status)
	assert.Empty(t, snap.Entries[0].CallerNumber)
	assert.Equal(t, low, snap.Entries[1].EntryID)
	assert.Equal(t, 2, snap.Entries[1].Position)
	assert.Equal(t, "+237670000001", snap.Entries[1].CallerNumber)
	assert.InDelta(t, 90, snap.Entries[1].Waited.Seconds(), 3)

	assert.Equal(t, map[domain.AgentState]int{domain.AgentLoggedOut: 1, domain.AgentNotReady: 1}, snap.AgentsByState)
	require.Len(t, snap.Agents, 2)
	assert.Equal(t, ben, snap.Agents[0].PrincipalID, "ordered by member position")
	assert.Equal(t, "Ben Tabe", snap.Agents[0].DisplayName)
	assert.Equal(t, domain.AgentLoggedOut, snap.Agents[0].State)
	assert.Equal(t, "Ana Ndip", snap.Agents[1].DisplayName)
	assert.Equal(t, domain.AgentNotReady, snap.Agents[1].State)
	assert.Equal(t, "LUNCH", snap.Agents[1].ReasonCode)
	assert.Equal(t, lunch, snap.Agents[1].ReasonLabel)
	assert.False(t, snap.Agents[1].StateSince.IsZero())
	assert.True(t, snap.Agents[1].Enabled)

	bill := all[0]
	assert.Zero(t, bill.Waiting)
	assert.Empty(t, bill.Entries)
	require.Len(t, bill.Agents, 1)
	assert.False(t, bill.Agents[0].Enabled, "a disabled membership is listed and counted")
	assert.Equal(t, 1, bill.AgentsByState[domain.AgentNotReady])

	one, err := h.svc.GetQueueLive(h.ctx, h.tenant, []uuid.UUID{support.ID, support.ID})
	require.NoError(t, err)
	require.Len(t, one, 1, "a repeated id is answered once")
	assert.Equal(t, support.ID, one[0].QueueID)

	_, err = h.svc.GetQueueLive(h.ctx, h.tenant, []uuid.UUID{support.ID, uuid.New()})
	assert.ErrorIs(t, err, ports.ErrQueueNotFound, "one missing id fails the whole call")

	other := identitydomain.Tenant{ID: shareddomain.NewTenantID(), Name: "Globex", Status: identitydomain.TenantActive, ResidencyZone: "EU"}
	require.NoError(t, h.identity.CreateTenant(context.Background(), other, 0))
	otherCtx := identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: other.ID, PrincipalID: shareddomain.NewPrincipalID()})
	_, foreignErr := h.svc.GetQueueLive(otherCtx, other.ID, []uuid.UUID{support.ID})
	_, missingErr := h.svc.GetQueueLive(otherCtx, other.ID, []uuid.UUID{uuid.New()})
	assert.ErrorIs(t, foreignErr, ports.ErrQueueNotFound)
	assert.Equal(t, missingErr.Error(), foreignErr.Error(), "another tenant's queue reads as a missing one")
	none, err := h.svc.GetQueueLive(otherCtx, other.ID, nil)
	require.NoError(t, err)
	assert.Empty(t, none, "RLS: the other tenant sees no queue")

	h.authz.calls = nil
	h.authz.deny = identityports.ErrPermissionDenied
	_, err = h.svc.GetQueueLive(h.ctx, h.tenant, nil)
	assert.ErrorIs(t, err, identityports.ErrPermissionDenied)
	assert.Contains(t, h.authz.calls, "pbx.queue.read on "+h.tenant.String())
}
