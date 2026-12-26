package application

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// The queue actions that guard reason codes and agent settings (design
// D10).
const (
	actionQueueRead  = "pbx.queue.read"
	actionQueueWrite = "pbx.queue.write"
)

var _ ports.AgentService = (*AgentService)(nil)

// ListReasonCodes lists the tenant's codes, and with includeSystem the
// fixed system reasons. Any member of the tenant may read them.
func (s *AgentService) ListReasonCodes(ctx context.Context, tenantID shareddomain.TenantID, includeSystem bool) ([]ports.ReasonCode, error) {
	if _, err := actorFrom(ctx); err != nil {
		return nil, err
	}
	var codes []ports.ReasonCode
	err := s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		codes, err = s.d.Agents.ListReasonCodes(ctx, tx, tenantID)
		return err
	})
	if err != nil {
		return nil, err
	}
	if includeSystem {
		for _, r := range domain.SystemReasons {
			codes = append(codes, ports.ReasonCode{Code: r.Code, Label: r.Label, Enabled: true, System: true})
		}
	}
	return codes, nil
}

// UpsertReasonCode creates or replaces a tenant code (saved enabled), and
// audits it.
func (s *AgentService) UpsertReasonCode(ctx context.Context, tenantID shareddomain.TenantID, rc ports.ReasonCode) (ports.ReasonCode, error) {
	actor, err := s.authorizeQueueWrite(ctx, tenantID)
	if err != nil {
		return ports.ReasonCode{}, err
	}
	if domain.IsSystemReason(rc.Code) {
		return ports.ReasonCode{}, ports.ErrSystemReason
	}
	if err := domain.ValidateReasonCode(domain.ReasonCodeFields{
		Code: rc.Code, Label: rc.Label, PhoneDigits: rc.PhoneDigits, AlertAfterMinutes: rc.AlertAfterMinutes,
	}); err != nil {
		return ports.ReasonCode{}, &ports.InputError{Message: err.Error()}
	}
	rc.Enabled, rc.System = true, false

	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		codes, err := s.d.Agents.ListReasonCodes(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		prior, exists := findCode(codes, rc.Code)
		if !exists && len(codes) >= domain.MaxReasonCodes {
			return ports.ErrReasonCodeLimit
		}
		if rc.PhoneDigits != "" {
			for _, c := range codes {
				if c.PhoneDigits == rc.PhoneDigits && c.Code != rc.Code {
					return &ports.ReasonDigitsTakenError{Digits: rc.PhoneDigits, Code: c.Code}
				}
			}
		}
		if err := s.d.Agents.UpsertReasonCode(ctx, tx, tenantID, rc); err != nil {
			return err
		}
		var before map[string]any
		if exists {
			before = reasonAuditState(prior)
		}
		return s.audit(ctx, tx, actor, tenantID, "agent.reason_code_saved", "agent_reason_code", rc.Code, before, reasonAuditState(rc))
	})
	if err != nil {
		return ports.ReasonCode{}, err
	}
	return rc, nil
}

// DisableReasonCode disables a tenant code (kept for reports), and audits
// it.
func (s *AgentService) DisableReasonCode(ctx context.Context, tenantID shareddomain.TenantID, code string) (ports.ReasonCode, error) {
	actor, err := s.authorizeQueueWrite(ctx, tenantID)
	if err != nil {
		return ports.ReasonCode{}, err
	}
	if domain.IsSystemReason(code) {
		return ports.ReasonCode{}, ports.ErrSystemReason
	}
	var out ports.ReasonCode
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		codes, err := s.d.Agents.ListReasonCodes(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		prior, ok := findCode(codes, code)
		if !ok {
			return fmt.Errorf("reason code %s: %w", code, ports.ErrNotFound)
		}
		if err := s.d.Agents.DisableReasonCode(ctx, tx, tenantID, code); err != nil {
			return err
		}
		out = prior
		out.Enabled, out.IsDefault = false, false
		return s.audit(ctx, tx, actor, tenantID, "agent.reason_code_disabled", "agent_reason_code", code, reasonAuditState(prior), reasonAuditState(out))
	})
	if err != nil {
		return ports.ReasonCode{}, err
	}
	return out, nil
}

// GetAgentSettings reads the tenant's agent policy: the defaults until
// a row exists. Needs pbx.queue.read or pbx.queue.write.
func (s *AgentService) GetAgentSettings(ctx context.Context, tenantID shareddomain.TenantID) (ports.AgentSettings, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return ports.AgentSettings{}, err
	}
	if err := s.d.Authz.AuthorizeAction(ctx, actor.PrincipalID, actionQueueRead, tenantID.String()); err != nil {
		if err := s.d.Authz.AuthorizeAction(ctx, actor.PrincipalID, actionQueueWrite, tenantID.String()); err != nil {
			return ports.AgentSettings{}, err
		}
	}
	var out ports.AgentSettings
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = s.d.Agents.GetAgentSettings(ctx, tx, tenantID)
		return err
	})
	return out, err
}

// UpdateAgentSettings replaces the tenant's agent policy, and audits it.
func (s *AgentService) UpdateAgentSettings(ctx context.Context, tenantID shareddomain.TenantID, set ports.AgentSettings) (ports.AgentSettings, error) {
	actor, err := s.authorizeQueueWrite(ctx, tenantID)
	if err != nil {
		return ports.AgentSettings{}, err
	}
	if err := domain.ValidateOfflineGrace(set.OfflineGraceSeconds); err != nil {
		return ports.AgentSettings{}, &ports.InputError{Message: err.Error()}
	}
	err = s.pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		before, err := s.d.Agents.GetAgentSettings(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		if err := s.d.Agents.UpdateAgentSettings(ctx, tx, tenantID, set); err != nil {
			return err
		}
		return s.audit(ctx, tx, actor, tenantID, "agent.settings_updated", "tenant_agent_settings", tenantID.String(),
			settingsAuditState(before), settingsAuditState(set))
	})
	if err != nil {
		return ports.AgentSettings{}, err
	}
	return set, nil
}

func (s *AgentService) authorizeQueueWrite(ctx context.Context, tenantID shareddomain.TenantID) (Actor, error) {
	actor, err := actorFrom(ctx)
	if err != nil {
		return Actor{}, err
	}
	if err := s.d.Authz.AuthorizeAction(ctx, actor.PrincipalID, actionQueueWrite, tenantID.String()); err != nil {
		return Actor{}, err
	}
	return actor, nil
}

func findCode(codes []ports.ReasonCode, code string) (ports.ReasonCode, bool) {
	for _, c := range codes {
		if c.Code == code {
			return c, true
		}
	}
	return ports.ReasonCode{}, false
}

func reasonAuditState(rc ports.ReasonCode) map[string]any {
	return map[string]any{
		"code": rc.Code, "label": rc.Label, "phone_digits": rc.PhoneDigits, "productive": rc.Productive,
		"alert_after_minutes": rc.AlertAfterMinutes, "is_default": rc.IsDefault, "enabled": rc.Enabled,
	}
}

func settingsAuditState(set ports.AgentSettings) map[string]any {
	login := "ready"
	if set.LoginNotReady {
		login = "not_ready"
	}
	return map[string]any{"login_state": login, "offline_grace_seconds": set.OfflineGraceSeconds}
}
