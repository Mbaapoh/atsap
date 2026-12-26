//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
	telephonypostgres "atsap-api/internal/telephony/postgres"
)

// scopedCalls is the calls-role-scoping fixture for one tenant: the
// agent's ended internal call, a colleague's ended call, an unattributed
// carrier call (no principal on any leg) and the agent's in-flight
// inbound call, one second apart.
type scopedCalls struct {
	agent, colleague               shareddomain.PrincipalID
	own, colleagues, carrier, live *domain.Call
}

func seedScopedCalls(t *testing.T, store *telephonypostgres.CallStore, tenant shareddomain.TenantID, base time.Time) scopedCalls {
	t.Helper()
	return seedScopedCallsFor(t, store, tenant, base, shareddomain.NewPrincipalID(), shareddomain.NewPrincipalID())
}

func seedScopedCallsFor(t *testing.T, store *telephonypostgres.CallStore, tenant shareddomain.TenantID, base time.Time, agent, colleague shareddomain.PrincipalID) scopedCalls {
	t.Helper()
	ctx := context.Background()
	s := scopedCalls{agent: agent, colleague: colleague}
	mk := func(dir domain.Direction, at time.Time, callerP, calleeP *shareddomain.PrincipalID, end bool) *domain.Call {
		c := domain.NewCall(shareddomain.NewCallID(), tenant, dir, "1000", "1001", at)
		a := &domain.CallParticipant{ID: shareddomain.NewParticipantID(), CallID: c.ID, TenantID: tenant, Role: domain.RoleCaller, EndpointURI: "PJSIP/a", PrincipalID: callerP}
		b := &domain.CallParticipant{ID: shareddomain.NewParticipantID(), CallID: c.ID, TenantID: tenant, Role: domain.RoleAgent, EndpointURI: "PJSIP/b", PrincipalID: calleeP}
		require.NoError(t, c.AddParticipant(a))
		require.NoError(t, c.AddParticipant(b))
		require.NoError(t, c.TransitionToScreening())
		_, err := c.ApplyScreeningVerdict(true, true, at)
		require.NoError(t, err)
		require.NoError(t, c.TransitionToPresenting())
		_, err = c.ConnectParticipant(a.ID, at)
		require.NoError(t, err)
		_, err = c.ConnectParticipant(b.ID, at)
		require.NoError(t, err)
		if end {
			_, err = c.Terminate("normal clearing", at.Add(500*time.Millisecond))
			require.NoError(t, err)
		}
		require.NoError(t, store.SaveCall(ctx, c, nil))
		return c
	}
	s.own = mk(domain.Internal, base, &agent, nil, true)
	s.colleagues = mk(domain.Internal, base.Add(time.Second), &colleague, nil, true)
	s.carrier = mk(domain.Inbound, base.Add(2*time.Second), nil, nil, true)
	s.live = mk(domain.Inbound, base.Add(3*time.Second), nil, &agent, false)
	return s
}

func ids(calls []ports.CallSummary) []shareddomain.CallID {
	out := make([]shareddomain.CallID, 0, len(calls))
	for _, c := range calls {
		out = append(out, c.ID)
	}
	return out
}

func TestCallStore_ListCallsByParticipant(t *testing.T) {
	databaseURL := testDatabaseURL(t)
	resetSchema(t, databaseURL)
	ctx := context.Background()
	pool, err := corepostgres.Open(ctx, databaseURL)
	require.NoError(t, err)
	defer pool.Close()
	tenant := shareddomain.NewTenantID()
	seedTenant(t, pool, tenant)
	store := telephonypostgres.NewCallStore(pool)
	s := seedScopedCalls(t, store, tenant, time.Now().UTC().Truncate(time.Second))

	mine, err := store.ListCalls(ctx, tenant, ports.CallFilter{Participant: &s.agent}, 50, 0)
	require.NoError(t, err)
	assert.Equal(t, []shareddomain.CallID{s.live.ID, s.own.ID}, ids(mine),
		"own calls only, in-flight included; never the colleague's or the unattributed carrier call")

	theirs, err := store.ListCalls(ctx, tenant, ports.CallFilter{Participant: &s.colleague}, 50, 0)
	require.NoError(t, err)
	assert.Equal(t, []shareddomain.CallID{s.colleagues.ID}, ids(theirs))

	nobody := shareddomain.NewPrincipalID()
	none, err := store.ListCalls(ctx, tenant, ports.CallFilter{Participant: &nobody}, 50, 0)
	require.NoError(t, err)
	assert.Empty(t, none, "a principal on no call lists nothing")

	all, err := store.ListCalls(ctx, tenant, ports.CallFilter{}, 50, 0)
	require.NoError(t, err)
	assert.Len(t, all, 4, "no participant filter keeps the tenant")
}

func TestListCalls_AgentFiltersApplyWithinScope(t *testing.T) {
	databaseURL := testDatabaseURL(t)
	resetSchema(t, databaseURL)
	ctx := context.Background()
	pool, err := corepostgres.Open(ctx, databaseURL)
	require.NoError(t, err)
	defer pool.Close()
	tenant := shareddomain.NewTenantID()
	seedTenant(t, pool, tenant)
	store := telephonypostgres.NewCallStore(pool)
	base := time.Now().UTC().Truncate(time.Second)
	s := seedScopedCalls(t, store, tenant, base)

	term, err := store.ListCalls(ctx, tenant, ports.CallFilter{Participant: &s.agent, State: domain.CallTerminated}, 50, 0)
	require.NoError(t, err)
	assert.Equal(t, []shareddomain.CallID{s.own.ID}, ids(term))

	in, err := store.ListCalls(ctx, tenant, ports.CallFilter{Participant: &s.agent, Direction: domain.Inbound}, 50, 0)
	require.NoError(t, err)
	assert.Equal(t, []shareddomain.CallID{s.live.ID}, ids(in), "the carrier call is inbound but not the agent's")

	window, err := store.ListCalls(ctx, tenant, ports.CallFilter{Participant: &s.agent, From: base, To: base.Add(3 * time.Second)}, 50, 0)
	require.NoError(t, err)
	assert.Equal(t, []shareddomain.CallID{s.own.ID}, ids(window))

	page, err := store.ListCalls(ctx, tenant, ports.CallFilter{Participant: &s.agent}, 1, 1)
	require.NoError(t, err)
	assert.Equal(t, []shareddomain.CallID{s.own.ID}, ids(page), "paging counts only rows in scope")
}

func TestCallStore_GetCallMissIsErrCallNotFound(t *testing.T) {
	databaseURL := testDatabaseURL(t)
	resetSchema(t, databaseURL)
	ctx := context.Background()
	pool, err := corepostgres.Open(ctx, databaseURL)
	require.NoError(t, err)
	defer pool.Close()
	tenantA, tenantB := shareddomain.NewTenantID(), shareddomain.NewTenantID()
	seedTenant(t, pool, tenantA)
	seedTenant(t, pool, tenantB)
	store := telephonypostgres.NewCallStore(pool)
	s := seedScopedCalls(t, store, tenantA, time.Now().UTC().Truncate(time.Second))

	_, err = store.GetCall(ctx, tenantA, shareddomain.NewCallID())
	require.ErrorIs(t, err, ports.ErrCallNotFound, "unknown id")
	_, err = store.GetCall(ctx, tenantB, s.own.ID)
	require.ErrorIs(t, err, ports.ErrCallNotFound, "another tenant's id is hidden by RLS")

	got, err := store.GetCall(ctx, tenantA, s.own.ID)
	require.NoError(t, err)
	require.Len(t, got.Participants, 2)
	var principals []shareddomain.PrincipalID
	for _, p := range got.Participants {
		if p.PrincipalID != nil {
			principals = append(principals, *p.PrincipalID)
		}
	}
	assert.Equal(t, []shareddomain.PrincipalID{s.agent}, principals, "the participant principal is read back")
}
