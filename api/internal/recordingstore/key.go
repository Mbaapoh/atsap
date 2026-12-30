package recordingstore

import (
	"fmt"
	"strings"

	"github.com/google/uuid"

	shareddomain "atsap-api/internal/shared/domain"
)

// Greeting kinds accepted in voicemail greeting keys (design D6, D11).
const (
	GreetingUnavailable = "unavailable"
	GreetingBusy        = "busy"
	GreetingName        = "name"
	GreetingTemporary   = "temporary"
)

// Key is an opaque, traversal-proof object key built only by constructors
// that take typed IDs and fixed vocabulary words (design D11). Every
// segment is a UUID or fixed word, never a person name, phone number or
// caller-supplied path.
type Key struct {
	tenant    shareddomain.TenantID
	namespace string
	path      string
}

// VoicemailMessageKey returns <tenant>/voicemail/<mailbox>/<message>.
func VoicemailMessageKey(tenant shareddomain.TenantID, mailboxID, messageID uuid.UUID) Key {
	return Key{
		tenant:    tenant,
		namespace: "voicemail",
		path:      fmt.Sprintf("%s/voicemail/%s/%s", tenant.String(), mailboxID.String(), messageID.String()),
	}
}

// VoicemailGreetingKey returns <tenant>/voicemail/<mailbox>/greeting-<kind>-<id>.
func VoicemailGreetingKey(tenant shareddomain.TenantID, mailboxID uuid.UUID, kind string, greetingID uuid.UUID) (Key, error) {
	switch kind {
	case GreetingUnavailable, GreetingBusy, GreetingName, GreetingTemporary:
	default:
		return Key{}, fmt.Errorf("invalid greeting kind %q: %w", kind, ErrRefused)
	}
	return Key{
		tenant:    tenant,
		namespace: "voicemail",
		path:      fmt.Sprintf("%s/voicemail/%s/greeting-%s-%s", tenant.String(), mailboxID.String(), kind, greetingID.String()),
	}, nil
}

// ParseKey validates and reconstructs a Key persisted in the hand-off
// journal or returned by a backend listing. Only canonical UUID-segmented
// keys owned by tenant are accepted.
func ParseKey(tenant shareddomain.TenantID, raw string) (Key, error) {
	parts := strings.Split(raw, "/")
	if len(parts) != 4 || parts[0] != tenant.String() {
		return Key{}, fmt.Errorf("invalid recording key %q for tenant: %w", raw, ErrRefused)
	}
	if parts[1] != "voicemail" {
		return Key{}, fmt.Errorf("unknown recording key namespace %q: %w", parts[1], ErrRefused)
	}
	mailboxID, err := uuid.Parse(parts[2])
	if err != nil {
		return Key{}, fmt.Errorf("invalid mailbox id in recording key: %w", ErrRefused)
	}
	if strings.HasPrefix(parts[3], "greeting-") {
		rest := strings.TrimPrefix(parts[3], "greeting-")
		kind, idStr, ok := strings.Cut(rest, "-")
		if !ok {
			return Key{}, fmt.Errorf("invalid greeting key %q: %w", raw, ErrRefused)
		}
		greetingID, err := uuid.Parse(idStr)
		if err != nil {
			return Key{}, fmt.Errorf("invalid greeting id in recording key: %w", ErrRefused)
		}
		return VoicemailGreetingKey(tenant, mailboxID, kind, greetingID)
	}
	messageID, err := uuid.Parse(parts[3])
	if err != nil {
		return Key{}, fmt.Errorf("invalid message id in recording key: %w", ErrRefused)
	}
	return VoicemailMessageKey(tenant, mailboxID, messageID), nil
}

// String returns the canonical slash-delimited key path.
func (k Key) String() string { return k.path }

// TenantID returns the tenant that owns k.
func (k Key) TenantID() shareddomain.TenantID { return k.tenant }

// Namespace returns the owning namespace (e.g. "voicemail").
func (k Key) Namespace() string { return k.namespace }

// IsZero reports whether k is uninitialized.
func (k Key) IsZero() bool { return k.path == "" }
