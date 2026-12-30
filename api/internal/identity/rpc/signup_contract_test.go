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
	"atsap-api/internal/identity/rpc"
)

// TestSignUpContract_EveryRPCIsMounted is the contract wire test of
// self-signup-google task 1.2c, updated by 1.4: the three new RPCs are
// reachable through the generated clients at their public procedure paths,
// over HTTP, and are implemented: without sign-up stores BeginGoogleSignUp
// is FAILED_PRECONDITION (unavailable), and the settings RPCs need a token.
func TestSignUpContract_EveryRPCIsMounted(t *testing.T) {
	e := newAuthEnv(t)
	mux := http.NewServeMux()
	mux.Handle(atsapbxv1connect.NewAuthServiceHandler(e.auth))
	mux.Handle(atsapbxv1connect.NewIdentityServiceHandler(e.h))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	auth := atsapbxv1connect.NewAuthServiceClient(srv.Client(), srv.URL)
	identity := atsapbxv1connect.NewIdentityServiceClient(srv.Client(), srv.URL)
	ctx := context.Background()

	calls := map[string]struct {
		procedure, want string
		code            connect.Code
		call            func() error
	}{
		"BeginGoogleSignUp": {atsapbxv1connect.AuthServiceBeginGoogleSignUpProcedure, "/atsapbx.v1.AuthService/BeginGoogleSignUp", connect.CodeFailedPrecondition, func() error {
			_, err := auth.BeginGoogleSignUp(ctx, connect.NewRequest(&atsapbxv1.BeginGoogleSignUpRequest{
				CompanyName: "Acme Dental", TermsVersion: "2026-12", ReturnTo: "/",
			}))
			return err
		}},
		"GetSignUpSettings": {atsapbxv1connect.IdentityServiceGetSignUpSettingsProcedure, "/atsapbx.v1.IdentityService/GetSignUpSettings", connect.CodeUnauthenticated, func() error {
			_, err := identity.GetSignUpSettings(ctx, connect.NewRequest(&atsapbxv1.GetSignUpSettingsRequest{}))
			return err
		}},
		"UpdateSignUpSettings": {atsapbxv1connect.IdentityServiceUpdateSignUpSettingsProcedure, "/atsapbx.v1.IdentityService/UpdateSignUpSettings", connect.CodeUnauthenticated, func() error {
			_, err := identity.UpdateSignUpSettings(ctx, connect.NewRequest(&atsapbxv1.UpdateSignUpSettingsRequest{
				Settings: &atsapbxv1.SignUpSettings{TrialDays: 14}, Etag: "1",
			}))
			return err
		}},
	}
	for name, c := range calls {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, c.want, c.procedure, "the public procedure path")
			err := c.call()
			require.Error(t, err)
			assert.Equal(t, c.code, connect.CodeOf(err), "%s is implemented (never UNIMPLEMENTED or an unknown route): %v", name, err)
		})
	}
	assert.Len(t, calls, 3)

	// BeginGoogleSignUp is public; the settings RPCs are not.
	assert.Contains(t, rpc.AuthPublicProcedures, atsapbxv1connect.AuthServiceBeginGoogleSignUpProcedure)
}

// TestSignUpContract_RefusalAndSettingsCarryNoSecrets pins the contract's
// promise that no sign-up message carries an email, token, code, state,
// verifier or nonce, and that an unverified email has no reason of its own.
func TestSignUpContract_RefusalAndSettingsCarryNoSecrets(t *testing.T) {
	forbidden := map[string]bool{"email": true, "token": true, "code": true, "state": true, "verifier": true, "nonce": true, "secret": true}
	for _, m := range []protoreflect.MessageDescriptor{
		(&atsapbxv1.SignUpRefusal{}).ProtoReflect().Descriptor(),
		(&atsapbxv1.BeginGoogleSignUpResponse{}).ProtoReflect().Descriptor(),
		(&atsapbxv1.SignUpSettings{}).ProtoReflect().Descriptor(),
	} {
		fields := m.Fields()
		for i := range fields.Len() {
			assert.False(t, forbidden[string(fields.Get(i).Name())], "%s.%s", m.Name(), fields.Get(i).Name())
		}
	}
	for _, v := range []string{"EMAIL_UNVERIFIED", "UNVERIFIED"} {
		_, ok := atsapbxv1.SignUpRefusalReason_value["SIGN_UP_REFUSAL_REASON_"+v]
		assert.False(t, ok, "an unverified email is answered as a refused Google sign-in, with no reason of its own")
	}
	// The outcome and the trial fields are additive on existing messages.
	assert.NotNil(t, (&atsapbxv1.SignInResponse{}).ProtoReflect().Descriptor().Fields().ByName("signup_outcome"))
	membership := (&atsapbxv1.Membership{}).ProtoReflect().Descriptor().Fields()
	for _, f := range []protoreflect.Name{"trial", "trial_ends_at", "trial_state", "trial_outbound_approved"} {
		assert.NotNil(t, membership.ByName(f), "Membership.%s", f)
	}
}
