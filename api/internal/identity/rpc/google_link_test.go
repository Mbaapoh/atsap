package rpc_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/identity/application"
	"atsap-api/internal/identity/ports"
	"atsap-api/internal/identity/rpc"
)

// TestGoogleLink_RPCsShowAndUnlinkTheCallersOwnLink walks the Account
// page's calls: no link, a link with its email and date, a refused wrong
// password (INVALID_ARGUMENT, never UNAUTHENTICATED, so the console keeps
// the session), the unlink, then NOT_FOUND for a second unlink.
func TestGoogleLink_RPCsShowAndUnlinkTheCallersOwnLink(t *testing.T) {
	e := newAuthEnv(t)
	tenant := e.seedTenant(t, "Acme")
	ana := e.seedUser(t, tenant, "ana", "correct horse battery", "AGENT", "")
	g := &rpcFakeGoogle{assertion: ports.FederatedAssertion{
		Issuer: "https://accounts.example.test", Subject: "google-sub", Email: "ana.personal@gmail.com", EmailVerified: true,
	}}
	h := rpc.NewAuthHandler(e.svc.WithGoogle(g, "https://accounts.example.test"), rpc.SourceResolver{}, false)

	none, err := h.GetGoogleLink(ana.ctx, connect.NewRequest(&atsapbxv1.GetGoogleLinkRequest{}))
	require.NoError(t, err)
	assert.False(t, none.Msg.GetLinked())
	assert.Empty(t, none.Msg.GetEmail())
	assert.Nil(t, none.Msg.GetLinkedAt())
	assert.True(t, none.Msg.GetPasswordSet())

	begin, err := h.BeginGoogleLink(ana.ctx, connect.NewRequest(&atsapbxv1.BeginGoogleLinkRequest{CurrentPassword: "correct horse battery", ReturnTo: "/account"}))
	require.NoError(t, err)
	_, err = h.CompleteGoogleLink(ana.ctx, connect.NewRequest(&atsapbxv1.CompleteGoogleLinkRequest{Code: "c", State: googleState(t, begin.Msg.GetRedirectUrl())}))
	require.NoError(t, err)

	linked, err := h.GetGoogleLink(ana.ctx, connect.NewRequest(&atsapbxv1.GetGoogleLinkRequest{}))
	require.NoError(t, err)
	assert.True(t, linked.Msg.GetLinked())
	assert.Equal(t, "ana.personal@gmail.com", linked.Msg.GetEmail())
	assert.WithinDuration(t, e.now, linked.Msg.GetLinkedAt().AsTime(), 0)

	_, err = h.UnlinkGoogle(ana.ctx, connect.NewRequest(&atsapbxv1.UnlinkGoogleRequest{CurrentPassword: "wrong"}))
	requireCode(t, err, connect.CodeInvalidArgument)
	var wrong *connect.Error
	require.ErrorAs(t, err, &wrong)
	assert.Equal(t, "current password is not correct", wrong.Message())

	_, err = h.UnlinkGoogle(ana.ctx, connect.NewRequest(&atsapbxv1.UnlinkGoogleRequest{CurrentPassword: "correct horse battery"}))
	require.NoError(t, err)
	after, err := h.GetGoogleLink(ana.ctx, connect.NewRequest(&atsapbxv1.GetGoogleLinkRequest{}))
	require.NoError(t, err)
	assert.False(t, after.Msg.GetLinked())

	_, err = h.UnlinkGoogle(ana.ctx, connect.NewRequest(&atsapbxv1.UnlinkGoogleRequest{CurrentPassword: "correct horse battery"}))
	requireCode(t, err, connect.CodeNotFound)

	// No token: refused before anything is read.
	_, err = h.GetGoogleLink(context.Background(), connect.NewRequest(&atsapbxv1.GetGoogleLinkRequest{}))
	requireCode(t, err, connect.CodeUnauthenticated)
	_, err = h.UnlinkGoogle(context.Background(), connect.NewRequest(&atsapbxv1.UnlinkGoogleRequest{CurrentPassword: "x"}))
	requireCode(t, err, connect.CodeUnauthenticated)
}

// TestGoogleLink_UnlinkRefusedWithoutAPassword: a person with no password
// (a self sign-up owner) keeps Google, their only way in, with the
// contract's FAILED_PRECONDITION text.
func TestGoogleLink_UnlinkRefusedWithoutAPassword(t *testing.T) {
	e := newAuthEnv(t)
	tenant := e.seedTenant(t, "Acme")
	p, err := e.svc.ProvisionPrincipal(context.Background(), application.SystemActor(), tenant.ID, "owner@example.test", "owner", "", "TENANT_ADMIN")
	require.NoError(t, err)
	u, err := e.st.GetUserByEmail(context.Background(), "owner@example.test")
	require.NoError(t, err)
	require.Nil(t, u.Password)
	require.NoError(t, e.st.LinkFederatedIdentity(context.Background(), ports.FederatedIdentity{
		Issuer: application.GoogleIssuer, Subject: "google-owner", Email: "owner@gmail.com", UserID: u.ID, LinkedAt: e.now,
	}))
	ctx := application.WithTenantContext(context.Background(), &ports.TenantContext{TenantID: tenant.ID, PrincipalID: p.ID, UserID: u.ID})
	h := rpc.NewAuthHandler(e.svc, rpc.SourceResolver{}, false)

	st, err := h.GetGoogleLink(ctx, connect.NewRequest(&atsapbxv1.GetGoogleLinkRequest{}))
	require.NoError(t, err)
	assert.True(t, st.Msg.GetLinked())
	assert.False(t, st.Msg.GetPasswordSet())

	_, err = h.UnlinkGoogle(ctx, connect.NewRequest(&atsapbxv1.UnlinkGoogleRequest{}))
	requireCode(t, err, connect.CodeFailedPrecondition)
	var cerr *connect.Error
	require.ErrorAs(t, err, &cerr)
	assert.Equal(t, "set a password before unlinking Google: it is your only way to sign in", cerr.Message())
	still, err := h.GetGoogleLink(ctx, connect.NewRequest(&atsapbxv1.GetGoogleLinkRequest{}))
	require.NoError(t, err)
	assert.True(t, still.Msg.GetLinked())
}
