//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/postgres"
	"atsap-api/internal/shared/domain"
)

// agentsFixture is one tenant with a principal and an extension, created
// at migration 31 so 0032 is applied over existing rows.
type agentsFixture struct {
	pool      *postgres.Pool
	tenant    domain.TenantID
	principal string
	extension string
}

func newAgentsFixture(t *testing.T, databaseURL string) agentsFixture {
	t.Helper()
	ctx := context.Background()
	pool, err := postgres.Open(ctx, databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	f := agentsFixture{pool: pool, tenant: domain.NewTenantID(), principal: uuid.NewString(), extension: uuid.NewString()}
	_, err = pool.Unwrap().Exec(ctx, `INSERT INTO tenants (id, name) VALUES ($1, 'agents')`, f.tenant.String())
	require.NoError(t, err)
	var user string
	require.NoError(t, pool.Unwrap().QueryRow(ctx,
		`INSERT INTO users (email) VALUES ($1) RETURNING id`, uuid.NewString()+"@example.test").Scan(&user))
	require.NoError(t, pool.WithTenant(ctx, f.tenant, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO principals (id, tenant_id, user_id) VALUES ($1, $2, $3)`,
			f.principal, f.tenant.String(), user); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO extensions (id, tenant_id, extension_number, display_name, auth_username, secret_digest)
			VALUES ($1, $2, '1001', 'Ana', $3, 'd')`, f.extension, f.tenant.String(), "u"+uuid.NewString())
		return err
	}))
	return f
}

func (f agentsFixture) exec(t *testing.T, sql string, args ...any) error {
	t.Helper()
	return f.pool.WithTenant(context.Background(), f.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
}

func principalsTenantKeyExists(t *testing.T, pool *postgres.Pool) bool {
	t.Helper()
	var exists bool
	require.NoError(t, pool.Unwrap().QueryRow(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'principals'::regclass AND conname = 'principals_tenant_id_key')`).Scan(&exists))
	return exists
}

// Migration 0032 (pbx-queues task 1.2, design D1/D2, D-104 OQ-3): agents,
// agent_reason_codes and tenant_agent_settings are FORCE RLS with the LLD-03
// §3.1.1 checks; agents reference principals and extensions by composite
// keys; down drops them and the principals key it added; up again restores.
func TestAgentsMigration_UpDownUpAndConstraints(t *testing.T) {
	databaseURL := flowGraphDatabaseURL(t)
	_ = postgres.MigrateDownAll(databaseURL, migrationsDir(t))
	t.Cleanup(func() { _ = postgres.MigrateDownAll(databaseURL, migrationsDir(t)) })
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 31))
	f := newAgentsFixture(t, databaseURL)
	ctx := context.Background()
	require.False(t, principalsTenantKeyExists(t, f.pool), "no key before 0032")

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 32))
	assert.True(t, principalsTenantKeyExists(t, f.pool), "0032 adds UNIQUE (tenant_id, id) on principals")

	for _, table := range []string{"agents", "agent_reason_codes", "tenant_agent_settings"} {
		var forced bool
		require.NoError(t, f.pool.Unwrap().QueryRow(ctx,
			`SELECT relrowsecurity AND relforcerowsecurity FROM pg_class WHERE relname = $1`, table).Scan(&forced))
		assert.True(t, forced, "%s is FORCE RLS", table)
	}

	// agents: the LLD-03 §3.1.1 checks.
	const agentInsert = `INSERT INTO agents (tenant_id, principal_id, state, reason_code, extension_id, reservation_id, reserved_kind, reserved_ref, reserved_until)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`
	agent := func(state string, reason, ext, res, kind, ref, until any) error {
		return f.exec(t, agentInsert, f.tenant.String(), f.principal, state, reason, ext, res, kind, ref, until)
	}
	res, ref := uuid.NewString(), uuid.NewString()
	const until = "2026-12-26T12:00:00Z"
	assert.Error(t, agent("Away", nil, nil, nil, nil, nil, nil), "state is one of six")
	assert.Error(t, agent("NotReady", nil, f.extension, nil, nil, nil, nil), "NotReady needs a reason")
	assert.Error(t, agent("Ready", "BREAK", f.extension, nil, nil, nil, nil), "only NotReady has a reason")
	assert.Error(t, agent("Reserved", nil, f.extension, nil, "queue", ref, until), "Reserved needs a reservation id")
	assert.Error(t, agent("Reserved", nil, f.extension, res, "queue", ref, nil), "Reserved needs its deadline")
	assert.Error(t, agent("Busy", nil, f.extension, res, "queue", ref, until), "only Reserved has a deadline")
	assert.Error(t, agent("Ready", nil, f.extension, res, "queue", ref, nil), "Ready holds no reservation")
	assert.Error(t, agent("Reserved", nil, f.extension, res, "phone", ref, until), "kind is queue or campaign")
	assert.Error(t, agent("LoggedOut", nil, f.extension, nil, nil, nil, nil), "a logged-out agent has no extension")
	assert.Error(t, f.exec(t, `INSERT INTO agents (tenant_id, principal_id, pending_state) VALUES ($1, $2, 'Busy')`,
		f.tenant.String(), f.principal), "pending is LoggedOut or NotReady")
	assert.Error(t, f.exec(t, `INSERT INTO agents (tenant_id, principal_id) VALUES ($1, $2)`,
		f.tenant.String(), uuid.NewString()), "the principal must exist in the tenant")
	require.NoError(t, agent("Reserved", nil, f.extension, res, "queue", ref, until))

	var state string
	var version int64
	require.NoError(t, f.pool.WithTenant(ctx, f.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT state, version FROM agents WHERE principal_id = $1`, f.principal).Scan(&state, &version)
	}))
	assert.Equal(t, "Reserved", state)
	assert.Zero(t, version)

	// Deleting the extension clears only extension_id, never tenant_id.
	require.NoError(t, f.exec(t, `DELETE FROM extensions WHERE id = $1`, f.extension))
	var ext *string
	require.NoError(t, f.pool.WithTenant(ctx, f.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT extension_id::text FROM agents WHERE principal_id = $1`, f.principal).Scan(&ext)
	}))
	assert.Nil(t, ext, "extension delete sets extension_id null")

	// agent_reason_codes.
	code := func(code, digits string, alert any, isDefault bool) error {
		return f.exec(t, `INSERT INTO agent_reason_codes (tenant_id, code, label, phone_digits, alert_after_minutes, is_default)
			VALUES ($1, $2, 'L', NULLIF($3, ''), $4, $5)`, f.tenant.String(), code, digits, alert, isDefault)
	}
	require.NoError(t, code("BREAK", "1", nil, true))
	require.NoError(t, code("LUNCH", "2", 60, false))
	assert.Error(t, code("lunch2", "3", nil, false), "tenant codes are upper case")
	assert.Error(t, code("B", "3", nil, false), "a code has at least two characters")
	assert.Error(t, code("MEETING", "123", nil, false), "digits are one or two")
	assert.Error(t, code("MEETING", "2", nil, false), "digits are unique per tenant")
	assert.Error(t, code("MEETING", "3", 0, false), "alert is 1-480 minutes")
	assert.Error(t, code("MEETING", "3", nil, true), "one default per tenant")
	assert.Error(t, code("BREAK", "4", nil, false), "code is unique per tenant")

	// tenant_agent_settings.
	settings := func(login string, grace int) error {
		return f.exec(t, `INSERT INTO tenant_agent_settings (tenant_id, login_state, offline_grace_seconds) VALUES ($1, $2, $3)`,
			f.tenant.String(), login, grace)
	}
	assert.Error(t, settings("away", 60), "login_state is ready or not_ready")
	assert.Error(t, settings("ready", 14), "grace is at least 15 s")
	assert.Error(t, settings("ready", 601), "grace is at most 600 s")
	require.NoError(t, settings("not_ready", 600))

	for _, table := range []string{"agents", "agent_reason_codes", "tenant_agent_settings"} {
		var unscoped int
		require.NoError(t, f.pool.Unwrap().QueryRow(ctx, `SELECT COUNT(*) FROM `+pgx.Identifier{table}.Sanitize()).Scan(&unscoped))
		assert.Zero(t, unscoped, "no tenant scope sees nothing in %s", table)
	}

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 31), "down to 31")
	for _, table := range []string{"agents", "agent_reason_codes", "tenant_agent_settings"} {
		var exists bool
		require.NoError(t, f.pool.Unwrap().QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists))
		assert.False(t, exists, "down drops %s", table)
	}
	assert.False(t, principalsTenantKeyExists(t, f.pool), "down drops the key 0032 added")

	require.NoError(t, postgres.MigrateUp(databaseURL, migrationsDir(t)), "up again")
	assert.True(t, principalsTenantKeyExists(t, f.pool))
}

// OQ-3 (D-104, LLD-03 A24): the principals key is added idempotently. A key
// that already existed before 0032 (added by an earlier change) is accepted
// by up and left in place by down.
func TestMigration0032_PrincipalsTenantIDUniqueIsIdempotent(t *testing.T) {
	databaseURL := flowGraphDatabaseURL(t)
	_ = postgres.MigrateDownAll(databaseURL, migrationsDir(t))
	t.Cleanup(func() { _ = postgres.MigrateDownAll(databaseURL, migrationsDir(t)) })
	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 31))
	f := newAgentsFixture(t, databaseURL)
	ctx := context.Background()

	_, err := f.pool.Unwrap().Exec(ctx, `ALTER TABLE principals ADD CONSTRAINT principals_tenant_id_key UNIQUE (tenant_id, id)`)
	require.NoError(t, err)

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 32), "up accepts the existing key")
	assert.True(t, principalsTenantKeyExists(t, f.pool))
	require.NoError(t, f.exec(t, `INSERT INTO agents (tenant_id, principal_id) VALUES ($1, $2)`, f.tenant.String(), f.principal),
		"the composite FK uses the existing key")

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 31), "down to 31")
	assert.True(t, principalsTenantKeyExists(t, f.pool), "down keeps a key 0032 did not add")

	require.NoError(t, postgres.MigrateTo(databaseURL, migrationsDir(t), 32), "up again over the kept key")
	assert.True(t, principalsTenantKeyExists(t, f.pool))
}
