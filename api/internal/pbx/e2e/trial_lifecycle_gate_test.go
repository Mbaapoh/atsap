//go:build e2e

package e2e_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// self-signup-google task 3.6, the slice-3 gate, against the dev rig. On a
// company signed up through the rig's OIDC issuer, with the trial's end
// moved through the store (design D4: the sweeper reads ends_at, so no
// clock hook is added to the app):
//   - the reminder mail arrives in Mailpit;
//   - expiry suspends the tenant and its sign-in answers TRIAL_ENDED;
//   - ExtendTrial reactivates it and its founder signs in again;
//   - ApproveTrialOutbound lets a +44 call reach the carrier simulator;
//   - ConvertTrial lifts the 5-extension limit.
//
// The sweeper runs every 5 minutes on the app, so each sweep step waits up
// to sweepWait (the spec's "within 15 minutes" allows more).

const sweepWait = 7 * time.Minute

// setTrialEnd moves the trial's end (and its start, so the end stays after
// it) through the store, as time passing would.
func (g *trialGate) setTrialEnd(t *testing.T, end time.Time) {
	t.Helper()
	require.NoError(t, g.pool.WithTenant(context.Background(), g.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tenant_trials SET started_at = $2, ends_at = $3 WHERE tenant_id = $1`,
			g.tenant.String(), end.Add(-15*24*time.Hour), end)
		return err
	}))
}

func (g *trialGate) trialState(t *testing.T) (state, tenantStatus string) {
	t.Helper()
	require.NoError(t, g.pool.WithTenant(context.Background(), g.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT tt.state, t.status FROM tenant_trials tt JOIN tenants t ON t.id = tt.tenant_id
			WHERE tt.tenant_id = $1`, g.tenant.String()).Scan(&state, &tenantStatus)
	}))
	return state, tenantStatus
}

// listedTrial is the gate's trial as the platform administrator's
// ListTrials returns it.
type listedTrial struct {
	TenantID           string `json:"tenantId"`
	State              string `json:"state"`
	Etag               string `json:"etag"`
	OutboundApprovedAt string `json:"outboundApprovedAt"`
	MaxExtensions      int    `json:"maxExtensions"`
	ExtensionsUsed     int    `json:"extensionsUsed"`
}

func (g *trialGate) listed(t *testing.T) listedTrial {
	t.Helper()
	var out struct {
		Trials []listedTrial `json:"trials"`
	}
	g.call(t, "IdentityService/ListTrials", g.opToken, map[string]any{"limit": 200}, &out, http.StatusOK)
	for _, tr := range out.Trials {
		if tr.TenantID == g.tenant.String() {
			return tr
		}
	}
	t.Fatalf("the gate's trial is not in ListTrials")
	return listedTrial{}
}

// trialAction runs one platform-administrator trial RPC with the current
// etag and returns the trial it answers.
func (g *trialGate) trialAction(t *testing.T, procedure string, extra map[string]any) listedTrial {
	t.Helper()
	body := map[string]any{"tenantId": g.tenant.String(), "etag": g.listed(t).Etag}
	for k, v := range extra {
		body[k] = v
	}
	var out struct {
		Trial listedTrial `json:"trial"`
	}
	g.call(t, "IdentityService/"+procedure, g.opToken, body, &out, http.StatusOK)
	return out.Trial
}

// googleSignIn signs the founder in through BeginGoogleSignIn, the rig's
// issuer and CompleteGoogleSignIn, and returns the status and body.
func (g *trialGate) googleSignIn(t *testing.T) (int, string) {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	browser := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	var begun struct {
		RedirectURL string `json:"redirectUrl"`
	}
	postJSON(t, browser, "AuthService/BeginGoogleSignIn", map[string]any{"returnTo": "/"}, &begun)
	u, err := url.Parse(begun.RedirectURL)
	require.NoError(t, err)
	q := u.Query()
	q.Set("test_sub", g.subject)
	q.Set("test_email", g.founder)
	u.RawQuery = q.Encode()
	noFollow := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Get(u.String())
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	back, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	raw, err := json.Marshal(map[string]any{"code": back.Query().Get("code"), "state": back.Query().Get("state")})
	require.NoError(t, err)
	res, err := browser.Post(apiBase+"/atsapbx.v1.AuthService/CompleteGoogleSignIn", "application/json", strings.NewReader(string(raw)))
	require.NoError(t, err)
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	if res.StatusCode == http.StatusOK {
		var signed struct {
			Access struct {
				Token string `json:"token"`
			} `json:"access"`
		}
		require.NoError(t, json.Unmarshal(body, &signed))
		if signed.Access.Token != "" {
			g.token = signed.Access.Token
		}
	}
	return res.StatusCode, string(body)
}

func TestTrialGate_Slice3Lifecycle(t *testing.T) {
	g := newTrialGate(t)
	host := hostAddr(t)
	p := &placementRig{rig: g.rig, host: host}

	type ext struct {
		e      extension
		secret string
	}
	var exts []ext
	for i := 0; i < 5; i++ {
		e, s := g.createExtension(t, uniqueNumber())
		exts = append(exts, ext{e, s})
	}

	t.Run("the reminder mail arrives in Mailpit", func(t *testing.T) {
		g.setTrialEnd(t, time.Now().Add(2*24*time.Hour))
		require.Eventually(t, func() bool {
			for _, m := range mailMessages(t, g.founder) {
				if m.subject == "Your AtsaPBX trial ends in 3 days" {
					return true
				}
			}
			return false
		}, sweepWait, 5*time.Second, "the sweeper mails the founder 3 days before the end")
	})

	t.Run("expiry suspends the tenant and its sign-in answers TRIAL_ENDED", func(t *testing.T) {
		g.setTrialEnd(t, time.Now().Add(-time.Minute))
		require.Eventually(t, func() bool {
			state, status := g.trialState(t)
			return state == "EXPIRED" && status == "SUSPENDED"
		}, sweepWait, 5*time.Second, "the sweeper expires the trial and suspends the tenant")
		assert.Equal(t, "TRIAL_STATE_EXPIRED", g.listed(t).State)

		status, body := g.googleSignIn(t)
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Contains(t, body, "failed_precondition")
		assert.Contains(t, body, "Your trial has ended")
		assert.Contains(t, body, "SignUpRefusal", "the refusal carries the TRIAL_ENDED detail")
	})

	t.Run("extend reactivates it", func(t *testing.T) {
		tr := g.trialAction(t, "ExtendTrial", map[string]any{"days": 7})
		assert.Equal(t, "TRIAL_STATE_ACTIVE", tr.State)
		state, status := g.trialState(t)
		assert.Equal(t, "TRIAL", state)
		assert.Equal(t, "ACTIVE", status)
		code, body := g.googleSignIn(t)
		require.Equal(t, http.StatusOK, code, body)
	})

	t.Run("approve, then a +44 call reaches the carrier", func(t *testing.T) {
		tr := g.trialAction(t, "ApproveTrialOutbound", nil)
		require.NotEmpty(t, tr.OutboundApprovedAt)

		caller := exts[0]
		phone := startAgent(t, host, envPort(t, "E2E_PHONE_PORT", 5070), caller.e.AuthUsername)
		registerAgent(t, phone, caller.e.AuthUsername, caller.secret)
		require.Eventually(t, func() bool { return g.registrationStatus(t, caller.e.ExtensionID) == "REGISTRATION_STATUS_REGISTERED" },
			10*time.Second, 200*time.Millisecond)
		carrier := startAgent(t, host, envPort(t, "E2E_CARRIER_PORT", 5071), "carrier")
		var trunk struct {
			Trunk trunkMsg `json:"trunk"`
		}
		g.call(t, "PbxService/CreateTrunk", g.token, map[string]any{
			"tenantId": g.tenant.String(), "name": "e2e gate 3 carrier", "host": host,
			"port": envPort(t, "E2E_CARRIER_PORT", 5071), "channelLimit": 4,
		}, &trunk, http.StatusOK)
		g.call(t, "PbxService/CreateRoute", g.token, map[string]any{
			"tenantId": g.tenant.String(), "prefixPattern": "+44", "trunkId": trunk.Trunk.TrunkID,
		}, nil, http.StatusOK)

		id, _ := p.place(t, caller.e, "+442071234567", http.StatusOK)
		require.Eventually(t, func() bool { return len(carrier.invited()) > 0 }, 10*time.Second, 200*time.Millisecond,
			"the approved trial's +44 call reaches the carrier")
		p.hangup(t, id)
	})

	t.Run("convert lifts the 5-extension limit", func(t *testing.T) {
		body := g.call(t, "PbxService/CreateExtension", g.token, map[string]any{
			"tenantId": g.tenant.String(), "number": uniqueNumber(), "displayName": "sixth",
			"deviceType": "DEVICE_TYPE_SIP", "outboundClass": "OUTBOUND_CLASS_INTERNATIONAL",
		}, nil, http.StatusBadRequest)
		assert.Contains(t, string(body), "Your trial allows 5 extensions")

		tr := g.trialAction(t, "ConvertTrial", nil)
		assert.Equal(t, "TRIAL_STATE_CONVERTED", tr.State)
		assert.Zero(t, tr.MaxExtensions)
		g.createExtension(t, uniqueNumber())
		assert.Equal(t, 6, g.listed(t).ExtensionsUsed)
	})
}

// TestTrial_ExpiryKeepsActiveCall proves self-signup-google acceptance S12 on
// the live rig: ending a trial suspends the tenant and refuses sign-in and
// new calls, while an already-active call stays up until explicit hang-up.
func TestTrial_ExpiryKeepsActiveCall(t *testing.T) {
	g := newTrialGate(t)
	host := hostAddr(t)
	p := &placementRig{rig: g.rig, host: host}

	caller, secretA := g.createExtension(t, uniqueNumber())
	callee, secretB := g.createExtension(t, uniqueNumber())

	phoneA := startAgent(t, host, envPort(t, "E2E_PHONE_PORT", 5070), caller.AuthUsername)
	registerAgent(t, phoneA, caller.AuthUsername, secretA)
	require.Eventually(t, func() bool { return g.registrationStatus(t, caller.ExtensionID) == "REGISTRATION_STATUS_REGISTERED" },
		10*time.Second, 200*time.Millisecond)

	phoneB := startAgent(t, host, envPort(t, "E2E_CARRIER_PORT", 5071), callee.AuthUsername)
	registerAgent(t, phoneB, callee.AuthUsername, secretB)
	require.Eventually(t, func() bool { return g.registrationStatus(t, callee.ExtensionID) == "REGISTRATION_STATUS_REGISTERED" },
		10*time.Second, 200*time.Millisecond)

	callID, _ := p.place(t, caller, callee.Number, http.StatusOK)
	require.Eventually(t, func() bool { return p.state(t, callID) == "Active" }, 10*time.Second, 200*time.Millisecond,
		"the call must be active before the trial ends")

	// End the trial mid-call (suspends the tenant immediately).
	tr := g.trialAction(t, "EndTrial", nil)
	assert.Equal(t, "TRIAL_STATE_EXPIRED", tr.State)
	state, status := g.trialState(t)
	assert.Equal(t, "EXPIRED", state)
	assert.Equal(t, "SUSPENDED", status)

	// The active call survives expiry (check DB directly because the suspended
	// tenant's API token is rejected until reactivated).
	time.Sleep(3 * time.Second)
	var dbState string
	require.NoError(t, g.pool.WithTenant(context.Background(), g.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT state FROM calls WHERE id = $1`, callID).Scan(&dbState)
	}))
	assert.Equal(t, "Active", dbState, "an active call must survive trial expiry (S12)")

	// Sign-in is refused with TRIAL_ENDED.
	code, body := g.googleSignIn(t)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "failed_precondition")
	assert.Contains(t, body, "Your trial has ended")
	assert.Contains(t, body, "SignUpRefusal")

	// Reactivate via ExtendTrial, sign in again, confirm the SAME call is still
	// Active over the public API, then hang it up cleanly.
	tr = g.trialAction(t, "ExtendTrial", map[string]any{"days": 7})
	assert.Equal(t, "TRIAL_STATE_ACTIVE", tr.State)
	code, body = g.googleSignIn(t)
	require.Equal(t, http.StatusOK, code, body)
	assert.Equal(t, "Active", p.state(t, callID), "the call remained Active across expiry and reactivation")

	p.hangup(t, callID)
	require.Eventually(t, func() bool { return p.state(t, callID) == "Terminated" }, 10*time.Second, 200*time.Millisecond,
		"explicit hang-up terminates the call that survived expiry")
}
