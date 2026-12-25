package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"atsap-api/cmd/atsap-api/internal/wiring"
	licensingapp "atsap-api/internal/licensing/application"
	"atsap-api/internal/licensing/confirmer"
	licensingdomain "atsap-api/internal/licensing/domain"
	licensingports "atsap-api/internal/licensing/ports"
	licensingpg "atsap-api/internal/licensing/postgres"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// licenseAdapter satisfies telephony-core's narrow LicenseManager using
// licensing's full one.
//
// This file exists because the two contexts each define their own
// CapacityVerdict, and neither may import the other: identity and
// licensing are Tier-0 peers, and HLD 04 §10.1 gives licensing "may
// depend on: nothing" (LLD-08 §3.1). Merging the two interfaces would
// force exactly the import the matrix denies.
//
// So the translation lives here, in the composition root — the one place
// permitted to know both sides. It is four lines of field copying, which
// is the correct price for keeping a Tier-0 context free of a peer
// dependency, and it is why "just share the type" is not a
// simplification but a boundary violation.
type licenseAdapter struct {
	inner *licensingapp.Service
}

var _ telephonyports.LicenseManager = (*licenseAdapter)(nil)

func (a *licenseAdapter) ValidateCapacity(ctx context.Context, tenantID shareddomain.TenantID, callID string, channels int) (telephonyports.CapacityVerdict, error) {
	v, err := a.inner.ValidateCapacity(ctx, tenantID, callID, channels)
	if err != nil {
		return telephonyports.CapacityVerdict{}, err
	}
	return telephonyports.CapacityVerdict{
		Permitted: v.Permitted,
		// The reason crosses as a string. telephony-core records it on
		// the terminated call and emits it in telemetry; it never
		// interprets it, which is what keeps licensing's vocabulary out
		// of the call domain.
		Reason: string(v.Reason),
	}, nil
}

func (a *licenseAdapter) ReleaseCapacity(ctx context.Context, callID string) error {
	return a.inner.ReleaseCapacity(ctx, callID)
}

// MaxTenants satisfies identity's TenantCap port and MaxExtensions
// pbx-core's ExtensionCap port, both over the published entitlement.
//
// Each consumer gets a number and nothing else — never the edition —
// which is what keeps the commercial catalogue out of both contexts
// (license-provisioning-enforcement design D2). A read failure is
// returned, not defaulted, so provisioning fails closed.
func (a *licenseAdapter) MaxTenants(ctx context.Context) (int, error) {
	e, err := a.inner.Entitlement(ctx)
	if err != nil {
		return 0, err
	}
	return wiring.TenantCap(e)
}

func (a *licenseAdapter) MaxExtensions(ctx context.Context) (int, error) {
	e, err := a.inner.Entitlement(ctx)
	if err != nil {
		return 0, err
	}
	return wiring.ExtensionCap(e)
}

// newLicenseManager builds the licensing service and applies a licence
// supplied by configuration, if there is one.
//
// A token in ATSAPBX_LICENSE_TOKEN is how a compose stack, a Helm chart
// or a CI job activates an installation without a portal round trip
// (D-52 §10.5). Applying it is idempotent, which matters here more than
// anywhere: this runs on EVERY boot, and a re-application that refreshed
// the confirmation timestamp would restart the 7-day grace clock each
// time the process restarted, making the offline window unbounded
// (D-58).
//
// A bad token is fatal at startup, deliberately. An operator who set the
// variable meant to activate this installation; carrying on in Setup
// with no call path and a line in the log is the failure mode where
// somebody discovers it from a customer.
//
// keys are the trusted licence keys (run() passes TrustedKeys(); tests
// inject their own), and confirmerName selects the EntitlementConfirmer
// the daily confirmation consults (LICENSING_CONFIRMER, design D3).
func newLicenseManager(ctx context.Context, pool *corepostgres.Pool, keys licensingdomain.KeySet, token, confirmerName string, logger *slog.Logger) (*licenseAdapter, error) {
	store := licensingpg.NewStore(pool.Unwrap())
	c, err := newConfirmer(confirmerName, store, keys, func() time.Time { return time.Now().UTC() })
	if err != nil {
		return nil, err
	}
	svc := licensingapp.NewService(store, keys, logger).WithConfirmer(c)

	if token != "" {
		if err := svc.ApplyLicenseKey(ctx, token); err != nil {
			return nil, fmt.Errorf("apply ATSAPBX_LICENSE_TOKEN: %w", err)
		}
		logger.Info("licensing: licence applied from configuration")
	}

	e, err := svc.Entitlement(ctx)
	if err != nil {
		return nil, fmt.Errorf("read entitlement: %w", err)
	}
	// Said plainly at startup, because "no calls work" is otherwise a
	// mystery: a fresh installation is in Setup until a licence is
	// applied, and that is a state rather than a fault (D-52).
	logger.Info("licensing: entitlement in force",
		"state", string(e.State), "channels", e.Channels,
		"max_extensions", e.MaxExtensions, "max_tenants", e.MaxTenants)

	return &licenseAdapter{inner: svc}, nil
}

// newConfirmer selects the EntitlementConfirmer named by
// LICENSING_CONFIRMER (licensing-daily-confirmation D3). Empty means the
// default, "local"; anything else is refused so a typo never runs
// without confirmation.
func newConfirmer(name string, store licensingports.Store, keys licensingdomain.KeySet, now func() time.Time) (licensingports.EntitlementConfirmer, error) {
	switch name {
	case "", "local":
		return confirmer.NewLocal(store, keys, now), nil
	default:
		return nil, fmt.Errorf("LICENSING_CONFIRMER %q is not supported; accepted values: local", name)
	}
}

// startLicenceConfirmation runs the daily entitlement confirmation in
// its own goroutine (design D4): once now, then every interval, until
// ctx is cancelled. The returned channel closes when the worker stops.
// No telephony code calls it and it holds no lock the capacity path
// takes (AC-06.3).
func startLicenceConfirmation(ctx context.Context, lm *licenseAdapter, interval time.Duration, logger *slog.Logger) <-chan struct{} {
	done := make(chan struct{})
	worker := licensingapp.NewConfirmationWorker(lm.inner, logger)
	go func() {
		defer close(done)
		worker.Run(ctx, interval)
	}()
	return done
}
