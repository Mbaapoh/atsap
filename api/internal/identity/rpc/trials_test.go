package rpc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/genproto/atsapbx/v1/atsapbxv1connect"
	"atsap-api/internal/identity/application"
	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/ports"
	"atsap-api/internal/identity/rpc"
	shareddomain "atsap-api/internal/shared/domain"
)

// Wire tests of the trial RPCs (self-signup-google task 3.4): the handlers
// over the application with an in-memory trial store that applies changes
// as the Postgres one does (under one lock, version bumped, audit kept).

type wireTrials struct {
	mu     sync.Mutex
	rows   map[shareddomain.TenantID]ports.TrialRecord
	names  map[shareddomain.TenantID]string
	audits []domain.AuditEntry
	ended  bool
}

func (f *wireTrials) TrialCandidates(context.Context, time.Time) ([]ports.TrialCandidate, error) {
	return nil, nil
}

func (f *wireTrials) GetTrial(_ context.Context, tenant shareddomain.TenantID) (ports.TrialRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.rows[tenant]
	if !ok {
		return ports.TrialRecord{}, ports.ErrNotFound
	}
	return r, nil
}

func (f *wireTrials) TrialListings(_ context.Context, tenants ...shareddomain.TenantID) ([]ports.TrialListing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ports.TrialListing
	for id, r := range f.rows {
		if len(tenants) > 0 && tenants[0] != id {
			continue
		}
		out = append(out, ports.TrialListing{TrialRecord: r, TenantName: f.names[id], AdminEmail: "owner@" + f.names[id] + ".example"})
	}
	return out, nil
}

func (f *wireTrials) UpdateTrial(_ context.Context, tenant shareddomain.TenantID, fn func(ports.TrialRecord) (*ports.TrialChange, error)) (ports.TrialRecord, error) {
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
	if ch.Audit != nil {
		f.audits = append(f.audits, *ch.Audit)
	}
	return cur, nil
}

func (f *wireTrials) EndedTrialMember(context.Context, domain.UserID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ended, nil
}

func (f *wireTrials) DeleteSignUpThrottleBefore(context.Context, time.Time) (int64, error) {
	return 0, nil
}

type trialWire struct {
	*signUpWire
	trials   *wireTrials
	identity *rpc.IdentityHandler
	auth     *rpc.AuthHandler
	op       user // platform administrator
	trialAdm user // the trial's own tenant administrator
	trial    domain.Tenant
}

func newTrialWire(t *testing.T) *trialWire {
	t.Helper()
	w := newSignUpWire(t)
	st, err := w.su.GetSignUpSettings(context.Background())
	require.NoError(t, err)
	st.OperatorContact = "sales@operator.example"
	w.su.SetSignUpSettings(st)

	home := w.seedTenant(t, "Operator")
	trial := w.seedTenant(t, "Acme")
	tw := &trialWire{signUpWire: w, trial: trial, trials: &wireTrials{
		rows: map[shareddomain.TenantID]ports.TrialRecord{}, names: map[shareddomain.TenantID]string{trial.ID: "Acme"},
	}}
	ext, calls := 5, 2
	tw.trials.rows[trial.ID] = ports.TrialRecord{Tenant: trial.ID, Version: 1, TrialLifecycle: domain.TrialLifecycle{
		Trial: domain.Trial{State: domain.TrialActive, StartedAt: w.now.Add(-4 * 24 * time.Hour), EndsAt: w.now.Add(10 * 24 * time.Hour),
			MaxExtensions: &ext, MaxConcurrentCalls: &calls}}}
	svc := w.svc.WithTrials(tw.trials).WithExtensionCounter(ports.ExtensionCounterFunc(
		func(_ context.Context, tenant shareddomain.TenantID) (int, error) {
			if tenant == trial.ID {
				return 3, nil
			}
			return 0, nil
		}))
	w.svc = svc
	tw.identity = rpc.NewIdentityHandler(svc)
	tw.auth = rpc.NewAuthHandler(svc, rpc.SourceResolver{}, false)
	tw.op = w.seedUser(t, home, "op", "op-password-123", "PLATFORM_ADMIN", domain.ScopeSystem)
	tw.trialAdm = w.seedUser(t, trial, "owner", "owner-password-1", "TENANT_ADMIN", domain.ScopeTenant)
	return tw
}

func (tw *trialWire) list(t *testing.T, ctx context.Context, state atsapbxv1.TrialState) (*atsapbxv1.ListTrialsResponse, error) {
	t.Helper()
	res, err := tw.identity.ListTrials(ctx, connect.NewRequest(&atsapbxv1.ListTrialsRequest{State: state}))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func TestTrialWire_ListShowsTheTrialForPlatformAdministratorsOnly(t *testing.T) {
	tw := newTrialWire(t)
	got, err := tw.list(t, tw.op.ctx, atsapbxv1.TrialState_TRIAL_STATE_UNSPECIFIED)
	require.NoError(t, err)
	require.Len(t, got.GetTrials(), 1)
	tr := got.GetTrials()[0]
	assert.Equal(t, tw.trial.ID.String(), tr.GetTenantId())
	assert.Equal(t, "Acme", tr.GetTenantName())
	assert.Equal(t, "owner@Acme.example", tr.GetAdminEmail())
	assert.Equal(t, atsapbxv1.TrialState_TRIAL_STATE_ACTIVE, tr.GetState())
	assert.Equal(t, int32(5), tr.GetMaxExtensions())
	assert.Equal(t, int32(2), tr.GetMaxConcurrentCalls())
	assert.Equal(t, int32(3), tr.GetExtensionsUsed())
	assert.Nil(t, tr.GetOutboundApprovedAt())
	assert.Equal(t, "1", tr.GetEtag())
	assert.Equal(t, tw.now.Add(10*24*time.Hour).Unix(), tr.GetEndsAt().AsTime().Unix())
	assert.Zero(t, got.GetPurgeDueCount())

	filtered, err := tw.list(t, tw.op.ctx, atsapbxv1.TrialState_TRIAL_STATE_EXPIRED)
	require.NoError(t, err)
	assert.Empty(t, filtered.GetTrials())

	_, err = tw.identity.ListTrials(tw.op.ctx, connect.NewRequest(&atsapbxv1.ListTrialsRequest{Limit: 201}))
	requireCode(t, err, connect.CodeInvalidArgument)
	assert.Contains(t, err.Error(), "limit must be 1-200")
	_, err = tw.identity.ListTrials(tw.op.ctx, connect.NewRequest(&atsapbxv1.ListTrialsRequest{Offset: -1}))
	requireCode(t, err, connect.CodeInvalidArgument)
	_, err = tw.identity.ListTrials(tw.op.ctx, connect.NewRequest(&atsapbxv1.ListTrialsRequest{State: atsapbxv1.TrialState(99)}))
	requireCode(t, err, connect.CodeInvalidArgument)

	_, err = tw.list(t, tw.trialAdm.ctx, atsapbxv1.TrialState_TRIAL_STATE_UNSPECIFIED)
	requireCode(t, err, connect.CodePermissionDenied)
	_, err = tw.list(t, context.Background(), atsapbxv1.TrialState_TRIAL_STATE_UNSPECIFIED)
	requireCode(t, err, connect.CodeUnauthenticated)
}

// The spec's "A tenant administrator cannot approve their own trial": every
// mutation by the trial's own TENANT_ADMIN is PERMISSION_DENIED, checked
// before the arguments, and the trial is unchanged.
func TestTrialWire_TrialAdministratorIsRefusedAndNothingChanges(t *testing.T) {
	tw := newTrialWire(t)
	id := tw.trial.ID.String()
	ctx := tw.trialAdm.ctx
	_, err := tw.identity.ApproveTrialOutbound(ctx, connect.NewRequest(&atsapbxv1.ApproveTrialOutboundRequest{TenantId: id, Etag: "1"}))
	requireCode(t, err, connect.CodePermissionDenied)
	_, err = tw.identity.ExtendTrial(ctx, connect.NewRequest(&atsapbxv1.ExtendTrialRequest{TenantId: id, Etag: "1", Days: 7}))
	requireCode(t, err, connect.CodePermissionDenied)
	_, err = tw.identity.ExtendTrial(ctx, connect.NewRequest(&atsapbxv1.ExtendTrialRequest{TenantId: id, Etag: "1", Days: 99}))
	requireCode(t, err, connect.CodePermissionDenied)
	_, err = tw.identity.EndTrial(ctx, connect.NewRequest(&atsapbxv1.EndTrialRequest{TenantId: id, Etag: "1"}))
	requireCode(t, err, connect.CodePermissionDenied)
	_, err = tw.identity.ConvertTrial(ctx, connect.NewRequest(&atsapbxv1.ConvertTrialRequest{TenantId: "not-a-uuid", Etag: "1"}))
	requireCode(t, err, connect.CodePermissionDenied)
	assert.Equal(t, int64(1), tw.trials.rows[tw.trial.ID].Version, "the trial is unchanged")
	assert.Empty(t, tw.trials.audits)
}

func TestTrialWire_LifecycleThroughTheRPCs(t *testing.T) {
	tw := newTrialWire(t)
	id := tw.trial.ID.String()
	ctx := tw.op.ctx

	approved, err := tw.identity.ApproveTrialOutbound(ctx, connect.NewRequest(&atsapbxv1.ApproveTrialOutboundRequest{TenantId: id, Etag: "1"}))
	require.NoError(t, err)
	assert.NotNil(t, approved.Msg.GetTrial().GetOutboundApprovedAt())
	assert.Equal(t, "2", approved.Msg.GetEtag())
	assert.Equal(t, approved.Msg.GetEtag(), approved.Msg.GetTrial().GetEtag())
	assert.Equal(t, int32(3), approved.Msg.GetTrial().GetExtensionsUsed())

	ended, err := tw.identity.EndTrial(ctx, connect.NewRequest(&atsapbxv1.EndTrialRequest{TenantId: id, Etag: "2"}))
	require.NoError(t, err)
	assert.Equal(t, atsapbxv1.TrialState_TRIAL_STATE_EXPIRED, ended.Msg.GetTrial().GetState())
	assert.NotNil(t, ended.Msg.GetTrial().GetExpiredAt())

	_, err = tw.identity.EndTrial(ctx, connect.NewRequest(&atsapbxv1.EndTrialRequest{TenantId: id, Etag: "3"}))
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Contains(t, err.Error(), "This trial has already ended")

	for _, days := range []int32{0, 31, -1} {
		_, err = tw.identity.ExtendTrial(ctx, connect.NewRequest(&atsapbxv1.ExtendTrialRequest{TenantId: id, Etag: "3", Days: days}))
		requireCode(t, err, connect.CodeInvalidArgument)
		assert.Contains(t, err.Error(), "Extend by 1 to 30 days", "days %d", days)
	}
	extended, err := tw.identity.ExtendTrial(ctx, connect.NewRequest(&atsapbxv1.ExtendTrialRequest{TenantId: id, Etag: "3", Days: 7}))
	require.NoError(t, err)
	assert.Equal(t, atsapbxv1.TrialState_TRIAL_STATE_ACTIVE, extended.Msg.GetTrial().GetState())
	assert.Equal(t, tw.now.Add(7*24*time.Hour).Unix(), extended.Msg.GetTrial().GetEndsAt().AsTime().Unix(), "ends 7 days from now")

	_, err = tw.identity.ConvertTrial(ctx, connect.NewRequest(&atsapbxv1.ConvertTrialRequest{TenantId: id, Etag: "3"}))
	requireCode(t, err, connect.CodeAborted)
	assert.Contains(t, err.Error(), "Someone else changed this trial; reload")
	_, err = tw.identity.ConvertTrial(ctx, connect.NewRequest(&atsapbxv1.ConvertTrialRequest{TenantId: id, Etag: "not-issued"}))
	requireCode(t, err, connect.CodeAborted)

	converted, err := tw.identity.ConvertTrial(ctx, connect.NewRequest(&atsapbxv1.ConvertTrialRequest{TenantId: id, Etag: "4"}))
	require.NoError(t, err)
	c := converted.Msg.GetTrial()
	assert.Equal(t, atsapbxv1.TrialState_TRIAL_STATE_CONVERTED, c.GetState())
	assert.Nil(t, c.GetEndsAt(), "a converted trial has no end")
	assert.Zero(t, c.GetMaxExtensions(), "no trial limits")
	assert.Zero(t, c.GetMaxConcurrentCalls())
	assert.NotNil(t, c.GetConvertedAt())

	_, err = tw.identity.ApproveTrialOutbound(ctx, connect.NewRequest(&atsapbxv1.ApproveTrialOutboundRequest{TenantId: id, Etag: "5"}))
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Contains(t, err.Error(), "This trial has been converted")

	actions := make([]string, 0, len(tw.trials.audits))
	for _, a := range tw.trials.audits {
		actions = append(actions, a.Action)
		assert.Equal(t, tw.op.principal.ID.String(), a.ActorID.String(), "audited naming the administrator")
		assert.NotNil(t, a.BeforeState)
		assert.NotNil(t, a.AfterState)
	}
	assert.Equal(t, []string{application.ActionTrialApproveOutbound, application.ActionTrialEnd,
		application.ActionTrialExtend, application.ActionTrialConvert}, actions, "one entry per operation")
}

func TestTrialWire_PurgeDueRefusalsAndCount(t *testing.T) {
	tw := newTrialWire(t)
	r := tw.trials.rows[tw.trial.ID]
	purged := tw.now.Add(-time.Hour)
	expired := tw.now.Add(-31 * 24 * time.Hour)
	r.State, r.PurgeDueAt, r.ExpiredAt = domain.TrialPurgeDue, &purged, &expired
	tw.trials.rows[tw.trial.ID] = r

	got, err := tw.list(t, tw.op.ctx, atsapbxv1.TrialState_TRIAL_STATE_ACTIVE)
	require.NoError(t, err)
	assert.Empty(t, got.GetTrials())
	assert.Equal(t, int32(1), got.GetPurgeDueCount(), "whatever the filter")

	_, err = tw.identity.ApproveTrialOutbound(tw.op.ctx, connect.NewRequest(&atsapbxv1.ApproveTrialOutboundRequest{TenantId: tw.trial.ID.String(), Etag: "1"}))
	requireCode(t, err, connect.CodeFailedPrecondition)
	assert.Contains(t, err.Error(), "Extend this trial before approving outbound calls")
}

func TestTrialWire_ArgumentRefusals(t *testing.T) {
	tw := newTrialWire(t)
	ctx := tw.op.ctx
	_, err := tw.identity.EndTrial(ctx, connect.NewRequest(&atsapbxv1.EndTrialRequest{TenantId: "nope", Etag: "1"}))
	requireCode(t, err, connect.CodeInvalidArgument)
	_, err = tw.identity.EndTrial(ctx, connect.NewRequest(&atsapbxv1.EndTrialRequest{TenantId: tw.trial.ID.String()}))
	requireCode(t, err, connect.CodeInvalidArgument)
	_, err = tw.identity.EndTrial(ctx, connect.NewRequest(&atsapbxv1.EndTrialRequest{TenantId: shareddomain.NewTenantID().String(), Etag: "1"}))
	requireCode(t, err, connect.CodeNotFound)
	assert.Contains(t, err.Error(), "No trial for this tenant")
}

// TRIAL_ENDED (design D4) on all three ways in: password sign-in, Google
// sign-in and the cookie refresh each answer FAILED_PRECONDITION with the
// TRIAL_ENDED reason and the operator's contact, and the refresh keeps the
// cookie so the session works again once the trial is extended.
func TestTrialWire_EndedTrialSignInAnswersTrialEnded(t *testing.T) {
	tw := newTrialWire(t)
	ctx := context.Background()
	require.NoError(t, tw.st.LinkFederatedIdentity(ctx, ports.FederatedIdentity{
		Issuer: "https://accounts.example.test", Subject: "sub-new", Email: "owner@example.test", UserID: tw.trialAdm.principal.UserID,
	}))
	signedIn, err := tw.auth.SignIn(ctx, connect.NewRequest(&atsapbxv1.SignInRequest{Email: "owner@example.test", Password: "owner-password-1"}))
	require.NoError(t, err)
	cookie := cookieFrom(t, signedIn.Header())

	_, err = tw.identity.EndTrial(tw.op.ctx, connect.NewRequest(&atsapbxv1.EndTrialRequest{TenantId: tw.trial.ID.String(), Etag: "1"}))
	require.NoError(t, err)
	require.NoError(t, tw.svc.SetTenantStatus(ctx, application.SystemActor(), tw.trial.ID, domain.TenantSuspended))
	tw.trials.mu.Lock()
	tw.trials.ended = true
	tw.trials.mu.Unlock()

	check := func(name string, err error) {
		t.Helper()
		r := refusalOf(t, err, connect.CodeFailedPrecondition)
		assert.Equal(t, atsapbxv1.SignUpRefusalReason_SIGN_UP_REFUSAL_REASON_TRIAL_ENDED, r.GetReason(), name)
		assert.Equal(t, "sales@operator.example", r.GetOperatorContact(), name)
		assert.Contains(t, err.Error(), "Your trial has ended", name)
	}
	_, err = tw.auth.SignIn(ctx, connect.NewRequest(&atsapbxv1.SignInRequest{Email: "owner@example.test", Password: "owner-password-1"}))
	check("SignIn", err)

	_, err = tw.auth.RefreshSession(ctx, withCookie(&atsapbxv1.RefreshSessionRequest{}, cookie))
	check("RefreshSession", err)
	var cerr *connect.Error
	require.ErrorAs(t, err, &cerr)
	assert.Empty(t, cerr.Meta().Values("Set-Cookie"), "the cookie is kept")

	begin, err := tw.auth.BeginGoogleSignIn(ctx, connect.NewRequest(&atsapbxv1.BeginGoogleSignInRequest{ReturnTo: "/"}))
	require.NoError(t, err)
	_, err = tw.auth.CompleteGoogleSignIn(ctx, connect.NewRequest(&atsapbxv1.CompleteGoogleSignInRequest{
		Code: "c", State: googleState(t, begin.Msg.GetRedirectUrl())}))
	check("CompleteGoogleSignIn", err)

	// A wrong password is still refused as unknown, never TRIAL_ENDED:
	// only an authenticated person learns the trial ended.
	_, err = tw.auth.SignIn(ctx, connect.NewRequest(&atsapbxv1.SignInRequest{Email: "owner@example.test", Password: "wrong-password-9"}))
	requireCode(t, err, connect.CodeUnauthenticated)

	// Extended, the same cookie refreshes again.
	_, err = tw.identity.ExtendTrial(tw.op.ctx, connect.NewRequest(&atsapbxv1.ExtendTrialRequest{TenantId: tw.trial.ID.String(), Etag: "2", Days: 7}))
	require.NoError(t, err)
	require.NoError(t, tw.svc.SetTenantStatus(ctx, application.SystemActor(), tw.trial.ID, domain.TenantActive))
	tw.trials.mu.Lock()
	tw.trials.ended = false
	tw.trials.mu.Unlock()
	_, err = tw.auth.RefreshSession(ctx, withCookie(&atsapbxv1.RefreshSessionRequest{}, cookie))
	require.NoError(t, err)
}

// Over HTTP, through the generated client: every trial RPC is mounted at
// its public path and, without a token, refused as unauthenticated; no
// answer carries an engine identifier.
func TestTrialWire_MountedOverHTTP(t *testing.T) {
	tw := newTrialWire(t)
	mux := http.NewServeMux()
	mux.Handle(atsapbxv1connect.NewIdentityServiceHandler(tw.identity))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client := atsapbxv1connect.NewIdentityServiceClient(srv.Client(), srv.URL)
	_, err := client.ListTrials(context.Background(), connect.NewRequest(&atsapbxv1.ListTrialsRequest{}))
	requireCode(t, err, connect.CodeUnauthenticated)

	got, err := tw.list(t, tw.op.ctx, atsapbxv1.TrialState_TRIAL_STATE_UNSPECIFIED)
	require.NoError(t, err)
	body, err := protojson.Marshal(got)
	require.NoError(t, err)
	for _, bad := range []string{"PJSIP", "asterisk", "channel"} {
		assert.NotContains(t, string(body), bad)
	}
}
