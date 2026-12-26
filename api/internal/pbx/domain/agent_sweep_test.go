package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"atsap-api/internal/pbx/domain"
)

func sweepIn(a domain.AgentSnapshot) domain.SweepInput {
	return domain.SweepInput{Agent: a, MembershipActive: true, Registered: true, OfflineGrace: 60 * time.Second}
}

// The sweeper's timers (design D1): reservation expiry, wrap-up expiry,
// the offline grace, and a membership that is no longer active.
func TestSweepEvent_Timers(t *testing.T) {
	now := t0

	reserved := domain.AgentSnapshot{State: domain.AgentReserved, ReservedRef: "r", ReservedUntil: now.Add(-time.Second)}
	ev, ok := domain.SweepEvent(sweepIn(reserved), now)
	assert.True(t, ok)
	assert.Equal(t, domain.EvReservationExpired, ev.Kind)
	reserved.ReservedUntil = now.Add(time.Second)
	_, ok = domain.SweepEvent(sweepIn(reserved), now)
	assert.False(t, ok, "a reservation still inside its deadline stays")

	wrap := domain.AgentSnapshot{State: domain.AgentWrapUp, WrapUpUntil: now}
	ev, ok = domain.SweepEvent(sweepIn(wrap), now)
	assert.True(t, ok)
	assert.Equal(t, domain.EvWrapUpExpired, ev.Kind)
	wrap.WrapUpUntil = now.Add(time.Second)
	_, ok = domain.SweepEvent(sweepIn(wrap), now)
	assert.False(t, ok)

	ready := domain.AgentSnapshot{State: domain.AgentReady, ExtensionID: "e"}
	in := sweepIn(ready)
	in.Registered = false
	in.UnregisteredSince = now.Add(-60 * time.Second)
	ev, ok = domain.SweepEvent(in, now)
	assert.True(t, ok)
	assert.Equal(t, domain.EvDeviceUnregistered, ev.Kind)
	assert.Equal(t, in.UnregisteredSince, ev.Since)
	in.UnregisteredSince = now.Add(-59 * time.Second)
	_, ok = domain.SweepEvent(in, now)
	assert.False(t, ok, "inside the grace a reboot is absorbed")
	in.UnregisteredSince = time.Time{}
	_, ok = domain.SweepEvent(in, now)
	assert.False(t, ok, "not yet observed unregistered")

	notReady := domain.AgentSnapshot{State: domain.AgentNotReady, Reason: "LUNCH"}
	in = sweepIn(notReady)
	in.Registered, in.UnregisteredSince = false, now.Add(-time.Hour)
	_, ok = domain.SweepEvent(in, now)
	assert.False(t, ok, "only a Ready agent goes offline")

	_, ok = domain.SweepEvent(sweepIn(domain.AgentSnapshot{State: domain.AgentBusy}), now)
	assert.False(t, ok)
}

func TestSweepEvent_InactiveMembershipLogsOutUnlessAlreadyPending(t *testing.T) {
	in := sweepIn(domain.AgentSnapshot{State: domain.AgentWrapUp, WrapUpUntil: t0.Add(-time.Second)})
	in.MembershipActive = false
	ev, ok := domain.SweepEvent(in, t0)
	assert.True(t, ok)
	assert.Equal(t, domain.EvMembershipEnded, ev.Kind, "the logout wins over the timer")

	in.Agent = domain.AgentSnapshot{State: domain.AgentBusy, PendingState: domain.AgentLoggedOut}
	_, ok = domain.SweepEvent(in, t0)
	assert.False(t, ok, "a pending logout is not asked for again")

	in.Agent = domain.AgentSnapshot{State: domain.AgentLoggedOut}
	_, ok = domain.SweepEvent(in, t0)
	assert.False(t, ok)
}

// The tracker remembers when each key was first seen unregistered and
// forgets it as soon as it registers again or leaves the view.
func TestOfflineTracker_RemembersFirstUnregisteredSighting(t *testing.T) {
	tr := domain.NewOfflineTracker()
	got := tr.Observe(map[string]bool{"a": false, "b": true}, t0)
	assert.Equal(t, map[string]time.Time{"a": t0}, got)

	got = tr.Observe(map[string]bool{"a": false, "b": false}, t0.Add(5*time.Second))
	assert.Equal(t, map[string]time.Time{"a": t0, "b": t0.Add(5 * time.Second)}, got)

	got = tr.Observe(map[string]bool{"a": true, "b": false}, t0.Add(10*time.Second))
	assert.Equal(t, map[string]time.Time{"b": t0.Add(5 * time.Second)}, got, "registering again resets the grace")

	got = tr.Observe(map[string]bool{"a": false}, t0.Add(15*time.Second))
	assert.Equal(t, map[string]time.Time{"a": t0.Add(15 * time.Second)}, got, "a key that left the view is forgotten")
}
