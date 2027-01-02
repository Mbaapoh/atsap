//go:build integration

package application_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/identity/application"
	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/ports"
	identitypostgres "atsap-api/internal/identity/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// countingMailer counts sends, safely across goroutines.
type countingMailer struct {
	mu     sync.Mutex
	sent   map[string]int
	bounce string // an address every send to fails
}

func (m *countingMailer) Send(_ context.Context, to, _, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if to == m.bounce {
		return errors.New("550 mailbox unavailable")
	}
	m.sent[to]++
	return nil
}

func (m *countingMailer) count(to string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sent[to]
}

type liveTrial struct {
	svc    *application.Service
	store  *identitypostgres.Store
	mail   *countingMailer
	conn   *pgx.Conn
	tenant shareddomain.TenantID
	admin  string
}

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// newLiveTrial creates a signed-up trial tenant, plus a password
// administrator for sign-in, with the operator contact set.
func newLiveTrial(t *testing.T) *liveTrial {
	t.Helper()
	ctx := context.Background()
	svc, store, _ := newLiveHarness(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	trial, err := domain.DefaultTrialTerms().NewTrial(now)
	require.NoError(t, err)
	p := ports.TrialTenantParams{
		Tenant:      domain.Tenant{ID: shareddomain.NewTenantID(), Name: "Trial Co", ResidencyZone: "EU"},
		User:        domain.User{ID: domain.NewUserID(), Email: "ana@trial.example", DisplayName: "Ana"},
		PrincipalID: shareddomain.NewPrincipalID(), Issuer: "https://accounts.google.com", Subject: "sub-1",
		Trial: trial, SubjectDigest: sha("s"), MailboxDigest: sha("m"), SourceDigest: sha("a"),
		EmailDomain: "trial.example", TermsVersion: "2026-12", Now: now,
	}
	require.NoError(t, store.CreateTrialTenant(ctx, p))
	st, err := store.GetSignUpSettings(ctx)
	require.NoError(t, err)
	st.OperatorContact = "sales@operator.example"
	require.NoError(t, store.UpdateSignUpSettings(ctx, st, st.UpdatedAt))

	mail := &countingMailer{sent: map[string]int{}}
	svc = svc.WithMailer(mail, "https://console.example.test").WithSignUp(store, store, store).WithTrials(store)
	_, err = svc.ProvisionPrincipal(ctx, application.SystemActor(), p.Tenant.ID, "bob@trial.example", "Bob",
		"correct horse battery", "TENANT_ADMIN")
	require.NoError(t, err)
	conn, err := pgx.Connect(ctx, integrationDatabaseURL(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return &liveTrial{svc: svc, store: store, mail: mail, conn: conn, tenant: p.Tenant.ID, admin: "ana@trial.example"}
}

// exec runs one statement under the trial tenant's RLS.
func (l *liveTrial) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	tx, err := l.conn.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", l.tenant.String())
	require.NoError(t, err)
	_, err = tx.Exec(ctx, sql, args...)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(ctx))
}

func (l *liveTrial) query(t *testing.T, sql string, dest ...any) {
	t.Helper()
	ctx := context.Background()
	tx, err := l.conn.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", l.tenant.String())
	require.NoError(t, err)
	require.NoError(t, tx.QueryRow(ctx, sql, l.tenant.String()).Scan(dest...))
}

func (l *liveTrial) audits(t *testing.T, action string) int {
	t.Helper()
	var n int
	l.query(t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND action = '`+action+`' AND actor_type = 'system'`, &n)
	return n
}

func (l *liveTrial) tenantStatus(t *testing.T) string {
	t.Helper()
	var s string
	l.query(t, `SELECT status FROM tenants WHERE id = $1`, &s)
	return s
}

func TestTrialSweep_TwoSweepersSendOneReminder(t *testing.T) {
	l := newLiveTrial(t)
	l.exec(t, `UPDATE tenant_trials SET ends_at = NOW() + INTERVAL '2 days'`)
	other := l.svc.WithClock(time.Now) // a second instance: same database, its own service

	var wg sync.WaitGroup
	for _, s := range []*application.Service{l.svc, other, l.svc, other} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.SweepTrials(context.Background())
			assert.NoError(t, err)
		}()
	}
	wg.Wait()
	assert.Equal(t, 1, l.mail.count(l.admin), "one reminder, whatever the number of sweepers")
	assert.Equal(t, 1, l.mail.count("bob@trial.example"), "each administrator once")
	assert.Equal(t, 1, l.audits(t, application.ActionTrialRemind))
	assert.Equal(t, "ACTIVE", l.tenantStatus(t))
}

func TestTrialSweep_OneBouncingAdministratorDoesNotResend(t *testing.T) {
	l := newLiveTrial(t)
	l.exec(t, `UPDATE tenant_trials SET ends_at = NOW() + INTERVAL '2 days'`)
	l.mail.bounce = "bob@trial.example"
	for range 2 {
		_, err := l.svc.SweepTrials(context.Background())
		require.NoError(t, err)
	}
	assert.Equal(t, 1, l.mail.count(l.admin), "the other administrator gets one reminder, not one per sweep")
	assert.Equal(t, 1, l.audits(t, application.ActionTrialRemind))
	var reminded bool
	l.query(t, `SELECT reminded_at IS NOT NULL FROM tenant_trials WHERE tenant_id = $1`, &reminded)
	assert.True(t, reminded)
}

func TestTrialSweep_ExpirySuspendsAuditsAndKeepsActiveCall(t *testing.T) {
	l := newLiveTrial(t)
	l.exec(t, `UPDATE tenant_trials SET started_at = NOW() - INTERVAL '14 days', ends_at = NOW() - INTERVAL '1 minute',
		reminded_at = NOW() - INTERVAL '3 days'`)
	// A call in progress, as the I harness records one: answered, not ended.
	l.exec(t, `INSERT INTO calls (id, tenant_id, direction, state, source_number, dest_number, started_at, answered_at)
		VALUES (gen_random_uuid(), $1, 'INBOUND', 'Answered', '+237600000001', '1000', NOW() - INTERVAL '5 minutes',
		        NOW() - INTERVAL '4 minutes')`, l.tenant.String())

	res, err := l.svc.SweepTrials(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, res.Expired)
	assert.Equal(t, "SUSPENDED", l.tenantStatus(t))
	var state string
	var notified bool
	l.query(t, `SELECT state, expiry_notified_at IS NOT NULL FROM tenant_trials WHERE tenant_id = $1`, &state, &notified)
	assert.Equal(t, "EXPIRED", state)
	assert.True(t, notified)
	assert.Equal(t, 1, l.audits(t, application.ActionTrialExpire), "audited as the system")
	assert.Equal(t, 1, l.mail.count(l.admin), "the expiry mail")

	var live int
	l.query(t, `SELECT count(*) FROM calls WHERE tenant_id = $1 AND state = 'Answered' AND ended_at IS NULL`, &live)
	assert.Equal(t, 1, live, "suspension leaves an active call running (AC-01.7)")

	// Signing in now answers TRIAL_ENDED with the operator's contact.
	_, err = l.svc.SignIn(context.Background(), "bob@trial.example", "correct horse battery")
	var refused *application.SignUpRefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, application.SignUpTrialEnded, refused.Reason)
	assert.Equal(t, "sales@operator.example", refused.OperatorContact)
	var trialEnded int
	l.query(t, `SELECT count(*) FROM auth_events e JOIN users u ON u.id = e.user_id
		WHERE $1::text <> '' AND u.email = 'bob@trial.example' AND e.kind = 'sign_in.trial_ended'`, &trialEnded)
	assert.Equal(t, 1, trialEnded, "the refusal is in the authentication history")

	// A second sweep does nothing more.
	res, err = l.svc.SweepTrials(context.Background())
	require.NoError(t, err)
	assert.Zero(t, res.Expired)
	assert.Equal(t, 1, l.mail.count(l.admin))
}

func TestTrialSweep_PurgeDueAfterThirtyDays(t *testing.T) {
	l := newLiveTrial(t)
	l.exec(t, `UPDATE tenant_trials SET state = 'EXPIRED', started_at = NOW() - INTERVAL '50 days',
		ends_at = NOW() - INTERVAL '31 days', expired_at = NOW() - INTERVAL '30 days 1 minute'`)
	res, err := l.svc.SweepTrials(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, res.PurgeDue)
	var state string
	l.query(t, `SELECT state FROM tenant_trials WHERE tenant_id = $1`, &state)
	assert.Equal(t, "PURGE_DUE", state)
	assert.Equal(t, 1, l.audits(t, application.ActionTrialPurgeDue))
	var principals int
	l.query(t, `SELECT count(*) FROM principals WHERE tenant_id = $1`, &principals)
	assert.Equal(t, 2, principals, "marking deletes nothing")
}

func TestTrialSweep_DeletesOldThrottleWindows(t *testing.T) {
	l := newLiveTrial(t)
	ctx := context.Background()
	_, err := l.conn.Exec(ctx, `INSERT INTO signup_throttle (key_digest, bucket, window_start, count) VALUES
		($1, 'begin_h', NOW() - INTERVAL '3 days', 1), ($2, 'begin_h', NOW() - INTERVAL '1 day', 1)`, sha("old"), sha("new"))
	require.NoError(t, err)
	res, err := l.svc.SweepTrials(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), res.ThrottleDeleted)
	var keys []string
	rows, err := l.conn.Query(ctx, `SELECT key_digest FROM signup_throttle`)
	require.NoError(t, err)
	keys, err = pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	assert.Equal(t, []string{sha("new")}, keys)
}

func TestTrialOperations_Postgres(t *testing.T) {
	l := newLiveTrial(t)
	ctx := context.Background()
	admin := application.Actor{ID: [16]byte{1}, Type: domain.ActorPrincipal}
	by := domain.NewUserID()
	rec, err := l.svc.GetTrial(ctx, l.tenant)
	require.NoError(t, err)

	rec, err = l.svc.ApproveTrialOutbound(ctx, application.TrialRequest{Actor: admin, By: by, Tenant: l.tenant, IfVersion: rec.Version})
	require.NoError(t, err)
	assert.True(t, rec.OutboundApproved)
	require.NotNil(t, rec.OutboundApprovedBy)
	assert.Equal(t, by, *rec.OutboundApprovedBy)
	again, err := l.svc.ApproveTrialOutbound(ctx, application.TrialRequest{Actor: admin, By: by, Tenant: l.tenant, IfVersion: rec.Version})
	require.NoError(t, err)
	assert.Equal(t, rec.Version, again.Version)

	_, err = l.svc.EndTrial(ctx, application.TrialRequest{Actor: admin, Tenant: l.tenant, IfVersion: rec.Version - 1})
	require.ErrorIs(t, err, ports.ErrStale)
	rec, err = l.svc.EndTrial(ctx, application.TrialRequest{Actor: admin, Tenant: l.tenant, IfVersion: rec.Version})
	require.NoError(t, err)
	assert.Equal(t, "SUSPENDED", l.tenantStatus(t))
	rec, err = l.svc.ExtendTrial(ctx, application.TrialRequest{Actor: admin, Tenant: l.tenant, IfVersion: rec.Version, Days: 7})
	require.NoError(t, err)
	assert.Equal(t, domain.TrialActive, rec.State)
	assert.Equal(t, "ACTIVE", l.tenantStatus(t))
	rec, err = l.svc.ConvertTrial(ctx, application.TrialRequest{Actor: admin, By: by, Tenant: l.tenant, IfVersion: rec.Version})
	require.NoError(t, err)
	assert.Equal(t, domain.TrialConverted, rec.State)
	assert.Nil(t, rec.MaxExtensions)

	var n int
	l.query(t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND action LIKE 'tenant.trial.%' AND actor_type = 'principal'`, &n)
	assert.Equal(t, 4, n, "approve (once), end, extend, convert")
}
