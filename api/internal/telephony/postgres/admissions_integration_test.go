//go:build integration

package postgres_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/domain"
	telephonypostgres "atsap-api/internal/telephony/postgres"
)

// Admission under a tenant's live-call cap (self-signup-google design D6).

func admissionsStore(t *testing.T) (*telephonypostgres.CallStore, *corepostgres.Pool) {
	t.Helper()
	databaseURL := testDatabaseURL(t)
	resetSchema(t, databaseURL)
	pool, err := corepostgres.Open(context.Background(), databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return telephonypostgres.NewCallStore(pool), pool
}

// screeningCall saves a call in Screening, as InitiateCall and CallArrived
// do before they screen it.
func screeningCall(t *testing.T, store *telephonypostgres.CallStore, tenant shareddomain.TenantID) *domain.Call {
	t.Helper()
	call, _, _ := newTestCall(t, tenant)
	require.NoError(t, call.TransitionToScreening())
	require.NoError(t, store.SaveCall(context.Background(), call, nil))
	return call
}

func TestScreen_TenantLimitConcurrentSetups(t *testing.T) {
	store, pool := admissionsStore(t)
	// A deadline turns any pool exhaustion into a quick failure, not a
	// hang until the suite's timeout.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	tenant := shareddomain.NewTenantID()
	seedTenant(t, pool, tenant)

	inProgress := screeningCall(t, store, tenant)
	ok, err := store.AdmitUnderLimit(ctx, tenant, inProgress.ID, 2)
	require.NoError(t, err)
	require.True(t, ok, "one call in progress, of 2")

	// Eight setups race for the one slot left, so their transactions
	// overlap; TestAdmitUnderLimit_WaitsForTheTenantLock pins the lock
	// itself deterministically.
	racers := make([]*domain.Call, 8)
	for i := range racers {
		racers[i] = screeningCall(t, store, tenant)
	}
	// Open a connection per racer first (up to the pool's size, which
	// follows the CPU count): otherwise each racer pays a fresh connection
	// setup, which staggers them past the short transaction. Holding more
	// than the pool's size would wait forever.
	conns := make([]*pgxpool.Conn, min(len(racers), int(pool.Unwrap().Config().MaxConns)))
	for i := range conns {
		conns[i], err = pool.Unwrap().Acquire(ctx)
		require.NoError(t, err)
	}
	for _, c := range conns {
		c.Release()
	}
	admitted := make([]bool, len(racers))
	errs := make([]error, len(racers))
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, c := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			admitted[i], errs[i] = store.AdmitUnderLimit(ctx, tenant, c.ID, 2)
		}()
	}
	close(start)
	wg.Wait()
	n := 0
	for i := range racers {
		require.NoError(t, errs[i])
		if admitted[i] {
			n++
		}
	}
	assert.Equal(t, 1, n, "exactly one setup proceeds at 1 of 2")
}

// The count and the stamp run under the tenant's advisory lock: while
// another transaction holds it, an admission waits.
func TestAdmitUnderLimit_WaitsForTheTenantLock(t *testing.T) {
	store, pool := admissionsStore(t)
	ctx := context.Background()
	tenant := shareddomain.NewTenantID()
	seedTenant(t, pool, tenant)
	call := screeningCall(t, store, tenant)

	holder, err := pgx.Connect(ctx, testDatabaseURL(t))
	require.NoError(t, err)
	defer func() { _ = holder.Close(ctx) }()
	tx, err := holder.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('telephony.tenant_calls:' || $1, 0))`, tenant.String())
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() {
		_, err := store.AdmitUnderLimit(ctx, tenant, call.ID, 2)
		done <- err
	}()
	select {
	case err := <-done:
		_ = tx.Rollback(ctx)
		t.Fatalf("the admission did not wait for the tenant lock (err=%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, tx.Rollback(ctx))
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the admission stayed blocked after the lock was released")
	}
}

// A terminated call frees its slot; a refused call never held one.
func TestAdmitUnderLimit_TerminatedCallFreesItsSlot(t *testing.T) {
	store, pool := admissionsStore(t)
	ctx := context.Background()
	tenant := shareddomain.NewTenantID()
	seedTenant(t, pool, tenant)

	first := screeningCall(t, store, tenant)
	ok, err := store.AdmitUnderLimit(ctx, tenant, first.ID, 1)
	require.NoError(t, err)
	require.True(t, ok)

	refused := screeningCall(t, store, tenant)
	ok, err = store.AdmitUnderLimit(ctx, tenant, refused.ID, 1)
	require.NoError(t, err)
	require.False(t, ok, "at the limit")

	_, err = first.Terminate("caller hung up", time.Now().UTC())
	require.NoError(t, err)
	require.NoError(t, store.SaveCall(ctx, first, nil))

	next := screeningCall(t, store, tenant)
	ok, err = store.AdmitUnderLimit(ctx, tenant, next.ID, 1)
	require.NoError(t, err)
	assert.True(t, ok, "the ended call no longer counts, and the refused one never did")
}

// The limit is per tenant: another tenant's calls never count.
func TestAdmitUnderLimit_CountsOnlyItsTenant(t *testing.T) {
	store, pool := admissionsStore(t)
	ctx := context.Background()
	a, b := shareddomain.NewTenantID(), shareddomain.NewTenantID()
	seedTenant(t, pool, a)
	seedTenant(t, pool, b)

	ok, err := store.AdmitUnderLimit(ctx, a, screeningCall(t, store, a).ID, 1)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = store.AdmitUnderLimit(ctx, b, screeningCall(t, store, b).ID, 1)
	require.NoError(t, err)
	assert.True(t, ok, "tenant b's first call is admitted while a is at its limit")
}

// Saving the call again (every later transition does) keeps its admission.
func TestAdmitUnderLimit_SaveCallKeepsTheAdmission(t *testing.T) {
	store, pool := admissionsStore(t)
	ctx := context.Background()
	tenant := shareddomain.NewTenantID()
	seedTenant(t, pool, tenant)

	call := screeningCall(t, store, tenant)
	ok, err := store.AdmitUnderLimit(ctx, tenant, call.ID, 1)
	require.NoError(t, err)
	require.True(t, ok)
	_, err = call.ApplyScreeningVerdict(true, true, time.Now().UTC())
	require.NoError(t, err)
	require.NoError(t, call.TransitionToPresenting())
	require.NoError(t, store.SaveCall(ctx, call, nil))

	ok, err = store.AdmitUnderLimit(ctx, tenant, screeningCall(t, store, tenant).ID, 1)
	require.NoError(t, err)
	assert.False(t, ok, "the presenting call still holds its slot")
}

// A call that is not stored for the tenant is an error, never an admission.
func TestAdmitUnderLimit_UnknownCallIsAnError(t *testing.T) {
	store, pool := admissionsStore(t)
	tenant := shareddomain.NewTenantID()
	seedTenant(t, pool, tenant)
	ok, err := store.AdmitUnderLimit(context.Background(), tenant, shareddomain.NewCallID(), 2)
	require.Error(t, err)
	assert.False(t, ok)
}

// A restart (a new store: a new process run) frees the slots of calls the
// previous run admitted but never closed, so a deploy with a trial's calls
// up cannot lock that trial out for good.
func TestAdmitUnderLimit_RestartFreesUnclosedSlots(t *testing.T) {
	store, pool := admissionsStore(t)
	ctx := context.Background()
	tenant := shareddomain.NewTenantID()
	seedTenant(t, pool, tenant)

	unclosed := screeningCall(t, store, tenant)
	ok, err := store.AdmitUnderLimit(ctx, tenant, unclosed.ID, 1)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = store.AdmitUnderLimit(ctx, tenant, screeningCall(t, store, tenant).ID, 1)
	require.NoError(t, err)
	require.False(t, ok, "at the limit in the same run")

	restarted := telephonypostgres.NewCallStore(pool)
	ok, err = restarted.AdmitUnderLimit(ctx, tenant, screeningCall(t, restarted, tenant).ID, 1)
	require.NoError(t, err)
	assert.True(t, ok, "the previous run's unclosed call no longer holds the slot")
}

// ReleaseAdmission gives the slot back; releasing an unadmitted call is a
// no-op.
func TestAdmitUnderLimit_ReleaseGivesTheSlotBack(t *testing.T) {
	store, pool := admissionsStore(t)
	ctx := context.Background()
	tenant := shareddomain.NewTenantID()
	seedTenant(t, pool, tenant)

	failed := screeningCall(t, store, tenant)
	ok, err := store.AdmitUnderLimit(ctx, tenant, failed.ID, 1)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, store.ReleaseAdmission(ctx, tenant, failed.ID))
	require.NoError(t, store.ReleaseAdmission(ctx, tenant, screeningCall(t, store, tenant).ID))

	ok, err = store.AdmitUnderLimit(ctx, tenant, screeningCall(t, store, tenant).ID, 1)
	require.NoError(t, err)
	assert.True(t, ok)
}
