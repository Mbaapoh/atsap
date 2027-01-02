package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"atsap-api/internal/config"
	identityoidc "atsap-api/internal/identity/acl/oidc"
	identityapp "atsap-api/internal/identity/application"
	identitydomain "atsap-api/internal/identity/domain"
	identityports "atsap-api/internal/identity/ports"
	identitypostgres "atsap-api/internal/identity/postgres"
	"atsap-api/internal/mail"
	pbxapp "atsap-api/internal/pbx/application"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// newIdentity builds the identity service the same way for the server,
// bootstrap and the admin CLI: one token issuer with the current and any
// previous signing keys (D-66), the Postgres store, and mail when SMTP is
// configured (design D10).
func newIdentity(ctx context.Context, cfg config.Config, pool *corepostgres.Pool, tenantCap identityports.TenantCap, logger *slog.Logger) (*identityapp.Service, *identitypostgres.Store, error) {
	key, err := identityapp.TokenKeyFromHex(cfg.JWTPrivateKeyHex)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid ATSAPBX_JWT_KEY: %w", err)
	}
	issuer, err := identityapp.NewTokenIssuer(key, identityapp.DefaultTokenLifetime)
	if err != nil {
		return nil, nil, fmt.Errorf("build token issuer: %w", err)
	}
	previous, err := identityapp.PreviousKeysFromHex(cfg.JWTPreviousKeysHex)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid ATSAPBX_JWT_PREVIOUS_KEYS: %w", err)
	}
	if issuer, err = issuer.WithPreviousKeys(previous...); err != nil {
		return nil, nil, fmt.Errorf("invalid ATSAPBX_JWT_PREVIOUS_KEYS: %w", err)
	}

	store := identitypostgres.NewStore(pool)
	svc := identityapp.NewService(identityapp.StoresOf(store), tenantCap, identityapp.NewPasswordHasher(), issuer, logger)

	var mailer identityports.Mailer
	if cfg.SMTPAddr != "" {
		sender, err := mail.New(mail.Config{
			Addr: cfg.SMTPAddr, From: cfg.SMTPFrom, User: cfg.SMTPUser, Password: cfg.SMTPPassword,
			Insecure: cfg.SMTPInsecure,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("smtp: %w", err)
		}
		mailer = sender
		if cfg.SMTPInsecure {
			logger.Warn("ATSAPBX_SMTP_INSECURE is set: mail may be sent without TLS. Dev rig only.")
		}
	} else {
		logger.Warn("ATSAPBX_SMTP_ADDR is not set: password-reset and invitation mail will not be sent")
	}
	svc = svc.WithMailer(mailer, cfg.ConsoleURL)
	if cfg.GoogleOIDCClientID != "" && cfg.GoogleOIDCClientSecretFile != "" && cfg.GoogleOIDCRedirectURL != "" {
		// The secret is a file OpenBao's Agent renders, possibly after
		// this process starts and again on rotation: the client reads it
		// on use, so Google turns on once it appears, without a restart.
		google := identityoidc.NewReloading(identityoidc.ReloadingConfig{
			Issuer: cfg.GoogleOIDCIssuer, ClientID: cfg.GoogleOIDCClientID,
			RedirectURL: cfg.GoogleOIDCRedirectURL, SecretFile: cfg.GoogleOIDCClientSecretFile, Logger: logger,
		})
		if !google.Warm(ctx) {
			logger.Warn("google sign-in not available yet: waiting for the client secret file",
				"event", "google_secret_pending", "secret_file", cfg.GoogleOIDCClientSecretFile)
		}
		svc = svc.WithGoogle(google, cfg.GoogleOIDCIssuer)
	} else if cfg.GoogleOIDCClientID != "" && cfg.GoogleOIDCClientSecret != "" && cfg.GoogleOIDCRedirectURL != "" {
		google, err := identityoidc.New(ctx, identityoidc.Config{
			Issuer: cfg.GoogleOIDCIssuer, ClientID: cfg.GoogleOIDCClientID,
			ClientSecret: cfg.GoogleOIDCClientSecret, RedirectURL: cfg.GoogleOIDCRedirectURL,
		})
		if err != nil {
			// A misconfigured or unreachable provider disables Google rather
			// than taking password sign-in down with it.
			logger.Error("google sign-in disabled", "error", err)
		} else {
			svc = svc.WithGoogle(google, cfg.GoogleOIDCIssuer)
		}
	}
	// Self sign-up (D-111) is off until a platform administrator turns it
	// on in Settings; without Google it stays unavailable.
	svc = svc.WithSignUp(store, store, store)
	// The trial lifecycle and its sweeper (self-signup-google design D4).
	svc = svc.WithTrials(store)
	return svc, store, nil
}

// tenantStatusRelay tells pbx when a tenant's status changes, so a
// suspended tenant's endpoints are projected as disabled (design D7).
// pbx is wired after identity, so the relay is set once it exists, before
// anything serves.
type tenantStatusRelay struct{ pbx *pbxapp.Service }

func (r *tenantStatusRelay) TenantStatusChanged(ctx context.Context, tenant shareddomain.TenantID, _ identitydomain.TenantStatus) error {
	if r.pbx == nil {
		return errors.New("pbx is not wired yet")
	}
	return r.pbx.ReprojectTenant(ctx, tenant)
}

// countExtensions counts a tenant's extensions through pbx, for the Trials
// view (self-signup-google task 3.4).
func (r *tenantStatusRelay) countExtensions(ctx context.Context, tenant shareddomain.TenantID) (int, error) {
	if r.pbx == nil {
		return 0, errors.New("pbx is not wired yet")
	}
	return r.pbx.CountExtensions(ctx, tenant)
}

// extensionCounter is countExtensions as identity's port.
func (r *tenantStatusRelay) extensionCounter() identityports.ExtensionCounter {
	return identityports.ExtensionCounterFunc(r.countExtensions)
}

// noTenantCap is for operator commands that never provision past the
// first tenant.
var noTenantCap = identityports.TenantCapFunc(func(context.Context) (int, error) { return 0, nil })
