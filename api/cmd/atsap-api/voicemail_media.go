package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"atsap-api/internal/config"
	identityapp "atsap-api/internal/identity/application"
	identitypostgres "atsap-api/internal/identity/postgres"
	pbxapp "atsap-api/internal/pbx/application"
	pbxpostgres "atsap-api/internal/pbx/postgres"
	pbxrpc "atsap-api/internal/pbx/rpc"
	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/envelope"
	"atsap-api/internal/recordingstore/local"
	rspg "atsap-api/internal/recordingstore/postgres"
)

// wireVoicemailMessages attaches the slice-4 VoicemailMessageService RPCs to
// pbxHandler and mounts the signed HTTP playback route /media/rec/{token}
// onto handlers when the storage keyring and media signing key are present
// (pbx-voicemail task 4.4, design D5, D14).
//
// When ATSAPBX_STORAGE_KEK is configured, ATSAPBX_MEDIA_SIGNING_KEY is
// required and validated at startup (failing hard if missing or invalid).
func wireVoicemailMessages(
	cfg config.Config,
	pool *corepostgres.Pool,
	identitySvc *identityapp.Service,
	identityStore *identitypostgres.Store,
	pbxHandler *pbxrpc.PbxHandler,
	handlers map[string]http.Handler,
	logger *slog.Logger,
) (*pbxrpc.PbxHandler, error) {
	if strings.TrimSpace(os.Getenv("ATSAPBX_STORAGE_KEK")) == "" {
		return pbxHandler, nil
	}
	mediaKey, err := cfg.MediaSigningKey()
	if err != nil {
		return nil, fmt.Errorf("voicemail media signing key: %w", err)
	}
	signer, err := recordingstore.NewTokenSigner(mediaKey, time.Now)
	if err != nil {
		return nil, fmt.Errorf("init media token signer: %w", err)
	}
	wrapper, err := envelope.LoadKeyringFromEnv(os.Getenv)
	if err != nil {
		return nil, fmt.Errorf("load storage keyring for voicemail media: %w", err)
	}
	localBackend, err := local.New(cfg.RecordingLocalDir)
	if err != nil {
		return nil, fmt.Errorf("open local recording store for voicemail media: %w", err)
	}
	recStore, err := rspg.NewStore(rspg.StoreConfig{
		Pool:       pool,
		Wrapper:    wrapper,
		DefaultRef: recordingstore.PlatformLocal,
		Backends:   map[recordingstore.StoreRef]recordingstore.Backend{recordingstore.PlatformLocal: localBackend},
		Signer:     recordingstore.SignedURLFunc(signer),
	})
	if err != nil {
		return nil, fmt.Errorf("init recording store for voicemail media: %w", err)
	}
	msgStore := pbxpostgres.NewVoicemailMessageStore()
	msgSvc := pbxapp.NewVoicemailMessageService(pool, pbxapp.VoicemailMessageDeps{
		Messages:  msgStore,
		Mailboxes: pbxpostgres.NewMailboxStore(),
		Settings:  pbxpostgres.NewVoicemailSettingsStore(),
		Signer:    recStore,
		Authz:     identitySvc,
		Audit:     identityStore,
		Outbox:    pbxpostgres.NewOutboxStore(),
		Logger:    logger,
	})
	mediaHandler := recordingstore.NewMediaHandler(
		recStore,
		signer,
		map[string]recordingstore.NamespaceAuthorizer{
			"voicemail": pbxapp.NewVoicemailNamespaceAuthorizer(pool, msgStore),
		},
		logger,
	)
	handlers[recordingstore.MediaRoutePrefix] = mediaHandler
	return pbxHandler.WithLogger(logger).WithVoicemailMessages(msgSvc), nil
}

func connectAMI(ctx context.Context, client interface{ Connect(context.Context) error }, logger *slog.Logger) {
	for {
		if err := client.Connect(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			logger.Warn("ami: connection lost, retrying", "error", err)
			time.Sleep(5 * time.Second)
			continue
		}
	}
}
