//go:build integration

package postgres

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ResetTestDB brings an integration test database to a clean, migrated state
// without tearing down and re-running every migration between tests.
//
// It refuses any URL whose database name does not contain "test".
func ResetTestDB(databaseURL, migrationsDir string) error {
	if err := ensureTestDatabaseURL(databaseURL); err != nil {
		return err
	}
	if err := MigrateUp(databaseURL, migrationsDir); err != nil {
		// Recover if a prior migration test left a dirty or partial schema.
		_ = MigrateDownAll(databaseURL, migrationsDir)
		if err := MigrateUp(databaseURL, migrationsDir); err != nil {
			return fmt.Errorf("reset test db migrate up: %w", err)
		}
	}
	return truncateAllUserTables(context.Background(), databaseURL)
}

func ensureTestDatabaseURL(databaseURL string) error {
	u, err := url.Parse(databaseURL)
	if err != nil {
		return fmt.Errorf("reset test db: parse url: %w", err)
	}
	dbName := strings.TrimPrefix(u.Path, "/")
	if !strings.Contains(strings.ToLower(dbName), "test") {
		return fmt.Errorf("reset test db: refusing non-test database %q", dbName)
	}
	return nil
}

func truncateAllUserTables(ctx context.Context, databaseURL string) error {
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		return fmt.Errorf("reset test db connect: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()

	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("reset test db begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	userTables, err := queryTables(ctx, tx, `
		SELECT c.relname
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'
		  AND c.relkind IN ('r', 'p')
		  AND NOT c.relispartition
		  AND c.relname <> 'schema_migrations'
		ORDER BY c.relname`)
	if err != nil {
		return fmt.Errorf("reset test db list tables: %w", err)
	}

	queueTables, err := queryTables(ctx, tx, `
		SELECT c.relname
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'
		  AND c.relkind IN ('r', 'p')
		  AND (c.relname = 'queue_events' OR c.relname LIKE 'queue_events_%')
		ORDER BY c.relname`)
	if err != nil {
		return fmt.Errorf("reset test db list queue_events tables: %w", err)
	}

	if err := setTruncatePrivilege(ctx, tx, queueTables, true); err != nil {
		return fmt.Errorf("reset test db grant truncate: %w", err)
	}

	if len(userTables) > 0 {
		quoted := make([]string, len(userTables))
		for i, name := range userTables {
			quoted[i] = "public." + pgx.Identifier{name}.Sanitize()
		}
		stmt := "TRUNCATE TABLE " + strings.Join(quoted, ", ") + " RESTART IDENTITY CASCADE"
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("reset test db truncate: %w", err)
		}
	}

	if err := setTruncatePrivilege(ctx, tx, queueTables, false); err != nil {
		return fmt.Errorf("reset test db revoke truncate: %w", err)
	}

	// Re-seed the single static row created by migration 0048_self_signup.up.sql.
	if _, err := tx.Exec(ctx, `INSERT INTO installation_signup_settings (id) VALUES (TRUE) ON CONFLICT DO NOTHING`); err != nil {
		return fmt.Errorf("reset test db reseed signup settings: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("reset test db commit: %w", err)
	}
	return nil
}

func queryTables(ctx context.Context, tx pgx.Tx, query string) ([]string, error) {
	rows, err := tx.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

func setTruncatePrivilege(ctx context.Context, tx pgx.Tx, tables []string, grant bool) error {
	for _, name := range tables {
		ident := "public." + pgx.Identifier{name}.Sanitize()
		stmt := "REVOKE TRUNCATE ON " + ident + " FROM atsapbx_app"
		if grant {
			stmt = "GRANT TRUNCATE ON " + ident + " TO atsapbx_app"
		}
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
