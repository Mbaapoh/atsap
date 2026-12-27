//go:build integration

package postgres_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbxdomain "atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpostgres "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

type voicemailHarness struct {
	*harness
	mailboxes *pbxpostgres.MailboxStore
	settings  *pbxpostgres.VoicemailSettingsStore
	pins      *pbxpostgres.PhonePinStore
}

func newVoicemailHarness(t *testing.T) voicemailHarness {
	t.Helper()
	return voicemailHarness{harness: newStore(t), mailboxes: pbxpostgres.NewMailboxStore(),
		settings: pbxpostgres.NewVoicemailSettingsStore(), pins: pbxpostgres.NewPhonePinStore()}
}

// extensionWithMailbox inserts an extension and its mailbox, as
// CreateExtension does in one transaction.
func (h voicemailHarness) extensionWithMailbox(t *testing.T, tenant shareddomain.TenantID, number, name string) (pbxdomain.Extension, pbxdomain.Mailbox) {
	t.Helper()
	ext := newExtension(tenant, number, name, pbxdomain.DeviceSIP)
	mb := pbxdomain.NewMailbox(uuid.New(), ext)
	require.NoError(t, h.run(tenant, func(ctx context.Context, tx pgx.Tx) error {
		if err := h.store.Insert(ctx, tx, ext); err != nil {
			return err
		}
		return h.mailboxes.InsertMailbox(ctx, tx, tenant, mb)
	}))
	return ext, mb
}

func (h voicemailHarness) getMailbox(t *testing.T, tenant shareddomain.TenantID, id uuid.UUID) (ports.MailboxRecord, error) {
	t.Helper()
	var rec ports.MailboxRecord
	err := h.run(tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		rec, err = h.mailboxes.GetMailbox(ctx, tx, tenant, id)
		return err
	})
	return rec, err
}

func (h voicemailHarness) list(t *testing.T, tenant shareddomain.TenantID, f ports.MailboxFilter) []ports.MailboxRecord {
	t.Helper()
	var out []ports.MailboxRecord
	require.NoError(t, h.run(tenant, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = h.mailboxes.ListMailboxes(ctx, tx, tenant, f)
		return err
	}))
	return out
}

func (h voicemailHarness) exec(t *testing.T, tenant shareddomain.TenantID, sql string, args ...any) {
	t.Helper()
	require.NoError(t, h.run(tenant, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	}))
}

// The mailbox store reads back what it wrote with the greetings, PIN
// state and owner joined in, lists by number (narrowed to an owner when
// asked), saves a config, and follows the extension's name.
func TestMailboxStore_ReadListUpdateAndFollow(t *testing.T) {
	h := newVoicemailHarness(t)
	ana, anaBox := h.extensionWithMailbox(t, h.tenantA, "1001", "Ana Ndip")
	_, benBox := h.extensionWithMailbox(t, h.tenantA, "1002", "Ben Tabi")

	rec, err := h.getMailbox(t, h.tenantA, anaBox.ID)
	require.NoError(t, err)
	assert.Equal(t, anaBox, rec.Mailbox)
	assert.Equal(t, pbxdomain.MailboxGreetings{}, rec.Greetings)
	assert.False(t, rec.PinSet)
	assert.True(t, rec.Owner.IsZero(), "unassigned")
	assert.Zero(t, rec.NewCount)

	// An owner, two greetings and a locked PIN show through the read.
	owner := shareddomain.NewPrincipalID()
	var user string
	require.NoError(t, h.pool.Unwrap().QueryRow(context.Background(),
		`INSERT INTO users (email) VALUES ($1) RETURNING id`, uuid.NewString()+"@example.test").Scan(&user))
	h.exec(t, h.tenantA, `INSERT INTO principals (id, tenant_id, user_id) VALUES ($1, $2, $3)`, owner.String(), h.tenantA.String(), user)
	h.exec(t, h.tenantA, `INSERT INTO extension_assignments (tenant_id, extension_id, principal_id) VALUES ($1, $2, $3)`,
		h.tenantA.String(), ana.ID.String(), owner.String())
	for _, kind := range []string{"unavailable", "temporary"} {
		h.exec(t, h.tenantA, `INSERT INTO voicemail_greetings (tenant_id, mailbox_id, kind, storage_key, store_ref, duration_ms)
			VALUES ($1, $2, $3, $4, 'platform:local', 2500)`, h.tenantA.String(), anaBox.ID.String(), kind, "k/"+uuid.NewString())
	}
	lockedUntil := time.Now().UTC().Add(10 * time.Minute).Truncate(time.Microsecond)
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.pins.SetPinHash(ctx, tx, h.tenantA, ana.ID, "$argon2id$v=19$stub", time.Now().UTC())
	}))
	h.exec(t, h.tenantA, `UPDATE extension_pins SET failures = 5, locked_until = $1`, lockedUntil)

	rec, err = h.getMailbox(t, h.tenantA, anaBox.ID)
	require.NoError(t, err)
	assert.Equal(t, owner, rec.Owner)
	assert.Equal(t, pbxdomain.MailboxGreetings{Unavailable: true, Temporary: true}, rec.Greetings)
	assert.True(t, rec.PinSet)
	assert.Equal(t, 5, rec.PinLock.Failures)
	assert.True(t, rec.PinLock.LockedUntil.Equal(lockedUntil))

	byExt := ports.MailboxRecord{}
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		byExt, err = h.mailboxes.GetMailboxByExtension(ctx, tx, h.tenantA, ana.ID)
		return err
	}))
	assert.Equal(t, anaBox.ID, byExt.Mailbox.ID)

	all := h.list(t, h.tenantA, ports.MailboxFilter{Page: ports.Page{Limit: 50}})
	require.Len(t, all, 2)
	assert.Equal(t, []string{"1001", "1002"}, []string{all[0].Mailbox.Number, all[1].Mailbox.Number}, "ordered by number")
	mine := h.list(t, h.tenantA, ports.MailboxFilter{Owner: &owner, Page: ports.Page{Limit: 50}})
	require.Len(t, mine, 1)
	assert.Equal(t, anaBox.ID, mine[0].Mailbox.ID)
	paged := h.list(t, h.tenantA, ports.MailboxFilter{Page: ports.Page{Limit: 1, Offset: 1}})
	require.Len(t, paged, 1)
	assert.Equal(t, benBox.ID, paged[0].Mailbox.ID)

	cfg := pbxdomain.MailboxConfig{Enabled: false, NotifyEmail: "ana@example.com", MaxMessages: 50, MaxMessageSeconds: 120}
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.mailboxes.UpdateMailboxConfig(ctx, tx, h.tenantA, anaBox.ID, cfg, time.Now().UTC())
	}))
	rec, err = h.getMailbox(t, h.tenantA, anaBox.ID)
	require.NoError(t, err)
	assert.Equal(t, cfg, rec.Mailbox.Config)

	cfg.NotifyEmail = ""
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.mailboxes.UpdateMailboxConfig(ctx, tx, h.tenantA, anaBox.ID, cfg, time.Now().UTC())
	}))
	var stored *string
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT notify_email FROM voicemail_mailboxes WHERE id = $1`, anaBox.ID).Scan(&stored)
	}))
	assert.Nil(t, stored, "an empty notify email is stored as none")

	ana.DisplayName = "Ana N."
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.mailboxes.FollowExtension(ctx, tx, h.tenantA, ana)
	}))
	rec, err = h.getMailbox(t, h.tenantA, anaBox.ID)
	require.NoError(t, err)
	assert.Equal(t, "Ana N.", rec.Mailbox.Name)
	assert.Equal(t, 50, rec.Mailbox.Config.MaxMessages, "following the extension keeps the limits")

	_, err = h.getMailbox(t, h.tenantA, uuid.New())
	require.ErrorIs(t, err, ports.ErrNotFound)
	err = h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.mailboxes.UpdateMailboxConfig(ctx, tx, h.tenantA, uuid.New(), cfg, time.Now().UTC())
	})
	require.ErrorIs(t, err, ports.ErrNotFound)
}

// Scenario "Mailboxes are isolated per tenant" (task 1.2): another
// tenant's mailbox is not found by id, by extension, in a list, and an
// update of it changes nothing.
func TestMailboxStore_RLSHidesOtherTenants(t *testing.T) {
	h := newVoicemailHarness(t)
	anaExt, ana := h.extensionWithMailbox(t, h.tenantA, "1001", "Ana Ndip")
	h.extensionWithMailbox(t, h.tenantB, "1001", "Bob Other")

	_, err := h.getMailbox(t, h.tenantB, ana.ID)
	require.ErrorIs(t, err, ports.ErrNotFound)
	err = h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		_, err := h.mailboxes.GetMailboxByExtension(ctx, tx, h.tenantB, anaExt.ID)
		return err
	})
	require.ErrorIs(t, err, ports.ErrNotFound)
	listed := h.list(t, h.tenantB, ports.MailboxFilter{Page: ports.Page{Limit: 50}})
	require.Len(t, listed, 1)
	assert.Equal(t, "Bob Other", listed[0].Mailbox.Name)

	err = h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		return h.mailboxes.UpdateMailboxConfig(ctx, tx, h.tenantB, ana.ID, pbxdomain.DefaultMailboxConfig(), time.Now().UTC())
	})
	require.ErrorIs(t, err, ports.ErrNotFound)
	err = h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		return h.pins.SetPinHash(ctx, tx, h.tenantB, anaExt.ID, "$argon2id$x", time.Now().UTC())
	})
	require.ErrorIs(t, err, ports.ErrNotFound, "a PIN for another tenant's extension is refused")
}

// A mailbox for another tenant's extension is refused by the composite
// foreign key, reported as not found (INV-10).
func TestMailboxStore_CompositeFKRefusesOtherTenantsExtension(t *testing.T) {
	h := newVoicemailHarness(t)
	bob := newExtension(h.tenantB, "1001", "Bob Other", pbxdomain.DeviceSIP)
	require.NoError(t, h.insert(t, bob))
	err := h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return h.mailboxes.InsertMailbox(ctx, tx, h.tenantA, pbxdomain.NewMailbox(uuid.New(), bob))
	})
	require.ErrorIs(t, err, ports.ErrNotFound)
	assert.Empty(t, h.list(t, h.tenantA, ports.MailboxFilter{Page: ports.Page{Limit: 50}}))
}

// The engine role reads none of the voicemail tables (design D2).
func TestMailboxStore_EngineRoleReadsNothing(t *testing.T) {
	h := newVoicemailHarness(t)
	h.extensionWithMailbox(t, h.tenantA, "1001", "Ana Ndip")
	url := os.Getenv("ENGINE_DATABASE_URL")
	if url == "" {
		url = "postgres://asterisk_engine:devpassword123@localhost:15432/atsapbx_test?sslmode=disable"
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(ctx) })
	for _, table := range []string{"voicemail_mailboxes", "voicemail_greetings", "tenant_voicemail_settings", "extension_pins"} {
		var n int
		assert.Error(t, conn.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{table}.Sanitize()).Scan(&n), "engine reads %s", table)
	}
}

// Deleting the extension deletes its mailbox (design D2).
func TestMailboxStore_CascadesOnExtensionDelete(t *testing.T) {
	h := newVoicemailHarness(t)
	ana, box := h.extensionWithMailbox(t, h.tenantA, "1001", "Ana Ndip")
	require.NoError(t, h.delete(t, h.tenantA, ana.ID))
	_, err := h.getMailbox(t, h.tenantA, box.ID)
	require.ErrorIs(t, err, ports.ErrNotFound)
}

// SetPinHash replaces the hash and clears the failures, window and lock in
// the same statement; GetPin reads it back and is not found when unset.
func TestPhonePinStore_SetClearsFailuresAndLock(t *testing.T) {
	h := newVoicemailHarness(t)
	ana, _ := h.extensionWithMailbox(t, h.tenantA, "1001", "Ana Ndip")
	get := func() (ports.PhonePin, error) {
		var pin ports.PhonePin
		err := h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			pin, err = h.pins.GetPin(ctx, tx, h.tenantA, ana.ID)
			return err
		})
		return pin, err
	}
	set := func(hash string) {
		require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			return h.pins.SetPinHash(ctx, tx, h.tenantA, ana.ID, hash, time.Now().UTC())
		}))
	}
	_, err := get()
	require.ErrorIs(t, err, ports.ErrNotFound)

	set("$argon2id$first")
	h.exec(t, h.tenantA, `UPDATE extension_pins SET failures = 5, window_started_at = now(), locked_until = now() + interval '15 minutes'`)
	pin, err := get()
	require.NoError(t, err)
	assert.Equal(t, 5, pin.Lock.Failures)
	assert.False(t, pin.Lock.LockedUntil.IsZero())

	set("$argon2id$second")
	pin, err = get()
	require.NoError(t, err)
	assert.Equal(t, "$argon2id$second", pin.Hash)
	assert.Equal(t, pbxdomain.PinLock{}, pin.Lock, "a new PIN clears the failures, window and lock")
	assert.False(t, pin.ChangedAt.IsZero())
}

// The tenant settings read as the defaults until saved, then as saved; an
// out-of-range value is refused by the schema as invalid input.
func TestVoicemailSettingsStore_DefaultsThenSaved(t *testing.T) {
	h := newVoicemailHarness(t)
	read := func(tenant shareddomain.TenantID) pbxdomain.VoicemailSettings {
		var s pbxdomain.VoicemailSettings
		require.NoError(t, h.run(tenant, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			s, err = h.settings.GetVoicemailSettings(ctx, tx, tenant)
			return err
		}))
		return s
	}
	put := func(s pbxdomain.VoicemailSettings) error {
		return h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
			return h.settings.PutVoicemailSettings(ctx, tx, h.tenantA, s)
		})
	}
	assert.Equal(t, pbxdomain.DefaultVoicemailSettings(), read(h.tenantA))
	saved := pbxdomain.VoicemailSettings{RetentionDays: 30, EmailLinkDays: 3, RequirePinOwnDevice: false}
	require.NoError(t, put(saved))
	assert.Equal(t, saved, read(h.tenantA))
	saved.RetentionDays = 90
	require.NoError(t, put(saved), "a second save replaces the first")
	assert.Equal(t, saved, read(h.tenantA))
	assert.Equal(t, pbxdomain.DefaultVoicemailSettings(), read(h.tenantB), "per tenant")
	require.ErrorIs(t, put(pbxdomain.VoicemailSettings{RetentionDays: 3, EmailLinkDays: 7}), ports.ErrInvalidInput)
}
