package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/google/uuid"
)

// Deposit defaults and minimum message length (pbx-voicemail design D6).
const (
	MinDepositDurationMS       = 2000
	DefaultDepositMaxSilence   = 10
	DepositTerminateKey        = "#"
	ReasonVoicemailUnavailable = "voicemail_unavailable"
)

// DepositReason explains why a caller reached a mailbox.
type DepositReason string

// Supported deposit reasons.
const (
	DepositReasonUnavailable DepositReason = "unavailable"
	DepositReasonBusy        DepositReason = "busy"
)

// DepositState is the lifecycle state of a deposit session (design D6).
type DepositState string

// Deposit session states.
const (
	DepositGreeting  DepositState = "greeting"
	DepositRecording DepositState = "recording"
	DepositStored    DepositState = "stored"
	DepositDiscarded DepositState = "discarded"
	DepositFailed    DepositState = "failed"
)

// DepositEvent is a stimulus fed to DepositTransition.
type DepositEvent string

// Deposit session events.
const (
	DepositEventSkipToBeep      DepositEvent = "skip_to_beep"
	DepositEventGreetingDone    DepositEvent = "greeting_done"
	DepositEventRecordFinished  DepositEvent = "record_finished"
	DepositEventRecordShort     DepositEvent = "record_short"
	DepositEventRecordFailed    DepositEvent = "record_failed"
	DepositEventCallerLeftEarly DepositEvent = "caller_left_early"
)

// ErrInvalidDepositTransition reports an event not permitted in a state.
var ErrInvalidDepositTransition = errors.New("invalid deposit state transition")

// MailboxGreetingRefs holds the optional storage keys for each greeting
// kind on a mailbox (empty means not recorded).
type MailboxGreetingRefs struct {
	Temporary   string
	Unavailable string
	Busy        string
	Name        string
}

// DepositGreetingSpec describes how to play a mailbox greeting. If
// StoredKey is non-empty, play the stored recording (and optional
// TrailingPrompts after it, used for the name greeting + status phrase).
// Otherwise play Prompts in order.
type DepositGreetingSpec struct {
	StoredKey       string
	Prompts         []string
	TrailingPrompts []string
}

// DepositPlan is the pure plan computed for a caller leaving a message
// (pbx-voicemail design D6). When Full is true, play Prompts ("vm-mailboxfull")
// and hang up with Reason "voicemail_full".
type DepositPlan struct {
	Full              bool
	HangupReason      string
	Greeting          DepositGreetingSpec
	BeepPrompt        string
	MaxSeconds        int
	MaxSilenceSeconds int
	TerminateOn       string
}

// BuildDeposit builds the greeting and record plan for mb (design D6).
// Greeting precedence:
//  1. temporary greeting when set (overrides every reason),
//  2. kind greeting (busy or unavailable),
//  3. name greeting + "vm-isonphone" / "vm-isunavail",
//  4. "vm-theperson" + spoken mailbox number digits + status phrase.
func BuildDeposit(mb Mailbox, greetings MailboxGreetingRefs, reason DepositReason, currentMessages int) DepositPlan {
	if currentMessages >= mb.Config.MaxMessages {
		return DepositPlan{
			Full:         true,
			HangupReason: "voicemail_full",
			Greeting: DepositGreetingSpec{
				Prompts: []string{"vm-mailboxfull"},
			},
		}
	}

	statusPrompt := "vm-isunavail"
	kindKey := greetings.Unavailable
	if reason == DepositReasonBusy {
		statusPrompt = "vm-isonphone"
		kindKey = greetings.Busy
	}

	var greeting DepositGreetingSpec
	switch {
	case greetings.Temporary != "":
		greeting = DepositGreetingSpec{StoredKey: greetings.Temporary}
	case kindKey != "":
		greeting = DepositGreetingSpec{StoredKey: kindKey}
	case greetings.Name != "":
		greeting = DepositGreetingSpec{
			StoredKey:       greetings.Name,
			TrailingPrompts: []string{statusPrompt},
		}
	default:
		prompts := make([]string, 0, len(mb.Number)+2)
		prompts = append(prompts, "vm-theperson")
		for _, d := range mb.Number {
			if d >= '0' && d <= '9' {
				prompts = append(prompts, "digits/"+string(d))
			}
		}
		prompts = append(prompts, statusPrompt)
		greeting = DepositGreetingSpec{Prompts: prompts}
	}

	return DepositPlan{
		Greeting:          greeting,
		BeepPrompt:        "beep",
		MaxSeconds:        mb.Config.MaxMessageSeconds,
		MaxSilenceSeconds: DefaultDepositMaxSilence,
		TerminateOn:       DepositTerminateKey,
	}
}

// IsDepositLongEnough reports whether durationMS meets the 2 s minimum.
func IsDepositLongEnough(durationMS int) bool {
	return durationMS >= MinDepositDurationMS
}

// DepositTransition advances a deposit session state machine.
func DepositTransition(state DepositState, ev DepositEvent) (DepositState, error) {
	switch state {
	case DepositGreeting:
		switch ev {
		case DepositEventSkipToBeep, DepositEventGreetingDone:
			return DepositRecording, nil
		case DepositEventCallerLeftEarly:
			return DepositDiscarded, nil
		case DepositEventRecordFailed:
			return DepositFailed, nil
		}
	case DepositRecording:
		switch ev {
		case DepositEventRecordFinished:
			return DepositStored, nil
		case DepositEventRecordShort, DepositEventCallerLeftEarly:
			return DepositDiscarded, nil
		case DepositEventRecordFailed:
			return DepositFailed, nil
		}
	}
	return state, fmt.Errorf("%w: %s + %s", ErrInvalidDepositTransition, state, ev)
}

// VoicemailRef is the parsed JSON reference of a voicemail flow/queue
// destination: {"mailbox_id": "<uuid>"} (pbx-voicemail design D3).
type VoicemailRef struct {
	MailboxID uuid.UUID
}

type voicemailRefJSON struct {
	MailboxID string `json:"mailbox_id"`
}

// String encodes r as canonical JSON.
func (r VoicemailRef) String() string {
	b, err := json.Marshal(voicemailRefJSON{MailboxID: r.MailboxID.String()})
	if err != nil {
		return ""
	}
	return string(b)
}

// ParseVoicemailRef reads {"mailbox_id": "<uuid>"}. Anything else returns
// ErrDestinationRefInvalid.
func ParseVoicemailRef(ref string) (VoicemailRef, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(ref)))
	dec.DisallowUnknownFields()
	var raw voicemailRefJSON
	if err := dec.Decode(&raw); err != nil {
		return VoicemailRef{}, fmt.Errorf("%w: voicemail reference is not JSON", ErrDestinationRefInvalid)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return VoicemailRef{}, fmt.Errorf("%w: voicemail reference has trailing data", ErrDestinationRefInvalid)
	}
	id, err := uuid.Parse(raw.MailboxID)
	if err != nil || id == uuid.Nil {
		return VoicemailRef{}, fmt.Errorf("%w: voicemail mailbox_id is not a UUID", ErrDestinationRefInvalid)
	}
	return VoicemailRef{MailboxID: id}, nil
}
