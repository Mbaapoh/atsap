package domain

import (
	"errors"
	"fmt"
	"time"
)

// AgentState is the global availability of one agent (LLD-03 §3.1.1).
type AgentState string

// The six agent states.
const (
	AgentLoggedOut AgentState = "LoggedOut"
	AgentReady     AgentState = "Ready"
	AgentReserved  AgentState = "Reserved"
	AgentBusy      AgentState = "Busy"
	AgentWrapUp    AgentState = "WrapUp"
	AgentNotReady  AgentState = "NotReady"
)

// Refusals. Every refused pair wraps ErrIllegalTransition except the two
// precondition errors, which the API maps separately.
var (
	ErrIllegalTransition        = errors.New("illegal agent state transition")
	ErrAgentLoggedOut           = fmt.Errorf("%w: You are logged out", ErrIllegalTransition)
	ErrAgentOnCall              = fmt.Errorf("%w: You are on a call", ErrIllegalTransition)
	ErrAgentNotInAnyQueue       = errors.New("You are not in any queue")      //nolint:staticcheck // user-facing refusal text
	ErrAgentReasonNotSelectable = errors.New("Choose a reason from the list") //nolint:staticcheck // user-facing refusal text
)

// AgentEventKind names an input to NextAgentState.
type AgentEventKind string

// The inputs NextAgentState accepts.
const (
	EvLogin              AgentEventKind = "Login"
	EvLogout             AgentEventKind = "Logout"
	EvSetReady           AgentEventKind = "SetReady"
	EvSetNotReady        AgentEventKind = "SetNotReady"
	EvReserve            AgentEventKind = "Reserve"
	EvOfferAnswered      AgentEventKind = "OfferAnswered"
	EvOfferMissed        AgentEventKind = "OfferMissed"
	EvOfferCancelled     AgentEventKind = "OfferCancelled"
	EvReservationExpired AgentEventKind = "ReservationExpired"
	EvWorkEnded          AgentEventKind = "WorkEnded"
	// EvConnectFailed: the agent answered and was made Busy, but the
	// engine could not bridge the call (telephony's connect_failed miss,
	// pbx-queues task 3.3 correction).
	EvConnectFailed      AgentEventKind = "ConnectFailed"
	EvWrapUpEnded        AgentEventKind = "WrapUpEnded"
	EvWrapUpExpired      AgentEventKind = "WrapUpExpired"
	EvDeviceUnregistered AgentEventKind = "DeviceUnregistered"
	EvDeviceRegistered   AgentEventKind = "DeviceRegistered"
	EvExtensionDeleted   AgentEventKind = "ExtensionDeleted"
	EvMembershipEnded    AgentEventKind = "MembershipEnded"
)

// Effect names the queue_events row a transition appends; empty means none.
const (
	EffectLogin              = "AGENT_LOGIN"
	EffectLogout             = "AGENT_LOGOUT"
	EffectPause              = "AGENT_PAUSE"
	EffectRingNoAnswer       = "RINGNOANSWER"
	EffectReservationExpired = "RESERVATION_EXPIRED"
)

// System reason codes set by the machine itself; never selectable.
const (
	ReasonLogin   = "login"
	ReasonMissed  = "missed"
	ReasonOffline = "offline"
)

// AgentReason is one reason code as the policy sees it.
type AgentReason struct {
	Code    string
	Enabled bool
	System  bool
}

// AgentPolicy carries the tenant and queue settings the machine needs.
type AgentPolicy struct {
	LoginNotReady       bool // tenant login_state = not_ready
	AutopauseAfter      int  // 0 = off
	WrapUpSeconds       int  // 0 = none
	OfflineGraceSeconds int
	Reasons             []AgentReason
}

// AgentSnapshot is the part of the agents row the machine reads and writes.
type AgentSnapshot struct {
	State           AgentState
	Reason          string
	PendingState    AgentState // "", LoggedOut or NotReady
	PendingReason   string
	ExtensionID     string
	LoggedInAt      time.Time
	CallsSinceLogin int
	MissedInRow     int
	ReservedKind    string
	ReservedRef     string
	ReservedUntil   time.Time
	WrapUpUntil     time.Time
	LastCallEndedAt time.Time
}

// AgentEvent is one input. Only the fields its Kind uses are read.
type AgentEvent struct {
	Kind        AgentEventKind
	ExtensionID string    // Login
	Memberships int       // Login: active queue memberships
	Reason      string    // SetNotReady
	Ref         string    // Reserve, Offer*, WorkEnded
	RefKind     string    // Reserve
	Until       time.Time // Reserve
	Since       time.Time // DeviceUnregistered: when the last contact went
}

// AgentTransition is the result. Changed is false for a no-op.
type AgentTransition struct {
	Next       AgentSnapshot
	Effect     string
	Changed    bool
	Autopaused bool
}

func (p AgentPolicy) selectable(code string) bool {
	for _, r := range p.Reasons {
		if r.Code == code {
			return r.Enabled && !r.System
		}
	}
	return false
}

// NextAgentState is the pure LLD-03 §3.1.1 state machine. The clock is
// the now argument. cur is not modified.
func NextAgentState(cur AgentSnapshot, ev AgentEvent, p AgentPolicy, now time.Time) (AgentTransition, error) {
	if cur.State == AgentLoggedOut {
		if ev.Kind != EvLogin {
			return AgentTransition{}, ErrAgentLoggedOut
		}
		return login(cur, ev, p, now)
	}
	switch ev.Kind {
	case EvSetReady:
		return setReady(cur)
	case EvSetNotReady:
		return setNotReady(cur, ev, p)
	case EvLogout, EvExtensionDeleted, EvMembershipEnded:
		return logout(cur)
	case EvReserve:
		if cur.State != AgentReady {
			return AgentTransition{}, illegal(cur, ev)
		}
		n := cur
		n.State, n.ReservedKind, n.ReservedRef, n.ReservedUntil = AgentReserved, ev.RefKind, ev.Ref, ev.Until
		return AgentTransition{Next: n, Changed: true}, nil
	case EvOfferAnswered:
		if err := needReservation(cur, ev); err != nil {
			return AgentTransition{}, err
		}
		n := cur
		n.State, n.ReservedUntil = AgentBusy, time.Time{}
		n.CallsSinceLogin++
		n.MissedInRow = 0
		return AgentTransition{Next: n, Changed: true}, nil
	case EvOfferMissed:
		return offerMissed(cur, ev, p)
	case EvOfferCancelled:
		if err := needReservation(cur, ev); err != nil {
			return AgentTransition{}, err
		}
		return release(cur, ""), nil
	case EvReservationExpired:
		if cur.State != AgentReserved {
			return AgentTransition{}, illegal(cur, ev)
		}
		return release(cur, EffectReservationExpired), nil
	case EvWorkEnded:
		return workEnded(cur, ev, p, now)
	case EvConnectFailed:
		return connectFailed(cur, ev)
	case EvWrapUpEnded, EvWrapUpExpired:
		if cur.State != AgentWrapUp {
			return AgentTransition{}, illegal(cur, ev)
		}
		n := cur
		n.WrapUpUntil = time.Time{}
		return settle(n), nil
	case EvDeviceUnregistered:
		return deviceUnregistered(cur, ev, p, now)
	case EvDeviceRegistered:
		return AgentTransition{Next: cur}, nil
	case EvLogin:
		return AgentTransition{}, illegal(cur, ev)
	}
	return AgentTransition{}, illegal(cur, ev)
}

func illegal(cur AgentSnapshot, ev AgentEvent) error {
	return fmt.Errorf("%w: %s in %s", ErrIllegalTransition, ev.Kind, cur.State)
}

func login(cur AgentSnapshot, ev AgentEvent, p AgentPolicy, now time.Time) (AgentTransition, error) {
	if ev.ExtensionID == "" {
		return AgentTransition{}, illegal(cur, ev)
	}
	if ev.Memberships < 1 {
		return AgentTransition{}, ErrAgentNotInAnyQueue
	}
	n := AgentSnapshot{State: AgentReady, ExtensionID: ev.ExtensionID, LoggedInAt: now}
	if p.LoginNotReady {
		n.State, n.Reason = AgentNotReady, ReasonLogin
	}
	return AgentTransition{Next: n, Effect: EffectLogin, Changed: true}, nil
}

func setReady(cur AgentSnapshot) (AgentTransition, error) {
	switch cur.State {
	case AgentReady:
		return AgentTransition{Next: cur}, nil
	case AgentNotReady:
		n := cur
		n.State, n.Reason, n.MissedInRow = AgentReady, "", 0
		return AgentTransition{Next: n, Changed: true}, nil
	case AgentReserved, AgentBusy:
		return AgentTransition{}, ErrAgentOnCall
	}
	return AgentTransition{}, illegal(cur, AgentEvent{Kind: EvSetReady})
}

func setNotReady(cur AgentSnapshot, ev AgentEvent, p AgentPolicy) (AgentTransition, error) {
	if !p.selectable(ev.Reason) {
		return AgentTransition{}, ErrAgentReasonNotSelectable
	}
	n := cur
	switch cur.State {
	case AgentReady, AgentNotReady:
		n.State, n.Reason = AgentNotReady, ev.Reason
		return AgentTransition{Next: n, Effect: EffectPause, Changed: true}, nil
	default: // Reserved, Busy, WrapUp: pending
		if cur.PendingState != AgentLoggedOut {
			n.PendingState, n.PendingReason = AgentNotReady, ev.Reason
		}
		return AgentTransition{Next: n, Changed: n != cur}, nil
	}
}

func logout(cur AgentSnapshot) (AgentTransition, error) {
	switch cur.State {
	case AgentReady, AgentNotReady:
		return AgentTransition{Next: AgentSnapshot{State: AgentLoggedOut}, Effect: EffectLogout, Changed: true}, nil
	}
	n := cur
	n.PendingState, n.PendingReason = AgentLoggedOut, ""
	return AgentTransition{Next: n, Changed: n != cur}, nil
}

func needReservation(cur AgentSnapshot, ev AgentEvent) error {
	if cur.State != AgentReserved || ev.Ref == "" || ev.Ref != cur.ReservedRef {
		return illegal(cur, ev)
	}
	return nil
}

func clearReservation(n AgentSnapshot) AgentSnapshot {
	n.ReservedKind, n.ReservedRef, n.ReservedUntil = "", "", time.Time{}
	return n
}

// release returns a Reserved agent to Ready, or to the pending state.
func release(cur AgentSnapshot, effect string) AgentTransition {
	tr := settle(clearReservation(cur))
	if tr.Effect == "" {
		tr.Effect = effect
	}
	return tr
}

// settle leaves a working state: pending LoggedOut or NotReady wins over Ready.
func settle(n AgentSnapshot) AgentTransition {
	pending, reason := n.PendingState, n.PendingReason
	n.PendingState, n.PendingReason = "", ""
	switch pending {
	case AgentLoggedOut:
		return AgentTransition{Next: AgentSnapshot{State: AgentLoggedOut}, Effect: EffectLogout, Changed: true}
	case AgentNotReady:
		n.State, n.Reason = AgentNotReady, reason
		return AgentTransition{Next: n, Effect: EffectPause, Changed: true}
	}
	n.State, n.Reason = AgentReady, ""
	return AgentTransition{Next: n, Changed: true}
}

func offerMissed(cur AgentSnapshot, ev AgentEvent, p AgentPolicy) (AgentTransition, error) {
	if err := needReservation(cur, ev); err != nil {
		return AgentTransition{}, err
	}
	n := clearReservation(cur)
	n.MissedInRow++
	if cur.PendingState != "" {
		return settle(n), nil
	}
	if p.AutopauseAfter > 0 && n.MissedInRow >= p.AutopauseAfter {
		n.State, n.Reason = AgentNotReady, ReasonMissed
		return AgentTransition{Next: n, Effect: EffectPause, Changed: true, Autopaused: true}, nil
	}
	tr := settle(n)
	tr.Effect = EffectRingNoAnswer
	return tr, nil
}

func workEnded(cur AgentSnapshot, ev AgentEvent, p AgentPolicy, now time.Time) (AgentTransition, error) {
	if cur.State != AgentBusy || ev.Ref == "" || ev.Ref != cur.ReservedRef {
		return AgentTransition{}, illegal(cur, ev)
	}
	n := clearReservation(cur)
	n.LastCallEndedAt = now
	if p.WrapUpSeconds > 0 {
		n.State = AgentWrapUp
		n.WrapUpUntil = now.Add(time.Duration(p.WrapUpSeconds) * time.Second)
		return AgentTransition{Next: n, Changed: true}, nil
	}
	return settle(n), nil
}

// connectFailed undoes an answer the engine could not connect: the agent
// leaves Busy as from a cancelled offer, the call is not counted and no
// miss is, because the agent did answer.
func connectFailed(cur AgentSnapshot, ev AgentEvent) (AgentTransition, error) {
	if cur.State != AgentBusy || ev.Ref == "" || ev.Ref != cur.ReservedRef {
		return AgentTransition{}, illegal(cur, ev)
	}
	n := clearReservation(cur)
	if n.CallsSinceLogin > 0 {
		n.CallsSinceLogin--
	}
	return settle(n), nil
}

func deviceUnregistered(cur AgentSnapshot, ev AgentEvent, p AgentPolicy, now time.Time) (AgentTransition, error) {
	grace := time.Duration(p.OfflineGraceSeconds) * time.Second
	if cur.State != AgentReady || ev.Since.IsZero() || now.Sub(ev.Since) < grace {
		return AgentTransition{Next: cur}, nil
	}
	n := cur
	n.State, n.Reason = AgentNotReady, ReasonOffline
	return AgentTransition{Next: n, Effect: EffectPause, Changed: true}, nil
}
