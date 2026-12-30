package domain

import (
	"errors"
	"fmt"
)

// FlowDestinationKind names what a flow's goto node routes to (design D2).
type FlowDestinationKind string

// The single list of flow destination kinds (design D2). The first four are
// in scope; the rest are reserved names a later change enables (queue is
// enabled by the application at start-up, pbx-queues design D3).
const (
	FlowDestExtension FlowDestinationKind = "extension"
	FlowDestFlow      FlowDestinationKind = "flow"
	FlowDestExternal  FlowDestinationKind = "external"
	FlowDestHangup    FlowDestinationKind = "hangup"

	FlowDestQueue         FlowDestinationKind = "queue"
	FlowDestRingGroup     FlowDestinationKind = "ring_group"
	FlowDestVoicemail     FlowDestinationKind = "voicemail"
	FlowDestVoicemailMain FlowDestinationKind = "voicemail_main"
	FlowDestConference    FlowDestinationKind = "conference"
	FlowDestParkLot       FlowDestinationKind = "park_lot"
	FlowDestAIAgent       FlowDestinationKind = "ai_agent"
)

// FlowDestination is where a flow hands the call off: a value type shared
// with future contexts (design D2). It is distinct from routing's Destination.
type FlowDestination struct {
	Kind FlowDestinationKind
	Ref  string
}

// Destination errors.
var (
	ErrDestinationKindUnknown      = errors.New("destination kind is unknown")
	ErrDestinationKindNotAvailable = errors.New("destination kind is not yet available")
	ErrDestinationRefInvalid       = errors.New("destination reference is invalid")
)

// DestinationRegistry says which destination kinds are enabled. The
// application fills it at start-up; a change that ships a reserved kind
// enables it here, with no migration (design D2).
type DestinationRegistry struct {
	enabled map[FlowDestinationKind]bool
}

// NewDestinationRegistry returns a registry with the in-scope kinds enabled
// and every reserved kind known but disabled.
func NewDestinationRegistry() *DestinationRegistry {
	r := &DestinationRegistry{enabled: map[FlowDestinationKind]bool{}}
	for _, k := range []FlowDestinationKind{FlowDestExtension, FlowDestFlow, FlowDestExternal, FlowDestHangup} {
		r.enabled[k] = true
	}
	for _, k := range []FlowDestinationKind{FlowDestQueue, FlowDestRingGroup, FlowDestVoicemail,
		FlowDestVoicemailMain, FlowDestConference, FlowDestParkLot, FlowDestAIAgent} {
		r.enabled[k] = false
	}
	return r
}

// Enable turns a kind on for this registry only.
func (r *DestinationRegistry) Enable(kind FlowDestinationKind) {
	r.enabled[kind] = true
}

// Check refuses an unknown or disabled kind and a malformed reference. It
// does not look anything up: existence and tenancy are the application's.
func (r *DestinationRegistry) Check(d FlowDestination) error {
	enabled, known := r.enabled[d.Kind]
	switch {
	case !known:
		return fmt.Errorf("%w: %q", ErrDestinationKindUnknown, d.Kind)
	case !enabled:
		return fmt.Errorf("%w: %q", ErrDestinationKindNotAvailable, d.Kind)
	}
	switch d.Kind {
	case FlowDestHangup, FlowDestVoicemailMain:
		return nil
	case FlowDestExternal:
		if !isE164(d.Ref) {
			return fmt.Errorf("%w: external number %q is not E.164", ErrDestinationRefInvalid, d.Ref)
		}
	case FlowDestQueue:
		// {"queue_id": "<uuid>", "priority": 0-9} (pbx-queues design D3).
		if _, err := ParseQueueRef(d.Ref); err != nil {
			return err
		}
	case FlowDestVoicemail:
		// {"mailbox_id": "<uuid>"} (pbx-voicemail design D3).
		if _, err := ParseVoicemailRef(d.Ref); err != nil {
			return err
		}
	default:
		if d.Ref == "" {
			return fmt.Errorf("%w: %q needs a reference", ErrDestinationRefInvalid, d.Kind)
		}
	}
	return nil
}

// isE164 accepts "+", a non-zero digit, then up to 14 more digits.
func isE164(s string) bool {
	const maxDigits = 15
	if len(s) < 2 || len(s) > maxDigits+1 || s[0] != '+' || s[1] == '0' {
		return false
	}
	for _, c := range s[1:] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
