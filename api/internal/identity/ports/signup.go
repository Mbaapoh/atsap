package ports

import (
	"context"
	"errors"
	"time"

	"atsap-api/internal/identity/domain"
	shareddomain "atsap-api/internal/shared/domain"
)

// OAuthStateSignUp starts a self sign-up (D-111). Only a state issued
// with this purpose can complete as a sign-up, so a sign-in state never
// creates a tenant.
const OAuthStateSignUp OAuthStatePurpose = "SIGNUP"

// Self sign-up storage refusals (design D2).
var (
	// ErrSignUpEmailExists is a sign-up whose email or Google account
	// already belongs to a person, including a concurrent sign-up that
	// committed first. Nothing is linked or created.
	ErrSignUpEmailExists = errors.New("an account already exists for this email")
	// ErrSignUpAlreadyTrialled is a Google account or canonical mailbox
	// that has had a trial before (DT-14).
	ErrSignUpAlreadyTrialled = errors.New("this email has already had a trial")
	// ErrStale is a conditional update whose expected version is no
	// longer current: someone else changed the row first.
	ErrStale = errors.New("changed by someone else; reload")
)

// SignUpSettings is the installation's single sign-up settings row.
type SignUpSettings struct {
	Enabled                 bool
	ResidencyZone           string
	Trial                   domain.TrialTerms
	AllowedDomains          []string
	BlockedDomains          []string
	UnblockedDomains        []string
	PerAddressBeginsPerHour int
	PerAddressTrialsPerDay  int
	GlobalTrialsPerHour     int
	GlobalTrialsPerDay      int
	TermsURL                string
	TermsVersion            string
	OperatorContact         string
	UpdatedAt               time.Time
	UpdatedBy               *domain.UserID
}

// SignUpSettingsStore reads and writes the settings row.
type SignUpSettingsStore interface {
	GetSignUpSettings(ctx context.Context) (SignUpSettings, error)
	// UpdateSignUpSettings replaces the row only while its updated_at is
	// still ifUpdatedAt (the etag the caller read): ErrStale otherwise.
	// ErrInvalidInput when the row's constraints refuse it (for example
	// enabled without terms).
	UpdateSignUpSettings(ctx context.Context, s SignUpSettings, ifUpdatedAt time.Time) error
}

// SignUpThrottle counts sign-up attempts in fixed windows. Keys are
// digests (64 lowercase hex characters), never an address or an email.
type SignUpThrottle interface {
	// Hit adds one to key's count in bucket for the window starting at
	// windowStart, unless the count has already reached limit. It
	// reports whether the attempt was within the limit.
	Hit(ctx context.Context, keyDigest, bucket string, windowStart time.Time, limit int) (bool, error)
}

// TrialTenantParams is everything one sign-up creates. It has no role
// field: the new person is always the tenant's TENANT_ADMIN, with tenant
// scope, so creation can never grant a system-scope binding.
type TrialTenantParams struct {
	Tenant      domain.Tenant
	User        domain.User // no password: Google is the only credential
	PrincipalID shareddomain.PrincipalID
	Issuer      string
	Subject     string
	Trial       domain.Trial
	// Digests (64 lowercase hex characters) of the Google subject, the
	// canonical mailbox and the source address.
	SubjectDigest string
	MailboxDigest string
	SourceDigest  string
	EmailDomain   string
	TermsVersion  string
	// MaxTenants is the licence's tenant cap; 0 means no cap.
	MaxTenants int
	Now        time.Time
}

// TrialTenantCreator is the only repeatable tenant creation outside
// ProvisionTenant. Only the sign-up service holds it.
type TrialTenantCreator interface {
	// CreateTrialTenant creates the tenant, person, Google link,
	// membership, role binding, trial, outbound policy and audit entry
	// in one transaction. ErrEntitlementExceeded at the tenant cap,
	// ErrSignUpEmailExists and ErrSignUpAlreadyTrialled as above.
	CreateTrialTenant(ctx context.Context, p TrialTenantParams) error
	// TenantCount is the installation's tenant count, for the advisory
	// cap check before Google; CreateTrialTenant enforces the cap.
	TenantCount(ctx context.Context) (int, error)
}
