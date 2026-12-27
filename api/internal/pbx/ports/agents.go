package ports

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/domain"
	shareddomain "atsap-api/internal/shared/domain"
)

// Agent refusals (LLD-03 §3.1.1 items 2 and 7). The texts are the
// console's; the RPC layer maps each to its Connect code.
var (
	// ErrAgentChooseExtension is a login with no extension named by a
	// member who owns several.
	ErrAgentChooseExtension = errors.New("Choose which of your extensions to use") //nolint:staticcheck // user-facing refusal text
	// ErrAgentNotInWrapUp is FinishWrapUp outside wrap-up.
	ErrAgentNotInWrapUp = errors.New("You are not in wrap-up") //nolint:staticcheck // user-facing refusal text
	// ErrAgentNotSupervised is a change to another agent without
	// pbx.agent.manage.
	ErrAgentNotSupervised = fmt.Errorf("%w: You don't supervise this agent", identityports.ErrPermissionDenied)
	// ErrAgentReadyByOther is an attempt to make another agent Ready: a
	// force is only ever Not ready or logout.
	ErrAgentReadyByOther = fmt.Errorf("%w: A supervisor can't make an agent ready", identityports.ErrPermissionDenied)
	// ErrExtensionNotRegistered is a login extension with no registered
	// device (the observed registration).
	ErrExtensionNotRegistered = errors.New("extension has no phone connected")
	// ErrExtensionNotOwned is a login extension the member does not own.
	ErrExtensionNotOwned = fmt.Errorf("%w: extension not owned", identityports.ErrPermissionDenied)
)

// AgentExtensionError is a login refused because of its extension. Err is
// ErrExtensionNotRegistered, ErrExtensionNotOwned or
// ErrAgentExtensionTaken; Number is the extension's number when known, and
// Holder the display name of the agent already logged in there.
type AgentExtensionError struct {
	Err    error
	Number string
	Holder string
}

func (e *AgentExtensionError) Error() string {
	return fmt.Sprintf("extension %s: %v", e.Number, e.Err)
}

func (e *AgentExtensionError) Unwrap() error { return e.Err }

// AgentView is an agent as a caller sees it: the row plus the names the
// console shows. It carries no engine identifier.
type AgentView struct {
	Record          AgentRecord
	DisplayName     string
	ExtensionNumber string
	// ReasonLabel labels Record.Agent.Reason (a tenant code's label or a
	// system reason's); empty outside NotReady.
	ReasonLabel string
	// Queues are the agent's member queues; GetMyAgent alone fills them
	// (GetMyAgentResponse.queues), other responses leave them nil.
	Queues []AgentQueueView
}

// AgentQueueView is one of the agent's member queues: its name, the
// callers waiting in it now, and whether the membership is enabled.
type AgentQueueView struct {
	QueueID uuid.UUID
	Name    string
	Waiting int
	Enabled bool
}

// SetAgentStateCommand sets an agent Ready, or Not ready with Reason.
// Target is the agent; the zero id means the caller.
type SetAgentStateCommand struct {
	TenantID        shareddomain.TenantID
	Target          shareddomain.PrincipalID
	Ready           bool
	Reason          string
	ExpectedVersion *int64
}

// RegistrationReader is the observed registration of extensions: ids
// absent from the result have no registered device.
type RegistrationReader interface {
	RegistrationStatus(ctx context.Context, ids []shareddomain.ExtensionID) (map[shareddomain.ExtensionID]domain.RegistrationStatus, error)
}

// AgentMemberships names the queues an agent is a member of, enabled or
// not (pbx-queues task 2.3, over queue_members): login refuses a person in
// none, the wake-up names them, and the sweeper logs out an agent left in
// none. Without it an agent profile stands for one membership and the
// wake-up names every queue of the tenant ("*").
type AgentMemberships interface {
	MemberQueues(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID) ([]string, error)
}

// AgentQueueReader lists an agent's member queues by name, with waiting
// counts, for GetMyAgent. The queue store implements it beside
// AgentMemberships; a Memberships without it leaves the list empty.
type AgentQueueReader interface {
	AgentQueues(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, principal shareddomain.PrincipalID) ([]AgentQueueView, error)
}

// AcdWaker sends pg_notify('acd_wake', tenant||':'||queue) inside tx, so
// the dispatchers wake when it commits (design D2). queue "*" means every
// queue of the tenant.
type AcdWaker interface {
	NotifyAcdWake(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, queues []string) error
}
