package rpc_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/identity/domain"
)

// TestTenantTimeZone_Wire covers the tenant zone schedules inherit
// (pbx-ivr-flow-graph design D4): identity owns tenants (D-20), so the
// zone is read and set here, behind the tenant administrator's authority.
func TestTenantTimeZone_Wire(t *testing.T) {
	e := newEnv(t)
	tenant := e.seedTenant(t, "Acme")
	admin := e.seedUser(t, tenant, "admin", "correct-pw-admin-battery", "TENANT_ADMIN", domain.ScopeTenant)
	agent := e.seedUser(t, tenant, "agent", "correct-pw-agent-battery", "AGENT", domain.ScopeTenant)

	get := func(ctx context.Context, tenantID string) (string, error) {
		resp, err := e.h.GetTenantTimeZone(ctx, connect.NewRequest(&atsapbxv1.GetTenantTimeZoneRequest{TenantId: tenantID}))
		if err != nil {
			return "", err
		}
		return resp.Msg.GetTimeZone(), nil
	}
	set := func(ctx context.Context, tenantID, zone string) (string, error) {
		resp, err := e.h.SetTenantTimeZone(ctx, connect.NewRequest(&atsapbxv1.SetTenantTimeZoneRequest{TenantId: tenantID, TimeZone: zone}))
		if err != nil {
			return "", err
		}
		return resp.Msg.GetTimeZone(), nil
	}

	t.Run("a new tenant is UTC", func(t *testing.T) {
		zone, err := get(admin.ctx, tenant.ID.String())
		require.NoError(t, err)
		assert.Equal(t, "UTC", zone)
	})

	t.Run("the zone round-trips and is audited", func(t *testing.T) {
		zone, err := set(admin.ctx, tenant.ID.String(), "Africa/Douala")
		require.NoError(t, err)
		assert.Equal(t, "Africa/Douala", zone)
		zone, err = get(admin.ctx, tenant.ID.String())
		require.NoError(t, err)
		assert.Equal(t, "Africa/Douala", zone)

		entries, err := e.svc.ListAudit(context.Background(), tenant.ID, 10)
		require.NoError(t, err)
		var found bool
		for _, a := range entries {
			if a.Action == "tenant.timezone.set" {
				found = true
				assert.Equal(t, "UTC", a.BeforeState["time_zone"])
				assert.Equal(t, "Africa/Douala", a.AfterState["time_zone"])
			}
		}
		assert.True(t, found, "a zone change is audited")
	})

	t.Run("an invalid IANA name is InvalidArgument", func(t *testing.T) {
		for _, zone := range []string{"Mars/Olympus_Mons", "Local", "", "  "} {
			_, err := set(admin.ctx, tenant.ID.String(), zone)
			requireCode(t, err, connect.CodeInvalidArgument)
		}
		zone, err := get(admin.ctx, tenant.ID.String())
		require.NoError(t, err)
		assert.Equal(t, "Africa/Douala", zone, "a refused zone changes nothing")
	})

	t.Run("a non-admin is PermissionDenied", func(t *testing.T) {
		_, err := set(agent.ctx, tenant.ID.String(), "Europe/Paris")
		requireCode(t, err, connect.CodePermissionDenied)
		_, err = get(agent.ctx, tenant.ID.String())
		requireCode(t, err, connect.CodePermissionDenied)
	})

	t.Run("another tenant is refused", func(t *testing.T) {
		other := e.seedTenant(t, "Other")
		_, err := set(admin.ctx, other.ID.String(), "Europe/Paris")
		requireCode(t, err, connect.CodePermissionDenied)
		_, err = get(admin.ctx, other.ID.String())
		requireCode(t, err, connect.CodePermissionDenied)
	})

	t.Run("unauthenticated is refused", func(t *testing.T) {
		_, err := get(context.Background(), tenant.ID.String())
		requireCode(t, err, connect.CodeUnauthenticated)
	})
}
