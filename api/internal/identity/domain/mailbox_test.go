package domain_test

import (
	"errors"
	"testing"

	"atsap-api/internal/identity/domain"
)

func TestCanonicalMailbox(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"case", "Ana.Ngu@Example.CM", "ana.ngu@example.cm"},
		{"+tag", "ana+trial2@example.cm", "ana@example.cm"},
		{"dots kept outside gmail", "a.n.a@example.cm", "a.n.a@example.cm"},
		{"gmail dots", "A.n.A@gmail.com", "ana@gmail.com"},
		{"gmail dots and tag", "a.na+x@gmail.com", "ana@gmail.com"},
		{"googlemail", "a.na@googlemail.com", "ana@gmail.com"},
		{"trimmed", "  ana@example.cm ", "ana@example.cm"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := domain.CanonicalMailbox(c.in)
			if err != nil || got != c.want {
				t.Fatalf("CanonicalMailbox(%q) = %q, %v; want %q", c.in, got, err, c.want)
			}
		})
	}
	for _, bad := range []string{"", "nope", "+tag@example.cm", "...@gmail.com"} {
		if _, err := domain.CanonicalMailbox(bad); !errors.Is(err, domain.ErrInvalidEmail) {
			t.Fatalf("CanonicalMailbox(%q) = %v; want ErrInvalidEmail", bad, err)
		}
	}
}
