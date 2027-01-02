// Package ports defines pbx-core's hexagonal port interfaces: the
// inbound ConfigService the console and partners drive, plus the
// outbound storage and projection ports its implementation needs. This
// package has no implementation — application implements the inbound
// port, postgres and acl/asterisk implement the outbound ones, and
// neither domain nor application depends on a concrete adapter
// (docs/hld/01-architecture.md §1.2).
package ports

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	shareddomain "atsap-api/internal/shared/domain"
)

// Errors every implementation reports in common, so callers branch on
// cause rather than on message text.
//
// ErrNotFound is deliberately what a caller gets for an extension in
// another tenant as well as for one that exists nowhere. Distinguishing
// them would confirm the existence of another tenant's resource, which
// is reconnaissance (INV-10).
var (
	ErrNotFound     = errors.New("not found")
	ErrNumberTaken  = errors.New("extension number already exists in this tenant")
	ErrInvalidInput = errors.New("invalid input")

	// ErrEntitlementExceeded is the installation lacking the licence to
	// create another extension, as distinct from the caller lacking the
	// permission. Never folded into a permission error, for the reason
	// identity gives for its own (LLD-02 §4a.1, AC-06.14).
	ErrEntitlementExceeded = errors.New("licence entitlement exceeded")

	// ErrNotLicensed is an installation with no licence applied: nothing
	// is provisioned before activation (D-72). The cap port reports it,
	// so this context still never reads the licence itself.
	ErrNotLicensed = errors.New("no licence is applied")

	// ErrTrunkCapacity is every trunk selected for a destination being at
	// its channel limit (pbx-core/trunk-routing). A precondition, not a
	// fault: the call may succeed once a channel frees.
	ErrTrunkCapacity = errors.New("no selected trunk has a free channel")

	// ErrCallerNotRegistered is a place-call from an extension with no
	// registered device: there is nothing to ring, so nothing is set up.
	ErrCallerNotRegistered = errors.New("extension has no registered device")

	// ErrCallRefused is a call telephony-core's Screening refused —
	// licensed capacity or compliance. Wrapped with the refusal reason.
	ErrCallRefused = errors.New("call refused")
	// ErrOutboundForbidden is a destination class the caller's extension
	// does not hold (LLD-03 §10.2). Emergency calls never reach it.
	ErrOutboundForbidden = errors.New("outbound destination class is not permitted for this extension")
	// ErrOutboundBlocked is a destination matching a tenant's blocked
	// prefix (D-85). Emergency never reaches it.
	ErrOutboundBlocked = errors.New("outbound destination is blocked for this tenant")
	// ErrOutboundSuspended is a tenant whose outbound calling was
	// suspended after a fraud pattern (AC-08.2), or manually.
	ErrOutboundSuspended = errors.New("outbound calling is suspended for this tenant")
	// ErrSpendCapReached is a tenant's daily or monthly spend cap.
	ErrSpendCapReached = errors.New("outbound spend cap reached")
	// ErrTrialOutboundNotApproved is a trunk-bound call of a trial whose
	// outbound calling is not approved yet, to an international number or
	// over paid routes only (self-signup-google design D5). Internal and
	// emergency calls never reach it.
	ErrTrialOutboundNotApproved = errors.New("outbound calls need approval during the trial")
	// ErrTrialTrunkNotApproved is a carrier trunk created by a trial whose
	// outbound calling is not approved yet (self-signup-google design D5).
	ErrTrialTrunkNotApproved = errors.New("carrier trunks need approval during the trial")

	// ErrInboundNumberTaken is a number already used in the tenant by a
	// flow or an inbound number, reported as a *NumberTakenError.
	ErrInboundNumberTaken = errors.New("inbound number already assigned in this tenant")

	// ErrEmergencyNumberProtected is deleting (or removing the
	// emergency status of) 112 or a catalogue number for the tenant's
	// country: the floor no tenant can configure away (design D6).
	ErrEmergencyNumberProtected = errors.New("emergency number is built-in and cannot be removed")

	// ErrExtensionInUse is deleting an extension an active flow revision
	// still routes to (pbx-ivr-flow-graph design D7), or a queue's
	// destination names (pbx-queues D3). It is reported as an
	// *ExtensionInUseError naming the flows and queues.
	ErrExtensionInUse = errors.New("extension is in use")

	// ErrMailboxInUse is deleting an extension whose voicemail mailbox an
	// active flow revision or queue destination still names (pbx-voicemail
	// design D3). Reported as a *MailboxInUseError naming the flows and queues.
	ErrMailboxInUse = errors.New("mailbox is in use")

	// ErrFlowInUse is deleting a flow another flow's active revision still
	// enters (design D7), or a queue's destination names (pbx-queues D3),
	// reported as a *FlowInUseError.
	ErrFlowInUse = errors.New("flow is in use")

	// ErrScheduleInUse is deleting a schedule an active revision still
	// branches on (design D7), reported as a *ScheduleInUseError.
	ErrScheduleInUse = errors.New("schedule is used by an active flow")

	// ErrAgentExtensionTaken is a login at an extension that already serves
	// another logged-in agent (LLD-03 §3.1.1 item 2).
	ErrAgentExtensionTaken = errors.New("extension serves another logged-in agent")

	// ErrAgentStale is a write against an agent row whose version moved
	// since it was read ("The agent's state changed; refresh").
	ErrAgentStale = errors.New("agent state changed")

	// ErrReasonDigitsTaken is a reason code whose phone digits another
	// code of the tenant already uses.
	ErrReasonDigitsTaken = errors.New("reason code digits already used")

	// ErrReasonDefaultConflict is two concurrent moves of the tenant's
	// default reason code; the loser's transaction is aborted, so the
	// caller retries the whole move in a fresh one.
	ErrReasonDefaultConflict = errors.New("reason code default moved concurrently")
)

// NumberHolder is what already holds a refused number in the caller's
// tenant (flow-number-refusal design D1). Its value travels on the wire as
// NumberTaken.used_by_kind.
type NumberHolder string

const (
	// NumberHeldByFlow is a call flow on the number.
	NumberHeldByFlow NumberHolder = "flow"
	// NumberHeldByInboundNumber is a direct inbound number (DID).
	NumberHeldByInboundNumber NumberHolder = "inbound_number"
)

// NumberTakenError refuses a flow or inbound number on a number already
// used in the caller's own tenant (read under RLS, so never another
// tenant's), naming the normalised number and what holds it. It satisfies
// errors.Is(err, ErrInboundNumberTaken).
type NumberTakenError struct {
	Number string
	UsedBy NumberHolder
}

func (e *NumberTakenError) Error() string {
	return fmt.Sprintf("%v: %q is used by a %s", ErrInboundNumberTaken, e.Number, e.UsedBy)
}

// Unwrap lets callers branch on ErrInboundNumberTaken.
func (e *NumberTakenError) Unwrap() error { return ErrInboundNumberTaken }

// ExtensionInUseError refuses an extension delete, naming the flows (of
// the caller's own tenant, read under RLS) whose active revision routes to
// it and the queues whose overflow, no-agents or full destination is it,
// each sorted by name.
type ExtensionInUseError struct {
	Flows  []string
	Queues []string
}

func (e *ExtensionInUseError) Error() string {
	return fmt.Sprintf("%v: flows [%s], queues [%s]", ErrExtensionInUse, strings.Join(e.Flows, ", "), strings.Join(e.Queues, ", "))
}

// Unwrap lets callers branch on ErrExtensionInUse.
func (e *ExtensionInUseError) Unwrap() error { return ErrExtensionInUse }

// MailboxInUseError refuses an extension delete while active flow revisions
// or queues still route to the extension's mailbox (pbx-voicemail design D3).
type MailboxInUseError struct {
	Flows  []string
	Queues []string
}

func (e *MailboxInUseError) Error() string {
	return fmt.Sprintf("%v: flows [%s], queues [%s]", ErrMailboxInUse, strings.Join(e.Flows, ", "), strings.Join(e.Queues, ", "))
}

// Unwrap lets callers branch on ErrMailboxInUse.
func (e *MailboxInUseError) Unwrap() error { return ErrMailboxInUse }

// FlowInUseError refuses a flow delete, naming the other flows (of the
// caller's own tenant) whose active revision enters it and the queues
// whose overflow, no-agents or full destination is it, each sorted.
type FlowInUseError struct {
	Flows  []string
	Queues []string
}

func (e *FlowInUseError) Error() string {
	return fmt.Sprintf("%v: flows [%s], queues [%s]", ErrFlowInUse, strings.Join(e.Flows, ", "), strings.Join(e.Queues, ", "))
}

// Unwrap lets callers branch on ErrFlowInUse.
func (e *FlowInUseError) Unwrap() error { return ErrFlowInUse }

// ScheduleInUseError refuses a schedule delete, naming the flows (of the
// caller's own tenant) whose active revision branches on it, sorted.
type ScheduleInUseError struct {
	Flows []string
}

func (e *ScheduleInUseError) Error() string {
	return fmt.Sprintf("%v: %s", ErrScheduleInUse, strings.Join(e.Flows, ", "))
}

// Unwrap lets callers branch on ErrScheduleInUse.
func (e *ScheduleInUseError) Unwrap() error { return ErrScheduleInUse }

// ExtensionCap supplies the installation's extension cap — the mirror of
// identity's TenantCap (D-51, license-provisioning-enforcement design
// D1).
//
// pbx-core owns this port and the composition root satisfies it, so the
// cap is handed in and pbx-core never imports licensing. It carries a
// number and nothing else: no edition, no capability flags, which keeps
// the commercial catalogue out of a telephony context (design D3).
//
// Zero means unlimited. An error fails creation closed.
type ExtensionCap interface {
	MaxExtensions(ctx context.Context) (int, error)
}

// ExtensionCapFunc adapts a function to ExtensionCap.
type ExtensionCapFunc func(ctx context.Context) (int, error)

// MaxExtensions calls f.
func (f ExtensionCapFunc) MaxExtensions(ctx context.Context) (int, error) { return f(ctx) }

// TrialLimits is what a self-signed-up tenant's trial allows pbx-core to
// enforce (self-signup-google design D5). A tenant without a trial has
// the zero caps and OutboundApproved true.
type TrialLimits struct {
	// Trial is true while the tenant's trial is not converted.
	Trial bool
	// MaxExtensions is the trial's extension cap; 0 means none.
	MaxExtensions int
	// OutboundApproved is false only for a trial whose outbound calls a
	// platform administrator has not approved yet.
	OutboundApproved bool
}

// TrialExtensionLimitError is the refusal of an extension the tenant's
// trial does not allow (self-signup-google design D5). It is an
// entitlement refusal: errors.Is(err, ErrEntitlementExceeded) holds, so
// every caller that handles the licence cap handles this too, and the
// RPC layer names the limit ("Your trial allows N extensions").
type TrialExtensionLimitError struct {
	Max int
}

func (e *TrialExtensionLimitError) Error() string {
	return fmt.Sprintf("trial extension cap %d reached", e.Max)
}

// Unwrap makes the refusal an ErrEntitlementExceeded.
func (e *TrialExtensionLimitError) Unwrap() error { return ErrEntitlementExceeded }

// TrialLimitsReader reads a tenant's trial limits inside the caller's
// tenant transaction, holding a lock that orders a concurrent conversion
// or approval after it. pbx-core owns this port; the composition root
// satisfies it from identity, so pbx-core never reads identity's tables.
// An error fails the guarded action closed.
type TrialLimitsReader interface {
	TrialLimits(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID) (TrialLimits, error)
}

// CreateExtensionCommand is what a caller supplies to create an
// extension. It carries no credential fields: the platform generates
// both the auth username and the secret, and a caller-supplied value is
// refused rather than honoured (LLD-03 §10.3).
type CreateExtensionCommand struct {
	TenantID    shareddomain.TenantID
	Number      string
	DisplayName string
	DeviceType  domain.DeviceType
	// Outbound is empty when omitted; the application supplies NATIONAL.
	Outbound domain.OutboundClass
}

// UpdateExtensionCommand changes the mutable fields of an extension.
// Number is immutable: changing it would silently orphan every device
// provisioned against it, so a renumber is a delete plus a create, made
// visible to the operator.
type UpdateExtensionCommand struct {
	TenantID    shareddomain.TenantID
	ID          shareddomain.ExtensionID
	DisplayName string
	DeviceType  domain.DeviceType
	Outbound    domain.OutboundClass
}

// ExtensionView is what a caller sees. It carries no SecretDigest and no
// engine identifier — deliberately a different type from
// domain.Extension so that neither can be returned by accident
// (PRD principle 4, LLD-03 §7.1).
type ExtensionView struct {
	ID           shareddomain.ExtensionID
	Number       string
	DisplayName  string
	AuthUsername string
	DeviceType   domain.DeviceType
	Outbound     domain.OutboundClass
	Registration domain.RegistrationStatus
	// Assignment is the owning membership, when there is one (D-65).
	AssignedPrincipalID    shareddomain.PrincipalID
	AssignedPrincipalName  string
	AssignedPrincipalEmail string
}

// AssignExtensionCommand names the extension and the membership that owns
// it.
type AssignExtensionCommand struct {
	TenantID    shareddomain.TenantID
	ExtensionID shareddomain.ExtensionID
	PrincipalID shareddomain.PrincipalID
}

// AssignmentStore persists extension ownership (D-65).
type AssignmentStore interface {
	Get(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, extensionID shareddomain.ExtensionID) (domain.ExtensionAssignment, error)
	Put(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, a domain.ExtensionAssignment) error
	Delete(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, extensionID shareddomain.ExtensionID) error
	// List returns assignments for a page's extensions, keyed by extension.
	List(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, extensionIDs []shareddomain.ExtensionID) (map[shareddomain.ExtensionID]domain.ExtensionAssignment, error)
	// ListByPrincipal returns the extensions one member owns, oldest
	// assignment first (an agent's login extensions, pbx-queues D1).
	ListByPrincipal(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID) ([]domain.ExtensionAssignment, error)
}

// CreatedExtension is the create/regenerate result. Secret is the
// generated plaintext, returned exactly once and never retrievable
// afterwards — the same contract IssueApiKey uses. Never log it, never
// audit it, never persist it.
type CreatedExtension struct {
	Extension ExtensionView
	Secret    string
}

// Page bounds a listing.
type Page struct {
	Limit  int
	Offset int
}

// CreateTrunkCommand is what a caller supplies to connect a carrier.
//
// AuthUsername and Secret are both optional: neither means an
// IP-authenticated carrier, a secret without a username is refused
// (design D7). There is deliberately no health field — health is
// observed, never configured.
type CreateTrunkCommand struct {
	TenantID     shareddomain.TenantID
	Name         string
	Host         string
	Port         int
	AuthUsername string
	// Secret is the carrier password. It is used once, for projection, and
	// is never returned, logged or audited. Never log this struct.
	Secret       string
	ChannelLimit int
	Priority     int
	// InboundAddresses are the carrier's signalling addresses and ranges
	// as entered (D-76); the domain parses and checks them.
	InboundAddresses []string
}

// UpdateTrunkCommand replaces a trunk's configuration.
//
// An empty Secret keeps the stored one; a non-empty Secret replaces it.
// An empty AuthUsername turns the trunk into an IP-authenticated carrier
// and drops any stored secret with it, since a secret without a
// username cannot be presented. Health is not updatable.
type UpdateTrunkCommand struct {
	TenantID     shareddomain.TenantID
	ID           shareddomain.TrunkID
	Name         string
	Host         string
	Port         int
	AuthUsername string
	Secret       string
	ChannelLimit int
	Priority     int
	// InboundAddresses replaces the trunk's list: none supplied means none.
	InboundAddresses []string
}

// TrunkView is what a caller sees: never the secret, never an engine
// identifier. HasSecret says whether one is stored, which is all a
// console needs to render a password field as set.
type TrunkView struct {
	ID           shareddomain.TrunkID
	Name         string
	Host         string
	Port         int
	AuthUsername string
	HasSecret    bool
	ChannelLimit int
	Priority     int
	Health       domain.TrunkHealth
	// HealthReason and HealthObservedAt say why and when; empty and nil
	// until the trunk is first observed.
	HealthReason     domain.HealthReason
	HealthObservedAt *time.Time
	// InboundAddresses are the carrier's signalling addresses and ranges,
	// a single address without its prefix length.
	InboundAddresses []string
}

// CarrierCheck is one check of a carrier: what it found, and for an
// answer its final SIP status and round trip (pbx-trunk-health-probing).
type CarrierCheck struct {
	Outcome domain.ProbeOutcome
	Status  int
	RTT     time.Duration
	// Resolved is whether the host gave addresses: always for an IP host,
	// and for a name that resolved, whatever the carrier then answered.
	// Addresses are every address it gave (A and AAAA), not only the one
	// checked: the carrier is recognised by all of them (D-75).
	Resolved  bool
	Addresses []netip.Addr
}

// CarrierProbe checks the carrier at host:port. It never fails: every
// failure is an outcome to record.
type CarrierProbe interface {
	Probe(ctx context.Context, host string, port int) CarrierCheck
}

// TrunkChecker checks one trunk's carrier now, in the background — after
// a trunk is created or its address changes — and records the result.
type TrunkChecker interface {
	CheckTrunk(tenantID shareddomain.TenantID, trunkID shareddomain.TrunkID)
}

// CreateRouteCommand is what a caller supplies to add an outbound route.
type CreateRouteCommand struct {
	TenantID      shareddomain.TenantID
	PrefixPattern string
	TrunkID       shareddomain.TrunkID
	CostPerMinute int64
	Priority      int
}

// RouteView is what a caller sees of a route.
type RouteView struct {
	ID            shareddomain.RouteID
	PrefixPattern string
	TrunkID       shareddomain.TrunkID
	CostPerMinute int64
	Priority      int
}

// PlaceCallCommand places a call from one of the tenant's extensions to a
// destination as dialled. It carries nothing engine-shaped and nothing
// that could request a Screening bypass: whether a call is an emergency
// is decided by the dial plan alone (INV-01, LLD-03 §10.1).
type PlaceCallCommand struct {
	TenantID    shareddomain.TenantID
	ExtensionID shareddomain.ExtensionID
	Destination string
}

// PlacedCall is PlaceCall's result.
type PlacedCall struct {
	CallID shareddomain.CallID
}

// SipRegistrar is the installation's public SIP registrar address: where
// devices register (pbx-sip-registrar-settings). Configured is false when
// the installer has not named a public host; the other fields are then
// empty rather than guessed.
type SipRegistrar struct {
	Configured bool
	Host       string
	Port       int
	Transport  string
	// WebRTCURL is the installation's WebRTC signalling endpoint (ws:// or
	// wss://), empty when not configured. Public configuration, never a
	// secret (D-81).
	WebRTCURL string
	// ICEServers are the STUN/TURN servers a browser uses for media
	// (D-84). The credential is deliberately readable by the signed-in
	// tenant so its browser can allocate a relay; it is not an engine or
	// platform secret.
	ICEServers []ICEServer
}

// Spend is a tenant's rated outbound spend for a day and month (micros).
type Spend struct {
	DayMicros   int64
	MonthMicros int64
}

// FlowView is one IVR flow with its active revision. Graph is the
// revision as a v2 graph (design D5); Config is its v1 form, set only for
// a revision stored with v1 columns: a v1 row, or a revision published
// from a deprecated v1 request (deprecated on the wire).
type FlowView struct {
	ID            shareddomain.FlowID
	Number        string
	Name          string
	ActiveVersion int
	Config        domain.FlowConfig
	Graph         domain.FlowGraph
}

// FlowVersionView is one published revision, with its v2 graph (design D5).
type FlowVersionView struct {
	Version     int
	Config      domain.FlowConfig
	Graph       domain.FlowGraph
	PublishedAt time.Time
	PublishedBy shareddomain.PrincipalID
}

// CreateFlowCommand supplies the first published revision: Graph when
// the request carried one (even an empty one, which the graph rules
// refuse), or when Graph is nil, the v1 Config converted to its graph
// (design D5). A set Config (the request was v1) is stored alongside the
// graph so it round-trips.
type CreateFlowCommand struct {
	TenantID shareddomain.TenantID
	Number   string
	Name     string
	Config   domain.FlowConfig
	Graph    *domain.FlowGraph
}

// FlowStore persists IVR flows, revisions and holidays.
type FlowStore interface {
	Create(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, flow domain.Flow, v domain.FlowVersion) error
	Get(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID) (domain.Flow, domain.FlowVersion, error)
	// GetForUpdate and GetForKeyShare read like Get and lock the flow's row
	// until tx ends: a delete takes the exclusive lock before its in-use
	// check, publish validation the key-share lock on every flow a revision
	// enters, so the two serialize (design D7).
	GetForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID) (domain.Flow, domain.FlowVersion, error)
	GetForKeyShare(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID) (domain.Flow, domain.FlowVersion, error)
	FindByNumber(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, number string) (domain.Flow, domain.FlowVersion, error)
	// LockNumber holds a transaction-scoped advisory lock on the tenant's
	// number until tx ends. Flow and inbound-number creation take it before
	// their taken-check: no constraint spans ivr_flows.number and
	// inbound_numbers.number, so without it both creates could succeed.
	// number must already be normalized.
	LockNumber(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, number string) error
	// Revision loads a published revision by version, active or not: the
	// revision a call in progress is pinned to (design D3).
	Revision(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, flowID shareddomain.FlowID, version int) (domain.FlowVersion, error)
	List(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) ([]FlowView, error)
	// Publish appends a revision with graph. v1, when the request came as a
	// deprecated v1 config, is stored alongside it so the config
	// round-trips (design D5); nil stores a graph-only revision.
	Publish(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID, graph domain.FlowGraph, v1 *domain.FlowConfig, by shareddomain.PrincipalID, at time.Time) (int, error)
	Rollback(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID, version int) error
	Versions(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID) ([]FlowVersionView, error)
	Delete(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.FlowID) error
	ListHolidays(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) (map[string]string, error)
	AddHoliday(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, day, name string) error
	DeleteHoliday(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, day string) error
	IsHoliday(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, day string) (bool, error)
}

// ScheduleRecord is one stored schedule (design D4): its identity and
// name around the validated domain value, override included.
type ScheduleRecord struct {
	ID        uuid.UUID
	Name      string
	Schedule  domain.Schedule
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ScheduleStore persists a tenant's schedules under RLS. Every method
// reports ErrNotFound for an id the tenant does not own.
type ScheduleStore interface {
	Create(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, rec ScheduleRecord) error
	// Get restores the schedule through domain.RestoreSchedule.
	Get(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ScheduleRecord, error)
	// GetForUpdate and GetForKeyShare read like Get and lock the row until tx
	// ends, so a delete's in-use check and a publish naming the schedule
	// serialize (design D7).
	GetForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ScheduleRecord, error)
	GetForKeyShare(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ScheduleRecord, error)
	// List returns the tenant's schedules ordered by name.
	List(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) ([]ScheduleRecord, error)
	// Update replaces the name, zone and ranges; the override is kept.
	Update(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, rec ScheduleRecord) error
	// SetOverride stores an override and, for an "until next" form, the
	// instant it clears (zero otherwise).
	SetOverride(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID, override domain.ScheduleOverride, until, at time.Time) error
	// ClearOverride returns the schedule to none.
	ClearOverride(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID, at time.Time) error
	Delete(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) error
}

// TenantZones reads a tenant's IANA time zone (design D4). identity owns
// the tenants table, so pbx asks through this port rather than reading
// the column (D-20); identity's store implements it.
type TenantZones interface {
	TenantTimeZone(ctx context.Context, tenantID shareddomain.TenantID) (string, error)
}

// TenantStatusReader reads a tenant's status ("ACTIVE", "SUSPENDED", ...;
// "" for a tenant that does not exist) for self-signup-google design D7.
// identity owns the tenants table, so pbx asks through this port rather
// than reading the column (D-20); identity's store implements it.
type TenantStatusReader interface {
	TenantStatus(ctx context.Context, tenantID shareddomain.TenantID) (string, error)
}

// ScheduleCommand creates or replaces a schedule. An empty Zone takes the
// tenant's zone at the time of the save.
type ScheduleCommand struct {
	TenantID shareddomain.TenantID
	Name     string
	Zone     string
	Ranges   []domain.ScheduleRange
}

// ScheduleView is a schedule as a caller sees it. Override is the override
// in force now: an expired "until next" reads as none (AC-10.9), and
// OverrideUntil is set only for an active "until next".
type ScheduleView struct {
	ID            uuid.UUID
	Name          string
	Zone          string
	Ranges        []domain.ScheduleRange
	Override      domain.ScheduleOverride
	OverrideUntil *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// OutboundPolicyView is the fraud guard as the console sees it.
type OutboundPolicyView struct {
	DailySpendCapMicros   int64
	MonthlySpendCapMicros int64
	BlockedPrefixes       []string
	AnomalyCallThreshold  int
	AnomalyWindow         time.Duration
	BusinessStartMinute   int
	BusinessEndMinute     int
	Suspended             bool
	SuspendedAt           *time.Time
	SuspendedReason       string
}

// SetOutboundPolicyCommand is an administrator's update. Suspension
// fields are preserved by the use case, not supplied here.
type SetOutboundPolicyCommand struct {
	TenantID shareddomain.TenantID
	Policy   domain.OutboundPolicy
}

// OutboundPolicyStore persists a tenant's fraud guard.
type OutboundPolicyStore interface {
	Get(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) (domain.OutboundPolicy, error)
	Set(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, p domain.OutboundPolicy) error
	Suspend(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, reason string, at time.Time) (bool, error)
	Resume(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) (bool, error)
	MarkCapAlerted(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, at time.Time) error
}

// SpendStore is the rated usage ledger.
type SpendStore interface {
	Read(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, at time.Time) (Spend, error)
	Add(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, at time.Time, costMicros int64) error
}

// AttemptStore records trunk-bound attempts and counts the fraud window.
type AttemptStore interface {
	LockTenant(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) error
	CountInternationalSince(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, since time.Time) (int, error)
	Record(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, destination string, international bool, at time.Time) error
}

// FraudAlert is what the operator is told when outbound is suspended.
type FraudAlert struct {
	TenantID    shareddomain.TenantID
	Destination string
	RecentCalls int
	Threshold   int
	Window      time.Duration
	At          time.Time
}

// FraudAlerter tells the operator about a fraud suspension or spend cap.
// Implementations must never block the call path.
type FraudAlerter interface {
	OutboundSuspended(ctx context.Context, alert FraudAlert) error
	SpendCapReached(ctx context.Context, tenantID shareddomain.TenantID, reason string, at time.Time) error
}

// ICEServer is one STUN or TURN server as the browser's RTCPeerConnection
// takes it.
type ICEServer struct {
	URLs       []string
	Username   string
	Credential string
}

// ConfigService is pbx-core's inbound port: the configuration API the
// console drives and a partner may call directly. Every method
// authorizes before acting and operates only within the caller's tenant.
type ConfigService interface {
	CreateExtension(ctx context.Context, cmd CreateExtensionCommand) (CreatedExtension, error)
	UpdateExtension(ctx context.Context, cmd UpdateExtensionCommand) error
	DeleteExtension(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.ExtensionID) error
	ListExtensions(ctx context.Context, tenantID shareddomain.TenantID, page Page) ([]ExtensionView, error)
	GetExtension(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.ExtensionID) (ExtensionView, error)
	RegenerateSecret(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.ExtensionID) (CreatedExtension, error)
	// SipRegistrar returns where the tenant's devices register, to a
	// caller who may read its extensions.
	SipRegistrar(ctx context.Context, tenantID shareddomain.TenantID) (SipRegistrar, error)
	CreateFlow(ctx context.Context, cmd CreateFlowCommand) (FlowView, error)
	GetFlow(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.FlowID) (FlowView, error)
	ListFlows(ctx context.Context, tenantID shareddomain.TenantID) ([]FlowView, error)
	// PublishFlow publishes graph; v1 is the deprecated v1 request it was
	// translated from, or nil for a graph request (design D5).
	PublishFlow(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.FlowID, graph domain.FlowGraph, v1 *domain.FlowConfig) (FlowView, error)
	RollbackFlow(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.FlowID, version int) (FlowView, error)
	DeleteFlow(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.FlowID) error
	ListFlowVersions(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.FlowID) ([]FlowVersionView, error)
	ListHolidays(ctx context.Context, tenantID shareddomain.TenantID) (map[string]string, error)
	AddHoliday(ctx context.Context, tenantID shareddomain.TenantID, day, name string) error
	DeleteHoliday(ctx context.Context, tenantID shareddomain.TenantID, day string) error

	// Schedules (design D4): stored per tenant, evaluated at call time.
	CreateSchedule(ctx context.Context, cmd ScheduleCommand) (ScheduleView, error)
	GetSchedule(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) (ScheduleView, error)
	ListSchedules(ctx context.Context, tenantID shareddomain.TenantID) ([]ScheduleView, error)
	UpdateSchedule(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID, cmd ScheduleCommand) (ScheduleView, error)
	DeleteSchedule(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) error
	SetScheduleOverride(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID, override domain.ScheduleOverride) (ScheduleView, error)

	AssignExtension(ctx context.Context, cmd AssignExtensionCommand) error
	UnassignExtension(ctx context.Context, tenantID shareddomain.TenantID, extensionID shareddomain.ExtensionID) error
	GetOutboundPolicy(ctx context.Context, tenantID shareddomain.TenantID) (OutboundPolicyView, error)
	SetOutboundPolicy(ctx context.Context, cmd SetOutboundPolicyCommand) error
	ResumeOutbound(ctx context.Context, tenantID shareddomain.TenantID) error

	// Trunk and route operations mirror the extension ones (LLD-03 §4.4).
	CreateTrunk(ctx context.Context, cmd CreateTrunkCommand) (TrunkView, error)
	UpdateTrunk(ctx context.Context, cmd UpdateTrunkCommand) (TrunkView, error)
	DeleteTrunk(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.TrunkID) error
	ListTrunks(ctx context.Context, tenantID shareddomain.TenantID, page Page) ([]TrunkView, error)
	CreateRoute(ctx context.Context, cmd CreateRouteCommand) (RouteView, error)
	DeleteRoute(ctx context.Context, tenantID shareddomain.TenantID, id shareddomain.RouteID) error
	ListRoutes(ctx context.Context, tenantID shareddomain.TenantID, page Page) ([]RouteView, error)

	// PlaceCall and HangupCall are the dial plan's wire surface (LLD-03 §6).
	PlaceCall(ctx context.Context, cmd PlaceCallCommand) (PlacedCall, error)
	HangupCall(ctx context.Context, tenantID shareddomain.TenantID, callID shareddomain.CallID) error

	// Inbound numbers: the tenant's DIDs, each ringing one extension.
	CreateInboundNumber(ctx context.Context, cmd CreateInboundNumberCommand) (InboundNumberView, error)
	ListInboundNumbers(ctx context.Context, tenantID shareddomain.TenantID) ([]InboundNumberView, error)
	DeleteInboundNumber(ctx context.Context, tenantID shareddomain.TenantID, id uuid.UUID) error

	// Emergency profile: the tenant's emergency country and its own
	// additional numbers (design D6).
	SetEmergencyProfile(ctx context.Context, tenantID shareddomain.TenantID, countryCode string) error
	GetEmergencyProfile(ctx context.Context, tenantID shareddomain.TenantID) (EmergencyProfile, error)
	CreateEmergencyNumber(ctx context.Context, tenantID shareddomain.TenantID, number string) error
	ListEmergencyNumbers(ctx context.Context, tenantID shareddomain.TenantID) ([]EmergencyNumberView, error)
	DeleteEmergencyNumber(ctx context.Context, tenantID shareddomain.TenantID, number string) error
}

// CreateInboundNumberCommand assigns a DID to an extension in the same
// tenant. Number carries an optional leading "+".
type CreateInboundNumberCommand struct {
	TenantID    shareddomain.TenantID
	Number      string
	ExtensionID shareddomain.ExtensionID
}

// InboundNumberView is what a caller sees of a DID: no engine state,
// never another tenant's extension.
type InboundNumberView struct {
	ID          uuid.UUID
	Number      string
	ExtensionID shareddomain.ExtensionID
}

// EmergencyNumberView is one effective emergency number and where it
// comes from: BuiltIn (112 or the country's catalogue, not removable)
// or the tenant's own addition.
type EmergencyNumberView struct {
	Number  string
	BuiltIn bool
}

// EmergencyProfile is the tenant's emergency configuration as the
// console renders it.
type EmergencyProfile struct {
	// CountryCode is the tenant's emergency country, "" when unset.
	CountryCode string
	// CountrySet reports whether a country was ever chosen. InCatalogue
	// reports whether it names a catalogued country. Both false with an
	// empty code means "no country set"; set-but-uncatalogued means
	// "enter your numbers".
	CountrySet  bool
	InCatalogue bool
	Numbers     []EmergencyNumberView
}

// CallOutcome is what pbx-core needs to know about a call it placed.
type CallOutcome struct {
	StartedAt  time.Time
	AnsweredAt *time.Time
	EndedAt    *time.Time
	Ended      bool
	// Reason is why the call ended, as telephony-core records it — for a
	// call screened out, the refusal (e.g. capacity). Never engine text.
	Reason string
	// Legs are the call's participants by the endpoint each was rung on.
	// An IVR's external leg is found here by its trunk address: its spend
	// runs from when that leg answered, not from when the inbound caller
	// was answered into the flow (pbx-ivr-flow-graph D9).
	Legs []LegOutcome
}

// LegOutcome is one participant of a call as pbx-core needs it.
type LegOutcome struct {
	EndpointURI string
	AnsweredAt  *time.Time
	LeftAt      *time.Time
}

// CallStatus reads a call's outcome. Satisfied at the root over
// telephony-core's call store. ErrNotFound for an unknown call.
type CallStatus interface {
	Status(ctx context.Context, tenantID shareddomain.TenantID, callID shareddomain.CallID) (CallOutcome, error)
}

// EndpointIdentity is what a projected endpoint name attributes back
// to: exactly one of an extension or a trunk.
type EndpointIdentity struct {
	ExtensionID shareddomain.ExtensionID
	TrunkID     shareddomain.TrunkID
	IsTrunk     bool
}

// EndpointAddresser turns domain identities into the engine addresses an
// origination needs. Implemented by pbx/acl/asterisk, the only package
// permitted engine vocabulary (D-41, D-47).
type EndpointAddresser interface {
	ExtensionAddress(id shareddomain.ExtensionID) string
	TrunkAddress(id shareddomain.TrunkID, dialled string) string
	// Identify attributes a projected endpoint name back to the domain
	// identity it was projected from (design D4): the arriving-call
	// path's translation of a source endpoint string, done here in the
	// ACL rather than in application. It reports false for anything
	// this ACL did not project — hand-written rows, future kinds —
	// which the router refuses as unknown.
	Identify(endpoint string) (EndpointIdentity, bool)
}

// CallLegStore persists placed calls (design D4). Every method takes the
// caller's transaction; tenancy is the transaction's RLS context.
type CallLegStore interface {
	// LockTrunk serializes every placement through trunkID until tx ends,
	// so a count of its live legs stays exact for the transaction.
	LockTrunk(ctx context.Context, tx pgx.Tx, trunkID shareddomain.TrunkID) error
	Insert(ctx context.Context, tx pgx.Tx, leg domain.PlacedCallLeg) error
	// AttachCall records the call id origination returned for a leg.
	AttachCall(ctx context.Context, tx pgx.Tx, legID uuid.UUID, callID shareddomain.CallID) error
	// LiveOnTrunk returns the unreleased legs on trunkID.
	LiveOnTrunk(ctx context.Context, tx pgx.Tx, trunkID shareddomain.TrunkID) ([]domain.PlacedCallLeg, error)
	// Release marks a leg's call as ended; releasing twice is a no-op.
	Release(ctx context.Context, tx pgx.Tx, legID uuid.UUID, at time.Time) error
	// Get reports ErrNotFound for another tenant's call or one never placed.
	Get(ctx context.Context, tx pgx.Tx, callID shareddomain.CallID) (domain.PlacedCallLeg, error)
}

// RoutePlanner is exactly HLD 04 §2: no methods added, no signatures
// changed. Port only — never on the wire (LLD-03 §6): a client asking
// which trunk would be picked, separately from placing the call, is an
// oracle whose answer can change between the two.
//
// ReportRouteHealth carries no tenant argument, because HLD 04 §2 fixes
// the signature; the tenant is the authenticated caller's, read from ctx,
// as every other pbx-core operation reads its actor.
type RoutePlanner interface {
	SelectOutboundRoute(ctx context.Context, tenantID shareddomain.TenantID, destination string) ([]domain.TrunkRoute, error)
	ReportRouteHealth(ctx context.Context, trunkID shareddomain.TrunkID, statusCode int, latency time.Duration) error
}

// TrunkStore is the outbound storage port for trunks. Like
// ExtensionStore, every method takes the caller's transaction, and
// tenancy is enforced by its RLS context.
type TrunkStore interface {
	Insert(ctx context.Context, tx pgx.Tx, trunk domain.Trunk) error
	Update(ctx context.Context, tx pgx.Tx, trunk domain.Trunk) error
	// Delete MUST report ErrNotFound when it removed nothing: RemoveTrunk
	// runs on tables with no RLS, and is gated by this (design D9 of the
	// extensions change, unchanged).
	Delete(ctx context.Context, tx pgx.Tx, id shareddomain.TrunkID) error
	Get(ctx context.Context, tx pgx.Tx, id shareddomain.TrunkID) (domain.Trunk, error)
	List(ctx context.Context, tx pgx.Tx, page Page) ([]domain.Trunk, error)
	// SetHealth records an observation from a call through the trunk.
	// With SetCheckedHealth it is the only writer of health, and nothing
	// on the configuration path calls either.
	SetHealth(ctx context.Context, tx pgx.Tx, id shareddomain.TrunkID, obs domain.HealthObservation) error
	// SetCheckedHealth records the platform's check of the carrier at
	// host and port, only while the trunk still has that address; it
	// reports whether the observation was recorded.
	SetCheckedHealth(ctx context.Context, tx pgx.Tx, id shareddomain.TrunkID, host string, port int, obs domain.HealthObservation) (bool, error)
	// SetResolvedAddresses records what the trunk's host name resolved to
	// at the time at, only while the trunk still has that host (D-75). It
	// reports whether the addresses changed, which is when the engine's
	// identify row must follow; an unchanged set records only the time.
	SetResolvedAddresses(ctx context.Context, tx pgx.Tx, id shareddomain.TrunkID, host string, addrs []netip.Addr, at time.Time) (bool, error)

	// RecordProbeHealth locks the trunk, records one check sample, and
	// returns the stored state and rolling counts for the health decision
	// (D-80). recorded is false when the trunk no longer has host:port.
	RecordProbeHealth(ctx context.Context, tx pgx.Tx, id shareddomain.TrunkID, host string, port int, sample domain.HealthSample, windowStart time.Time) (state domain.HealthState, recorded bool, err error)
	// RecordCallHealth locks the trunk, records one call-setup sample, and
	// returns the stored state and rolling counts (D-80).
	RecordCallHealth(ctx context.Context, tx pgx.Tx, id shareddomain.TrunkID, sample domain.HealthSample, windowStart time.Time) (domain.HealthState, error)
	// SetHealthState applies a decided state, including the recovery start.
	SetHealthState(ctx context.Context, tx pgx.Tx, id shareddomain.TrunkID, decision domain.HealthDecision, at time.Time) error
}

// CarrierAlert is one failure transition worth telling the operator about
// (BR-08, D-80). It carries configuration and platform vocabulary only: no
// secret, engine identifier or channel identifier.
type CarrierAlert struct {
	TenantID  shareddomain.TenantID
	TrunkID   shareddomain.TrunkID
	TrunkName string
	Host      string
	Health    domain.TrunkHealth
	Reason    domain.HealthReason
	At        time.Time
}

// CarrierAlerter tells the operator that a carrier failed. Implementations
// send outside the call and check paths; an error is logged, never
// returned to a call.
type CarrierAlerter interface {
	CarrierDown(ctx context.Context, alert CarrierAlert) error
}

// IngressMatcher finds the trunks, in any tenant, that recognise a
// carrier call's source address and whose tenant has the dialled number
// (D-77). It is the platform's only cross-tenant read.
type IngressMatcher interface {
	Match(ctx context.Context, source netip.Addr, number string) ([]domain.IngressMatch, error)
}

// TrunkIdentifyProjector rewrites the engine row that recognises a
// trunk's carrier, from the trunk's addresses alone (D-75).
type TrunkIdentifyProjector interface {
	ProjectTrunkIdentify(ctx context.Context, tx pgx.Tx, trunk domain.Trunk) error
}

// RouteStore is the outbound storage port for routes.
type RouteStore interface {
	Insert(ctx context.Context, tx pgx.Tx, route domain.CarrierRoute) error
	// Delete reports ErrNotFound when it removed nothing.
	Delete(ctx context.Context, tx pgx.Tx, id shareddomain.RouteID) error
	Get(ctx context.Context, tx pgx.Tx, id shareddomain.RouteID) (domain.CarrierRoute, error)
	List(ctx context.Context, tx pgx.Tx, page Page) ([]domain.CarrierRoute, error)
	// DeleteByTrunk removes every route sending to trunkID and returns
	// them, so a trunk deletion can audit what it took with it.
	DeleteByTrunk(ctx context.Context, tx pgx.Tx, trunkID shareddomain.TrunkID) ([]domain.CarrierRoute, error)
}

// InboundNumberStore is the outbound storage port for DIDs. Every
// method takes the caller's transaction; tenancy is its RLS context.
type InboundNumberStore interface {
	// Insert persists a DID already normalized to digits. A duplicate
	// number in the tenant is ErrInboundNumberTaken; the composite
	// foreign key refuses another tenant's extension at the database.
	Insert(ctx context.Context, tx pgx.Tx, number domain.InboundNumber) error
	// List returns the tenant's DIDs in assignment order.
	List(ctx context.Context, tx pgx.Tx) ([]domain.InboundNumber, error)
	// Delete removes one DID, reporting ErrNotFound when it removed
	// nothing (another tenant's DID included).
	Delete(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	// FindByNumber resolves a DID for the arriving-call path.
	// ErrNotFound when unassigned. number must already be normalized.
	FindByNumber(ctx context.Context, tx pgx.Tx, number string) (domain.InboundNumber, error)
	// DeleteByExtension removes every DID pointing at extensionID and
	// returns them, so an extension deletion can audit what it took
	// with it (design D7, mirroring trunk/route deletion).
	DeleteByExtension(ctx context.Context, tx pgx.Tx, extensionID shareddomain.ExtensionID) ([]domain.InboundNumber, error)
}

// EmergencyStore is the outbound storage port for the emergency
// profile. Every method takes the caller's transaction; tenancy is its
// RLS context. Only the tenant's OWN additions live in emergency_numbers
// — 112 and the catalogue are code — and only the country code lives in
// emergency_settings.
type EmergencyStore interface {
	// GetCountry returns the tenant's emergency country and whether one
	// was ever set.
	GetCountry(ctx context.Context, tx pgx.Tx) (string, bool, error)
	// SetCountry replaces the tenant's emergency country.
	SetCountry(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, countryCode string) error
	// ListAdditions returns the tenant's own numbers, ascending.
	ListAdditions(ctx context.Context, tx pgx.Tx) ([]string, error)
	// AddAddition records one of the tenant's own numbers. Adding what
	// is already there succeeds idempotently.
	AddAddition(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, number string) error
	// DeleteAddition removes one of the tenant's own numbers,
	// reporting ErrNotFound when it removed nothing.
	DeleteAddition(ctx context.Context, tx pgx.Tx, number string) error
}

// ExtensionStore is the outbound storage port.
//
// Every method takes the caller's transaction rather than opening its
// own. The domain row and its engine projection must commit or fail
// together (design D1), which is only expressible if both sides are
// handed the same tx. A store that could commit independently would
// reintroduce exactly the split-brain that choosing PJSIP Realtime over
// generate-and-reload was meant to remove.
type ExtensionStore interface {
	Insert(ctx context.Context, tx pgx.Tx, ext domain.Extension) error
	Update(ctx context.Context, tx pgx.Tx, ext domain.Extension) error

	// Delete removes the extension and MUST report ErrNotFound when it
	// removed nothing, rather than treating a no-op as success.
	//
	// The projection tables carry no RLS, so a caller that proceeds to
	// RemoveExtension on the strength of a "successful" delete that RLS
	// actually blocked would deprovision another tenant's endpoint
	// (design D9). Every projector call must be gated by a domain
	// operation that RLS authorized; this is where that gate lives.
	Delete(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.ExtensionID) error

	Get(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.ExtensionID) (domain.Extension, error)

	// GetForUpdate and GetForKeyShare read like Get and lock the row until
	// tx ends: a delete takes the exclusive lock before its in-use check,
	// publish validation the key-share lock on every extension a revision
	// names, so the two serialize (pbx-ivr-flow-graph design D7).
	GetForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.ExtensionID) (domain.Extension, error)
	GetForKeyShare(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id shareddomain.ExtensionID) (domain.Extension, error)

	// CountForCreate counts the tenant's extensions after serializing
	// against every other creation in the same tenant until tx ends. A
	// plain count at READ COMMITTED would let two concurrent creations
	// both see room for one more and both commit.
	CountForCreate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) (int, error)
	// Count counts the tenant's extensions, without CountForCreate's lock:
	// a read for display (the Trials view's "used out of the limit").
	Count(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) (int, error)
	List(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, page Page) ([]domain.Extension, error)

	// FindByNumber resolves a tenant-local extension number, the dial
	// plan's internal lookup. ErrNotFound when no extension has it.
	FindByNumber(ctx context.Context, tx pgx.Tx, number string) (domain.Extension, error)

	// ListNumbers returns every extension number of the transaction's
	// tenant (RLS), which a direct-dial menu collects against
	// (pbx-ivr-flow-graph D8).
	ListNumbers(ctx context.Context, tx pgx.Tx) ([]string, error)
}

// ProjectionInventory is what the engine currently holds, expressed in
// domain terms wherever possible.
type ProjectionInventory struct {
	// Extensions are projected rows whose identifier maps back to an
	// extension.
	Extensions []shareddomain.ExtensionID
	// Trunks are projected rows whose identifier maps back to a trunk.
	Trunks []shareddomain.TrunkID
	// Unattributable are rows this ACL did not write and cannot explain —
	// hand-written, or left by a future object kind. Reported, never
	// repaired: deleting a row nobody can account for is how a reconciler
	// turns a mystery into an outage.
	Unattributable []string
}

// ProjectionReconciler is the diagnostic half of the engine port: what
// does the engine actually hold, and where does it disagree with us.
//
// Separate from EndpointProjector because the audiences differ. Writing a
// projection is something the ordinary use cases do; interrogating one is
// something only the reconcile command does, and keeping the two apart
// stops a handler acquiring the ability to go rummaging in engine state.
type ProjectionReconciler interface {
	// ListProjected reports every endpoint the engine currently holds.
	ListProjected(ctx context.Context) (ProjectionInventory, error)

	// DiffExtension names the projected fields that disagree with ext, or
	// the single field "missing" when the engine holds nothing for it.
	// Presence alone is not agreement: a hand-edited row leaves the
	// extension listed in the console and broken on the phone.
	DiffExtension(ctx context.Context, ext domain.Extension) ([]string, error)

	// DiffTrunk is DiffExtension for a trunk. The secret itself cannot be
	// compared — the platform does not hold it — so a missing secret is
	// reported as "secret", which no repair can restore.
	DiffTrunk(ctx context.Context, trunk domain.Trunk) ([]string, error)

	// DiffIngress names what of the shared carrier-ingress projection
	// disagrees with every trunk's addresses (D-77), or "missing".
	DiffIngress(ctx context.Context) ([]string, error)

	// EnsureIngress rebuilds the carrier ingress and removes per-trunk
	// identify rows left from before D-77: what startup and repair do.
	EnsureIngress(ctx context.Context) error
}

// EndpointProjector is the outbound port onto the media engine's own
// configuration state — implemented by pbx/acl/asterisk, which is the
// only package permitted to name an engine table or identifier (D-41,
// D-47).
//
// The interface is written in domain terms: it takes an Extension and
// says "make the engine aware of this", never "write these three rows".
// A second engine could implement it without reshaping the port.
type EndpointProjector interface {
	// ProjectExtension makes ext registrable by a device. It runs inside
	// tx, so it cannot succeed while the domain write fails.
	ProjectExtension(ctx context.Context, tx pgx.Tx, ext domain.Extension) error

	// RemoveExtension deprovisions ext. Also inside tx.
	RemoveExtension(ctx context.Context, tx pgx.Tx, id shareddomain.ExtensionID) error

	// ProjectTrunk makes trunk usable as an outbound carrier, inside tx.
	//
	// secret is the carrier password and is written only to the engine's
	// auth state (LLD-03 §7.4). nil keeps whatever secret is already
	// projected, which is how an update that supplies no new secret
	// leaves it unchanged; a trunk with no AuthUsername has no auth state
	// at all.
	ProjectTrunk(ctx context.Context, tx pgx.Tx, trunk domain.Trunk, secret []byte) error

	// RemoveTrunk deprovisions a trunk. Also inside tx, and only after a
	// domain delete RLS authorized.
	RemoveTrunk(ctx context.Context, tx pgx.Tx, id shareddomain.TrunkID) error

	// RegistrationStatus reports which of ids currently have a device
	// registered. It takes a slice because the extensions list screen
	// needs a page of statuses, and a per-row call would make one screen
	// N queries against engine state. Ids absent from the result are
	// reported as not registered by the caller, never guessed at here.
	RegistrationStatus(ctx context.Context, ids []shareddomain.ExtensionID) (map[shareddomain.ExtensionID]domain.RegistrationStatus, error)
}

// AgentRecord is one agents row (pbx-queues design D1): the part the state
// machine reads and writes, plus the reservation id and the optimistic
// version. ReservationID is uuid.Nil unless the agent is Reserved or Busy.
type AgentRecord struct {
	PrincipalID   shareddomain.PrincipalID
	Agent         domain.AgentSnapshot
	ReservationID uuid.UUID
	StateSince    time.Time
	Version       int64
}

// AgentReservation is one conditional reservation (design D2): Kind is
// "queue" or "campaign", Ref the queue entry or dialler attempt, and TTL
// how long the reservation may stay before the sweeper releases it.
type AgentReservation struct {
	ID   uuid.UUID
	Kind string
	Ref  uuid.UUID
	TTL  time.Duration
}

// ReasonCode is one tenant reason code (LLD-03 §3.1.1 catalogue).
// AlertAfterMinutes and PhoneDigits are zero and empty when unset.
type ReasonCode struct {
	Code              string
	Label             string
	PhoneDigits       string
	Productive        bool
	AlertAfterMinutes int
	IsDefault         bool
	Enabled           bool
	// System marks a fixed system reason in a listing; never stored.
	System bool
}

// AgentSettings is the tenant's agent policy (LLD-03 §3.1.1 item 8).
type AgentSettings struct {
	LoginNotReady       bool
	OfflineGraceSeconds int
}

// DefaultAgentSettings applies until the tenant's settings row exists.
var DefaultAgentSettings = AgentSettings{OfflineGraceSeconds: 60}

// AgentStore persists agent profiles, reason codes and agent settings under
// RLS on the caller's tenant-scoped transaction. An agent, principal,
// extension or code the tenant does not own reports ErrNotFound (INV-10).
type AgentStore interface {
	// EnsureAgent creates a LoggedOut profile for principal if none exists.
	EnsureAgent(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID) error
	GetAgent(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID) (AgentRecord, error)
	// GetAgentForUpdate reads like GetAgent and locks the row until tx ends.
	GetAgentForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID) (AgentRecord, error)
	// SaveAgent writes rec.Agent if the row is still at rec.Version and
	// returns the new version: ErrAgentStale when it moved,
	// ErrAgentExtensionTaken when the extension serves another agent.
	SaveAgent(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, rec AgentRecord) (int64, error)
	// AgentAtExtension names the agent the extension serves, if any.
	AgentAtExtension(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, extensionID string) (shareddomain.PrincipalID, bool, error)
	// Reserve is the LLD-03 conditional reservation: Ready with no pending
	// request becomes Reserved. ok is false when another offer has the agent
	// or it is not Ready; the dispatcher then tries its next candidate.
	Reserve(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID, r AgentReservation) (version int64, ok bool, err error)
	// Release returns an agent still Reserved under reservationID to Ready,
	// or to its pending state. ok is false when that reservation is gone.
	Release(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID, reservationID uuid.UUID) (bool, error)

	// SeedAgentDefaults creates the five tenant reason codes and the
	// settings row if missing (design D1); it never overwrites.
	SeedAgentDefaults(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) error
	// ListReasonCodes returns the tenant's codes ordered by code.
	ListReasonCodes(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) ([]ReasonCode, error)
	// UpsertReasonCode creates or replaces a code: ErrReasonDigitsTaken when
	// another code uses its digits.
	UpsertReasonCode(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, rc ReasonCode) error
	DisableReasonCode(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, code string) error
	// GetAgentSettings returns DefaultAgentSettings until a row exists.
	GetAgentSettings(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) (AgentSettings, error)
	UpdateAgentSettings(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, s AgentSettings) error
}
