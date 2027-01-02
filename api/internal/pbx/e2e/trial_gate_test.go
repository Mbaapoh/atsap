//go:build e2e

package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/identity/application"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// self-signup-google task 2.6, the slice-2 gate, against the dev rig: a
// company signed up through Google (the rig's local OIDC issuer, D-83)
// gets a trial that
//   - refuses a 6th extension;
//   - connects two calls and refuses a third with tenant_limit;
//   - refuses +44 before the engine, while an internal call and the
//     emergency number connect.
//
// The calls are placed with PlaceCall between registered SIP agents, which
// stand in for browser phones: the browser phone places through the same
// RPC, and the limit counts calls, not devices.

const trialTermsVersion = "e2e-gate-26"

// trialGate is a signed-up trial with its administrator's token, on the
// shape of rig so the placement helpers apply.
type trialGate struct {
	*rig
	opToken string
	company string
	founder string
	subject string // the founder's subject at the rig's OIDC issuer
}

func newTrialGate(t *testing.T) *trialGate {
	t.Helper()
	ctx := context.Background()
	pool, err := corepostgres.Open(ctx, dbURL)
	require.NoError(t, err, "dev Postgres must be up with migrations applied")
	t.Cleanup(pool.Close)
	run := fmt.Sprint(time.Now().UnixNano())
	g := &trialGate{rig: &rig{pool: pool}, company: "E2E Trial Gate " + run, founder: "founder-" + run + "@e2e.example.com",
		subject: "e2e-gate-sub-" + run}

	// A platform operator turns sign-up on, and the settings are restored.
	opTenant := shareddomain.NewTenantID()
	_, err = pool.Unwrap().Exec(ctx, `INSERT INTO tenants (id, name, status, residency_zone) VALUES ($1, $2, 'ACTIVE', 'EU')`,
		opTenant.String(), "e2e-gate-op-"+run)
	require.NoError(t, err)
	const opPassword = "e2e-gate-operator-password"
	hash, err := application.NewPasswordHasher().Hash(opPassword)
	require.NoError(t, err)
	opEmail := "gate-op-" + run + "@e2e.example.com"
	var opUser string
	require.NoError(t, pool.Unwrap().QueryRow(ctx, `INSERT INTO users (email, display_name) VALUES ($1, 'e2e gate operator') RETURNING id`,
		opEmail).Scan(&opUser))
	_, err = pool.Unwrap().Exec(ctx, `INSERT INTO user_credentials (user_id, kind, secret) VALUES ($1, 'password', $2)`, opUser, hash)
	require.NoError(t, err)
	opPrincipal := shareddomain.NewPrincipalID()
	require.NoError(t, pool.WithTenant(ctx, opTenant, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO principals (id, tenant_id, user_id, role) VALUES ($1, $2, $3, 'PLATFORM_ADMIN')`,
			opPrincipal.String(), opTenant.String(), opUser); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO role_bindings (principal_id, tenant_id, role, scope) VALUES ($1, $2, 'PLATFORM_ADMIN', 'system')`,
			opPrincipal.String(), opTenant.String())
		return err
	}))
	t.Cleanup(func() {
		_ = pool.WithTenant(context.Background(), opTenant, func(ctx context.Context, tx pgx.Tx) error {
			for _, q := range []string{`DELETE FROM audit_logs WHERE tenant_id = $1`, `DELETE FROM role_bindings WHERE tenant_id = $1`,
				`DELETE FROM principals WHERE tenant_id = $1`} {
				_, _ = tx.Exec(ctx, q, opTenant.String())
			}
			return nil
		})
		_, _ = pool.Unwrap().Exec(context.Background(), `DELETE FROM tenants WHERE id = $1`, opTenant.String())
		_, _ = pool.Unwrap().Exec(context.Background(), `DELETE FROM users WHERE email = $1`, opEmail)
	})
	var auth struct{ Token string }
	g.call(t, "IdentityService/AuthenticateUser", "", map[string]any{
		"tenantId": opTenant.String(), "username": opEmail, "password": opPassword}, &auth, http.StatusOK)
	g.opToken = auth.Token

	var got struct {
		Settings map[string]any `json:"settings"`
		Etag     string         `json:"etag"`
	}
	g.call(t, "IdentityService/GetSignUpSettings", g.opToken, map[string]any{}, &got, http.StatusOK)
	original := got.Settings
	t.Cleanup(func() {
		var now struct {
			Etag string `json:"etag"`
		}
		g.call(t, "IdentityService/GetSignUpSettings", g.opToken, map[string]any{}, &now, http.StatusOK)
		g.call(t, "IdentityService/UpdateSignUpSettings", g.opToken, map[string]any{"settings": original, "etag": now.Etag}, nil, http.StatusOK)
	})
	next := map[string]any{}
	for k, v := range original {
		next[k] = v
	}
	next["enabled"] = true
	next["termsUrl"] = "https://example.test/terms"
	next["termsVersion"] = trialTermsVersion
	for _, k := range []string{"perAddressBeginsPerHour", "perAddressTrialsPerDay", "globalTrialsPerHour", "globalTrialsPerDay"} {
		next[k] = 1000
	}
	g.call(t, "IdentityService/UpdateSignUpSettings", g.opToken, map[string]any{"settings": next, "etag": got.Etag}, nil, http.StatusOK)

	// Sign up through Begin, the issuer's consent, and Complete.
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	browser := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	var begun struct {
		RedirectURL string `json:"redirectUrl"`
	}
	postJSON(t, browser, "AuthService/BeginGoogleSignUp", map[string]any{
		"companyName": g.company, "termsVersion": trialTermsVersion, "returnTo": "/"}, &begun)
	u, err := url.Parse(begun.RedirectURL)
	require.NoError(t, err)
	q := u.Query()
	q.Set("test_sub", g.subject)
	q.Set("test_email", g.founder)
	u.RawQuery = q.Encode()
	noFollow := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Get(u.String())
	require.NoError(t, err, "the rig's oidc-test-issuer must be up")
	_ = resp.Body.Close()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	back, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	var signed struct {
		Access *struct {
			Token    string `json:"token"`
			TenantID string `json:"tenantId"`
		} `json:"access"`
		SignupOutcome string `json:"signupOutcome"`
	}
	postJSON(t, browser, "AuthService/CompleteGoogleSignIn", map[string]any{
		"code": back.Query().Get("code"), "state": back.Query().Get("state")}, &signed)
	require.Equal(t, "SIGN_UP_OUTCOME_TENANT_CREATED", signed.SignupOutcome)
	require.NotNil(t, signed.Access)
	g.token = signed.Access.Token
	g.tenant, err = shareddomain.ParseTenantID(signed.Access.TenantID)
	require.NoError(t, err)
	t.Cleanup(g.removeTrial)
	t.Cleanup(g.releaseConfiguration)
	return g
}

// postJSON calls an unauthenticated AuthService RPC in browser's session.
func postJSON(t *testing.T, c *http.Client, procedure string, body, out any) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	resp, err := c.Post(apiBase+"/atsapbx.v1."+procedure, "application/json", strings.NewReader(string(raw)))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode, procedure)
	require.NoError(t, json.NewDecoder(resp.Body).Decode(out))
}

// removeTrial deletes what the trial left behind, best effort.
func (g *trialGate) removeTrial() {
	ctx := context.Background()
	_ = g.pool.WithTenant(ctx, g.tenant, func(ctx context.Context, tx pgx.Tx) error {
		for _, q := range []string{
			`DELETE FROM placed_call_legs WHERE tenant_id = $1`, `DELETE FROM carrier_routes WHERE tenant_id = $1`,
			`DELETE FROM carrier_trunks WHERE tenant_id = $1`, `DELETE FROM tenant_trials WHERE tenant_id = $1`,
			`DELETE FROM audit_logs WHERE tenant_id = $1`, `DELETE FROM role_bindings WHERE tenant_id = $1`,
			`DELETE FROM principals WHERE tenant_id = $1`,
		} {
			_, _ = tx.Exec(ctx, q, g.tenant.String())
		}
		return nil
	})
	_, _ = g.pool.Unwrap().Exec(ctx, `DELETE FROM tenants WHERE id = $1`, g.tenant.String())
	_, _ = g.pool.Unwrap().Exec(ctx, `DELETE FROM federated_identities WHERE user_id IN (SELECT id FROM users WHERE email = $1)`, g.founder)
	_, _ = g.pool.Unwrap().Exec(ctx, `DELETE FROM users WHERE email = $1`, g.founder)
	_, _ = g.pool.Unwrap().Exec(ctx, `DELETE FROM signup_throttle`)
}

// setOutboundApproved stands in for the platform administrator's approval
// (an RPC that lands in slice 3): the trunk below is added the way an
// approved tenant adds one, then the approval is withdrawn.
func (g *trialGate) setOutboundApproved(t *testing.T, approved bool) {
	t.Helper()
	require.NoError(t, g.pool.WithTenant(context.Background(), g.tenant, func(ctx context.Context, tx pgx.Tx) error {
		q := `UPDATE tenant_trials SET outbound_approved_at = NULL, outbound_approved_by = NULL WHERE tenant_id = $1`
		if approved {
			q = `UPDATE tenant_trials SET outbound_approved_at = NOW() WHERE tenant_id = $1`
		}
		_, err := tx.Exec(ctx, q, g.tenant.String())
		return err
	}))
}

func TestTrialGate_SignedUpTrialIsLimited(t *testing.T) {
	g := newTrialGate(t)
	host := hostAddr(t)
	p := &placementRig{rig: g.rig, host: host}

	// Five extensions, the trial's limit; the sixth is refused.
	type ext struct {
		e      extension
		secret string
	}
	var exts []ext
	for i := 0; i < 5; i++ {
		e, s := g.createExtension(t, uniqueNumber())
		exts = append(exts, ext{e, s})
	}
	body := g.call(t, "PbxService/CreateExtension", g.token, map[string]any{
		"tenantId": g.tenant.String(), "number": uniqueNumber(), "displayName": "sixth",
		"deviceType": "DEVICE_TYPE_SIP", "outboundClass": "OUTBOUND_CLASS_INTERNATIONAL",
	}, nil, http.StatusBadRequest)
	assert.Contains(t, string(body), "Your trial allows 5 extensions", "a 6th extension is refused with the trial text")

	caller, callee := exts[0], exts[1]
	phone := startAgent(t, host, envPort(t, "E2E_PHONE_PORT", 5070), caller.e.AuthUsername)
	registerAgent(t, phone, caller.e.AuthUsername, caller.secret)
	require.Eventually(t, func() bool { return g.registrationStatus(t, caller.e.ExtensionID) == "REGISTRATION_STATUS_REGISTERED" },
		5*time.Second, 200*time.Millisecond)

	t.Run("two calls connect and a third is refused with tenant_limit", func(t *testing.T) {
		other := startAgent(t, host, envPort(t, "E2E_CARRIER_PORT", 5071), callee.e.AuthUsername)
		registerAgent(t, other, callee.e.AuthUsername, callee.secret)
		var live []string
		defer func() {
			for _, id := range live {
				p.hangup(t, id)
			}
		}()
		for i := 0; i < 2; i++ {
			id, _ := p.place(t, caller.e, callee.e.Number, http.StatusOK)
			live = append(live, id)
			require.Eventually(t, func() bool { return p.state(t, id) == "Active" }, 10*time.Second, 200*time.Millisecond,
				"call %d of the trial's 2 connects", i+1)
		}
		var out struct {
			CallID string `json:"callId"`
		}
		raw := p.callAny(t, "PbxService/PlaceCall", map[string]any{
			"tenantId": g.tenant.String(), "extensionId": caller.e.ExtensionID, "destination": callee.e.Number}, &out)
		if out.CallID == "" {
			assert.Contains(t, raw, "limit", "the third call is refused at the trial's limit")
			return
		}
		require.Eventually(t, func() bool { return p.terminationReason(t, out.CallID) == "tenant_limit" }, 10*time.Second, 200*time.Millisecond,
			"the third call ends with tenant_limit")
	})

	t.Run("an internal call connects", func(t *testing.T) {
		target := exts[2]
		other := startAgent(t, host, envPort(t, "E2E_CARRIER_PORT", 5071), target.e.AuthUsername)
		registerAgent(t, other, target.e.AuthUsername, target.secret)
		id, _ := p.place(t, caller.e, target.e.Number, http.StatusOK)
		require.Eventually(t, func() bool { return p.state(t, id) == "Active" }, 10*time.Second, 200*time.Millisecond,
			"an internal call connects on an unapproved trial")
		p.hangup(t, id)
	})

	t.Run("+44 is refused before the engine; the emergency number connects", func(t *testing.T) {
		carrier := startAgent(t, host, envPort(t, "E2E_CARRIER_PORT", 5071), "carrier")
		g.setOutboundApproved(t, true)
		var trunk struct {
			Trunk trunkMsg `json:"trunk"`
		}
		g.call(t, "PbxService/CreateTrunk", g.token, map[string]any{
			"tenantId": g.tenant.String(), "name": "e2e gate carrier", "host": host,
			"port": envPort(t, "E2E_CARRIER_PORT", 5071), "channelLimit": 4,
		}, &trunk, http.StatusOK)
		for _, prefix := range []string{"+44", "11"} {
			g.call(t, "PbxService/CreateRoute", g.token, map[string]any{
				"tenantId": g.tenant.String(), "prefixPattern": prefix, "trunkId": trunk.Trunk.TrunkID,
			}, nil, http.StatusOK)
		}
		g.setOutboundApproved(t, false)

		_, refusal := p.place(t, caller.e, "+442071234567", http.StatusBadRequest)
		assert.Contains(t, refusal, "Outbound calls need approval during your trial")
		assert.Empty(t, carrier.invited(), "the refused call never reached the engine's trunk")

		emergency, _ := p.place(t, caller.e, "112", http.StatusOK)
		require.Eventually(t, func() bool { return p.state(t, emergency) == "Active" }, 10*time.Second, 200*time.Millisecond,
			"the emergency number connects on an unapproved trial")
		assert.NotEmpty(t, carrier.invited(), "the emergency call reached the carrier")
		p.hangup(t, emergency)
	})
}
