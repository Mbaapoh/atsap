package domain_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
	shareddomain "atsap-api/internal/shared/domain"
)

func TestBuildDeposit_GreetingPrecedenceAndFull(t *testing.T) {
	mb := domain.Mailbox{
		ID:          uuid.New(),
		ExtensionID: shareddomain.NewExtensionID(),
		Number:      "1001",
		Name:        "Alice",
		Config:      domain.DefaultMailboxConfig(),
	}

	// Full mailbox plays vm-mailboxfull and hangs up voicemail_full.
	full := domain.BuildDeposit(mb, domain.MailboxGreetingRefs{Temporary: "tmp"}, domain.DepositReasonUnavailable, mb.Config.MaxMessages)
	assert.True(t, full.Full)
	assert.Equal(t, "voicemail_full", full.HangupReason)
	assert.Equal(t, []string{"vm-mailboxfull"}, full.Greeting.Prompts)

	// 1. Temporary overrides busy and unavailable.
	tmp := domain.BuildDeposit(mb, domain.MailboxGreetingRefs{
		Temporary:   "k-tmp",
		Unavailable: "k-unavail",
		Busy:        "k-busy",
		Name:        "k-name",
	}, domain.DepositReasonBusy, 0)
	assert.False(t, tmp.Full)
	assert.Equal(t, "k-tmp", tmp.Greeting.StoredKey)
	assert.Equal(t, "beep", tmp.BeepPrompt)
	assert.Equal(t, mb.Config.MaxMessageSeconds, tmp.MaxSeconds)
	assert.Equal(t, domain.DefaultDepositMaxSilence, tmp.MaxSilenceSeconds)
	assert.Equal(t, "#", tmp.TerminateOn)

	// 2. Kind greeting matches reason.
	busy := domain.BuildDeposit(mb, domain.MailboxGreetingRefs{Unavailable: "k-unavail", Busy: "k-busy", Name: "k-name"}, domain.DepositReasonBusy, 0)
	assert.Equal(t, "k-busy", busy.Greeting.StoredKey)
	unavail := domain.BuildDeposit(mb, domain.MailboxGreetingRefs{Unavailable: "k-unavail", Busy: "k-busy", Name: "k-name"}, domain.DepositReasonUnavailable, 0)
	assert.Equal(t, "k-unavail", unavail.Greeting.StoredKey)

	// 3. Name greeting + status phrase.
	nameBusy := domain.BuildDeposit(mb, domain.MailboxGreetingRefs{Name: "k-name"}, domain.DepositReasonBusy, 0)
	assert.Equal(t, "k-name", nameBusy.Greeting.StoredKey)
	assert.Equal(t, []string{"vm-isonphone"}, nameBusy.Greeting.TrailingPrompts)
	nameUnavail := domain.BuildDeposit(mb, domain.MailboxGreetingRefs{Name: "k-name"}, domain.DepositReasonUnavailable, 0)
	assert.Equal(t, []string{"vm-isunavail"}, nameUnavail.Greeting.TrailingPrompts)

	// 4. Default spoken mailbox number.
	def := domain.BuildDeposit(mb, domain.MailboxGreetingRefs{}, domain.DepositReasonUnavailable, 0)
	assert.Empty(t, def.Greeting.StoredKey)
	assert.Equal(t, []string{"vm-theperson", "digits/1", "digits/0", "digits/0", "digits/1", "vm-isunavail"}, def.Greeting.Prompts)
}

func TestDepositStateMachineAndMinDuration(t *testing.T) {
	assert.False(t, domain.IsDepositLongEnough(1500))
	assert.False(t, domain.IsDepositLongEnough(1999))
	assert.True(t, domain.IsDepositLongEnough(2000))
	assert.True(t, domain.IsDepositLongEnough(5000))

	st, err := domain.DepositTransition(domain.DepositGreeting, domain.DepositEventSkipToBeep)
	require.NoError(t, err)
	assert.Equal(t, domain.DepositRecording, st)

	st, err = domain.DepositTransition(domain.DepositGreeting, domain.DepositEventGreetingDone)
	require.NoError(t, err)
	assert.Equal(t, domain.DepositRecording, st)

	st, err = domain.DepositTransition(domain.DepositGreeting, domain.DepositEventCallerLeftEarly)
	require.NoError(t, err)
	assert.Equal(t, domain.DepositDiscarded, st)

	st, err = domain.DepositTransition(domain.DepositGreeting, domain.DepositEventRecordFailed)
	require.NoError(t, err)
	assert.Equal(t, domain.DepositFailed, st)

	st, err = domain.DepositTransition(domain.DepositRecording, domain.DepositEventRecordFinished)
	require.NoError(t, err)
	assert.Equal(t, domain.DepositStored, st)

	st, err = domain.DepositTransition(domain.DepositRecording, domain.DepositEventRecordShort)
	require.NoError(t, err)
	assert.Equal(t, domain.DepositDiscarded, st)

	st, err = domain.DepositTransition(domain.DepositRecording, domain.DepositEventCallerLeftEarly)
	require.NoError(t, err)
	assert.Equal(t, domain.DepositDiscarded, st)

	st, err = domain.DepositTransition(domain.DepositRecording, domain.DepositEventRecordFailed)
	require.NoError(t, err)
	assert.Equal(t, domain.DepositFailed, st)

	_, err = domain.DepositTransition(domain.DepositStored, domain.DepositEventRecordFinished)
	require.ErrorIs(t, err, domain.ErrInvalidDepositTransition)
}

func TestVoicemailRefAndDestinations(t *testing.T) {
	id := uuid.New()
	ref := domain.VoicemailRef{MailboxID: id}
	parsed, err := domain.ParseVoicemailRef(ref.String())
	require.NoError(t, err)
	assert.Equal(t, id, parsed.MailboxID)

	for _, bad := range []string{
		"",
		"not-json",
		`{"mailbox_id":"not-a-uuid"}`,
		`{"mailbox_id":"00000000-0000-0000-0000-000000000000"}`,
		`{"mailbox_id":"` + id.String() + `","extra":1}`,
		`{"mailbox_id":"` + id.String() + `"} trailing`,
	} {
		_, err := domain.ParseVoicemailRef(bad)
		require.ErrorIs(t, err, domain.ErrDestinationRefInvalid, "input %q", bad)
	}

	reg := domain.NewDestinationRegistry()
	reg.Enable(domain.FlowDestVoicemail)
	reg.Enable(domain.FlowDestVoicemailMain)

	require.NoError(t, reg.Check(domain.FlowDestination{Kind: domain.FlowDestVoicemail, Ref: ref.String()}))
	require.NoError(t, reg.Check(domain.FlowDestination{Kind: domain.FlowDestVoicemailMain}))
	require.ErrorIs(t, reg.Check(domain.FlowDestination{Kind: domain.FlowDestVoicemail, Ref: "{}"}), domain.ErrDestinationRefInvalid)

	// Queue overflow accepts voicemail.
	q := domain.DefaultQueueConfig()
	q.Name = "Support"
	q.Number = "8000"
	dest := domain.FlowDestination{Kind: domain.FlowDestVoicemail, Ref: ref.String()}
	q.Overflow = &dest
	require.NoError(t, q.Validate())
	slots := q.Destinations()
	require.Len(t, slots, 1)
	assert.Equal(t, "overflow_destination", slots[0].Field())
	assert.NotEmpty(t, slots[0].Label())
	assert.Equal(t, dest, slots[0].Destination())
}
