package domain

import (
	"time"

	"github.com/google/uuid"
)

// TimedEntry is an open entry as the dispatcher tick sees it: its view
// and when it last heard an announcement.
type TimedEntry struct {
	View    EntryView
	History AnnouncementHistory
}

// WaitAction is what the tick does for one waiting caller: exactly one of
// Exit (close the entry overflowed and send the caller to the exit's
// destination) or Announcement (play it).
type WaitAction struct {
	EntryID      uuid.UUID
	Exit         *QueueExit
	Announcement *Announcement
}

// StaffedMembers counts the members the expected wait divides by (LLD-03
// §3.3.1 EWT): enabled memberships whose agent is logged in and not
// NotReady.
func StaffedMembers(members []MemberSnapshot) int {
	n := 0
	for _, m := range members {
		if m.Enabled && m.Agent.State != AgentLoggedOut && m.Agent.State != AgentNotReady {
			n++
		}
	}
	return n
}

// HandlingTimes turns the talk times of recently completed entries into
// expected-wait samples: talk plus the queue's wrap-up (design D6).
func HandlingTimes(talk []time.Duration, wrapUpSeconds int) []time.Duration {
	out := make([]time.Duration, 0, len(talk))
	for _, t := range talk {
		out = append(out, t+seconds(wrapUpSeconds))
	}
	return out
}

// PlanWaitTimers is the dispatcher tick's timer rows for the open entries
// of q, given in dispatch order (LLD-03 §3.3.2 rows 4-5, then §3.3.1
// announcements). A waiting entry whose maximum wait or leave-empty grace
// has run out exits (DueExit); every other waiting entry may hear its due
// announcement (DueAnnouncements), with its position among the callers
// still holding (waiting or ringing, the exiting ones left out) and the
// expected wait from handling (HandlingTimes samples) and the staffed
// members. Offered and connected entries get nothing.
func PlanWaitTimers(q QueueConfig, entries []TimedEntry, members []MemberSnapshot, handling []time.Duration, now time.Time) []WaitAction {
	var out []WaitAction
	exiting := map[uuid.UUID]bool{}
	for _, e := range entries {
		if exit, ok := DueExit(q, e.View, members, now); ok {
			exiting[e.View.ID] = true
			out = append(out, WaitAction{EntryID: e.View.ID, Exit: &exit})
		}
	}
	staffed := StaffedMembers(members)
	position := 0
	for _, e := range entries {
		if exiting[e.View.ID] || (e.View.Status != EntryWaiting && e.View.Status != EntryOffered) {
			continue
		}
		position++
		var ewt *time.Duration
		if w, ok := EstimateWait(position, handling, staffed); ok {
			ewt = &w
		}
		if due := DueAnnouncements(q, e.View, e.History, ewt, position, now); len(due) > 0 {
			out = append(out, WaitAction{EntryID: e.View.ID, Announcement: &due[0]})
		}
	}
	return out
}
