//go:build integration

package application_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	identityports "atsap-api/internal/identity/ports"
	"atsap-api/internal/pbx/application"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpg "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// mailboxHarness is the agent harness (members with roles authorized
// through identity's DefaultPermissions) plus the mailbox service.
type mailboxHarness struct {
	*agentHarness
	mailboxes *application.MailboxService
}

func newMailboxHarness(t *testing.T) *mailboxHarness {
	t.Helper()
	h := newAgentHarness(t)
	svc := application.NewMailboxService(h.pool, application.MailboxDeps{
		Mailboxes:  pbxpg.NewMailboxStore(),
		Settings:   pbxpg.NewVoicemailSettingsStore(),
		Pins:       pbxpg.NewPhonePinStore(),
		Extensions: pbxpg.NewStore(),
		Principals: h.identity,
		Authz:      h.roles,
		Audit:      h.identity,
		Now:        h.clock.Now,
	})
	return &mailboxHarness{agentHarness: h, mailboxes: svc}
}

func (h *mailboxHarness) mailboxID(t *testing.T, ext shareddomain.ExtensionID) uuid.UUID {
	t.Helper()
	rec, err := h.mailboxOf(t, ext)
	require.NoError(t, err)
	return rec.Mailbox.ID
}

// auditRows returns the after_state JSON of each audit row with action,
// as text, oldest first.
func (h *mailboxHarness) auditRows(t *testing.T, action string) []string {
	t.Helper()
	var out []string
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT coalesce(before_state::text, '') || ' ' || coalesce(after_state::text, ''), actor_id::text
			FROM audit_logs WHERE action = $1 ORDER BY created_at`, action)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var state, actor string
			if err := rows.Scan(&state, &actor); err != nil {
				return err
			}
			out = append(out, actor+" "+state)
		}
		return rows.Err()
	}))
	return out
}

func (h *mailboxHarness) pin(t *testing.T, ext shareddomain.ExtensionID) ports.PhonePin {
	t.Helper()
	var pin ports.PhonePin
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		pin, err = pbxpg.NewPhonePinStore().GetPin(ctx, tx, h.tenant, ext)
		return err
	}))
	return pin
}

func ptr[T any](v T) *T { return &v }

// Scenario "The owner sets where notices are sent" (task 1.3): the owner
// of 1001 changes the notify email of their mailbox, the change is saved
// and audited before and after; the owner cannot change the limits
// (permission denied, nothing changes); a member who does not own the
// mailbox does not see it; an administrator changes every field, and a
// value out of range is refused with its text.
func TestUpdateMailbox_OwnerSetsNotifyEmailAndItIsAudited(t *testing.T) {
	h := newMailboxHarness(t)
	ana, anaCtx := h.member(t, "Ana Ndip", "AGENT")
	_, supCtx := h.member(t, "Sue", "SUPERVISOR")
	admin, adminCtx := h.member(t, "Admin", "TENANT_ADMIN")
	ext := h.owned(t, "1001", ana, false)
	id := h.mailboxID(t, ext)

	view, err := h.mailboxes.UpdateMailbox(anaCtx, ports.UpdateMailboxCommand{
		TenantID: h.tenant, MailboxID: id, Update: domain.MailboxUpdate{NotifyEmail: ptr("ana@example.com")},
	})
	require.NoError(t, err)
	assert.Equal(t, "ana@example.com", view.Mailbox.Config.NotifyEmail)
	assert.Equal(t, ana, view.OwnerID)
	assert.Equal(t, "Ana Ndip", view.OwnerDisplayName)
	rows := h.auditRows(t, "voicemail.mailbox_updated")
	require.Len(t, rows, 1)
	assert.True(t, strings.HasPrefix(rows[0], ana.String()), "the owner is the actor")
	assert.Contains(t, rows[0], `"notify_email": ""`)
	assert.Contains(t, rows[0], `"notify_email": "ana@example.com"`)

	_, err = h.mailboxes.UpdateMailbox(anaCtx, ports.UpdateMailboxCommand{
		TenantID: h.tenant, MailboxID: id, Update: domain.MailboxUpdate{MaxMessages: ptr(500)},
	})
	require.ErrorIs(t, err, identityports.ErrPermissionDenied, "the owner cannot change the limits")
	got, err := h.mailboxes.GetMailbox(adminCtx, h.tenant, id)
	require.NoError(t, err)
	assert.Equal(t, domain.DefaultMailboxMessages, got.Mailbox.Config.MaxMessages, "nothing changed")

	_, err = h.mailboxes.GetMailbox(supCtx, h.tenant, id)
	require.ErrorIs(t, err, ports.ErrMailboxNotFound, "a member who does not own it does not see it")
	_, err = h.mailboxes.UpdateMailbox(supCtx, ports.UpdateMailboxCommand{
		TenantID: h.tenant, MailboxID: id, Update: domain.MailboxUpdate{NotifyEmail: ptr("sue@example.com")},
	})
	require.ErrorIs(t, err, ports.ErrMailboxNotFound)
	_, err = h.mailboxes.GetMailbox(adminCtx, h.tenant, uuid.New())
	require.ErrorIs(t, err, ports.ErrMailboxNotFound)

	h.clock.advance(time.Second)
	view, err = h.mailboxes.UpdateMailbox(adminCtx, ports.UpdateMailboxCommand{
		TenantID: h.tenant, MailboxID: id,
		Update: domain.MailboxUpdate{Enabled: ptr(false), MaxMessages: ptr(50), MaxMessageSeconds: ptr(120), NotifyEmail: ptr("")},
	})
	require.NoError(t, err)
	assert.Equal(t, domain.MailboxConfig{Enabled: false, MaxMessages: 50, MaxMessageSeconds: 120}, view.Mailbox.Config)
	rows = h.auditRows(t, "voicemail.mailbox_updated")
	require.Len(t, rows, 2)
	assert.True(t, strings.HasPrefix(rows[1], admin.String()))

	_, err = h.mailboxes.UpdateMailbox(adminCtx, ports.UpdateMailboxCommand{
		TenantID: h.tenant, MailboxID: id, Update: domain.MailboxUpdate{MaxMessageSeconds: ptr(5)},
	})
	var field *domain.VoicemailFieldError
	require.ErrorAs(t, err, &field)
	assert.Equal(t, "Between 10 and 600 seconds", field.Error())
	require.ErrorIs(t, err, ports.ErrInvalidInput)
	_, err = h.mailboxes.UpdateMailbox(anaCtx, ports.UpdateMailboxCommand{
		TenantID: h.tenant, MailboxID: id, Update: domain.MailboxUpdate{NotifyEmail: ptr("not an email")},
	})
	require.ErrorAs(t, err, &field)
	assert.Equal(t, "Enter a valid email address", field.Error())

	_, err = h.mailboxes.UpdateMailbox(adminCtx, ports.UpdateMailboxCommand{TenantID: h.tenant, MailboxID: id})
	require.NoError(t, err)
	assert.Len(t, h.auditRows(t, "voicemail.mailbox_updated"), 2, "an update that changes nothing is not audited")
}

// ListMailboxes (design D9, 1.0c contract): read_any lists every mailbox
// by number (owned_only narrows it to the caller's own); a member with
// pbx.self.voicemail alone gets only their own, whatever owned_only says.
func TestListMailboxes_OwnerSeesOwnAdministratorSeesAll(t *testing.T) {
	h := newMailboxHarness(t)
	ana, anaCtx := h.member(t, "Ana Ndip", "AGENT")
	admin, adminCtx := h.member(t, "Admin", "TENANT_ADMIN")
	_, supCtx := h.member(t, "Sue", "SUPERVISOR")
	h.owned(t, "1001", ana, false)
	h.owned(t, "1002", admin, false)
	h.create(t, "1003")

	numbers := func(views []ports.MailboxView) []string {
		out := make([]string, len(views))
		for i, v := range views {
			out[i] = v.Mailbox.Number
		}
		return out
	}
	all, err := h.mailboxes.ListMailboxes(adminCtx, ports.ListMailboxesQuery{TenantID: h.tenant, Page: ports.Page{Limit: 50}})
	require.NoError(t, err)
	assert.Equal(t, []string{"1001", "1002", "1003"}, numbers(all))
	assert.Equal(t, "Ana Ndip", all[0].OwnerDisplayName)
	assert.Empty(t, all[2].OwnerDisplayName, "unassigned")
	own, err := h.mailboxes.ListMailboxes(adminCtx, ports.ListMailboxesQuery{TenantID: h.tenant, Page: ports.Page{Limit: 50}, OwnedOnly: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"1002"}, numbers(own))
	page, err := h.mailboxes.ListMailboxes(adminCtx, ports.ListMailboxesQuery{TenantID: h.tenant, Page: ports.Page{Limit: 1, Offset: 2}})
	require.NoError(t, err)
	assert.Equal(t, []string{"1003"}, numbers(page))

	mine, err := h.mailboxes.ListMailboxes(anaCtx, ports.ListMailboxesQuery{TenantID: h.tenant, Page: ports.Page{Limit: 50}})
	require.NoError(t, err)
	assert.Equal(t, []string{"1001"}, numbers(mine), "an owner lists only their own")
	none, err := h.mailboxes.ListMailboxes(supCtx, ports.ListMailboxesQuery{TenantID: h.tenant, Page: ports.Page{Limit: 50}})
	require.NoError(t, err)
	assert.Empty(t, none, "a member who owns nothing lists nothing")
}

// Scenario "A PIN is never shown again" (task 1.3): the owner sets a
// valid PIN; it is stored as an Argon2id hash that verifies it; the view
// says only that a PIN is set; the audit row holds the value redacted and
// neither the PIN nor its hash. An easy PIN, another member's extension
// and an unknown extension are refused and store nothing.
func TestSetPhonePin_StoresArgon2idAndAuditRedactsValue(t *testing.T) {
	h := newMailboxHarness(t)
	ana, anaCtx := h.member(t, "Ana Ndip", "AGENT")
	ben, benCtx := h.member(t, "Ben Tabi", "AGENT")
	ext := h.owned(t, "1001", ana, false)
	h.owned(t, "1002", ben, false)
	const pin = "480917"

	view, err := h.mailboxes.SetPhonePin(anaCtx, ports.SetPhonePinCommand{TenantID: h.tenant, ExtensionID: ext, Pin: pin})
	require.NoError(t, err)
	assert.True(t, view.PinSet)
	assert.False(t, view.PinLocked)
	assert.Equal(t, "1001", view.Mailbox.Number)

	stored := h.pin(t, ext)
	assert.True(t, strings.HasPrefix(stored.Hash, "$argon2id$v=19$"), "an Argon2id hash")
	ok, err := application.NewPinHasher().Verify(pin, stored.Hash)
	require.NoError(t, err)
	assert.True(t, ok, "the hash verifies the PIN")
	ok, err = application.NewPinHasher().Verify("480918", stored.Hash)
	require.NoError(t, err)
	assert.False(t, ok)

	rows := h.auditRows(t, "voicemail.pin_set")
	require.Len(t, rows, 1)
	assert.True(t, strings.HasPrefix(rows[0], ana.String()))
	assert.Contains(t, rows[0], `"pin": "[REDACTED]"`)
	assert.NotContains(t, rows[0], pin)
	assert.NotContains(t, rows[0], "argon2")

	_, err = h.mailboxes.SetPhonePin(anaCtx, ports.SetPhonePinCommand{TenantID: h.tenant, ExtensionID: ext, Pin: "1234"})
	require.ErrorIs(t, err, domain.ErrPinEasy)
	require.ErrorIs(t, err, ports.ErrInvalidInput)
	_, err = h.mailboxes.SetPhonePin(anaCtx, ports.SetPhonePinCommand{TenantID: h.tenant, ExtensionID: ext, Pin: "1001"})
	require.ErrorIs(t, err, domain.ErrPinEasy, "the extension number")
	assert.Equal(t, stored.Hash, h.pin(t, ext).Hash, "a refused PIN changes nothing")

	_, err = h.mailboxes.SetPhonePin(benCtx, ports.SetPhonePinCommand{TenantID: h.tenant, ExtensionID: ext, Pin: "739104"})
	require.ErrorIs(t, err, identityports.ErrPermissionDenied, "a member cannot set someone else's PIN")
	_, err = h.mailboxes.SetPhonePin(anaCtx, ports.SetPhonePinCommand{TenantID: h.tenant, ExtensionID: shareddomain.NewExtensionID(), Pin: "739104"})
	require.ErrorIs(t, err, ports.ErrNoSuchExtension)
	assert.Equal(t, stored.Hash, h.pin(t, ext).Hash)
	assert.Len(t, h.auditRows(t, "voicemail.pin_set"), 1)
}

// Scenario "An administrator resets a locked PIN" (task 1.3, design D9):
// with 1001's PIN locked after five failures, a tenant administrator's
// SetPhonePin saves the new PIN and clears the failures, window and lock
// in the same UPDATE, so the new PIN works at once; the reset is audited
// with the administrator as actor and the value redacted.
func TestSetPhonePin_AdminResetClearsLockAndFailuresAndAuditsRedacted(t *testing.T) {
	h := newMailboxHarness(t)
	ana, anaCtx := h.member(t, "Ana Ndip", "AGENT")
	admin, adminCtx := h.member(t, "Admin", "TENANT_ADMIN")
	ext := h.owned(t, "1001", ana, false)
	id := h.mailboxID(t, ext)
	_, err := h.mailboxes.SetPhonePin(anaCtx, ports.SetPhonePinCommand{TenantID: h.tenant, ExtensionID: ext, Pin: "480917"})
	require.NoError(t, err)

	now := h.clock.Now()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE extension_pins SET failures = 5, window_started_at = $1, locked_until = $2`,
			now.Add(-time.Minute), now.Add(14*time.Minute))
		return err
	}))
	locked, err := h.mailboxes.GetMailbox(anaCtx, h.tenant, id)
	require.NoError(t, err)
	assert.True(t, locked.PinLocked, "the owner's console shows the PIN as locked")

	view, err := h.mailboxes.SetPhonePin(adminCtx, ports.SetPhonePinCommand{TenantID: h.tenant, ExtensionID: ext, Pin: "739104"})
	require.NoError(t, err)
	assert.True(t, view.PinSet)
	assert.False(t, view.PinLocked, "the reset unlocks at once")

	stored := h.pin(t, ext)
	assert.Equal(t, domain.PinLock{}, stored.Lock, "failures, window and lock cleared")
	ok, err := application.NewPinHasher().Verify("739104", stored.Hash)
	require.NoError(t, err)
	assert.True(t, ok, "the new PIN verifies at once")
	assert.Equal(t, domain.PinAccepted, domain.PinAttempt(stored.Lock, 0, ok, h.clock.Now()).Outcome)

	rows := h.auditRows(t, "voicemail.pin_reset")
	require.Len(t, rows, 1)
	assert.True(t, strings.HasPrefix(rows[0], admin.String()), "the administrator is the actor")
	assert.Contains(t, rows[0], `"pin": "[REDACTED]"`)
	assert.Contains(t, rows[0], `"pin_locked": true`, "the before state records the lock it cleared")
	assert.NotContains(t, rows[0], "739104")
}

// The tenant's voicemail settings (task 1.3): the defaults until saved;
// read with read_any or write, changed with write only (audited before
// and after); a value out of range is refused with its text.
func TestVoicemailSettings_ReadWriteAndAudit(t *testing.T) {
	h := newMailboxHarness(t)
	_, anaCtx := h.member(t, "Ana Ndip", "AGENT")
	_, supCtx := h.member(t, "Sue", "SUPERVISOR")
	_, adminCtx := h.member(t, "Admin", "TENANT_ADMIN")

	got, err := h.mailboxes.GetVoicemailSettings(adminCtx, h.tenant)
	require.NoError(t, err)
	assert.Equal(t, domain.DefaultVoicemailSettings(), got)
	for _, ctx := range []context.Context{anaCtx, supCtx} {
		_, err = h.mailboxes.GetVoicemailSettings(ctx, h.tenant)
		require.ErrorIs(t, err, identityports.ErrPermissionDenied)
		_, err = h.mailboxes.UpdateVoicemailSettings(ctx, h.tenant, domain.DefaultVoicemailSettings())
		require.ErrorIs(t, err, identityports.ErrPermissionDenied)
	}

	want := domain.VoicemailSettings{RetentionDays: 30, EmailLinkDays: 3, RequirePinOwnDevice: false}
	saved, err := h.mailboxes.UpdateVoicemailSettings(adminCtx, h.tenant, want)
	require.NoError(t, err)
	assert.Equal(t, want, saved)
	got, err = h.mailboxes.GetVoicemailSettings(adminCtx, h.tenant)
	require.NoError(t, err)
	assert.Equal(t, want, got)
	rows := h.auditRows(t, "voicemail.settings_updated")
	require.Len(t, rows, 1)
	assert.Contains(t, rows[0], `"retention_days": 180`)
	assert.Contains(t, rows[0], `"retention_days": 30`)

	_, err = h.mailboxes.UpdateVoicemailSettings(adminCtx, h.tenant, domain.VoicemailSettings{RetentionDays: 3, EmailLinkDays: 7})
	var field *domain.VoicemailFieldError
	require.ErrorAs(t, err, &field)
	assert.Equal(t, "Keep messages between 7 and 3650 days", field.Error())
	got, err = h.mailboxes.GetVoicemailSettings(adminCtx, h.tenant)
	require.NoError(t, err)
	assert.Equal(t, want, got, "a refused update changes nothing")
	assert.Len(t, h.auditRows(t, "voicemail.settings_updated"), 1)
}
