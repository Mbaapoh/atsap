//go:build e2e

package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// scopedMember is a person with one membership in the test tenant and a
// token obtained through the real AuthenticateUser RPC.
type scopedMember struct {
	token     string
	principal shareddomain.PrincipalID
}

// seedMember seeds a person and a membership with the given role, then
// signs in over the public API.
func seedMember(t *testing.T, ctx context.Context, pool *corepostgres.Pool, tenant shareddomain.TenantID, role string) scopedMember {
	t.Helper()
	principal := shareddomain.NewPrincipalID()
	email := fmt.Sprintf("e2e-%s-%d@e2e.invalid", strings.ToLower(role), time.Now().UnixNano())
	var userID string
	require.NoError(t, pool.Unwrap().QueryRow(ctx,
		`INSERT INTO users (email, display_name) VALUES ($1, 'e2e member') RETURNING id`, email).Scan(&userID))
	_, err := pool.Unwrap().Exec(ctx,
		`INSERT INTO user_credentials (user_id, kind, secret) VALUES ($1, 'password', $2)`, userID, fixtureOperatorHash)
	require.NoError(t, err)
	t.Cleanup(func() {
		cctx := context.Background()
		p, err := corepostgres.Open(cctx, pgURL)
		if err != nil {
			return
		}
		defer p.Close()
		_ = p.WithTenant(cctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, _ = tx.Exec(ctx, `DELETE FROM role_bindings WHERE principal_id = $1`, principal.String())
			_, err := tx.Exec(ctx, `DELETE FROM principals WHERE id = $1`, principal.String())
			return err
		})
		_, _ = p.Unwrap().Exec(cctx, `DELETE FROM users WHERE id = $1`, userID)
	})
	require.NoError(t, pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO principals (id, tenant_id, user_id, role, status) VALUES ($1,$2,$3,$4,'ACTIVE')`,
			principal.String(), tenant.String(), userID, role); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`INSERT INTO role_bindings (principal_id, tenant_id, role, scope) VALUES ($1,$2,$3,'tenant')`,
			principal.String(), tenant.String(), role)
		return err
	}))

	status, body := postJSON(t, ctx, "/atsapbx.v1.IdentityService/AuthenticateUser", "",
		fmt.Sprintf(`{"tenantId":%q,"username":%q,"password":%q}`, tenant.String(), email, fixtureOperatorPassword))
	require.Equal(t, http.StatusOK, status, string(body))
	var parsed struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(body, &parsed))
	require.NotEmpty(t, parsed.Token)
	return scopedMember{token: parsed.Token, principal: principal}
}

func postJSON(t *testing.T, ctx context.Context, path, token, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, appAPI+path, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := e2eHTTP.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, out
}

// seedCallOn writes a terminated call, with a participant attributed to
// principal when one is given, as the telephony core stores it.
func seedCallOn(t *testing.T, ctx context.Context, pool *corepostgres.Pool, tenant shareddomain.TenantID, from, to string, principal *shareddomain.PrincipalID) shareddomain.CallID {
	t.Helper()
	id := shareddomain.NewCallID()
	started := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	require.NoError(t, pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO calls (id, tenant_id, direction, state, source_number, dest_number, started_at, ended_at, termination_reason)
			VALUES ($1,$2,'INTERNAL','Terminated',$3,$4,$5,$6,'normal clearing')`,
			id.String(), tenant.String(), from, to, started, started.Add(30*time.Second)); err != nil {
			return err
		}
		var pid any
		if principal != nil {
			pid = principal.String()
		}
		_, err := tx.Exec(ctx, `INSERT INTO call_participants (id, tenant_id, call_id, role, endpoint_uri, principal_id, state, joined_at)
			VALUES ($1,$2,$3,'CALLER','PJSIP/e_x',$4,'Disconnected',$5)`,
			shareddomain.NewParticipantID().String(), tenant.String(), id.String(), pid, started)
		return err
	}))
	return id
}

// TestCalls_AgentSeesOwnCallsOnly proves, through the running app's public
// ConnectRPC path, spec scenarios "An agent lists only the calls they took
// part in", "An agent reads a call they took part in", "An agent's query
// for a colleague's call looks like a miss", "A supervisor or
// administrator lists the tenant's calls" and "A supervisor reads any call
// of the tenant" (calls-role-scoping).
func TestCalls_AgentSeesOwnCallsOnly(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pool, err := corepostgres.Open(ctx, pgURL)
	require.NoError(t, err)
	defer pool.Close()
	tenant := shareddomain.NewTenantID()
	_, err = pool.Unwrap().Exec(ctx,
		`INSERT INTO tenants (id, name, status) VALUES ($1,'e2e-calls-scope','ACTIVE') ON CONFLICT (id) DO NOTHING`, tenant.String())
	require.NoError(t, err)

	agent := seedMember(t, ctx, pool, tenant, "AGENT")
	colleague := seedMember(t, ctx, pool, tenant, "AGENT")
	supervisor := seedMember(t, ctx, pool, tenant, "SUPERVISOR")
	admin := seedMember(t, ctx, pool, tenant, "TENANT_ADMIN")

	own := seedCallOn(t, ctx, pool, tenant, "1001", "1002", &agent.principal)
	theirs := seedCallOn(t, ctx, pool, tenant, "1003", "1004", &colleague.principal)
	carrier := seedCallOn(t, ctx, pool, tenant, "+442071234567", "1005", nil)

	list := func(token string) []string {
		status, body := postJSON(t, ctx, "/atsapbx.v1.TelephonyService/ListCalls", token,
			fmt.Sprintf(`{"tenantId":%q}`, tenant.String()))
		require.Equal(t, http.StatusOK, status, string(body))
		var parsed struct {
			Calls []struct {
				CallID string `json:"callId"`
			} `json:"calls"`
		}
		require.NoError(t, json.Unmarshal(body, &parsed))
		var ids []string
		for _, c := range parsed.Calls {
			ids = append(ids, c.CallID)
		}
		return ids
	}
	get := func(token string, id string) (int, string) {
		status, body := postJSON(t, ctx, "/atsapbx.v1.TelephonyService/GetCall", token,
			fmt.Sprintf(`{"tenantId":%q,"callId":%q}`, tenant.String(), id))
		return status, string(body)
	}

	assert.Equal(t, []string{own.String()}, list(agent.token), "an agent lists only the call they took part in")
	assert.Equal(t, []string{theirs.String()}, list(colleague.token))
	all := []string{own.String(), theirs.String(), carrier.String()}
	assert.ElementsMatch(t, all, list(supervisor.token), "a supervisor lists the tenant")
	assert.ElementsMatch(t, all, list(admin.token), "an administrator lists the tenant")

	status, body := get(agent.token, own.String())
	assert.Equal(t, http.StatusOK, status, body)
	assert.Contains(t, body, own.String(), "an agent reads a call they took part in")

	colleagueStatus, colleagueBody := get(agent.token, theirs.String())
	unknownStatus, unknownBody := get(agent.token, shareddomain.NewCallID().String())
	carrierStatus, carrierBody := get(agent.token, carrier.String())
	assert.Equal(t, http.StatusNotFound, unknownStatus, unknownBody)
	assert.Equal(t, unknownStatus, colleagueStatus, "a colleague's call looks like a miss")
	assert.Equal(t, unknownBody, colleagueBody, "same body for a colleague's call and an unknown id")
	assert.Equal(t, unknownStatus, carrierStatus)
	assert.Equal(t, unknownBody, carrierBody, "an unattributed carrier call is a miss for an agent")

	for name, token := range map[string]string{"supervisor": supervisor.token, "admin": admin.token} {
		for _, id := range []shareddomain.CallID{own, theirs, carrier} {
			status, body := get(token, id.String())
			assert.Equal(t, http.StatusOK, status, name+": "+body)
			assert.Contains(t, body, id.String(), name)
		}
	}

	t.Cleanup(func() {
		cctx := context.Background()
		p, err := corepostgres.Open(cctx, pgURL)
		if err != nil {
			return
		}
		defer p.Close()
		_ = p.WithTenant(cctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM calls WHERE tenant_id = $1`, tenant.String())
			return err
		})
	})
}
