package domain_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

func hangup() *domain.FlowDestination {
	return &domain.FlowDestination{Kind: domain.FlowDestHangup}
}

func validQueue() domain.QueueConfig {
	c := domain.DefaultQueueConfig()
	c.Name = "Support"
	c.Overflow = hangup()
	return c
}

// Scenario "A queue without an overflow destination is refused".
func TestQueueConfig_OverflowRequired(t *testing.T) {
	c := validQueue()
	require.NoError(t, c.Validate())
	c.Overflow = nil
	err := c.Validate()
	require.ErrorIs(t, err, domain.ErrQueueOverflowRequired)
	assert.Equal(t, "Choose where calls go after the maximum wait", domain.ErrQueueOverflowRequired.Error())

	// The other two destinations are optional.
	c = validQueue()
	c.NoAgents, c.Full = nil, nil
	assert.NoError(t, c.Validate())
}

// Scenario "A value outside its range is refused": every bounded column of
// design D3, at both edges and one step outside each.
func TestQueueConfig_RangesTable(t *testing.T) {
	type field struct {
		name     string
		set      func(*domain.QueueConfig, int)
		lo, hi   int
		zeroOK   bool // 0 is a value outside lo-hi that means "off" or "once"
		wantText string
	}
	fields := []field{
		{name: "weight", set: func(c *domain.QueueConfig, v int) { c.Weight = v }, lo: 0, hi: 9, wantText: "Weight must be 0-9"},
		{name: "ring_seconds", set: func(c *domain.QueueConfig, v int) { c.RingSeconds = v }, lo: 5, hi: 120, wantText: "Ring time must be 5-120 seconds"},
		{name: "retry_seconds", set: func(c *domain.QueueConfig, v int) { c.RetrySeconds = v }, lo: 0, hi: 60, wantText: "Retry time must be 0-60 seconds"},
		{name: "autopause_after_missed", set: func(c *domain.QueueConfig, v int) { c.AutopauseAfterMissed = v }, lo: 0, hi: 10, wantText: "Missed offers before a pause must be 0-10"},
		{name: "wrapup_seconds", set: func(c *domain.QueueConfig, v int) { c.WrapUpSeconds = v }, lo: 0, hi: 600, wantText: "Wrap-up must be 0-600 seconds"},
		{name: "max_wait_seconds", set: func(c *domain.QueueConfig, v int) { c.MaxWaitSeconds = v }, lo: 30, hi: 7200, wantText: "Maximum wait must be 30-7200 seconds"},
		{name: "max_waiting", set: func(c *domain.QueueConfig, v int) { c.MaxWaiting = v }, lo: 1, hi: 500, wantText: "Maximum callers waiting must be 1-500"},
		{name: "leave_grace_seconds", set: func(c *domain.QueueConfig, v int) { c.LeaveGraceSeconds = v }, lo: 0, hi: 300, wantText: "Grace before leaving must be 0-300 seconds"},
		{name: "announce_first_seconds", set: func(c *domain.QueueConfig, v int) { c.AnnounceFirstSeconds = v }, lo: 0, hi: 120, wantText: "First announcement must be 0-120 seconds"},
		{name: "announce_every_seconds", set: func(c *domain.QueueConfig, v int) { c.AnnounceEverySeconds = v }, lo: 30, hi: 600, zeroOK: true, wantText: "(30-600)"},
		{name: "periodic_every_seconds", set: func(c *domain.QueueConfig, v int) { c.PeriodicEverySeconds = v }, lo: 30, hi: 600, zeroOK: true, wantText: "(30-600)"},
		{name: "sl_threshold_seconds", set: func(c *domain.QueueConfig, v int) { c.SLThresholdSeconds = v }, lo: 5, hi: 600, wantText: "Service level threshold must be 5-600 seconds"},
		{name: "short_abandon_seconds", set: func(c *domain.QueueConfig, v int) { c.ShortAbandonSeconds = v }, lo: 0, hi: 30, wantText: "Short abandon must be 0-30 seconds"},
	}
	for _, f := range fields {
		t.Run(f.name, func(t *testing.T) {
			for _, ok := range []int{f.lo, f.hi} {
				c := validQueue()
				f.set(&c, ok)
				assert.NoError(t, c.Validate(), "%s = %d is inside the range", f.name, ok)
			}
			bad := []int{f.lo - 1, f.hi + 1}
			if f.zeroOK {
				c := validQueue()
				f.set(&c, 0)
				assert.NoError(t, c.Validate(), "%s = 0 is allowed", f.name)
				bad = []int{f.lo - 1, 1, f.hi + 1}
			}
			for _, v := range bad {
				c := validQueue()
				f.set(&c, v)
				err := c.Validate()
				var fe *domain.QueueFieldError
				require.True(t, errors.As(err, &fe), "%s = %d must be refused with a field error, got %v", f.name, v, err)
				assert.Equal(t, f.name, fe.Field)
				assert.Contains(t, fe.Message, f.wantText)
			}
		})
	}

	// The spec's example: announcements every 20 seconds.
	c := validQueue()
	c.AnnounceEverySeconds = 20
	var fe *domain.QueueFieldError
	require.True(t, errors.As(c.Validate(), &fe))
	assert.Equal(t, "Announcements every 20 s are too frequent (30-600)", fe.Message)
}

// Strategy, join, leave and announcement names come from one list each;
// an empty or unknown one is refused naming the field.
func TestQueueConfig_StrategyAndModeNames(t *testing.T) {
	for _, s := range []domain.QueueStrategy{"ring_all", "longest_idle", "round_robin", "fewest_calls", "linear", "random"} {
		c := validQueue()
		c.Strategy = s
		assert.NoError(t, c.Validate(), s)
	}
	cases := map[string]func(*domain.QueueConfig){
		"strategy":      func(c *domain.QueueConfig) { c.Strategy = "skills" },
		"join_when":     func(c *domain.QueueConfig) { c.JoinWhen = "" },
		"leave_when":    func(c *domain.QueueConfig) { c.LeaveWhen = "sometimes" },
		"announce_mode": func(c *domain.QueueConfig) { c.AnnounceMode = "" },
		"name":          func(c *domain.QueueConfig) { c.Name = "" },
		"number":        func(c *domain.QueueConfig) { c.Number = "60a" },
	}
	for field, mutate := range cases {
		c := validQueue()
		mutate(&c)
		var fe *domain.QueueFieldError
		require.True(t, errors.As(c.Validate(), &fe), field)
		assert.Equal(t, field, fe.Field)
		assert.NotEmpty(t, fe.Message)
	}
	long := validQueue()
	long.Name = strings.Repeat("a", 101)
	assert.Error(t, long.Validate())
	long.Name = strings.Repeat("a", 100)
	assert.NoError(t, long.Validate())
}

// Design D3: a queue's three destinations accept extension, flow,
// external, hangup and queue, each with a well-formed reference.
func TestQueueConfig_DestinationKindsAndRefs(t *testing.T) {
	q := domain.QueueRef{QueueID: uuid.New(), Priority: 2}.String()
	for _, d := range []domain.FlowDestination{
		{Kind: domain.FlowDestExtension, Ref: uuid.NewString()},
		{Kind: domain.FlowDestFlow, Ref: uuid.NewString()},
		{Kind: domain.FlowDestExternal, Ref: "+237670000000"},
		{Kind: domain.FlowDestHangup},
		{Kind: domain.FlowDestQueue, Ref: q},
	} {
		c := validQueue()
		c.Overflow, c.NoAgents, c.Full = &d, &d, &d
		assert.NoError(t, c.Validate(), string(d.Kind))
	}
	for name, d := range map[string]domain.FlowDestination{
		"ring_group": {Kind: domain.FlowDestRingGroup, Ref: "x"},
		"unknown":    {Kind: "teleport", Ref: "x"},
		"bad queue":  {Kind: domain.FlowDestQueue, Ref: `{"queue_id":"nope"}`},
		"bad e164":   {Kind: domain.FlowDestExternal, Ref: "0670"},
	} {
		for field, set := range map[string]func(*domain.QueueConfig){
			"overflow_destination":  func(c *domain.QueueConfig) { c.Overflow = &d },
			"no_agents_destination": func(c *domain.QueueConfig) { c.NoAgents = &d },
			"full_destination":      func(c *domain.QueueConfig) { c.Full = &d },
		} {
			c := validQueue()
			set(&c)
			var fe *domain.QueueFieldError
			require.True(t, errors.As(c.Validate(), &fe), "%s in %s", name, field)
			assert.Equal(t, field, fe.Field)
		}
	}
}

// Scenario "A queue cannot overflow to itself": itself, A->B->A, and a
// chain of six queues (deeper than 5) are refused; a chain of five is not.
func TestQueueConfig_OverflowCycleRefused(t *testing.T) {
	ids := make([]uuid.UUID, 7)
	for i := range ids {
		ids[i] = uuid.New()
	}
	a, b := ids[0], ids[1]

	err := domain.CheckQueueOverflow(a, map[uuid.UUID][]uuid.UUID{a: {a}})
	assert.ErrorIs(t, err, domain.ErrQueueSelfOverflow)
	assert.Equal(t, "A queue can't overflow to itself", domain.ErrQueueSelfOverflow.Error())

	err = domain.CheckQueueOverflow(a, map[uuid.UUID][]uuid.UUID{a: {b}, b: {a}})
	assert.ErrorIs(t, err, domain.ErrQueueOverflowCycle)
	assert.Equal(t, "These queues overflow into each other", domain.ErrQueueOverflowCycle.Error())

	chain := func(n int) map[uuid.UUID][]uuid.UUID {
		g := map[uuid.UUID][]uuid.UUID{}
		for i := 0; i < n-1; i++ {
			g[ids[i]] = []uuid.UUID{ids[i+1]}
		}
		return g
	}
	assert.NoError(t, domain.CheckQueueOverflow(a, chain(5)), "five queues in a chain are allowed")
	assert.ErrorIs(t, domain.CheckQueueOverflow(a, chain(6)), domain.ErrQueueOverflowCycle, "six are too deep")
	// The candidate is in the middle of a chain: queues that lead into it
	// count too, as an update can close or lengthen a chain from either end.
	assert.ErrorIs(t, domain.CheckQueueOverflow(ids[3], chain(6)), domain.ErrQueueOverflowCycle)
	assert.NoError(t, domain.CheckQueueOverflow(ids[2], chain(5)))

	// A diamond is not a cycle.
	c, d := ids[2], ids[3]
	assert.NoError(t, domain.CheckQueueOverflow(a, map[uuid.UUID][]uuid.UUID{a: {b, c}, b: {d}, c: {d}}))
	// No queue targets at all.
	assert.NoError(t, domain.CheckQueueOverflow(a, nil))
}

// QueueTargets names the queues a config's destinations enter.
func TestQueueConfig_QueueTargets(t *testing.T) {
	x, y := uuid.New(), uuid.New()
	c := validQueue()
	c.Overflow = &domain.FlowDestination{Kind: domain.FlowDestQueue, Ref: domain.QueueRef{QueueID: x}.String()}
	c.NoAgents = &domain.FlowDestination{Kind: domain.FlowDestQueue, Ref: domain.QueueRef{QueueID: y, Priority: 9}.String()}
	c.Full = hangup()
	assert.ElementsMatch(t, []uuid.UUID{x, y}, c.QueueTargets())
	assert.True(t, c.SendsTo(x))
	assert.False(t, c.SendsTo(uuid.New()))
}

// RoutesTo reports whether any of the overflow, no-agents or full
// destinations is exactly d: the extension and flow delete guards ask it.
func TestQueueConfig_RoutesTo(t *testing.T) {
	ext := domain.FlowDestination{Kind: domain.FlowDestExtension, Ref: uuid.NewString()}
	flow := domain.FlowDestination{Kind: domain.FlowDestFlow, Ref: uuid.NewString()}
	c := validQueue()
	assert.False(t, c.RoutesTo(ext))
	c.Full = &ext
	assert.True(t, c.RoutesTo(ext))
	assert.False(t, c.RoutesTo(flow))
	c.Full = nil
	c.NoAgents = &flow
	assert.True(t, c.RoutesTo(flow))
	c.NoAgents = nil
	c.Overflow = &ext
	assert.True(t, c.RoutesTo(ext))
	assert.False(t, c.RoutesTo(domain.FlowDestination{Kind: domain.FlowDestFlow, Ref: ext.Ref}), "the kind must match too")
}

// pbx-voicemail 3.4: extension delete asks whether any queue destination
// routes to its mailbox.
func TestQueueConfig_SendsToMailbox(t *testing.T) {
	mb1, mb2 := uuid.New(), uuid.New()
	vmDest := domain.FlowDestination{Kind: domain.FlowDestVoicemail, Ref: domain.VoicemailRef{MailboxID: mb1}.String()}
	c := validQueue()
	assert.False(t, c.SendsToMailbox(mb1))
	c.Overflow = &vmDest
	assert.True(t, c.SendsToMailbox(mb1))
	assert.False(t, c.SendsToMailbox(mb2))
	c.Overflow = hangup()
	c.NoAgents = &vmDest
	assert.True(t, c.SendsToMailbox(mb1))
	c.NoAgents = nil
	c.Full = &vmDest
	assert.True(t, c.SendsToMailbox(mb1))
}

// A member's position is 1-500 and penalty 0-9, refused naming the field.
func TestQueueMember_Ranges(t *testing.T) {
	assert.NoError(t, domain.ValidateQueueMember(1, 0))
	assert.NoError(t, domain.ValidateQueueMember(500, 9))
	for _, tc := range []struct {
		position, penalty int
		field, text       string
	}{
		{0, 0, "position", "Position must be 1-500"},
		{501, 0, "position", "Position must be 1-500"},
		{1, -1, "penalty", "Penalty must be 0-9"},
		{1, 10, "penalty", "Penalty must be 0-9"},
	} {
		var fe *domain.QueueFieldError
		require.True(t, errors.As(domain.ValidateQueueMember(tc.position, tc.penalty), &fe))
		assert.Equal(t, tc.field, fe.Field)
		assert.Equal(t, tc.text, fe.Message)
	}
}
