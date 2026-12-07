package rpc_test

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	atsapbxv1 "atsap-api/internal/genproto/atsapbx/v1"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// console-review-fixes 5.2, spec R7 "extension ownership" (W tier): what
// the handler hands to Connect for an unowned extension has no
// assignedPrincipalId, so the JSON the console receives omits the field.

func assertNoOwnerOnTheWire(t *testing.T, ext *atsapbxv1.Extension) {
	t.Helper()
	assert.Empty(t, ext.GetAssignedPrincipalId(),
		"an unassigned extension must not carry the all-zeros UUID as its owner")
	b, err := protojson.Marshal(ext)
	require.NoError(t, err)
	assert.NotContains(t, string(b), "assignedPrincipalId",
		"the JSON wire form must omit the owner of an unassigned extension")
}

func TestListExtensions_UnassignedExtensionHasNoOwnerOnTheWire(t *testing.T) {
	e := newEnv(t)
	e.svc.views = []ports.ExtensionView{sampleView()}

	resp, err := e.h.ListExtensions(e.ctx, connect.NewRequest(&atsapbxv1.ListExtensionsRequest{
		TenantId: e.tenant.String(),
	}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.GetExtensions(), 1)
	assertNoOwnerOnTheWire(t, resp.Msg.GetExtensions()[0])
}

func TestCreateExtension_NewExtensionHasNoOwnerOnTheWire(t *testing.T) {
	e := newEnv(t)

	resp, err := e.h.CreateExtension(e.ctx, connect.NewRequest(&atsapbxv1.CreateExtensionRequest{
		TenantId: e.tenant.String(), Number: "1000", DisplayName: "Reception",
		DeviceType: atsapbxv1.DeviceType_DEVICE_TYPE_SIP,
	}))
	require.NoError(t, err)
	assertNoOwnerOnTheWire(t, resp.Msg.GetExtension())
}

func TestListExtensions_AssignedExtensionCarriesItsOwnerOnTheWire(t *testing.T) {
	e := newEnv(t)
	owned := sampleView()
	owned.AssignedPrincipalID = shareddomain.NewPrincipalID()
	e.svc.views = []ports.ExtensionView{owned}

	resp, err := e.h.ListExtensions(e.ctx, connect.NewRequest(&atsapbxv1.ListExtensionsRequest{
		TenantId: e.tenant.String(),
	}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.GetExtensions(), 1)
	assert.Equal(t, owned.AssignedPrincipalID.String(), resp.Msg.GetExtensions()[0].GetAssignedPrincipalId())
}
