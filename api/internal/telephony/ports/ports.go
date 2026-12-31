// Package ports defines telephony-core's hexagonal port interfaces —
// exactly the shapes fixed in docs/hld/04-bounded-contexts.md §1. This
// package has no implementation: application (inbound) and acl/postgres
// (outbound) implement these interfaces; domain and application depend
// only on this package, never on a concrete adapter (docs/hld/01-architecture.md §1.2).
package ports

import (
	"context"
	"errors"
	"time"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/shared/event"
	"atsap-api/internal/telephony/domain"
)

// InitiateCallCommand carries what's needed to originate a call.
type InitiateCallCommand struct {
	TenantID     shareddomain.TenantID
	Direction    domain.Direction
	SourceNumber string
	DestNumber   string
	// SourceEndpointURI and DestEndpointURI identify the PJSIP endpoints
	// to originate/answer, e.g. "PJSIP/1000". telephony-core is
	// transport-agnostic beyond this string; pbx-core resolves real
	// numbers to endpoints in later work (LLD-01 §1).
	SourceEndpointURI string
	DestEndpointURI   string
	// Attribution: the extension and owner behind each leg, when known
	// (D-65/D-87). Nil for a carrier caller or an external destination.
	SourceExtensionID *shareddomain.ExtensionID
	SourcePrincipalID *shareddomain.PrincipalID
	DestExtensionID   *shareddomain.ExtensionID
	DestPrincipalID   *shareddomain.PrincipalID
	// BypassScreening skips capacity, compliance and suspension checks
	// (INV-01, LLD-03 §4.3). It is set ONLY by pbx-core's application
	// layer from its own emergency matcher (pbx/domain.IsEmergency): it
	// is not a request field, is never decoded from a wire message, and
	// any RPC handler that sets it is a defect (LLD-03 §10.1). Tests set
	// it directly to exercise telephony's enforcement contract without
	// importing pbx-core, which HLD 04 §10.1 forbids. Default false
	// preserves existing behavior.
	BypassScreening bool
	// Ordered originates the caller's leg first and the destination only
	// after the caller answers (console-click-to-call design D1). When
	// false — the default — both legs originate at once as before.
	Ordered bool
	// CallerTimeout bounds how long the caller's leg may ring in ordered
	// mode. When it elapses without an answer, the call ends with the
	// reason caller_no_answer and the destination is never originated.
	// Zero uses DefaultCallerTimeout.
	CallerTimeout time.Duration
}

// DefaultCallerTimeout is how long a click-to-call caller may ring before
// the placement ends with caller_no_answer (console-click-to-call D1).
const DefaultCallerTimeout = 30 * time.Second

// TransferCommand is not implemented in this change (LLD-01 §1
// out-of-scope table) — the type exists so CallService's shape matches
// docs/hld/04-bounded-contexts.md §1 now, without a later breaking change.
type TransferCommand struct {
	CallID             shareddomain.CallID
	ParticipantID      shareddomain.ParticipantID
	NewDestEndpointURI string
}

// CallService is telephony-core's inbound port: the application-layer
// API other contexts and the ConnectRPC handlers call.
type CallService interface {
	InitiateCall(ctx context.Context, cmd InitiateCallCommand) (shareddomain.CallID, error)
	AnswerParticipant(ctx context.Context, callID shareddomain.CallID, participantID shareddomain.ParticipantID) error
	HoldParticipant(ctx context.Context, callID shareddomain.CallID, participantID shareddomain.ParticipantID) error
	TransferParticipant(ctx context.Context, cmd TransferCommand) error
	HangupCall(ctx context.Context, callID shareddomain.CallID, reason string) error
}

// ChannelRef identifies an Asterisk channel to the ACL only. It never
// crosses into domain, application-layer return values exposed to other
// contexts, or any API/event payload (docs/hld/01-architecture.md §1.2
// rule 3; spec: "No infrastructure channel identifier is ever exposed").
type ChannelRef string

// RefusalCause is why an arriving call is refused at the SIP edge
// (pbx-inbound-and-emergency design D2/D3). The zero value connects —
// a decision refusing nothing — so a default-built decision can never
// refuse a call by accident.
type RefusalCause string

const (
	// RefusalNone connects the call. It is the zero value, not a
	// sentinel a caller must remember to clear.
	RefusalNone RefusalCause = ""
	// RefusalNotFound is an unallocated DID or an unroutable dialled
	// number: the engine answers SIP 404 (ARI hangup reason
	// "unallocated").
	RefusalNotFound RefusalCause = "not_found"
	// RefusalUnavailable is exhausted capacity or a full trunk: the
	// engine answers SIP 503 (ARI hangup reason "congestion").
	RefusalUnavailable RefusalCause = "unavailable"
	// RefusalForbidden is a compliance refusal: the engine answers SIP
	// 403 (ARI hangup reason "rejected").
	RefusalForbidden RefusalCause = "forbidden"
	// RefusalUnreachable is a destination the platform could not reach —
	// an extension with no device registered: the engine answers SIP 480
	// Temporarily Unavailable (ARI hangup reason "no_answer").
	RefusalUnreachable RefusalCause = "unreachable"
	// RefusalBusy is a full queue with no full destination (pbx-queues
	// design D6): the engine answers SIP 486 Busy Here, Q.850 17 (ARI
	// hangup reason "busy").
	RefusalBusy RefusalCause = "busy"
)

// InboundRequest describes a channel that arrived at the engine without
// having been originated by the platform: a carrier INVITE, or a
// registered phone dialling into the Stasis context.
type InboundRequest struct {
	TenantID shareddomain.TenantID
	// CallID is assigned by the arriving-call path before the router
	// runs, so pbx-core can reserve a trunk channel keyed by it.
	CallID         shareddomain.CallID
	SourceEndpoint string
	Dialled        string
	CallerNumber   string
}

// InboundDecision is the router's answer for one arriving call.
type InboundDecision struct {
	// Refuse is RefusalNone to connect, or the cause to refuse with.
	Refuse RefusalCause
	// DestinationURI is opaque to telephony-core: the engine address of
	// the leg to originate when connecting.
	DestinationURI string
	Direction      domain.Direction
	// CallerNumber, when set, replaces the arriving channel's caller
	// number as the call's source: a desk phone presents its engine
	// endpoint, and only the router knows the extension behind it. Empty
	// keeps the channel's number (a carrier's caller).
	CallerNumber string
	// CallerName is the caller's display name, shown to the destination.
	CallerName string
	// Attribution for the arriving side (a desk phone) and the destination
	// extension/owner (D-65/D-87). Empty for a carrier caller.
	CallerExtensionID      *shareddomain.ExtensionID
	CallerPrincipalID      *shareddomain.PrincipalID
	DestinationExtensionID *shareddomain.ExtensionID
	DestinationPrincipalID *shareddomain.PrincipalID
	// Flow, when set, is the call-flow revision pinned for this call
	// (pbx-ivr-flow-graph D3): telephony-core's IVR session steps it over
	// the engine before any destination is rung, and keeps it for the
	// call even if the flow is republished meanwhile.
	Flow IVRFlow
	// Voicemail, when set, hands the arriving channel to telephony's
	// voicemail session runner (pbx-voicemail design D6: *97/*98 or
	// direct voicemail target).
	Voicemail VoicemailSession
	// NoAnswer, when set, is the fallback target telephony continues to via
	// InboundRouter.Continue if the destination leg does not answer (timeout,
	// SIP 486 busy, or 480/unregistered) before the caller hangs up
	// (pbx-voicemail design D3).
	NoAnswer *IVRTarget
	// RingSeconds is the alerting timeout for the destination leg when
	// positive; zero falls back to telephony's default alerting timeout.
	RingSeconds int
	// BypassScreening skips capacity and compliance checks. Assigned only
	// in pbx-core's application layer from its own emergency matcher,
	// under the same provenance rule as InitiateCallCommand's field.
	BypassScreening bool
}

// IVRFlow is one pinned call-flow revision as telephony-core's IVR
// session sees it (pbx-ivr-flow-graph D3). It is owned by telephony and
// implemented by pbx-core, which wraps its pure interpreter: Step does no
// I/O and reads no clock; Resolve looks a route target up at call time, so
// a target removed after publish fails there and the session ends the call
// with a stated reason.
type IVRFlow interface {
	// Entry is the node the call enters the revision at.
	Entry() string
	// Step returns the node the call is now at, the attempts made at it
	// and the commands the session must execute, in order. The session
	// holds attempts and passes back what the last step returned; it is
	// zero whenever the call enters or leaves a node (a menu's re-prompts,
	// design D8).
	Step(node string, attempts int, ev IVREvent, now time.Time) (string, int, []IVRCommand)
	// Resolve turns a route target into a destination to ring or a flow
	// to enter (that flow's active revision, pinned from then on).
	Resolve(ctx context.Context, target IVRTarget) (IVRResolution, error)
}

// IVREventKind is what happened to the caller at its current node.
type IVREventKind int

// IVR events. PlaybackFinished moves a play node on; RouteFailed reports
// that the session could not resolve a route target at call time;
// InterDigitTimeout is the timer an IVRCommandCollect started firing
// (pbx-ivr-flow-graph D8).
const (
	IVREventEntered IVREventKind = iota
	IVREventDigit
	IVREventTimeout
	IVREventPlaybackFinished
	IVREventPlaybackFailed
	IVREventRouteFailed
	IVREventInterDigitTimeout
)

// IVREvent is one input to IVRFlow.Step. Digit is set for IVREventDigit
// only, exactly as pressed (0-9, * or #). Collected is the digits the last
// IVRCommandCollect handed the session, set for IVREventDigit and
// IVREventInterDigitTimeout only; empty when nothing is being collected.
type IVREvent struct {
	Kind      IVREventKind
	Digit     string
	Collected string
}

// IVRCommandKind is what the session must do next.
type IVRCommandKind int

// IVR commands. The session cancels its pending timer before executing
// the commands of any step, so there is no stop-timer command.
// IVRCommandCollect makes the session hold Digits (a direct-dial number
// being keyed, D8) and start the inter-digit timer of Timeout instead of
// any no-input timer; every other step clears the held digits.
const (
	IVRCommandAnswer IVRCommandKind = iota
	IVRCommandPlay
	IVRCommandStartTimer
	IVRCommandStopPlayback
	IVRCommandRoute
	IVRCommandHangup
	IVRCommandCollect
)

// IVRCommand is one instruction to the session. Only the fields matching
// Kind are set. A Play may carry Announce, media the session plays before
// Prompt in the same playback (ivr-caller-feedback D1).
type IVRCommand struct {
	Kind     IVRCommandKind
	Announce string
	Prompt   string
	Timeout  time.Duration
	Target   IVRTarget
	Reason   string
	Digits   string
}

// IVRTarget is a route target, opaque to telephony-core: pbx-core's
// destination kind and reference, handed back to IVRFlow.Resolve.
type IVRTarget struct {
	Kind string
	Ref  string
}

// IVRResolution is a resolved route target: exactly one of a destination
// to ring, a flow to enter, a queue the caller has joined, or a refusal.
type IVRResolution struct {
	Destination *IVRDestination
	Flow        IVRFlow
	// Queue, when set, is the queue entry pbx-core created for the call
	// (pbx-queues design D4 item 1): the session holds the caller in it.
	Queue *IVRQueueJoin
	// Voicemail, when set, hands the caller to telephony's voicemail
	// session runner (pbx-voicemail design D3, D6).
	Voicemail VoicemailSession
	// Refused, when set, is the stated reason the target was refused at
	// call time: an external number the placement path screened out
	// (pbx-ivr-flow-graph D9). The session dials nothing and ends the call
	// with this reason, a short snake_case code.
	Refused string
	// Busy, with Refused, refuses busy (a full queue with no full
	// destination, pbx-queues design D6): SIP 486 before the caller is
	// answered; after, a busy tone and then the hang-up with Refused.
	Busy bool
}

// IVRDestination is where a resolved route target sends the caller.
type IVRDestination struct {
	EndpointURI string
	ExtensionID *shareddomain.ExtensionID
	PrincipalID *shareddomain.PrincipalID
	// NoAnswer and RingSeconds carry an extension's no-answer fallback
	// through IVR routing (pbx-voicemail design D3).
	NoAnswer    *IVRTarget
	RingSeconds int
}

// ContinueCause explains why a ringing destination leg did not answer
// before telephony called InboundRouter.Continue (pbx-voicemail design D3).
type ContinueCause string

// Supported no-answer continuation causes.
const (
	ContinueCauseNoAnswer    ContinueCause = "no_answer"
	ContinueCauseBusy        ContinueCause = "busy"
	ContinueCauseUnreachable ContinueCause = "unreachable"
)

// ContinueRequest asks the inbound router what follows an unanswered
// destination leg (timeout, SIP 486 busy, or 480/unregistered;
// pbx-voicemail design D3).
type ContinueRequest struct {
	TenantID     shareddomain.TenantID
	CallID       shareddomain.CallID
	CallerNumber string
	CallerName   string
	Target       IVRTarget
	Cause        ContinueCause
}

// InboundRouter is telephony-core's outbound port for resolving arriving
// calls, owned by telephony and implemented by pbx-core (LLD-03 §4.2).
// The composition root wires the implementation; telephony ships and
// runs with NoInboundRouter.
type InboundRouter interface {
	ResolveInbound(ctx context.Context, req InboundRequest) (InboundDecision, error)
	// Continue resolves a no-answer fallback target once a ringing leg ends
	// without answer (pbx-voicemail design D3, narrowed from LLD-03 §3.5.1).
	Continue(ctx context.Context, req ContinueRequest) (IVRResolution, error)
}

// InboundAttributor is telephony-core's outbound port for attributing a
// carrier call that arrived on a shared, tenantless ingress (D-77): from
// the channel's transport source address and the dialled number, pbx-core
// says which tenant the call belongs to and which trunk it arrived on.
// The composition root wires it; without one, nothing is attributed and
// tenantless channels are refused as before.
type InboundAttributor interface {
	Attribute(ctx context.Context, req AttributionRequest) (Attribution, error)
}

// AttributionRequest is what the engine knows of an arriving channel that
// no endpoint configuration names a tenant for.
type AttributionRequest struct {
	SourceEndpoint string
	// SourceAddress is the transport's remote address ("ip:port" or
	// "[ip]:port"), never anything the caller sent in a header.
	SourceAddress string
	Dialled       string
}

// Attribution is the attributor's answer. Applies is false when the
// endpoint is not the ingress: its own configuration names the tenant.
// Refused is true when no trunk, or more than one, matches.
type Attribution struct {
	Applies  bool
	Refused  bool
	TenantID shareddomain.TenantID
	// SourceEndpoint is the attributed trunk's own endpoint, so the
	// router treats the call exactly as one that arrived on it.
	SourceEndpoint string
}

// NoInboundRouter is telephony-core's default router: every arriving
// call is refused as not found. It is what lets telephony run with no
// pbx-core in the binary (LLD-03 DoD 15) — the walking skeleton and the
// licence-transition suites run against exactly this.
type NoInboundRouter struct{}

// ResolveInbound refuses every arriving call as not found.
func (NoInboundRouter) ResolveInbound(_ context.Context, _ InboundRequest) (InboundDecision, error) {
	return InboundDecision{Refuse: RefusalNotFound}, nil
}

// Continue refuses every no-answer continuation when no pbx router is wired.
func (NoInboundRouter) Continue(_ context.Context, _ ContinueRequest) (IVRResolution, error) {
	return IVRResolution{Refused: "no_answer"}, nil
}

// TenantCallLimit is the live-call cap a self-signed-up trial puts on
// its tenant (self-signup-google design D6). telephony-core owns this
// port and the composition root satisfies it from identity, so this
// context never imports identity or reads its tables.
//
// Zero means no cap, and nothing changes for that tenant. An error fails
// the call setup closed. The cap is read in its own short transaction,
// not under the caller's lock: a conversion only removes the cap, so the
// worst a race does is refuse one setup by the cap just lifted.
type TenantCallLimit interface {
	MaxConcurrentCalls(ctx context.Context, tenantID shareddomain.TenantID) (int, error)
}

// ReasonTenantLimit is the termination reason of a call refused because
// its tenant has as many calls in progress as its trial allows
// (self-signup-google design D6). It is a capacity refusal: no channel is
// reserved and the engine is never contacted.
const ReasonTenantLimit = "tenant_limit"

// ReasonTenantLimitUnchecked is the termination reason of a call refused
// because its tenant's live-call cap could not be checked: the cap fails
// closed.
const ReasonTenantLimitUnchecked = "tenant_limit_unchecked"

// CallAdmissions admits a call under its tenant's live-call cap. The call
// row already exists. In one transaction holding a per-tenant lock, it
// counts the tenant's calls admitted so far and not yet terminated; under
// limit, it marks this call admitted and reports true, so the next setup
// counts it. Only admissions of the current process run count, so a
// restart frees the slots of calls it could not close. ReleaseAdmission
// gives a slot back when setup fails after admission. telephony-core's
// postgres store implements it.
type CallAdmissions interface {
	AdmitUnderLimit(ctx context.Context, tenantID shareddomain.TenantID, callID shareddomain.CallID, limit int) (bool, error)
	ReleaseAdmission(ctx context.Context, tenantID shareddomain.TenantID, callID shareddomain.CallID) error
}

// NoTenantCallLimit is the default: no tenant has a live-call cap. It is
// what telephony's own suites run against.
type NoTenantCallLimit struct{}

// MaxConcurrentCalls reports no cap.
func (NoTenantCallLimit) MaxConcurrentCalls(_ context.Context, _ shareddomain.TenantID) (int, error) {
	return 0, nil
}

// BridgeID identifies an Asterisk bridge, ACL-internal only.
type BridgeID string

// SnoopRequest configures an audio snoop channel (ai-pipeline, not used
// in this change — see MediaGateway.StartSnoop).
type SnoopRequest struct {
	Direction string
}

// SnoopRef identifies a snoop channel, ACL-internal only.
type SnoopRef string

// OriginateRequest carries what the ACL needs to place one leg.
type OriginateRequest struct {
	EndpointURI string
	CallerID    string
	ChannelID   string
	Variables   map[string]string
	// TimeoutSeconds bounds how long Asterisk alerts before giving up
	// (PRD §11.1 Presenting; docs/hld/03-domain-model.md §2.1). Zero
	// means Asterisk's own default.
	TimeoutSeconds int
}

// MediaGateway is telephony-core's outbound port onto the media engine,
// today implemented by the Asterisk ACL — exactly
// docs/hld/04-bounded-contexts.md §1's interface. StartSnoop is
// declared but not implemented in this change (returns an error);
// ai-pipeline (LLD-10) is its first caller.
//
// Engine capability contract (DECISIONS D-41): this interface is written
// in domain capabilities, never engine verbs, so a future engine can
// implement it without reshaping. Any implementation must additionally
// satisfy all four clauses, verified by the mediatest conformance suite
// (api/internal/telephony/mediatest):
//
//  1. Caller-supplied correlation: Originate must accept an
//     orchestrator-chosen identifier (OriginateRequest.ChannelID plus
//     Variables) and return it on every subsequent event for that leg.
//     Matching by dialled-number-plus-timestamp is forbidden (D-19) —
//     an engine without token support fails the contract at review.
//  2. Fixed event vocabulary: the engine translates its native events
//     into ParticipantAnswered/ParticipantLeft-shaped signals inside its
//     own acl/<engine> package. New event kinds are never added here to
//     suit an engine.
//  3. Metering from events alone: per-second per-participant usage and
//     CDR-grade detail must be derivable from answer/hangup/transfer
//     events. An engine that cannot report these cannot bill.
//  4. Degraded paths per primitive: anything the engine cannot do
//     (e.g. no audio tap) degrades by configuration — never by
//     orchestrator branching. See the capability checklist in
//     docs/hld/01-architecture.md §2.
type MediaGateway interface {
	Originate(ctx context.Context, req OriginateRequest) (ChannelRef, error)
	CreateBridge(ctx context.Context, bridgeType string) (BridgeID, error)
	AddChannelToBridge(ctx context.Context, bridgeID BridgeID, channelRef ChannelRef) error
	DestroyBridge(ctx context.Context, bridgeID BridgeID) error
	// StartPlayback starts media and returns the engine playback id, so an
	// IVR can stop a prompt the moment a digit arrives. Several media are
	// one playback, played in order under one id.
	StartPlayback(ctx context.Context, channelRef ChannelRef, mediaURIs ...string) (string, error)
	StopPlayback(ctx context.Context, channelRef ChannelRef, playbackID string) error
	StartSnoop(ctx context.Context, channelRef ChannelRef, snoopReq SnoopRequest) (SnoopRef, error)
	DestroyChannel(ctx context.Context, channelRef ChannelRef) error
	// RingChannel sends ringing (SIP 180) on an arriving channel the
	// platform did not originate, while the destination leg is set up.
	RingChannel(ctx context.Context, channelRef ChannelRef) error
	// AnswerChannel answers an arriving channel, connecting its audio.
	AnswerChannel(ctx context.Context, channelRef ChannelRef) error
	// RejectChannel refuses an arriving channel at the SIP edge with
	// the standard response for cause (PRD §12.4): NotFound → 404,
	// Unavailable → 503, Forbidden → 403. Never silence.
	RejectChannel(ctx context.Context, channelRef ChannelRef, cause RefusalCause) error

	// Queue media (pbx-queues design D4 item 5).

	// CreateBridgeWithID creates a bridge under a caller-chosen id (a
	// queue's holding bridge atsa-q-<entry>), so it is found by name.
	CreateBridgeWithID(ctx context.Context, bridgeID BridgeID, bridgeType string) error
	// RemoveChannelFromBridge takes a channel out of a bridge, before it
	// moves into another one.
	RemoveChannelFromBridge(ctx context.Context, bridgeID BridgeID, channelRef ChannelRef) error
	// StartBridgeMOH plays music on hold to a bridge; an empty class is
	// the engine's default.
	StartBridgeMOH(ctx context.Context, bridgeID BridgeID, class string) error
	// StopBridgeMOH stops a bridge's music on hold.
	StopBridgeMOH(ctx context.Context, bridgeID BridgeID) error
	// OriginateWithID places a leg under the request's explicit ChannelID,
	// which is required. A channel that already has that id is refused
	// with ErrOfferExists (SPIKE-Q3), so a repeated offer never rings
	// twice.
	OriginateWithID(ctx context.Context, req OriginateRequest) (ChannelRef, error)
	// SetChannelVariable sets a variable on a live channel (a queued
	// caller's ATSA_QUEUE_ENTRY, LLD-01 §23.1), so the channel describes
	// itself after a restart.
	SetChannelVariable(ctx context.Context, channelRef ChannelRef, name, value string) error
	// StartRecording begins recording channelRef into the engine spool
	// (pbx-voicemail design D4, ARI POST /channels/{id}/record).
	StartRecording(ctx context.Context, channelRef ChannelRef, req RecordRequest) error
}

// CallStore is telephony-core's outbound persistence port.
type CallStore interface {
	// SaveCall persists call and enqueues events to the transactional
	// outbox in the SAME database transaction (docs/hld/01-architecture.md
	// §3.2) — this is what "transactional outbox" means: the domain
	// write and the outbox write commit or roll back together. The
	// outbox worker (a separate background component behind
	// EventPublisher below, not CallService) publishes queued events to
	// NATS asynchronously afterward.
	SaveCall(ctx context.Context, call *domain.Call, events []event.DomainEvent) error
	GetCall(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.CallID) (*domain.Call, error)
	AddChannelHistory(ctx context.Context, tenantID shareddomain.TenantID, participantID shareddomain.ParticipantID, channelRef ChannelRef, bridgeID BridgeID, eventType string) error
	RecordUsageTicks(ctx context.Context, ticks []domain.UsageTick) error
}

// CapacityVerdict is LicenseManager's answer to a capacity check.
type CapacityVerdict struct {
	Permitted bool
	Reason    string
}

// LicenseManager is the capacity port telephony-core consumes. It is
// the CONSUMER's narrow view — the two methods this context actually
// calls — not the provider's full contract, which lives in
// licensing/ports and has four (LLD-08 §3.1). Keeping them separate is
// what stops licensing importing telephony/ports for CapacityVerdict,
// which HLD 04 §10.1 denies; cmd/atsap-api adapts between the two.
//
// # Why this interface changed, and why that was allowed
//
// LLD-08 §1 originally forbade ANY edit under internal/telephony/. That
// tripwire fired during licensing-capacity-grace, for a reason no
// document anticipated: ReleaseCapacity had zero occurrences in the
// codebase. It was named in HLD 04 §4 and in licensing's port, but this
// interface declared only ValidateCapacity and nothing anywhere
// released. LLD-01 built the half of the seam its always-permit stub
// needed, and a real counter against that code produces a number that
// only rises — until every call in the installation is refused and none
// is ever dropped to correct it.
//
// The two ways to avoid touching telephony-core are both forbidden by
// HLD 04 §10.1, which gives licensing "may depend on: nothing":
// subscribing to call-lifecycle events, or reading telephony-core's
// tables. Shipping a counter without release is a defect, not a
// limitation.
//
// So the rule was narrowed rather than waived: telephony-core may gain
// port methods it owns and their call sites, and nothing else. The seam's
// direction is untouched — this context still calls a port it owns and
// still never imports licensing, which is what the tripwire actually
// existed to protect.
type LicenseManager interface {
	// ValidateCapacity reserves a channel for callID.
	//
	// callID is the second half of the same correction. A reservation
	// keyed by call is what lets ReleaseCapacity be idempotent instead
	// of a blind decrement (D-58), and the failure direction is why it
	// matters: a decrement running twice UNDER-counts, so the
	// installation permits calls it should refuse. That is licence
	// leakage no test notices, because everything continues to work,
	// and nothing surfaces until a partner is running more channels
	// than they bought.
	ValidateCapacity(ctx context.Context, tenantID shareddomain.TenantID, callID string, requestedChannels int) (CapacityVerdict, error)

	// ReleaseCapacity returns callID's reservation.
	//
	// Idempotent by contract: releasing a call that holds nothing —
	// because it was refused at Screening, because it already released,
	// or because a second termination signal arrived — is a no-op and
	// not an error. Implementations must not rely on the caller
	// releasing exactly once.
	ReleaseCapacity(ctx context.Context, callID string) error
}

// ComplianceVerdict is ComplianceEngine's answer to a compliance check.
type ComplianceVerdict struct {
	Permitted bool
	Reason    string
}

// ComplianceEngine is the Screening-state compliance port. This change
// wires it to an always-permit stub (application/stub_compliance.go);
// a later change replaces the adapter behind this same interface.
type ComplianceEngine interface {
	Evaluate(ctx context.Context, tenantID shareddomain.TenantID, destNumber string) (ComplianceVerdict, error)
}

// CorrelationRegistrar is the narrow slice of the ACL's correlation
// registry the application layer needs when originating a participant:
// registering which Asterisk channel now backs it (D-19). Satisfied by
// *acl.CorrelationRegistry, wired in by the composition root (cmd/) —
// application depends on this port, never on the acl package itself
// (docs/hld/01-architecture.md §1.2).
type CorrelationRegistrar interface {
	RegisterCorrelation(channelID, tenantID, callID, participantID string)
}

// Publishing events to NATS is not a telephony-core port: CallService
// only ever calls CallStore.SaveCall, which enqueues events to the
// outbox transactionally (see CallStore's doc comment above). The
// worker that reads the outbox and publishes to NATS asynchronously is
// generic infrastructure serving every future bounded context's outbox
// rows alike, not telephony-specific — so OutboxPublisher lives in
// internal/shared/ports (D-57) and OutboxWorker in internal/postgres,
// neither of them here.

// CallFilter narrows a call listing. Zero values mean "any".
type CallFilter struct {
	State     domain.CallState
	Direction domain.Direction
	From, To  time.Time // started_at in [From, To); zero = unbounded
	// Participant, when set, keeps only calls in which this principal is
	// a participant (call_participants.principal_id). The query service
	// sets it from the caller's identity (calls-role-scoping D2); no wire
	// field reaches it.
	Participant *shareddomain.PrincipalID
}

// ErrCallNotFound is the one answer for a call the caller may not read:
// it does not exist, belongs to another tenant (RLS returns no row), or —
// for a caller narrowed by the D-88 role rule — they were not on it
// (calls-role-scoping design D3).
var ErrCallNotFound = errors.New("call not found")

// CallSummary is one row of a call listing: platform fields only. It has
// no participant, channel, bridge or endpoint field, so no engine
// identifier can be listed (console-apis-phase-a design D5).
type CallSummary struct {
	ID                shareddomain.CallID
	Direction         domain.Direction
	State             domain.CallState
	SourceNumber      string
	DestNumber        string
	StartedAt         time.Time
	AnsweredAt        *time.Time
	EndedAt           *time.Time
	TerminationReason string
}

// CallLister reads a tenant's calls for the call-history screen. Separate
// from CallStore, which the call path depends on: a read-only listing has
// no business widening the interface call setup is written against.
type CallLister interface {
	ListCalls(ctx context.Context, tenantID shareddomain.TenantID, filter CallFilter, limit, offset int) ([]CallSummary, error)
}
