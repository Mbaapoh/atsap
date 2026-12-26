package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

// Spec: "A reserved destination kind is refused" (design D2). The queue
// kind has left the reserved table (pbx-queues design D3): the application
// enables it at start-up; ring_group is the reserved example now.
func TestDestination_ReservedAndUnknownKindsAreRefused(t *testing.T) {
	reg := domain.NewDestinationRegistry()
	reg.Enable(domain.FlowDestQueue)
	for _, k := range []domain.FlowDestinationKind{"ring_group", "voicemail",
		"voicemail_main", "conference", "park_lot", "ai_agent"} {
		t.Run(string(k), func(t *testing.T) {
			err := reg.Check(domain.FlowDestination{Kind: k, Ref: "x"})
			assert.ErrorIs(t, err, domain.ErrDestinationKindNotAvailable)
		})
	}
	err := reg.Check(domain.FlowDestination{Kind: "teleport", Ref: "x"})
	assert.ErrorIs(t, err, domain.ErrDestinationKindUnknown)

	// A direct-dialled number exists only at call time (D8); a revision can
	// never publish one, so it can never become a stored route.
	err = reg.Check(domain.FlowDestination{Kind: domain.FlowDestExtensionNumber, Ref: "1001"})
	assert.ErrorIs(t, err, domain.ErrDestinationKindUnknown)

	for _, d := range []domain.FlowDestination{
		{Kind: domain.FlowDestExtension, Ref: "ext-1"},
		{Kind: domain.FlowDestFlow, Ref: "flow-1"},
		{Kind: domain.FlowDestExternal, Ref: "+237670000000"},
		{Kind: domain.FlowDestHangup},
	} {
		assert.NoError(t, reg.Check(d), string(d.Kind))
	}
}

// Spec: "A reserved destination kind is refused" — a later change enables
// its kind through the registry, with no migration (design D2).
func TestDestination_RegistryEnablesAKind(t *testing.T) {
	reg := domain.NewDestinationRegistry()
	q := domain.FlowDestination{Kind: domain.FlowDestQueue, Ref: `{"queue_id":"00000000-0000-4000-8000-000000000b01","priority":0}`}
	require.ErrorIs(t, reg.Check(q), domain.ErrDestinationKindNotAvailable)
	reg.Enable(domain.FlowDestQueue)
	assert.NoError(t, reg.Check(q))
	// Enabling is per registry, not global.
	assert.ErrorIs(t, domain.NewDestinationRegistry().Check(q), domain.ErrDestinationKindNotAvailable)
}

// Spec: "An external destination obeys the outbound policy" — the domain
// half: the number must be E.164 (the policy check is in the application).
func TestDestination_ExternalRequiresE164(t *testing.T) {
	reg := domain.NewDestinationRegistry()
	cases := map[string]bool{
		"+237670000000":     true,
		"+14155550100":      true,
		"237670000000":      false, // no leading +
		"+0123456":          false, // country code cannot start with 0
		"+1234567890123456": false, // 16 digits
		"+44 20 7946":       false,
		"":                  false,
	}
	for ref, ok := range cases {
		err := reg.Check(domain.FlowDestination{Kind: domain.FlowDestExternal, Ref: ref})
		if ok {
			assert.NoError(t, err, ref)
		} else {
			assert.ErrorIs(t, err, domain.ErrDestinationRefInvalid, ref)
		}
	}
	// extension and flow need a ref; hangup does not.
	assert.ErrorIs(t, reg.Check(domain.FlowDestination{Kind: domain.FlowDestExtension}), domain.ErrDestinationRefInvalid)
	assert.ErrorIs(t, reg.Check(domain.FlowDestination{Kind: domain.FlowDestFlow}), domain.ErrDestinationRefInvalid)
}

// Spec "A menu option enters a queue" (pbx-queues design D3): the queue
// ref is the JSON {"queue_id": "<uuid>", "priority": 0-9}, parsed by the
// registry's Check; a bad UUID or a priority outside 0-9 is refused.
func TestDestination_QueueRefParsesIdAndPriority(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000b01"
	ref, err := domain.ParseQueueRef(`{"queue_id":"` + id + `","priority":3}`)
	require.NoError(t, err)
	assert.Equal(t, id, ref.QueueID.String())
	assert.Equal(t, 3, ref.Priority)

	ref, err = domain.ParseQueueRef(`{"queue_id":"` + id + `"}`)
	require.NoError(t, err)
	assert.Equal(t, 0, ref.Priority, "priority defaults to 0")

	// The canonical form round-trips.
	again, err := domain.ParseQueueRef(domain.QueueRef{QueueID: ref.QueueID, Priority: 9}.String())
	require.NoError(t, err)
	assert.Equal(t, 9, again.Priority)

	reg := domain.NewDestinationRegistry()
	reg.Enable(domain.FlowDestQueue)
	assert.NoError(t, reg.Check(domain.FlowDestination{Kind: domain.FlowDestQueue, Ref: `{"queue_id":"` + id + `","priority":9}`}))
	for name, bad := range map[string]string{
		"bad uuid":      `{"queue_id":"q-1","priority":0}`,
		"priority 10":   `{"queue_id":"` + id + `","priority":10}`,
		"negative":      `{"queue_id":"` + id + `","priority":-1}`,
		"fraction":      `{"queue_id":"` + id + `","priority":1.5}`,
		"missing id":    `{"priority":1}`,
		"unknown field": `{"queue_id":"` + id + `","prio":1}`,
		"not json":      id,
		"empty":         "",
		"trailing":      `{"queue_id":"` + id + `"} x`,
	} {
		err := reg.Check(domain.FlowDestination{Kind: domain.FlowDestQueue, Ref: bad})
		assert.ErrorIs(t, err, domain.ErrDestinationRefInvalid, name)
	}
}

// A graph enters a queue whatever the priority or the ref's spelling.
func TestFlowGraph_EntersQueue(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000b01"
	q, err := domain.ParseQueueRef(`{"queue_id":"` + id + `"}`)
	require.NoError(t, err)
	g := domain.FlowGraph{Entry: "go", Nodes: map[domain.NodeID]domain.Node{
		"go": {Kind: domain.NodeGoto, Goto: &domain.GotoNode{Destination: domain.FlowDestination{
			Kind: domain.FlowDestQueue, Ref: `{ "priority": 4, "queue_id": "` + id + `" }`}}},
	}}
	assert.True(t, g.EntersQueue(q.QueueID))
	other, err := domain.ParseQueueRef(`{"queue_id":"00000000-0000-4000-8000-000000000b02"}`)
	require.NoError(t, err)
	assert.False(t, g.EntersQueue(other.QueueID))
}
