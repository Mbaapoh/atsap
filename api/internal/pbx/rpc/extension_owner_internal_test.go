package rpc

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// console-review-fixes 5.2, spec R7 "extension ownership": an unowned
// extension must carry no owner on the wire. The zero PrincipalID
// stringifies to the all-zeros UUID, which the console reads as an owner
// and so offers "Change owner…" on a row that says "Unassigned".
func TestToProtoExtension_UnassignedExtensionCarriesNoOwnerID(t *testing.T) {
	v := ports.ExtensionView{ID: shareddomain.NewExtensionID(), Number: "1000"}

	got := toProtoExtension(v)

	assert.Empty(t, got.GetAssignedPrincipalId(),
		"an unassigned extension must not send the all-zeros UUID as its owner")
}

func TestToProtoExtension_AssignedExtensionCarriesItsOwnerID(t *testing.T) {
	owner := shareddomain.NewPrincipalID()
	v := ports.ExtensionView{
		ID: shareddomain.NewExtensionID(), Number: "1000",
		AssignedPrincipalID: owner, AssignedPrincipalName: "Ada", AssignedPrincipalEmail: "ada@example.com",
	}

	got := toProtoExtension(v)

	assert.Equal(t, owner.String(), got.GetAssignedPrincipalId())
	assert.Equal(t, "Ada", got.GetAssignedPrincipalName())
	assert.Equal(t, "ada@example.com", got.GetAssignedPrincipalEmail())
}
