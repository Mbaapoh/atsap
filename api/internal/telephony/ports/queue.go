package ports

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/domain"
)

// Queue media for the ACD (LLD-01 §23.1; pbx-queues design D4).
//
// pbx-core owns queue entries, the dispatcher, reservations and every
// queue decision. Telephony executes the media through QueueMedia and
// reports what happened on the engine through QueueOutcome. Both are owned
// here and named as in LLD-01 §23.1, so telephony never imports pbx.
//
// This change builds Hold, Offer, Cancel and Connect (task 3.3) and
// Announce, Leave and Refuse (task 4.2); Prompt, DialCallback,
// CallbackConnected and DtmfPressed are pbx-queue-callback's.

// QueueEntryID identifies one caller's wait in a queue (pbx's
// queue_entries row). Telephony treats it as opaque.
type QueueEntryID uuid.UUID

// NewQueueEntryID generates a random QueueEntryID.
func NewQueueEntryID() QueueEntryID { return QueueEntryID(uuid.New()) }

// ParseQueueEntryID parses s as a QueueEntryID.
func ParseQueueEntryID(s string) (QueueEntryID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return QueueEntryID{}, fmt.Errorf("parse queue entry id: %w", err)
	}
	return QueueEntryID(id), nil
}

// String returns the canonical UUID string form.
func (id QueueEntryID) String() string { return uuid.UUID(id).String() }

// LogValue logs the ID as its canonical string (slog's JSON handler
// would print the array otherwise).
func (id QueueEntryID) LogValue() slog.Value { return slog.StringValue(id.String()) }

// IsZero reports whether id is the zero value.
func (id QueueEntryID) IsZero() bool { return id == QueueEntryID{} }

// OfferID identifies one offer of a queue entry to one or more agents.
type OfferID uuid.UUID

// NewOfferID generates a random OfferID.
func NewOfferID() OfferID { return OfferID(uuid.New()) }

// ParseOfferID parses s as an OfferID.
func ParseOfferID(s string) (OfferID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return OfferID{}, fmt.Errorf("parse offer id: %w", err)
	}
	return OfferID(id), nil
}

// String returns the canonical UUID string form.
func (id OfferID) String() string { return uuid.UUID(id).String() }

// LogValue logs the ID as its canonical string (slog's JSON handler
// would print the array otherwise).
func (id OfferID) LogValue() slog.Value { return slog.StringValue(id.String()) }

// IsZero reports whether id is the zero value.
func (id OfferID) IsZero() bool { return id == OfferID{} }

// Queue media errors returned to pbx-core (LLD-01 §23.1 item 7).
var (
	// ErrAlreadyQueued: the call already has a live queue entry; one live
	// entry per call.
	ErrAlreadyQueued = errors.New("call is already queued")
	// ErrCallGone: the caller left before the step, or the call is not
	// this tenant's (another tenant's call reads as gone, INV-10).
	ErrCallGone = errors.New("call is gone")
	// ErrOfferGone: the offer was cancelled, or answered by another agent.
	ErrOfferGone = errors.New("offer is gone")
	// ErrNotQueued: the caller is no longer waiting in the entry; it is
	// with an agent.
	ErrNotQueued = errors.New("caller is not waiting in the queue")
	// ErrOfferExists: the engine already has a channel with the offer
	// leg's explicit id (ARI 409, SPIKE-Q3). Offer treats it as "already
	// offered".
	ErrOfferExists = errors.New("offer leg already exists")
	// ErrEngineUnavailable wraps an engine failure; pbx-core retries on
	// its next tick.
	ErrEngineUnavailable = errors.New("media engine unavailable")
)

// QueueHold is how a caller waits: the join prompt played once on the
// caller's channel, then music on hold in the entry's holding bridge.
// TenantID is the entry's tenant; a call of another tenant is refused as
// ErrCallGone (INV-10).
type QueueHold struct {
	TenantID   shareddomain.TenantID
	JoinPrompt string
	MOHClass   string
}

// OfferedAgent is one agent of an offer and the device addresses that
// ring for it (D-87 attribution: the leg is the agent's, through the
// extension).
type OfferedAgent struct {
	PrincipalID shareddomain.PrincipalID
	ExtensionID shareddomain.ExtensionID
	DeviceURIs  []string
}

// QueueOffer rings agents for one queued caller. Each device becomes an
// AGENT participant of the caller's call, originated with the explicit
// channel id acdo-<offer>-<n>, so a repeated Offer after a restart cannot
// ring twice (SPIKE-Q3).
type QueueOffer struct {
	OfferID     OfferID
	Entry       QueueEntryID
	TenantID    shareddomain.TenantID
	CallID      shareddomain.CallID
	Agents      []OfferedAgent
	RingSeconds int
	// CallerID is what the agent's phone shows, e.g. "Sales: +1555…".
	CallerID string
}

// QueueMedia is implemented by telephony and called by pbx-core.
type QueueMedia interface {
	// Hold puts the caller into the entry's holding bridge: the join
	// prompt, then MOH. ErrAlreadyQueued, ErrCallGone.
	Hold(ctx context.Context, entry QueueEntryID, call shareddomain.CallID, hold QueueHold) error
	// Offer rings every device of every agent. Idempotent by OfferID.
	Offer(ctx context.Context, o QueueOffer) error
	// Cancel stops every leg of the offer that has not answered.
	// Idempotent; an unknown offer is a no-op.
	Cancel(ctx context.Context, offer OfferID, reason string) error
	// Connect moves the caller and the agent into the call's main bridge
	// and stops the sibling legs ("answered elsewhere"). Telephony runs it
	// itself when Answered returns ConnectVerdictConnect; a call for an
	// already connected agent is a no-op. ErrCallGone, ErrOfferGone.
	Connect(ctx context.Context, offer OfferID, agent shareddomain.PrincipalID) error
	// Announce stops the entry's music, plays the prompts in order on the
	// caller's channel (never the holding bridge, SPIKE-Q2) and restarts
	// the music. Prompts due while one plays follow it. A failed playback
	// restarts the music and returns nil. ErrCallGone, ErrNotQueued.
	Announce(ctx context.Context, entry QueueEntryID, prompts []string) error
	// Leave takes the waiting caller out of the queue (overflow): the
	// offers stop, the holding bridge goes, and the caller continues as the
	// IVR session does for next (ring a destination, enter a flow, join
	// another queue, or end with the refusal). pbx-core decided it, so no
	// CallerLeft follows. An empty resolution is refused before anything
	// moves. ErrCallGone, ErrNotQueued.
	Leave(ctx context.Context, entry QueueEntryID, next IVRResolution) error
	// Refuse ends the waiting caller's call busy with reason: the offers
	// stop, the holding bridge goes, a busy tone plays (the caller was
	// answered by Hold), then the hang-up. ErrCallGone, ErrNotQueued.
	Refuse(ctx context.Context, entry QueueEntryID, reason string) error
}

// ConnectVerdict is pbx-core's answer to an agent answering. The zero
// value rejects, so a default-built verdict never connects by accident.
type ConnectVerdict int

// Connect verdicts.
const (
	ConnectVerdictReject ConnectVerdict = iota
	ConnectVerdictConnect
)

// QueueAnsweredDeadline bounds QueueOutcome.Answered; past it the verdict
// counts as Reject (LLD-01 §23.1 item 6).
const QueueAnsweredDeadline = 2 * time.Second

// Reasons telephony reports through QueueOutcome.Ended.
const (
	QueueEndedAgentLeft  = "agent_left"
	QueueEndedCallerLeft = "caller_left"
	// QueueEndedCallEnded: the call ended some other way (an API hang-up).
	QueueEndedCallEnded = "call_ended"
)

// Causes telephony reports through QueueOutcome.Missed.
const (
	// QueueMissedNoAnswer: the leg ended without answering.
	QueueMissedNoAnswer = "no_answer"
	// QueueMissedUnreachable: the leg could not be originated.
	QueueMissedUnreachable = "unreachable"
	// QueueMissedConnectFailed: the agent answered and pbx-core said
	// Connect, but the engine could not bridge them; the agent's leg was
	// hung up and the caller put back on hold.
	QueueMissedConnectFailed = "connect_failed"
)

// QueueOutcome is implemented by pbx-core. Answered is called
// synchronously, under QueueAnsweredDeadline; the others are delivered in
// order per entry, off the engine's event path. A failed delivery is
// retried with backoff for about 30 s, so the same outcome may arrive
// more than once: pbx-core's handling of Missed, Ended and CallerLeft
// must be idempotent.
type QueueOutcome interface {
	Answered(ctx context.Context, offer OfferID, agent shareddomain.PrincipalID) (ConnectVerdict, error)
	Missed(ctx context.Context, offer OfferID, agent shareddomain.PrincipalID, cause string) error
	Ended(ctx context.Context, entry QueueEntryID, reason string) error
	CallerLeft(ctx context.Context, entry QueueEntryID) error
}

// LiveCall is one in-flight call as the dispatcher sees it: its queue
// entry, when the caller is queued or was connected from a queue, and its
// live participants. No engine identifier is carried.
type LiveCall struct {
	CallID       shareddomain.CallID
	QueueEntry   *QueueEntryID
	Participants []LiveParticipant
}

// LiveParticipant is one participant of a live call that has not left.
// ExtensionID is what the dispatcher's in-use test reads (design D5);
// QueueOffer is set on an offer leg.
type LiveParticipant struct {
	ParticipantID shareddomain.ParticipantID
	Role          domain.ParticipantRole
	State         domain.ParticipantState
	ExtensionID   *shareddomain.ExtensionID
	PrincipalID   *shareddomain.PrincipalID
	QueueOffer    *OfferID
	AnsweredAt    *time.Time
}

// LiveCalls lists a tenant's in-flight calls (INV-10: per tenant only).
type LiveCalls interface {
	List(ctx context.Context, tenant shareddomain.TenantID) ([]LiveCall, error)
}

// IVRQueueJoin is the IVRResolution branch for a goto queue: pbx-core has
// joined the caller to the queue (QueueService.Join), and the session
// holds the caller in the entry (design D4 item 1).
type IVRQueueJoin struct {
	EntryID    QueueEntryID
	JoinPrompt string
	MOHClass   string
}
