//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/identity/ports"
	identitypostgres "atsap-api/internal/identity/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// tenantTx opens a transaction scoped to tenant, as pbx's WithTenant does.
func tenantTx(t *testing.T, conn *pgx.Conn, tenant shareddomain.TenantID) pgx.Tx {
	t.Helper()
	ctx := context.Background()
	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	_, err = tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenant.String())
	require.NoError(t, err)
	return tx
}

// setTrial changes a trial row under its own tenant, for the states the
// lifecycle (slice 3) will write.
func setTrial(t *testing.T, conn *pgx.Conn, tenant shareddomain.TenantID, set string) {
	t.Helper()
	tx := tenantTx(t, conn, tenant)
	tag, err := tx.Exec(context.Background(), `UPDATE tenant_trials SET `+set+` WHERE tenant_id = $1`, tenant.String())
	require.NoError(t, err)
	require.Equal(t, int64(1), tag.RowsAffected())
	require.NoError(t, tx.Commit(context.Background()))
}

func readLimits(t *testing.T, store *identitypostgres.Store, conn *pgx.Conn, tenant shareddomain.TenantID) ports.TenantLimits {
	t.Helper()
	l, err := store.TenantLimits(context.Background(), tenantTx(t, conn, tenant), tenant)
	require.NoError(t, err)
	return l
}

func TestTenantLimits_TenantWithoutTrialHasNone(t *testing.T) {
	store, tenantA, _ := newStore(t)
	require.Equal(t, ports.TenantLimits{OutboundApproved: true}, readLimits(t, store, adminConn(t), tenantA))
}

func TestTenantLimits_TrialHasItsLimits(t *testing.T) {
	store, _, _ := newStore(t)
	p := trialParams(t, "sub-l1", "lim1@example.cm")
	require.NoError(t, store.CreateTrialTenant(context.Background(), p))
	require.Equal(t, ports.TenantLimits{Trial: true, MaxExtensions: 5, MaxConcurrentCalls: 2, OutboundApproved: false},
		readLimits(t, store, adminConn(t), p.Tenant.ID))
}

func TestTenantLimits_ApprovedTrialMayCallOut(t *testing.T) {
	store, _, _ := newStore(t)
	p := trialParams(t, "sub-l2", "lim2@example.cm")
	require.NoError(t, store.CreateTrialTenant(context.Background(), p))
	conn := adminConn(t)
	setTrial(t, conn, p.Tenant.ID, `outbound_approved_at = NOW(), outbound_approved_by = gen_random_uuid()`)
	l := readLimits(t, store, conn, p.Tenant.ID)
	require.True(t, l.Trial)
	require.True(t, l.OutboundApproved)
	require.Equal(t, 5, l.MaxExtensions, "approval does not lift the other limits")
}

func TestTenantLimits_ExpiredTrialKeepsItsLimits(t *testing.T) {
	store, _, _ := newStore(t)
	p := trialParams(t, "sub-l3", "lim3@example.cm")
	require.NoError(t, store.CreateTrialTenant(context.Background(), p))
	conn := adminConn(t)
	setTrial(t, conn, p.Tenant.ID, `state = 'EXPIRED', expired_at = NOW()`)
	require.Equal(t, ports.TenantLimits{Trial: true, MaxExtensions: 5, MaxConcurrentCalls: 2},
		readLimits(t, store, conn, p.Tenant.ID))
}

// A trial marked for purge has ended but is not converted: it keeps its
// limits until it is purged.
func TestTenantLimits_PurgeDueTrialKeepsItsLimits(t *testing.T) {
	store, _, _ := newStore(t)
	p := trialParams(t, "sub-l7", "lim7@example.cm")
	require.NoError(t, store.CreateTrialTenant(context.Background(), p))
	conn := adminConn(t)
	setTrial(t, conn, p.Tenant.ID, `state = 'PURGE_DUE', expired_at = NOW(), purge_due_at = NOW()`)
	require.Equal(t, ports.TenantLimits{Trial: true, MaxExtensions: 5, MaxConcurrentCalls: 2},
		readLimits(t, store, conn, p.Tenant.ID))
}

func TestTenantLimits_ConvertedTrialHasNone(t *testing.T) {
	store, _, _ := newStore(t)
	p := trialParams(t, "sub-l4", "lim4@example.cm")
	require.NoError(t, store.CreateTrialTenant(context.Background(), p))
	conn := adminConn(t)
	setTrial(t, conn, p.Tenant.ID, `state = 'CONVERTED', converted_at = NOW(), max_extensions = NULL, max_concurrent_calls = NULL`)
	require.Equal(t, ports.TenantLimits{OutboundApproved: true}, readLimits(t, store, conn, p.Tenant.ID))
}

// Under RLS a transaction scoped to another tenant sees no trial row,
// which would read as "no limits". The read refuses instead of failing
// open.
func TestTenantLimits_RefusesTransactionScopedElsewhere(t *testing.T) {
	store, tenantA, _ := newStore(t)
	p := trialParams(t, "sub-l5", "lim5@example.cm")
	require.NoError(t, store.CreateTrialTenant(context.Background(), p))
	conn := adminConn(t)
	_, err := store.TenantLimits(context.Background(), tenantTx(t, conn, tenantA), p.Tenant.ID)
	require.Error(t, err, "scoped to another tenant")

	ctx := context.Background()
	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = store.TenantLimits(ctx, tx, p.Tenant.ID)
	require.Error(t, err, "scoped to no tenant")
}

// The read's lock orders a lifecycle writer (which takes FOR UPDATE on
// the trial row, design D7) after the reading transaction: a creation
// that counted against the old limits commits before they change.
func TestTenantLimits_LifecycleWriterWaitsForReader(t *testing.T) {
	store, _, _ := newStore(t)
	p := trialParams(t, "sub-l6", "lim6@example.cm")
	require.NoError(t, store.CreateTrialTenant(context.Background(), p))
	ctx := context.Background()

	reader := tenantTx(t, adminConn(t), p.Tenant.ID)
	_, err := store.TenantLimits(ctx, reader, p.Tenant.ID)
	require.NoError(t, err)

	writerConn := adminConn(t)
	locked := make(chan error, 1)
	// The goroutine is done with writerConn before it reports, so the
	// test's cleanup never closes the connection under it.
	go func() {
		tx, err := writerConn.Begin(ctx)
		if err != nil {
			locked <- err
			return
		}
		if _, err = tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", p.Tenant.ID.String()); err == nil {
			_, err = tx.Exec(ctx, `SELECT 1 FROM tenant_trials WHERE tenant_id = $1 FOR UPDATE`, p.Tenant.ID.String())
		}
		_ = tx.Rollback(ctx)
		locked <- err
	}()

	select {
	case err := <-locked:
		t.Fatalf("the writer's FOR UPDATE did not wait for the reader (err=%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, reader.Commit(ctx))
	select {
	case err := <-locked:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the writer stayed blocked after the reader committed")
	}
}
