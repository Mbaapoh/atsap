//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
	pbxpg "atsap-api/internal/pbx/postgres"
)

// TestVoicemailMailboxTouch_ReconcilerSeesEveryCountChange pins migration
// 0052 (voicemail-mwi-wiring, design D8): after a lamp publish is
// recorded, a deposit, a folder change and a delete each make the 60 s
// reconciler's scan list the mailbox again, so a missed publish is
// repaired. A change to notice columns does not.
func TestVoicemailMailboxTouch_ReconcilerSeesEveryCountChange(t *testing.T) {
	ctx := context.Background()
	h := newVoicemailHarness(t)
	pool, tenant := h.pool, h.tenantA
	msgs := pbxpg.NewVoicemailMessageStore()
	mwi := pbxpg.NewVoicemailMWIStore()
	_, mb := h.extensionWithMailbox(t, tenant, "1952", "Lamp 52")

	published := func() {
		t.Helper()
		time.Sleep(5 * time.Millisecond)
		require.NoError(t, pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
			return mwi.RecordMailboxMWI(ctx, tx, tenant, mb.ID, time.Now())
		}))
		time.Sleep(5 * time.Millisecond)
	}
	// Only updated_at > last_mwi_at can list it: since is in the future.
	listed := func() bool {
		t.Helper()
		refs, err := pbxpg.VoicemailMWIChanged(ctx, pool, time.Now().Add(time.Hour))
		require.NoError(t, err)
		for _, r := range refs {
			if r.ID == mb.ID {
				return true
			}
		}
		return false
	}
	inTenant := func(fn func(ctx context.Context, tx pgx.Tx) error) {
		t.Helper()
		require.NoError(t, pool.WithTenant(ctx, tenant, fn))
	}

	published()
	require.False(t, listed(), "a published mailbox is not listed")

	id := uuid.New()
	inTenant(func(ctx context.Context, tx pgx.Tx) error {
		_, created, err := msgs.Deposit(ctx, tx, pbxpg.VoicemailMessage{
			ID: id, TenantID: tenant, MailboxID: mb.ID, DurationMS: 3000,
			StorageKey: tenant.String() + "/voicemail/" + mb.ID.String() + "/" + uuid.NewString(),
			StoreRef:   "platform:local", ExpiresAt: time.Now().Add(24 * time.Hour),
		})
		require.True(t, created)
		return err
	})
	assert.True(t, listed(), "a deposit lists the mailbox")

	published()
	inTenant(func(ctx context.Context, tx pgx.Tx) error {
		return msgs.MarkNotified(ctx, tx, tenant, id, time.Now())
	})
	assert.False(t, listed(), "a notice change does not count")

	inTenant(func(ctx context.Context, tx pgx.Tx) error {
		return msgs.UpdateMessageFolder(ctx, tx, tenant, id, domain.FolderSaved)
	})
	assert.True(t, listed(), "saving lists the mailbox")

	published()
	inTenant(func(ctx context.Context, tx pgx.Tx) error {
		deleted, err := msgs.DeleteMessage(ctx, tx, tenant, id)
		require.True(t, deleted)
		return err
	})
	assert.True(t, listed(), "a delete lists the mailbox")
}

// TestVoicemailMailboxTouch_NeverWaitsForALockedMailbox pins the #77
// review's deadlock fix: while another transaction holds the mailbox
// row (an extension delete locks it FOR UPDATE before cascading to the
// messages), a message action completes at once instead of waiting on
// the trigger, so the two can no longer deadlock.
func TestVoicemailMailboxTouch_NeverWaitsForALockedMailbox(t *testing.T) {
	ctx := context.Background()
	h := newVoicemailHarness(t)
	pool, tenant := h.pool, h.tenantA
	msgs := pbxpg.NewVoicemailMessageStore()
	_, mb := h.extensionWithMailbox(t, tenant, "1953", "Lamp 53")
	id := uuid.New()
	require.NoError(t, pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, _, err := msgs.Deposit(ctx, tx, pbxpg.VoicemailMessage{
			ID: id, TenantID: tenant, MailboxID: mb.ID, DurationMS: 3000,
			StorageKey: tenant.String() + "/voicemail/" + mb.ID.String() + "/" + uuid.NewString(),
			StoreRef:   "platform:local", ExpiresAt: time.Now().Add(24 * time.Hour),
		})
		return err
	}))

	locked := make(chan struct{})
	release := make(chan struct{})
	holder := make(chan error, 1)
	go func() {
		holder <- pool.WithTenant(ctx, tenant, func(ctx context.Context, tx pgx.Tx) error {
			if _, err := h.mailboxes.GetMailboxForUpdate(ctx, tx, tenant, mb.ID); err != nil {
				close(locked)
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked

	actx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	err := pool.WithTenant(actx, tenant, func(ctx context.Context, tx pgx.Tx) error {
		return msgs.UpdateMessageFolder(ctx, tx, tenant, id, domain.FolderSaved)
	})
	close(release)
	require.NoError(t, <-holder)
	require.NoError(t, err, "the message action must not wait for the locked mailbox")
}
