//go:build integration

package application

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

type failingSpoolDeleter struct {
	err error
}

func (f failingSpoolDeleter) Delete(_ context.Context, _ string) error {
	return f.err
}

// pbx-voicemail 3.4 (design D4/D11, PRD principle 4): engine spool names and
// storage keys must never appear in Warn (or higher) logs or returned errors
// that telephony logs at Warn.
func TestDepositSession_RedactsSpoolAndGreetingKeyFromWarnLogs(t *testing.T) {
	t.Parallel()

	tenantID := shareddomain.NewTenantID()
	mailboxID := uuid.New()

	t.Run("spool delete failure logs fixed message at Warn and error only at Debug", func(t *testing.T) {
		t.Parallel()

		const secretSpool = "vm-deadbeef0123456789abcdef01234567"
		var warnBuf, debugBuf bytes.Buffer
		warnLogger := slog.New(slog.NewTextHandler(&warnBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
		debugLogger := slog.New(slog.NewTextHandler(&debugBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

		for name, logger := range map[string]*slog.Logger{"warn": warnLogger, "debug": debugLogger} {
			s := NewVoicemailDepositSession(
				nil, nil,
				VoicemailDepositDeps{
					Spool: failingSpoolDeleter{
						err: errors.New("ari DELETE /recordings/stored/" + secretSpool + ": status 500"),
					},
					Logger: logger,
				},
				tenantID, mailboxID, "unavailable", "1001", "", nil,
			)
			s.phase = phaseRecording
			s.spoolName = secretSpool

			cmds, err := s.On(context.Background(), telephonyports.MediaEvent{
				Kind:     telephonyports.MediaEventRecordingFinished,
				Duration: 1500 * time.Millisecond,
			})
			require.NoError(t, err, name)
			require.Len(t, cmds, 1, name)
			assert.Equal(t, telephonyports.MediaCommandHangup, cmds[0].Kind, name)
		}

		warnOut := warnBuf.String()
		assert.Contains(t, warnOut, "pbx: delete discarded voicemail spool failed")
		assert.Contains(t, warnOut, tenantID.String())
		assert.Contains(t, warnOut, mailboxID.String())
		assert.NotContains(t, warnOut, secretSpool)
		assert.NotContains(t, warnOut, "/recordings/stored/")

		debugOut := debugBuf.String()
		assert.Contains(t, debugOut, "level=DEBUG")
		assert.Contains(t, debugOut, secretSpool)
		for _, line := range strings.Split(strings.TrimSpace(debugOut), "\n") {
			if strings.Contains(line, "level=WARN") {
				assert.NotContains(t, line, secretSpool)
				assert.NotContains(t, line, "/recordings/stored/")
			}
		}
	})

	t.Run("invalid stored greeting key is redacted from returned error and Warn logs", func(t *testing.T) {
		t.Parallel()

		const badKey = "t/secret-tenant-leak/vm/secret-greeting-key.enc"
		var warnBuf, debugBuf bytes.Buffer

		for _, tc := range []struct {
			buf   *bytes.Buffer
			level slog.Level
		}{
			{&warnBuf, slog.LevelWarn},
			{&debugBuf, slog.LevelDebug},
		} {
			s := NewVoicemailDepositSession(
				nil, nil,
				VoicemailDepositDeps{
					Logger: slog.New(slog.NewTextHandler(tc.buf, &slog.HandlerOptions{Level: tc.level})),
				},
				tenantID, mailboxID, "unavailable", "1001", "", nil,
			)
			_, err := s.storedGreetingCommand(badKey)
			require.ErrorIs(t, err, errStoredGreetingKeyInvalid)
			assert.NotContains(t, err.Error(), "secret-tenant-leak")
			assert.NotContains(t, err.Error(), "secret-greeting-key")
		}

		assert.Empty(t, warnBuf.String())
		assert.Contains(t, debugBuf.String(), "level=DEBUG")
		assert.Contains(t, debugBuf.String(), "secret-greeting-key")
	})
}
