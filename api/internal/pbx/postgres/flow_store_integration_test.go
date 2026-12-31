//go:build integration

package postgres_test

import (
	"context"
	"errors"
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
	first := mustGraph(t, pbxdomain.FlowConfig{OpenExtensionID: &open, BusinessStartMinute: 480, BusinessEndMinute: 1080})
	v1 := pbxdomain.FlowVersion{FlowID: flow.ID, Version: 1, Graph: first, PublishedAt: now, PublishedBy: principal}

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
	assert.Equal(t, first, gotV.Graph)

	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		version, err := store.Publish(ctx, tx, h.tenantA, flow.ID, mustGraph(t, pbxdomain.FlowConfig{OpenExtensionID: &open, ClosedExtensionID: &closed, BusinessStartMinute: 480, BusinessEndMinute: 1080}), nil, principal, now)
		assert.Equal(t, 2, version)
		return err
	}))
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Rollback(ctx, tx, h.tenantA, flow.ID, 1)
	}))
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		f, v, err := store.Get(ctx, tx, h.tenantA, flow.ID)
		assert.Equal(t, 1, f.ActiveVersion)
		assert.Equal(t, first, v.Graph)
		return err
	}))

	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		version, err := store.Publish(ctx, tx, h.tenantA, flow.ID, mustGraph(t, pbxdomain.FlowConfig{
			OpenExtensionID: &open, Prompt: "sound:welcome", Menu: map[string]shareddomain.ExtensionID{"1": open},
			MenuTimeoutSeconds: 7, NoInputExtensionID: &closed,
		}), nil, principal, now)
		assert.Equal(t, 3, version)
		return err
	}))
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, v, err := store.Get(ctx, tx, h.tenantA, flow.ID)
		menu := v.Graph.Nodes["menu"].Menu
		require.NotNil(t, menu)
		assert.Equal(t, "sound:welcome", menu.Prompt)
		assert.Equal(t, 7, menu.TimeoutSeconds)
		assert.Equal(t, pbxdomain.NodeID("ext-"+open.String()), menu.Options["1"])
		assert.Equal(t, pbxdomain.NodeID("ext-"+closed.String()), menu.NoInput)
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
// fallback destinations, so ListFlowVersions can show v1 and v2 side by
// side. A revision is stored as its graph (task 3.3).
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
	graph := mustGraph(t, config)
	v1 := pbxdomain.FlowVersion{FlowID: flow.ID, Version: 1, Graph: graph, PublishedAt: now, PublishedBy: principal}

	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Create(ctx, tx, h.tenantA, flow, v1)
	}))
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		version, err := store.Publish(ctx, tx, h.tenantA, flow.ID, graph, nil, principal, now)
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
		assert.Equal(t, graph, v.Graph, "version %d graph", v.Version)
		assert.Equal(t, principal, v.PublishedBy, "version %d published by", v.Version)
	}
}

// insertV1Row writes a revision exactly as the 0025 code did: the v1
// columns only, so schema_version takes its default and graph stays NULL.
func insertV1Row(t *testing.T, h *harness, flowID shareddomain.FlowID, number string, c pbxdomain.FlowConfig, by shareddomain.PrincipalID, at time.Time) {
	t.Helper()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO ivr_flows (id, tenant_id, number, name, active_version, created_at, updated_at)
			VALUES ($1,$2,$3,'Legacy',1,$4,$4)`, flowID.String(), h.tenantA.String(), number, at); err != nil {
			return err
		}
		menu := map[string]string{}
		for digit, ext := range c.Menu {
			menu[digit] = ext.String()
		}
		ext := func(id *shareddomain.ExtensionID) *string {
			if id == nil {
				return nil
			}
			s := id.String()
			return &s
		}
		_, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions
			(tenant_id, flow_id, version, open_extension_id, closed_extension_id, business_start_minute, business_end_minute,
			 prompt, menu, menu_timeout_seconds, no_input_extension_id, invalid_extension_id, published_at, published_by)
			VALUES ($1,$2,1,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
			h.tenantA.String(), flowID.String(), ext(c.OpenExtensionID), ext(c.ClosedExtensionID),
			c.BusinessStartMinute, c.BusinessEndMinute, c.Prompt, menu, c.MenuTimeoutSeconds,
			ext(c.NoInputExtensionID), ext(c.InvalidExtensionID), at, by.String())
		return err
	}))
}

// storedForm reads a revision's schema_version and whether graph is NULL,
// straight from the row.
func storedForm(t *testing.T, h *harness, flowID shareddomain.FlowID, version int) (schemaVersion int, graphNull bool) {
	t.Helper()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT schema_version, graph IS NULL FROM ivr_flow_versions
			WHERE tenant_id=$1 AND flow_id=$2 AND version=$3`, h.tenantA.String(), flowID.String(), version).
			Scan(&schemaVersion, &graphNull)
	}))
	return schemaVersion, graphNull
}

// Scenario (pbx-core/call-flows): "Rolling back to an old revision" (design
// D5). A row written before migration 0026 loads as its converted v2 graph,
// and is never rewritten: not by loading it, not by publishing after it and
// not by rolling back to it.
func TestFlowStore_V1RowsLoadAsV2AndAreNotRewritten(t *testing.T) {
	h := newStore(t)
	ctx := context.Background()
	store := pbxpostgres.NewFlowStore()
	open, closed := shareddomain.NewExtensionID(), shareddomain.NewExtensionID()
	noInput := shareddomain.NewExtensionID()
	principal := shareddomain.NewPrincipalID()
	now := time.Now().UTC().Truncate(time.Microsecond)
	legacy := pbxdomain.FlowConfig{
		OpenExtensionID: &open, ClosedExtensionID: &closed,
		BusinessStartMinute: 1320, BusinessEndMinute: 360,
		Prompt: "sound:welcome", Menu: map[string]shareddomain.ExtensionID{"1": open, "2": closed},
		MenuTimeoutSeconds: 0, NoInputExtensionID: &noInput,
	}
	want, err := pbxdomain.ConvertV1(legacy)
	require.NoError(t, err)
	flowID := shareddomain.NewFlowID()
	insertV1Row(t, h, flowID, "4430", legacy, principal, now)

	loaded := func() pbxdomain.FlowVersion {
		var v pbxdomain.FlowVersion
		require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			_, v, err = store.Get(ctx, tx, h.tenantA, flowID)
			return err
		}))
		return v
	}

	v := loaded()
	assert.Equal(t, want, v.Graph, "a v1 row loads as its converted graph")
	assert.Equal(t, legacy, v.Config, "the v1 columns still read back")
	sv, null := storedForm(t, h, flowID, 1)
	assert.Equal(t, 1, sv, "loading does not rewrite schema_version")
	assert.True(t, null, "loading does not write a graph")

	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.Publish(ctx, tx, h.tenantA, flowID, mustGraph(t, pbxdomain.FlowConfig{OpenExtensionID: &closed}), nil, principal, now)
		return err
	}))
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Rollback(ctx, tx, h.tenantA, flowID, 1)
	}))

	v = loaded()
	assert.Equal(t, 1, v.Version)
	assert.Equal(t, want, v.Graph, "after rollback the v1 row still loads as the same graph")
	sv, null = storedForm(t, h, flowID, 1)
	assert.Equal(t, 1, sv, "publish and rollback do not rewrite the v1 row")
	assert.True(t, null, "publish and rollback do not write a graph on the v1 row")

	var versions []ports.FlowVersionView
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		versions, err = store.Versions(ctx, tx, h.tenantA, flowID)
		return err
	}))
	require.Len(t, versions, 2)
	assert.Equal(t, want, versions[1].Graph, "Versions converts the v1 row too")
	assert.Equal(t, 2, versions[0].Graph.SchemaVersion)
}

// New publishes write v2 (design D5): schema_version 2 and the whole graph,
// stored with explicit field names and read back unchanged.
func TestFlowStore_PublishStoresSchemaVersion2Graph(t *testing.T) {
	h := newStore(t)
	ctx := context.Background()
	store := pbxpostgres.NewFlowStore()
	open, closed := shareddomain.NewExtensionID(), shareddomain.NewExtensionID()
	invalid := shareddomain.NewExtensionID()
	principal := shareddomain.NewPrincipalID()
	now := time.Now().UTC()
	config := pbxdomain.FlowConfig{
		OpenExtensionID: &open, ClosedExtensionID: &closed,
		BusinessStartMinute: 480, BusinessEndMinute: 1080,
		Prompt: "sound:welcome", Menu: map[string]shareddomain.ExtensionID{"1": open},
		MenuTimeoutSeconds: 7, InvalidExtensionID: &invalid,
	}
	want, err := pbxdomain.ConvertV1(config)
	require.NoError(t, err)
	flow := pbxdomain.Flow{ID: shareddomain.NewFlowID(), TenantID: h.tenantA, Number: "4431", Name: "Graph", ActiveVersion: 1, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Create(ctx, tx, h.tenantA, flow, pbxdomain.FlowVersion{FlowID: flow.ID, Version: 1, Graph: want, PublishedAt: now, PublishedBy: principal})
	}))
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.Publish(ctx, tx, h.tenantA, flow.ID, want, nil, principal, now)
		return err
	}))

	for _, version := range []int{1, 2} {
		sv, null := storedForm(t, h, flow.ID, version)
		assert.Equal(t, 2, sv, "version %d schema_version", version)
		assert.False(t, null, "version %d stores its graph", version)
	}
	var docVersion, entry, timeout, invalidNode, invalidKind string
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT graph->>'schema_version', graph->>'entry',
				graph #>> '{nodes,menu,menu,timeout_s}', graph #>> '{nodes,menu,menu,invalid}',
				graph #>> ARRAY['nodes', graph #>> '{nodes,menu,menu,invalid}', 'goto', 'destination', 'kind']
			FROM ivr_flow_versions WHERE tenant_id=$1 AND flow_id=$2 AND version=2`, h.tenantA.String(), flow.ID.String()).
			Scan(&docVersion, &entry, &timeout, &invalidNode, &invalidKind)
	}))
	assert.Equal(t, "2", docVersion, "the document carries its schema version")
	assert.Equal(t, "hours", entry)
	assert.Equal(t, "7", timeout, "menu timeout is stored as timeout_s")
	assert.Equal(t, "ext-"+invalid.String(), invalidNode)
	assert.Equal(t, "extension", invalidKind)

	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, v, err := store.Get(ctx, tx, h.tenantA, flow.ID)
		assert.Equal(t, want, v.Graph, "the stored graph reads back unchanged")
		assert.Equal(t, pbxdomain.FlowConfig{}, v.Config, "a graph revision has no v1 form")
		return err
	}))
}

// A revision whose schema_version this build does not know is refused on
// read with an error naming the version, never routed as a guess.
func TestFlowStore_UnknownSchemaVersionIsRefusedOnRead(t *testing.T) {
	h := newStore(t)
	ctx := context.Background()
	store := pbxpostgres.NewFlowStore()
	flowID := shareddomain.NewFlowID()
	now := time.Now().UTC()
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO ivr_flows (id, tenant_id, number, name, active_version, created_at, updated_at)
			VALUES ($1,$2,'4432','Future',1,$3,$3)`, flowID.String(), h.tenantA.String(), now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions
			(tenant_id, flow_id, version, business_start_minute, business_end_minute, schema_version, graph, published_by)
			VALUES ($1,$2,1,0,0,3,'{"schema_version":3,"entry":"a","nodes":{}}',$3)`,
			h.tenantA.String(), flowID.String(), shareddomain.NewPrincipalID().String())
		return err
	}))

	err := h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := store.Get(ctx, tx, h.tenantA, flowID)
		return err
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "schema version 3")
	err = h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.Versions(ctx, tx, h.tenantA, flowID)
		return err
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "schema version 3")
}

// Scenario (pbx-core/call-flows): "A call in progress keeps the revision it
// started on" (design D3). The session pins (flow, version); that revision
// must still load by its id after a publish moves the flow on and after a
// rollback moves it back, while the active revision follows activation. A
// version that was never published, or another tenant's flow, is not found.
func TestFlowStore_RevisionByIDSurvivesActivationChange(t *testing.T) {
	h := newStore(t)
	ctx := context.Background()
	store := pbxpostgres.NewFlowStore()
	first, second := shareddomain.NewExtensionID(), shareddomain.NewExtensionID()
	principal := shareddomain.NewPrincipalID()
	now := time.Now().UTC()
	cfgV1 := pbxdomain.FlowConfig{OpenExtensionID: &first, BusinessStartMinute: 480, BusinessEndMinute: 1080}
	cfgV2 := pbxdomain.FlowConfig{OpenExtensionID: &second, BusinessStartMinute: 480, BusinessEndMinute: 1080}
	flow := pbxdomain.Flow{ID: shareddomain.NewFlowID(), TenantID: h.tenantA, Number: "4422", Name: "Pinned", ActiveVersion: 1, CreatedAt: now, UpdatedAt: now}
	graphV1, err := pbxdomain.ConvertV1(cfgV1)
	require.NoError(t, err)
	graphV2, err := pbxdomain.ConvertV1(cfgV2)
	require.NoError(t, err)

	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Create(ctx, tx, h.tenantA, flow, pbxdomain.FlowVersion{FlowID: flow.ID, Version: 1, Graph: graphV1, PublishedAt: now, PublishedBy: principal})
	}))

	revision := func(tenant shareddomain.TenantID, version int) (pbxdomain.FlowVersion, error) {
		var got pbxdomain.FlowVersion
		err := h.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			got, err = store.Revision(ctx, tx, tenant, flow.ID, version)
			return err
		})
		return got, err
	}
	active := func() pbxdomain.FlowVersion {
		var v pbxdomain.FlowVersion
		require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			_, v, err = store.FindByNumber(ctx, tx, h.tenantA, "4422")
			return err
		}))
		return v
	}

	// A call starts on v1 and pins it.
	pinned := active()
	require.Equal(t, 1, pinned.Version)

	// Publish v2: the flow moves on, the pinned v1 still loads unchanged.
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.Publish(ctx, tx, h.tenantA, flow.ID, graphV2, nil, principal, now)
		return err
	}))
	assert.Equal(t, 2, active().Version, "the next call reads the newly active revision")
	got, err := revision(h.tenantA, 1)
	require.NoError(t, err)
	assert.Equal(t, 1, got.Version)
	assert.Equal(t, graphV1, got.Graph, "the pinned v1 graph is unchanged by the publish")

	// A call on v2 pins it; a rollback to v1 does not unload v2.
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Rollback(ctx, tx, h.tenantA, flow.ID, 1)
	}))
	assert.Equal(t, 1, active().Version)
	got, err = revision(h.tenantA, 2)
	require.NoError(t, err)
	assert.Equal(t, 2, got.Version)
	assert.Equal(t, graphV2, got.Graph, "the pinned v2 graph survives the rollback")

	_, err = revision(h.tenantA, 3)
	require.ErrorIs(t, err, ports.ErrNotFound, "a version never published is not found")
	_, err = revision(h.tenantB, 1)
	require.ErrorIs(t, err, ports.ErrNotFound, "another tenant's revision is not found")
}

// mustGraph is the graph a v1 config converts to, published as a graph.
func mustGraph(t *testing.T, c pbxdomain.FlowConfig) pbxdomain.FlowGraph {
	t.Helper()
	g, err := pbxdomain.ConvertV1(c)
	require.NoError(t, err)
	return g
}

// Graph-only revisions (task 3.3, migration 0029): a publish stores the
// graph and no v1 columns (the hours are NULL), and reads back with an
// empty v1 form. A graph no v1 row could express (a play node, a hangup
// with a reason, a star key) round-trips whole. The database still refuses
// a v1 row without its hours.
func TestFlowStore_GraphOnlyRevisionStoresNoV1Columns(t *testing.T) {
	h := newStore(t)
	ctx := context.Background()
	store := pbxpostgres.NewFlowStore()
	principal := shareddomain.NewPrincipalID()
	now := time.Now().UTC()
	graph := pbxdomain.FlowGraph{SchemaVersion: 2, Entry: "main", Nodes: map[pbxdomain.NodeID]pbxdomain.Node{
		"main": {Kind: pbxdomain.NodeMenu, Menu: &pbxdomain.MenuNode{Prompt: "sound:main", TimeoutSeconds: 9, Retries: 3,
			Options: map[string]pbxdomain.NodeID{"*": "intro", "#": "bye"}, DirectDial: true, NoInput: "bye"}},
		"intro": {Kind: pbxdomain.NodePlay, Play: &pbxdomain.PlayNode{Prompt: "sound:intro", Next: "out"}},
		"out":   {Kind: pbxdomain.NodeGoto, Goto: &pbxdomain.GotoNode{Destination: pbxdomain.FlowDestination{Kind: pbxdomain.FlowDestExternal, Ref: "+237699000000"}}},
		"bye":   {Kind: pbxdomain.NodeHangup, Hangup: &pbxdomain.HangupNode{Reason: "caller_done"}},
	}}
	flow := pbxdomain.Flow{ID: shareddomain.NewFlowID(), TenantID: h.tenantA, Number: "4433", Name: "Graph only", ActiveVersion: 1, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Create(ctx, tx, h.tenantA, flow, pbxdomain.FlowVersion{FlowID: flow.ID, Version: 1, Graph: graph, PublishedAt: now, PublishedBy: principal})
	}))
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.Publish(ctx, tx, h.tenantA, flow.ID, graph, nil, principal, now)
		return err
	}))

	for _, version := range []int{1, 2} {
		var startNull, endNull, openNull bool
		require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT business_start_minute IS NULL, business_end_minute IS NULL, open_extension_id IS NULL
				FROM ivr_flow_versions WHERE tenant_id=$1 AND flow_id=$2 AND version=$3`, h.tenantA.String(), flow.ID.String(), version).
				Scan(&startNull, &endNull, &openNull)
		}))
		assert.True(t, startNull && endNull && openNull, "version %d stores no v1 columns", version)
	}
	var versions []ports.FlowVersionView
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, v, err := store.Get(ctx, tx, h.tenantA, flow.ID)
		if err != nil {
			return err
		}
		assert.Equal(t, graph, v.Graph, "the graph reads back whole")
		assert.Equal(t, pbxdomain.FlowConfig{}, v.Config, "a graph revision has no v1 form")
		versions, err = store.Versions(ctx, tx, h.tenantA, flow.ID)
		return err
	}))
	require.Len(t, versions, 2)
	for _, v := range versions {
		assert.Equal(t, graph, v.Graph, "version %d", v.Version)
	}

	err := h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO ivr_flow_versions (tenant_id, flow_id, version, published_by)
			VALUES ($1,$2,3,$3)`, h.tenantA.String(), flow.ID.String(), principal.String())
		return err
	})
	require.Error(t, err, "a v1 row keeps its hours")
	assert.Contains(t, err.Error(), "ivr_flow_versions_v1_hours_check")
}

// Task 4.1, scenario "The menu re-prompts before falling back" (and D8's
// direct dial): a published graph keeps each menu's retries and direct-dial
// flag exactly, on every read the call path uses (by number, the pinned
// revision) and across a rollback, so the session re-prompts as authored.
// Zero retries and direct dial off are kept as values, not lost as defaults.
func TestFlowStore_GraphRoundTripsRetriesAndDirectDial(t *testing.T) {
	h := newStore(t)
	ctx := context.Background()
	store := pbxpostgres.NewFlowStore()
	principal := shareddomain.NewPrincipalID()
	now := time.Now().UTC()
	menuWith := func(prompt string, retries int, direct bool, opts map[string]pbxdomain.NodeID) pbxdomain.Node {
		return pbxdomain.Node{Kind: pbxdomain.NodeMenu, Menu: &pbxdomain.MenuNode{Prompt: prompt, TimeoutSeconds: 6,
			Retries: retries, DirectDial: direct, Options: opts, NoInput: "op", Invalid: "bye"}}
	}
	ext := func(ref string) pbxdomain.Node {
		return pbxdomain.Node{Kind: pbxdomain.NodeGoto, Goto: &pbxdomain.GotoNode{
			Destination: pbxdomain.FlowDestination{Kind: pbxdomain.FlowDestExtension, Ref: ref}}}
	}
	graphWith := func(mainRetries, subRetries int) pbxdomain.FlowGraph {
		return pbxdomain.FlowGraph{SchemaVersion: 2, Entry: "main", Nodes: map[pbxdomain.NodeID]pbxdomain.Node{
			"main": menuWith("sound:main", mainRetries, true, map[string]pbxdomain.NodeID{"1": "sub", "*": "op"}),
			"sub":  menuWith("sound:sub", subRetries, false, map[string]pbxdomain.NodeID{"1": "op"}),
			"op":   ext(shareddomain.NewExtensionID().String()),
			"bye":  {Kind: pbxdomain.NodeHangup, Hangup: &pbxdomain.HangupNode{Reason: "ivr_invalid_input"}},
		}}
	}
	first := graphWith(pbxdomain.MaxMenuRetries, 0)
	second := graphWith(2, 1)
	flow := pbxdomain.Flow{ID: shareddomain.NewFlowID(), TenantID: h.tenantA, Number: "4434", Name: "Retries", ActiveVersion: 1, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Create(ctx, tx, h.tenantA, flow, pbxdomain.FlowVersion{FlowID: flow.ID, Version: 1, Graph: first, PublishedAt: now, PublishedBy: principal})
	}))
	var published int
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		published, err = store.Publish(ctx, tx, h.tenantA, flow.ID, second, nil, principal, now)
		return err
	}))
	require.Equal(t, 2, published)

	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, active, err := store.FindByNumber(ctx, tx, h.tenantA, "4434")
		require.NoError(t, err)
		assert.Equal(t, second, active.Graph, "the call path reads the published retries and direct dial")
		assert.Equal(t, 2, active.Graph.Nodes["main"].Menu.Retries)
		assert.True(t, active.Graph.Nodes["main"].Menu.DirectDial)
		assert.Equal(t, 1, active.Graph.Nodes["sub"].Menu.Retries)
		assert.False(t, active.Graph.Nodes["sub"].Menu.DirectDial)

		pinned, err := store.Revision(ctx, tx, h.tenantA, flow.ID, 1)
		require.NoError(t, err)
		assert.Equal(t, first, pinned.Graph, "a pinned revision keeps its own retries")
		assert.Equal(t, pbxdomain.MaxMenuRetries, pinned.Graph.Nodes["main"].Menu.Retries)
		assert.Equal(t, 0, pinned.Graph.Nodes["sub"].Menu.Retries, "zero retries is kept as authored")
		return store.Rollback(ctx, tx, h.tenantA, flow.ID, 1)
	}))
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, active, err := store.Get(ctx, tx, h.tenantA, flow.ID)
		require.NoError(t, err)
		assert.Equal(t, first, active.Graph, "after rollback the first revision's retries are active again")
		return nil
	}))
}

// ivr-menu-shortcuts 1.3: direct_dial_allow persists through JSONB across
// create, publish, FindByNumber, Revision and Rollback; empty lists omit the key.
func TestFlowStore_GraphRoundTripsDirectDialAllow(t *testing.T) {
	h := newStore(t)
	ctx := context.Background()
	store := pbxpostgres.NewFlowStore()
	principal := shareddomain.NewPrincipalID()
	now := time.Now().UTC()

	graphWith := func(allow []string) pbxdomain.FlowGraph {
		return pbxdomain.FlowGraph{SchemaVersion: 2, Entry: "main", Nodes: map[pbxdomain.NodeID]pbxdomain.Node{
			"main": {Kind: pbxdomain.NodeMenu, Menu: &pbxdomain.MenuNode{
				Prompt: "sound:main", TimeoutSeconds: 5, Retries: 1,
				DirectDial: true, DirectDialAllow: allow,
				Options: map[string]pbxdomain.NodeID{"1": "bye"},
			}},
			"bye": {Kind: pbxdomain.NodeHangup, Hangup: &pbxdomain.HangupNode{Reason: "done"}},
		}}
	}

	first := graphWith([]string{"100", "0200-0299"})
	second := graphWith(nil)
	flow := pbxdomain.Flow{ID: shareddomain.NewFlowID(), TenantID: h.tenantA, Number: "4439", Name: "Allow", ActiveVersion: 1, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return store.Create(ctx, tx, h.tenantA, flow, pbxdomain.FlowVersion{FlowID: flow.ID, Version: 1, Graph: first, PublishedAt: now, PublishedBy: principal})
	}))
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.Publish(ctx, tx, h.tenantA, flow.ID, second, nil, principal, now)
		return err
	}))

	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, active, err := store.FindByNumber(ctx, tx, h.tenantA, "4439")
		require.NoError(t, err)
		assert.Nil(t, active.Graph.Nodes["main"].Menu.DirectDialAllow)

		rev1, err := store.Revision(ctx, tx, h.tenantA, flow.ID, 1)
		require.NoError(t, err)
		assert.Equal(t, []string{"100", "0200-0299"}, rev1.Graph.Nodes["main"].Menu.DirectDialAllow)
		return store.Rollback(ctx, tx, h.tenantA, flow.ID, 1)
	}))
	require.NoError(t, h.pool.WithTenant(ctx, h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, active, err := store.Get(ctx, tx, h.tenantA, flow.ID)
		require.NoError(t, err)
		assert.Equal(t, []string{"100", "0200-0299"}, active.Graph.Nodes["main"].Menu.DirectDialAllow)
		return nil
	}))
}

// flow-number-refusal 1.1 (design D4): a duplicate flow number that gets
// past the application check (a race) still ends in the unique violation,
// which the store reports as a NumberTakenError naming a flow; another
// tenant's same number is not a conflict.
func TestFlowStore_DuplicateNumberIsNumberTaken(t *testing.T) {
	h := newStore(t)
	ctx := context.Background()
	store := pbxpostgres.NewFlowStore()
	open := shareddomain.NewExtensionID()
	now := time.Now().UTC()
	create := func(tenant shareddomain.TenantID) error {
		flow := pbxdomain.Flow{ID: shareddomain.NewFlowID(), TenantID: tenant, Number: "4421", Name: "Main", ActiveVersion: 1, CreatedAt: now, UpdatedAt: now}
		v1 := pbxdomain.FlowVersion{FlowID: flow.ID, Version: 1, Graph: mustGraph(t, pbxdomain.FlowConfig{OpenExtensionID: &open}), PublishedAt: now, PublishedBy: shareddomain.NewPrincipalID()}
		return h.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
			return store.Create(ctx, tx, tenant, flow, v1)
		})
	}
	require.NoError(t, create(h.tenantA))

	err := create(h.tenantA)
	require.ErrorIs(t, err, ports.ErrInboundNumberTaken)
	var taken *ports.NumberTakenError
	require.True(t, errors.As(err, &taken), "a typed NumberTakenError, got %v", err)
	assert.Equal(t, ports.NumberTakenError{Number: "4421", UsedBy: ports.NumberHeldByFlow}, *taken)

	require.NoError(t, create(h.tenantB), "flow numbers are tenant-local")
}
