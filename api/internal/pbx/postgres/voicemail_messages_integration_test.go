//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbxpg "atsap-api/internal/pbx/postgres"
)

func TestVoicemailMessages_DepositLimitConcurrencyCascadeAndScans(t *testing.T) {
	ctx := context.Background()
	h := newVoicemailHarness(t)
	pool := h.pool
	tenantA := h.tenantA
	tenantB := h.tenantB
	msgStore := pbxpg.NewVoicemailMessageStore()
	ext, mb := h.extensionWithMailbox(t, tenantA, "1950", "Voicemail 32")
	extID := ext.ID
	mbID := mb.ID
	mb.Config.MaxMessages = 10
	require.NoError(t, pool.WithTenant(ctx, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.mailboxes.UpdateMailboxConfig(ctx, tx, tenantA, mbID, mb.Config, time.Now().UTC())
	}))

	// 1.5 s deposit refused.
	err := pool.WithTenant(ctx, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, _, derr := msgStore.Deposit(ctx, tx, pbxpg.VoicemailMessage{
			ID:         uuid.New(),
			TenantID:   tenantA,
			MailboxID:  mbID,
			DurationMS: 1500,
			StorageKey: tenantA.String() + "/voicemail/" + mbID.String() + "/" + uuid.NewString(),
			StoreRef:   "platform:local",
			ExpiresAt:  time.Now().Add(24 * time.Hour),
		})
		return derr
	})
	require.ErrorIs(t, err, pbxpg.ErrVoicemailTooShort)

	// Fill 9 of 10 slots.
	var firstKey string
	for i := 0; i < 9; i++ {
		key := tenantA.String() + "/voicemail/" + mbID.String() + "/" + uuid.NewString()
		if i == 0 {
			firstKey = key
		}
		require.NoError(t, pool.WithTenant(ctx, tenantA, func(ctx context.Context, tx pgx.Tx) error {
			_, created, derr := msgStore.Deposit(ctx, tx, pbxpg.VoicemailMessage{
				ID:         uuid.New(),
				TenantID:   tenantA,
				MailboxID:  mbID,
				DurationMS: 3000,
				StorageKey: key,
				StoreRef:   "platform:local",
				ExpiresAt:  time.Now().Add(-time.Hour), // expired for scan test
			})
			require.True(t, created)
			return derr
		}))
	}

	// Replaying firstKey is idempotent (created=false).
	require.NoError(t, pool.WithTenant(ctx, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, created, derr := msgStore.Deposit(ctx, tx, pbxpg.VoicemailMessage{
			ID:         uuid.New(),
			TenantID:   tenantA,
			MailboxID:  mbID,
			DurationMS: 3000,
			StorageKey: firstKey,
			StoreRef:   "platform:local",
			ExpiresAt:  time.Now().Add(24 * time.Hour),
		})
		assert.False(t, created)
		return derr
	}))

	// Two concurrent deposits into the last slot store exactly one.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = pool.WithTenant(ctx, tenantA, func(ctx context.Context, tx pgx.Tx) error {
				_, _, derr := msgStore.Deposit(ctx, tx, pbxpg.VoicemailMessage{
					ID:         uuid.New(),
					TenantID:   tenantA,
					MailboxID:  mbID,
					DurationMS: 4000,
					StorageKey: tenantA.String() + "/voicemail/" + mbID.String() + "/" + uuid.NewString(),
					StoreRef:   "platform:local",
					ExpiresAt:  time.Now().Add(24 * time.Hour),
				})
				return derr
			})
		}(i)
	}
	wg.Wait()
	successes, fulls := 0, 0
	for _, e := range errs {
		switch {
		case e == nil:
			successes++
		case errors.Is(e, pbxpg.ErrVoicemailMailboxFull):
			fulls++
		default:
			t.Fatalf("unexpected concurrent deposit error: %v", e)
		}
	}
	assert.Equal(t, 1, successes)
	assert.Equal(t, 1, fulls)

	// Counts and OwnedKeys under tenant A vs tenant B RLS.
	var newCount, savedCount int
	var ownedA, ownedB map[string]bool
	require.NoError(t, pool.WithTenant(ctx, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var cerr error
		newCount, savedCount, cerr = msgStore.CountByMailbox(ctx, tx, tenantA, mbID)
		if cerr != nil {
			return cerr
		}
		ownedA, cerr = msgStore.OwnedKeys(ctx, tx, tenantA, []string{firstKey, "missing"})
		return cerr
	}))
	assert.Equal(t, 10, newCount)
	assert.Equal(t, 0, savedCount)
	assert.True(t, ownedA[firstKey])
	assert.False(t, ownedA["missing"])

	require.NoError(t, pool.WithTenant(ctx, tenantB, func(ctx context.Context, tx pgx.Tx) error {
		var cerr error
		ownedB, cerr = msgStore.OwnedKeys(ctx, tx, tenantB, []string{firstKey})
		return cerr
	}))
	assert.Empty(t, ownedB)

	// D-101 scan functions return ids and clear app.voicemail_scan.
	due, err := pbxpg.VoicemailDueNotices(ctx, pool, 20)
	require.NoError(t, err)
	assert.NotEmpty(t, due)
	expired, err := pbxpg.VoicemailExpired(ctx, pool, 20)
	require.NoError(t, err)
	assert.NotEmpty(t, expired)
	mwi, err := pbxpg.VoicemailMWIChanged(ctx, pool, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.NotEmpty(t, mwi)

	var flag string
	require.NoError(t, pool.Unwrap().QueryRow(ctx, `SELECT COALESCE(current_setting('app.voicemail_scan', true), '')`).Scan(&flag))
	assert.Empty(t, flag)

	// Deleting the extension cascades into voicemail_purge_queue.
	require.NoError(t, pool.WithTenant(ctx, tenantA, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM extensions WHERE tenant_id = $1 AND id = $2`, tenantA.String(), extID.String())
		return err
	}))
	purgeDue, err := pbxpg.VoicemailPurgeDue(ctx, pool, 20)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(purgeDue), 10)
}
