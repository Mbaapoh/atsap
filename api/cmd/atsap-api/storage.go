// Storage subcommands: operator-only platform KEK rotation run on the
// server itself, never reachable over the network (pbx-voicemail design D13).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/config"
	identitydomain "atsap-api/internal/identity/domain"
	identitypostgres "atsap-api/internal/identity/postgres"
	pbxapp "atsap-api/internal/pbx/application"
	pbxdomain "atsap-api/internal/pbx/domain"
	pbxports "atsap-api/internal/pbx/ports"
	pbxpostgres "atsap-api/internal/pbx/postgres"
	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/envelope"
	"atsap-api/internal/recordingstore/handoff"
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

// wireVoicemailRuntime connects voicemail deposit sessions (pbx-voicemail 3.4),
// phone retrieval sessions (*97/*98 and flow voicemail_main, task 5.3), the
// recording hand-off worker (registering both voicemail deposit and
// voicemail_greeting completers when the storage KEK is configured), and, when
// the shared media-play tmpfs is present, constructs TmpfsMediaStager, cleans
// stale play-*.wav files on startup, starts its 10-minute safety sweep, and
// attaches it to callService (SPIKE-V1, D14).
func wireVoicemailRuntime(
	ctx context.Context,
	cfg config.Config,
	pool *corepostgres.Pool,
	idStore *identitypostgres.Store,
	ariClient *ari.Client,
	callService *telephonyapp.Service,
	pbxSvc *pbxapp.Service,
	logger *slog.Logger,
) (*pbxapp.Service, pbxports.VoicemailAudioDeleter, func(), error) {
	msgStore := pbxpostgres.NewVoicemailMessageStore()
	settingsStore := pbxpostgres.NewVoicemailSettingsStore()
	outboxStore := pbxpostgres.NewOutboxStore()
	handoffStore := rspg.NewHandoffStore()
	spoolAdapter := acl.NewEngineSpoolAdapter(ariClient)

	cleanup := func() {}
	var wakeHandoff func()
	// audio is the recording store the retention sweeper deletes voicemail
	// audio through (pbx-voicemail 6.3). It stays a nil interface, not a
	// nil pointer, when no storage KEK is set: the sweeper then skips the
	// purge step instead of calling a nil store.
	var audio pbxports.VoicemailAudioDeleter

	if strings.TrimSpace(os.Getenv("ATSAPBX_STORAGE_KEK")) != "" {
		wrapper, err := envelope.LoadKeyringFromEnv(os.Getenv)
		if err != nil {
			return nil, nil, cleanup, fmt.Errorf("load storage keyring: %w", err)
		}
		localBackend, err := local.New(cfg.RecordingLocalDir)
		if err != nil {
			return nil, nil, cleanup, fmt.Errorf("open local recording store: %w", err)
		}
		recStore, err := rspg.NewStore(rspg.StoreConfig{
			Pool:       pool,
			Wrapper:    wrapper,
			DefaultRef: recordingstore.PlatformLocal,
			Backends:   map[recordingstore.StoreRef]recordingstore.Backend{recordingstore.PlatformLocal: localBackend},
		})
		if err != nil {
			return nil, nil, cleanup, fmt.Errorf("init recording store: %w", err)
		}
		audio = recStore

		depositCompleter := pbxapp.NewVoicemailDepositCompleter(pool, pbxapp.VoicemailDepositCompleterDeps{
			Store:       pbxpostgres.NewVoicemailDepositAdapter(msgStore),
			Settings:    settingsStore,
			Outbox:      outboxStore,
			OnDeposited: depositLampHook(newMailboxLamp(ariClient), logger),
		})
		greetingCompleter := pbxapp.NewVoicemailGreetingCompleter(pool, msgStore, nil)
		worker := handoff.NewWorker(handoff.Config{
			Store:   recStore,
			Spool:   engineSpoolBridge{inner: spoolAdapter},
			Journal: &pgHandoffJournal{pool: pool, hs: handoffStore},
			Completers: map[string]recordingstore.Completer{
				pbxapp.VoicemailHandoffPurpose:         depositCompleter,
				pbxapp.VoicemailGreetingHandoffPurpose: greetingCompleter,
			},
			MinDurations: map[string]int{
				pbxapp.VoicemailHandoffPurpose: pbxdomain.MinDepositDurationMS,
			},
		})
		go worker.Run(ctx)
		wakeHandoff = worker.Wake

		playDir := strings.TrimSpace(os.Getenv("ATSAPBX_MEDIA_PLAY_DIR"))
		if playDir == "" {
			if info, statErr := os.Stat(defaultMediaPlayDir); statErr == nil && info.IsDir() {
				playDir = defaultMediaPlayDir
			}
		}
		if playDir != "" {
			stager, err := acl.NewTmpfsMediaStager(playDir, recStore)
			if err != nil {
				return nil, nil, cleanup, fmt.Errorf("init tmpfs media stager: %w", err)
			}
			if removed, cleanErr := stager.CleanAll(); cleanErr != nil {
				logger.Warn("media stager startup cleanup failed", "error", cleanErr)
			} else if removed > 0 {
				logger.Info("media stager startup cleanup removed stale files", "count", removed)
			}
			callService.SetMediaStager(stager)
			go runMediaStagerSweep(ctx, stager, logger)
			cleanup = func() { _ = stager.Close() }
		}
	}

	pbxSvc = pbxSvc.WithVoicemailDeposit(pbxapp.VoicemailDepositDeps{
		Counts:      msgStore,
		Handoffs:    handoffStore,
		Spool:       spoolAdapter,
		DefaultRef:  recordingstore.PlatformLocal,
		WakeHandoff: wakeHandoff,
		Logger:      logger,
	})
	pbxSvc = pbxSvc.WithVoicemailRetrieval(pbxapp.VoicemailRetrievalDeps{
		Messages:    msgStore,
		Settings:    settingsStore,
		Pins:        pbxpostgres.NewPhonePinStore(),
		Hasher:      pbxapp.NewPinHasher(),
		Audit:       idStore,
		Outbox:      outboxStore,
		Handoffs:    handoffStore,
		Spool:       spoolAdapter,
		DefaultRef:  recordingstore.PlatformLocal,
		WakeHandoff: wakeHandoff,
		Logger:      logger,
		MWI:         newMailboxLamp(ariClient),
	})
	return pbxSvc, audio, cleanup, nil
}

type engineSpoolBridge struct {
	inner *acl.EngineSpoolAdapter
}

func (b engineSpoolBridge) Open(ctx context.Context, name string) (io.ReadCloser, int64, error) {
	return b.inner.Open(ctx, name)
}

func (b engineSpoolBridge) Delete(ctx context.Context, name string) error {
	return b.inner.Delete(ctx, name)
}

func (b engineSpoolBridge) List(ctx context.Context, prefix string, olderThan time.Time) ([]handoff.SpoolEntry, error) {
	entries, err := b.inner.List(ctx, prefix, olderThan)
	if err != nil {
		return nil, err
	}
	out := make([]handoff.SpoolEntry, len(entries))
	for i, e := range entries {
		out[i] = handoff.SpoolEntry{Name: e.Name, Size: e.Size, ModifiedAt: e.ModifiedAt}
	}
	return out, nil
}

type pgHandoffJournal struct {
	pool *corepostgres.Pool
	hs   *rspg.HandoffStore
}

func (j *pgHandoffJournal) Due(ctx context.Context, limit int) ([]handoff.DueRef, error) {
	refs, err := rspg.DueHandoffs(ctx, j.pool, limit)
	if err != nil {
		return nil, err
	}
	out := make([]handoff.DueRef, len(refs))
	for i, r := range refs {
		out[i] = handoff.DueRef{TenantID: r.TenantID, ID: r.ID}
	}
	return out, nil
}

func (j *pgHandoffJournal) ProcessRow(ctx context.Context, ref handoff.DueRef, fn func(ctx context.Context, row handoff.Row, ops handoff.RowOps) error) (bool, error) {
	claimed := false
	err := j.pool.WithTenant(ctx, ref.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		var (
			h         rspg.Handoff
			rawTenant string
			rawRef    string
		)
		err := tx.QueryRow(ctx, `
			SELECT tenant_id, id, purpose, spool_name, storage_key, store_ref, meta,
				state, duration_ms, attempts, next_attempt_at, last_error, created_at, updated_at
			FROM recording_handoffs
			WHERE tenant_id = $1 AND id = $2
			FOR UPDATE SKIP LOCKED`,
			ref.TenantID.String(), ref.ID).Scan(
			&rawTenant, &h.ID, &h.Purpose, &h.SpoolName, &h.StorageKey, &rawRef, &h.Meta,
			&h.State, &h.DurationMS, &h.Attempts, &h.NextAttemptAt, &h.LastError, &h.CreatedAt, &h.UpdatedAt,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		claimed = true
		row := handoff.Row{
			TenantID:      ref.TenantID,
			ID:            h.ID,
			Purpose:       h.Purpose,
			SpoolName:     h.SpoolName,
			StorageKey:    h.StorageKey,
			StoreRef:      recordingstore.StoreRef(rawRef),
			Meta:          h.Meta,
			State:         h.State,
			DurationMS:    h.DurationMS,
			Attempts:      h.Attempts,
			NextAttemptAt: h.NextAttemptAt,
			CreatedAt:     h.CreatedAt,
			UpdatedAt:     h.UpdatedAt,
		}
		return fn(ctx, row, &pgHandoffRowOps{tx: tx, hs: j.hs, tenant: ref.TenantID, id: h.ID})
	})
	return claimed, err
}

type pgHandoffRowOps struct {
	tx     pgx.Tx
	hs     *rspg.HandoffStore
	tenant shareddomain.TenantID
	id     uuid.UUID
}

func (o *pgHandoffRowOps) MarkUploaded(ctx context.Context, _ recordingstore.StoreRef) error {
	return o.hs.MarkUploaded(ctx, o.tx, o.tenant, o.id, time.Now().UTC())
}

func (o *pgHandoffRowOps) MarkCommitted(ctx context.Context) error {
	return o.hs.MarkCommitted(ctx, o.tx, o.tenant, o.id, time.Now().UTC())
}

func (o *pgHandoffRowOps) MarkRetry(ctx context.Context, nextAttemptAt, _ time.Time, lastErr string) error {
	return o.hs.MarkRetry(ctx, o.tx, o.tenant, o.id, lastErr, nextAttemptAt, time.Now().UTC())
}

func (o *pgHandoffRowOps) MarkAlerted(context.Context, time.Time) error { return nil }

func (o *pgHandoffRowOps) DeleteRow(ctx context.Context) error {
	return o.hs.Delete(ctx, o.tx, o.tenant, o.id)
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
