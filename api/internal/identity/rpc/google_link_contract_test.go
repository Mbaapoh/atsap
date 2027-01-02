package rpc_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"google.golang.org/protobuf/reflect/protoreflect"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/genproto/atsapbx/v1/atsapbxv1connect"
	"atsap-api/internal/identity/rpc"
)

// TestGoogleLinkContract_Shapes pins the link-state and unlink contract
// (fix/account-google-link): both act on the caller only, so neither
// request names a person; unlinking needs the current password; the
// state carries the email and linked_at but never the Google subject or
// any secret; and neither call is reachable without a token.
func TestGoogleLinkContract_Shapes(t *testing.T) {
	for _, m := range []protoreflect.MessageDescriptor{
		(&atsapbxv1.GetGoogleLinkRequest{}).ProtoReflect().Descriptor(),
		(&atsapbxv1.UnlinkGoogleRequest{}).ProtoReflect().Descriptor(),
	} {
		fields := m.Fields()
		for i := range fields.Len() {
			name := string(fields.Get(i).Name())
			for _, who := range []string{"user", "principal", "tenant", "email"} {
				assert.NotContains(t, name, who, "%s.%s: the caller is the only subject", m.Name(), name)
			}
		}
	}
	assert.NotNil(t, (&atsapbxv1.UnlinkGoogleRequest{}).ProtoReflect().Descriptor().Fields().ByName("current_password"))

	state := (&atsapbxv1.GetGoogleLinkResponse{}).ProtoReflect().Descriptor().Fields()
	for _, f := range []protoreflect.Name{"linked", "email", "linked_at", "password_set"} {
		assert.NotNil(t, state.ByName(f), "GetGoogleLinkResponse.%s", f)
	}
	for i := range state.Len() {
		name := string(state.Get(i).Name())
		for _, bad := range []string{"subject", "issuer", "token", "secret", "hash"} {
			assert.NotContains(t, name, bad, "GetGoogleLinkResponse.%s", name)
		}
	}
	assert.Zero(t, (&atsapbxv1.UnlinkGoogleResponse{}).ProtoReflect().Descriptor().Fields().Len())

	assert.Equal(t, "/atsapbx.v1.AuthService/GetGoogleLink", atsapbxv1connect.AuthServiceGetGoogleLinkProcedure)
	assert.Equal(t, "/atsapbx.v1.AuthService/UnlinkGoogle", atsapbxv1connect.AuthServiceUnlinkGoogleProcedure)
	assert.NotContains(t, rpc.AuthPublicProcedures, atsapbxv1connect.AuthServiceGetGoogleLinkProcedure)
	assert.NotContains(t, rpc.AuthPublicProcedures, atsapbxv1connect.AuthServiceUnlinkGoogleProcedure)
}
