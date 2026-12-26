//go:build integration

package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	pbxports "atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/shared/event"
	telephonydomain "atsap-api/internal/telephony/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// missingCallStore answers every GetCall as the real store does for no
// rows (calls-role-scoping 1.2). Tagged integration only to keep untagged
// tests out of this integration-only package (F5); it needs no database.
type missingCallStore struct{ telephonyports.CallStore }

func (missingCallStore) GetCall(context.Context, shareddomain.TenantID, shareddomain.CallID) (*telephonydomain.Call, error) {
	return nil, telephonyports.ErrCallNotFound
}

func (missingCallStore) SaveCall(context.Context, *telephonydomain.Call, []event.DomainEvent) error {
	return nil
}

// A call the store does not have is pbx-core's ErrNotFound, not an
// opaque failure: pbx tells "no such call" from "lookup broke" by it.
func TestCallStatusAdapter_MissIsNotFound(t *testing.T) {
	_, err := callStatusAdapter{calls: missingCallStore{}}.Status(context.Background(), shareddomain.NewTenantID(), shareddomain.NewCallID())
	require.ErrorIs(t, err, pbxports.ErrNotFound)
}
