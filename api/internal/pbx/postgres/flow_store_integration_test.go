//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbxdomain "atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpostgres "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

func TestFlowStore_CreatePublishRollbackHolidays(t *testing.T) {
	h := newStore(t)
	ctx := context.Background()
	store := pbxpostgres.NewFlowStore()
	open, closed := shareddomain.NewExtensionID(), shareddomain.NewExtensionID()
	principal := shareddomain.NewPrincipalID()
	now := time.Now().UTC()
	flow := pbxdomain.Flow{ID: shareddomain.NewFlowID(), TenantID: h.tenantA, Number: "4420", Name: "Main", ActiveVersion: 1, CreatedAt: now, UpdatedAt: now}
	v1 := pbxdomain.FlowVersion{FlowID: flow.ID, Version: 1, Config: pbxdomain.FlowConfig{OpenExtensionID: &open, BusinessStartMinute: 480, BusinessEndMinute: 1080}, PublishedAt: now, PublishedBy: principal}

	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Create(ctx, tx, h.tenantA, flow, v1)
	}))

	var got pbxdomain.Flow
	var gotV pbxdomain.FlowVersion
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		got, gotV, err = store.FindByNumber(ctx, tx, h.tenantA, "4420")
		return err
	}))
	assert.Equal(t, "Main", got.Name)
	assert.Equal(t, open, *gotV.Config.OpenExtensionID)

	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		version, err := store.Publish(ctx, tx, h.tenantA, flow.ID, pbxdomain.FlowConfig{OpenExtensionID: &open, ClosedExtensionID: &closed, BusinessStartMinute: 480, BusinessEndMinute: 1080}, principal, now)
		assert.Equal(t, 2, version)
		return err
	}))
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Rollback(ctx, tx, h.tenantA, flow.ID, 1)
	}))
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		f, v, err := store.Get(ctx, tx, h.tenantA, flow.ID)
		assert.Equal(t, 1, f.ActiveVersion)
		assert.Nil(t, v.Config.ClosedExtensionID)
		return err
	}))

	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		version, err := store.Publish(ctx, tx, h.tenantA, flow.ID, pbxdomain.FlowConfig{
			OpenExtensionID: &open, Prompt: "sound:welcome", Menu: map[string]shareddomain.ExtensionID{"1": open},
			MenuTimeoutSeconds: 7, NoInputExtensionID: &closed,
		}, principal, now)
		assert.Equal(t, 3, version)
		return err
	}))
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, v, err := store.Get(ctx, tx, h.tenantA, flow.ID)
		assert.Equal(t, "sound:welcome", v.Config.Prompt)
		assert.Equal(t, 7, v.Config.MenuTimeoutSeconds)
		assert.Equal(t, open, v.Config.Menu["1"])
		require.NotNil(t, v.Config.NoInputExtensionID)
		assert.Equal(t, closed, *v.Config.NoInputExtensionID)
		return err
	}))

	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.AddHoliday(ctx, tx, h.tenantA, "2026-12-25", "Christmas")
	}))
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		holidays, err := store.ListHolidays(ctx, tx, h.tenantA)
		assert.Equal(t, "Christmas", holidays["2026-12-25"])
		return err
	}))

}

// Scenario (pbx-core/call-flows): "Republishing without edits keeps the menu".
// Versions must return every revision with its prompt, menu, timeout and
// fallback destinations, so ListFlowVersions can show v1 and v2 side by side.
func TestFlowStore_VersionsKeepMenuTimeoutAndFallbacks(t *testing.T) {
	h := newStore(t)
	ctx := context.Background()
	store := pbxpostgres.NewFlowStore()
	open, closed := shareddomain.NewExtensionID(), shareddomain.NewExtensionID()
	noInput, invalid := shareddomain.NewExtensionID(), shareddomain.NewExtensionID()
	principal := shareddomain.NewPrincipalID()
	now := time.Now().UTC()
	config := pbxdomain.FlowConfig{
		OpenExtensionID: &open, ClosedExtensionID: &closed,
		BusinessStartMinute: 480, BusinessEndMinute: 1080,
		Prompt:             "sound:welcome",
		Menu:               map[string]shareddomain.ExtensionID{"1": open, "2": closed},
		MenuTimeoutSeconds: 7, NoInputExtensionID: &noInput, InvalidExtensionID: &invalid,
	}
	flow := pbxdomain.Flow{ID: shareddomain.NewFlowID(), TenantID: h.tenantA, Number: "4421", Name: "Menu", ActiveVersion: 1, CreatedAt: now, UpdatedAt: now}
	v1 := pbxdomain.FlowVersion{FlowID: flow.ID, Version: 1, Config: config, PublishedAt: now, PublishedBy: principal}

	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Create(ctx, tx, h.tenantA, flow, v1)
	}))
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		version, err := store.Publish(ctx, tx, h.tenantA, flow.ID, config, principal, now)
		assert.Equal(t, 2, version)
		return err
	}))

	var versions []ports.FlowVersionView
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		versions, err = store.Versions(ctx, tx, h.tenantA, flow.ID)
		return err
	}))
	require.Len(t, versions, 2)
	assert.Equal(t, 2, versions[0].Version)
	assert.Equal(t, 1, versions[1].Version)
	for _, v := range versions {
		assert.Equal(t, config, v.Config, "version %d config", v.Version)
		assert.Equal(t, principal, v.PublishedBy, "version %d published by", v.Version)
	}
}
