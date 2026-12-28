//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/postgres"
	"atsap-api/internal/shared/domain"
)

// Task 2.6, tier I: a role's password changes mid-run (ALTER ROLE, as
// OpenBao's static role does, then the file rewrite, as the Agent does a
// moment later). Open connections keep working, new ones use the new
// password, and nothing fails beyond the one connect the pool retries.

const probeRole = "atsap_rotation_probe"

// testAdminURL is a superuser on the scratch server (CI's service and the
// dev rig both run one), used only to create, alter and drop probeRole.
func testAdminURL(t *testing.T) string {
	t.Helper()
	if v := os.Getenv("ADMIN_DATABASE_URL"); v != "" {
		return v
	}
	return "postgres://asterisk:devpassword123@localhost:15432/postgres?sslmode=disable"
}

func rotationProbe(t *testing.T) (admin *pgx.Conn, probeURL string) {
	t.Helper()
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, testAdminURL(t))
	require.NoError(t, err)
	drop := func() {
		_, _ = admin.Exec(ctx, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = $1", probeRole)
		_, _ = admin.Exec(ctx, "DROP ROLE IF EXISTS "+probeRole)
	}
	drop()
	_, err = admin.Exec(ctx, "CREATE ROLE "+probeRole+" LOGIN PASSWORD 'probe-old-0123456789'")
	require.NoError(t, err)
	t.Cleanup(func() { drop(); _ = admin.Close(ctx) })

	u, err := url.Parse(testDatabaseURL(t))
	require.NoError(t, err)
	u.User = url.User(probeRole) // no password: the file has it
	return admin, u.String()
}

func writePasswordFile(t *testing.T, path, pw string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path+".tmp", []byte(pw+"\n"), 0o600))
	require.NoError(t, os.Rename(path+".tmp", path))
}

func alterPassword(t *testing.T, admin *pgx.Conn, pw string) {
	t.Helper()
	// A literal, not a bind parameter: ALTER ROLE takes none. Test values only.
	_, err := admin.Exec(context.Background(), "ALTER ROLE "+probeRole+" PASSWORD '"+pw+"'")
	require.NoError(t, err)
}

func is28P01(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "28P01"
}

func TestPasswordFile_RotationMidRun(t *testing.T) {
	ctx := context.Background()
	admin, probeURL := rotationProbe(t)
	file := filepath.Join(t.TempDir(), "database_password")
	writePasswordFile(t, file, "probe-old-0123456789")

	pool, err := postgres.NewPool(ctx, probeURL, postgres.WithPasswordFile(file))
	require.NoError(t, err)
	defer pool.Close()

	held, err := pool.Acquire(ctx)
	require.NoError(t, err)
	defer held.Release()
	var one int
	require.NoError(t, held.QueryRow(ctx, "SELECT 1").Scan(&one))

	// OpenBao rotates; the Agent renders the new value 300 ms later.
	alterPassword(t, admin, "probe-new-9876543210")
	go func() {
		time.Sleep(300 * time.Millisecond)
		writePasswordFile(t, file, "probe-new-9876543210")
	}()

	// The open connection is untouched.
	require.NoError(t, held.QueryRow(ctx, "SELECT 1").Scan(&one), "an open connection survives the rotation")

	// A new connection: the first connect is refused with the old file...
	second, err := pool.Acquire(ctx)
	if err == nil {
		// The file was already rewritten (slow runner): fine, it used the new one.
		second.Release()
	} else {
		require.True(t, is28P01(err), "the one failed connect is a 28P01: %v", err)
		// ...and the next waits for the file and uses the new password.
		start := time.Now()
		second, err = pool.Acquire(ctx)
		require.NoError(t, err, "the retried connect uses the rotated password")
		second.Release()
		assert.Less(t, time.Since(start), 10*time.Second)
	}

	// The old password is refused; the new one is accepted.
	old, _ := url.Parse(probeURL)
	old.User = url.UserPassword(probeRole, "probe-old-0123456789")
	_, err = pgx.Connect(ctx, old.String())
	require.True(t, is28P01(err), "old password refused: %v", err)
	require.NoError(t, held.QueryRow(ctx, "SELECT 1").Scan(&one))
}

func TestPasswordFile_OpenRetriesOnceAfterARotation(t *testing.T) {
	ctx := context.Background()
	admin, probeURL := rotationProbe(t)
	file := filepath.Join(t.TempDir(), "database_password")
	writePasswordFile(t, file, "probe-old-0123456789")

	// The password changed before the Agent re-rendered: Open's first
	// ping is refused and its retry waits for the file.
	alterPassword(t, admin, "probe-new-9876543210")
	go func() {
		time.Sleep(300 * time.Millisecond)
		writePasswordFile(t, file, "probe-new-9876543210")
	}()
	pool, err := postgres.Open(ctx, probeURL, postgres.WithPasswordFile(file))
	require.NoError(t, err, "Open retries once with the rotated password")
	defer pool.Close()

	// WithTenant opens a fresh connection after another rotation: its
	// Begin is retried once the same way, so the caller sees no error.
	pool.Unwrap().Reset() // drop idle connections so the next Begin connects
	alterPassword(t, admin, "probe-third-1357924680")
	go func() {
		time.Sleep(300 * time.Millisecond)
		writePasswordFile(t, file, "probe-third-1357924680")
	}()
	tenant := domain.NewTenantID()
	err = pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		var got string
		return tx.QueryRow(ctx, "SELECT current_setting('app.tenant_id')").Scan(&got)
	})
	require.NoError(t, err, "WithTenant's Begin retried once")
}
