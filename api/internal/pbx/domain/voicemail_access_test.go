package domain_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"atsap-api/internal/pbx/domain"
)

// Scenario "The owner cannot change the limits" (task 1.1, design D9): the
// extension's owner may change the notify email of their own mailbox and
// nothing else; pbx.voicemail.write changes every field; anyone else does
// not see the mailbox at all.
func TestVoicemailAccess_OwnerMayChangeOnlyNotifyEmail(t *testing.T) {
	email, on, n := "ana@example.com", false, 50
	notify := domain.MailboxUpdate{NotifyEmail: &email}
	limits := []domain.MailboxUpdate{
		{Enabled: &on},
		{MaxMessages: &n},
		{MaxMessageSeconds: &n},
		{NotifyEmail: &email, MaxMessages: &n},
	}

	owner := domain.VoicemailAccess{Owner: true}
	assert.NoError(t, owner.AuthorizeUpdate(notify))
	assert.NoError(t, owner.AuthorizeUpdate(domain.MailboxUpdate{}), "an empty update changes nothing")
	for _, u := range limits {
		err := owner.AuthorizeUpdate(u)
		assert.True(t, errors.Is(err, domain.ErrMailboxUpdateNotPermitted), "owner sending %+v: %v", u, err)
	}

	admin := domain.VoicemailAccess{ReadAny: true, Write: true}
	assert.NoError(t, admin.AuthorizeUpdate(notify))
	for _, u := range limits {
		assert.NoError(t, admin.AuthorizeUpdate(u))
	}

	stranger := domain.VoicemailAccess{}
	for _, u := range append(limits, notify) {
		assert.True(t, errors.Is(stranger.AuthorizeUpdate(u), domain.ErrMailboxNotVisible), "a non-owner never sees the mailbox")
	}
	reader := domain.VoicemailAccess{ReadAny: true}
	assert.True(t, errors.Is(reader.AuthorizeUpdate(notify), domain.ErrMailboxUpdateNotPermitted),
		"read_any sees the mailbox but may not change it")

	assert.True(t, owner.MaySee())
	assert.True(t, reader.MaySee())
	assert.False(t, stranger.MaySee())
	assert.True(t, owner.MaySetPin())
	assert.True(t, domain.VoicemailAccess{Write: true}.MaySetPin())
	assert.False(t, reader.MaySetPin())
	assert.False(t, stranger.MaySetPin())
}
