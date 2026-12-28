// Package domain implements the identity bounded context's aggregates:
// Tenant, Principal, RoleBinding, APIKey, and AuditEntry, plus the pure
// policy functions that govern them. Zero I/O, and — being Tier 0 (HLD
// 04-bounded-contexts.md §10.1) — zero dependency on any other bounded
// context.
package domain

import (
	"net"
	"time"

	"github.com/google/uuid"

	shareddomain "atsap-api/internal/shared/domain"
)

// TenantStatus is whether a tenant may transact. Suspension blocks new
// authenticated access without destroying anything and is fully
// reversible (AC-01.7); it never terminates a call already in progress
// (INV-03) — that guarantee lives with the caller, not here.
type TenantStatus string

// Tenant statuses.
const (
	TenantActive    TenantStatus = "ACTIVE"
	TenantSuspended TenantStatus = "SUSPENDED"
)

// Valid reports whether s is a recognised status.
func (s TenantStatus) Valid() bool {
	return s == TenantActive || s == TenantSuspended
}

// PrincipalStatus is whether an individual account may authenticate.
type PrincipalStatus string

// Principal statuses.
const (
	PrincipalActive   PrincipalStatus = "ACTIVE"
	PrincipalDisabled PrincipalStatus = "DISABLED"
)

// Valid reports whether s is a recognised status.
func (s PrincipalStatus) Valid() bool {
	return s == PrincipalActive || s == PrincipalDisabled
}

// ActorType distinguishes who performed an audited action. A mutation
// made by a scheduled worker has no principal behind it, so AuditEntry
// records SystemActorID with ActorSystem rather than inventing one.
type ActorType string

// Actor types.
const (
	ActorPrincipal ActorType = "principal"
	ActorAPIKey    ActorType = "api_key"
	ActorSystem    ActorType = "system"
)

// Valid reports whether a is a recognised actor type.
func (a ActorType) Valid() bool {
	return a == ActorPrincipal || a == ActorAPIKey || a == ActorSystem
}

// SystemActorID is the well-known sentinel recorded as an audit entry's
// actor when the mutation was system-initiated. audit_logs.actor_id is
// NOT NULL by design (HLD 03-domain-model.md §5) — a nullable actor
// invites "unknown who did this" rows, so system actions are named
// explicitly instead.
var SystemActorID = uuid.UUID{}

// Tenant is one partner organisation: the root of tenancy that every
// other record hangs from.
type Tenant struct {
	ID     shareddomain.TenantID
	Name   string
	Status TenantStatus
	// ResidencyZone is fixed at provisioning and never changes
	// afterwards. Storage routing against it is a later LLD's job; this
	// context guarantees only that the value exists and cannot be
	// blanked (LLD-02 §10.6).
	ResidencyZone string
	CreatedAt     time.Time
}

// Principal is one user's membership of one tenant: the identity that
// acts in that tenant (D-61). Its id is stable across revision 2, so every
// audit row and TenantContext naming it still names the same membership.
// Status is the membership's, not the person's.
type Principal struct {
	ID       shareddomain.PrincipalID
	TenantID shareddomain.TenantID
	UserID   UserID
	// Email and DisplayName are the member's user's, read through a join
	// for listings and responses. They are never written through a
	// principal: only the person or platform scope changes them.
	Email       string
	DisplayName string
	Role        string
	Status      PrincipalStatus
	CreatedAt   time.Time
}

// RoleBinding grants one role to one principal within one scope.
// Authorization is the sum of a principal's bindings and nothing else:
// absence of a binding is denial (LLD-02 §10.1).
type RoleBinding struct {
	PrincipalID shareddomain.PrincipalID
	TenantID    shareddomain.TenantID
	Role        string
	// Scope is "tenant" for tenant-wide authority, or a narrower form
	// such as "department:<id>".
	Scope     string
	CreatedAt time.Time
}

// RoleNames returns the distinct role names of a set of bindings, in the
// order first held. One role may be bound at several scopes (the
// bootstrap administrator holds PLATFORM_ADMIN at tenant and at system
// scope); a role is still one role.
func RoleNames(bindings []RoleBinding) []string {
	seen := make(map[string]struct{}, len(bindings))
	roles := make([]string, 0, len(bindings))
	for _, b := range bindings {
		if _, ok := seen[b.Role]; ok {
			continue
		}
		seen[b.Role] = struct{}{}
		roles = append(roles, b.Role)
	}
	return roles
}

// APIKey is a machine credential. The raw key exists only in the
// response that creates it; this record holds a digest and nothing from
// which the key can be recovered.
type APIKey struct {
	ID          shareddomain.APIKeyID
	TenantID    shareddomain.TenantID
	PrincipalID shareddomain.PrincipalID
	KeyHash     string
	ExpiresAt   *time.Time
	RevokedAt   *time.Time
	CreatedAt   time.Time
}

// Usable reports whether the key may authenticate at time now — neither
// revoked nor past its expiry.
func (k APIKey) Usable(now time.Time) bool {
	if k.RevokedAt != nil && !now.Before(*k.RevokedAt) {
		return false
	}
	if k.ExpiresAt != nil && !now.Before(*k.ExpiresAt) {
		return false
	}
	return true
}

// AuditEntry is one immutable record of an administrative mutation.
// Construct it with NewAuditEntry, never as a literal: the constructor
// is what strips credential material, and a literal would bypass that
// (LLD-02 §10.3).
type AuditEntry struct {
	ID           int64
	TenantID     shareddomain.TenantID
	ActorID      uuid.UUID
	ActorType    ActorType
	Action       string
	ResourceType string
	ResourceID   string
	BeforeState  map[string]any
	AfterState   map[string]any
	IPAddress    net.IP
	CreatedAt    time.Time
}
