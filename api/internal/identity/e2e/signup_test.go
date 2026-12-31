//go:build e2e

package e2e_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
)

// self-signup-google task 1.6, the slice-1 gate, against the dev rig and
// its local OIDC issuer (D-83; api/cmd/oidc-test-issuer), which signs the
// identity named by test_sub/test_email on the authorization URL:
//   - with sign-up off, the RPC is refused;
//   - turned on, a new subject creates a tenant whose administrator lists
//     their tenant and gets a token;
//   - the same subject again signs in;
//   - an existing email is refused.

const (
	reasonUnavailable = 1
	reasonEmailExists = 6
)

type signUpSettings map[string]any

func getSignUpSettings(t *testing.T, w *world) (signUpSettings, string) {
	t.Helper()
	var out struct {
		Settings signUpSettings `json:"settings"`
		Etag     string         `json:"etag"`
	}
	call(t, nil, "IdentityService/GetSignUpSettings", w.opToken, map[string]any{}, &out, http.StatusOK)
	return out.Settings, out.Etag
}

func putSignUpSettings(t *testing.T, w *world, s signUpSettings, etag string) string {
	t.Helper()
	var out struct {
		Etag string `json:"etag"`
	}
	call(t, nil, "IdentityService/UpdateSignUpSettings", w.opToken, map[string]any{"settings": s, "etag": etag}, &out, http.StatusOK)
	return out.Etag
}

// refusalReason reads the SignUpRefusal detail from a Connect JSON error.
// The detail value is the protobuf message; reason is field 1, a varint
// below 128, so its encoding is the two bytes 0x08, reason.
func refusalReason(t *testing.T, body []byte) int {
	t.Helper()
	var e struct {
		Details []struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"details"`
	}
	require.NoError(t, json.Unmarshal(body, &e), "%s", body)
	for _, d := range e.Details {
		if d.Type != "atsapbx.v1.SignUpRefusal" {
			continue
		}
		raw, err := base64.RawStdEncoding.DecodeString(d.Value)
		if err != nil {
			raw, err = base64.StdEncoding.DecodeString(d.Value)
		}
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(raw), 2)
		require.Equal(t, byte(0x08), raw[0])
		return int(raw[1])
	}
	t.Fatalf("no SignUpRefusal detail in %s", body)
	return 0
}

type signedIn struct {
	Access *struct {
		Token    string `json:"token"`
		TenantID string `json:"tenantId"`
	} `json:"access"`
	Memberships []struct {
		TenantID   string   `json:"tenantId"`
		TenantName string   `json:"tenantName"`
		Roles      []string `json:"roles"`
		Trial      bool     `json:"trial"`
		TrialState string   `json:"trialState"`
	} `json:"memberships"`
	SignupOutcome string `json:"signupOutcome"`
}

// consent follows a Begin redirect to the rig's issuer, naming the
// identity it signs, and returns the code and state it redirects back
// with.
func consent(t *testing.T, redirectURL, sub, email string) (code, state string) {
	t.Helper()
	u, err := url.Parse(redirectURL)
	require.NoError(t, err)
	q := u.Query()
	q.Set("test_sub", sub)
	q.Set("test_email", email)
	u.RawQuery = q.Encode()
	noFollow := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Get(u.String())
	require.NoError(t, err, "the rig's oidc-test-issuer must be up (make dev)")
	_ = resp.Body.Close()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	back, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	return back.Query().Get("code"), back.Query().Get("state")
}

// complete posts CompleteGoogleSignIn in the browser session c.
func complete(t *testing.T, c *http.Client, code, state string) (int, []byte) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"code": code, "state": state})
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, appURL+"/atsapbx.v1.AuthService/CompleteGoogleSignIn", bytes.NewReader(raw))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	out, err := c.Do(req)
	require.NoError(t, err)
	defer func() { _ = out.Body.Close() }()
	body, err := io.ReadAll(out.Body)
	require.NoError(t, err)
	return out.StatusCode, body
}

// beginSignUp starts a sign-up in a new browser session and consents.
func beginSignUp(t *testing.T, company, sub, email string) (c *http.Client, code, state string) {
	t.Helper()
	c = browser(t)
	var begun struct {
		RedirectURL string `json:"redirectUrl"`
	}
	call(t, c, "AuthService/BeginGoogleSignUp", "", map[string]any{"companyName": company, "termsVersion": termsVersion, "returnTo": "/"}, &begun, http.StatusOK)
	code, state = consent(t, begun.RedirectURL, sub, email)
	return c, code, state
}

// googleSignUp runs Begin, the issuer's auto-consent and Complete as one
// browser session.
func googleSignUp(t *testing.T, company, sub, email string) (int, []byte) {
	t.Helper()
	c, code, state := beginSignUp(t, company, sub, email)
	return complete(t, c, code, state)
}

const termsVersion = "e2e-1"

// signUpWorld is the suite's fixture with sign-up turned on (limits the
// suite cannot exhaust) and the installation's settings restored after.
type signUpWorld struct {
	*world
	company, sub, founder string
}

func (s signUpWorld) tenantsNamed(t *testing.T, name string) int {
	t.Helper()
	var n int
	require.NoError(t, s.pool.Unwrap().QueryRow(context.Background(), `SELECT count(*) FROM tenants WHERE name = $1`, name).Scan(&n))
	return n
}

func setupSignUp(t *testing.T, enabled bool) signUpWorld {
	t.Helper()
	w := setup(t)
	original, etag := getSignUpSettings(t, w)
	t.Cleanup(func() {
		_, now := getSignUpSettings(t, w)
		putSignUpSettings(t, w, original, now)
	})
	s := signUpWorld{world: w, company: "E2E Signup " + w.run, sub: "e2e-sub-" + w.run, founder: w.email("founder")}
	t.Cleanup(func() {
		for _, suffix := range []string{"", " again", " taken"} {
			removeSignedUp(w, s.company+suffix, s.founder)
		}
	})
	next := signUpSettings{}
	for k, v := range original {
		next[k] = v
	}
	next["enabled"] = enabled
	if enabled {
		next["termsUrl"] = "https://example.test/terms"
		next["termsVersion"] = termsVersion
		next["perAddressBeginsPerHour"] = 1000
		next["perAddressTrialsPerDay"] = 1000
		next["globalTrialsPerHour"] = 1000
		next["globalTrialsPerDay"] = 1000
	}
	putSignUpSettings(t, w, next, etag)
	return s
}

func TestSignUp_OffRefused(t *testing.T) {
	s := setupSignUp(t, false)
	_, body := call(t, browser(t), "AuthService/BeginGoogleSignUp", "",
		map[string]any{"companyName": s.company, "termsVersion": termsVersion, "returnTo": "/"}, nil, http.StatusBadRequest)
	assert.Equal(t, reasonUnavailable, refusalReason(t, body))
	assert.Zero(t, s.tenantsNamed(t, s.company))
}

// newTenant signs s's subject up and checks the outcome.
func (s signUpWorld) newTenant(t *testing.T) signedIn {
	t.Helper()
	status, body := googleSignUp(t, s.company, s.sub, s.founder)
	require.Equal(t, http.StatusOK, status, "%s", body)
	var out signedIn
	require.NoError(t, json.Unmarshal(body, &out))
	require.NotNil(t, out.Access)
	s.secrets = append(s.secrets, out.Access.Token)
	return out
}

func TestSignUp_NewSubjectGetsTenantAndToken(t *testing.T) {
	s := setupSignUp(t, true)
	first := s.newTenant(t)
	assert.Equal(t, "SIGN_UP_OUTCOME_TENANT_CREATED", first.SignupOutcome)
	require.NotEmpty(t, first.Access.Token)
	require.Len(t, first.Memberships, 1)
	m := first.Memberships[0]
	assert.Equal(t, s.company, m.TenantName)
	assert.Equal(t, first.Access.TenantID, m.TenantID)
	assert.Contains(t, m.Roles, "TENANT_ADMIN")
	assert.True(t, m.Trial)
	assert.Equal(t, "TRIAL_STATE_ACTIVE", m.TrialState)

	// The token works: the administrator lists their own tenant's people.
	var listed struct {
		Principals []struct {
			Principal struct {
				Email string `json:"email"`
				Role  string `json:"role"`
			} `json:"principal"`
		} `json:"principals"`
	}
	call(t, nil, "IdentityService/ListPrincipals", first.Access.Token, map[string]any{"tenantId": m.TenantID}, &listed, http.StatusOK)
	require.Len(t, listed.Principals, 1)
	assert.Equal(t, s.founder, listed.Principals[0].Principal.Email)
	assert.Equal(t, "TENANT_ADMIN", listed.Principals[0].Principal.Role)
}

func TestSignUp_ReplayCreatesNoSecondTenant(t *testing.T) {
	s := setupSignUp(t, true)
	c, code, state := beginSignUp(t, s.company, s.sub, s.founder)
	status, body := complete(t, c, code, state)
	require.Equal(t, http.StatusOK, status, "%s", body)

	status, body = complete(t, c, code, state)
	assert.NotEqual(t, http.StatusOK, status, "a replayed callback: %s", body)
	assert.Equal(t, 1, s.tenantsNamed(t, s.company))
}

func TestSignUp_SameSubjectSignsIn(t *testing.T) {
	s := setupSignUp(t, true)
	first := s.newTenant(t)

	status, body := googleSignUp(t, s.company+" again", s.sub, s.founder)
	require.Equal(t, http.StatusOK, status, "%s", body)
	var again signedIn
	require.NoError(t, json.Unmarshal(body, &again))
	assert.Equal(t, "SIGN_UP_OUTCOME_EXISTING_ACCOUNT_SIGNED_IN", again.SignupOutcome)
	require.Len(t, again.Memberships, 1)
	assert.Equal(t, first.Memberships[0].TenantID, again.Memberships[0].TenantID)
	assert.Zero(t, s.tenantsNamed(t, s.company+" again"))
}

func TestSignUp_ExistingEmailRefused(t *testing.T) {
	s := setupSignUp(t, true)
	// The operator's address already has an account (with a password).
	status, body := googleSignUp(t, s.company+" taken", "e2e-other-"+s.run, s.email("op"))
	assert.Equal(t, http.StatusBadRequest, status, "%s", body)
	assert.Equal(t, reasonEmailExists, refusalReason(t, body))
	assert.Zero(t, s.tenantsNamed(t, s.company+" taken"))
}

func TestSignUp_SignInStateUnknownSubjectRefused(t *testing.T) {
	s := setupSignUp(t, true)
	c := browser(t)
	var begun struct {
		RedirectURL string `json:"redirectUrl"`
	}
	call(t, c, "AuthService/BeginGoogleSignIn", "", map[string]any{"returnTo": "/"}, &begun, http.StatusOK)
	code, state := consent(t, begun.RedirectURL, s.sub, s.founder)
	status, body := complete(t, c, code, state)
	assert.NotEqual(t, http.StatusOK, status, "%s", body)

	var people int
	require.NoError(t, s.pool.Unwrap().QueryRow(context.Background(), `SELECT count(*) FROM users WHERE email = $1`, s.founder).Scan(&people))
	assert.Zero(t, people, "signing in never creates a person")
}

// removeSignedUp deletes the tenant and person the sign-up created, rows
// that reference them first, and the throttle rows the suite wrote.
func removeSignedUp(w *world, company, email string) {
	ctx := context.Background()
	rows, err := w.pool.Unwrap().Query(ctx, `SELECT id FROM tenants WHERE name = $1`, company)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		tenant, err := shareddomain.ParseTenantID(id)
		if err != nil {
			continue
		}
		_ = w.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
			for _, q := range []string{
				`DELETE FROM tenant_trials WHERE tenant_id = $1`, `DELETE FROM audit_logs WHERE tenant_id = $1`,
				`DELETE FROM role_bindings WHERE tenant_id = $1`, `DELETE FROM principals WHERE tenant_id = $1`,
			} {
				_, _ = tx.Exec(ctx, q, id)
			}
			return nil
		})
		_, _ = w.pool.Unwrap().Exec(ctx, `DELETE FROM tenants WHERE id = $1`, id)
	}
	_, _ = w.pool.Unwrap().Exec(ctx, `DELETE FROM federated_identities WHERE user_id IN (SELECT id FROM users WHERE email = $1)`, email)
	_, _ = w.pool.Unwrap().Exec(ctx, `DELETE FROM users WHERE email = $1`, email)
	_, _ = w.pool.Unwrap().Exec(ctx, `DELETE FROM signup_throttle`)
}
