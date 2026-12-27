//go:build integration

package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

func (h *harness) mailboxOf(t *testing.T, ext shareddomain.ExtensionID) (ports.MailboxRecord, error) {
	t.Helper()
	var rec ports.MailboxRecord
	err := h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		rec, err = pbxpg.NewMailboxStore().GetMailboxByExtension(ctx, tx, h.tenant, ext)
		return err
	})
	return rec, err
}

// Scenario "A new extension has a mailbox" (pbx-voicemail task 1.2,
// design D2): CreateExtension inserts the extension's mailbox in its own
// transaction, numbered and named as the extension, enabled, with the
// default limits; a create that fails leaves no mailbox behind.
func TestCreateExtension_CreatesItsMailboxInTheSameTransaction(t *testing.T) {
	h := newHarness(t)
	created := h.create(t, "1005")

	rec, err := h.mailboxOf(t, created.Extension.ID)
	require.NoError(t, err)
	assert.Equal(t, "1005", rec.Mailbox.Number)
	assert.Equal(t, "Ext 1005", rec.Mailbox.Name)
	assert.Equal(t, domain.DefaultMailboxConfig(), rec.Mailbox.Config)
	assert.Zero(t, rec.NewCount+rec.SavedCount, "no messages")
	assert.False(t, rec.PinSet, "no PIN until one is set")

	h.projector.failProject = errors.New("engine projection failed")
	_, err = h.svc.CreateExtension(h.ctx, ports.CreateExtensionCommand{
		TenantID: h.tenant, Number: "1006", DisplayName: "Refused", DeviceType: domain.DeviceSIP,
	})
	require.Error(t, err)
	assert.Equal(t, 1, h.countTenantRow(t, `SELECT count(*) FROM voicemail_mailboxes`), "the refused create left no mailbox")
}

// UpdateExtension keeps the mailbox's name in step with the extension's
// display name (design D2); the number cannot change, and deleting the
// extension deletes its mailbox.
func TestUpdateExtension_KeepsTheMailboxNameInStep(t *testing.T) {
	h := newHarness(t)
	created := h.create(t, "1001")
	require.NoError(t, h.svc.UpdateExtension(h.ctx, ports.UpdateExtensionCommand{
		TenantID: h.tenant, ID: created.Extension.ID, DisplayName: "Ana Ndip", DeviceType: domain.DeviceSIP,
	}))
	rec, err := h.mailboxOf(t, created.Extension.ID)
	require.NoError(t, err)
	assert.Equal(t, "Ana Ndip", rec.Mailbox.Name)
	assert.Equal(t, "1001", rec.Mailbox.Number)

	require.NoError(t, h.svc.DeleteExtension(h.ctx, h.tenant, created.Extension.ID))
	_, err = h.mailboxOf(t, created.Extension.ID)
	require.ErrorIs(t, err, ports.ErrNotFound)
}
