//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"atsap-api/internal/postgres"
)

// Migration 0048 (self-signup-google task 1.2, D-100): it was first merged
// as 0041, which a database already at 0045 never applies. As 0048 it is
// applied by such a database, and applying it again, on a database that
// ran it as 0041, succeeds.

func signUpTablesExist(t *testing.T, databaseURL string) bool {
	t.Helper()
	pool, err := postgres.Open(context.Background(), databaseURL)
	require.NoError(t, err)
	defer pool.Close()
	var n int
	require.NoError(t, pool.Unwrap().QueryRow(context.Background(), `
		SELECT COUNT(*) FROM information_schema.tables
		 WHERE table_name IN ('installation_signup_settings', 'signup_throttle', 'tenant_trials')`).Scan(&n))
	return n == 3
}

func TestSignUpMigration_AppliedByADatabaseAtTheLatestVersion(t *testing.T) {
	databaseURL := testDatabaseURL(t)
	_ = postgres.MigrateDownAll(databaseURL, migrationsDir(t))
	t.Cleanup(func() { _ = postgres.MigrateDownAll(databaseURL, migrationsDir(t)) })

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 45))
	require.False(t, signUpTablesExist(t, databaseURL), "at 0045 the sign-up tables do not exist yet")
	require.NoError(t, postgres.MigrateUp(databaseURL, migrationsDir(t)))
	require.True(t, signUpTablesExist(t, databaseURL), "a database at 0045 applies 0048")
}

func TestSignUpMigration_ReappliesOverTheProvisional0041(t *testing.T) {
	databaseURL := testDatabaseURL(t)
	_ = postgres.MigrateDownAll(databaseURL, migrationsDir(t))
	t.Cleanup(func() { _ = postgres.MigrateDownAll(databaseURL, migrationsDir(t)) })

	// A database migrated fresh while the file was 0041 holds its schema
	// at version 45 or above: model it by applying everything, then
	// setting the version back to 45 without undoing anything.
	require.NoError(t, postgres.MigrateUp(databaseURL, migrationsDir(t)))
	pool, err := postgres.Open(context.Background(), databaseURL)
	require.NoError(t, err)
	_, err = pool.Unwrap().Exec(context.Background(), `UPDATE installation_signup_settings SET operator_contact = 'kept'`)
	require.NoError(t, err)
	pool.Close()
	require.NoError(t, postgres.ForceVersion(databaseURL, migrationsDir(t), 45))

	require.NoError(t, postgres.MigrateUp(databaseURL, migrationsDir(t)), "0048 re-applies cleanly")
	require.True(t, signUpTablesExist(t, databaseURL))
	pool, err = postgres.Open(context.Background(), databaseURL)
	require.NoError(t, err)
	defer pool.Close()
	var contact string
	require.NoError(t, pool.Unwrap().QueryRow(context.Background(), `SELECT operator_contact FROM installation_signup_settings`).Scan(&contact))
	require.Equal(t, "kept", contact, "re-applying keeps the settings row")
}
