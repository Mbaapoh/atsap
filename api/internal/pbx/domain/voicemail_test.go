package domain_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
	shareddomain "atsap-api/internal/shared/domain"
)

// requireVoicemailField asserts err refuses field with the contract text
// (pbx-voicemail 1.0c, docs/API.md): the console maps these texts from one
// table, so they are contract.
func requireVoicemailField(t *testing.T, err error, field, text string) {
	t.Helper()
	require.Error(t, err)
	var fe *domain.VoicemailFieldError
	require.True(t, errors.As(err, &fe), "a %T, not a field refusal", err)
	assert.Equal(t, field, fe.Field)
	assert.Equal(t, text, err.Error())
}

// Scenario "A value outside its range is refused" (task 1.1): the mailbox
// limits accept their bounds (10 and 600 seconds, 10 and 1000 messages)
// and refuse one past each with the frozen texts.
func TestMailboxConfig_RangesAndRefusalTexts(t *testing.T) {
	def := domain.DefaultMailboxConfig()
	assert.Equal(t, domain.MailboxConfig{Enabled: true, MaxMessages: 100, MaxMessageSeconds: 180}, def,
		"enabled, no notify email, 100 messages of 180 seconds (LLD-03 §3.4 item 8)")
	require.NoError(t, def.Validate())

	for _, ok := range []int{10, 180, 600} {
		c := def
		c.MaxMessageSeconds = ok
		assert.NoError(t, c.Validate(), "%d seconds is in range", ok)
	}
	for _, bad := range []int{0, 5, 9, 601} {
		c := def
		c.MaxMessageSeconds = bad
		requireVoicemailField(t, c.Validate(), "max_message_seconds", "Between 10 and 600 seconds")
	}
	for _, ok := range []int{10, 1000} {
		c := def
		c.MaxMessages = ok
		assert.NoError(t, c.Validate(), "%d messages is in range", ok)
	}
	for _, bad := range []int{9, 1001} {
		c := def
		c.MaxMessages = bad
		requireVoicemailField(t, c.Validate(), "max_messages", "Between 10 and 1000 messages")
	}
}

// The notify email: empty (notices go to the owner's sign-in email) or one
// plain address of at most 254 characters, the rule the console mock
// applies.
func TestMailboxConfig_NotifyEmail(t *testing.T) {
	def := domain.DefaultMailboxConfig()
	for _, ok := range []string{"", "ana@example.com", "a.b+vm@sub.example.co.uk", strings.Repeat("a", 242) + "@example.com"} {
		c := def
		c.NotifyEmail = ok
		assert.NoError(t, c.Validate(), "%q is accepted", ok)
	}
	for _, bad := range []string{
		"ana", "ana@", "@example.com", "ana@example", "ana @example.com", "ana@exa mple.com",
		"a@b@example.com", "Ana <ana@example.com>", strings.Repeat("a", 243) + "@example.com",
	} {
		c := def
		c.NotifyEmail = bad
		requireVoicemailField(t, c.Validate(), "notify_email", "Enter a valid email address")
	}
}

// Scenario "A retention outside its range is refused" (task 1.1): the
// tenant settings' defaults and ranges.
func TestVoicemailSettings_Ranges(t *testing.T) {
	def := domain.DefaultVoicemailSettings()
	assert.Equal(t, domain.VoicemailSettings{RetentionDays: 180, EmailLinkDays: 7, RequirePinOwnDevice: true}, def)
	require.NoError(t, def.Validate())

	for _, ok := range []int{7, 3650} {
		s := def
		s.RetentionDays = ok
		assert.NoError(t, s.Validate())
	}
	for _, bad := range []int{0, 3, 6, 3651} {
		s := def
		s.RetentionDays = bad
		requireVoicemailField(t, s.Validate(), "retention_days", "Keep messages between 7 and 3650 days")
	}
	for _, ok := range []int{1, 30} {
		s := def
		s.EmailLinkDays = ok
		assert.NoError(t, s.Validate())
	}
	for _, bad := range []int{0, 31} {
		s := def
		s.EmailLinkDays = bad
		requireVoicemailField(t, s.Validate(), "email_link_days", "Links last between 1 and 30 days")
	}
	s := def
	s.RequirePinOwnDevice = false
	assert.NoError(t, s.Validate(), "the PIN may be waived on the own phone")
}

// Design D2: a mailbox is the extension's: numbered and named after it,
// created with the defaults, and kept in step when the extension's name
// changes; its id and limits stay.
func TestMailbox_NumberAndNameFollowTheExtension(t *testing.T) {
	ext := domain.Extension{ID: shareddomain.NewExtensionID(), Number: "1001", DisplayName: "Ana Ndip"}
	id := uuid.New()
	mb := domain.NewMailbox(id, ext)
	assert.Equal(t, id, mb.ID)
	assert.Equal(t, ext.ID, mb.ExtensionID)
	assert.Equal(t, "1001", mb.Number)
	assert.Equal(t, "Ana Ndip", mb.Name)
	assert.Equal(t, domain.DefaultMailboxConfig(), mb.Config)

	mb.Config.MaxMessages = 50
	ext.DisplayName = "Ana N."
	moved := mb.FollowExtension(ext)
	assert.Equal(t, "Ana N.", moved.Name)
	assert.Equal(t, "1001", moved.Number)
	assert.Equal(t, id, moved.ID)
	assert.Equal(t, 50, moved.Config.MaxMessages, "the limits are the mailbox's own")
}

// A partial update changes only what is present, and an empty notify
// email clears it.
func TestMailboxUpdate_AppliesOnlyPresentFields(t *testing.T) {
	cfg := domain.MailboxConfig{Enabled: true, NotifyEmail: "ana@example.com", MaxMessages: 100, MaxMessageSeconds: 180}
	assert.Equal(t, cfg, domain.MailboxUpdate{}.Apply(cfg))
	assert.True(t, domain.MailboxUpdate{}.IsEmpty())

	off, secs, empty := false, 120, ""
	got := domain.MailboxUpdate{Enabled: &off, MaxMessageSeconds: &secs}.Apply(cfg)
	assert.Equal(t, domain.MailboxConfig{Enabled: false, NotifyEmail: "ana@example.com", MaxMessages: 100, MaxMessageSeconds: 120}, got)
	assert.Empty(t, domain.MailboxUpdate{NotifyEmail: &empty}.Apply(cfg).NotifyEmail, "an empty notify email clears it")
}
