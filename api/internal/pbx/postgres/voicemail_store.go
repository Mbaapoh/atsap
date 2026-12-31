package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// Mailboxes, the tenant's voicemail settings and phone PINs
// (pbx-voicemail task 1.2, design D2). Every method runs in the caller's
// tenant transaction; RLS makes another tenant's row invisible, reported
// as ports.ErrNotFound.

// MailboxStore implements ports.MailboxStore.
type MailboxStore struct{}

// NewMailboxStore returns the store.
func NewMailboxStore() *MailboxStore { return &MailboxStore{} }

var _ ports.MailboxStore = (*MailboxStore)(nil)

// mailboxSelect reads a mailbox with its owner (extension_assignments),
// its PIN state (extension_pins, never the hash) and the kinds of
// greeting recorded. The message counts come with the message table
// (task 3.2).
const mailboxSelect = `
	SELECT m.id, m.extension_id, m.number, m.name, m.enabled, COALESCE(m.notify_email, ''),
		m.max_messages, m.max_message_seconds, a.principal_id,
		p.extension_id IS NOT NULL, COALESCE(p.failures, 0), p.window_started_at, p.locked_until,
		ARRAY(SELECT g.kind FROM voicemail_greetings g WHERE g.tenant_id = m.tenant_id AND g.mailbox_id = m.id)
	FROM voicemail_mailboxes m
	LEFT JOIN extension_assignments a ON a.tenant_id = m.tenant_id AND a.extension_id = m.extension_id
	LEFT JOIN extension_pins p ON p.tenant_id = m.tenant_id AND p.extension_id = m.extension_id`

// InsertMailbox creates the extension's mailbox. Another tenant's
// extension trips the composite foreign key and is reported as not found.
func (s *MailboxStore) InsertMailbox(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mb domain.Mailbox) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO voicemail_mailboxes (id, tenant_id, extension_id, number, name, enabled, notify_email, max_messages, max_message_seconds)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		mb.ID, tenantID.String(), mb.ExtensionID.String(), mb.Number, mb.Name, mb.Config.Enabled,
		nullable(mb.Config.NotifyEmail), mb.Config.MaxMessages, mb.Config.MaxMessageSeconds)
	switch {
	case isForeignKeyViolation(err):
		return fmt.Errorf("mailbox extension: %w", ports.ErrNotFound)
	case isCheckViolation(err):
		return fmt.Errorf("mailbox: %w", ports.ErrInvalidInput)
	case err != nil:
		return fmt.Errorf("insert mailbox: %w", err)
	}
	return nil
}

// FollowExtension sets the mailbox's number and name to the extension's.
func (s *MailboxStore) FollowExtension(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ext domain.Extension) error {
	tag, err := tx.Exec(ctx, `UPDATE voicemail_mailboxes SET number = $3, name = $4, updated_at = NOW()
		WHERE tenant_id = $1 AND extension_id = $2`,
		tenantID.String(), ext.ID.String(), ext.Number, ext.DisplayName)
	if err != nil {
		return fmt.Errorf("follow extension: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("mailbox of extension %s: %w", ext.ID, ports.ErrNotFound)
	}
	return nil
}

func (s *MailboxStore) GetMailbox(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ports.MailboxRecord, error) {
	return s.getOne(ctx, tx, mailboxSelect+` WHERE m.tenant_id = $1 AND m.id = $2`, tenantID.String(), id)
}

func (s *MailboxStore) GetMailboxForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ports.MailboxRecord, error) {
	return s.getOne(ctx, tx, mailboxSelect+` WHERE m.tenant_id = $1 AND m.id = $2 FOR UPDATE OF m`, tenantID.String(), id)
}

func (s *MailboxStore) GetMailboxForKeyShare(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (ports.MailboxRecord, error) {
	return s.getOne(ctx, tx, mailboxSelect+` WHERE m.tenant_id = $1 AND m.id = $2 FOR KEY SHARE OF m`, tenantID.String(), id)
}

func (s *MailboxStore) GetMailboxByExtension(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ext shareddomain.ExtensionID) (ports.MailboxRecord, error) {
	return s.getOne(ctx, tx, mailboxSelect+` WHERE m.tenant_id = $1 AND m.extension_id = $2`, tenantID.String(), ext.String())
}

func (s *MailboxStore) GetMailboxByNumber(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, number string) (ports.MailboxRecord, error) {
	return s.getOne(ctx, tx, mailboxSelect+` WHERE m.tenant_id = $1 AND m.number = $2`, tenantID.String(), number)
}

// GetMailboxGreetings reads the storage keys and store refs of recorded
// greetings for mailbox id under the caller's tenant RLS transaction.
func (s *MailboxStore) GetMailboxGreetings(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID) (domain.MailboxGreetingRefs, map[string]string, error) {
	rows, err := tx.Query(ctx, `
		SELECT kind, storage_key, store_ref
		FROM voicemail_greetings
		WHERE tenant_id = $1 AND mailbox_id = $2`,
		tenantID.String(), id)
	if err != nil {
		return domain.MailboxGreetingRefs{}, nil, fmt.Errorf("read mailbox greetings: %w", err)
	}
	defer rows.Close()
	var refs domain.MailboxGreetingRefs
	storeRefs := make(map[string]string)
	for rows.Next() {
		var kind, key, storeRef string
		if err := rows.Scan(&kind, &key, &storeRef); err != nil {
			return domain.MailboxGreetingRefs{}, nil, fmt.Errorf("scan mailbox greeting: %w", err)
		}
		storeRefs[key] = storeRef
		switch kind {
		case "temporary":
			refs.Temporary = key
		case "unavailable":
			refs.Unavailable = key
		case "busy":
			refs.Busy = key
		case "name":
			refs.Name = key
		}
	}
	return refs, storeRefs, rows.Err()
}

func (s *MailboxStore) getOne(ctx context.Context, tx pgx.Tx, query string, args ...any) (ports.MailboxRecord, error) {
	rec, err := scanMailbox(tx.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.MailboxRecord{}, ports.ErrNotFound
	}
	if err != nil {
		return ports.MailboxRecord{}, fmt.Errorf("read mailbox: %w", err)
	}
	return rec, nil
}

// ListMailboxes returns a page ordered by number, narrowed to one owner's
// extensions when f.Owner is set.
func (s *MailboxStore) ListMailboxes(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, f ports.MailboxFilter) ([]ports.MailboxRecord, error) {
	var owner *string
	if f.Owner != nil {
		o := f.Owner.String()
		owner = &o
	}
	rows, err := tx.Query(ctx, mailboxSelect+`
		WHERE m.tenant_id = $1 AND ($2::uuid IS NULL OR a.principal_id = $2::uuid)
		ORDER BY m.number, m.id LIMIT $3 OFFSET $4`,
		tenantID.String(), owner, f.Page.Limit, f.Page.Offset)
	if err != nil {
		return nil, fmt.Errorf("list mailboxes: %w", err)
	}
	defer rows.Close()
	var out []ports.MailboxRecord
	for rows.Next() {
		rec, err := scanMailbox(rows)
		if err != nil {
			return nil, fmt.Errorf("scan mailbox: %w", err)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// UpdateMailboxConfig saves the configurable fields; an empty notify
// email is stored as none.
func (s *MailboxStore) UpdateMailboxConfig(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, id uuid.UUID, cfg domain.MailboxConfig, at time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE voicemail_mailboxes SET enabled = $3, notify_email = $4, max_messages = $5,
		max_message_seconds = $6, updated_at = $7 WHERE tenant_id = $1 AND id = $2`,
		tenantID.String(), id, cfg.Enabled, nullable(cfg.NotifyEmail), cfg.MaxMessages, cfg.MaxMessageSeconds, at)
	if isCheckViolation(err) {
		return fmt.Errorf("mailbox: %w", ports.ErrInvalidInput)
	}
	if err != nil {
		return fmt.Errorf("update mailbox: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("mailbox %s: %w", id, ports.ErrNotFound)
	}
	return nil
}

func scanMailbox(row pgx.Row) (ports.MailboxRecord, error) {
	var (
		rec             ports.MailboxRecord
		rawExt          string
		owner           *string
		window, lockEnd *time.Time
		kinds           []string
	)
	mb := &rec.Mailbox
	if err := row.Scan(&mb.ID, &rawExt, &mb.Number, &mb.Name, &mb.Config.Enabled, &mb.Config.NotifyEmail,
		&mb.Config.MaxMessages, &mb.Config.MaxMessageSeconds, &owner,
		&rec.PinSet, &rec.PinLock.Failures, &window, &lockEnd, &kinds); err != nil {
		return ports.MailboxRecord{}, err
	}
	ext, err := shareddomain.ParseExtensionID(rawExt)
	if err != nil {
		return ports.MailboxRecord{}, fmt.Errorf("mailbox extension id: %w", err)
	}
	mb.ExtensionID = ext
	if owner != nil {
		if rec.Owner, err = shareddomain.ParsePrincipalID(*owner); err != nil {
			return ports.MailboxRecord{}, fmt.Errorf("mailbox owner id: %w", err)
		}
	}
	rec.PinLock.WindowStartedAt, rec.PinLock.LockedUntil = timeOrZero(window), timeOrZero(lockEnd)
	for _, k := range kinds {
		switch k {
		case "unavailable":
			rec.Greetings.Unavailable = true
		case "busy":
			rec.Greetings.Busy = true
		case "name":
			rec.Greetings.Name = true
		case "temporary":
			rec.Greetings.Temporary = true
		}
	}
	return rec, nil
}

// VoicemailSettingsStore implements ports.VoicemailSettingsStore over
// tenant_voicemail_settings.
type VoicemailSettingsStore struct{}

// NewVoicemailSettingsStore returns the store.
func NewVoicemailSettingsStore() *VoicemailSettingsStore { return &VoicemailSettingsStore{} }

var _ ports.VoicemailSettingsStore = (*VoicemailSettingsStore)(nil)

// GetVoicemailSettings reads the tenant's policy, the defaults until one
// is saved.
func (s *VoicemailSettingsStore) GetVoicemailSettings(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID) (domain.VoicemailSettings, error) {
	var out domain.VoicemailSettings
	err := tx.QueryRow(ctx, `SELECT retention_days, email_link_days, require_pin_own_device
		FROM tenant_voicemail_settings WHERE tenant_id = $1`, tenantID.String()).
		Scan(&out.RetentionDays, &out.EmailLinkDays, &out.RequirePinOwnDevice)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.DefaultVoicemailSettings(), nil
	}
	if err != nil {
		return domain.VoicemailSettings{}, fmt.Errorf("get voicemail settings: %w", err)
	}
	return out, nil
}

// PutVoicemailSettings creates or replaces the tenant's policy.
func (s *VoicemailSettingsStore) PutVoicemailSettings(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, set domain.VoicemailSettings) error {
	_, err := tx.Exec(ctx, `INSERT INTO tenant_voicemail_settings (tenant_id, retention_days, email_link_days, require_pin_own_device)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (tenant_id) DO UPDATE SET retention_days = EXCLUDED.retention_days,
			email_link_days = EXCLUDED.email_link_days, require_pin_own_device = EXCLUDED.require_pin_own_device`,
		tenantID.String(), set.RetentionDays, set.EmailLinkDays, set.RequirePinOwnDevice)
	if isCheckViolation(err) {
		return fmt.Errorf("voicemail settings: %w", ports.ErrInvalidInput)
	}
	if err != nil {
		return fmt.Errorf("put voicemail settings: %w", err)
	}
	return nil
}

// PhonePinStore implements ports.PhonePinStore over extension_pins.
type PhonePinStore struct{}

// NewPhonePinStore returns the store.
func NewPhonePinStore() *PhonePinStore { return &PhonePinStore{} }

var _ ports.PhonePinStore = (*PhonePinStore)(nil)

// SetPinHash stores the hash and clears the failure count, the window and
// the lock in the same statement, so a reset takes effect at once (design
// D9). Another tenant's extension trips the composite foreign key and is
// reported as not found.
func (s *PhonePinStore) SetPinHash(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ext shareddomain.ExtensionID, hash string, at time.Time) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO extension_pins (tenant_id, extension_id, pin_hash, failures, window_started_at, locked_until, changed_at)
		VALUES ($1, $2, $3, 0, NULL, NULL, $4)
		ON CONFLICT (tenant_id, extension_id) DO UPDATE SET pin_hash = EXCLUDED.pin_hash, failures = 0,
			window_started_at = NULL, locked_until = NULL, changed_at = EXCLUDED.changed_at`,
		tenantID.String(), ext.String(), hash, at)
	if isForeignKeyViolation(err) {
		return fmt.Errorf("pin extension: %w", ports.ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("set phone pin: %w", err)
	}
	return nil
}

// GetPin reads the extension's PIN; ErrNotFound when none is set.
func (s *PhonePinStore) GetPin(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ext shareddomain.ExtensionID) (ports.PhonePin, error) {
	return s.getPin(ctx, tx, tenantID, ext, false)
}

// GetPinForUpdate reads the extension's PIN holding a row-level FOR UPDATE
// lock until tx finishes so concurrent verification attempts on the same
// extension serialize cleanly (design D9).
func (s *PhonePinStore) GetPinForUpdate(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ext shareddomain.ExtensionID) (ports.PhonePin, error) {
	return s.getPin(ctx, tx, tenantID, ext, true)
}

func (s *PhonePinStore) getPin(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ext shareddomain.ExtensionID, forUpdate bool) (ports.PhonePin, error) {
	var (
		pin             ports.PhonePin
		window, lockEnd *time.Time
	)
	query := `SELECT pin_hash, failures, window_started_at, locked_until, changed_at
		FROM extension_pins WHERE tenant_id = $1 AND extension_id = $2`
	if forUpdate {
		query += ` FOR UPDATE`
	}
	err := tx.QueryRow(ctx, query, tenantID.String(), ext.String()).
		Scan(&pin.Hash, &pin.Lock.Failures, &window, &lockEnd, &pin.ChangedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.PhonePin{}, ports.ErrNotFound
	}
	if err != nil {
		return ports.PhonePin{}, fmt.Errorf("get phone pin: %w", err)
	}
	pin.Lock.WindowStartedAt, pin.Lock.LockedUntil = timeOrZero(window), timeOrZero(lockEnd)
	return pin, nil
}

// RecordPinFailure atomically increments the extension's PIN failure counter
// inside the 15-minute window and locks it for lockDuration upon reaching
// maxFailures, all in one conditional UPDATE ... RETURNING (design D9,
// task 5.3). An already-locked row is left untouched so a locked PIN is
// indistinguishable from a wrong one.
func (s *PhonePinStore) RecordPinFailure(
	ctx context.Context,
	tx pgx.Tx,
	tenantID shareddomain.TenantID,
	ext shareddomain.ExtensionID,
	now time.Time,
	window, lockDuration time.Duration,
	maxFailures int,
) (domain.PinLock, error) {
	var (
		lock            domain.PinLock
		windowT, lockTo *time.Time
	)
	err := tx.QueryRow(ctx, `
		UPDATE extension_pins
		SET
			window_started_at = CASE
				WHEN locked_until IS NOT NULL AND locked_until > $3 THEN window_started_at
				WHEN window_started_at IS NULL OR ($3 - window_started_at) >= make_interval(secs => $4) THEN $3
				ELSE window_started_at
			END,
			failures = CASE
				WHEN locked_until IS NOT NULL AND locked_until > $3 THEN failures
				WHEN window_started_at IS NULL OR ($3 - window_started_at) >= make_interval(secs => $4) THEN 1
				ELSE failures + 1
			END,
			locked_until = CASE
				WHEN locked_until IS NOT NULL AND locked_until > $3 THEN locked_until
				WHEN (CASE
					WHEN window_started_at IS NULL OR ($3 - window_started_at) >= make_interval(secs => $4) THEN 1
					ELSE failures + 1
				END) >= $6 THEN $3 + make_interval(secs => $5)
				ELSE NULL
			END
		WHERE tenant_id = $1 AND extension_id = $2
		RETURNING failures, window_started_at, locked_until`,
		tenantID.String(), ext.String(), now, window.Seconds(), lockDuration.Seconds(), maxFailures,
	).Scan(&lock.Failures, &windowT, &lockTo)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PinLock{}, ports.ErrNotFound
	}
	if err != nil {
		return domain.PinLock{}, fmt.Errorf("record pin failure: %w", err)
	}
	lock.WindowStartedAt, lock.LockedUntil = timeOrZero(windowT), timeOrZero(lockTo)
	return lock, nil
}

// ClearPinFailures resets the failure window iff the extension's PIN is not
// locked at now, returning true when accepted and cleared.
func (s *PhonePinStore) ClearPinFailures(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, ext shareddomain.ExtensionID, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `
		UPDATE extension_pins
		SET failures = 0, window_started_at = NULL, locked_until = NULL
		WHERE tenant_id = $1 AND extension_id = $2
		  AND (locked_until IS NULL OR locked_until <= $3)`,
		tenantID.String(), ext.String(), now)
	if err != nil {
		return false, fmt.Errorf("clear pin failures: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}
