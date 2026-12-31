//go:build integration

package application_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identitydomain "atsap-api/internal/identity/domain"
	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/acl/asterisk"
	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// fakeCalls stands in for telephony-core: it records every origination
// and keeps an outcome per call that a test can move along. Placement is
// pbx-core's logic; telephony's is proven by its own suites and by the
// e2e tier, where the real one runs.
type fakeCalls struct {
	mu        sync.Mutex
	initiated []telephonyports.InitiateCallCommand
	outcomes  map[shareddomain.CallID]ports.CallOutcome
	hangups   []shareddomain.CallID
	failNext  error
	screenOut string // non-empty: the next call is refused by Screening with this reason
}

func newFakeCalls() *fakeCalls {
	return &fakeCalls{outcomes: map[shareddomain.CallID]ports.CallOutcome{}}
}

func (f *fakeCalls) InitiateCall(_ context.Context, cmd telephonyports.InitiateCallCommand) (shareddomain.CallID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failNext != nil {
		err := f.failNext
		f.failNext = nil
		return shareddomain.CallID{}, err
	}
	f.initiated = append(f.initiated, cmd)
	id := shareddomain.NewCallID()
	out := ports.CallOutcome{StartedAt: time.Now().UTC()}
	if f.screenOut != "" {
		out.Ended, out.Reason, f.screenOut = true, f.screenOut, ""
	}
	f.outcomes[id] = out
	return id, nil
}

func (f *fakeCalls) HangupCall(_ context.Context, id shareddomain.CallID, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hangups = append(f.hangups, id)
	out := f.outcomes[id]
	out.Ended = true
	f.outcomes[id] = out
	return nil
}

func (f *fakeCalls) AnswerParticipant(context.Context, shareddomain.CallID, shareddomain.ParticipantID) error {
	return nil
}
func (f *fakeCalls) HoldParticipant(context.Context, shareddomain.CallID, shareddomain.ParticipantID) error {
	return nil
}
func (f *fakeCalls) TransferParticipant(context.Context, telephonyports.TransferCommand) error {
	return nil
}

func (f *fakeCalls) Status(_ context.Context, _ shareddomain.TenantID, id shareddomain.CallID) (ports.CallOutcome, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out, ok := f.outcomes[id]
	if !ok {
		return ports.CallOutcome{}, ports.ErrNotFound
	}
	return out, nil
}

func (f *fakeCalls) set(id shareddomain.CallID, mutate func(*ports.CallOutcome)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.outcomes[id]
	mutate(&out)
	f.outcomes[id] = out
}

func (f *fakeCalls) last() telephonyports.InitiateCallCommand {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.initiated[len(f.initiated)-1]
}

type placer struct {
	*harness
	svc   *application.Service
	calls *fakeCalls
	from  ports.CreatedExtension
}

func newPlacer(t *testing.T) *placer {
	t.Helper()
	h := newHarness(t)
	calls := newFakeCalls()
	p := &placer{harness: h, calls: calls, svc: h.svc.WithPlacement(application.Placement{
		Calls: calls, Status: calls, Addresser: asterisk.Addresser{}, Legs: pbxpg.NewCallLegStore(),
		WatchInterval: 10 * time.Millisecond, WatchTimeout: 3 * time.Second,
	})}
	p.from = h.create(t, "1001")
	p.register(t, p.from.Extension.ID)
	return p
}

// register stands in for a device registering: Asterisk writes the
// contact row itself in production.
func (p *placer) register(t *testing.T, id shareddomain.ExtensionID) {
	t.Helper()
	_, err := p.pool.Unwrap().Exec(context.Background(),
		`INSERT INTO ps_contacts (id, endpoint, uri, expiration_time) VALUES ($1, $2, $3, $4)`,
		"c-"+id.String(), domain.EndpointIdentifier(id), "sip:x@10.0.0.1:5060", time.Now().Add(time.Hour).Unix())
	require.NoError(t, err)
}

func (p *placer) trunk(t *testing.T, name string, limit, priority int) ports.TrunkView {
	t.Helper()
	cmd := p.trunkCmd(name)
	cmd.ChannelLimit, cmd.Priority = limit, priority
	v, err := p.svc.CreateTrunk(p.ctx, cmd)
	require.NoError(t, err)
	return v
}

func (p *placer) route(t *testing.T, pattern string, trunk ports.TrunkView, priority int) {
	t.Helper()
	_, err := p.svc.CreateRoute(p.ctx, ports.CreateRouteCommand{TenantID: p.tenant, PrefixPattern: pattern,
		TrunkID: trunk.ID, Priority: priority})
	require.NoError(t, err)
}

func (p *placer) place(dest string) (ports.PlacedCall, error) {
	return p.svc.PlaceCall(p.ctx, ports.PlaceCallCommand{TenantID: p.tenant, ExtensionID: p.from.Extension.ID, Destination: dest})
}

func healthReason(t *testing.T, p *placer, id shareddomain.TrunkID) domain.HealthReason {
	t.Helper()
	listed, err := p.svc.ListTrunks(p.ctx, p.tenant, ports.Page{Limit: 50})
	require.NoError(t, err)
	for _, v := range listed {
		if v.ID == id {
			return v.HealthReason
		}
	}
	t.Fatalf("trunk %s not listed", id)
	return ""
}

func (p *placer) health(t *testing.T, id shareddomain.TrunkID) domain.TrunkHealth {
	t.Helper()
	listed, err := p.svc.ListTrunks(p.ctx, p.tenant, ports.Page{Limit: 50})
	require.NoError(t, err)
	for _, v := range listed {
		if v.ID == id {
			return v.Health
		}
	}
	t.Fatalf("trunk %s not listed", id)
	return ""
}

// --- 4.1 -----------------------------------------------------------------

func TestPlaceCall_OutboundOverATrunk(t *testing.T) {
	p := newPlacer(t)
	tr := p.trunk(t, "Primary", 5, 0)
	p.route(t, "+44", tr, 0)

	placed, err := p.place("+442071234567")
	require.NoError(t, err)

	cmd := p.calls.last()
	assert.Equal(t, "OUTBOUND", string(cmd.Direction))
	assert.Equal(t, "PJSIP/"+domain.EndpointIdentifier(p.from.Extension.ID), cmd.SourceEndpointURI, "the caller's phone is one leg")
	require.NotNil(t, cmd.SourceExtensionID)
	assert.Equal(t, p.from.Extension.ID, *cmd.SourceExtensionID, "the caller is attributed to their extension")
	assert.Nil(t, cmd.DestExtensionID, "an external destination has no extension")
	assert.Equal(t, "PJSIP/442071234567@"+domain.TrunkEndpointIdentifier(tr.ID), cmd.DestEndpointURI, "the other leaves via the trunk")
	assert.False(t, cmd.BypassScreening, "an ordinary call is screened")
	assert.Equal(t, "1001", cmd.SourceNumber)
	assert.True(t, cmd.Ordered, "placement rings the caller before the destination")
	assert.Equal(t, telephonyports.DefaultCallerTimeout, cmd.CallerTimeout,
		"the caller timeout defaults to 30 s when not configured")

	assert.Equal(t, 1, p.countTenantRow(t, `SELECT count(*) FROM placed_call_legs WHERE call_id = $1
		AND trunk_id = $2 AND route_id IS NOT NULL AND released_at IS NULL`, placed.CallID.String(), tr.ID.String()),
		"the matched route and trunk are on record, and the channel is held")
}

func TestPlaceCall_OutboundClassRefusesBeforeTheEngine(t *testing.T) {
	p := newPlacer(t)
	p.route(t, "+44", p.trunk(t, "Primary", 5, 0), 0)
	p.route(t, "44", p.trunk(t, "Primary", 5, 0), 1)

	national, err := p.svc.CreateExtension(p.ctx, ports.CreateExtensionCommand{
		TenantID: p.tenant, Number: "1010", DisplayName: "National", DeviceType: domain.DeviceSIP,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.OutboundNational, national.Extension.Outbound, "omitting the class is NATIONAL")
	p.register(t, national.Extension.ID)

	_, err = p.svc.PlaceCall(p.ctx, ports.PlaceCallCommand{TenantID: p.tenant, ExtensionID: national.Extension.ID, Destination: "+442071234567"})
	assert.ErrorIs(t, err, ports.ErrOutboundForbidden)
	assert.Empty(t, p.calls.initiated, "a refused class never reaches the engine")

	_, err = p.svc.PlaceCall(p.ctx, ports.PlaceCallCommand{TenantID: p.tenant, ExtensionID: national.Extension.ID, Destination: "442071234567"})
	require.NoError(t, err, "a national extension may dial national form")

	require.NoError(t, p.svc.UpdateExtension(p.ctx, ports.UpdateExtensionCommand{
		TenantID: p.tenant, ID: national.Extension.ID, DisplayName: "National", DeviceType: domain.DeviceSIP,
		Outbound: domain.OutboundInternational,
	}))
	_, err = p.svc.PlaceCall(p.ctx, ports.PlaceCallCommand{TenantID: p.tenant, ExtensionID: national.Extension.ID, Destination: "+442071234567"})
	require.NoError(t, err, "the administrator can widen the class")
}

func TestPlaceCall_InternalCallUsesNoTrunk(t *testing.T) {
	p := newPlacer(t)
	callee := p.create(t, "1005")
	p.route(t, "1", p.trunk(t, "Catch-all", 5, 0), 0) // would shadow 1005 if routes came first

	_, err := p.place("1005")
	require.NoError(t, err)
	cmd := p.calls.last()
	assert.Equal(t, "INTERNAL", string(cmd.Direction))
	assert.Equal(t, "PJSIP/"+domain.EndpointIdentifier(callee.Extension.ID), cmd.DestEndpointURI)
	require.NotNil(t, cmd.DestExtensionID)
	assert.Equal(t, callee.Extension.ID, *cmd.DestExtensionID, "the callee is attributed to its extension")
	assert.Zero(t, p.countTenantRow(t, `SELECT count(*) FROM placed_call_legs WHERE trunk_id IS NOT NULL`))
}

func TestPlaceCall_Refusals(t *testing.T) {
	p := newPlacer(t)
	p.route(t, "+44", p.trunk(t, "Primary", 5, 0), 0)

	_, err := p.place("+33123456789")
	assert.ErrorIs(t, err, domain.ErrUnroutable)

	_, err = p.place("44*1")
	assert.ErrorIs(t, err, ports.ErrInvalidInput)

	silent := p.create(t, "1002") // never registered
	_, err = p.svc.PlaceCall(p.ctx, ports.PlaceCallCommand{TenantID: p.tenant, ExtensionID: silent.Extension.ID, Destination: "+4420"})
	assert.ErrorIs(t, err, ports.ErrCallerNotRegistered)

	_, err = p.svc.PlaceCall(p.ctx, ports.PlaceCallCommand{TenantID: p.tenant, ExtensionID: shareddomain.NewExtensionID(), Destination: "+4420"})
	assert.ErrorIs(t, err, ports.ErrNotFound)

	p.authz.deny = identityports.ErrPermissionDenied
	_, err = p.place("+4420")
	assert.ErrorIs(t, err, identityports.ErrPermissionDenied)

	assert.Empty(t, p.calls.initiated, "no refusal sets anything up")
	assert.Zero(t, p.countTenantRow(t, `SELECT count(*) FROM placed_call_legs`))
}

func TestPlaceCall_ChannelLimitPassesOverAndFrees(t *testing.T) {
	p := newPlacer(t)
	a := p.trunk(t, "A", 1, 0)
	b := p.trunk(t, "B", 1, 1)
	p.route(t, "44", a, 0)
	p.route(t, "44", b, 1)

	first, err := p.place("4420")
	require.NoError(t, err)
	assert.Contains(t, p.calls.last().DestEndpointURI, domain.TrunkEndpointIdentifier(a.ID))

	_, err = p.place("4420")
	require.NoError(t, err)
	assert.Contains(t, p.calls.last().DestEndpointURI, domain.TrunkEndpointIdentifier(b.ID), "a full trunk is passed over")

	_, err = p.place("4420")
	require.ErrorIs(t, err, ports.ErrTrunkCapacity, "no room anywhere refuses the call")

	// The first call ends — not through HangupCall, by the far end: the
	// next count notices on its own.
	p.calls.set(first.CallID, func(o *ports.CallOutcome) { o.Ended = true })
	_, err = p.place("4420")
	require.NoError(t, err)
	assert.Contains(t, p.calls.last().DestEndpointURI, domain.TrunkEndpointIdentifier(a.ID), "an ended call frees its channel")
}

func TestPlaceCall_EmergencyBypassesAndIgnoresTheLimit(t *testing.T) {
	p := newPlacer(t)
	tr := p.trunk(t, "Only", 1, 0)
	p.route(t, "11", tr, 0)
	p.route(t, "44", tr, 0)

	_, err := p.place("4420")
	require.NoError(t, err)
	assert.False(t, p.calls.last().BypassScreening)

	_, err = p.place("112")
	require.NoError(t, err, "an emergency call is never refused by the channel limit")
	assert.True(t, p.calls.last().BypassScreening, "and is placed with Screening bypassed")
	assert.Equal(t, 1, p.countTenantRow(t, `SELECT count(*) FROM placed_call_legs WHERE emergency AND released_at IS NULL`),
		"it is still recorded: it occupies a channel others see")

	_, err = p.place("1120")
	require.Error(t, err, "a near-emergency number is ordinary, and the trunk is now full")
	assert.ErrorIs(t, err, ports.ErrTrunkCapacity)
}

func TestPlaceCall_ScreenedOutIsARefusalWithItsReason(t *testing.T) {
	p := newPlacer(t)
	p.route(t, "44", p.trunk(t, "Primary", 5, 0), 0)
	p.calls.screenOut = "over_capacity"

	_, err := p.place("4420")
	require.ErrorIs(t, err, ports.ErrCallRefused)
	assert.Contains(t, err.Error(), "over_capacity")
	assert.Zero(t, p.countTenantRow(t, `SELECT count(*) FROM placed_call_legs WHERE released_at IS NULL`),
		"a refused call holds no channel")
}

// --- 4.3: the observer -----------------------------------------------------

func TestPlaceCall_CallSetupFailuresDemoteTheTrunk(t *testing.T) {
	p := newPlacer(t)
	bad := p.trunk(t, "Bad", 5, 0)
	good := p.trunk(t, "Good", 5, 1)
	p.route(t, "44", bad, 0)
	p.route(t, "44", good, 1)

	// T-6: one failed setup is not enough; five attempts with a failure
	// rate above 20% degrade the trunk.
	for i := 0; i < domain.MinCallSamples; i++ {
		p.calls.failNext = errors.New("allocation failed")
		_, err := p.place("4420")
		require.Error(t, err)
	}
	assert.Equal(t, domain.HealthDegraded, p.health(t, bad.ID))
	assert.Equal(t, domain.ReasonCallSetupFailures, healthReason(t, p, bad.ID))
	assert.Zero(t, p.countTenantRow(t, `SELECT count(*) FROM placed_call_legs WHERE released_at IS NULL`))

	_, err := p.place("4420")
	require.NoError(t, err)
	assert.Contains(t, p.calls.last().DestEndpointURI, domain.TrunkEndpointIdentifier(good.ID), "the healthy trunk is preferred")
}

func TestPlaceCall_CallSetupWindowDegradesAndSuccessDoesNotRestore(t *testing.T) {
	p := newPlacer(t)
	tr := p.trunk(t, "Primary", 5, 0)
	p.route(t, "44", tr, 0)

	// Five slow answers are five failures in the rolling window.
	for i := 0; i < domain.MinCallSamples; i++ {
		require.NoError(t, p.svc.ReportRouteHealth(p.ctx, tr.ID, 200, 3*time.Second))
	}
	require.Equal(t, domain.HealthDegraded, p.health(t, tr.ID))

	unanswered, err := p.place("4420")
	require.NoError(t, err)
	p.calls.set(unanswered.CallID, func(o *ports.CallOutcome) { o.Ended = true })
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, domain.HealthDegraded, p.health(t, tr.ID), "an unanswered call is not attributed to the carrier")

	// One successful setup is counted, but the window still fails.
	require.NoError(t, p.svc.ReportRouteHealth(p.ctx, tr.ID, 200, 100*time.Millisecond))
	assert.Equal(t, domain.HealthDegraded, p.health(t, tr.ID), "recovery needs five healthy checks, not one call")
}

// --- 4.4 -----------------------------------------------------------------

func TestHangupCall(t *testing.T) {
	p := newPlacer(t)
	tr := p.trunk(t, "Primary", 1, 0)
	p.route(t, "44", tr, 0)
	placed, err := p.place("4420")
	require.NoError(t, err)

	require.NoError(t, p.svc.HangupCall(p.ctx, p.tenant, placed.CallID))
	assert.Equal(t, []shareddomain.CallID{placed.CallID}, p.calls.hangups)
	assert.Zero(t, p.countTenantRow(t, `SELECT count(*) FROM placed_call_legs WHERE released_at IS NULL`), "the channel is freed")

	require.NoError(t, p.svc.HangupCall(p.ctx, p.tenant, placed.CallID), "hanging up twice is harmless")
	assert.Len(t, p.calls.hangups, 1, "and does nothing the second time")

	_, err = p.place("4420")
	require.NoError(t, err, "the freed channel is usable at once")

	otherID, otherCtx := p.otherTenant(t)
	otherSvc := p.svc
	assert.ErrorIs(t, otherSvc.HangupCall(otherCtx, otherID, placed.CallID), ports.ErrNotFound,
		"another tenant's call reads as nonexistent")
	assert.ErrorIs(t, p.svc.HangupCall(p.ctx, p.tenant, shareddomain.NewCallID()), ports.ErrNotFound,
		"a call never placed here cannot be hung up here")
}

// --- 4.2: the limit under concurrency, deterministically -------------------

// A placement holding the trunk's lock takes the last channel; a second
// placement must wait for it and then count afresh and refuse. Proved by
// holding the lock rather than racing goroutines, which pass by luck.
func TestPlaceCall_RacingPlacementsCannotShareTheLastChannel(t *testing.T) {
	p := newPlacer(t)
	tr := p.trunk(t, "Only", 1, 0)
	p.route(t, "44", tr, 0)
	legStore := pbxpg.NewCallLegStore()

	locked, release := make(chan struct{}), make(chan struct{})
	holder := make(chan error, 1)
	go func() {
		holder <- p.pool.WithTenant(context.Background(), p.tenant, func(ctx context.Context, tx pgx.Tx) error {
			if err := legStore.LockTrunk(ctx, tx, tr.ID); err != nil {
				return err
			}
			trunkID := tr.ID
			if err := legStore.Insert(ctx, tx, domain.PlacedCallLeg{ID: newUUID(), TenantID: p.tenant,
				ExtensionID: p.from.Extension.ID, TrunkID: &trunkID, Destination: "4400", CreatedAt: time.Now().UTC()}); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked

	done := make(chan error, 1)
	go func() { _, err := p.place("4420"); done <- err }()
	select {
	case err := <-done:
		close(release)
		t.Fatalf("PlaceCall finished (%v) while another placement held the trunk's lock: it counted without serializing", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	require.NoError(t, <-holder)
	select {
	case err := <-done:
		require.ErrorIs(t, err, ports.ErrTrunkCapacity, "the waiter counts after the holder commits and finds no room")
	case <-time.After(5 * time.Second):
		t.Fatal("PlaceCall never resumed")
	}
}

func newUUID() uuid.UUID { return uuid.New() }

// DefaultPlacement fills the caller-first timeout so a caller placement
// never rings forever (console-click-to-call D1). It stays behind the
// integration tag with the rest of pbx/application: a unit file here would
// pull this integration-only package into the unit coverage denominator.
func TestDefaultPlacement_CallerTimeout(t *testing.T) {
	p := application.DefaultPlacement(application.Placement{})
	assert.Equal(t, telephonyports.DefaultCallerTimeout, p.CallerTimeout,
		"an unset caller timeout defaults to 30 s")

	p = application.DefaultPlacement(application.Placement{CallerTimeout: 12 * time.Second})
	assert.Equal(t, 12*time.Second, p.CallerTimeout,
		"a configured caller timeout is kept")
}

// fraudAlerts records the alerts the fraud guard sends. They are sent from
// their own goroutines while the test polls, so every access is locked.
type fraudAlerts struct {
	mu    sync.Mutex
	fraud []ports.FraudAlert
	spend int
}

func (f *fraudAlerts) OutboundSuspended(_ context.Context, a ports.FraudAlert) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fraud = append(f.fraud, a)
	return nil
}
func (f *fraudAlerts) SpendCapReached(context.Context, shareddomain.TenantID, string, time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.spend++
	return nil
}

func (f *fraudAlerts) counts() (fraud, spend int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.fraud), f.spend
}

func (p *placer) withFraudGuard(t *testing.T) *fraudAlerts {
	t.Helper()
	a := &fraudAlerts{}
	p.svc = p.svc.WithFraudGuard(pbxpg.NewOutboundPolicyStore(), pbxpg.NewSpendStore(), pbxpg.NewAttemptStore(), a)
	return a
}

func (p *placer) setPolicy(t *testing.T, policy domain.OutboundPolicy) {
	t.Helper()
	require.NoError(t, p.svc.SetOutboundPolicy(p.ctx, ports.SetOutboundPolicyCommand{TenantID: p.tenant, Policy: policy}))
}

func TestPlaceCall_FraudGuardBlocksAndSuspends(t *testing.T) {
	p := newPlacer(t)
	alerts := p.withFraudGuard(t)
	p.route(t, "+44", p.trunk(t, "Primary", 5, 0), 0)

	p.setPolicy(t, domain.OutboundPolicy{
		BlockedPrefixes: []string{"+44"}, AnomalyCallThreshold: 0,
	})
	_, err := p.place("+442071234567")
	assert.ErrorIs(t, err, ports.ErrOutboundBlocked)
	assert.Empty(t, p.calls.initiated, "a blocked prefix never reaches the engine")

	// Spend cap: a ledger at the cap blocks the next call.
	now := time.Now().UTC()
	require.NoError(t, p.pool.WithTenant(context.Background(), p.tenant, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO tenant_spend_ledger (tenant_id, day, cost_micros, call_count) VALUES ($1, $2::date, 100, 1)`,
			p.tenant.String(), now); err != nil {
			return err
		}
		return nil
	}))
	p.setPolicy(t, domain.OutboundPolicy{DailySpendCapMicros: 100, AnomalyCallThreshold: 0})
	_, err = p.place("+442071234567")
	assert.ErrorIs(t, err, ports.ErrSpendCapReached)
	assert.Eventually(t, func() bool { _, spend := alerts.counts(); return spend == 1 }, 2*time.Second, 10*time.Millisecond, "the cap alert is sent")

	// Anomaly: the second international attempt outside business hours
	// suspends the tenant.
	start := (now.Hour()*60 + now.Minute() + 1) % (24 * 60)
	end := (now.Hour()*60 + now.Minute() + 2) % (24 * 60)
	p.setPolicy(t, domain.OutboundPolicy{
		AnomalyCallThreshold: 2, AnomalyWindow: 10 * time.Minute,
		BusinessStartMinute: start, BusinessEndMinute: end,
	})
	_, err = p.place("+442071234567")
	assert.NoError(t, err, "the first below-threshold attempt is allowed")
	_, err = p.place("+442071234567")
	assert.ErrorIs(t, err, ports.ErrOutboundSuspended)
	assert.Eventually(t, func() bool { fraud, _ := alerts.counts(); return fraud == 1 }, 2*time.Second, 10*time.Millisecond)
}

func TestExtensionAssignment_OwnerLifecycle(t *testing.T) {
	h := newHarness(t)
	ext := h.create(t, "1200")
	user := identitydomain.User{ID: identitydomain.NewUserID(), Email: "owner@example.test", DisplayName: "Owner", Status: identitydomain.UserActive, CreatedAt: time.Now().UTC()}
	require.NoError(t, h.identity.CreateUser(context.Background(), user))
	principal := identitydomain.Principal{ID: shareddomain.NewPrincipalID(), TenantID: h.tenant, UserID: user.ID, Role: "AGENT", Status: identitydomain.PrincipalActive, CreatedAt: time.Now().UTC()}
	require.NoError(t, h.identity.CreatePrincipal(context.Background(), principal))

	require.NoError(t, h.svc.AssignExtension(h.ctx, ports.AssignExtensionCommand{
		TenantID: h.tenant, ExtensionID: ext.Extension.ID, PrincipalID: principal.ID,
	}))
	views, err := h.svc.ListExtensions(h.ctx, h.tenant, ports.Page{Limit: 50})
	require.NoError(t, err)
	var got ports.ExtensionView
	for _, v := range views {
		if v.ID == ext.Extension.ID {
			got = v
		}
	}
	require.Equal(t, principal.ID, got.AssignedPrincipalID)
	assert.Equal(t, "Owner", got.AssignedPrincipalName)
	assert.Equal(t, "owner@example.test", got.AssignedPrincipalEmail)

	require.NoError(t, h.svc.UnassignExtension(h.ctx, h.tenant, ext.Extension.ID))
	view, err := h.svc.GetExtension(h.ctx, h.tenant, ext.Extension.ID)
	require.NoError(t, err)
	assert.True(t, view.AssignedPrincipalID.IsZero())

	require.NoError(t, h.svc.AssignExtension(h.ctx, ports.AssignExtensionCommand{
		TenantID: h.tenant, ExtensionID: ext.Extension.ID, PrincipalID: principal.ID,
	}))
	require.NoError(t, h.identity.SetPrincipalStatus(context.Background(), h.tenant, principal.ID, identitydomain.PrincipalDisabled))
	require.Error(t, h.svc.AssignExtension(h.ctx, ports.AssignExtensionCommand{
		TenantID: h.tenant, ExtensionID: ext.Extension.ID, PrincipalID: principal.ID,
	}), "a disabled membership cannot own an extension")

	require.NoError(t, h.svc.DeleteExtension(h.ctx, h.tenant, ext.Extension.ID))
	assert.Zero(t, h.countTenantRow(t, `SELECT count(*) FROM extension_assignments WHERE extension_id = $1`, ext.Extension.ID.String()))
}

// Scenario "An external destination refused at dial time ends the call
// with a stated reason" (D9): a flow's external number published while
// the policy allowed it is screened again by the placement path every time
// the caller reaches it. Allowed, it is placed over the carrier route with
// a trunk channel reserved for the call; refused — a blocked prefix added
// after publish, the tenant suspended, the spend cap exhausted — nothing
// is reserved and the resolution states ivr_external_refused. (The
// outbound class is per extension and a flow has none: design D6's open
// question; it is not re-checked here.)
func TestPlaceCall_FlowExternalRescreenedAfterPolicyChange(t *testing.T) {
	h := newFlowHarness(t)
	trunk := h.createTrunk(t, "Carrier", "carrier.example.test", 5)
	h.createRoute(t, "+237", trunk.ID, 0)
	const number = "+237699000000"
	f := h.createFlow(t, "4530")
	require.NoError(t, h.publishCandidate(t, f.ID, graphDoc("go", map[string]string{"go": gotoNode("external", number)})))

	liveLegs := func() int {
		var n int
		require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM placed_call_legs WHERE released_at IS NULL`).Scan(&n)
		}))
		return n
	}
	setPolicy := func(p domain.OutboundPolicy) {
		require.NoError(t, h.svc.SetOutboundPolicy(h.ctx, ports.SetOutboundPolicyCommand{TenantID: h.tenant, Policy: p}))
	}
	resolve := func() (telephonyports.IVRResolution, shareddomain.CallID, error) {
		callID := shareddomain.NewCallID()
		flow, target := h.arriveAt(t, "4530", callID)
		require.Equal(t, telephonyports.IVRTarget{Kind: "external", Ref: number}, target)
		res, err := flow.Resolve(h.ctx, target)
		return res, callID, err
	}

	// Allowed: placed over the carrier route, a channel reserved for the call.
	setPolicy(domain.DefaultOutboundPolicy())
	res, callID, err := resolve()
	require.NoError(t, err)
	require.NotNil(t, res.Destination, "an allowed number is placed")
	assert.Empty(t, res.Refused)
	assert.Equal(t, asterisk.Addresser{}.TrunkAddress(trunk.ID, number), res.Destination.EndpointURI,
		"the leg rings the carrier trunk the dial plan chose")
	var legCall, legDest string
	var legRoute *string
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT call_id::text, route_id::text, destination FROM placed_call_legs WHERE trunk_id=$1 AND released_at IS NULL`,
			trunk.ID.String()).Scan(&legCall, &legRoute, &legDest)
	}))
	assert.Equal(t, callID.String(), legCall, "the trunk channel is reserved for this call")
	// Recorded as placement records every carrier leg (trunk, route,
	// destination); direction lives on the call, which stays inbound.
	assert.NotNil(t, legRoute, "the leg names the carrier route that chose the trunk")
	assert.Equal(t, number, legDest)

	refusals := []struct {
		name  string
		apply func()
	}{
		{"a blocked prefix added after publish", func() {
			p := domain.DefaultOutboundPolicy()
			p.BlockedPrefixes = []string{"+237"}
			setPolicy(p)
		}},
		{"the tenant suspended", func() {
			setPolicy(domain.DefaultOutboundPolicy())
			require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `UPDATE tenant_outbound_policies SET suspended=true, suspended_at=now(), suspended_reason='manual' WHERE tenant_id=$1`, h.tenant.String())
				return err
			}))
		}},
		{"the spend cap exhausted", func() {
			require.NoError(t, h.svc.ResumeOutbound(h.ctx, h.tenant))
			require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `INSERT INTO tenant_spend_ledger (tenant_id, day, cost_micros, call_count) VALUES ($1, $2::date, 100, 1)
					ON CONFLICT (tenant_id, day) DO UPDATE SET cost_micros = 100`, h.tenant.String(), time.Now().UTC())
				return err
			}))
			p := domain.DefaultOutboundPolicy()
			p.DailySpendCapMicros = 100
			setPolicy(p)
		}},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			tc.apply()
			before := liveLegs()
			res, _, err := resolve()
			require.NoError(t, err, "a refusal is a stated outcome, not a lookup failure")
			assert.Nil(t, res.Destination, "nothing is placed")
			assert.Nil(t, res.Flow)
			assert.Equal(t, "ivr_external_refused", res.Refused)
			assert.Equal(t, before, liveLegs(), "no trunk channel is reserved for a refused number")
		})
	}
}

// Review finding: an IVR's external leg is carrier spend from when that
// leg answers. The inbound call was answered into the flow ten minutes
// earlier; that time in the flow is not carrier spend and is not rated.
func TestPlaceCall_FlowExternalSpendRunsFromLegAnswer(t *testing.T) {
	h := newFlowHarness(t)
	trunk := h.createTrunk(t, "Carrier", "carrier.example.test", 5)
	_, err := h.svc.CreateRoute(h.ctx, ports.CreateRouteCommand{
		TenantID: h.tenant, PrefixPattern: "+237", TrunkID: trunk.ID, CostPerMinute: 60_000,
	})
	require.NoError(t, err)
	const number = "+237699000000"
	f := h.createFlow(t, "4531")
	require.NoError(t, h.publishCandidate(t, f.ID, graphDoc("go", map[string]string{"go": gotoNode("external", number)})))

	callID := shareddomain.NewCallID()
	flow, target := h.arriveAt(t, "4531", callID)
	res, err := flow.Resolve(h.ctx, target)
	require.NoError(t, err)
	require.NotNil(t, res.Destination)

	end := time.Now().UTC()
	inboundAnswered, legAnswered := end.Add(-10*time.Minute), end.Add(-time.Minute)
	h.calls.set(callID, func(o *ports.CallOutcome) {
		o.StartedAt, o.AnsweredAt, o.EndedAt, o.Ended = inboundAnswered, &inboundAnswered, &end, true
		o.Legs = []ports.LegOutcome{
			{EndpointURI: "PJSIP/caller", AnsweredAt: &inboundAnswered, LeftAt: &end},
			{EndpointURI: res.Destination.EndpointURI, AnsweredAt: &legAnswered, LeftAt: &end},
		}
	})

	var cost int64
	require.Eventually(t, func() bool {
		err := h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT COALESCE(SUM(cost_micros), 0) FROM tenant_spend_ledger`).Scan(&cost)
		})
		return err == nil && cost > 0
	}, 2*time.Second, 10*time.Millisecond, "the external leg is rated when the call ends")
	assert.Equal(t, int64(60_000), cost, "one minute of carrier time from the leg's answer, not eleven from the caller's")
}
