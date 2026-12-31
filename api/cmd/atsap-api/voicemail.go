package main

import (
	"context"
	"fmt"
	"log/slog"

	"atsap-api/internal/config"
	identitypostgres "atsap-api/internal/identity/postgres"
	"atsap-api/internal/mail"
	pbxapp "atsap-api/internal/pbx/application"
	pbxports "atsap-api/internal/pbx/ports"
	pbxpostgres "atsap-api/internal/pbx/postgres"
	corepostgres "atsap-api/internal/postgres"
)

// newVoicemailMailer wires internal/mail to pbx's narrow VoicemailMailer
// port (pbx-voicemail design D7, task 6.2). Returns nil when SMTP is not
// configured so the notifier does not burn attempts on an unconfigured rig.
func newVoicemailMailer(cfg config.Config, logger *slog.Logger) (pbxports.VoicemailMailer, error) {
	if cfg.SMTPAddr == "" {
		logger.Warn("ATSAPBX_SMTP_ADDR is not set: voicemail email notices will not be sent")
		return nil, nil
	}
	sender, err := mail.New(mail.Config{
		Addr:     cfg.SMTPAddr,
		From:     cfg.SMTPFrom,
		User:     cfg.SMTPUser,
		Password: cfg.SMTPPassword,
		Insecure: cfg.SMTPInsecure,
	})
	if err != nil {
		return nil, fmt.Errorf("voicemail mailer: %w", err)
	}
	return sender, nil
}

// startVoicemailNotifier starts the voicemail email notice worker when SMTP
// is configured (pbx-voicemail design D7, task 6.2).
func startVoicemailNotifier(ctx context.Context, cfg config.Config, pool *corepostgres.Pool, identityStore *identitypostgres.Store, logger *slog.Logger) error {
	mailer, err := newVoicemailMailer(cfg, logger)
	if err != nil {
		return err
	}
	if mailer == nil {
		return nil
	}
	notifier := pbxapp.NewVoicemailNotifier(pool, pbxapp.VoicemailNotifierDeps{
		Scanner:    pbxpostgres.NewVoicemailScanStore(pool),
		Notices:    pbxpostgres.NewVoicemailMessageStore(),
		Mailboxes:  pbxpostgres.NewMailboxStore(),
		Principals: identityStore,
		Zones:      identityStore,
		Mailer:     mailer,
		ConsoleURL: cfg.ConsoleURL,
		Logger:     logger,
	})
	logger.Info("voicemail notifier started", "interval", pbxapp.VoicemailNotifyInterval.String())
	go notifier.Run(ctx, pbxapp.VoicemailNotifyInterval)
	return nil
}

// startVoicemailWorkers starts the voicemail background workers: email
// notices (when SMTP is configured) and retention expiry (task 6.2, 6.3).
// audio is the recording store the sweeper deletes purged audio through;
// it is nil when no storage KEK is set, and the purge step is then
// skipped. lamp publishes the mailbox's counts after an expiry.
func startVoicemailWorkers(ctx context.Context, cfg config.Config, pool *corepostgres.Pool, identityStore *identitypostgres.Store,
	audio pbxports.VoicemailAudioDeleter, lamp pbxports.VoicemailMWIPublisher, logger *slog.Logger) error {
	if err := startVoicemailNotifier(ctx, cfg, pool, identityStore, logger); err != nil {
		return err
	}
	retention := pbxapp.NewVoicemailRetentionSweeper(pool, pbxapp.VoicemailRetentionDeps{
		Scanner: pbxpostgres.NewVoicemailScanStore(pool),
		Store:   pbxpostgres.NewVoicemailMessageStore(),
		Audit:   identityStore,
		Outbox:  pbxpostgres.NewOutboxStore(),
		Audio:   audio,
		MWI:     lamp,
		Logger:  logger,
	})
	logger.Info("voicemail retention sweeper started", "interval", pbxapp.VoicemailRetentionInterval.String())
	go retention.Run(ctx, pbxapp.VoicemailRetentionInterval)
	return nil
}
