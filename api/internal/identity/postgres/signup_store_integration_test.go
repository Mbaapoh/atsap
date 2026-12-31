//go:build integration

package postgres_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/ports"
	identitypostgres "atsap-api/internal/identity/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// trialParams builds one sign-up for a Google subject and email.
func trialParams(t *testing.T, subject, email string) ports.TrialTenantParams {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	trial, err := domain.DefaultTrialTerms().NewTrial(now)
	require.NoError(t, err)
	mailbox, err := domain.CanonicalMailbox(email)
	require.NoError(t, err)
	norm, err := domain.NormalizeEmail(email)
	require.NoError(t, err)
	return ports.TrialTenantParams{
		Tenant:      domain.Tenant{ID: shareddomain.NewTenantID(), Name: "Acme " + subject, ResidencyZone: "EU"},
		User:        domain.User{ID: domain.NewUserID(), Email: norm, DisplayName: "Ana"},
		PrincipalID: shareddomain.NewPrincipalID(), Issuer: "https://accounts.google.com", Subject: subject,
		Trial: trial, SubjectDigest: digest("sub:" + subject), MailboxDigest: digest("mbx:" + mailbox),
		SourceDigest: digest("src:192.0.2.1"), EmailDomain: domain.EmailDomain(norm),
		TermsVersion: "2026-12", Now: now,
	}
}

// adminConn opens a plain connection for checks the store does not offer.
func adminConn(t *testing.T) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), testDatabaseURL(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

// countFor counts a tenant's rows in a table, under that tenant's RLS
// (tables without RLS ignore the setting).
func countFor(t *testing.T, conn *pgx.Conn, tenant shareddomain.TenantID, query string, args ...any) int {
	t.Helper()
	ctx := context.Background()
	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenant.String())
	require.NoError(t, err)
	var n int
	require.NoError(t, tx.QueryRow(ctx, query, args...).Scan(&n))
	return n
}

func TestSignUpSettings_DefaultRowIsOff(t *testing.T) {
	store, _, _ := newStore(t)
	st, err := store.GetSignUpSettings(context.Background())
	require.NoError(t, err)
	require.False(t, st.Enabled)
	require.Equal(t, domain.DefaultTrialTerms(), st.Trial)
	require.Equal(t, "EU", st.ResidencyZone)
	require.Equal(t, 10, st.PerAddressBeginsPerHour)
	require.Equal(t, 3, st.PerAddressTrialsPerDay)
	require.Equal(t, 20, st.GlobalTrialsPerHour)
	require.Equal(t, 100, st.GlobalTrialsPerDay)
	require.Empty(t, st.TermsURL)
	require.Empty(t, st.AllowedDomains)
	require.Nil(t, st.UpdatedBy)
}

func TestSignUpSettings_UpdateRoundTripsAndRefusesEnabledWithoutTerms(t *testing.T) {
	store, _, _ := newStore(t)
	ctx := context.Background()
	st, err := store.GetSignUpSettings(ctx)
	require.NoError(t, err)

	read := st.UpdatedAt
	st.Enabled = true
	err = store.UpdateSignUpSettings(ctx, st, read)
	require.ErrorIs(t, err, ports.ErrInvalidInput, "enabled with an empty terms URL (OA-2)")

	by := domain.NewUserID()
	st.TermsURL, st.TermsVersion = "https://example.cm/terms", "2026-12"
	st.Trial = domain.TrialTerms{Days: 30, MaxExtensions: 10, MaxConcurrentCalls: 4}
	st.AllowedDomains, st.BlockedDomains = []string{"example.cm"}, []string{"spam.example"}
	st.UpdatedAt, st.UpdatedBy = time.Now().UTC().Truncate(time.Microsecond), &by
	require.NoError(t, store.UpdateSignUpSettings(ctx, st, read))
	require.ErrorIs(t, store.UpdateSignUpSettings(ctx, st, read), ports.ErrStale, "the old version is no longer current")
	got, err := store.GetSignUpSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, st.Trial, got.Trial)
	require.True(t, got.Enabled)
	require.Equal(t, []string{"example.cm"}, got.AllowedDomains)
	require.Equal(t, []string{"spam.example"}, got.BlockedDomains)
	require.Equal(t, by, *got.UpdatedBy)

	st.Trial.Days = 91
	require.ErrorIs(t, store.UpdateSignUpSettings(ctx, st, got.UpdatedAt), ports.ErrInvalidInput)
	n, err := store.TenantCount(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, n)
}

func TestCreateTrialTenant_CreatesAllRecords(t *testing.T) {
	store, _, _ := newStore(t)
	ctx := context.Background()
	p := trialParams(t, "sub-1", "Ana.Ngu@Example.cm")
	require.NoError(t, store.CreateTrialTenant(ctx, p))

	tenant, err := store.GetTenant(ctx, p.Tenant.ID)
	require.NoError(t, err)
	require.Equal(t, domain.TenantActive, tenant.Status)
	require.Equal(t, p.Tenant.Name, tenant.Name)

	user, err := store.GetUserByEmail(ctx, "ana.ngu@example.cm")
	require.NoError(t, err)
	require.Equal(t, p.User.ID, user.ID)
	require.Nil(t, user.Password, "a signed-up person has no password")

	linked, err := store.UserForFederatedIdentity(ctx, p.Issuer, p.Subject)
	require.NoError(t, err)
	require.Equal(t, p.User.ID, linked)

	principal, err := store.GetPrincipalByUser(ctx, p.Tenant.ID, p.User.ID)
	require.NoError(t, err)
	require.Equal(t, p.PrincipalID, principal.ID)
	bindings, err := store.ListRoleBindings(ctx, p.Tenant.ID, p.PrincipalID)
	require.NoError(t, err)
	require.Len(t, bindings, 1)
	require.Equal(t, "TENANT_ADMIN", bindings[0].Role)
	require.Equal(t, domain.ScopeTenant, bindings[0].Scope)

	conn := adminConn(t)
	require.Equal(t, 1, countFor(t, conn, p.Tenant.ID, `SELECT COUNT(*) FROM tenant_trials WHERE state = 'TRIAL'`))
	require.Equal(t, 1, countFor(t, conn, p.Tenant.ID,
		`SELECT COUNT(*) FROM tenant_outbound_policies WHERE daily_spend_cap_micros = 0 AND anomaly_call_threshold = 5 AND anomaly_window_seconds = 600`))
	require.Equal(t, 0, countFor(t, conn, p.Tenant.ID, `SELECT COUNT(*) FROM user_credentials WHERE user_id = $1`, p.User.ID.String()))
}

func TestCreateTrialTenant_TrialDefaults(t *testing.T) {
	store, _, _ := newStore(t)
	p := trialParams(t, "sub-1", "ana@example.cm")
	require.NoError(t, store.CreateTrialTenant(context.Background(), p))

	conn := adminConn(t)
	ctx := context.Background()
	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", p.Tenant.ID.String())
	require.NoError(t, err)
	var (
		started, ends    time.Time
		ext, calls       int
		approved         *time.Time
		emailDomain      string
		subject, mailbox string
	)
	require.NoError(t, tx.QueryRow(ctx, `SELECT started_at, ends_at, max_extensions, max_concurrent_calls,
		outbound_approved_at, email_domain, subject_digest, mailbox_digest FROM tenant_trials`).
		Scan(&started, &ends, &ext, &calls, &approved, &emailDomain, &subject, &mailbox))
	require.Equal(t, 14*24*time.Hour, ends.Sub(started))
	require.Equal(t, 5, ext)
	require.Equal(t, 2, calls)
	require.Nil(t, approved, "outbound calling starts unapproved")
	require.Equal(t, "example.cm", emailDomain)
	require.Equal(t, p.SubjectDigest, subject)
	require.Equal(t, p.MailboxDigest, mailbox)
}

func TestCreateTrialTenant_OneSignupAuditEntry(t *testing.T) {
	store, _, _ := newStore(t)
	p := trialParams(t, "sub-1", "ana@example.cm")
	require.NoError(t, store.CreateTrialTenant(context.Background(), p))

	entries, err := store.ListAudit(context.Background(), p.Tenant.ID, 10)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	e := entries[0]
	require.Equal(t, "tenant.signup", e.Action)
	require.Equal(t, domain.ActorPrincipal, e.ActorType)
	require.Equal(t, p.PrincipalID.String(), e.ActorID.String())
	require.Equal(t, p.Tenant.Name, e.AfterState["company_name"])
	require.Equal(t, "example.cm", e.AfterState["email_domain"])
	require.Equal(t, p.SourceDigest, e.AfterState["source_digest"])
	require.EqualValues(t, 5, e.AfterState["max_extensions"])
	require.Nil(t, e.IPAddress, "the audit holds a digest of the address, not the address")
	for k := range e.AfterState {
		require.NotContains(t, []string{"email", "subject", "state", "code", "verifier", "nonce", "token"}, k)
	}
}

// The seven tables a sign-up writes besides the audit log.
func signUpRowCounts(t *testing.T, conn *pgx.Conn, p ports.TrialTenantParams) map[string]int {
	return map[string]int{
		"tenants":                  countFor(t, conn, p.Tenant.ID, `SELECT COUNT(*) FROM tenants WHERE id = $1`, p.Tenant.ID.String()),
		"users":                    countFor(t, conn, p.Tenant.ID, `SELECT COUNT(*) FROM users WHERE id = $1`, p.User.ID.String()),
		"federated_identities":     countFor(t, conn, p.Tenant.ID, `SELECT COUNT(*) FROM federated_identities WHERE subject = $1`, p.Subject),
		"principals":               countFor(t, conn, p.Tenant.ID, `SELECT COUNT(*) FROM principals`),
		"role_bindings":            countFor(t, conn, p.Tenant.ID, `SELECT COUNT(*) FROM role_bindings`),
		"tenant_trials":            countFor(t, conn, p.Tenant.ID, `SELECT COUNT(*) FROM tenant_trials`),
		"tenant_outbound_policies": countFor(t, conn, p.Tenant.ID, `SELECT COUNT(*) FROM tenant_outbound_policies`),
		"audit_logs":               countFor(t, conn, p.Tenant.ID, `SELECT COUNT(*) FROM audit_logs`),
	}
}

func TestCreateTrialTenant_FaultAfterPrincipalLeavesNothing(t *testing.T) {
	store, _, _ := newStore(t)
	p := trialParams(t, "sub-1", "ana@example.cm")
	fault := errors.New("injected fault")
	restore := identitypostgres.SetTrialFaultHook(func() error { return fault })
	err := store.CreateTrialTenant(context.Background(), p)
	restore()
	require.ErrorIs(t, err, fault)

	for table, n := range signUpRowCounts(t, adminConn(t), p) {
		require.Zero(t, n, "%s kept a row from a failed sign-up", table)
	}
	// And the same sign-up then succeeds: nothing half-made blocks it.
	require.NoError(t, store.CreateTrialTenant(context.Background(), p))
	for table, n := range signUpRowCounts(t, adminConn(t), p) {
		require.Equal(t, 1, n, table)
	}
}

func TestCreateTrialTenant_ConcurrentSameEmailOneWins(t *testing.T) {
	store, _, _ := newStore(t)
	ctx := context.Background()
	// Two sign-ups for one Google account, as from two tabs.
	a, b := trialParams(t, "sub-1", "ana@example.cm"), trialParams(t, "sub-1", "ana@example.cm")

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, p := range []ports.TrialTenantParams{a, b} {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = store.CreateTrialTenant(ctx, p) }()
	}
	wg.Wait()

	won := 0
	for _, err := range errs {
		if err == nil {
			won++
			continue
		}
		require.ErrorIs(t, err, ports.ErrSignUpEmailExists)
	}
	require.Equal(t, 1, won, "exactly one sign-up creates a tenant")

	// Sequentially: the same email under another Google account, too.
	c := trialParams(t, "sub-2", "ana@example.cm")
	require.ErrorIs(t, store.CreateTrialTenant(ctx, c), ports.ErrSignUpEmailExists)
	_, err := store.GetTenant(ctx, c.Tenant.ID)
	require.ErrorIs(t, err, ports.ErrNotFound)
}

func TestTenantTrials_DigestsUniqueAcrossTenants(t *testing.T) {
	store, _, _ := newStore(t)
	ctx := context.Background()
	require.NoError(t, store.CreateTrialTenant(ctx, trialParams(t, "sub-1", "a.na@gmail.com")))

	// Another Google account, another email, the same canonical mailbox.
	again := trialParams(t, "sub-2", "ana+x@googlemail.com")
	require.ErrorIs(t, store.CreateTrialTenant(ctx, again), ports.ErrSignUpAlreadyTrialled)
	_, err := store.GetTenant(ctx, again.Tenant.ID)
	require.ErrorIs(t, err, ports.ErrNotFound)

	// The same subject digest with a new email is refused as trialled.
	sameSubject := trialParams(t, "sub-3", "other@example.cm")
	sameSubject.SubjectDigest = digest("sub:sub-1")
	require.ErrorIs(t, store.CreateTrialTenant(ctx, sameSubject), ports.ErrSignUpAlreadyTrialled)
}

// The trial path takes the same advisory lock as CreateTenant, so the
// two cannot race past the cap together. Proved as the CreateTenant test
// does: hold the lock, show the sign-up waits, take the last slot, and
// require the sign-up to count afresh and refuse.
func TestCreateTrialTenant_SharesCapLockWithCreateTenant(t *testing.T) {
	store, _, _ := newStore(t) // two tenants exist
	ctx := context.Background()
	holder, err := adminConn(t).Begin(ctx)
	require.NoError(t, err)
	_, err = holder.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(identitypostgres.TenantCapLock))
	require.NoError(t, err)

	p := trialParams(t, "sub-1", "ana@example.cm")
	p.MaxTenants = 3
	done := make(chan error, 1)
	go func() { done <- store.CreateTrialTenant(ctx, p) }()
	select {
	case err := <-done:
		t.Fatalf("sign-up finished without the provisioning lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	_, err = holder.Exec(ctx, `INSERT INTO tenants (id, name, status, residency_zone) VALUES ($1, 'last slot', 'ACTIVE', 'EU')`,
		shareddomain.NewTenantID().String())
	require.NoError(t, err)
	require.NoError(t, holder.Commit(ctx))

	require.ErrorIs(t, <-done, ports.ErrEntitlementExceeded)
	_, err = store.GetTenant(ctx, p.Tenant.ID)
	require.ErrorIs(t, err, ports.ErrNotFound)
}

// TrialTenantParams has no role: the binding is always tenant-scoped
// TENANT_ADMIN, never a system scope.
func TestCreateTrialTenant_NeverGrantsSystemScope(t *testing.T) {
	store, _, _ := newStore(t)
	p := trialParams(t, "sub-1", "ana@example.cm")
	require.NoError(t, store.CreateTrialTenant(context.Background(), p))
	conn := adminConn(t)
	require.Zero(t, countFor(t, conn, p.Tenant.ID,
		`SELECT COUNT(*) FROM role_bindings WHERE scope <> 'tenant' OR role <> 'TENANT_ADMIN'`))
	require.Zero(t, countFor(t, conn, p.Tenant.ID, `SELECT COUNT(*) FROM principals WHERE role <> 'TENANT_ADMIN'`))
}

func TestTenantTrials_RLS(t *testing.T) {
	store, tenantA, _ := newStore(t)
	p := trialParams(t, "sub-1", "ana@example.cm")
	require.NoError(t, store.CreateTrialTenant(context.Background(), p))
	conn := adminConn(t)
	require.Equal(t, 1, countFor(t, conn, p.Tenant.ID, `SELECT COUNT(*) FROM tenant_trials`))
	require.Zero(t, countFor(t, conn, tenantA, `SELECT COUNT(*) FROM tenant_trials`), "another tenant sees no trial")

	// Without a tenant set, nothing is visible either.
	var n int
	require.NoError(t, conn.QueryRow(context.Background(), `SELECT COUNT(*) FROM tenant_trials`).Scan(&n))
	require.Zero(t, n)

	// And a tenant cannot write a trial row for another tenant.
	ctx := context.Background()
	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantA.String())
	require.NoError(t, err)
	tag, err := tx.Exec(ctx, `UPDATE tenant_trials SET max_extensions = 50`)
	require.NoError(t, err)
	require.Zero(t, tag.RowsAffected(), "another tenant's trial is invisible to UPDATE")
	_, err = tx.Exec(ctx, `SAVEPOINT cross_insert`)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `INSERT INTO tenant_trials (tenant_id, state, started_at, ends_at, max_extensions, max_concurrent_calls,
		subject_digest, mailbox_digest, admin_user_id, email_domain, source_digest)
		VALUES ($1, 'TRIAL', NOW(), NOW() + interval '1 day', 5, 2, $2, $3, $4, 'example.cm', $5)`,
		p.Tenant.ID.String(), digest("x1"), digest("x2"), p.User.ID.String(), digest("x3"))
	require.Error(t, err, "a tenant cannot write a trial row for another tenant (WITH CHECK)")
	require.NoError(t, tx.Rollback(ctx))
	require.Equal(t, 1, countFor(t, conn, p.Tenant.ID, `SELECT COUNT(*) FROM tenant_trials WHERE max_extensions = 5`))
}

// A trial keeps the terms it was created with when the settings change.
func TestTenantTrials_SettingChangeDoesNotRewrite(t *testing.T) {
	store, _, _ := newStore(t)
	ctx := context.Background()
	p := trialParams(t, "sub-1", "ana@example.cm")
	require.NoError(t, store.CreateTrialTenant(ctx, p))

	st, err := store.GetSignUpSettings(ctx)
	require.NoError(t, err)
	read := st.UpdatedAt
	st.Trial = domain.TrialTerms{Days: 30, MaxExtensions: 20, MaxConcurrentCalls: 10}
	st.UpdatedAt = time.Now().UTC()
	require.NoError(t, store.UpdateSignUpSettings(ctx, st, read))

	require.Equal(t, 1, countFor(t, adminConn(t), p.Tenant.ID,
		`SELECT COUNT(*) FROM tenant_trials WHERE max_extensions = 5 AND max_concurrent_calls = 2 AND ends_at - started_at = interval '14 days'`))
}

func TestCreateTrialTenant_RefusesMalformedParams(t *testing.T) {
	store, _, _ := newStore(t)
	p := trialParams(t, "sub-1", "ana@example.cm")
	p.MailboxDigest = "ana@example.cm"
	require.ErrorIs(t, store.CreateTrialTenant(context.Background(), p), ports.ErrInvalidInput)
}

func TestOAuthState_SignUpFieldsRoundTrip(t *testing.T) {
	store, _, _ := newStore(t)
	ctx := context.Background()
	exp := time.Now().UTC().Add(10 * time.Minute)
	st := ports.OAuthState{StateDigest: digest("state-1"), Purpose: ports.OAuthStateSignUp, ReturnTo: "/",
		Verifier: "v", Nonce: "n", ExpiresAt: exp, SignUpCompany: "Acme Dental", SignUpTermsVersion: "2026-12"}
	require.NoError(t, store.CreateOAuthState(ctx, st))
	got, err := store.ConsumeOAuthState(ctx, st.StateDigest, time.Now().UTC())
	require.NoError(t, err)
	require.Equal(t, ports.OAuthStateSignUp, got.Purpose)
	require.Equal(t, "Acme Dental", got.SignUpCompany)
	require.Equal(t, "2026-12", got.SignUpTermsVersion)
	_, err = store.ConsumeOAuthState(ctx, st.StateDigest, time.Now().UTC())
	require.ErrorIs(t, err, ports.ErrNotFound, "single use")

	// A sign-in state carries no sign-up fields, and the table refuses
	// a sign-up state without them.
	in := ports.OAuthState{StateDigest: digest("state-2"), Purpose: ports.OAuthStateSignIn, ReturnTo: "/",
		Verifier: "v", Nonce: "n", ExpiresAt: exp, SignUpCompany: "ignored"}
	require.NoError(t, store.CreateOAuthState(ctx, in))
	got, err = store.ConsumeOAuthState(ctx, in.StateDigest, time.Now().UTC())
	require.NoError(t, err)
	require.Empty(t, got.SignUpCompany)
	_, err = adminConn(t).Exec(ctx, `INSERT INTO oauth_login_states (state_digest, purpose, return_to, verifier, nonce, expires_at)
		VALUES ($1, 'SIGNUP', '/', 'v', 'n', $2)`, digest("state-3"), exp)
	require.Error(t, err)
}

func TestListMemberships_CarriesTrialOnlyForTheTrialTenant(t *testing.T) {
	store, ordinary, _ := newStore(t)
	ctx := context.Background()
	p := trialParams(t, "sub-m", "ana@example.cm")
	require.NoError(t, store.CreateTrialTenant(ctx, p))
	// The same person is also a member of an ordinary tenant.
	require.NoError(t, store.CreatePrincipal(ctx, domain.Principal{
		ID: shareddomain.NewPrincipalID(), TenantID: ordinary, UserID: p.User.ID,
		Role: "AGENT", Status: domain.PrincipalActive, CreatedAt: time.Now().UTC(),
	}))

	ms, err := store.ListMemberships(ctx, p.User.ID)
	require.NoError(t, err)
	require.Len(t, ms, 2)
	var trials int
	for _, m := range ms {
		if m.TenantID != p.Tenant.ID {
			require.Nil(t, m.Trial, "an ordinary tenant has no trial")
			continue
		}
		trials++
		require.NotNil(t, m.Trial)
		require.Equal(t, domain.TrialActive, m.Trial.State)
		require.WithinDuration(t, p.Trial.EndsAt, m.Trial.EndsAt, time.Microsecond)
		require.False(t, m.Trial.OutboundApproved)
	}
	require.Equal(t, 1, trials)
}
