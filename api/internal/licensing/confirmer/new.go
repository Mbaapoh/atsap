package confirmer

import (
	"fmt"
	"time"

	"atsap-api/internal/licensing/domain"
	"atsap-api/internal/licensing/ports"
)

// New selects the EntitlementConfirmer named by LICENSING_CONFIRMER
// (D-102). Empty means the default, "local"; anything else is refused so
// a typo never runs without confirmation.
func New(name string, store ports.Store, keys domain.KeySet, now func() time.Time) (ports.EntitlementConfirmer, error) {
	switch name {
	case "", "local":
		return NewLocal(store, keys, now), nil
	default:
		return nil, fmt.Errorf("LICENSING_CONFIRMER %q is not supported; accepted values: local", name)
	}
}
