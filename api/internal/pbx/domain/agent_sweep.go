package domain

import "time"

// SweepInput is what the agent sweeper knows about one logged-in agent
// (pbx-queues design D1): its row, whether its membership is still
// Active, and the observed registration of its login extension.
type SweepInput struct {
	Agent             AgentSnapshot
	MembershipActive  bool
	Registered        bool
	UnregisteredSince time.Time // first sweep that saw no device; zero if registered
	OfflineGrace      time.Duration
}

// SweepEvent picks the one event the sweeper applies, if any. A membership
// that is no longer Active logs the agent out (pending while on a call);
// otherwise an expired reservation, an expired wrap-up, or a Ready agent
// whose extension has had no device for the whole grace.
func SweepEvent(in SweepInput, now time.Time) (AgentEvent, bool) {
	a := in.Agent
	if a.State == AgentLoggedOut {
		return AgentEvent{}, false
	}
	if !in.MembershipActive {
		if a.PendingState == AgentLoggedOut {
			return AgentEvent{}, false
		}
		return AgentEvent{Kind: EvMembershipEnded}, true
	}
	switch {
	case a.State == AgentReserved && !a.ReservedUntil.IsZero() && now.After(a.ReservedUntil):
		return AgentEvent{Kind: EvReservationExpired}, true
	case a.State == AgentWrapUp && !a.WrapUpUntil.IsZero() && !now.Before(a.WrapUpUntil):
		return AgentEvent{Kind: EvWrapUpExpired}, true
	case a.State == AgentReady && !in.Registered && !in.UnregisteredSince.IsZero() &&
		now.Sub(in.UnregisteredSince) >= in.OfflineGrace:
		return AgentEvent{Kind: EvDeviceUnregistered, Since: in.UnregisteredSince}, true
	}
	return AgentEvent{}, false
}

// OfflineTracker remembers, per key, when the sweeper first saw no
// registered device. It is the observation the offline grace runs from;
// each instance keeps its own, so a restart starts the grace again.
type OfflineTracker struct {
	since map[string]time.Time
}

// NewOfflineTracker returns an empty tracker.
func NewOfflineTracker() *OfflineTracker {
	return &OfflineTracker{since: map[string]time.Time{}}
}

// Observe records one sweep's view (key to registered) and returns, for
// every unregistered key, when it was first seen so. Keys that registered
// again or left the view are forgotten.
func (t *OfflineTracker) Observe(view map[string]bool, now time.Time) map[string]time.Time {
	next := make(map[string]time.Time, len(view))
	for key, registered := range view {
		if registered {
			continue
		}
		if since, ok := t.since[key]; ok {
			next[key] = since
		} else {
			next[key] = now
		}
	}
	t.since = next
	out := make(map[string]time.Time, len(next))
	for k, v := range next {
		out[k] = v
	}
	return out
}
