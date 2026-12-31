package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	pbxapp "atsap-api/internal/pbx/application"
	pbxdomain "atsap-api/internal/pbx/domain"
	pbxports "atsap-api/internal/pbx/ports"
	pbxpostgres "atsap-api/internal/pbx/postgres"
	corepostgres "atsap-api/internal/postgres"
	shareddomain "atsap-api/internal/shared/domain"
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

// lampTimeout bounds one publish. The console and the phone retrieval
// session publish inline after their commit, so a slow or hung engine
// must not hold a person's request for the ARI client's full timeout; a
// publish that times out is repaired by the 60 s reconciler.
const lampTimeout = 2 * time.Second

// mailboxLamp publishes a mailbox's counts to the media engine right
// after a count-changing commit: a deposit, a console save, mark-new or
// delete, a phone retrieval action, a retention expiry (design D8). The
// paths take the same SetMailboxCounts shape under two port names. A
// failed publish is logged by the caller; the 60 s reconciler then
// republishes, because every message change touches the mailbox's
// updated_at (the deposit completer itself, migration 0052 otherwise).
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
	ctx, cancel := context.WithTimeout(ctx, lampTimeout)
	defer cancel()
	return l.pub.Set(ctx, mailboxName, newCount, savedCount)
}

// depositLampHook is the deposit completer's OnDeposited hook: it runs in
// the hand-off worker after the new message commits, so the lamp lights
// within the spec's 10 s of the message being stored, with no person's
// request waiting on it.
func depositLampHook(lamp pbxports.VoicemailMWISetter, logger *slog.Logger) func(context.Context, shareddomain.TenantID, uuid.UUID, int, int) {
	return func(ctx context.Context, tenantID shareddomain.TenantID, mailboxID uuid.UUID, newCount, savedCount int) {
		if err := lamp.SetMailboxCounts(ctx, pbxdomain.MailboxMWIName(mailboxID), newCount, savedCount); err != nil {
			logger.Warn("voicemail deposit lamp publish failed; the reconciler retries",
				"tenant_id", tenantID.String(), "mailbox_id", mailboxID.String(), "error", err)
		}
	}
}
