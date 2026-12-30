package postgres

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/ports"
)

var (
	_ ports.SignUpSettingsStore = (*Store)(nil)
	_ ports.SignUpThrottle      = (*Store)(nil)
	_ ports.TrialTenantCreator  = (*Store)(nil)
)

// digestPattern is a SHA-256 hex digest: the only key form the sign-up
// tables accept (D-64). The table CHECKs say the same.
var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// --- sign-up settings (installation-scoped, no RLS) ----------------------

// GetSignUpSettings reads the single settings row.
func (s *Store) GetSignUpSettings(ctx context.Context) (ports.SignUpSettings, error) {
	var (
		st ports.SignUpSettings
		by *string
	)
	err := s.pool.Unwrap().QueryRow(ctx, `
		SELECT enabled, residency_zone, trial_days, trial_max_extensions, trial_max_concurrent_calls,
		       allowed_domains, blocked_domains, unblocked_domains,
		       per_address_begins_per_hour, per_address_trials_per_day, global_trials_per_hour, global_trials_per_day,
		       terms_url, terms_version, operator_contact, updated_at, updated_by
		  FROM installation_signup_settings WHERE id`).Scan(
		&st.Enabled, &st.ResidencyZone, &st.Trial.Days, &st.Trial.MaxExtensions, &st.Trial.MaxConcurrentCalls,
		&st.AllowedDomains, &st.BlockedDomains, &st.UnblockedDomains,
		&st.PerAddressBeginsPerHour, &st.PerAddressTrialsPerDay, &st.GlobalTrialsPerHour, &st.GlobalTrialsPerDay,
		&st.TermsURL, &st.TermsVersion, &st.OperatorContact, &st.UpdatedAt, &by)
	if err != nil {
		return ports.SignUpSettings{}, fmt.Errorf("read sign-up settings: %w", err)
	}
	if by != nil {
		id, err := domain.ParseUserID(*by)
		if err != nil {
			return ports.SignUpSettings{}, err
		}
		st.UpdatedBy = &id
	}
	return st, nil
}

// UpdateSignUpSettings replaces the settings row while its updated_at is
// still ifUpdatedAt (ErrStale otherwise). A value the table's CHECKs
// refuse (out-of-range terms, enabled without terms) is ErrInvalidInput.
func (s *Store) UpdateSignUpSettings(ctx context.Context, st ports.SignUpSettings, ifUpdatedAt time.Time) error {
	var by *string
	if st.UpdatedBy != nil {
		v := st.UpdatedBy.String()
		by = &v
	}
	tag, err := s.pool.Unwrap().Exec(ctx, `
		UPDATE installation_signup_settings SET
		       enabled = $1, residency_zone = $2, trial_days = $3, trial_max_extensions = $4,
		       trial_max_concurrent_calls = $5, allowed_domains = $6, blocked_domains = $7,
		       unblocked_domains = $8, per_address_begins_per_hour = $9, per_address_trials_per_day = $10,
		       global_trials_per_hour = $11, global_trials_per_day = $12, terms_url = $13,
		       terms_version = $14, operator_contact = $15, updated_at = $16, updated_by = $17
		 WHERE id AND updated_at = $18`,
		st.Enabled, st.ResidencyZone, st.Trial.Days, st.Trial.MaxExtensions, st.Trial.MaxConcurrentCalls,
		nonNil(st.AllowedDomains), nonNil(st.BlockedDomains), nonNil(st.UnblockedDomains),
		st.PerAddressBeginsPerHour, st.PerAddressTrialsPerDay, st.GlobalTrialsPerHour, st.GlobalTrialsPerDay,
		st.TermsURL, st.TermsVersion, st.OperatorContact, st.UpdatedAt, by, ifUpdatedAt)
	if isCheckViolation(err) {
		return fmt.Errorf("sign-up settings: %w", ports.ErrInvalidInput)
	}
	if err != nil {
		return fmt.Errorf("update sign-up settings: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ports.ErrStale
	}
	return nil
}

// TenantCount counts the installation's tenants (no RLS on tenants).
func (s *Store) TenantCount(ctx context.Context) (int, error) {
	var n int
	if err := s.pool.Unwrap().QueryRow(ctx, `SELECT COUNT(*) FROM tenants`).Scan(&n); err != nil {
		return 0, fmt.Errorf("count tenants: %w", err)
	}
	return n, nil
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// --- sign-up throttle ----------------------------------------------------

// Hit counts one attempt in a fixed window, atomically: the upsert only
// increments while the count is below limit, so concurrent attempts
// cannot overshoot it.
func (s *Store) Hit(ctx context.Context, keyDigest, bucket string, windowStart time.Time, limit int) (bool, error) {
	if !digestPattern.MatchString(keyDigest) || bucket == "" || len(bucket) > 16 {
		return false, fmt.Errorf("sign-up throttle key: %w", ports.ErrInvalidInput)
	}
	if limit < 1 {
		return false, nil
	}
	var count int
	err := s.pool.Unwrap().QueryRow(ctx, `
		INSERT INTO signup_throttle (key_digest, bucket, window_start, count) VALUES ($1, $2, $3, 1)
		ON CONFLICT (key_digest, bucket, window_start)
		DO UPDATE SET count = signup_throttle.count + 1 WHERE signup_throttle.count < $4
		RETURNING count`, keyDigest, bucket, windowStart.UTC(), limit).Scan(&count)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("sign-up throttle: %w", err)
	}
	return true, nil
}

// --- trial tenant creation (design D2) -----------------------------------

// Fraud-guard values a trial's outbound policy starts with (design D5):
// no spend cap (paid routes are refused while unapproved) and a lower
// anomaly threshold.
const (
	trialAnomalyCallThreshold = 5
	trialAnomalyWindowSeconds = 600
)

// trialFaultHook, when set by an integration test, runs right after the
// principal insert and aborts the transaction with its error.
var trialFaultHook func() error

// CreateTrialTenant creates everything one sign-up makes in one
// transaction under the tenant-cap lock that CreateTenant also takes.
// tenants, users and federated_identities are installation-scoped; the
// rest is written under the new tenant's own RLS.
func (s *Store) CreateTrialTenant(ctx context.Context, p ports.TrialTenantParams) error {
	if !digestPattern.MatchString(p.SubjectDigest) || !digestPattern.MatchString(p.MailboxDigest) ||
		!digestPattern.MatchString(p.SourceDigest) || p.Trial.MaxExtensions == nil || p.Trial.MaxConcurrentCalls == nil ||
		p.User.Password != nil {
		return fmt.Errorf("trial tenant: %w", ports.ErrInvalidInput)
	}
	tx, err := s.pool.Unwrap().Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin trial tenant: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. The cap, under the provisioning lock. Always taken here: sign-up
	// is rare, and taking it unconditionally keeps the order fixed.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(tenantCapLock)); err != nil {
		return fmt.Errorf("lock tenant provisioning: %w", err)
	}
	if p.MaxTenants > 0 {
		var count int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM tenants`).Scan(&count); err != nil {
			return fmt.Errorf("count tenants: %w", err)
		}
		if count >= p.MaxTenants {
			return fmt.Errorf("tenant cap %d reached: %w", p.MaxTenants, ports.ErrEntitlementExceeded)
		}
	}

	if err := s.insertTrialTenant(ctx, tx, p); err != nil {
		return mapTrialConflict(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return mapTrialConflict(fmt.Errorf("commit trial tenant: %w", err))
	}
	return nil
}

func (s *Store) insertTrialTenant(ctx context.Context, tx pgx.Tx, p ports.TrialTenantParams) error {
	t, now := p.Tenant, p.Now.UTC()
	// 2. The tenant (no RLS).
	if _, err := tx.Exec(ctx, `INSERT INTO tenants (id, name, status, residency_zone, created_at) VALUES ($1, $2, $3, $4, $5)`,
		t.ID.String(), t.Name, string(domain.TenantActive), t.ResidencyZone, now); err != nil {
		return fmt.Errorf("insert tenant: %w", err)
	}
	// 3. The person, without a credential, and the Google link.
	if _, err := tx.Exec(ctx, `INSERT INTO users (id, email, display_name, status, created_at) VALUES ($1, $2, $3, $4, $5)`,
		p.User.ID.String(), p.User.Email, p.User.DisplayName, string(domain.UserActive), now); err != nil {
		return fmt.Errorf("insert user: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO federated_identities (issuer, subject, user_id, email, linked_at) VALUES ($1, $2, $3, $4, $5)`,
		p.Issuer, p.Subject, p.User.ID.String(), p.User.Email, now); err != nil {
		return fmt.Errorf("insert federated identity: %w", err)
	}
	// 4. Everything else under the new tenant's RLS.
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", t.ID.String()); err != nil {
		return fmt.Errorf("scope trial tenant: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO principals (id, tenant_id, user_id, role, status, created_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		p.PrincipalID.String(), t.ID.String(), p.User.ID.String(), trialAdminRole, string(domain.PrincipalActive), now); err != nil {
		return fmt.Errorf("insert principal: %w", err)
	}
	if trialFaultHook != nil {
		if err := trialFaultHook(); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO role_bindings (principal_id, tenant_id, role, scope, created_at) VALUES ($1, $2, $3, $4, $5)`,
		p.PrincipalID.String(), t.ID.String(), trialAdminRole, domain.ScopeTenant, now); err != nil {
		return fmt.Errorf("insert role binding: %w", err)
	}
	tr := p.Trial
	if _, err := tx.Exec(ctx, `INSERT INTO tenant_trials
		(tenant_id, state, started_at, ends_at, max_extensions, max_concurrent_calls,
		 subject_digest, mailbox_digest, admin_user_id, email_domain, source_digest)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		t.ID.String(), string(domain.TrialActive), tr.StartedAt.UTC(), tr.EndsAt.UTC(), *tr.MaxExtensions, *tr.MaxConcurrentCalls,
		p.SubjectDigest, p.MailboxDigest, p.User.ID.String(), p.EmailDomain, p.SourceDigest); err != nil {
		return fmt.Errorf("insert trial: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO tenant_outbound_policies
		(tenant_id, daily_spend_cap_micros, anomaly_call_threshold, anomaly_window_seconds) VALUES ($1, 0, $2, $3)`,
		t.ID.String(), trialAnomalyCallThreshold, trialAnomalyWindowSeconds); err != nil {
		return fmt.Errorf("insert outbound policy: %w", err)
	}
	// 5. One audit entry in the new tenant, actor the new person (D8).
	// It holds a digest of the source address, never the address.
	entry := domain.NewAuditEntry(t.ID, uuid.UUID(p.PrincipalID), domain.ActorPrincipal,
		"tenant.signup", "tenant", t.ID.String(), nil, map[string]any{
			"company_name":         t.Name,
			"email_domain":         p.EmailDomain,
			"trial_ends_at":        tr.EndsAt.UTC().Format(time.RFC3339),
			"max_extensions":       *tr.MaxExtensions,
			"max_concurrent_calls": *tr.MaxConcurrentCalls,
			"terms_version":        p.TermsVersion,
			"source_digest":        p.SourceDigest,
		}, nil, now)
	return s.AppendAuditTx(ctx, tx, entry)
}

// trialAdminRole is the only role a sign-up grants. There is no
// parameter for it (design D2).
const trialAdminRole = "TENANT_ADMIN"

// mapTrialConflict turns the unique violations a concurrent or repeated
// sign-up hits into the port's refusals.
func mapTrialConflict(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return err
	}
	switch pgErr.ConstraintName {
	case "tenant_trials_subject_digest_key", "tenant_trials_mailbox_digest_key":
		return ports.ErrSignUpAlreadyTrialled
	case "users_email_key", "federated_identities_pkey", "federated_identities_issuer_user_id_key":
		return ports.ErrSignUpEmailExists
	}
	return err
}

// isCheckViolation reports a CHECK constraint violation (SQLSTATE 23514).
func isCheckViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23514"
}
