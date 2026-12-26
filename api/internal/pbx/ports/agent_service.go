package ports

import (
	"context"
	"errors"
	"fmt"

	shareddomain "atsap-api/internal/shared/domain"
)

// Reason-code refusals (LLD-03 §3.1.1 item 7), with the console's texts.
var (
	ErrReasonCodeLimit = errors.New("A tenant can have 30 reason codes") //nolint:staticcheck // user-facing refusal text
	ErrSystemReason    = errors.New("System reasons can't be changed")   //nolint:staticcheck // user-facing refusal text
)

// InputError is an invalid request whose message is the console's text,
// naming the field. It wraps ErrInvalidInput.
type InputError struct{ Message string }

func (e *InputError) Error() string { return e.Message }
func (e *InputError) Unwrap() error { return ErrInvalidInput }

// ReasonDigitsTakenError names the code already using the digits. It wraps
// ErrReasonDigitsTaken.
type ReasonDigitsTakenError struct {
	Digits string
	Code   string
}

func (e *ReasonDigitsTakenError) Error() string {
	return fmt.Sprintf("digits %s are used by %s", e.Digits, e.Code)
}
func (e *ReasonDigitsTakenError) Unwrap() error { return ErrReasonDigitsTaken }

// AgentService is the agent RPCs' application surface (pbx-queues design
// D9 and D10). Every method authorizes the caller in ctx. A zero target
// principal means the caller.
type AgentService interface {
	LoginAgent(ctx context.Context, tenantID shareddomain.TenantID, extensionID string) (AgentView, error)
	LogoutAgent(ctx context.Context, tenantID shareddomain.TenantID, target shareddomain.PrincipalID) (AgentView, error)
	SetAgentState(ctx context.Context, cmd SetAgentStateCommand) (AgentView, error)
	FinishWrapUp(ctx context.Context, tenantID shareddomain.TenantID) (AgentView, error)
	GetMyAgent(ctx context.Context, tenantID shareddomain.TenantID) (AgentView, error)
	ListReasonCodes(ctx context.Context, tenantID shareddomain.TenantID, includeSystem bool) ([]ReasonCode, error)
	UpsertReasonCode(ctx context.Context, tenantID shareddomain.TenantID, rc ReasonCode) (ReasonCode, error)
	DisableReasonCode(ctx context.Context, tenantID shareddomain.TenantID, code string) (ReasonCode, error)
	GetAgentSettings(ctx context.Context, tenantID shareddomain.TenantID) (AgentSettings, error)
	UpdateAgentSettings(ctx context.Context, tenantID shareddomain.TenantID, s AgentSettings) (AgentSettings, error)
}
