package rpc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/genproto/atsapbx/v1/atsapbxv1connect"
)

// TestTrialContract_EveryRPCIsMountedAndImplemented is the contract wire
// test of self-signup-google task 3.0c, updated by 3.4: the five trial
// RPCs are reachable through the generated client at their public
// procedure paths, over HTTP, and are implemented: without a token each is
// refused as UNAUTHENTICATED (never UNIMPLEMENTED or an unknown route).
func TestTrialContract_EveryRPCIsMountedAndImplemented(t *testing.T) {
	e := newAuthEnv(t)
	mux := http.NewServeMux()
	mux.Handle(atsapbxv1connect.NewIdentityServiceHandler(e.h))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	identity := atsapbxv1connect.NewIdentityServiceClient(srv.Client(), srv.URL)
	ctx := context.Background()
	const tenant = "00000000-0000-0000-0000-000000000001"

	calls := map[string]struct {
		procedure, want string
		call            func() error
	}{
		"ListTrials": {atsapbxv1connect.IdentityServiceListTrialsProcedure, "/atsapbx.v1.IdentityService/ListTrials", func() error {
			_, err := identity.ListTrials(ctx, connect.NewRequest(&atsapbxv1.ListTrialsRequest{State: atsapbxv1.TrialState_TRIAL_STATE_EXPIRED, Limit: 50}))
			return err
		}},
		"ApproveTrialOutbound": {atsapbxv1connect.IdentityServiceApproveTrialOutboundProcedure, "/atsapbx.v1.IdentityService/ApproveTrialOutbound", func() error {
			_, err := identity.ApproveTrialOutbound(ctx, connect.NewRequest(&atsapbxv1.ApproveTrialOutboundRequest{TenantId: tenant, Etag: "1"}))
			return err
		}},
		"ExtendTrial": {atsapbxv1connect.IdentityServiceExtendTrialProcedure, "/atsapbx.v1.IdentityService/ExtendTrial", func() error {
			_, err := identity.ExtendTrial(ctx, connect.NewRequest(&atsapbxv1.ExtendTrialRequest{TenantId: tenant, Etag: "1", Days: 7}))
			return err
		}},
		"EndTrial": {atsapbxv1connect.IdentityServiceEndTrialProcedure, "/atsapbx.v1.IdentityService/EndTrial", func() error {
			_, err := identity.EndTrial(ctx, connect.NewRequest(&atsapbxv1.EndTrialRequest{TenantId: tenant, Etag: "1"}))
			return err
		}},
		"ConvertTrial": {atsapbxv1connect.IdentityServiceConvertTrialProcedure, "/atsapbx.v1.IdentityService/ConvertTrial", func() error {
			_, err := identity.ConvertTrial(ctx, connect.NewRequest(&atsapbxv1.ConvertTrialRequest{TenantId: tenant, Etag: "1"}))
			return err
		}},
	}
	for name, c := range calls {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, c.want, c.procedure, "the public procedure path")
			err := c.call()
			require.Error(t, err)
			assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err), "%s is mounted, implemented and authenticated: %v", name, err)
		})
	}
	assert.Len(t, calls, 5)
}

// TestTrialContract_Shapes pins the contract's promises: every mutation
// takes tenant_id and etag and returns the trial with its new etag, the
// list filters by state, and no trial message carries an engine
// identifier or a secret.
func TestTrialContract_Shapes(t *testing.T) {
	mutations := map[protoreflect.MessageDescriptor]protoreflect.MessageDescriptor{
		(&atsapbxv1.ApproveTrialOutboundRequest{}).ProtoReflect().Descriptor(): (&atsapbxv1.ApproveTrialOutboundResponse{}).ProtoReflect().Descriptor(),
		(&atsapbxv1.ExtendTrialRequest{}).ProtoReflect().Descriptor():          (&atsapbxv1.ExtendTrialResponse{}).ProtoReflect().Descriptor(),
		(&atsapbxv1.EndTrialRequest{}).ProtoReflect().Descriptor():             (&atsapbxv1.EndTrialResponse{}).ProtoReflect().Descriptor(),
		(&atsapbxv1.ConvertTrialRequest{}).ProtoReflect().Descriptor():         (&atsapbxv1.ConvertTrialResponse{}).ProtoReflect().Descriptor(),
	}
	for req, resp := range mutations {
		assert.NotNil(t, req.Fields().ByName("tenant_id"), "%s.tenant_id", req.Name())
		assert.NotNil(t, req.Fields().ByName("etag"), "%s.etag", req.Name())
		assert.NotNil(t, resp.Fields().ByName("trial"), "%s.trial", resp.Name())
		assert.NotNil(t, resp.Fields().ByName("etag"), "%s.etag", resp.Name())
	}
	assert.NotNil(t, (&atsapbxv1.ExtendTrialRequest{}).ProtoReflect().Descriptor().Fields().ByName("days"))
	list := (&atsapbxv1.ListTrialsRequest{}).ProtoReflect().Descriptor().Fields()
	for _, f := range []protoreflect.Name{"state", "limit", "offset"} {
		assert.NotNil(t, list.ByName(f), "ListTrialsRequest.%s", f)
	}

	forbidden := []string{"channel", "asterisk", "ari", "endpoint", "pjsip", "token", "secret", "digest", "subject", "password"}
	for _, m := range []protoreflect.MessageDescriptor{
		(&atsapbxv1.Trial{}).ProtoReflect().Descriptor(),
		(&atsapbxv1.ListTrialsResponse{}).ProtoReflect().Descriptor(),
	} {
		fields := m.Fields()
		for i := range fields.Len() {
			name := string(fields.Get(i).Name())
			for _, bad := range forbidden {
				assert.NotContains(t, name, bad, "%s.%s", m.Name(), name)
			}
		}
	}
}
