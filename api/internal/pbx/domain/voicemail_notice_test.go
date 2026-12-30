package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

func TestResolveNoticeRecipient(t *testing.T) {
	r, ok := domain.ResolveNoticeRecipient("notify@example.com", "owner@example.com")
	assert.True(t, ok)
	assert.Equal(t, "notify@example.com", r)

	r, ok = domain.ResolveNoticeRecipient("  ", "owner@example.com")
	assert.True(t, ok)
	assert.Equal(t, "owner@example.com", r)

	_, ok = domain.ResolveNoticeRecipient("", " ")
	assert.False(t, ok)
}

func TestVoicemailNoticeRetryDelay(t *testing.T) {
	cases := []struct {
		attempt int
		want    time.Duration
		ok      bool
	}{
		{1, 30 * time.Second, true},
		{2, 2 * time.Minute, true},
		{3, 10 * time.Minute, true},
		{4, time.Hour, true},
		{5, 0, false},
	}
	for _, tc := range cases {
		got, ok := domain.VoicemailNoticeRetryDelay(tc.attempt)
		assert.Equal(t, tc.ok, ok)
		assert.Equal(t, tc.want, got)
	}
}

func TestBuildVoicemailNoticeAndFullAndRetention(t *testing.T) {
	loc, err := time.LoadLocation("Africa/Douala")
	require.NoError(t, err)
	at := time.Date(2026, 12, 30, 7, 15, 0, 0, time.UTC)

	subj, body := domain.BuildVoicemailNotice(domain.VoicemailNoticeInput{
		MailboxNumber: "1001",
		CallerNumber:  "+237670000001",
		CallerName:    "Jean",
		ReceivedAt:    at,
		Location:      loc,
		DurationMS:    12500,
		ConsoleURL:    "https://atsap.example.com/",
		MessageID:     "msg-123",
	})
	assert.Contains(t, subj, "1001")
	assert.Contains(t, subj, "Jean (+237670000001)")
	assert.Contains(t, body, "2026-12-30 08:15 WAT")
	assert.Contains(t, body, "Length: 12 s")
	assert.Contains(t, body, "https://atsap.example.com/voicemail/msg-123")
	assert.NotContains(t, body, "platform:local")

	subj2, _ := domain.BuildVoicemailNotice(domain.VoicemailNoticeInput{
		MailboxNumber: "1001",
		CallerName:    "Reception",
		ReceivedAt:    at,
		ConsoleURL:    "https://atsap.example.com",
		MessageID:     "msg-456",
	})
	assert.Contains(t, subj2, "Reception")

	subj3, _ := domain.BuildVoicemailNotice(domain.VoicemailNoticeInput{
		MailboxNumber: "1001",
		ReceivedAt:    at,
		ConsoleURL:    "https://atsap.example.com",
		MessageID:     "msg-789",
	})
	assert.Contains(t, subj3, "Unknown caller")

	fSubj, fBody := domain.BuildMailboxFullNotice("1001", "")
	assert.Contains(t, fSubj, "1001")
	assert.Contains(t, fBody, "Mailbox 1001 (1001)")

	assert.False(t, domain.IsMessageRetentionDue(at.Add(time.Minute), at))
	assert.True(t, domain.IsMessageRetentionDue(at, at))
}
