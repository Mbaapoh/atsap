//go:build integration

package asterisk_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

// A suspended tenant's endpoints are projected as absent, so its devices
// can neither register nor call; reactivation projects them again, and
// reconciliation expects exactly that (self-signup-google design D7).
func TestProjectExtension_SuspendedTenantProjectsNothing(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	ext := newExtension("1000", domain.DeviceSIP)
	other := newExtension("1001", domain.DeviceSIP)
	setStatus := func(status string) {
		_, err := h.pool.Unwrap().Exec(ctx, `
			INSERT INTO tenants (id, name, status, residency_zone) VALUES ($1, 'Trial Co', $2, 'EU')
			ON CONFLICT (id) DO UPDATE SET status = EXCLUDED.status`, ext.TenantID.String(), status)
		require.NoError(t, err)
	}
	project := func() {
		require.NoError(t, h.inTx(t, func(ctx context.Context, tx pgx.Tx) error {
			if err := h.projector.ProjectExtension(ctx, tx, ext); err != nil {
				return err
			}
			return h.projector.ProjectExtension(ctx, tx, other)
		}))
	}
	rows := func(e domain.Extension) int {
		var n int
		require.NoError(t, h.pool.Unwrap().QueryRow(ctx, `
			SELECT (SELECT count(*) FROM ps_endpoints WHERE id = $1) + (SELECT count(*) FROM ps_auths WHERE id = $1)
			     + (SELECT count(*) FROM ps_aors WHERE id = $1)`, domain.EndpointIdentifier(e.ID)).Scan(&n))
		return n
	}

	setStatus("ACTIVE")
	project()
	require.Equal(t, 3, rows(ext))

	setStatus("SUSPENDED")
	project() // what pbx's ReprojectTenant does when told of the change
	assert.Zero(t, rows(ext), "a suspended tenant's endpoint, auth and aor are gone")
	assert.Equal(t, 3, rows(other), "another tenant is untouched")
	diff, err := h.projector.DiffExtension(ctx, ext)
	require.NoError(t, err)
	assert.Empty(t, diff, "absence is what reconciliation expects while suspended")

	// A projection written by hand while suspended is drift.
	setStatus("ACTIVE")
	project()
	setStatus("SUSPENDED")
	diff, err = h.projector.DiffExtension(ctx, ext)
	require.NoError(t, err)
	assert.Equal(t, []string{"projected while the tenant is suspended"}, diff)

	setStatus("ACTIVE")
	project()
	assert.Equal(t, 3, rows(ext), "reactivation projects the endpoint again")
	diff, err = h.projector.DiffExtension(ctx, ext)
	require.NoError(t, err)
	assert.Empty(t, diff)
}
