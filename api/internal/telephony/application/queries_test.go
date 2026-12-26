package application_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identityapp "atsap-api/internal/identity/application"
	identityports "atsap-api/internal/identity/ports"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/shared/event"
	"atsap-api/internal/telephony/application"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

// queryStore is the read side of the call store: GetCall answers from
// calls, ListCalls records the filter it was asked for.
type queryStore struct {
	calls   map[shareddomain.CallID]*domain.Call
	getErr  error
	listed  []ports.CallFilter
	listErr error
}

func (s *queryStore) SaveCall(context.Context, *domain.Call, []event.DomainEvent) error { return nil }
func (s *queryStore) AddChannelHistory(context.Context, shareddomain.TenantID, shareddomain.ParticipantID, ports.ChannelRef, ports.BridgeID, string) error {
	return nil
}
func (s *queryStore) RecordUsageTicks(context.Context, []domain.UsageTick) error { return nil }

func (s *queryStore) GetCall(_ context.Context, _ shareddomain.TenantID, id shareddomain.CallID) (*domain.Call, error) {
	if s.getErr != nil {
		return nil, s.getErr
	}
	c, ok := s.calls[id]
	if !ok {
		return nil, ports.ErrCallNotFound
	}
	return c, nil
}

func (s *queryStore) ListCalls(_ context.Context, _ shareddomain.TenantID, f ports.CallFilter, _, _ int) ([]ports.CallSummary, error) {
	s.listed = append(s.listed, f)
	return nil, s.listErr
}

func callWith(tenant shareddomain.TenantID, principals ...*shareddomain.PrincipalID) *domain.Call {
	c := domain.NewCall(shareddomain.NewCallID(), tenant, domain.Internal, "1000", "1001", time.Now().UTC())
	for _, p := range principals {
		c.Participants = append(c.Participants, &domain.CallParticipant{
			ID: shareddomain.NewParticipantID(), CallID: c.ID, TenantID: tenant, Role: domain.RoleCaller, PrincipalID: p,
		})
	}
	return c
}

func as(tenant shareddomain.TenantID, principal shareddomain.PrincipalID, roles ...string) context.Context {
	return identityapp.WithTenantContext(context.Background(), &identityports.TenantContext{TenantID: tenant, PrincipalID: principal, Roles: roles})
}

func TestCallQueries_ListNarrowsAgent(t *testing.T) {
	tenant, agent := shareddomain.NewTenantID(), shareddomain.NewPrincipalID()
	store := &queryStore{}
	q := application.NewCallQueries(store, store)

	_, err := q.ListCalls(as(tenant, agent, "AGENT"), tenant, ports.CallFilter{State: domain.CallActive}, 50, 0)
	require.NoError(t, err)
	require.Len(t, store.listed, 1)
	require.NotNil(t, store.listed[0].Participant)
	assert.Equal(t, agent, *store.listed[0].Participant, "an agent is narrowed to their own calls")
	assert.Equal(t, domain.CallActive, store.listed[0].State, "filters still apply within the scope")

	colleague := shareddomain.NewPrincipalID()
	_, err = q.ListCalls(as(tenant, agent), tenant, ports.CallFilter{Participant: &colleague}, 50, 0)
	require.NoError(t, err)
	require.NotNil(t, store.listed[1].Participant)
	assert.Equal(t, agent, *store.listed[1].Participant, "a requested participant is overwritten, not widened")
}

func TestCallQueries_ListKeepsTenantForAdminsAndSupervisors(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	for _, role := range []string{"TENANT_ADMIN", "PLATFORM_ADMIN", "SUPERVISOR"} {
		t.Run(role, func(t *testing.T) {
			store := &queryStore{}
			q := application.NewCallQueries(store, store)
			_, err := q.ListCalls(as(tenant, shareddomain.NewPrincipalID(), role), tenant, ports.CallFilter{}, 50, 0)
			require.NoError(t, err)
			require.Len(t, store.listed, 1)
			assert.Nil(t, store.listed[0].Participant, "the tenant's calls, whoever took part")
		})
	}
}

func TestCallQueries_ListStoreErrorPropagates(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	boom := errors.New("boom")
	store := &queryStore{listErr: boom}
	_, err := application.NewCallQueries(store, store).ListCalls(as(tenant, shareddomain.NewPrincipalID(), "SUPERVISOR"), tenant, ports.CallFilter{}, 50, 0)
	require.ErrorIs(t, err, boom)
}

func TestCallQueries_GetOwnCall(t *testing.T) {
	tenant, agent := shareddomain.NewTenantID(), shareddomain.NewPrincipalID()
	own := callWith(tenant, nil, &agent)
	store := &queryStore{calls: map[shareddomain.CallID]*domain.Call{own.ID: own}}
	got, err := application.NewCallQueries(store, store).GetCall(as(tenant, agent, "AGENT"), tenant, own.ID)
	require.NoError(t, err)
	assert.Equal(t, own.ID, got.ID)
}

func TestCallQueries_GetColleagueCallIsNotFound(t *testing.T) {
	tenant, agent, colleague := shareddomain.NewTenantID(), shareddomain.NewPrincipalID(), shareddomain.NewPrincipalID()
	theirs := callWith(tenant, &colleague, nil)
	store := &queryStore{calls: map[shareddomain.CallID]*domain.Call{theirs.ID: theirs}}
	q := application.NewCallQueries(store, store)

	got, err := q.GetCall(as(tenant, agent, "AGENT"), tenant, theirs.ID)
	require.ErrorIs(t, err, ports.ErrCallNotFound)
	assert.Nil(t, got, "nothing of the call leaks")

	_, unknown := q.GetCall(as(tenant, agent, "AGENT"), tenant, shareddomain.NewCallID())
	assert.Equal(t, unknown.Error(), err.Error(), "the same error as an id that exists nowhere")

	carrier := callWith(tenant, nil, nil)
	store.calls[carrier.ID] = carrier
	_, err = q.GetCall(as(tenant, agent, "AGENT"), tenant, carrier.ID)
	require.ErrorIs(t, err, ports.ErrCallNotFound, "an unattributed call is nobody's to narrowed callers")
}

func TestCallQueries_GetAnyCallForAdminsAndSupervisors(t *testing.T) {
	tenant, colleague := shareddomain.NewTenantID(), shareddomain.NewPrincipalID()
	theirs := callWith(tenant, &colleague)
	store := &queryStore{calls: map[shareddomain.CallID]*domain.Call{theirs.ID: theirs}}
	q := application.NewCallQueries(store, store)
	for _, role := range []string{"TENANT_ADMIN", "PLATFORM_ADMIN", "SUPERVISOR"} {
		got, err := q.GetCall(as(tenant, shareddomain.NewPrincipalID(), role), tenant, theirs.ID)
		require.NoError(t, err, role)
		assert.Equal(t, theirs.ID, got.ID, role)
	}
}

func TestCallQueries_GetStoreErrorPropagates(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	boom := errors.New("connection reset")
	store := &queryStore{getErr: boom}
	_, err := application.NewCallQueries(store, store).GetCall(as(tenant, shareddomain.NewPrincipalID(), "AGENT"), tenant, shareddomain.NewCallID())
	require.ErrorIs(t, err, boom)
	assert.NotErrorIs(t, err, ports.ErrCallNotFound)
}

func TestCallQueries_NoPrincipalIsAnError(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	c := callWith(tenant)
	store := &queryStore{calls: map[shareddomain.CallID]*domain.Call{c.ID: c}}
	q := application.NewCallQueries(store, store)
	for name, ctx := range map[string]context.Context{
		"no identity":    context.Background(),
		"zero principal": as(tenant, shareddomain.PrincipalID{}, "TENANT_ADMIN"),
	} {
		_, err := q.ListCalls(ctx, tenant, ports.CallFilter{}, 50, 0)
		require.ErrorIs(t, err, application.ErrNoPrincipal, name)
		_, err = q.GetCall(ctx, tenant, c.ID)
		require.ErrorIs(t, err, application.ErrNoPrincipal, name)
	}
	assert.Empty(t, store.listed, "the store is never asked without a principal")
}
