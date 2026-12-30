package domain

import "strings"

// CanonicalMailbox returns the form used to recognise one mailbox behind
// many addresses (design D1): lower case, the local part's +tag removed,
// and for gmail.com and googlemail.com the dots removed and the domain
// mapped to gmail.com. It is only ever stored as a digest; the person's
// email stays as Google returned it.
func CanonicalMailbox(email string) (string, error) {
	norm, err := NormalizeEmail(email)
	if err != nil {
		return "", err
	}
	local, dom, _ := strings.Cut(norm, "@")
	if i := strings.IndexByte(local, '+'); i >= 0 {
		local = local[:i]
	}
	if dom == "googlemail.com" {
		dom = "gmail.com"
	}
	if dom == "gmail.com" {
		local = strings.ReplaceAll(local, ".", "")
	}
	if local == "" {
		return "", ErrInvalidEmail
	}
	return local + "@" + dom, nil
}
