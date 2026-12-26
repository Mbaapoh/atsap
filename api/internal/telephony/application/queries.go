package application

import (
	"context"
	"errors"

	identityapp "atsap-api/internal/identity/application"
	identityports "atsap-api/internal/identity/ports"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

// ErrNoPrincipal is returned when a call query arrives without an
// authenticated principal in its context. The handler answers it as
// Unauthenticated.
var ErrNoPrincipal = errors.New("telephony: no authenticated principal")

// CallQueries is telephony-core's read side for the public call API. It
// applies the D-88 role rule (identityapp.SeesTenantCalls) from the
// caller's identity: administrators and supervisors read the tenant's
// calls, anyone else only the calls they took part in, and nothing a
// caller sends can widen that (calls-role-scoping design D2).
type CallQueries struct {
	store  ports.CallStore
	lister ports.CallLister
}

// NewCallQueries returns the query service over store (one call) and
// lister (the listing).
func NewCallQueries(store ports.CallStore, lister ports.CallLister) *CallQueries {
	return &CallQueries{store: store, lister: lister}
}

// ListCalls lists tenantID's calls, newest first. A narrowed caller's
// filter.Participant is set to their own principal, overwriting anything
// requested.
func (q *CallQueries) ListCalls(ctx context.Context, tenantID shareddomain.TenantID, filter ports.CallFilter, limit, offset int) ([]ports.CallSummary, error) {
	tc, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	filter.Participant = nil
	if !identityapp.SeesTenantCalls(tc) {
		own := tc.PrincipalID
		filter.Participant = &own
	}
	return q.lister.ListCalls(ctx, tenantID, filter, limit, offset)
}

// GetCall reads one call. For a narrowed caller who was not a participant
// it returns ports.ErrCallNotFound, the same error as an unknown or
// foreign id (design D3). The check is in memory after the one read, so
// it adds no second query.
func (q *CallQueries) GetCall(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.CallID) (*domain.Call, error) {
	tc, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	call, err := q.store.GetCall(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	if identityapp.SeesTenantCalls(tc) || tookPart(call, tc.PrincipalID) {
		return call, nil
	}
	return nil, ports.ErrCallNotFound
}

func principal(ctx context.Context) (*identityports.TenantContext, error) {
	tc, ok := identityapp.TenantContextFrom(ctx)
	if !ok || tc == nil || tc.PrincipalID.IsZero() {
		return nil, ErrNoPrincipal
	}
	return tc, nil
}

func tookPart(call *domain.Call, p shareddomain.PrincipalID) bool {
	for _, part := range call.Participants {
		if part.PrincipalID != nil && *part.PrincipalID == p {
			return true
		}
	}
	return false
}
