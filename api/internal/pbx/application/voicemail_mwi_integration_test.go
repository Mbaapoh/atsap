//go:build integration

package application_test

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

	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	pbxpg "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

type mwiReconcilerCall struct {
	name        string
	newMessages int
	oldMessages int
}

type fakeMailboxPublisher struct {
	mu      sync.Mutex
	calls   []mwiReconcilerCall
	deleted []string
	onSet   func(ctx context.Context, name string, newMessages, oldMessages int) error
}

func (f *fakeMailboxPublisher) Set(ctx context.Context, name string, newMessages, oldMessages int) error {
	f.mu.Lock()
	cb := f.onSet
	f.mu.Unlock()
	if cb != nil {
		if err := cb(ctx, name, newMessages, oldMessages); err != nil {
			return err
		}
	}
	f.mu.Lock()
	f.calls = append(f.calls, mwiReconcilerCall{name: name, newMessages: newMessages, oldMessages: oldMessages})
	f.mu.Unlock()
	return nil
}

func (f *fakeMailboxPublisher) Delete(_ context.Context, name string) error {
	f.mu.Lock()
	f.deleted = append(f.deleted, name)
	f.mu.Unlock()
	return nil
}

func (f *fakeMailboxPublisher) snapshot() []mwiReconcilerCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]mwiReconcilerCall, len(f.calls))
	copy(out, f.calls)
	return out
}

type mwiHarness struct {
	*harness
	msgStore *pbxpg.VoicemailMessageStore
	mwiStore *pbxpg.VoicemailMWIStore
	pub      *fakeMailboxPublisher
	now      time.Time
	mwi      *application.VoicemailMWI
}

func newMWIHarness(t *testing.T) *mwiHarness {
	t.Helper()
	h := newHarness(t)
	pub := &fakeMailboxPublisher{}
	mh := &mwiHarness{
		harness:  h,
		msgStore: pbxpg.NewVoicemailMessageStore(),
		mwiStore: pbxpg.NewVoicemailMWIStore(),
		pub:      pub,
		now:      time.Now().UTC().Truncate(time.Second).Add(time.Minute),
	}
	mh.mwi = application.NewVoicemailMWI(h.pool, application.VoicemailMWIDeps{
		Store:     mh.mwiStore,
		Scanner:   pbxpg.NewVoicemailMWIScanner(h.pool),
		Publisher: pub,
		Now:       func() time.Time { return mh.now },
	})
	return mh
}

func (mh *mwiHarness) mailboxIDFor(t *testing.T, extID shareddomain.ExtensionID) uuid.UUID {
	t.Helper()
	var mbID uuid.UUID
	require.NoError(t, mh.pool.WithTenant(context.Background(), mh.tenant, func(ctx context.Context, tx pgx.Tx) error {
		rec, err := pbxpg.NewMailboxStore().GetMailboxByExtension(ctx, tx, mh.tenant, extID)
		if err != nil {
			return err
		}
		mbID = rec.Mailbox.ID
		return nil
	}))
	return mbID
}

func (mh *mwiHarness) deposit(t *testing.T, mbID uuid.UUID) uuid.UUID {
	t.Helper()
	msgID := uuid.New()
	err := mh.mwi.RunCountChange(context.Background(), mh.tenant, mbID, func(ctx context.Context, tx pgx.Tx) (bool, error) {
		_, created, derr := mh.msgStore.Deposit(ctx, tx, pbxpg.VoicemailMessage{
			ID:           msgID,
			TenantID:     mh.tenant,
			MailboxID:    mbID,
			Folder:       pbxpg.VoicemailFolderNew,
			CallerNumber: "+237600000001",
			CallerName:   "Caller",
			DurationMS:   5000,
			StorageKey:   mh.tenant.String() + "/voicemail/" + mbID.String() + "/" + msgID.String(),
			StoreRef:     "platform:local",
			ReceivedAt:   mh.now,
			ExpiresAt:    mh.now.Add(180 * 24 * time.Hour),
			NextNotifyAt: mh.now,
		})
		return created, derr
	})
	require.NoError(t, err)
	return msgID
}

// Scenario "A new message lights the lamp" (pbx-voicemail task 4.3, design D8):
// depositing a message publishes MWI counts through MailboxPublisher strictly
// AFTER the database transaction has committed, never inside it.
func TestMWI_DepositPublishesCountsAfterCommit(t *testing.T) {
	mh := newMWIHarness(t)
	created := mh.create(t, "1001")
	mbID := mh.mailboxIDFor(t, created.Extension.ID)
	wantName := domain.MailboxMWIName(mbID)

	// Confirm the projected endpoint carries the same opaque mailbox name.
	var epMailbox, aorMailbox, mwiFlag *string
	require.NoError(t, mh.pool.Unwrap().QueryRow(context.Background(), `
		SELECT e.mailboxes, r.mailboxes, e.mwi_subscribe_replaces_unsolicited
		FROM ps_endpoints e JOIN ps_aors r ON r.id = e.id
		WHERE e.id = $1`, domain.EndpointIdentifier(created.Extension.ID)).
		Scan(&epMailbox, &aorMailbox, &mwiFlag))
	require.NotNil(t, epMailbox)
	require.NotNil(t, aorMailbox)
	require.NotNil(t, mwiFlag)
	assert.Equal(t, wantName, *epMailbox)
	assert.Equal(t, wantName, *aorMailbox)
	assert.Equal(t, "yes", *mwiFlag)

	// Prove the publisher runs strictly after commit by reading the row on
	// an independent DB connection inside Set(). An uncommitted transaction
	// would make the row invisible here.
	var observedCommittedCount int
	mh.pub.onSet = func(ctx context.Context, _ string, _, _ int) error {
		return mh.pool.WithTenant(ctx, mh.tenant, func(ctx context.Context, tx pgx.Tx) error {
			newCnt, _, err := mh.mwiStore.CountByMailbox(ctx, tx, mh.tenant, mbID)
			observedCommittedCount = newCnt
			return err
		})
	}

	mh.deposit(t, mbID)
	assert.Equal(t, 1, observedCommittedCount, "deposited row must already be committed when MailboxPublisher.Set runs")

	calls := mh.pub.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, mwiReconcilerCall{name: wantName, newMessages: 1, oldMessages: 0}, calls[0])

	var lastMWI *time.Time
	require.NoError(t, mh.pool.WithTenant(context.Background(), mh.tenant, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT last_mwi_at FROM voicemail_mailboxes WHERE id = $1`, mbID).Scan(&lastMWI)
	}))
	require.NotNil(t, lastMWI)
	assert.True(t, lastMWI.Equal(mh.now))
}

// Scenario "The last new message read turns the lamp off" (task 4.3, design D8):
// saving the last new message publishes 0 new / 1 old, and deleting it
// publishes 0 new / 0 old.
func TestMWI_SaveAndDeletePublishZeroNew(t *testing.T) {
	mh := newMWIHarness(t)
	created := mh.create(t, "1001")
	mbID := mh.mailboxIDFor(t, created.Extension.ID)
	wantName := domain.MailboxMWIName(mbID)

	msgID := mh.deposit(t, mbID)

	// Mark the single new message as saved.
	mh.now = mh.now.Add(10 * time.Second)
	require.NoError(t, mh.mwi.RunCountChange(context.Background(), mh.tenant, mbID, func(ctx context.Context, tx pgx.Tx) (bool, error) {
		tag, err := tx.Exec(ctx, `UPDATE voicemail_messages SET folder = 'saved' WHERE tenant_id = $1 AND id = $2`, mh.tenant.String(), msgID)
		return tag.RowsAffected() > 0, err
	}))

	// Deposit a second new message, then delete it -> back to 0 new / 1 saved.
	mh.now = mh.now.Add(10 * time.Second)
	msg2 := mh.deposit(t, mbID)

	mh.now = mh.now.Add(10 * time.Second)
	require.NoError(t, mh.mwi.RunCountChange(context.Background(), mh.tenant, mbID, func(ctx context.Context, tx pgx.Tx) (bool, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM voicemail_messages WHERE tenant_id = $1 AND id = $2`, mh.tenant.String(), msg2)
		return tag.RowsAffected() > 0, err
	}))

	// Delete the saved message -> 0 new / 0 saved.
	mh.now = mh.now.Add(10 * time.Second)
	require.NoError(t, mh.mwi.RunCountChange(context.Background(), mh.tenant, mbID, func(ctx context.Context, tx pgx.Tx) (bool, error) {
		tag, err := tx.Exec(ctx, `DELETE FROM voicemail_messages WHERE tenant_id = $1 AND id = $2`, mh.tenant.String(), msgID)
		return tag.RowsAffected() > 0, err
	}))

	calls := mh.pub.snapshot()
	require.Equal(t, []mwiReconcilerCall{
		{name: wantName, newMessages: 1, oldMessages: 0},
		{name: wantName, newMessages: 0, oldMessages: 1},
		{name: wantName, newMessages: 1, oldMessages: 1},
		{name: wantName, newMessages: 0, oldMessages: 1},
		{name: wantName, newMessages: 0, oldMessages: 0},
	}, calls)
}

// Scenario "A missed update is corrected" (task 4.3, design D8): when the
// publisher fails on a commit, the committed message stays intact, last_mwi_at
// is not advanced, and the 60 s reconciler republishes the mailbox through
// voicemail_mwi_changed. Start-up publishes every mailbox.
func TestMWIReconciler_RepublishesChangedMailboxesWithin60s(t *testing.T) {
	mh := newMWIHarness(t)
	created := mh.create(t, "1001")
	mbID := mh.mailboxIDFor(t, created.Extension.ID)
	wantName := domain.MailboxMWIName(mbID)

	// Start-up publish covers every mailbox even before any deposit.
	n, err := mh.mwi.ReconcileStartup(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	require.Equal(t, []mwiReconcilerCall{{name: wantName, newMessages: 0, oldMessages: 0}}, mh.pub.snapshot())

	// Next publish fails once (e.g., transient ARI outage).
	var failOnce sync.Once
	mh.pub.onSet = func(_ context.Context, _ string, _, _ int) error {
		var err error
		failOnce.Do(func() { err = errors.New("ari connection reset") })
		return err
	}

	mh.now = mh.now.Add(2 * time.Minute)
	mh.deposit(t, mbID)

	// The failed call did not record a successful publish.
	require.Len(t, mh.pub.snapshot(), 1, "failed publish must not be counted")

	// 60 s later, the reconciler picks up the changed mailbox and
	// republishes the exact counts.
	mh.now = mh.now.Add(60 * time.Second)
	n, err = mh.mwi.ReconcileOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	calls := mh.pub.snapshot()
	require.Len(t, calls, 2)
	assert.Equal(t, mwiReconcilerCall{name: wantName, newMessages: 1, oldMessages: 0}, calls[1])

	// Once past the 10-minute look-back window with last_mwi_at >= updated_at,
	// a quiet mailbox is no longer republished on every tick.
	mh.now = mh.now.Add(15 * time.Minute)
	n, err = mh.mwi.ReconcileOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 0, n)

	// Isolate the updated_at > last_mwi_at branch from the 10-minute
	// look-back window: a deposit whose publish fails is still caught even
	// after the 10-minute window has elapsed (updated_at < now - 10 min).
	var failSecond sync.Once
	mh.pub.onSet = func(_ context.Context, _ string, _, _ int) error {
		var err error
		failSecond.Do(func() { err = errors.New("ari still down") })
		return err
	}
	mh.now = mh.now.Add(time.Minute)
	mh.deposit(t, mbID)
	require.Len(t, mh.pub.snapshot(), 2, "second failed publish must not be counted")

	// Advance 20 minutes (> 10-minute look-back window) so updated_at < since,
	// proving voicemail_mwi_changed catches the row solely via updated_at > last_mwi_at.
	mh.now = mh.now.Add(20 * time.Minute)
	n, err = mh.mwi.ReconcileOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	calls = mh.pub.snapshot()
	require.Len(t, calls, 3)
	assert.Equal(t, mwiReconcilerCall{name: wantName, newMessages: 2, oldMessages: 0}, calls[2])

	// A subsequent tick without further changes republishes nothing.
	mh.now = mh.now.Add(time.Minute)
	n, err = mh.mwi.ReconcileOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 0, n)
}
