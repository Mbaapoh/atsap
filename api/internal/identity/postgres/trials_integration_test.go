//go:build integration

package postgres_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/ports"
	identitypostgres "atsap-api/internal/identity/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// scanFixture creates five trials and returns their tenants:
// due (ends tomorrow), later (ends in 14 days), purge (expired 31 days
// ago), recent (expired yesterday) and purgeDue (already PURGE_DUE).
type scanFixture struct {
	due, later, purge, recent, purgeDue shareddomain.TenantID
}

func newScanFixture(t *testing.T) (*identitypostgres.Store, scanFixture) {
	t.Helper()
	store, _, _ := newStore(t)
	conn := adminConn(t)
	mk := func(name, set string) shareddomain.TenantID {
		p := trialParams(t, "sub-scan-"+name, "scan-"+name+"@example.cm")
		require.NoError(t, store.CreateTrialTenant(context.Background(), p))
		if set != "" {
			setTrial(t, conn, p.Tenant.ID, set)
		}
		return p.Tenant.ID
	}
	return store, scanFixture{
		due:      mk("due", `ends_at = started_at + INTERVAL '1 day'`),
		later:    mk("later", ""),
		purge:    mk("purge", `state = 'EXPIRED', expired_at = NOW() - INTERVAL '31 days'`),
		recent:   mk("recent", `state = 'EXPIRED', expired_at = NOW() - INTERVAL '1 day'`),
		purgeDue: mk("purgedue", `state = 'PURGE_DUE', expired_at = NOW() - INTERVAL '40 days', purge_due_at = NOW() - INTERVAL '10 days'`),
	}
}

func scanFlag(t *testing.T, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) string {
	t.Helper()
	var v string
	require.NoError(t, q.QueryRow(context.Background(), `SELECT COALESCE(current_setting('app.trial_scan', true), '')`).Scan(&v))
	return v
}

func visibleTrials(t *testing.T, tx pgx.Tx) int {
	t.Helper()
	var n int
	require.NoError(t, tx.QueryRow(context.Background(), `SELECT count(*) FROM tenant_trials`).Scan(&n))
	return n
}

func TestTrialScan_ReturnsCandidatesAcrossTenants(t *testing.T) {
	store, f := newScanFixture(t)
	got, err := store.TrialCandidates(context.Background(), time.Now().Add(domain.TrialReminderLead))
	require.NoError(t, err)
	require.ElementsMatch(t, []ports.TrialCandidate{
		{Tenant: f.due, State: domain.TrialActive},
		{Tenant: f.purge, State: domain.TrialExpired},
	}, got)
}

func TestTrialScan_IdsAndStatesOnly(t *testing.T) {
	newScanFixture(t)
	rows, err := adminConn(t).Query(context.Background(), `SELECT * FROM trial_tenants_scan(NOW() + INTERVAL '3 days')`)
	require.NoError(t, err)
	defer rows.Close()
	var cols []string
	for _, fd := range rows.FieldDescriptions() {
		cols = append(cols, fd.Name)
	}
	require.Equal(t, []string{"tenant_id", "state"}, cols)
}

func TestTrialScan_FlagClearedAfterTheCall(t *testing.T) {
	_, f := newScanFixture(t)
	ctx := context.Background()
	tx, err := adminConn(t).Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	var n int
	require.NoError(t, tx.QueryRow(ctx, `SELECT count(*) FROM trial_tenants_scan(NOW() + INTERVAL '3 days')`).Scan(&n))
	require.Equal(t, 2, n)
	require.Equal(t, "", scanFlag(t, tx))
	require.Zero(t, visibleTrials(t, tx), "no trial is visible after the call without a tenant")
	_, err = tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", f.later.String())
	require.NoError(t, err)
	require.Equal(t, 1, visibleTrials(t, tx), "only the scoped tenant's trial is visible")
}

// The flag is set before the function's query runs, so a lock timeout on
// tenant_trials fails the call with the flag on; rolling back to the
// savepoint (or the transaction) reverts it.
func TestTrialScan_FlagClearedOnError(t *testing.T) {
	newScanFixture(t)
	ctx := context.Background()
	locker, err := adminConn(t).Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = locker.Rollback(ctx) }()
	_, err = locker.Exec(ctx, `LOCK TABLE tenant_trials IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	conn := adminConn(t)
	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `SAVEPOINT scan`)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SET LOCAL lock_timeout = '200ms'`)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SELECT * FROM trial_tenants_scan(NOW())`)
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "lock timeout"), err.Error())
	_, err = tx.Exec(ctx, `ROLLBACK TO SAVEPOINT scan`)
	require.NoError(t, err)
	require.Equal(t, "", scanFlag(t, tx))
	require.NoError(t, locker.Rollback(ctx))
	require.Zero(t, visibleTrials(t, tx))
	require.NoError(t, tx.Rollback(ctx))
	require.Equal(t, "", scanFlag(t, conn))
}

func TestTrialScan_PolicyGrantsNothingWithoutTheFlag(t *testing.T) {
	_, f := newScanFixture(t)
	ctx := context.Background()
	conn := adminConn(t)
	for _, flag := range []string{"", "off", "true", "ON"} {
		tx, err := conn.Begin(ctx)
		require.NoError(t, err)
		_, err = tx.Exec(ctx, "SELECT set_config('app.trial_scan', $1, true)", flag)
		require.NoError(t, err)
		require.Zero(t, visibleTrials(t, tx), "flag %q", flag)
		require.NoError(t, tx.Rollback(ctx))
	}
	// Another tenant's trial stays invisible under a tenant's own scope.
	tx := tenantTx(t, conn, f.due)
	var n int
	require.NoError(t, tx.QueryRow(ctx, `SELECT count(*) FROM tenant_trials WHERE tenant_id <> $1`, f.due.String()).Scan(&n))
	require.Zero(t, n)
	require.Equal(t, 1, visibleTrials(t, tx))
	// SELECT only: the flag does not let a write reach another tenant.
	_, err := tx.Exec(ctx, "SELECT set_config('app.trial_scan', 'on', true)")
	require.NoError(t, err)
	tag, err := tx.Exec(ctx, `UPDATE tenant_trials SET reminded_at = NOW() WHERE tenant_id = $1`, f.later.String())
	require.NoError(t, err)
	require.Zero(t, tag.RowsAffected())
}

func TestTrialScan_NotExecutableByPublic(t *testing.T) {
	newScanFixture(t)
	var acl string
	require.NoError(t, adminConn(t).QueryRow(context.Background(),
		`SELECT array_to_string(proacl, ',') FROM pg_proc WHERE proname = 'trial_tenants_scan'`).Scan(&acl))
	for _, entry := range strings.Split(acl, ",") {
		require.False(t, strings.HasPrefix(entry, "="), "PUBLIC holds %q", entry)
	}
	require.Contains(t, acl, "atsapbx_app=X")
}

// TrialListings (task 3.4) reads every tenant's trial under that tenant's
// own RLS, with its name and administrator's email; tenants without a
// trial are left out, and the tenant filter narrows it.
func TestTrialListings_EveryTrialWithNameAndAdminEmail(t *testing.T) {
	store, fx := newScanFixture(t)
	ctx := context.Background()
	all, err := store.TrialListings(ctx)
	require.NoError(t, err)
	byTenant := map[shareddomain.TenantID]ports.TrialListing{}
	for _, l := range all {
		byTenant[l.Tenant] = l
	}
	require.Len(t, byTenant, 5, "the two plain tenants of newStore have no trial and are left out")
	require.Equal(t, domain.TrialPurgeDue, byTenant[fx.purgeDue].State)
	require.Equal(t, domain.TrialExpired, byTenant[fx.recent].State)
	later := byTenant[fx.later]
	require.Equal(t, domain.TrialActive, later.State)
	require.Equal(t, "Acme sub-scan-later", later.TenantName)
	require.Equal(t, "scan-later@example.cm", later.AdminEmail)
	require.Equal(t, int64(1), later.Version)

	one, err := store.TrialListings(ctx, fx.due)
	require.NoError(t, err)
	require.Len(t, one, 1)
	require.Equal(t, fx.due, one[0].Tenant)

	none, err := store.TrialListings(ctx, shareddomain.NewTenantID())
	require.NoError(t, err)
	require.Empty(t, none)
}
