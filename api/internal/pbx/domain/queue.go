package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/google/uuid"
)

// QueueStrategy orders a penalty tier's eligible members for an offer
// (LLD-03 §3.3, the R1.0 list).
type QueueStrategy string

// The R1.0 strategies.
const (
	StrategyRingAll     QueueStrategy = "ring_all"
	StrategyLongestIdle QueueStrategy = "longest_idle"
	StrategyRoundRobin  QueueStrategy = "round_robin"
	StrategyFewestCalls QueueStrategy = "fewest_calls"
	StrategyLinear      QueueStrategy = "linear"
	StrategyRandom      QueueStrategy = "random"
)

// QueueJoinWhen says when a caller may join (LLD-03 §3.3.2).
type QueueJoinWhen string

// The join rules.
const (
	JoinAlways  QueueJoinWhen = "always"
	JoinStaffed QueueJoinWhen = "staffed"
	JoinReady   QueueJoinWhen = "ready"
)

// QueueLeaveWhen says whether waiting callers leave an unstaffed queue.
type QueueLeaveWhen string

// The leave rules.
const (
	LeaveNever     QueueLeaveWhen = "never"
	LeaveUnstaffed QueueLeaveWhen = "unstaffed"
)

// QueueAnnounceMode is what a waiting caller hears announced (design D6).
type QueueAnnounceMode string

// The announcement modes.
const (
	AnnounceNone     QueueAnnounceMode = "none"
	AnnouncePosition QueueAnnounceMode = "position"
	AnnounceEWT      QueueAnnounceMode = "ewt"
	AnnounceBoth     QueueAnnounceMode = "both"
)

// Queue limits (LLD-03 §3.3 configuration summary, design D3).
const (
	MaxQueuesPerTenant    = 200
	MaxMembersPerQueue    = 500
	MaxQueueNameLength    = 100
	MaxQueueNumberLength  = 16
	MaxQueueOverflowDepth = 5
	MaxQueuePriority      = 9
)

// QueueConfig is a queue's settings: the LLD-03 §3.3 columns design D3
// keeps. Overflow is required; NoAgents falls back to Overflow and Full
// to a busy refusal when nil.
type QueueConfig struct {
	Name                 string
	Number               string
	Strategy             QueueStrategy
	Weight               int
	RingSeconds          int
	RetrySeconds         int
	RingInUse            bool
	AutopauseAfterMissed int
	WrapUpSeconds        int
	MaxWaitSeconds       int
	MaxWaiting           int
	JoinWhen             QueueJoinWhen
	LeaveWhen            QueueLeaveWhen
	LeaveGraceSeconds    int
	Overflow             *FlowDestination
	NoAgents             *FlowDestination
	Full                 *FlowDestination
	JoinPrompt           string
	AnnounceMode         QueueAnnounceMode
	AnnounceFirstSeconds int
	AnnounceEverySeconds int
	PeriodicPrompt       string
	PeriodicEverySeconds int
	AgentAnnouncePrompt  string
	SLThresholdSeconds   int
	ShortAbandonSeconds  int
	Enabled              bool
}

// DefaultQueueConfig is the LLD-03 DDL defaults, enabled, with no name and
// no overflow destination (both the author's to choose).
func DefaultQueueConfig() QueueConfig {
	return QueueConfig{
		Strategy:             StrategyLongestIdle,
		RingSeconds:          15,
		RetrySeconds:         5,
		AutopauseAfterMissed: 2,
		WrapUpSeconds:        15,
		MaxWaitSeconds:       600,
		MaxWaiting:           50,
		JoinWhen:             JoinStaffed,
		LeaveWhen:            LeaveUnstaffed,
		LeaveGraceSeconds:    30,
		AnnounceMode:         AnnounceBoth,
		AnnounceFirstSeconds: 15,
		AnnounceEverySeconds: 60,
		SLThresholdSeconds:   20,
		ShortAbandonSeconds:  5,
		Enabled:              true,
	}
}

// Queue refusals with the console's texts.
var (
	ErrQueueOverflowRequired = errors.New("Choose where calls go after the maximum wait") //nolint:staticcheck // user-facing refusal text
	ErrQueueSelfOverflow     = errors.New("A queue can't overflow to itself")             //nolint:staticcheck // user-facing refusal text
	ErrQueueOverflowCycle    = errors.New("These queues overflow into each other")        //nolint:staticcheck // user-facing refusal text
)

// QueueFieldError refuses one setting, naming the wire field and carrying
// the console's text (which names the range where there is one).
type QueueFieldError struct {
	Field   string
	Message string
}

func (e *QueueFieldError) Error() string { return e.Message }

func fieldErr(field, format string, args ...any) error {
	return &QueueFieldError{Field: field, Message: fmt.Sprintf(format, args...)}
}

type queueRange struct {
	field   string
	value   int
	lo, hi  int
	message string // printf with lo, hi
}

// Validate refuses settings outside design D3: names, ranges, the
// required overflow destination and each destination's kind and ref. It
// looks nothing up: existence, tenancy and cycles are the application's.
func (c QueueConfig) Validate() error {
	if n := utf8.RuneCountInString(c.Name); n < 1 || n > MaxQueueNameLength {
		return fieldErr("name", "Name must be 1-%d characters", MaxQueueNameLength)
	}
	if c.Number != "" && !isDigits(c.Number, MaxQueueNumberLength) {
		return fieldErr("number", "Number must be 1-%d digits", MaxQueueNumberLength)
	}
	if err := c.validateNames(); err != nil {
		return err
	}
	for _, r := range []queueRange{
		{"weight", c.Weight, 0, 9, "Weight must be %d-%d"},
		{"ring_seconds", c.RingSeconds, 5, 120, "Ring time must be %d-%d seconds"},
		{"retry_seconds", c.RetrySeconds, 0, 60, "Retry time must be %d-%d seconds"},
		{"autopause_after_missed", c.AutopauseAfterMissed, 0, 10, "Missed offers before a pause must be %d-%d"},
		{"wrapup_seconds", c.WrapUpSeconds, 0, 600, "Wrap-up must be %d-%d seconds"},
		{"max_wait_seconds", c.MaxWaitSeconds, 30, 7200, "Maximum wait must be %d-%d seconds"},
		{"max_waiting", c.MaxWaiting, 1, 500, "Maximum callers waiting must be %d-%d"},
		{"leave_grace_seconds", c.LeaveGraceSeconds, 0, 300, "Grace before leaving must be %d-%d seconds"},
		{"announce_first_seconds", c.AnnounceFirstSeconds, 0, 120, "First announcement must be %d-%d seconds"},
		{"sl_threshold_seconds", c.SLThresholdSeconds, 5, 600, "Service level threshold must be %d-%d seconds"},
		{"short_abandon_seconds", c.ShortAbandonSeconds, 0, 30, "Short abandon must be %d-%d seconds"},
	} {
		if r.value < r.lo || r.value > r.hi {
			return fieldErr(r.field, r.message, r.lo, r.hi)
		}
	}
	if err := intervalOrOff("announce_every_seconds", "Announcements", c.AnnounceEverySeconds); err != nil {
		return err
	}
	if err := intervalOrOff("periodic_every_seconds", "Periodic announcements", c.PeriodicEverySeconds); err != nil {
		return err
	}
	if c.Overflow == nil {
		return ErrQueueOverflowRequired
	}
	for _, d := range c.destinations() {
		if err := checkQueueDestination(d.field, d.label, *d.dest); err != nil {
			return err
		}
	}
	return nil
}

func (c QueueConfig) validateNames() error {
	switch c.Strategy {
	case StrategyRingAll, StrategyLongestIdle, StrategyRoundRobin, StrategyFewestCalls, StrategyLinear, StrategyRandom:
	default:
		return fieldErr("strategy", "Choose a strategy")
	}
	switch c.JoinWhen {
	case JoinAlways, JoinStaffed, JoinReady:
	default:
		return fieldErr("join_when", "Choose when callers may join")
	}
	switch c.LeaveWhen {
	case LeaveNever, LeaveUnstaffed:
	default:
		return fieldErr("leave_when", "Choose when waiting callers leave")
	}
	switch c.AnnounceMode {
	case AnnounceNone, AnnouncePosition, AnnounceEWT, AnnounceBoth:
	default:
		return fieldErr("announce_mode", "Choose what callers hear announced")
	}
	return nil
}

// intervalOrOff accepts 0 (once, or off) or 30-600 seconds.
func intervalOrOff(field, what string, v int) error {
	const lo, hi = 30, 600
	switch {
	case v == 0 || (v >= lo && v <= hi):
		return nil
	case v > 0 && v < lo:
		return fieldErr(field, "%s every %d s are too frequent (%d-%d)", what, v, lo, hi)
	default:
		return fieldErr(field, "%s every %d s: choose 0 or %d-%d seconds (%d-%d)", what, v, lo, hi, lo, hi)
	}
}

func isDigits(s string, maxLen int) bool {
	if s == "" || len(s) > maxLen {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// QueueDestinationSlot is one of a queue's destinations, named as on the
// wire and labelled as in the console.
type QueueDestinationSlot struct {
	field string
	label string
	dest  *FlowDestination
}

// Field is the wire field.
func (s QueueDestinationSlot) Field() string { return s.field }

// Label is the console's name for the destination.
func (s QueueDestinationSlot) Label() string { return s.label }

// Destination is the destination itself.
func (s QueueDestinationSlot) Destination() FlowDestination { return *s.dest }

// destinations lists the set destinations, overflow first.
func (c QueueConfig) destinations() []QueueDestinationSlot {
	var out []QueueDestinationSlot
	for _, d := range []QueueDestinationSlot{
		{"overflow_destination", "Overflow destination", c.Overflow},
		{"no_agents_destination", "No-agents destination", c.NoAgents},
		{"full_destination", "Full-queue destination", c.Full},
	} {
		if d.dest != nil {
			out = append(out, d)
		}
	}
	return out
}

// Destinations lists the set destinations, overflow first.
func (c QueueConfig) Destinations() []QueueDestinationSlot { return c.destinations() }

// queueDestinationKinds are the kinds a queue's destinations accept
// (design D3), queue included.
var queueDestinationKinds = map[FlowDestinationKind]bool{
	FlowDestExtension: true, FlowDestFlow: true, FlowDestExternal: true, FlowDestHangup: true, FlowDestQueue: true,
	FlowDestVoicemail: true,
}

func checkQueueDestination(field, label string, d FlowDestination) error {
	if !queueDestinationKinds[d.Kind] {
		return fieldErr(field, "%s can't be a %s", label, kindLabel(d.Kind))
	}
	reg := NewDestinationRegistry()
	reg.Enable(FlowDestQueue)
	reg.Enable(FlowDestVoicemail)
	if err := reg.Check(d); err != nil {
		return fieldErr(field, "%s is not valid", label)
	}
	return nil
}

func kindLabel(k FlowDestinationKind) string {
	if k == "" {
		return "destination without a kind"
	}
	return string(k)
}

// QueueTargets names the queues the config's destinations enter, in
// destination order, without repeats.
func (c QueueConfig) QueueTargets() []uuid.UUID {
	var out []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for _, d := range c.destinations() {
		if d.dest.Kind != FlowDestQueue {
			continue
		}
		ref, err := ParseQueueRef(d.dest.Ref)
		if err != nil || seen[ref.QueueID] {
			continue
		}
		seen[ref.QueueID] = true
		out = append(out, ref.QueueID)
	}
	return out
}

// RoutesTo reports whether the overflow, no-agents or full destination is
// exactly d (kind and ref): the extension and flow delete guards ask it.
func (c QueueConfig) RoutesTo(d FlowDestination) bool {
	for _, slot := range c.destinations() {
		if *slot.dest == d {
			return true
		}
	}
	return false
}

// SendsTo reports whether any destination of the config enters queue id.
func (c QueueConfig) SendsTo(id uuid.UUID) bool {
	for _, t := range c.QueueTargets() {
		if t == id {
			return true
		}
	}
	return false
}

// SendsToMailbox reports whether any destination of the config deposits to
// voicemail mailbox id (pbx-voicemail design D3).
func (c QueueConfig) SendsToMailbox(id uuid.UUID) bool {
	for _, slot := range c.destinations() {
		if slot.dest.Kind != FlowDestVoicemail {
			continue
		}
		ref, err := ParseVoicemailRef(slot.dest.Ref)
		if err == nil && ref.MailboxID == id {
			return true
		}
	}
	return false
}

// CheckQueueOverflow refuses the queue graph targets (each queue's
// QueueTargets, self's as about to be saved) when self overflows to
// itself, when a chain through self cycles, or when the longest chain of
// queues through self is deeper than MaxQueueOverflowDepth (design D3).
// Every other queue was checked when it was saved, so only chains through
// self can be new.
func CheckQueueOverflow(self uuid.UUID, targets map[uuid.UUID][]uuid.UUID) error {
	for _, t := range targets[self] {
		if t == self {
			return ErrQueueSelfOverflow
		}
	}
	out, err := longestChain(self, targets, map[uuid.UUID]bool{})
	if err != nil {
		return err
	}
	reverse := map[uuid.UUID][]uuid.UUID{}
	for from, tos := range targets {
		for _, to := range tos {
			reverse[to] = append(reverse[to], from)
		}
	}
	in, err := longestChain(self, reverse, map[uuid.UUID]bool{})
	if err != nil {
		return err
	}
	if in+out-1 > MaxQueueOverflowDepth {
		return ErrQueueOverflowCycle
	}
	return nil
}

// longestChain is the number of queues on the longest path from id
// (id included); a path back onto itself is a cycle. The walk stops as
// soon as a path is deeper than the limit, so it stays small.
func longestChain(id uuid.UUID, g map[uuid.UUID][]uuid.UUID, path map[uuid.UUID]bool) (int, error) {
	if path[id] {
		return 0, ErrQueueOverflowCycle
	}
	if len(path) >= MaxQueueOverflowDepth {
		return 0, ErrQueueOverflowCycle
	}
	path[id] = true
	defer delete(path, id)
	deepest := 0
	for _, next := range g[id] {
		d, err := longestChain(next, g, path)
		if err != nil {
			return 0, err
		}
		deepest = max(deepest, d)
	}
	return deepest + 1, nil
}

// QueueRef is the `queue` destination's reference (design D3): the queue
// and the caller's priority in it, 0-9.
type QueueRef struct {
	QueueID  uuid.UUID
	Priority int
}

type queueRefJSON struct {
	QueueID  string `json:"queue_id"`
	Priority *int   `json:"priority,omitempty"`
}

// String is the ref's canonical JSON.
func (r QueueRef) String() string {
	p := r.Priority
	b, err := json.Marshal(queueRefJSON{QueueID: r.QueueID.String(), Priority: &p})
	if err != nil {
		return ""
	}
	return string(b)
}

// ParseQueueRef reads {"queue_id": "<uuid>", "priority": 0-9}; priority
// defaults to 0. Anything else is ErrDestinationRefInvalid.
func ParseQueueRef(ref string) (QueueRef, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(ref)))
	dec.DisallowUnknownFields()
	var raw queueRefJSON
	if err := dec.Decode(&raw); err != nil {
		return QueueRef{}, fmt.Errorf("%w: queue reference is not JSON", ErrDestinationRefInvalid)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return QueueRef{}, fmt.Errorf("%w: queue reference has trailing data", ErrDestinationRefInvalid)
	}
	id, err := uuid.Parse(raw.QueueID)
	if err != nil {
		return QueueRef{}, fmt.Errorf("%w: queue_id is not a UUID", ErrDestinationRefInvalid)
	}
	out := QueueRef{QueueID: id}
	if raw.Priority != nil {
		out.Priority = *raw.Priority
	}
	if out.Priority < 0 || out.Priority > MaxQueuePriority {
		return QueueRef{}, fmt.Errorf("%w: priority must be 0-%d", ErrDestinationRefInvalid, MaxQueuePriority)
	}
	return out, nil
}

// EntersQueue reports whether any goto node of the revision enters queue
// id, at any priority (the queue delete guard, design D3).
func (g FlowGraph) EntersQueue(id uuid.UUID) bool {
	for _, n := range g.Nodes {
		if n.Kind != NodeGoto || n.Goto == nil || n.Goto.Destination.Kind != FlowDestQueue {
			continue
		}
		if ref, err := ParseQueueRef(n.Goto.Destination.Ref); err == nil && ref.QueueID == id {
			return true
		}
	}
	return false
}

// ValidateQueueMember refuses a position outside 1-500 or a penalty
// outside 0-9, naming the field.
func ValidateQueueMember(position, penalty int) error {
	if position < 1 || position > MaxMembersPerQueue {
		return fieldErr("position", "Position must be 1-%d", MaxMembersPerQueue)
	}
	if penalty < 0 || penalty > 9 {
		return fieldErr("penalty", "Penalty must be 0-9")
	}
	return nil
}
