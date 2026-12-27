package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

func secs(n int) time.Duration { return time.Duration(n) * time.Second }

func samplesOf(n int, each time.Duration) []time.Duration {
	out := make([]time.Duration, n)
	for i := range out {
		out[i] = each
	}
	return out
}

// Scenario "An unknown expected wait is not spoken": fewer than five
// samples, nobody staffed, or no position give no estimate.
func TestEstimateWait_UnknownBelowFiveSamplesOrNoStaff(t *testing.T) {
	cases := []struct {
		name     string
		position int
		samples  []time.Duration
		staffed  int
	}{
		{name: "four samples", position: 1, samples: samplesOf(4, secs(120)), staffed: 2},
		{name: "no samples", position: 1, samples: nil, staffed: 2},
		{name: "nobody staffed", position: 1, samples: samplesOf(5, secs(120)), staffed: 0},
		{name: "negative staffed", position: 1, samples: samplesOf(5, secs(120)), staffed: -1},
		{name: "no position", position: 0, samples: samplesOf(5, secs(120)), staffed: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ewt, ok := domain.EstimateWait(tc.position, tc.samples, tc.staffed)
			assert.False(t, ok)
			assert.Zero(t, ewt)
		})
	}
}

// Scenario "The expected wait follows the recent handling time":
// EWT(p) = ceil(p × AHT / max(1, staffed)).
func TestEstimateWait_P3Aht120Staffed2IsThreeMinutes(t *testing.T) {
	cases := []struct {
		name     string
		position int
		samples  []time.Duration
		staffed  int
		want     time.Duration
	}{
		{name: "p3, AHT 120 s, staffed 2", position: 3, samples: samplesOf(5, secs(120)), staffed: 2, want: 3 * time.Minute},
		{name: "mean of mixed samples", position: 1, samples: []time.Duration{secs(60), secs(120), secs(180), secs(60), secs(180)}, staffed: 1, want: secs(120)},
		{name: "rounded up, never down", position: 1, samples: []time.Duration{secs(1), secs(1), secs(1), secs(1), secs(1) + 1}, staffed: 3, want: time.Second/3 + 1},
		{name: "five samples is enough", position: 2, samples: samplesOf(5, secs(30)), staffed: 1, want: time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ewt, ok := domain.EstimateWait(tc.position, tc.samples, tc.staffed)
			require.True(t, ok)
			assert.Equal(t, tc.want, ewt)
		})
	}
}

// announcing is a queue announcing position and EWT at 15 s and every
// 60 s, with no periodic prompt.
func announcing(mode domain.QueueAnnounceMode) domain.QueueConfig {
	q := validQueue()
	q.AnnounceMode = mode
	return q
}

func ewtOf(d time.Duration) *time.Duration { return &d }

func kinds(as []domain.Announcement) []domain.AnnouncementKind {
	out := make([]domain.AnnouncementKind, 0, len(as))
	for _, a := range as {
		out = append(out, a.Kind)
	}
	return out
}

// Scenario "The first announcement comes after the configured delay":
// first at announce_first_seconds, then every announce_every_seconds
// (0 = once), position then EWT, and no two announcements within 10 s
// (position/EWT before periodic when due together).
func TestDueAnnouncements_FirstAt15ThenEvery60WithSpacing(t *testing.T) {
	entered := t0
	entry := domain.EntryView{ID: entryID(1), Status: domain.EntryWaiting, EnteredAt: entered}
	periodic := announcing(domain.AnnounceBoth)
	periodic.PeriodicPrompt = "sound:queue-periodic-announce"
	periodic.PeriodicEverySeconds = 30
	once := announcing(domain.AnnounceBoth)
	once.AnnounceEverySeconds = 0
	atJoin := announcing(domain.AnnounceBoth)
	atJoin.AnnounceFirstSeconds = 0
	cases := []struct {
		name    string
		q       domain.QueueConfig
		hist    domain.AnnouncementHistory
		elapsed time.Duration
		want    []domain.AnnouncementKind
	}{
		{name: "before the first delay", q: announcing(domain.AnnounceBoth), elapsed: secs(14)},
		{name: "first at 15 s", q: announcing(domain.AnnounceBoth), elapsed: secs(15), want: []domain.AnnouncementKind{domain.AnnouncementPositionWait}},
		{name: "first late is still due", q: announcing(domain.AnnounceBoth), elapsed: secs(40), want: []domain.AnnouncementKind{domain.AnnouncementPositionWait}},
		{name: "first delay 0 announces at join", q: atJoin, elapsed: 0, want: []domain.AnnouncementKind{domain.AnnouncementPositionWait}},
		{
			name: "repeat not yet", q: announcing(domain.AnnounceBoth), elapsed: secs(74),
			hist: domain.AnnouncementHistory{LastAnnouncedAt: entered.Add(secs(15))},
		},
		{
			name: "repeat 60 s after the last", q: announcing(domain.AnnounceBoth), elapsed: secs(75),
			hist: domain.AnnouncementHistory{LastAnnouncedAt: entered.Add(secs(15))},
			want: []domain.AnnouncementKind{domain.AnnouncementPositionWait},
		},
		{
			name: "every 0 announces once only", q: once, elapsed: secs(600),
			hist: domain.AnnouncementHistory{LastAnnouncedAt: entered.Add(secs(15))},
		},
		{name: "mode none says nothing", q: announcing(domain.AnnounceNone), elapsed: secs(600)},
		{name: "periodic before its interval", q: periodic, elapsed: secs(29), hist: domain.AnnouncementHistory{LastAnnouncedAt: entered.Add(secs(15))}},
		{
			name: "periodic at its interval", q: periodic, elapsed: secs(30),
			hist: domain.AnnouncementHistory{LastAnnouncedAt: entered.Add(secs(15))},
			want: []domain.AnnouncementKind{domain.AnnouncementPeriodic},
		},
		{
			name: "periodic repeats after the last periodic", q: periodic, elapsed: secs(60),
			hist: domain.AnnouncementHistory{LastAnnouncedAt: entered.Add(secs(15)), LastPeriodicAt: entered.Add(secs(30))},
			want: []domain.AnnouncementKind{domain.AnnouncementPeriodic},
		},
		{
			name: "due together: position/EWT first", q: periodic, elapsed: secs(75),
			hist: domain.AnnouncementHistory{LastAnnouncedAt: entered.Add(secs(15)), LastPeriodicAt: entered.Add(secs(45))},
			want: []domain.AnnouncementKind{domain.AnnouncementPositionWait},
		},
		{
			name: "the other waits 10 s after the last start", q: periodic, elapsed: secs(84),
			hist: domain.AnnouncementHistory{LastAnnouncedAt: entered.Add(secs(75)), LastPeriodicAt: entered.Add(secs(45))},
		},
		{
			name: "then plays at 10 s", q: periodic, elapsed: secs(85),
			hist: domain.AnnouncementHistory{LastAnnouncedAt: entered.Add(secs(75)), LastPeriodicAt: entered.Add(secs(45))},
			want: []domain.AnnouncementKind{domain.AnnouncementPeriodic},
		},
		{
			name: "a periodic within 10 s holds back the position", q: periodic, elapsed: secs(76),
			hist: domain.AnnouncementHistory{LastAnnouncedAt: entered.Add(secs(15)), LastPeriodicAt: entered.Add(secs(70))},
		},
		{
			name: "periodic still plays when mode is none", q: func() domain.QueueConfig { q := periodic; q.AnnounceMode = domain.AnnounceNone; return q }(),
			elapsed: secs(30), want: []domain.AnnouncementKind{domain.AnnouncementPeriodic},
		},
		{
			name: "periodic needs a prompt", q: func() domain.QueueConfig { q := periodic; q.PeriodicPrompt = ""; return q }(),
			elapsed: secs(30), hist: domain.AnnouncementHistory{LastAnnouncedAt: entered.Add(secs(15))},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := domain.DueAnnouncements(tc.q, entry, tc.hist, ewtOf(3*time.Minute), 3, entered.Add(tc.elapsed))
			assert.Equal(t, tc.want, nilIfEmpty(kinds(got)))
		})
	}

	t.Run("position then EWT, as media and text", func(t *testing.T) {
		got := domain.DueAnnouncements(announcing(domain.AnnounceBoth), entry, domain.AnnouncementHistory{}, ewtOf(3*time.Minute), 3, entered.Add(secs(15)))
		require.Len(t, got, 1)
		assert.Equal(t, "You are caller number 3. Your expected wait is about 3 minutes", got[0].Text)
		assert.Equal(t, []string{
			"sound:queue-thereare", "number:3", "sound:queue-callswaiting",
			"sound:queue-holdtime", "number:3", "sound:queue-minutes",
		}, got[0].Media)
	})
	t.Run("periodic plays the prompt as given", func(t *testing.T) {
		got := domain.DueAnnouncements(periodic, entry, domain.AnnouncementHistory{LastAnnouncedAt: entered.Add(secs(15))}, nil, 3, entered.Add(secs(30)))
		require.Len(t, got, 1)
		assert.Equal(t, []string{"sound:queue-periodic-announce"}, got[0].Media)
		assert.Empty(t, got[0].Text, "a prompt name is never shown (AC-10.6)")
	})
	t.Run("only waiting callers hear announcements", func(t *testing.T) {
		for _, s := range []domain.EntryStatus{domain.EntryOffered, domain.EntryConnected, domain.EntryOverflowed, ""} {
			e := entry
			e.Status = s
			assert.Empty(t, domain.DueAnnouncements(periodic, e, domain.AnnouncementHistory{}, ewtOf(time.Minute), 1, entered.Add(time.Hour)), s)
		}
	})
	t.Run("position mode without a position says nothing", func(t *testing.T) {
		assert.Empty(t, domain.DueAnnouncements(announcing(domain.AnnouncePosition), entry, domain.AnnouncementHistory{}, ewtOf(time.Minute), 0, entered.Add(secs(15))))
	})
	t.Run("both without a position speaks the wait only", func(t *testing.T) {
		got := domain.DueAnnouncements(announcing(domain.AnnounceBoth), entry, domain.AnnouncementHistory{}, ewtOf(time.Minute), 0, entered.Add(secs(15)))
		require.Len(t, got, 1)
		assert.Equal(t, "Your expected wait is about 1 minute", got[0].Text)
	})
	t.Run("both without a position or a wait says nothing", func(t *testing.T) {
		assert.Empty(t, domain.DueAnnouncements(announcing(domain.AnnounceBoth), entry, domain.AnnouncementHistory{}, nil, 0, entered.Add(secs(15))))
	})
}

func nilIfEmpty(ks []domain.AnnouncementKind) []domain.AnnouncementKind {
	if len(ks) == 0 {
		return nil
	}
	return ks
}

// Scenario "An unknown expected wait is not spoken": position only, or
// "Please continue to hold" when only the wait is configured.
func TestDueAnnouncements_EwtOnlyModeUnknownSaysContinueToHold(t *testing.T) {
	entry := domain.EntryView{ID: entryID(1), Status: domain.EntryWaiting, EnteredAt: t0}
	at := t0.Add(secs(15))
	cases := []struct {
		name      string
		mode      domain.QueueAnnounceMode
		ewt       *time.Duration
		wantText  string
		wantMedia []string
	}{
		{
			name: "ewt mode, unknown", mode: domain.AnnounceEWT,
			wantText: "Please continue to hold", wantMedia: []string{"sound:queue-thankyou"},
		},
		{
			name: "ewt mode, known", mode: domain.AnnounceEWT, ewt: ewtOf(4 * time.Minute),
			wantText:  "Your expected wait is about 4 minutes",
			wantMedia: []string{"sound:queue-holdtime", "number:4", "sound:queue-minutes"},
		},
		{
			name: "both, unknown: position only", mode: domain.AnnounceBoth,
			wantText:  "You are caller number 2",
			wantMedia: []string{"sound:queue-thereare", "number:2", "sound:queue-callswaiting"},
		},
		{
			name: "position mode ignores a known wait", mode: domain.AnnouncePosition, ewt: ewtOf(time.Minute),
			wantText:  "You are caller number 2",
			wantMedia: []string{"sound:queue-thereare", "number:2", "sound:queue-callswaiting"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := domain.DueAnnouncements(announcing(tc.mode), entry, domain.AnnouncementHistory{}, tc.ewt, 2, at)
			require.Len(t, got, 1)
			assert.Equal(t, domain.AnnouncementPositionWait, got[0].Kind)
			assert.Equal(t, tc.wantText, got[0].Text)
			assert.Equal(t, tc.wantMedia, got[0].Media)
		})
	}
}

// Rounding: up to whole minutes; under a minute "less than a minute";
// over 30 minutes "more than 30 minutes".
func TestDueAnnouncements_RoundingTexts(t *testing.T) {
	entry := domain.EntryView{ID: entryID(1), Status: domain.EntryWaiting, EnteredAt: t0}
	cases := []struct {
		ewt       time.Duration
		wantText  string
		wantMedia []string
	}{
		{0, "Your expected wait is less than a minute", []string{"sound:queue-holdtime", "sound:queue-less-than", "number:1", "sound:queue-minute"}},
		{secs(59), "Your expected wait is less than a minute", []string{"sound:queue-holdtime", "sound:queue-less-than", "number:1", "sound:queue-minute"}},
		{secs(60), "Your expected wait is about 1 minute", []string{"sound:queue-holdtime", "number:1", "sound:queue-minute"}},
		{secs(61), "Your expected wait is about 2 minutes", []string{"sound:queue-holdtime", "number:2", "sound:queue-minutes"}},
		{secs(150), "Your expected wait is about 3 minutes", []string{"sound:queue-holdtime", "number:3", "sound:queue-minutes"}},
		{30 * time.Minute, "Your expected wait is about 30 minutes", []string{"sound:queue-holdtime", "number:30", "sound:queue-minutes"}},
		{30*time.Minute + time.Second, "Your expected wait is more than 30 minutes", []string{"sound:queue-thankyou"}},
		{3 * time.Hour, "Your expected wait is more than 30 minutes", []string{"sound:queue-thankyou"}},
	}
	for _, tc := range cases {
		t.Run(tc.ewt.String(), func(t *testing.T) {
			got := domain.DueAnnouncements(announcing(domain.AnnounceEWT), entry, domain.AnnouncementHistory{}, ewtOf(tc.ewt), 1, t0.Add(secs(15)))
			require.Len(t, got, 1)
			assert.Equal(t, tc.wantText, got[0].Text)
			assert.Equal(t, tc.wantMedia, got[0].Media)
		})
	}
}

func member(state domain.AgentState) domain.MemberSnapshot {
	m := ready(1, 0)
	m.Agent.State = state
	return m
}

func members(states ...domain.AgentState) []domain.MemberSnapshot {
	out := make([]domain.MemberSnapshot, 0, len(states))
	for i, s := range states {
		m := member(s)
		m.PrincipalID, m.Position = pid(i+1), i+1
		out = append(out, m)
	}
	return out
}

func ext(n string) *domain.FlowDestination {
	return &domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: n}
}

// Scenario "A queue with nobody logged in refuses to hold the caller":
// always never refuses; staffed needs a member logged in; ready needs a
// member Ready, Reserved, Busy or WrapUp. A disabled membership counts
// for nobody.
func TestJoinAllowed_JoinWhenTable(t *testing.T) {
	disabled := members(domain.AgentReady)
	disabled[0].Enabled = false
	cases := []struct {
		name    string
		when    domain.QueueJoinWhen
		members []domain.MemberSnapshot
		allowed bool
	}{
		{name: "always, nobody", when: domain.JoinAlways, allowed: true},
		{name: "always, all logged out", when: domain.JoinAlways, members: members(domain.AgentLoggedOut), allowed: true},
		{name: "staffed, nobody", when: domain.JoinStaffed},
		{name: "staffed, all logged out", when: domain.JoinStaffed, members: members(domain.AgentLoggedOut, domain.AgentLoggedOut)},
		{name: "staffed, one not ready", when: domain.JoinStaffed, members: members(domain.AgentLoggedOut, domain.AgentNotReady), allowed: true},
		{name: "staffed, disabled membership", when: domain.JoinStaffed, members: disabled},
		{name: "ready, only not ready", when: domain.JoinReady, members: members(domain.AgentNotReady, domain.AgentLoggedOut)},
		{name: "ready, one ready", when: domain.JoinReady, members: members(domain.AgentNotReady, domain.AgentReady), allowed: true},
		{name: "ready, one reserved", when: domain.JoinReady, members: members(domain.AgentReserved), allowed: true},
		{name: "ready, one busy", when: domain.JoinReady, members: members(domain.AgentBusy), allowed: true},
		{name: "ready, one wrap-up", when: domain.JoinReady, members: members(domain.AgentWrapUp), allowed: true},
		{name: "ready, disabled membership", when: domain.JoinReady, members: disabled},
		{name: "unknown rule refuses", when: domain.QueueJoinWhen("sometimes"), members: members(domain.AgentReady)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := validQueue()
			q.JoinWhen = tc.when
			q.Overflow, q.NoAgents = ext("200"), ext("300")
			ok, exit := domain.JoinAllowed(q, 0, tc.members)
			assert.Equal(t, tc.allowed, ok)
			if tc.allowed {
				assert.Equal(t, domain.QueueExit{}, exit)
				return
			}
			assert.Equal(t, domain.QueueExit{Reason: domain.EndReasonJoinEmpty, Event: domain.EntryEventJoinEmpty, Destination: ext("300")}, exit)
		})
	}

	t.Run("join-empty without a no-agents destination goes to overflow", func(t *testing.T) {
		q := validQueue()
		q.Overflow, q.NoAgents = ext("200"), nil
		ok, exit := domain.JoinAllowed(q, 0, nil)
		assert.False(t, ok)
		assert.Equal(t, ext("200"), exit.Destination)
	})
}

// Scenario "A full queue with no full destination gives busy": full is
// checked before join-empty; no full destination means a busy refusal
// (a nil Destination).
func TestJoinAllowed_FullBeatsJoinEmpty(t *testing.T) {
	cases := []struct {
		name    string
		waiting int
		full    *domain.FlowDestination
		members []domain.MemberSnapshot
		allowed bool
		want    domain.QueueExit
	}{
		{name: "one below the limit", waiting: 49, members: members(domain.AgentReady), allowed: true},
		{name: "at the limit, busy", waiting: 50, members: members(domain.AgentReady), want: domain.QueueExit{Reason: domain.EndReasonFull, Event: domain.EntryEventFull}},
		{name: "above the limit, full destination", waiting: 51, full: ext("400"), members: members(domain.AgentReady), want: domain.QueueExit{Reason: domain.EndReasonFull, Event: domain.EntryEventFull, Destination: ext("400")}},
		{name: "full and empty: full wins", waiting: 50, want: domain.QueueExit{Reason: domain.EndReasonFull, Event: domain.EntryEventFull}},
		{name: "empty, not full: join-empty", waiting: 0, want: domain.QueueExit{Reason: domain.EndReasonJoinEmpty, Event: domain.EntryEventJoinEmpty, Destination: ext("300")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := validQueue()
			q.MaxWaiting = 50
			q.Overflow, q.NoAgents, q.Full = ext("200"), ext("300"), tc.full
			ok, exit := domain.JoinAllowed(q, tc.waiting, tc.members)
			assert.Equal(t, tc.allowed, ok)
			assert.Equal(t, tc.want, exit)
		})
	}
}

// The overflow order table of LLD-03 §3.3.2 on a tick: max wait beats
// leave-empty; an offered entry is not overflowed mid-ring; leave-empty
// waits leave_grace_seconds from the later of the last logout and the
// caller's entry. The exit DueExit names is one NextEntryState accepts.
func TestNextEntryState_OrderTable(t *testing.T) {
	entered := t0
	loggedOut := func(at time.Time) []domain.MemberSnapshot {
		ms := members(domain.AgentLoggedOut, domain.AgentLoggedOut)
		ms[0].StateSince = at.Add(-time.Minute)
		ms[1].StateSince = at
		return ms
	}
	staffed := members(domain.AgentNotReady)
	disabled := members(domain.AgentReady)
	disabled[0].Enabled = false
	maxWait := domain.QueueExit{Reason: domain.EndReasonMaxWait, Event: domain.EntryEventExitWithTimeout, Destination: ext("200")}
	leaveEmpty := domain.QueueExit{Reason: domain.EndReasonLeaveEmpty, Event: domain.EntryEventExitEmpty, Destination: ext("300")}
	cases := []struct {
		name     string
		status   domain.EntryStatus
		leave    domain.QueueLeaveWhen
		noAgents *domain.FlowDestination
		members  []domain.MemberSnapshot
		elapsed  time.Duration
		want     *domain.QueueExit
	}{
		{name: "waiting, staffed, before max wait", status: domain.EntryWaiting, members: staffed, elapsed: secs(599)},
		{name: "waiting, max wait reached", status: domain.EntryWaiting, members: staffed, elapsed: secs(600), want: &maxWait},
		{name: "offered at max wait finishes its ring", status: domain.EntryOffered, members: staffed, elapsed: secs(900)},
		{name: "max wait beats leave-empty", status: domain.EntryWaiting, members: loggedOut(entered), elapsed: secs(600), want: &maxWait},
		{name: "empty within grace", status: domain.EntryWaiting, members: loggedOut(entered.Add(secs(100))), elapsed: secs(129)},
		{name: "empty for the grace", status: domain.EntryWaiting, members: loggedOut(entered.Add(secs(100))), elapsed: secs(130), want: &leaveEmpty},
		{name: "joined an empty queue: grace from entry", status: domain.EntryWaiting, members: loggedOut(entered.Add(-time.Hour)), elapsed: secs(30), want: &leaveEmpty},
		{name: "joined an empty queue, within grace", status: domain.EntryWaiting, members: loggedOut(entered.Add(-time.Hour)), elapsed: secs(29)},
		{name: "no members at all", status: domain.EntryWaiting, elapsed: secs(30), want: &leaveEmpty},
		{name: "only a disabled membership logged in", status: domain.EntryWaiting, members: disabled, elapsed: secs(30), want: &leaveEmpty},
		{
			name: "empty without a no-agents destination goes to overflow", status: domain.EntryWaiting, noAgents: nil, leave: domain.LeaveUnstaffed,
			members: loggedOut(entered), elapsed: secs(30),
			want: &domain.QueueExit{Reason: domain.EndReasonLeaveEmpty, Event: domain.EntryEventExitEmpty, Destination: ext("200")},
		},
		{name: "leave never keeps an empty queue's caller", status: domain.EntryWaiting, leave: domain.LeaveNever, members: loggedOut(entered), elapsed: secs(300)},
		{name: "offered is never left empty", status: domain.EntryOffered, members: loggedOut(entered), elapsed: secs(300)},
		{name: "connected never exits", status: domain.EntryConnected, elapsed: time.Hour},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := validQueue()
			q.Overflow, q.NoAgents = ext("200"), ext("300")
			if tc.leave != "" {
				q.LeaveWhen = tc.leave
				q.NoAgents = tc.noAgents
			}
			e := domain.EntryView{ID: entryID(1), Status: tc.status, EnteredAt: entered, OfferID: offerA}
			now := entered.Add(tc.elapsed)
			exit, ok := domain.DueExit(q, e, tc.members, now)
			if tc.want == nil {
				assert.False(t, ok)
				assert.Equal(t, domain.QueueExit{}, exit)
				return
			}
			require.True(t, ok)
			assert.Equal(t, *tc.want, exit)
			next, effects, err := domain.NextEntryState(e, domain.EntryEvent{Kind: domain.EvEntryOverflow, Reason: exit.Reason}, q, now)
			require.NoError(t, err)
			assert.Equal(t, domain.EntryOverflowed, next.Status)
			assert.Equal(t, exit.Event, effects[0].Event)
		})
	}

	t.Run("NextEntryState refuses max wait on a ringing entry", func(t *testing.T) {
		e := domain.EntryView{ID: entryID(1), Status: domain.EntryOffered, EnteredAt: entered, OfferID: offerA}
		_, _, err := domain.NextEntryState(e, domain.EntryEvent{Kind: domain.EvEntryOverflow, Reason: domain.EndReasonMaxWait}, validQueue(), entered.Add(time.Hour))
		require.ErrorIs(t, err, domain.ErrIllegalEntryTransition)
	})
}
