package main

import (
	"context"
	"log/slog"

	pbxapp "atsap-api/internal/pbx/application"
	pbxpostgres "atsap-api/internal/pbx/postgres"
	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/telephony/acl"
	"atsap-api/internal/telephony/acl/ari"
)

// startVoicemailMWI constructs the MWI publisher and reconciler (pbx-voicemail
// task 4.3, design D8) and starts the boot-time full publish plus the 60 s
// periodic reconciler in the background. It returns the *pbxapp.VoicemailMWI
// instance so count-changing paths (deposit, mark, delete, retrieval,
// retention) can call RunCountChange or PublishMailbox after commit.
func startVoicemailMWI(
	ctx context.Context,
	pool *corepostgres.Pool,
	ariClient *ari.Client,
	logger *slog.Logger,
) *pbxapp.VoicemailMWI {
	mwi := pbxapp.NewVoicemailMWI(pool, pbxapp.VoicemailMWIDeps{
		Store:     pbxpostgres.NewVoicemailMWIStore(),
		Scanner:   pbxpostgres.NewVoicemailMWIScanner(pool),
		Publisher: acl.NewMailboxPublisher(ariClient),
		Logger:    logger,
	})
	go mwi.Run(ctx)
	return mwi
}
