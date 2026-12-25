//go:build integration

package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	licensingdomain "atsap-api/internal/licensing/domain"
	corepostgres "atsap-api/internal/postgres"
)

// TestLicensingWiring_BootConfirmationAdvancesLastConfirmed proves the
// app's licensing assembly (spec licensing/entitlement-grace, scenarios
// "Confirmation runs at start" and "Confirmation runs on its own
// schedule"; licensing-daily-confirmation D3, D4).
//
// It drives the same two calls run() makes, in run()'s order: licence
// intake through newLicenseManager (with the configured confirmer), then
// startLicenceConfirmation. A licence last confirmed two days ago is
// confirmed by the worker's start-up run, without waiting for a tick
// (the interval is main's hour), and the worker stops on cancel.
func TestLicensingWiring_BootConfirmationAdvancesLastConfirmed(t *testing.T) {
	databaseURL := freshLicensingDB(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pool, err := corepostgres.Open(ctx, databaseURL)
	require.NoError(t, err)
	defer pool.Close()

	// The default build trusts no key a test can sign with, so the keys
	// are injected; run() passes licensingdomain.TrustedKeys().
	keys, token := testLicence(t)

	// First boot: intake applies the configured licence.
	_, err = newLicenseManager(ctx, pool, keys, token, "local", quietLogger())
	require.NoError(t, err)

	// The installation was last confirmed two days ago (it was down, or
	// nothing confirmed it).
	twoDaysAgo := time.Now().UTC().Add(-48 * time.Hour)
	_, err = pool.Unwrap().Exec(ctx, `UPDATE licensing_state SET last_confirmed_at = $1`, twoDaysAgo)
	require.NoError(t, err)

	// Reboot: re-applying the same token never touches the clock (D-58),
	// so only the worker can advance it.
	lm, err := newLicenseManager(ctx, pool, keys, token, "local", quietLogger())
	require.NoError(t, err)
	assert.WithinDuration(t, twoDaysAgo, lastConfirmedAt(t, ctx, pool), time.Second,
		"intake alone must not confirm")

	bootedAt := time.Now().UTC()
	done := startLicenceConfirmation(ctx, lm, time.Hour, quietLogger())

	require.Eventually(t, func() bool {
		return !lastConfirmedAt(t, ctx, pool).Before(bootedAt.Add(-time.Second))
	}, 5*time.Second, 50*time.Millisecond,
		"the worker's start-up run confirms a licence older than 24 h")

	st, err := lm.inner.Status(ctx)
	require.NoError(t, err)
	assert.Equal(t, licensingdomain.StateValid, st.Entitlement.State)

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the confirmation worker did not stop when the app's context was cancelled")
	}
}

// TestLicensingWiring_UnknownConfirmerFailsStartup: an unknown
// LICENSING_CONFIRMER stops the licensing assembly, so run() exits
// rather than serving without confirmation (scenario "An unknown
// confirmer fails startup", D3).
func TestLicensingWiring_UnknownConfirmerFailsStartup(t *testing.T) {
	databaseURL := freshLicensingDB(t)

	ctx := context.Background()
	pool, err := corepostgres.Open(ctx, databaseURL)
	require.NoError(t, err)
	defer pool.Close()

	keys, token := testLicence(t)
	lm, err := newLicenseManager(ctx, pool, keys, token, "remote", quietLogger())
	require.Error(t, err)
	assert.Nil(t, lm)
	assert.Contains(t, err.Error(), "LICENSING_CONFIRMER")
}

// testLicence mints a licence with a per-test key: no private key
// material exists in the repository (D-39).
func testLicence(t *testing.T) (licensingdomain.KeySet, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	payload, err := json.Marshal(licensingdomain.LicenseToken{
		Edition: "core", Capacity: 8,
		MaxTenants: licensingdomain.Unlimited, MaxExtensions: licensingdomain.Unlimited,
		InstanceID: "22222222-2222-2222-2222-222222222222",
	})
	require.NoError(t, err)
	return licensingdomain.NewKeySet(pub), licensingdomain.EncodeToken(payload, ed25519.Sign(priv, payload))
}

func lastConfirmedAt(t *testing.T, ctx context.Context, pool *corepostgres.Pool) time.Time {
	t.Helper()
	var at time.Time
	require.NoError(t, pool.Unwrap().QueryRow(ctx, `SELECT last_confirmed_at FROM licensing_state`).Scan(&at))
	return at.UTC()
}

// freshLicensingDB migrates a clean schema and drops it after the test.
// It defaults to the scratch database atsapbx_test, never the rig's live
// atsapbx: MigrateDownAll wipes whatever it is pointed at.
func freshLicensingDB(t *testing.T) string {
	t.Helper()
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		databaseURL = "postgres://atsapbx_app:devpassword123@localhost:15432/atsapbx_test?sslmode=disable"
	}
	_, file, _, _ := runtime.Caller(0)
	migrations := filepath.Join(filepath.Dir(file), "..", "..", "migrations")
	_ = corepostgres.MigrateDownAll(databaseURL, migrations)
	require.NoError(t, corepostgres.MigrateUp(databaseURL, migrations))
	t.Cleanup(func() { _ = corepostgres.MigrateDownAll(databaseURL, migrations) })
	return databaseURL
}
