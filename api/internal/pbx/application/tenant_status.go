package application

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// ReprojectTenant re-projects every extension of tenant after its status
// changed (self-signup-google design D7). The projector writes a
// suspended tenant's endpoints as absent and an active tenant's in full,
// so one call serves both directions. It is idempotent.
func (s *Service) ReprojectTenant(ctx context.Context, tenant shareddomain.TenantID) error {
	return s.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		exts, err := s.store.List(ctx, tx, tenant, ports.Page{Limit: allExtensions})
		if err != nil {
			return fmt.Errorf("list extensions: %w", err)
		}
		for _, ext := range exts {
			if err := s.projector.ProjectExtension(ctx, tx, ext); err != nil {
				return fmt.Errorf("re-project extension %s: %w", ext.ID, err)
			}
		}
		return nil
	})
}

// CountExtensions counts tenant's extensions, for identity's Trials view
// (self-signup-google task 3.4), wired at the composition root as
// identity's ExtensionCounter. It authorizes nothing: identity has already
// required a platform administrator, and no RPC reaches it.
func (s *Service) CountExtensions(ctx context.Context, tenant shareddomain.TenantID) (int, error) {
	var n int
	err := s.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		n, err = s.store.Count(ctx, tx, tenant)
		return err
	})
	return n, err
}
