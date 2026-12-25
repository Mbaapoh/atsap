package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

// Spec: "A reserved destination kind is refused" (design D2).
func TestDestination_ReservedAndUnknownKindsAreRefused(t *testing.T) {
	reg := domain.NewDestinationRegistry()
	for _, k := range []domain.FlowDestinationKind{"queue", "ring_group", "voicemail",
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
	q := domain.FlowDestination{Kind: domain.FlowDestQueue, Ref: "q-1"}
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
