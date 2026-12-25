package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/licensing/confirmer"
	licensingdomain "atsap-api/internal/licensing/domain"
	licensingports "atsap-api/internal/licensing/ports"
)

// Spec licensing/entitlement-grace, requirement "The confirmer is
// selected by configuration and an unknown one refuses to start"
// (design D3 of licensing-daily-confirmation).

// nopStore satisfies licensingports.Store; newConfirmer only wires it
// into the confirmer and never reads it.
type nopStore struct{ licensingports.Store }

func fixedNow() time.Time { return time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC) }

// Scenario: The local confirmer is the default.
func TestNewConfirmer_DefaultsToLocal(t *testing.T) {
	for _, name := range []string{"", "local"} {
		t.Run("name="+name, func(t *testing.T) {
			c, err := newConfirmer(name, nopStore{}, licensingdomain.NewKeySet(), fixedNow)
			require.NoError(t, err)
			assert.IsType(t, &confirmer.Local{}, c)
		})
	}
}

// Scenario: An unknown confirmer fails startup.
func TestNewConfirmer_UnknownNameFails(t *testing.T) {
	for _, name := range []string{"remote", "Local", "lcoal"} {
		t.Run("name="+name, func(t *testing.T) {
			c, err := newConfirmer(name, nopStore{}, licensingdomain.NewKeySet(), fixedNow)
			require.Error(t, err)
			assert.Nil(t, c)
			assert.Contains(t, err.Error(), "LICENSING_CONFIRMER")
			assert.Contains(t, err.Error(), name, "the error repeats the bad value")
			assert.Contains(t, err.Error(), "local", "the error names the accepted values")
		})
	}
}
