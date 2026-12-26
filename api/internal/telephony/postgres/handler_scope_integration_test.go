//go:build integration

package postgres_test

import (
	"context"
	"crypto/ed25519"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/genproto/atsapbx/v1/atsapbxv1connect"
	identityapp "atsap-api/internal/identity/application"
	identityports "atsap-api/internal/identity/ports"
	identitypostgres "atsap-api/internal/identity/postgres"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/application"
	telephonypostgres "atsap-api/internal/telephony/postgres"
	"atsap-api/internal/telephony/rpc"
)

// roleRig is TelephonyService mounted as main.go mounts it — the real
// identity service behind the real auth interceptor — over atsapbx_test,
// with one tenant holding an agent, a colleague agent, a supervisor and
// an administrator, each signed in.
type roleRig struct {
	client                              atsapbxv1connect.TelephonyServiceClient
	tenant, other                       shareddomain.TenantID
	agent, colleague, supervisor, admin string // bearer tokens
	agentID, colleagueID                shareddomain.PrincipalID
	store                               *telephonypostgres.CallStore
}

func newRoleRig(t *testing.T) *roleRig {
	t.Helper()
	databaseURL := testDatabaseURL(t)
	resetSchema(t, databaseURL)
	ctx := context.Background()
	pool, err := corepostgres.Open(ctx, databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	_, priv, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	issuer, err := identityapp.NewTokenIssuer(priv, identityapp.DefaultTokenLifetime)
	require.NoError(t, err)
	idStore := identitypostgres.NewStore(pool)
	uncapped := identityports.TenantCapFunc(func(context.Context) (int, error) { return 0, nil })
	svc := identityapp.NewService(identityapp.StoresOf(idStore), uncapped, identityapp.NewPasswordHasher(), issuer,
		slog.New(slog.NewTextHandler(io.Discard, nil)))

	tenant, err := svc.ProvisionTenant(ctx, identityapp.SystemActor(), "Acme", "EU")
	require.NoError(t, err)
	other, err := svc.ProvisionTenant(ctx, identityapp.SystemActor(), "Other", "EU")
	require.NoError(t, err)
	const password = "correct horse battery"
	signIn := func(email, role string) (string, shareddomain.PrincipalID) {
		p, err := svc.ProvisionPrincipal(ctx, identityapp.SystemActor(), tenant.ID, email, email, password, role)
		require.NoError(t, err)
		tok, err := svc.AuthenticateUser(ctx, tenant.ID, email, password)
		require.NoError(t, err)
		return tok.Token, p.ID
	}
	r := &roleRig{tenant: tenant.ID, other: other.ID, store: telephonypostgres.NewCallStore(pool)}
	r.agent, r.agentID = signIn("agent@example.test", "AGENT")
	r.colleague, r.colleagueID = signIn("colleague@example.test", "AGENT")
	r.supervisor, _ = signIn("supervisor@example.test", "SUPERVISOR")
	r.admin, _ = signIn("admin@example.test", "TENANT_ADMIN")

	interceptor := identityapp.NewAuthInterceptor(svc, rpc.TenantID).ExemptProcedure(identityapp.AuthenticateUserProcedure)
	path, handler := atsapbxv1connect.NewTelephonyServiceHandler(
		rpc.NewTelephonyHandler(application.NewCallQueries(r.store, r.store)), connect.WithInterceptors(interceptor))
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	r.client = atsapbxv1connect.NewTelephonyServiceClient(srv.Client(), srv.URL)
	return r
}

func bearer[T any](msg *T, token string) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+token)
	return req
}

func TestTelephonyHandler_ListCallsByRole(t *testing.T) {
	r := newRoleRig(t)
	ctx := context.Background()
	s := seedScopedCallsFor(t, r.store, r.tenant, time.Now().UTC().Truncate(time.Second), r.agentID, r.colleagueID)

	list := func(token string) []string {
		res, err := r.client.ListCalls(ctx, bearer(&atsapbxv1.ListCallsRequest{TenantId: r.tenant.String()}, token))
		require.NoError(t, err)
		var out []string
		for _, c := range res.Msg.GetCalls() {
			out = append(out, c.GetCallId())
		}
		return out
	}
	assert.Equal(t, []string{s.live.ID.String(), s.own.ID.String()}, list(r.agent), "an agent lists only their own calls, in flight included")
	assert.Equal(t, []string{s.colleagues.ID.String()}, list(r.colleague))
	all := []string{s.live.ID.String(), s.carrier.ID.String(), s.colleagues.ID.String(), s.own.ID.String()}
	assert.Equal(t, all, list(r.supervisor), "a supervisor lists the tenant")
	assert.Equal(t, all, list(r.admin), "an administrator lists the tenant")

	res, err := r.client.ListCalls(ctx, bearer(&atsapbxv1.ListCallsRequest{TenantId: r.tenant.String(), State: "Terminated"}, r.agent))
	require.NoError(t, err)
	require.Len(t, res.Msg.GetCalls(), 1, "filters apply within the agent's scope")
	assert.Equal(t, s.own.ID.String(), res.Msg.GetCalls()[0].GetCallId())
}

func TestTelephonyHandler_GetCallByRole(t *testing.T) {
	r := newRoleRig(t)
	ctx := context.Background()
	s := seedScopedCallsFor(t, r.store, r.tenant, time.Now().UTC().Truncate(time.Second), r.agentID, r.colleagueID)
	foreign := seedScopedCallsFor(t, r.store, r.other, time.Now().UTC().Truncate(time.Second), shareddomain.NewPrincipalID(), shareddomain.NewPrincipalID())

	get := func(id shareddomain.CallID, token string) (*atsapbxv1.GetCallResponse, error) {
		res, err := r.client.GetCall(ctx, bearer(&atsapbxv1.GetCallRequest{TenantId: r.tenant.String(), CallId: id.String()}, token))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}

	own, err := get(s.own.ID, r.agent)
	require.NoError(t, err, "an agent reads a call they took part in")
	assert.Equal(t, s.own.ID.String(), own.GetCallId())

	_, notOn := get(s.colleagues.ID, r.agent)
	_, unknown := get(shareddomain.NewCallID(), r.agent)
	_, foreignErr := get(foreign.own.ID, r.agent)
	for name, err := range map[string]error{"not a participant": notOn, "unknown": unknown, "foreign": foreignErr} {
		require.Error(t, err, name)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err), name)
		assert.Equal(t, "not_found: call not found", err.Error(), name)
	}

	for name, token := range map[string]string{"supervisor": r.supervisor, "admin": r.admin} {
		for _, c := range []shareddomain.CallID{s.own.ID, s.colleagues.ID, s.carrier.ID} {
			got, err := get(c, token)
			require.NoError(t, err, name)
			assert.Equal(t, c.String(), got.GetCallId(), name)
		}
	}
}
