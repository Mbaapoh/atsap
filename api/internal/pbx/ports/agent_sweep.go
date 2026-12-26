package ports

import (
	"context"

	shareddomain "atsap-api/internal/shared/domain"
)

// AgentKey names one agent across tenants.
type AgentKey struct {
	TenantID    shareddomain.TenantID
	PrincipalID shareddomain.PrincipalID
}

// AgentSweepCandidates is the sweeper's flag-guarded cross-tenant read
// (design D1, D-101): the ids of every logged-in agent, nothing else.
type AgentSweepCandidates interface {
	SweepCandidates(ctx context.Context) ([]AgentKey, error)
}
