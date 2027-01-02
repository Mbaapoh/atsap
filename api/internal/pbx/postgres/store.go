// Package postgres implements pbx-core's outbound storage port
// (ports.ExtensionStore) against the atsapbx database.
//
// Unlike identity's store, which opens its own tenant-scoped transaction
// via internal/postgres.Pool.WithTenant, every method here runs inside a
// transaction its CALLER supplies: the extension's domain row and its
// engine projection in ps_endpoints/ps_auths/ps_aors must commit or fail
// together, which is only expressible if both writes share one tx
// (ports.ExtensionStore's doc comment, design D1). The caller is
// therefore responsible for scoping that transaction to a tenant with
// WithTenant before calling in — the same app.tenant_id setting that
// makes PostgreSQL Row-Level Security enforce isolation on every read
// and write (docs/hld/01-architecture.md §4). This store never opens a
// transaction of its own and never holds a pool.
//
// Every statement here uses parameter placeholders. No SQL in this
// package is built by string concatenation with caller input
// (LLD-03 §10.4, OWASP A03).
package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// Store implements ports.ExtensionStore. It is stateless: it holds no
// pool and no connection, because every operation is executed against
// the transaction handed to it by the caller.
type Store struct{}

var _ ports.ExtensionStore = (*Store)(nil)

// NewStore returns a Store. No configuration is needed — the store has
// no connection state of its own.
func NewStore() *Store {
	return &Store{}
}

// --- extensions ----------------------------------------------------
//
// The schema's department_id column (Phase B) is deliberately absent
// from domain.Extension, so no statement here reads or writes it.
// Created_at and updated_at are persisted from the domain value rather
// than defaulted: the row must read back exactly as the aggregate that
// produced it says it is, the same way identity persists a tenant's or
// a principal's created_at.

// Insert persists a new extension inside tx.
//
// The (tenant_id, extension_number) uniqueness is what makes numbers
// tenant-local: a duplicate number within one tenant is refused as
// ports.ErrNumberTaken, while the same number in a different tenant is
// an unrelated extension and succeeds (spec: "Extension numbers are
// unique per tenant, not globally").
func (s *Store) Insert(ctx context.Context, tx pgx.Tx, ext domain.Extension) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO extensions
			(id, tenant_id, extension_number, display_name, auth_username, secret_digest, device_type, outbound_class, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`, ext.ID.String(), ext.TenantID.String(), ext.Number, ext.DisplayName,
		ext.AuthUsername, ext.SecretDigest, string(ext.DeviceType), string(domain.NormalizeOutboundClass(ext.Outbound)), ext.CreatedAt, ext.UpdatedAt)
	if isUniqueViolation(err) {
		return fmt.Errorf("extension number %q: %w", ext.Number, ports.ErrNumberTaken)
	}
	if err != nil {
		return fmt.Errorf("insert extension: %w", err)
	}
	return nil
}

// CountForCreate takes a transaction-scoped advisory lock keyed by
// tenant, then counts the tenant's extensions. Every capped creation
// takes the same lock, so the count is exact for the life of tx.
//
// The count is tenant-scoped through RLS, not installation-wide, and
// adds no privileged counting path. That is exact today by construction:
// every capped edition is single-tenant (design D4). A capped
// multi-tenant edition would reopen this.
func (s *Store) CountForCreate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) (int, error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('pbx.extension.create:' || $1, 0))`,
		tenantID.String()); err != nil {
		return 0, fmt.Errorf("lock extension creation: %w", err)
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM extensions`).Scan(&count); err != nil {
		return 0, fmt.Errorf("count extensions: %w", err)
	}
	return count, nil
}

// Count counts the tenant's extensions through RLS, without a lock.
func (s *Store) Count(ctx context.Context, tx pgx.Tx, _ shareddomain.TenantID) (int, error) {
	var count int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM extensions`).Scan(&count); err != nil {
		return 0, fmt.Errorf("count extensions: %w", err)
	}
	return count, nil
}

// Update rewrites an extension's mutable columns inside tx, keyed by id
// alone. Tenancy is not part of the WHERE clause: the caller's
// transaction already carries the app.tenant_id context, and RLS is what
// stops an update from touching another tenant's row — the same shape as
// identity's tenant-scoped updates. A row invisible to the current
// context (another tenant's, or one that does not exist) updates zero
// rows and is reported as ports.ErrNotFound, so the two are
// indistinguishable (INV-10).
//
// A renumber that would collide with another extension in the same
// tenant trips the same unique constraint as Insert and is reported as
// ports.ErrNumberTaken.
func (s *Store) Update(ctx context.Context, tx pgx.Tx, ext domain.Extension) error {
	tag, err := tx.Exec(ctx, `
		UPDATE extensions SET
			extension_number = $2,
			display_name     = $3,
			auth_username    = $4,
			secret_digest    = $5,
			device_type      = $6,
			outbound_class   = $7,
			updated_at       = $8
		WHERE id = $1
	`, ext.ID.String(), ext.Number, ext.DisplayName, ext.AuthUsername,
		ext.SecretDigest, string(ext.DeviceType), string(domain.NormalizeOutboundClass(ext.Outbound)), ext.UpdatedAt)
	if isUniqueViolation(err) {
		return fmt.Errorf("extension number %q: %w", ext.Number, ports.ErrNumberTaken)
	}
	if err != nil {
		return fmt.Errorf("update extension: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("extension %s: %w", ext.ID, ports.ErrNotFound)
	}
	return nil
}

// Delete removes the extension with id inside tx, and reports
// ports.ErrNotFound when it removed nothing.
//
// Failing closed here is a security requirement, not tidiness (design
// D9). The projection tables have no RLS, so the projector's
// RemoveExtension is unguarded by the database. If this method treated a
// blocked delete as success, the caller would go on to deprovision the
// projection anyway:
//
//	tenant B → DeleteExtension(tenant A's id)
//	  RLS blocks the row, 0 rows affected, "success"
//	  projector.RemoveExtension → no RLS → tenant A's ps_* rows deleted
//	  → tenant A's phone stops working; the console still shows it
//
// Returning an error stops the caller before the projection. INV-10 is
// unaffected: this is the identical answer a genuinely nonexistent id
// receives, so nothing is revealed about another tenant's data.
func (s *Store) Delete(ctx context.Context, tx pgx.Tx, _ shareddomain.TenantID, id shareddomain.ExtensionID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM extensions WHERE id = $1`, id.String())
	if err != nil {
		return fmt.Errorf("delete extension: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("extension %s: %w", id, ports.ErrNotFound)
	}
	return nil
}

// Get reads one extension inside tx.
//
// Only id is matched; tenancy is enforced by the caller's RLS context.
// An extension that belongs to another tenant therefore reads exactly
// like one that exists nowhere — both are ports.ErrNotFound — because
// distinguishing them would confirm the existence of another tenant's
// resource (spec: "An extension belonging to another tenant is
// indistinguishable from one that does not exist").
func (s *Store) Get(ctx context.Context, tx pgx.Tx, _ shareddomain.TenantID, id shareddomain.ExtensionID) (domain.Extension, error) {
	return getExtension(ctx, tx, id, selectExtension)
}

// GetForUpdate reads the extension and locks its row until tx ends, so a
// delete's in-use check cannot race a publish naming it (pbx-ivr-flow-graph
// design D7). A publish already holding the key-share lock makes it wait; the
// check then runs after that publish commits.
func (s *Store) GetForUpdate(ctx context.Context, tx pgx.Tx, _ shareddomain.TenantID, id shareddomain.ExtensionID) (domain.Extension, error) {
	return getExtension(ctx, tx, id, selectExtension+` FOR UPDATE OF e`)
}

// GetForKeyShare reads the extension and holds a key-share lock on its
// row until tx ends: publish validation takes it for every extension a
// revision names, so a concurrent delete waits for the publish (design
// D7). Key-share locks block neither each other nor a plain UPDATE.
func (s *Store) GetForKeyShare(ctx context.Context, tx pgx.Tx, _ shareddomain.TenantID, id shareddomain.ExtensionID) (domain.Extension, error) {
	return getExtension(ctx, tx, id, selectExtension+` FOR KEY SHARE OF e`)
}

const selectExtension = `
		SELECT e.id, e.tenant_id, e.extension_number, e.display_name, e.auth_username,
		       e.secret_digest, e.device_type, e.outbound_class, e.created_at, e.updated_at,
		       vm.id
		FROM extensions e
		LEFT JOIN voicemail_mailboxes vm ON vm.tenant_id = e.tenant_id AND vm.extension_id = e.id
		WHERE e.id = $1`

func getExtension(ctx context.Context, tx pgx.Tx, id shareddomain.ExtensionID, query string) (domain.Extension, error) {
	var (
		ext        domain.Extension
		rawID      string
		rawTenant  string
		deviceType string
		outbound   string
		mailboxID  *uuid.UUID
	)
	err := tx.QueryRow(ctx, query, id.String()).Scan(&rawID, &rawTenant, &ext.Number, &ext.DisplayName,
		&ext.AuthUsername, &ext.SecretDigest, &deviceType, &outbound, &ext.CreatedAt, &ext.UpdatedAt, &mailboxID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Extension{}, fmt.Errorf("extension %s: %w", id, ports.ErrNotFound)
	}
	if err != nil {
		return domain.Extension{}, fmt.Errorf("query extension: %w", err)
	}

	if ext.ID, err = shareddomain.ParseExtensionID(rawID); err != nil {
		return domain.Extension{}, fmt.Errorf("decode extension id: %w", err)
	}
	if ext.TenantID, err = shareddomain.ParseTenantID(rawTenant); err != nil {
		return domain.Extension{}, fmt.Errorf("decode tenant id: %w", err)
	}
	ext.DeviceType = domain.DeviceType(deviceType)
	ext.Outbound = domain.OutboundClass(outbound)
	if mailboxID != nil {
		ext.MailboxID = *mailboxID
	}
	return ext, nil
}

// FindByNumber resolves a number within the transaction's tenant (RLS):
// another tenant's identical number is invisible, so it is never found.
func (s *Store) FindByNumber(ctx context.Context, tx pgx.Tx, number string) (domain.Extension, error) {
	var rawID string
	err := tx.QueryRow(ctx, `SELECT id FROM extensions WHERE extension_number = $1`, number).Scan(&rawID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Extension{}, fmt.Errorf("extension number %q: %w", number, ports.ErrNotFound)
	}
	if err != nil {
		return domain.Extension{}, fmt.Errorf("find extension by number: %w", err)
	}
	id, err := shareddomain.ParseExtensionID(rawID)
	if err != nil {
		return domain.Extension{}, fmt.Errorf("decode extension id: %w", err)
	}
	return s.Get(ctx, tx, shareddomain.TenantID{}, id)
}

// ListNumbers returns the transaction's tenant's extension numbers (RLS):
// another tenant's numbers are invisible.
func (s *Store) ListNumbers(ctx context.Context, tx pgx.Tx) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT extension_number FROM extensions ORDER BY extension_number`)
	if err != nil {
		return nil, fmt.Errorf("list extension numbers: %w", err)
	}
	numbers, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("scan extension numbers: %w", err)
	}
	return numbers, nil
}

// List returns one page of the current tenant's extensions inside tx,
// ordered by number so the console shows a directory, not an insertion
// history. Like Get, it relies on the caller's RLS context for tenancy,
// so a page never leaks a row from another tenant.
func (s *Store) List(ctx context.Context, tx pgx.Tx, _ shareddomain.TenantID, page ports.Page) ([]domain.Extension, error) {
	rows, err := tx.Query(ctx, `
		SELECT e.id, e.tenant_id, e.extension_number, e.display_name, e.auth_username,
		       e.secret_digest, e.device_type, e.outbound_class, e.created_at, e.updated_at,
		       vm.id
		FROM extensions e
		LEFT JOIN voicemail_mailboxes vm ON vm.tenant_id = e.tenant_id AND vm.extension_id = e.id
		ORDER BY e.extension_number, e.id
		LIMIT $1 OFFSET $2
	`, page.Limit, page.Offset)
	if err != nil {
		return nil, fmt.Errorf("list extensions: %w", err)
	}
	defer rows.Close()

	var extensions []domain.Extension
	for rows.Next() {
		var (
			ext        domain.Extension
			rawID      string
			rawTenant  string
			deviceType string
			outbound   string
			mailboxID  *uuid.UUID
		)
		if err := rows.Scan(&rawID, &rawTenant, &ext.Number, &ext.DisplayName,
			&ext.AuthUsername, &ext.SecretDigest, &deviceType, &outbound, &ext.CreatedAt, &ext.UpdatedAt, &mailboxID); err != nil {
			return nil, fmt.Errorf("scan extension: %w", err)
		}
		if ext.ID, err = shareddomain.ParseExtensionID(rawID); err != nil {
			return nil, fmt.Errorf("decode extension id: %w", err)
		}
		if ext.TenantID, err = shareddomain.ParseTenantID(rawTenant); err != nil {
			return nil, fmt.Errorf("decode tenant id: %w", err)
		}
		ext.DeviceType = domain.DeviceType(deviceType)
		ext.Outbound = domain.OutboundClass(outbound)
		if mailboxID != nil {
			ext.MailboxID = *mailboxID
		}
		extensions = append(extensions, ext)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list extensions: %w", err)
	}
	return extensions, nil
}

// isUniqueViolation reports whether err is a PostgreSQL unique-constraint
// violation (SQLSTATE 23505).
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	var pgErr interface{ SQLState() string }
	return errors.As(err, &pgErr) && pgErr.SQLState() == "23505"
}
