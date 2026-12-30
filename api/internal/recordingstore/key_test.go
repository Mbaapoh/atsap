package recordingstore_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
)

func TestKey_Constructors(t *testing.T) {
	tenant := shareddomain.NewTenantID()
	mailbox := uuid.New()
	msg := uuid.New()
	greet := uuid.New()

	assert.True(t, (recordingstore.Key{}).IsZero())
	assert.Equal(t, "platform:local", recordingstore.PlatformLocal.String())

	mk := recordingstore.VoicemailMessageKey(tenant, mailbox, msg)
	assert.False(t, mk.IsZero())
	assert.Equal(t, tenant, mk.TenantID())
	assert.Equal(t, "voicemail", mk.Namespace())
	assert.Equal(t, tenant.String()+"/voicemail/"+mailbox.String()+"/"+msg.String(), mk.String())

	for _, kind := range []string{
		recordingstore.GreetingUnavailable,
		recordingstore.GreetingBusy,
		recordingstore.GreetingName,
		recordingstore.GreetingTemporary,
	} {
		gk, err := recordingstore.VoicemailGreetingKey(tenant, mailbox, kind, greet)
		require.NoError(t, err)
		assert.Equal(t, tenant.String()+"/voicemail/"+mailbox.String()+"/greeting-"+kind+"-"+greet.String(), gk.String())
		assert.Equal(t, "voicemail", gk.Namespace())
		assert.Equal(t, tenant, gk.TenantID())
	}

	_, err := recordingstore.VoicemailGreetingKey(tenant, mailbox, "../evil", greet)
	require.ErrorIs(t, err, recordingstore.ErrRefused)

	parsedMsg, err := recordingstore.ParseKey(tenant, mk.String())
	require.NoError(t, err)
	assert.Equal(t, mk, parsedMsg)

	gk, err := recordingstore.VoicemailGreetingKey(tenant, mailbox, recordingstore.GreetingTemporary, greet)
	require.NoError(t, err)
	parsedGreet, err := recordingstore.ParseKey(tenant, gk.String())
	require.NoError(t, err)
	assert.Equal(t, gk, parsedGreet)

	otherTenant := shareddomain.NewTenantID()
	_, err = recordingstore.ParseKey(otherTenant, mk.String())
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	_, err = recordingstore.ParseKey(tenant, tenant.String()+"/voicemail/not-a-uuid/"+msg.String())
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	_, err = recordingstore.ParseKey(tenant, tenant.String()+"/other/"+mailbox.String()+"/"+msg.String())
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	_, err = recordingstore.ParseKey(tenant, tenant.String()+"/voicemail/"+mailbox.String()+"/greeting-bad")
	require.ErrorIs(t, err, recordingstore.ErrRefused)
}
