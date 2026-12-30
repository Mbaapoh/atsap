package domain_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

func TestMessageFolderTransitions(t *testing.T) {
	got, err := domain.TransitionMessageFolder(domain.FolderNew, domain.FolderSaved)
	require.NoError(t, err)
	assert.Equal(t, domain.FolderSaved, got)

	got, err = domain.TransitionMessageFolder(domain.FolderSaved, domain.FolderNew)
	require.NoError(t, err)
	assert.Equal(t, domain.FolderNew, got)

	_, err = domain.TransitionMessageFolder("archive", domain.FolderSaved)
	require.ErrorIs(t, err, domain.ErrMessageFolderInvalid)
	_, err = domain.TransitionMessageFolder(domain.FolderNew, "deleted")
	require.ErrorIs(t, err, domain.ErrMessageFolderInvalid)
}

func TestAuthorizeMessageRead(t *testing.T) {
	assert.NoError(t, domain.AuthorizeMessageRead(domain.VoicemailAccess{Owner: true}, ""))
	assert.ErrorIs(t, domain.AuthorizeMessageRead(domain.VoicemailAccess{}, "check"), domain.ErrMailboxNotVisible)
	assert.ErrorIs(t, domain.AuthorizeMessageRead(domain.VoicemailAccess{ReadAny: true}, "   "), domain.ErrListenReasonRequired)
	assert.NoError(t, domain.AuthorizeMessageRead(domain.VoicemailAccess{ReadAny: true}, "QA review"))
	assert.NoError(t, domain.AuthorizeMessageRead(domain.VoicemailAccess{Write: true}, "Incident #42"))
}

func TestIsEmailLinkExpired(t *testing.T) {
	received := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	assert.False(t, domain.IsEmailLinkExpired(received, 7, received.Add(6*24*time.Hour)))
	assert.True(t, domain.IsEmailLinkExpired(received, 7, received.Add(7*24*time.Hour)))
	assert.True(t, domain.IsEmailLinkExpired(received, 0, received))
}

func TestMailboxMWIName(t *testing.T) {
	id := uuid.MustParse("01234567-89ab-cdef-0123-456789abcdef")
	assert.Equal(t, "vm_0123456789abcdef0123456789abcdef", domain.MailboxMWIName(id))
}
