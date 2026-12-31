package main

import (
	"context"
	"log/slog"

	pbxapp "atsap-api/internal/pbx/application"
	pbxports "atsap-api/internal/pbx/ports"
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

// mailboxLamp publishes a mailbox's counts to the media engine right
// after a count-changing commit: a console save, mark-new or delete, a
// phone retrieval action, a retention expiry (design D8). The three
// paths take the same SetMailboxCounts shape under two port names. A
// failed publish is logged by the caller; the 60 s reconciler then
// republishes, because migration 0052 makes every message change touch
// the mailbox's updated_at.
type mailboxLamp struct {
	pub *acl.MailboxPublisher
}

var (
	_ pbxports.VoicemailMWISetter    = mailboxLamp{}
	_ pbxports.VoicemailMWIPublisher = mailboxLamp{}
)

func newMailboxLamp(client *ari.Client) mailboxLamp {
	return mailboxLamp{pub: acl.NewMailboxPublisher(client)}
}

// SetMailboxCounts implements both ports over the ARI mailbox publisher.
func (l mailboxLamp) SetMailboxCounts(ctx context.Context, mailboxName string, newCount, savedCount int) error {
	return l.pub.Set(ctx, mailboxName, newCount, savedCount)
}
