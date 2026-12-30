package memstore

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/ports"
)

// The in-memory sign-up stores, with the same contract as the postgres
// ones (identity/postgres/signup.go), for the application's U tests.

var (
	_ ports.SignUpSettingsStore = (*SignUp)(nil)
	_ ports.SignUpThrottle      = (*SignUp)(nil)
	_ ports.TrialTenantCreator  = (*SignUp)(nil)
)

// SignUp holds the sign-up settings, throttle windows and trials, and
// writes the tenant, person, link, membership and audit into the Store it
// wraps, as the postgres transaction does.
type SignUp struct {
	st *Store

	settings ports.SignUpSettings
	windows  map[string]int
	// Trials are kept by tenant; Subjects and Mailboxes are the unique
	// digests across every tenant.
	Trials    map[string]ports.TrialTenantParams
	subjects  map[string]bool
	mailboxes map[string]bool

	// FailCreate, when set, makes CreateTrialTenant fail with it.
	FailCreate error
}

// NewSignUp returns sign-up stores over st with the default settings row
// (off, 14 days, 5 extensions, 2 calls, the default throttles).
func NewSignUp(st *Store) *SignUp {
	return &SignUp{
		st: st,
		settings: ports.SignUpSettings{
			ResidencyZone: "EU", Trial: domain.DefaultTrialTerms(),
			PerAddressBeginsPerHour: 10, PerAddressTrialsPerDay: 3, GlobalTrialsPerHour: 20, GlobalTrialsPerDay: 100,
			AllowedDomains: []string{}, BlockedDomains: []string{}, UnblockedDomains: []string{},
			UpdatedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		},
		windows: map[string]int{}, Trials: map[string]ports.TrialTenantParams{},
		subjects: map[string]bool{}, mailboxes: map[string]bool{},
	}
}

// GetSignUpSettings returns a copy of the settings row.
func (s *SignUp) GetSignUpSettings(context.Context) (ports.SignUpSettings, error) {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	return copySettings(s.settings), nil
}

// UpdateSignUpSettings replaces the row while ifUpdatedAt is current.
func (s *SignUp) UpdateSignUpSettings(_ context.Context, st ports.SignUpSettings, ifUpdatedAt time.Time) error {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	if !s.settings.UpdatedAt.Equal(ifUpdatedAt) {
		return ports.ErrStale
	}
	if st.Trial.Validate() != nil || (st.Enabled && (st.TermsURL == "" || st.TermsVersion == "")) {
		return ports.ErrInvalidInput
	}
	s.settings = copySettings(st)
	return nil
}

// SetSignUpSettings replaces the row unconditionally, for tests.
func (s *SignUp) SetSignUpSettings(st ports.SignUpSettings) {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	s.settings = copySettings(st)
}

func copySettings(st ports.SignUpSettings) ports.SignUpSettings {
	st.AllowedDomains = append([]string{}, st.AllowedDomains...)
	st.BlockedDomains = append([]string{}, st.BlockedDomains...)
	st.UnblockedDomains = append([]string{}, st.UnblockedDomains...)
	return st
}

// Hit counts one attempt in a fixed window unless the limit is reached.
func (s *SignUp) Hit(_ context.Context, keyDigest, bucket string, windowStart time.Time, limit int) (bool, error) {
	if !isDigest(keyDigest) {
		return false, ports.ErrInvalidInput
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	k := keyDigest + "|" + bucket + "|" + windowStart.UTC().Format(time.RFC3339Nano)
	if limit < 1 || s.windows[k] >= limit {
		return false, nil
	}
	s.windows[k]++
	return true, nil
}

// TenantCount counts the store's tenants.
func (s *SignUp) TenantCount(context.Context) (int, error) {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	return len(s.st.tenants), nil
}

// CreateTrialTenant writes everything one sign-up makes, all or nothing.
func (s *SignUp) CreateTrialTenant(_ context.Context, p ports.TrialTenantParams) error {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	if s.FailCreate != nil {
		return s.FailCreate
	}
	if p.MaxTenants > 0 && len(s.st.tenants) >= p.MaxTenants {
		return ports.ErrEntitlementExceeded
	}
	for _, u := range s.st.users {
		if strings.EqualFold(u.Email, p.User.Email) {
			return ports.ErrSignUpEmailExists
		}
	}
	if _, ok := s.st.federated[fedKey(p.Issuer, p.Subject)]; ok {
		return ports.ErrSignUpEmailExists
	}
	if s.subjects[p.SubjectDigest] || s.mailboxes[p.MailboxDigest] {
		return ports.ErrSignUpAlreadyTrialled
	}
	now := p.Now.UTC()
	t := p.Tenant
	t.Status, t.CreatedAt = domain.TenantActive, now
	s.st.tenants[t.ID] = t
	u := p.User
	u.Status, u.CreatedAt, u.Password = domain.UserActive, now, nil
	s.st.users[u.ID] = u
	s.st.federated[fedKey(p.Issuer, p.Subject)] = ports.FederatedIdentity{
		Issuer: p.Issuer, Subject: p.Subject, Email: u.Email, UserID: u.ID, LinkedAt: now,
	}
	s.st.principals[p.PrincipalID] = domain.Principal{
		ID: p.PrincipalID, TenantID: t.ID, UserID: u.ID, Role: "TENANT_ADMIN", Status: domain.PrincipalActive, CreatedAt: now,
	}
	s.st.bindings = append(s.st.bindings, domain.RoleBinding{
		PrincipalID: p.PrincipalID, TenantID: t.ID, Role: "TENANT_ADMIN", Scope: domain.ScopeTenant,
	})
	s.Trials[t.ID.String()] = p
	s.st.trials[t.ID] = domain.MembershipTrial{State: p.Trial.State, EndsAt: p.Trial.EndsAt.UTC(), OutboundApproved: p.Trial.OutboundApproved}
	s.subjects[p.SubjectDigest], s.mailboxes[p.MailboxDigest] = true, true
	s.st.Audit = append(s.st.Audit, domain.NewAuditEntry(t.ID, uuid.UUID(p.PrincipalID), domain.ActorPrincipal,
		"tenant.signup", "tenant", t.ID.String(), nil, map[string]any{
			"company_name": t.Name, "email_domain": p.EmailDomain,
			"trial_ends_at": p.Trial.EndsAt.UTC().Format(time.RFC3339), "terms_version": p.TermsVersion,
			"source_digest": p.SourceDigest,
		}, nil, now))
	return nil
}

// isDigest reports whether v is a lower-case hex SHA-256, as the
// signup_throttle CHECK requires.
func isDigest(v string) bool {
	if len(v) != 64 {
		return false
	}
	for _, c := range v {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
