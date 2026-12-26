//go:build integration

package postgres_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbxdomain "atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpostgres "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// agentHarness adds principals and the agent store to the extension harness.
type agentHarness struct {
	*harness
	agents *pbxpostgres.AgentStore
}

func newAgentHarness(t *testing.T) agentHarness {
	t.Helper()
	return agentHarness{harness: newStore(t), agents: pbxpostgres.NewAgentStore()}
}

// principal creates a membership of tenant (identity's tables are written
// directly here only as test setup).
func (h agentHarness) principal(t *testing.T, tenant shareddomain.TenantID) shareddomain.PrincipalID {
	t.Helper()
	ctx := context.Background()
	var user string
	require.NoError(t, h.pool.Unwrap().QueryRow(ctx,
		`INSERT INTO users (email) VALUES ($1) RETURNING id`, uuid.NewString()+"@example.test").Scan(&user))
	id := shareddomain.NewPrincipalID()
	require.NoError(t, h.run(tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO principals (id, tenant_id, user_id) VALUES ($1, $2, $3)`,
			id.String(), tenant.String(), user)
		return err
	}))
	return id
}

func (h agentHarness) extension(t *testing.T, tenant shareddomain.TenantID, number string) string {
	t.Helper()
	ext := newExtension(tenant, number, "Ext "+number, pbxdomain.DeviceSIP)
	require.NoError(t, h.insert(t, ext))
	return ext.ID.String()
}

func (h agentHarness) ensure(t *testing.T, tenant shareddomain.TenantID, p shareddomain.PrincipalID) error {
	t.Helper()
	return h.run(tenant, func(ctx context.Context, tx pgx.Tx) error {
		return h.agents.EnsureAgent(ctx, tx, tenant, p)
	})
}

func (h agentHarness) get(t *testing.T, tenant shareddomain.TenantID, p shareddomain.PrincipalID) (ports.AgentRecord, error) {
	t.Helper()
	var rec ports.AgentRecord
	err := h.run(tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		rec, err = h.agents.GetAgent(ctx, tx, tenant, p)
		return err
	})
	return rec, err
}

func (h agentHarness) save(t *testing.T, tenant shareddomain.TenantID, rec ports.AgentRecord) (int64, error) {
	t.Helper()
	var v int64
	err := h.run(tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		v, err = h.agents.SaveAgent(ctx, tx, tenant, rec)
		return err
	})
	return v, err
}

func (h agentHarness) reserve(t *testing.T, tenant shareddomain.TenantID, p shareddomain.PrincipalID, r ports.AgentReservation) (bool, error) {
	t.Helper()
	var ok bool
	err := h.run(tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		_, ok, err = h.agents.Reserve(ctx, tx, tenant, p, r)
		return err
	})
	return ok, err
}

func (h agentHarness) release(t *testing.T, tenant shareddomain.TenantID, p shareddomain.PrincipalID, res uuid.UUID) (bool, error) {
	t.Helper()
	var ok bool
	err := h.run(tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ok, err = h.agents.Release(ctx, tx, tenant, p, res)
		return err
	})
	return ok, err
}

// login moves a LoggedOut profile to Ready at ext through the domain.
func (h agentHarness) login(t *testing.T, tenant shareddomain.TenantID, p shareddomain.PrincipalID, ext string) ports.AgentRecord {
	t.Helper()
	rec, err := h.get(t, tenant, p)
	require.NoError(t, err)
	tr, err := pbxdomain.NextAgentState(rec.Agent, pbxdomain.AgentEvent{Kind: pbxdomain.EvLogin, ExtensionID: ext, Memberships: 1},
		pbxdomain.AgentPolicy{}, time.Now())
	require.NoError(t, err)
	rec.Agent = tr.Next
	v, err := h.save(t, tenant, rec)
	require.NoError(t, err)
	rec, err = h.get(t, tenant, p)
	require.NoError(t, err)
	require.Equal(t, v, rec.Version)
	return rec
}

func queueReservation() ports.AgentReservation {
	return ports.AgentReservation{ID: uuid.New(), Kind: "queue", Ref: uuid.New(), TTL: 30 * time.Second}
}

// A profile is created LoggedOut, idempotently, and round-trips every
// column the state machine writes; a stale version is refused.
func TestAgentStore_ProfileRoundTripAndVersion(t *testing.T) {
	h := newAgentHarness(t)
	p := h.principal(t, h.tenantA)
	ext := h.extension(t, h.tenantA, "1001")

	require.NoError(t, h.ensure(t, h.tenantA, p))
	require.NoError(t, h.ensure(t, h.tenantA, p), "ensure is idempotent")
	rec, err := h.get(t, h.tenantA, p)
	require.NoError(t, err)
	assert.Equal(t, p, rec.PrincipalID)
	assert.Equal(t, pbxdomain.AgentLoggedOut, rec.Agent.State)
	assert.Zero(t, rec.Version)

	_, err = h.get(t, h.tenantA, h.principal(t, h.tenantA))
	assert.ErrorIs(t, err, ports.ErrNotFound, "a member without a profile is not an agent")

	now := time.Now().UTC().Truncate(time.Microsecond)
	rec.Agent = pbxdomain.AgentSnapshot{
		State: pbxdomain.AgentWrapUp, PendingState: pbxdomain.AgentNotReady, PendingReason: "LUNCH",
		ExtensionID: ext, LoggedInAt: now.Add(-time.Hour), CallsSinceLogin: 3, MissedInRow: 1,
		WrapUpUntil: now.Add(15 * time.Second), LastCallEndedAt: now,
	}
	v, err := h.save(t, h.tenantA, rec)
	require.NoError(t, err)
	assert.Equal(t, int64(1), v)
	got, err := h.get(t, h.tenantA, p)
	require.NoError(t, err)
	assert.Equal(t, rec.Agent.State, got.Agent.State)
	assert.Equal(t, rec.Agent.PendingState, got.Agent.PendingState)
	assert.Equal(t, "LUNCH", got.Agent.PendingReason)
	assert.Equal(t, ext, got.Agent.ExtensionID)
	assert.True(t, rec.Agent.LoggedInAt.Equal(got.Agent.LoggedInAt))
	assert.True(t, rec.Agent.WrapUpUntil.Equal(got.Agent.WrapUpUntil))
	assert.True(t, rec.Agent.LastCallEndedAt.Equal(got.Agent.LastCallEndedAt))
	assert.Equal(t, 3, got.Agent.CallsSinceLogin)
	assert.Equal(t, 1, got.Agent.MissedInRow)
	assert.Equal(t, int64(1), got.Version)
	assert.False(t, got.StateSince.IsZero())

	_, err = h.save(t, h.tenantA, rec)
	assert.ErrorIs(t, err, ports.ErrAgentStale, "version 0 is stale after a write")

	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		locked, err := h.agents.GetAgentForUpdate(ctx, tx, h.tenantA, p)
		if err != nil {
			return err
		}
		assert.Equal(t, int64(1), locked.Version)
		return nil
	}))
}

// Scenario "One extension serves one logged-in agent".
func TestAgentStore_ExtensionUniqueAmongLoggedInAgents(t *testing.T) {
	h := newAgentHarness(t)
	ana, ben := h.principal(t, h.tenantA), h.principal(t, h.tenantA)
	ext := h.extension(t, h.tenantA, "1001")
	require.NoError(t, h.ensure(t, h.tenantA, ana))
	require.NoError(t, h.ensure(t, h.tenantA, ben))
	h.login(t, h.tenantA, ana, ext)

	rec, err := h.get(t, h.tenantA, ben)
	require.NoError(t, err)
	rec.Agent = pbxdomain.AgentSnapshot{State: pbxdomain.AgentReady, ExtensionID: ext, LoggedInAt: time.Now()}
	_, err = h.save(t, h.tenantA, rec)
	assert.ErrorIs(t, err, ports.ErrAgentExtensionTaken)

	var holder shareddomain.PrincipalID
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var ok bool
		var err error
		holder, ok, err = h.agents.AgentAtExtension(ctx, tx, h.tenantA, ext)
		assert.True(t, ok)
		return err
	}))
	assert.Equal(t, ana, holder, "the holder is named for the refusal")

	// Logged-out profiles hold no extension, so any number of them coexist.
	cur, err := h.get(t, h.tenantA, ana)
	require.NoError(t, err)
	cur.Agent = pbxdomain.AgentSnapshot{State: pbxdomain.AgentLoggedOut}
	_, err = h.save(t, h.tenantA, cur)
	require.NoError(t, err)
	h.login(t, h.tenantA, ben, ext)
}

// Scenario "Two offers race for one agent": the conditional reservation
// lets exactly one of two concurrent transactions win.
func TestAgentStore_ConcurrentReserveExactlyOneWins(t *testing.T) {
	h := newAgentHarness(t)
	p := h.principal(t, h.tenantA)
	require.NoError(t, h.ensure(t, h.tenantA, p))
	h.login(t, h.tenantA, p, h.extension(t, h.tenantA, "1001"))

	const racers = 2
	start := make(chan struct{})
	results := make([]bool, racers)
	errs := make([]error, racers)
	reservations := make([]ports.AgentReservation, racers)
	var wg sync.WaitGroup
	for i := range racers {
		reservations[i] = queueReservation()
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
				<-start
				var err error
				_, results[i], err = h.agents.Reserve(ctx, tx, h.tenantA, p, reservations[i])
				if err == nil && results[i] {
					time.Sleep(50 * time.Millisecond) // hold the row lock while the other waits
				}
				return err
			})
		}()
	}
	close(start)
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.NotEqual(t, results[0], results[1], "exactly one reservation wins")

	winner := reservations[0]
	if results[1] {
		winner = reservations[1]
	}
	rec, err := h.get(t, h.tenantA, p)
	require.NoError(t, err)
	assert.Equal(t, pbxdomain.AgentReserved, rec.Agent.State)
	assert.Equal(t, winner.ID, rec.ReservationID)
	assert.Equal(t, "queue", rec.Agent.ReservedKind)
	assert.Equal(t, winner.Ref.String(), rec.Agent.ReservedRef)
	assert.WithinDuration(t, time.Now().Add(winner.TTL), rec.Agent.ReservedUntil, 5*time.Second)
	assert.Equal(t, int64(2), rec.Version, "login then reserve")
}

// A pending request makes the agent unreservable, and only Ready reserves.
func TestAgentStore_ReserveNeedsReadyWithoutPending(t *testing.T) {
	h := newAgentHarness(t)
	p := h.principal(t, h.tenantA)
	require.NoError(t, h.ensure(t, h.tenantA, p))

	ok, err := h.reserve(t, h.tenantA, p, queueReservation())
	require.NoError(t, err)
	assert.False(t, ok, "a logged-out agent is not reserved")

	rec := h.login(t, h.tenantA, p, h.extension(t, h.tenantA, "1001"))
	rec.Agent.PendingState = pbxdomain.AgentLoggedOut
	_, err = h.save(t, h.tenantA, rec)
	require.NoError(t, err)
	ok, err = h.reserve(t, h.tenantA, p, queueReservation())
	require.NoError(t, err)
	assert.False(t, ok, "a pending request blocks a reservation")
}

// The release returns the reserved agent to Ready only under its own
// reservation; a stale release is a no-op; a pending state wins over Ready.
func TestAgentStore_ReleaseUnderOwnReservation(t *testing.T) {
	h := newAgentHarness(t)
	p := h.principal(t, h.tenantA)
	require.NoError(t, h.ensure(t, h.tenantA, p))
	h.login(t, h.tenantA, p, h.extension(t, h.tenantA, "1001"))

	r := queueReservation()
	ok, err := h.reserve(t, h.tenantA, p, r)
	require.NoError(t, err)
	require.True(t, ok)

	ok, err = h.release(t, h.tenantA, p, uuid.New())
	require.NoError(t, err)
	assert.False(t, ok, "another reservation's release does nothing")

	ok, err = h.release(t, h.tenantA, p, r.ID)
	require.NoError(t, err)
	assert.True(t, ok)
	rec, err := h.get(t, h.tenantA, p)
	require.NoError(t, err)
	assert.Equal(t, pbxdomain.AgentReady, rec.Agent.State)
	assert.Equal(t, uuid.Nil, rec.ReservationID)
	assert.Empty(t, rec.Agent.ReservedRef)
	assert.Empty(t, rec.Agent.ReservedKind)
	assert.True(t, rec.Agent.ReservedUntil.IsZero())

	ok, err = h.release(t, h.tenantA, p, r.ID)
	require.NoError(t, err)
	assert.False(t, ok, "a second release is a no-op")

	// Pending NotReady stored while Reserved is applied by the release.
	r2 := queueReservation()
	ok, err = h.reserve(t, h.tenantA, p, r2)
	require.NoError(t, err)
	require.True(t, ok)
	rec, err = h.get(t, h.tenantA, p)
	require.NoError(t, err)
	rec.Agent.PendingState, rec.Agent.PendingReason = pbxdomain.AgentNotReady, "LUNCH"
	_, err = h.save(t, h.tenantA, rec)
	require.NoError(t, err)
	ok, err = h.release(t, h.tenantA, p, r2.ID)
	require.NoError(t, err)
	require.True(t, ok)
	rec, err = h.get(t, h.tenantA, p)
	require.NoError(t, err)
	assert.Equal(t, pbxdomain.AgentNotReady, rec.Agent.State)
	assert.Equal(t, "LUNCH", rec.Agent.Reason)
	assert.Empty(t, rec.Agent.PendingState)

	// Pending LoggedOut logs the agent out and frees the extension.
	rec.Agent = pbxdomain.AgentSnapshot{State: pbxdomain.AgentReady, ExtensionID: rec.Agent.ExtensionID, LoggedInAt: time.Now()}
	_, err = h.save(t, h.tenantA, rec)
	require.NoError(t, err)
	r3 := queueReservation()
	ok, err = h.reserve(t, h.tenantA, p, r3)
	require.NoError(t, err)
	require.True(t, ok)
	rec, err = h.get(t, h.tenantA, p)
	require.NoError(t, err)
	rec.Agent.PendingState = pbxdomain.AgentLoggedOut
	_, err = h.save(t, h.tenantA, rec)
	require.NoError(t, err)
	ok, err = h.release(t, h.tenantA, p, r3.ID)
	require.NoError(t, err)
	require.True(t, ok)
	rec, err = h.get(t, h.tenantA, p)
	require.NoError(t, err)
	assert.Equal(t, pbxdomain.AgentLoggedOut, rec.Agent.State)
	assert.Empty(t, rec.Agent.ExtensionID)
	assert.Empty(t, rec.Agent.PendingState)
}

// Scenario "Another tenant's agent is not found": read, reserve, update and
// release from tenant B never see or touch tenant A's agent.
func TestAgentStore_RLSHidesAndProtectsOtherTenant(t *testing.T) {
	h := newAgentHarness(t)
	p := h.principal(t, h.tenantA)
	require.NoError(t, h.ensure(t, h.tenantA, p))
	rec := h.login(t, h.tenantA, p, h.extension(t, h.tenantA, "1001"))

	_, err := h.get(t, h.tenantB, p)
	assert.ErrorIs(t, err, ports.ErrNotFound, "read")
	ok, err := h.reserve(t, h.tenantB, p, queueReservation())
	require.NoError(t, err)
	assert.False(t, ok, "reserve")
	rec.Agent.State, rec.Agent.Reason = pbxdomain.AgentNotReady, "BREAK"
	_, err = h.save(t, h.tenantB, rec)
	assert.ErrorIs(t, err, ports.ErrNotFound, "update")
	ok, err = h.release(t, h.tenantB, p, uuid.New())
	require.NoError(t, err)
	assert.False(t, ok, "release")

	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.agents.SeedAgentDefaults(ctx, tx, h.tenantA)
	}))
	assert.ErrorIs(t, h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		return h.agents.DisableReasonCode(ctx, tx, h.tenantB, "BREAK")
	}), ports.ErrNotFound, "another tenant's reason code")
	require.NoError(t, h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		codes, err := h.agents.ListReasonCodes(ctx, tx, h.tenantB)
		assert.Empty(t, codes)
		return err
	}))

	got, err := h.get(t, h.tenantA, p)
	require.NoError(t, err)
	assert.Equal(t, pbxdomain.AgentReady, got.Agent.State, "tenant A's agent is untouched")
}

// INV-10, OQ-3 (D-104): the composite keys refuse another tenant's
// principal and extension; both read as not found.
func TestAgentStore_CompositeFKRefusesOtherTenantPrincipalAndExtension(t *testing.T) {
	h := newAgentHarness(t)
	pA := h.principal(t, h.tenantA)
	extA := h.extension(t, h.tenantA, "1001")

	assert.ErrorIs(t, h.ensure(t, h.tenantB, pA), ports.ErrNotFound, "another tenant's principal")

	pB := h.principal(t, h.tenantB)
	require.NoError(t, h.ensure(t, h.tenantB, pB))
	rec, err := h.get(t, h.tenantB, pB)
	require.NoError(t, err)
	rec.Agent = pbxdomain.AgentSnapshot{State: pbxdomain.AgentReady, ExtensionID: extA, LoggedInAt: time.Now()}
	_, err = h.save(t, h.tenantB, rec)
	assert.ErrorIs(t, err, ports.ErrNotFound, "another tenant's extension")
}

// Seeding (design D1): the five reason codes and the settings row are
// created once, idempotently; codes are upserted and disabled, and the
// settings read defaults until a row exists.
func TestAgentStore_SeedReasonCodesAndSettings(t *testing.T) {
	h := newAgentHarness(t)
	var settings ports.AgentSettings
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		settings, err = h.agents.GetAgentSettings(ctx, tx, h.tenantA)
		return err
	}))
	assert.Equal(t, ports.AgentSettings{LoginNotReady: false, OfflineGraceSeconds: 60}, settings, "defaults before seeding")

	for range 2 {
		require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			return h.agents.SeedAgentDefaults(ctx, tx, h.tenantA)
		}))
	}
	var codes []ports.ReasonCode
	list := func() {
		require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			codes, err = h.agents.ListReasonCodes(ctx, tx, h.tenantA)
			return err
		}))
	}
	list()
	require.Len(t, codes, 5)
	byCode := map[string]ports.ReasonCode{}
	for _, c := range codes {
		byCode[c.Code] = c
	}
	for i, code := range []string{"BREAK", "LUNCH", "MEETING", "TRAINING", "ADMIN"} {
		c, ok := byCode[code]
		require.True(t, ok, code)
		assert.Equal(t, string(rune('1'+i)), c.PhoneDigits, code)
		assert.True(t, c.Enabled, code)
		assert.NotEmpty(t, c.Label, code)
		assert.Equal(t, code == "BREAK", c.IsDefault, code)
	}

	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		settings, err = h.agents.GetAgentSettings(ctx, tx, h.tenantA)
		return err
	}))
	assert.Equal(t, 60, settings.OfflineGraceSeconds)
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.agents.UpdateAgentSettings(ctx, tx, h.tenantA, ports.AgentSettings{LoginNotReady: true, OfflineGraceSeconds: 120})
	}))
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		settings, err = h.agents.GetAgentSettings(ctx, tx, h.tenantA)
		return err
	}))
	assert.Equal(t, ports.AgentSettings{LoginNotReady: true, OfflineGraceSeconds: 120}, settings)
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.agents.SeedAgentDefaults(ctx, tx, h.tenantA)
	}))
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		settings, err = h.agents.GetAgentSettings(ctx, tx, h.tenantA)
		return err
	}))
	assert.Equal(t, 120, settings.OfflineGraceSeconds, "seeding again keeps the tenant's settings")
	require.NoError(t, h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		return h.agents.UpdateAgentSettings(ctx, tx, h.tenantB, ports.AgentSettings{OfflineGraceSeconds: 15})
	}), "update creates the row when none exists")

	upsert := func(rc ports.ReasonCode) error {
		return h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			return h.agents.UpsertReasonCode(ctx, tx, h.tenantA, rc)
		})
	}
	require.NoError(t, upsert(ports.ReasonCode{Code: "COACHING", Label: "Coaching", PhoneDigits: "6", Productive: true, AlertAfterMinutes: 30, Enabled: true}))
	assert.ErrorIs(t, upsert(ports.ReasonCode{Code: "BRIEFING", Label: "Briefing", PhoneDigits: "2", Enabled: true}),
		ports.ErrReasonDigitsTaken, "digits 2 are LUNCH's")
	require.NoError(t, upsert(ports.ReasonCode{Code: "LUNCH", Label: "Lunch break", PhoneDigits: "2", IsDefault: false, Enabled: true}), "update in place")
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.agents.DisableReasonCode(ctx, tx, h.tenantA, "MEETING")
	}))
	assert.ErrorIs(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.agents.DisableReasonCode(ctx, tx, h.tenantA, "NOPE")
	}), ports.ErrNotFound)

	list()
	require.Len(t, codes, 6)
	byCode = map[string]ports.ReasonCode{}
	for _, c := range codes {
		byCode[c.Code] = c
	}
	assert.Equal(t, ports.ReasonCode{Code: "COACHING", Label: "Coaching", PhoneDigits: "6", Productive: true, AlertAfterMinutes: 30, Enabled: true}, byCode["COACHING"])
	assert.Equal(t, "Lunch break", byCode["LUNCH"].Label)
	assert.False(t, byCode["MEETING"].Enabled, "disabled, kept for reports")
}

func TestAgentStore_UpsertDefaultMovesFlagAndMapsConstraints(t *testing.T) {
	h := newAgentHarness(t)
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.agents.SeedAgentDefaults(ctx, tx, h.tenantA)
	}))
	upsert := func(rc ports.ReasonCode) error {
		return h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			return h.agents.UpsertReasonCode(ctx, tx, h.tenantA, rc)
		})
	}
	require.NoError(t, upsert(ports.ReasonCode{Code: "COACHING", Label: "Coaching", PhoneDigits: "6", IsDefault: true, Enabled: true}))
	var codes []ports.ReasonCode
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		codes, err = h.agents.ListReasonCodes(ctx, tx, h.tenantA)
		return err
	}))
	var defaults []string
	for _, c := range codes {
		if c.IsDefault {
			defaults = append(defaults, c.Code)
		}
	}
	assert.Equal(t, []string{"COACHING"}, defaults, "exactly one default after the move")

	err := upsert(ports.ReasonCode{Code: "BRIEFING", Label: "Briefing", PhoneDigits: "2", IsDefault: true, Enabled: true})
	require.ErrorIs(t, err, ports.ErrReasonDigitsTaken, "digits clash maps to digits-taken")
	assert.NotErrorIs(t, err, ports.ErrReasonDefaultConflict)
}
