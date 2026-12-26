package domain

import (
	"fmt"
	"strings"
	"time"
)

// Announcement and EWT constants (LLD-03 §3.3.1, design D6).
const (
	// MinEWTSamples is the fewest completed calls an estimate needs.
	MinEWTSamples = 5
	// AnnouncementSpacing is the least time between two announcements'
	// starts.
	AnnouncementSpacing = 10 * time.Second
	// MaxSpokenEWT is the longest wait spoken as a number of minutes.
	MaxSpokenEWT = 30 * time.Minute
)

// EstimateWait is the expected wait of the caller at position (1-based):
// ceil(position × AHT / staffed), where AHT is the mean of samples (the
// queue's recent handling times, chosen by the caller: the last 20
// completed entries in the last 60 minutes). It is unknown (false) with
// fewer than MinEWTSamples samples, nobody staffed, or no position.
func EstimateWait(position int, samples []time.Duration, staffed int) (time.Duration, bool) {
	if len(samples) < MinEWTSamples || staffed < 1 || position < 1 {
		return 0, false
	}
	var total time.Duration
	for _, s := range samples {
		total += s
	}
	num := int64(position) * int64(total)
	den := int64(len(samples)) * int64(staffed)
	return time.Duration((num + den - 1) / den), true
}

// AnnouncementKind says which timer an announcement belongs to, so the
// caller records it in last_announced_at or last_periodic_at.
type AnnouncementKind string

// The announcement kinds.
const (
	AnnouncementPositionWait AnnouncementKind = "position_wait"
	AnnouncementPeriodic     AnnouncementKind = "periodic"
)

// Announcement is one playback for a waiting caller: Media are the
// engine media in order (sound: and number: refs, or the queue's prompt
// as configured), and Text is what it says, for logs and tests. A
// periodic prompt has no Text: a prompt name is never shown (AC-10.6).
type Announcement struct {
	Kind  AnnouncementKind
	Text  string
	Media []string
}

// AnnouncementHistory is when the entry's last announcements started
// (queue_entries.last_announced_at, last_periodic_at); zero is never.
type AnnouncementHistory struct {
	LastAnnouncedAt time.Time
	LastPeriodicAt  time.Time
}

// The core sounds the announcements use (design D6). Asterisk has no
// "more than" or "please continue to hold" recording, so both play
// "Thank you for your patience" until the prompt library exists.
const (
	soundPosition   = "sound:queue-thereare"     // "You are currently caller number"
	soundPositionEn = "sound:queue-callswaiting" // "waiting"
	soundHoldTime   = "sound:queue-holdtime"     // "The estimated hold time is currently"
	soundLessThan   = "sound:queue-less-than"
	soundMinute     = "sound:queue-minute"
	soundMinutes    = "sound:queue-minutes"
	soundThankYou   = "sound:queue-thankyou"
)

// DueAnnouncements is the announcement due for entry e at now (LLD-03
// §3.3.1 announcement rules), nil when none is. Only a waiting entry
// hears one. The position/EWT announcement is due announce_first_seconds
// after entry, then every announce_every_seconds after the last (0 =
// once); the periodic prompt every periodic_every_seconds after the last
// (or after entry). Due together, position/EWT goes first; none starts
// within AnnouncementSpacing of the last one, so at most one is returned
// and the other comes on a later tick. ewt nil is unknown (or suppressed
// during a database outage); position is the entry's 1-based rank, 0 if
// unknown.
func DueAnnouncements(q QueueConfig, e EntryView, h AnnouncementHistory, ewt *time.Duration, position int, now time.Time) []Announcement {
	if e.Status != EntryWaiting {
		return nil
	}
	last := h.LastAnnouncedAt
	if h.LastPeriodicAt.After(last) {
		last = h.LastPeriodicAt
	}
	if !last.IsZero() && now.Before(last.Add(AnnouncementSpacing)) {
		return nil
	}
	if positionWaitDue(q, e, h, now) {
		if a, ok := positionWait(q.AnnounceMode, ewt, position); ok {
			return []Announcement{a}
		}
	}
	if q.PeriodicPrompt != "" && q.PeriodicEverySeconds > 0 &&
		!now.Before(orTime(h.LastPeriodicAt, e.EnteredAt).Add(seconds(q.PeriodicEverySeconds))) {
		return []Announcement{{Kind: AnnouncementPeriodic, Media: []string{q.PeriodicPrompt}}}
	}
	return nil
}

func positionWaitDue(q QueueConfig, e EntryView, h AnnouncementHistory, now time.Time) bool {
	if h.LastAnnouncedAt.IsZero() {
		return !now.Before(e.EnteredAt.Add(seconds(q.AnnounceFirstSeconds)))
	}
	return q.AnnounceEverySeconds > 0 && !now.Before(h.LastAnnouncedAt.Add(seconds(q.AnnounceEverySeconds)))
}

// positionWait builds the position/EWT announcement for mode, or false
// when it has nothing to say.
func positionWait(mode QueueAnnounceMode, ewt *time.Duration, position int) (Announcement, bool) {
	var texts, media []string
	add := func(t string, m ...string) {
		texts = append(texts, t)
		media = append(media, m...)
	}
	if (mode == AnnouncePosition || mode == AnnounceBoth) && position > 0 {
		add(fmt.Sprintf("You are caller number %d", position), soundPosition, fmt.Sprintf("number:%d", position), soundPositionEn)
	}
	if mode == AnnounceEWT || mode == AnnounceBoth {
		switch {
		case ewt != nil:
			t, m := spokenWait(*ewt)
			add(t, m...)
		case mode == AnnounceEWT:
			add("Please continue to hold", soundThankYou)
		}
	}
	if len(texts) == 0 {
		return Announcement{}, false
	}
	return Announcement{Kind: AnnouncementPositionWait, Text: strings.Join(texts, ". "), Media: media}, true
}

// spokenWait rounds ewt up to whole minutes: under a minute is "less than
// a minute", over MaxSpokenEWT "more than 30 minutes".
func spokenWait(ewt time.Duration) (string, []string) {
	switch {
	case ewt < time.Minute:
		return "Your expected wait is less than a minute", []string{soundHoldTime, soundLessThan, "number:1", soundMinute}
	case ewt > MaxSpokenEWT:
		return "Your expected wait is more than 30 minutes", []string{soundThankYou}
	}
	n := int((ewt + time.Minute - 1) / time.Minute)
	if n == 1 {
		return "Your expected wait is about 1 minute", []string{soundHoldTime, "number:1", soundMinute}
	}
	return fmt.Sprintf("Your expected wait is about %d minutes", n), []string{soundHoldTime, fmt.Sprintf("number:%d", n), soundMinutes}
}

// QueueExit is where a caller goes instead of waiting (LLD-03 §3.3.2):
// the entry's end reason, its queue_events row, and the destination. A
// nil Destination with Reason EndReasonFull is the busy refusal.
type QueueExit struct {
	Reason      string
	Event       string
	Destination *FlowDestination
}

// JoinAllowed applies the join rows of the LLD-03 §3.3.2 order table:
// full (waiting ≥ max_waiting) to the full destination or a busy
// refusal, then join-empty (join_when) to the no-agents destination or
// overflow. waiting is the queue's waiting entries; members are its
// memberships (a disabled one counts for nobody). An unknown join rule
// refuses as join-empty.
func JoinAllowed(q QueueConfig, waiting int, members []MemberSnapshot) (bool, QueueExit) {
	if waiting >= q.MaxWaiting {
		return false, QueueExit{Reason: EndReasonFull, Event: EntryEventFull, Destination: q.Full}
	}
	joinable := false
	switch q.JoinWhen {
	case JoinAlways:
		joinable = true
	case JoinStaffed:
		joinable = anyMember(members, func(s AgentState) bool { return s != AgentLoggedOut })
	case JoinReady:
		joinable = anyMember(members, func(s AgentState) bool {
			return s == AgentReady || s == AgentReserved || s == AgentBusy || s == AgentWrapUp
		})
	}
	if joinable {
		return true, QueueExit{}
	}
	return false, QueueExit{Reason: EndReasonJoinEmpty, Event: EntryEventJoinEmpty, Destination: noAgents(q)}
}

// DueExit applies the tick rows of the LLD-03 §3.3.2 order table to a
// waiting entry: max wait (overflow destination), then leave-empty
// (leave_when = unstaffed and no enabled member logged in for
// leave_grace_seconds, counted from the later of the last logout and the
// caller's entry) to the no-agents destination or overflow. An offered
// entry finishes its ring first; nothing else exits.
func DueExit(q QueueConfig, e EntryView, members []MemberSnapshot, now time.Time) (QueueExit, bool) {
	if e.Status != EntryWaiting {
		return QueueExit{}, false
	}
	if !now.Before(e.EnteredAt.Add(seconds(q.MaxWaitSeconds))) {
		return QueueExit{Reason: EndReasonMaxWait, Event: EntryEventExitWithTimeout, Destination: q.Overflow}, true
	}
	if q.LeaveWhen != LeaveUnstaffed || anyMember(members, func(s AgentState) bool { return s != AgentLoggedOut }) {
		return QueueExit{}, false
	}
	since := e.EnteredAt
	for _, m := range members {
		if m.Enabled && m.StateSince.After(since) {
			since = m.StateSince
		}
	}
	if now.Before(since.Add(seconds(q.LeaveGraceSeconds))) {
		return QueueExit{}, false
	}
	return QueueExit{Reason: EndReasonLeaveEmpty, Event: EntryEventExitEmpty, Destination: noAgents(q)}, true
}

func anyMember(members []MemberSnapshot, state func(AgentState) bool) bool {
	for _, m := range members {
		if m.Enabled && state(m.Agent.State) {
			return true
		}
	}
	return false
}

func noAgents(q QueueConfig) *FlowDestination {
	if q.NoAgents != nil {
		return q.NoAgents
	}
	return q.Overflow
}

func seconds(n int) time.Duration { return time.Duration(n) * time.Second }

func orTime(t, fallback time.Time) time.Time {
	if t.IsZero() {
		return fallback
	}
	return t
}
