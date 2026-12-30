package domain_test

import (
	"errors"
	"strings"
	"testing"

	"atsap-api/internal/identity/domain"
)

func TestSignUpPolicy_CompanyName(t *testing.T) {
	var p domain.SignUpPolicy
	cases := []struct {
		name, in, want string
		err            error
	}{
		{"empty", "", "", domain.ErrSignUpCompanyName},
		{"only spaces", "   \t ", "", domain.ErrSignUpCompanyName},
		{"trimmed", "  Acme Dental  ", "Acme Dental", nil},
		{"100 runes", strings.Repeat("é", 100), strings.Repeat("é", 100), nil},
		{"101 runes", strings.Repeat("é", 101), "", domain.ErrSignUpCompanyName},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := p.CompanyName(c.in)
			if !errors.Is(err, c.err) || got != c.want {
				t.Fatalf("CompanyName(%q) = %q, %v; want %q, %v", c.in, got, err, c.want, c.err)
			}
		})
	}
}

func TestSignUpPolicy_TermsVersionMustMatch(t *testing.T) {
	p := domain.SignUpPolicy{TermsVersion: "2026-12"}
	if err := p.CheckTerms("2026-12"); err != nil {
		t.Fatalf("current version refused: %v", err)
	}
	for _, v := range []string{"", "2026-11"} {
		if err := p.CheckTerms(v); !errors.Is(err, domain.ErrSignUpTerms) {
			t.Fatalf("CheckTerms(%q) = %v; want ErrSignUpTerms", v, err)
		}
	}
	if err := (domain.SignUpPolicy{}).CheckTerms(""); !errors.Is(err, domain.ErrSignUpTerms) {
		t.Fatalf("no current terms must refuse, got %v", err)
	}
}

func TestSignUpPolicy_SeededDisposableBlocked(t *testing.T) {
	var p domain.SignUpPolicy
	for _, e := range []string{"x@mailinator.com", "X@YOPMAIL.COM", "x@guerrillamail.com"} {
		if err := p.CheckDomain(e); !errors.Is(err, domain.ErrSignUpDomainBlocked) {
			t.Fatalf("CheckDomain(%q) = %v; want blocked", e, err)
		}
	}
	if err := p.CheckDomain("ana@example.cm"); err != nil {
		t.Fatalf("ordinary domain refused: %v", err)
	}
	// Operator additions and removals: (seeded ∪ Blocked) \ Unblocked.
	p = domain.SignUpPolicy{Blocked: []string{"Spam.Example"}, Unblocked: []string{"yopmail.com"}}
	if err := p.CheckDomain("a@spam.example"); !errors.Is(err, domain.ErrSignUpDomainBlocked) {
		t.Fatalf("operator block not applied: %v", err)
	}
	if err := p.CheckDomain("a@yopmail.com"); err != nil {
		t.Fatalf("operator unblock not applied: %v", err)
	}
	if err := p.CheckDomain("not-an-email"); !errors.Is(err, domain.ErrInvalidEmail) {
		t.Fatalf("invalid email: %v", err)
	}
}

func TestSignUpPolicy_AllowListFirst(t *testing.T) {
	p := domain.SignUpPolicy{Allowed: []string{"example.cm", "mailinator.com"}}
	if err := p.CheckDomain("a@gmail.com"); !errors.Is(err, domain.ErrSignUpDomainNotAllowed) {
		t.Fatalf("gmail.com with allow-list example.cm = %v; want not allowed", err)
	}
	if err := p.CheckDomain("a@example.cm"); err != nil {
		t.Fatalf("allowed domain refused: %v", err)
	}
	if err := p.CheckDomain("a@sales.example.cm"); err != nil {
		t.Fatalf("subdomain of an allowed domain refused: %v", err)
	}
	// Being allowed does not lift the block-list.
	if err := p.CheckDomain("a@mailinator.com"); !errors.Is(err, domain.ErrSignUpDomainBlocked) {
		t.Fatalf("allowed but seeded-blocked = %v; want blocked", err)
	}
}

func TestSignUpPolicy_ParentDomainMatches(t *testing.T) {
	var p domain.SignUpPolicy
	if err := p.CheckDomain("x@eu.mailinator.com"); !errors.Is(err, domain.ErrSignUpDomainBlocked) {
		t.Fatalf("subdomain of a blocked domain = %v; want blocked", err)
	}
	if err := p.CheckDomain("x@notmailinator.com.example"); errors.Is(err, domain.ErrSignUpDomainBlocked) {
		// notmailinator.com is seeded, but notmailinator.com.example is a different domain.
		t.Fatalf("suffix-only match must not block")
	}
	if err := p.CheckDomain("x@xmailinator.com"); err != nil {
		t.Fatalf("a domain that only ends with a blocked name was refused: %v", err)
	}
}

func TestDisposableList_NeverHoldsMajorProviders(t *testing.T) {
	seeded := map[string]bool{}
	for _, d := range domain.SeededDisposableDomains() {
		if d != strings.ToLower(strings.TrimSpace(d)) || !strings.Contains(d, ".") {
			t.Fatalf("malformed entry %q", d)
		}
		seeded[d] = true
	}
	if len(seeded) < 150 {
		t.Fatalf("seeded list has %d entries; expected about 200", len(seeded))
	}
	for _, d := range []string{
		"gmail.com", "googlemail.com", "outlook.com", "hotmail.com", "live.com", "msn.com",
		"yahoo.com", "icloud.com", "me.com", "aol.com", "proton.me", "protonmail.com",
		"gmx.com", "gmx.de", "mail.com", "yandex.com", "zoho.com", "orange.fr", "web.de",
	} {
		if seeded[d] {
			t.Errorf("major provider %s is on the seeded block-list", d)
		}
		if err := (domain.SignUpPolicy{}).CheckDomain("someone@" + d); err != nil {
			t.Errorf("CheckDomain(%s) = %v", d, err)
		}
	}
}
