package domain

import (
	_ "embed"
	"errors"
	"strings"
	"unicode/utf8"
)

// Self sign-up refusals decided by policy alone (design D1, D9). The
// application maps each to the spec's text and to a refusal reason code.
var (
	// ErrSignUpCompanyName: "Enter your company name (up to 100 characters)".
	ErrSignUpCompanyName = errors.New("company name is empty or longer than 100 characters")
	// ErrSignUpTerms: "Accept the terms to continue". Also used when the
	// terms changed while the page was open (the version no longer matches).
	ErrSignUpTerms = errors.New("the current terms were not accepted")
	// ErrSignUpDomainNotAllowed: "Sign-up isn't open to this email domain".
	ErrSignUpDomainNotAllowed = errors.New("email domain is not on the sign-up allow-list")
	// ErrSignUpDomainBlocked: "Use a work or personal email that isn't temporary".
	ErrSignUpDomainBlocked = errors.New("email domain is blocked for sign-up")
)

// MaxCompanyNameRunes bounds the company name a visitor gives (the
// `signup_company VARCHAR(100)` column).
const MaxCompanyNameRunes = 100

//go:embed disposable_domains.txt
var disposableDomainsFile string

// seededBlocked is the embedded disposable-mail list, parsed once.
var seededBlocked = parseDomainList(disposableDomainsFile)

// SeededDisposableDomains returns a copy of the embedded block-list.
func SeededDisposableDomains() []string {
	out := make([]string, 0, len(seededBlocked))
	for d := range seededBlocked {
		out = append(out, d)
	}
	return out
}

func parseDomainList(file string) map[string]struct{} {
	set := make(map[string]struct{})
	for _, line := range strings.Split(file, "\n") {
		line = strings.ToLower(strings.TrimSpace(line))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		set[line] = struct{}{}
	}
	return set
}

// SignUpPolicy is the installation's sign-up rules that need no I/O: the
// company name, the terms version, and the domain lists. The effective
// block-list is (seeded ∪ Blocked) \ Unblocked. When Allowed is not
// empty it is checked first, and a domain not on it is refused whatever
// the block-list says.
type SignUpPolicy struct {
	TermsVersion string
	Allowed      []string
	Blocked      []string
	Unblocked    []string
}

// CompanyName trims the visitor's company name and checks it is 1 to 100
// characters (runes, not bytes).
func (SignUpPolicy) CompanyName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" || utf8.RuneCountInString(name) > MaxCompanyNameRunes {
		return "", ErrSignUpCompanyName
	}
	return name, nil
}

// CheckTerms refuses a sign-up whose accepted terms version is not the
// installation's current one. An installation without terms cannot have
// sign-up on (UpdateSignUpSettings refuses it), so an empty current
// version refuses too.
func (p SignUpPolicy) CheckTerms(accepted string) error {
	if p.TermsVersion == "" || accepted != p.TermsVersion {
		return ErrSignUpTerms
	}
	return nil
}

// CheckDomain applies the allow-list, then the block-list, to the domain
// of a verified email. Each list entry matches the domain and its
// subdomains: a.b.c is tested as a.b.c, b.c and c.
func (p SignUpPolicy) CheckDomain(email string) error {
	norm, err := NormalizeEmail(email)
	if err != nil {
		return err
	}
	candidates := domainAndParents(EmailDomain(norm))
	if len(p.Allowed) > 0 && !anyIn(candidates, toSet(p.Allowed)) {
		return ErrSignUpDomainNotAllowed
	}
	unblocked := toSet(p.Unblocked)
	extra := toSet(p.Blocked)
	for _, d := range candidates {
		if _, ok := unblocked[d]; ok {
			continue
		}
		if _, ok := seededBlocked[d]; ok {
			return ErrSignUpDomainBlocked
		}
		if _, ok := extra[d]; ok {
			return ErrSignUpDomainBlocked
		}
	}
	return nil
}

// domainAndParents returns d followed by each parent domain.
func domainAndParents(d string) []string {
	out := []string{d}
	for {
		_, rest, ok := strings.Cut(d, ".")
		if !ok || rest == "" {
			return out
		}
		out = append(out, rest)
		d = rest
	}
}

func toSet(list []string) map[string]struct{} {
	set := make(map[string]struct{}, len(list))
	for _, d := range list {
		d = strings.ToLower(strings.TrimSpace(d))
		if d != "" {
			set[d] = struct{}{}
		}
	}
	return set
}

func anyIn(candidates []string, set map[string]struct{}) bool {
	for _, d := range candidates {
		if _, ok := set[d]; ok {
			return true
		}
	}
	return false
}
