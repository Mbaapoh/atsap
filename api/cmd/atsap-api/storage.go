// Storage subcommands: operator-only platform KEK rotation run on the
// server itself, never reachable over the network (pbx-voicemail design D13).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"atsap-api/internal/config"
	identitydomain "atsap-api/internal/identity/domain"
	identitypostgres "atsap-api/internal/identity/postgres"
	pbxapp "atsap-api/internal/pbx/application"
	pbxpostgres "atsap-api/internal/pbx/postgres"
	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/envelope"
	"atsap-api/internal/recordingstore/keys"
	"atsap-api/internal/recordingstore/local"
	rspg "atsap-api/internal/recordingstore/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/acl"
	"atsap-api/internal/telephony/acl/ari"
	telephonyapp "atsap-api/internal/telephony/application"
)

const (
	defaultMediaPlayDir   = "/var/lib/atsapbx/media-play"
	mediaStagerSweepEvery = 10 * time.Minute
)

func runStorage(cfg config.Config) int {
	if len(os.Args) < 3 || os.Args[2] != "rewrap" {
		fmt.Fprintln(os.Stderr, "usage: atsap-api storage rewrap [-dry-run]")
		return 2
	}
	fs := flag.NewFlagSet("rewrap", flag.ExitOnError)
	dryRun := fs.Bool("dry-run", false, "report how many tenant keys would be re-wrapped without mutating")
	if err := fs.Parse(os.Args[3:]); err != nil {
		fmt.Fprintln(os.Stderr, "usage: atsap-api storage rewrap [-dry-run]")
		return 2
	}

	wrapper, err := envelope.LoadKeyringFromEnv(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot load storage keyring:", err)
		return 1
	}
	prevID := strings.TrimSpace(os.Getenv("ATSAPBX_STORAGE_KEK_PREVIOUS_ID"))
	if prevID == "" {
		fmt.Fprintln(os.Stderr, "ATSAPBX_STORAGE_KEK_PREVIOUS_ID is required for storage rewrap")
		return 2
	}

	ctx := context.Background()
	pool, err := corepostgres.Open(ctx, cfg.DatabaseURL, corepostgres.WithPasswordFile(cfg.DatabasePasswordFile))
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot open the database:", err)
		return 1
	}
	defer pool.Close()

	repo := &pgStorageKeyRepo{pool: pool}
	auditor := &storageAuditor{idStore: identitypostgres.NewStore(pool)}

	sum, err := keys.Rewrap(ctx, repo, wrapper, auditor, keys.RewrapOptions{
		PreviousID: prevID,
		DryRun:     *dryRun,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "storage rewrap failed:", err)
		return 1
	}
	fmt.Printf("storage rewrap: previous_id=%s current_id=%s dry_run=%t keys_found=%d keys_rewrapped=%d tenants_audited=%d\n",
		sum.PreviousID, sum.CurrentID, sum.DryRun, sum.KeysFound, sum.KeysRewrapped, sum.TenantsAudited)
	return 0
}

type pgStorageKeyRepo struct {
	pool *corepostgres.Pool
}

func (r *pgStorageKeyRepo) KeysWrappedBy(ctx context.Context, kekID string, limit int) ([]keys.KeyRef, error) {
	refs, err := rspg.KeysWrappedBy(ctx, r.pool, kekID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]keys.KeyRef, len(refs))
	for i, ref := range refs {
		out[i] = keys.KeyRef{TenantID: ref.TenantID, Version: ref.Version}
	}
	return out, nil
}

func (r *pgStorageKeyRepo) RewrapTenant(ctx context.Context, tenant shareddomain.TenantID, versions []uint32, prevID string, rewrapFn func(k keys.WrappedKey) (string, []byte, error), onAudit func(tx pgx.Tx, count int) error) (int, error) {
	rewrapped := 0
	err := r.pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		for _, ver := range versions {
			var (
				kekID   string
				wrapped []byte
			)
			err := tx.QueryRow(ctx, `
				SELECT kek_id, wrapped_key FROM tenant_storage_keys
				WHERE tenant_id = $1 AND version = $2 AND kek_id = $3
				FOR UPDATE`,
				tenant.String(), int32(ver), prevID).Scan(&kekID, &wrapped) //nolint:gosec // key versions are small positive integers
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			newID, newWrapped, err := rewrapFn(keys.WrappedKey{
				TenantID: tenant,
				Version:  ver,
				KEKID:    kekID,
				Wrapped:  wrapped,
			})
			if err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `
				UPDATE tenant_storage_keys
				SET kek_id = $3, wrapped_key = $4
				WHERE tenant_id = $1 AND version = $2 AND kek_id = $5`,
				tenant.String(), int32(ver), newID, newWrapped, prevID) //nolint:gosec // key versions are small positive integers
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 1 {
				rewrapped++
			}
		}
		if rewrapped > 0 && onAudit != nil {
			return onAudit(tx, rewrapped)
		}
		return nil
	})
	return rewrapped, err
}

type storageAuditor struct {
	idStore *identitypostgres.Store
}

func (a *storageAuditor) AppendAudit(ctx context.Context, tx pgx.Tx, ev recordingstore.AuditEvent) error {
	return a.idStore.AppendAuditTx(ctx, tx, identitydomain.AuditEntry{
		TenantID:     ev.TenantID,
		ActorID:      identitydomain.SystemActorID,
		ActorType:    identitydomain.ActorSystem,
		Action:       ev.Action,
		ResourceType: ev.ResourceType,
		ResourceID:   ev.ResourceID,
		BeforeState:  ev.Before,
		AfterState:   ev.After,
		CreatedAt:    ev.At,
	})
}

// wireVoicemailRuntime connects voicemail deposit sessions (pbx-voicemail 3.4)
// and, when the storage KEK and shared media-play tmpfs are present, constructs
// TmpfsMediaStager, cleans stale play-*.wav files on startup, starts its
// 10-minute safety sweep, and attaches it to callService (SPIKE-V1, D14).
func wireVoicemailRuntime(
	ctx context.Context,
	cfg config.Config,
	pool *corepostgres.Pool,
	ariClient *ari.Client,
	callService *telephonyapp.Service,
	pbxSvc *pbxapp.Service,
	logger *slog.Logger,
) (*pbxapp.Service, func(), error) {
	pbxSvc = pbxSvc.WithVoicemailDeposit(pbxapp.VoicemailDepositDeps{
		Counts:     pbxpostgres.NewVoicemailMessageStore(),
		Handoffs:   rspg.NewHandoffStore(),
		Spool:      acl.NewEngineSpoolAdapter(ariClient),
		DefaultRef: recordingstore.PlatformLocal,
		Logger:     logger,
	})

	cleanup := func() {}
	if strings.TrimSpace(os.Getenv("ATSAPBX_STORAGE_KEK")) == "" {
		return pbxSvc, cleanup, nil
	}

	wrapper, err := envelope.LoadKeyringFromEnv(os.Getenv)
	if err != nil {
		return nil, cleanup, fmt.Errorf("load storage keyring: %w", err)
	}
	localBackend, err := local.New(cfg.RecordingLocalDir)
	if err != nil {
		return nil, cleanup, fmt.Errorf("open local recording store: %w", err)
	}
	recStore, err := rspg.NewStore(rspg.StoreConfig{
		Pool:       pool,
		Wrapper:    wrapper,
		DefaultRef: recordingstore.PlatformLocal,
		Backends:   map[recordingstore.StoreRef]recordingstore.Backend{recordingstore.PlatformLocal: localBackend},
	})
	if err != nil {
		return nil, cleanup, fmt.Errorf("init recording store: %w", err)
	}

	playDir := strings.TrimSpace(os.Getenv("ATSAPBX_MEDIA_PLAY_DIR"))
	if playDir == "" {
		if info, statErr := os.Stat(defaultMediaPlayDir); statErr == nil && info.IsDir() {
			playDir = defaultMediaPlayDir
		}
	}
	if playDir == "" {
		return pbxSvc, cleanup, nil
	}

	stager, err := acl.NewTmpfsMediaStager(playDir, recStore)
	if err != nil {
		return nil, cleanup, fmt.Errorf("init tmpfs media stager: %w", err)
	}
	if removed, cleanErr := stager.CleanAll(); cleanErr != nil {
		logger.Warn("media stager startup cleanup failed", "error", cleanErr)
	} else if removed > 0 {
		logger.Info("media stager startup cleanup removed stale files", "count", removed)
	}
	callService.SetMediaStager(stager)
	go runMediaStagerSweep(ctx, stager, logger)
	return pbxSvc, func() { _ = stager.Close() }, nil
}

func runMediaStagerSweep(ctx context.Context, stager *acl.TmpfsMediaStager, logger *slog.Logger) {
	ticker := time.NewTicker(mediaStagerSweepEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := stager.Sweep(0); err != nil {
				logger.Warn("media stager sweep failed", "error", err)
			}
		}
	}
}
