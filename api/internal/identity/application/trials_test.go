package application_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/identity/application"
	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/memstore"
	"atsap-api/internal/identity/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// fakeTrials is an in-memory ports.TrialStore that applies changes the
// way the Postgres store does: under one lock, version bumped, the
// tenant status and the audit entry recorded with the row.
type fakeTrials struct {
	mu       sync.Mutex
	rows     map[shareddomain.TenantID]ports.TrialRecord
	audits   []domain.AuditEntry
	statuses []domain.TenantStatus
	ended    bool
	cutoff   time.Time
	listErr  error
}

func newFakeTrials() *fakeTrials {
	return &fakeTrials{rows: map[shareddomain.TenantID]ports.TrialRecord{}}
}

func (f *fakeTrials) put(tenant shareddomain.TenantID, t domain.TrialLifecycle) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[tenant] = ports.TrialRecord{Tenant: tenant, Version: 1, TrialLifecycle: t}
}

func (f *fakeTrials) row(tenant shareddomain.TenantID) ports.TrialRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rows[tenant]
}

func (f *fakeTrials) TrialCandidates(_ context.Context, _ time.Time) ([]ports.TrialCandidate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ports.TrialCandidate
	for id, r := range f.rows {
		out = append(out, ports.TrialCandidate{Tenant: id, State: r.State})
	}
	return out, nil
}

func (f *fakeTrials) GetTrial(_ context.Context, tenant shareddomain.TenantID) (ports.TrialRecord, error) {
	r, ok := f.rows[tenant]
	if !ok {
		return ports.TrialRecord{}, ports.ErrNotFound
	}
	return r, nil
}

func (f *fakeTrials) UpdateTrial(_ context.Context, tenant shareddomain.TenantID, fn func(ports.TrialRecord) (*ports.TrialChange, error)) (ports.TrialRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, ok := f.rows[tenant]
	if !ok {
		return ports.TrialRecord{}, ports.ErrNotFound
	}
	ch, err := fn(cur)
	if err != nil || ch == nil {
		return cur, err
	}
	cur.TrialLifecycle, cur.Version = ch.Next, cur.Version+1
	f.rows[tenant] = cur
	if ch.TenantStatus != "" {
		f.statuses = append(f.statuses, ch.TenantStatus)
	}
	if ch.Audit != nil {
		f.audits = append(f.audits, *ch.Audit)
	}
	return cur, nil
}

func (f *fakeTrials) TrialListings(_ context.Context, tenants ...shareddomain.TenantID) ([]ports.TrialListing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	want := map[shareddomain.TenantID]bool{}
	for _, t := range tenants {
		want[t] = true
	}
	var out []ports.TrialListing
	for id, r := range f.rows {
		if len(tenants) == 0 || want[id] {
			out = append(out, ports.TrialListing{TrialRecord: r, TenantName: "Co " + id.String()[:4], AdminEmail: "admin@" + id.String()[:4] + ".example"})
		}
	}
	return out, nil
}

func (f *fakeTrials) EndedTrialMember(context.Context, domain.UserID) (bool, error) {
	return f.ended, nil
}

func (f *fakeTrials) DeleteSignUpThrottleBefore(_ context.Context, cutoff time.Time) (int64, error) {
	f.cutoff = cutoff
	return 3, nil
}

type failingMailer struct{}

func (failingMailer) Send(context.Context, string, string, string) error {
	return errors.New("smtp down")
}

type observed struct {
	mu  sync.Mutex
	got []domain.TenantStatus
}

func (o *observed) TenantStatusChanged(_ context.Context, _ shareddomain.TenantID, s domain.TenantStatus) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.got = append(o.got, s)
	return nil
}

type trialRig struct {
	*acct
	trials *fakeTrials
	obs    *observed
	svc    *application.Service
}

func newTrialRig(t *testing.T) *trialRig {
	t.Helper()
	a := newAcct(t)
	a.member(t, a.tenant, "admin@acme.example", "correct horse battery", "TENANT_ADMIN")
	a.member(t, a.tenant, "agent@acme.example", "correct horse battery", "AGENT")
	su := memstore.NewSignUp(a.st)
	st, err := su.GetSignUpSettings(context.Background())
	require.NoError(t, err)
	st.OperatorContact = "sales@operator.example"
	su.SetSignUpSettings(st)
	r := &trialRig{acct: a, trials: newFakeTrials(), obs: &observed{}}
	r.svc = a.svc.WithSignUp(su, su, su).WithTrials(r.trials).WithTenantStatusObserver(r.obs)
	return r
}

func activeTrial(start, end time.Time) domain.TrialLifecycle {
	ext, calls := 5, 2
	return domain.TrialLifecycle{Trial: domain.Trial{State: domain.TrialActive, StartedAt: start, EndsAt: end,
		MaxExtensions: &ext, MaxConcurrentCalls: &calls}}
}

func (r *trialRig) mailsTo(addr string) int {
	n := 0
	for _, m := range r.mail.Sent {
		if m.To == addr {
			n++
		}
	}
	return n
}

func TestSweepTrials_NothingDue(t *testing.T) {
	r := newTrialRig(t)
	r.trials.put(r.tenant.ID, activeTrial(svcNow.Add(-24*time.Hour), svcNow.Add(4*24*time.Hour)))
	res, err := r.svc.SweepTrials(context.Background())
	require.NoError(t, err)
	assert.Equal(t, application.TrialSweepResult{ThrottleDeleted: 3}, res)
	assert.Empty(t, r.mail.Sent)
	assert.Empty(t, r.trials.audits)
	assert.Equal(t, svcNow.Add(-48*time.Hour), r.trials.cutoff, "throttle windows older than 2 days")
}

func TestSweepTrials_RemindsAdministratorsOnce(t *testing.T) {
	r := newTrialRig(t)
	r.trials.put(r.tenant.ID, activeTrial(svcNow.Add(-11*24*time.Hour), svcNow.Add(3*24*time.Hour-time.Minute)))
	for range 2 {
		_, err := r.svc.SweepTrials(context.Background())
		require.NoError(t, err)
	}
	assert.Equal(t, 1, r.mailsTo("admin@acme.example"))
	assert.Zero(t, r.mailsTo("agent@acme.example"), "only administrators are mailed")
	m, _ := r.mail.Last("admin@acme.example")
	assert.Equal(t, "Your AtsaPBX trial ends in 3 days", m.Subject)
	require.Len(t, r.trials.audits, 1)
	assert.Equal(t, application.ActionTrialRemind, r.trials.audits[0].Action)
	assert.Equal(t, domain.ActorSystem, r.trials.audits[0].ActorType)
	assert.NotNil(t, r.trials.row(r.tenant.ID).RemindedAt)
	assert.Empty(t, r.obs.got)
}

func TestSweepTrials_ReminderMailFailureRetries(t *testing.T) {
	r := newTrialRig(t)
	r.trials.put(r.tenant.ID, activeTrial(svcNow.Add(-11*24*time.Hour), svcNow.Add(2*24*time.Hour)))
	_, err := r.svc.WithMailer(failingMailer{}, "").SweepTrials(context.Background())
	require.Error(t, err)
	assert.Nil(t, r.trials.row(r.tenant.ID).RemindedAt, "rolled back, so the next sweep retries")
	assert.Empty(t, r.trials.audits)

	res, err := r.svc.SweepTrials(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, res.Reminded)
}

func TestSweepTrials_ExpirySuspendsAuditsAndMails(t *testing.T) {
	r := newTrialRig(t)
	r.trials.put(r.tenant.ID, activeTrial(svcNow.Add(-14*24*time.Hour), svcNow.Add(-time.Minute)))
	res, err := r.svc.SweepTrials(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, res.Expired)
	row := r.trials.row(r.tenant.ID)
	assert.Equal(t, domain.TrialExpired, row.State)
	assert.NotNil(t, row.ExpiryNotifiedAt)
	assert.Equal(t, []domain.TenantStatus{domain.TenantSuspended}, r.trials.statuses)
	assert.Equal(t, []domain.TenantStatus{domain.TenantSuspended}, r.obs.got, "pbx is told (design D7)")
	require.Len(t, r.trials.audits, 1)
	a := r.trials.audits[0]
	assert.Equal(t, application.ActionTrialExpire, a.Action)
	assert.Equal(t, domain.ActorSystem, a.ActorType)
	assert.Equal(t, "ACTIVE", a.BeforeState["tenant_status"])
	assert.Equal(t, "SUSPENDED", a.AfterState["tenant_status"])
	m, ok := r.mail.Last("admin@acme.example")
	require.True(t, ok)
	assert.Equal(t, "Your AtsaPBX trial has ended", m.Subject)
	assert.Contains(t, m.Body, "sales@operator.example")
}

func TestSweepTrials_ExpiryMailFailureStillSuspends(t *testing.T) {
	r := newTrialRig(t)
	r.trials.put(r.tenant.ID, activeTrial(svcNow.Add(-14*24*time.Hour), svcNow.Add(-time.Minute)))
	_, err := r.svc.WithMailer(failingMailer{}, "").SweepTrials(context.Background())
	require.NoError(t, err)
	row := r.trials.row(r.tenant.ID)
	assert.Equal(t, domain.TrialExpired, row.State)
	assert.Nil(t, row.ExpiryNotifiedAt, "the missed mail is recorded")
	assert.Contains(t, r.logs.String(), "trial expiry mail not sent")
}

func TestSweepTrials_PurgeDueAuditsOnly(t *testing.T) {
	r := newTrialRig(t)
	tr := activeTrial(svcNow.Add(-50*24*time.Hour), svcNow.Add(-31*24*time.Hour))
	expired := svcNow.Add(-30*24*time.Hour - time.Minute)
	tr.State, tr.ExpiredAt = domain.TrialExpired, &expired
	r.trials.put(r.tenant.ID, tr)
	res, err := r.svc.SweepTrials(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, res.PurgeDue)
	assert.Equal(t, domain.TrialPurgeDue, r.trials.row(r.tenant.ID).State)
	assert.Empty(t, r.mail.Sent)
	assert.Empty(t, r.trials.statuses, "already suspended")
	require.Len(t, r.trials.audits, 1)
	assert.Equal(t, application.ActionTrialPurgeDue, r.trials.audits[0].Action)
}

func TestTrialOperations(t *testing.T) {
	ctx := context.Background()
	admin := application.Actor{ID: [16]byte{9}, Type: domain.ActorPrincipal}
	by := domain.UserID{7}

	t.Run("approve twice audits once", func(t *testing.T) {
		r := newTrialRig(t)
		r.trials.put(r.tenant.ID, activeTrial(svcNow.Add(-time.Hour), svcNow.Add(time.Hour)))
		req := application.TrialRequest{Actor: admin, By: by, Tenant: r.tenant.ID, IfVersion: 1}
		rec, err := r.svc.ApproveTrialOutbound(ctx, req)
		require.NoError(t, err)
		assert.True(t, rec.OutboundApproved)
		assert.Equal(t, by, *rec.OutboundApprovedBy)
		req.IfVersion = rec.Version
		again, err := r.svc.ApproveTrialOutbound(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, rec.Version, again.Version, "no change")
		require.Len(t, r.trials.audits, 1)
		assert.Equal(t, application.ActionTrialApproveOutbound, r.trials.audits[0].Action)
		assert.Equal(t, domain.ActorPrincipal, r.trials.audits[0].ActorType)
		assert.Equal(t, false, r.trials.audits[0].BeforeState["outbound_approved"])
		assert.Equal(t, true, r.trials.audits[0].AfterState["outbound_approved"])
	})

	t.Run("stale etag", func(t *testing.T) {
		r := newTrialRig(t)
		r.trials.put(r.tenant.ID, activeTrial(svcNow.Add(-time.Hour), svcNow.Add(time.Hour)))
		_, err := r.svc.EndTrial(ctx, application.TrialRequest{Actor: admin, Tenant: r.tenant.ID, IfVersion: 7})
		require.ErrorIs(t, err, ports.ErrStale)
		assert.Empty(t, r.trials.audits)
	})

	t.Run("end then extend toggles the tenant", func(t *testing.T) {
		r := newTrialRig(t)
		r.trials.put(r.tenant.ID, activeTrial(svcNow.Add(-time.Hour), svcNow.Add(time.Hour)))
		rec, err := r.svc.EndTrial(ctx, application.TrialRequest{Actor: admin, Tenant: r.tenant.ID, IfVersion: 1})
		require.NoError(t, err)
		assert.Equal(t, domain.TrialExpired, rec.State)
		rec, err = r.svc.ExtendTrial(ctx, application.TrialRequest{Actor: admin, Tenant: r.tenant.ID, IfVersion: rec.Version, Days: 7})
		require.NoError(t, err)
		assert.Equal(t, domain.TrialActive, rec.State)
		assert.Equal(t, svcNow.Add(7*24*time.Hour), rec.EndsAt)
		assert.Equal(t, []domain.TenantStatus{domain.TenantSuspended, domain.TenantActive}, r.trials.statuses)
		assert.Equal(t, r.trials.statuses, r.obs.got)
		require.Len(t, r.trials.audits, 2)
		assert.Equal(t, application.ActionTrialEnd, r.trials.audits[0].Action)
		assert.Equal(t, application.ActionTrialExtend, r.trials.audits[1].Action)
	})

	t.Run("extend refusal and convert", func(t *testing.T) {
		r := newTrialRig(t)
		r.trials.put(r.tenant.ID, activeTrial(svcNow.Add(-time.Hour), svcNow.Add(time.Hour)))
		_, err := r.svc.ExtendTrial(ctx, application.TrialRequest{Actor: admin, Tenant: r.tenant.ID, IfVersion: 1, Days: 31})
		require.ErrorIs(t, err, domain.ErrTrialExtendOutOfRange)
		rec, err := r.svc.ConvertTrial(ctx, application.TrialRequest{Actor: admin, By: by, Tenant: r.tenant.ID, IfVersion: 1})
		require.NoError(t, err)
		assert.Equal(t, domain.TrialConverted, rec.State)
		assert.Nil(t, rec.MaxExtensions)
		assert.Empty(t, r.trials.statuses, "an active tenant stays active")
		_, err = r.svc.EndTrial(ctx, application.TrialRequest{Actor: admin, Tenant: r.tenant.ID, IfVersion: rec.Version})
		require.ErrorIs(t, err, domain.ErrTrialConverted)
	})

	t.Run("no trial", func(t *testing.T) {
		r := newTrialRig(t)
		_, err := r.svc.ConvertTrial(ctx, application.TrialRequest{Actor: admin, Tenant: r.tenant.ID, IfVersion: 1})
		require.ErrorIs(t, err, ports.ErrNotFound)
		_, err = r.svc.GetTrial(ctx, r.tenant.ID)
		require.ErrorIs(t, err, ports.ErrNotFound)
	})

	t.Run("unconfigured", func(t *testing.T) {
		a := newAcct(t)
		_, err := a.svc.EndTrial(ctx, application.TrialRequest{Tenant: a.tenant.ID})
		require.Error(t, err)
		_, err = a.svc.SweepTrials(ctx)
		require.Error(t, err)
		_, err = a.svc.GetTrial(ctx, a.tenant.ID)
		require.Error(t, err)
	})
}

func TestSignIn_EndedTrialAnswersTrialEnded(t *testing.T) {
	r := newTrialRig(t)
	r.member(t, r.tenant, "ana@acme.example", "correct horse battery", "TENANT_ADMIN")
	require.NoError(t, r.svc.SetTenantStatus(context.Background(), application.SystemActor(), r.tenant.ID, domain.TenantSuspended))
	assert.Equal(t, []domain.TenantStatus{domain.TenantSuspended}, r.obs.got, "SetTenantStatus tells pbx too")

	_, err := r.svc.SignIn(context.Background(), "ana@acme.example", "correct horse battery")
	require.ErrorIs(t, err, ports.ErrInvalidCredentials, "suspended, but not an ended trial")

	r.trials.ended = true
	_, err = r.svc.SignIn(context.Background(), "ana@acme.example", "correct horse battery")
	var refused *application.SignUpRefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, application.SignUpTrialEnded, refused.Reason)
	assert.Equal(t, "sales@operator.example", refused.OperatorContact)

	_, err = r.svc.SignIn(context.Background(), "ana@acme.example", "wrong password!!")
	require.ErrorIs(t, err, ports.ErrInvalidCredentials, "only after authentication")

	// The refusal is in the person's authentication history, once.
	u, err := r.st.GetUserByEmail(context.Background(), "ana@acme.example")
	require.NoError(t, err)
	events, err := r.st.ListAuthEvents(context.Background(), u.ID, 20)
	require.NoError(t, err)
	trialEnded := 0
	for _, e := range events {
		if e.Kind == domain.EventSignInTrialEnded {
			trialEnded++
		}
	}
	assert.Equal(t, 1, trialEnded, "one sign_in.trial_ended event for the one refusal")
}

// flakyObserver fails its first `failures` calls and records whether each
// call's context was already cancelled.
type flakyObserver struct {
	mu        sync.Mutex
	failures  int
	calls     int
	cancelled []bool
}

func (o *flakyObserver) TenantStatusChanged(ctx context.Context, _ shareddomain.TenantID, _ domain.TenantStatus) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.calls++
	o.cancelled = append(o.cancelled, ctx.Err() != nil)
	if o.calls <= o.failures {
		return errors.New("engine database unavailable")
	}
	return nil
}

func TestTenantStatusObserver_RetriedWithBackoffThenRecovers(t *testing.T) {
	a := newAcct(t)
	obs := &flakyObserver{failures: 2}
	var slept []time.Duration
	svc := a.svc.WithTenantStatusObserver(obs).
		WithObserverBackoff([]time.Duration{200 * time.Millisecond, time.Second}, &slept)

	// The caller has already gone: the projection is still repaired.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.NoError(t, svc.SetTenantStatus(ctx, application.SystemActor(), a.tenant.ID, domain.TenantSuspended))

	assert.Equal(t, 3, obs.calls, "two failures, then success")
	assert.Equal(t, []bool{false, false, false}, obs.cancelled, "observer calls outlive the request")
	assert.Equal(t, []time.Duration{200 * time.Millisecond, time.Second}, slept, "backoff between attempts")
	assert.Equal(t, 2, strings.Count(a.logs.String(), `"event":"tenant_status_observer_retry"`))
	assert.Contains(t, a.logs.String(), `"event":"tenant_status_observer_recovered"`)
	assert.NotContains(t, a.logs.String(), `"event":"tenant_status_observer_failed"`)
}

func TestTenantStatusObserver_GivesUpAfterBoundedAttemptsWithAnError(t *testing.T) {
	a := newAcct(t)
	obs := &flakyObserver{failures: 100}
	var slept []time.Duration
	svc := a.svc.WithTenantStatusObserver(obs).
		WithObserverBackoff([]time.Duration{200 * time.Millisecond, time.Second}, &slept)

	require.NoError(t, svc.SetTenantStatus(context.Background(), application.SystemActor(), a.tenant.ID, domain.TenantSuspended),
		"the status change stands; the observer failure is not the caller's")
	tenant, err := a.st.GetTenant(context.Background(), a.tenant.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.TenantSuspended, tenant.Status)

	assert.Equal(t, 3, obs.calls, "bounded: three attempts")
	assert.Len(t, slept, 2)
	assert.Equal(t, 1, strings.Count(a.logs.String(), `"event":"tenant_status_observer_failed"`))
	assert.Contains(t, a.logs.String(), `"level":"ERROR"`)
	assert.Contains(t, a.logs.String(), "pbx reconcile --fix", "the log names the repair")
}

// hangingObserver blocks until its context ends, like a hung engine
// database call.
type hangingObserver struct {
	mu    sync.Mutex
	calls int
}

func (o *hangingObserver) TenantStatusChanged(ctx context.Context, _ shareddomain.TenantID, _ domain.TenantStatus) error {
	o.mu.Lock()
	o.calls++
	o.mu.Unlock()
	<-ctx.Done()
	return ctx.Err()
}

func TestTenantStatusObserver_EachAttemptHasADeadline(t *testing.T) {
	a := newAcct(t)
	obs := &hangingObserver{}
	var slept []time.Duration
	svc := a.svc.WithTenantStatusObserver(obs).
		WithObserverBackoff([]time.Duration{time.Millisecond, time.Millisecond}, &slept).
		WithObserverAttemptTimeout(50 * time.Millisecond)

	done := make(chan error, 1)
	go func() {
		done <- svc.SetTenantStatus(context.Background(), application.SystemActor(), a.tenant.ID, domain.TenantSuspended)
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("a hung observer held the status change past every attempt deadline")
	}
	assert.Equal(t, 3, obs.calls, "every attempt timed out, then it gave up")
	assert.Contains(t, a.logs.String(), `"event":"tenant_status_observer_failed"`)
}

func TestListTrials_OrderFilterPageAndPurgeDueCount(t *testing.T) {
	r := newTrialRig(t)
	ids := make([]shareddomain.TenantID, 5)
	for i := range ids {
		ids[i] = shareddomain.NewTenantID()
	}
	r.trials.put(ids[0], activeTrial(svcNow, svcNow.Add(9*24*time.Hour)))
	r.trials.put(ids[1], activeTrial(svcNow, svcNow.Add(2*24*time.Hour)))
	expired := activeTrial(svcNow.Add(-20*24*time.Hour), svcNow.Add(-6*24*time.Hour))
	expired.State = domain.TrialExpired
	r.trials.put(ids[2], expired)
	purge := activeTrial(svcNow.Add(-60*24*time.Hour), svcNow.Add(-46*24*time.Hour))
	purge.State = domain.TrialPurgeDue
	r.trials.put(ids[3], purge)
	conv := activeTrial(svcNow.Add(-60*24*time.Hour), svcNow.Add(-50*24*time.Hour))
	conv.State, conv.MaxExtensions, conv.MaxConcurrentCalls = domain.TrialConverted, nil, nil
	r.trials.put(ids[4], conv)
	counts := map[shareddomain.TenantID]int{ids[0]: 4}
	svc := r.svc.WithExtensionCounter(ports.ExtensionCounterFunc(func(_ context.Context, t shareddomain.TenantID) (int, error) {
		return counts[t], nil
	}))
	ctx := context.Background()

	page, err := svc.ListTrials(ctx, application.TrialFilter{})
	require.NoError(t, err)
	require.Len(t, page.Trials, 5)
	got := make([]shareddomain.TenantID, len(page.Trials))
	for i, v := range page.Trials {
		got[i] = v.Tenant
	}
	assert.Equal(t, []shareddomain.TenantID{ids[3], ids[2], ids[1], ids[0], ids[4]}, got, "soonest end first, converted last")
	assert.Equal(t, 1, page.PurgeDueCount)
	assert.Equal(t, 4, page.Trials[3].ExtensionsUsed)
	assert.NotEmpty(t, page.Trials[0].TenantName)
	assert.NotEmpty(t, page.Trials[0].AdminEmail)

	page, err = svc.ListTrials(ctx, application.TrialFilter{State: domain.TrialActive, Limit: 1, Offset: 1})
	require.NoError(t, err)
	require.Len(t, page.Trials, 1)
	assert.Equal(t, ids[0], page.Trials[0].Tenant)
	assert.Equal(t, 1, page.PurgeDueCount, "the purge-due count ignores the filter")

	page, err = svc.ListTrials(ctx, application.TrialFilter{Offset: 10})
	require.NoError(t, err)
	assert.Empty(t, page.Trials)

	for _, f := range []application.TrialFilter{{Limit: 201}, {Limit: -1}, {Offset: -1}} {
		_, err = svc.ListTrials(ctx, f)
		require.ErrorIs(t, err, ports.ErrInvalidInput, "%+v", f)
	}

	v, err := svc.TrialViewOf(ctx, ids[0])
	require.NoError(t, err)
	assert.Equal(t, 4, v.ExtensionsUsed)
	_, err = svc.TrialViewOf(ctx, shareddomain.NewTenantID())
	require.ErrorIs(t, err, ports.ErrNotFound)
}

func TestListTrials_Failures(t *testing.T) {
	r := newTrialRig(t)
	ctx := context.Background()
	r.trials.put(r.tenant.ID, activeTrial(svcNow, svcNow.Add(24*time.Hour)))
	boom := errors.New("count failed")
	failing := r.svc.WithExtensionCounter(ports.ExtensionCounterFunc(func(context.Context, shareddomain.TenantID) (int, error) {
		return 0, boom
	}))
	_, err := failing.ListTrials(ctx, application.TrialFilter{})
	require.ErrorIs(t, err, boom)
	_, err = failing.TrialViewOf(ctx, r.tenant.ID)
	require.ErrorIs(t, err, boom)

	r.trials.listErr = errors.New("db down")
	_, err = r.svc.ListTrials(ctx, application.TrialFilter{})
	require.Error(t, err)
	_, err = r.svc.TrialViewOf(ctx, r.tenant.ID)
	require.Error(t, err)

	bare := r.acct.svc
	_, err = bare.ListTrials(ctx, application.TrialFilter{})
	require.Error(t, err, "no trial store configured")
	_, err = bare.TrialViewOf(ctx, r.tenant.ID)
	require.Error(t, err)
}
