package acl_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/acl"
)

type stubRecordingReader struct {
	data []byte
	err  error
}

func (r stubRecordingReader) Get(_ context.Context, _ shareddomain.TenantID, _ recordingstore.StoreRef, _ recordingstore.Key, _ *recordingstore.ByteRange) (io.ReadCloser, recordingstore.Info, error) {
	if r.err != nil {
		return nil, recordingstore.Info{}, r.err
	}
	return io.NopCloser(bytes.NewReader(r.data)), recordingstore.Info{Size: int64(len(r.data))}, nil
}

func TestTmpfsMediaStager_StageReleaseModeAndCleanup(t *testing.T) {
	dir := t.TempDir()
	payload := []byte("RIFF\x24\x00\x00\x00WAVEfmt test-audio")
	stager, err := acl.NewTmpfsMediaStager(dir, stubRecordingReader{data: payload},
		acl.WithStageEngineDir("/var/lib/atsapbx/media-play"))
	require.NoError(t, err)
	defer func() { _ = stager.Close() }()

	tenant := shareddomain.NewTenantID()
	key := recordingstore.VoicemailMessageKey(tenant, uuid.New(), uuid.New())

	uri, release, err := stager.Stage(context.Background(), tenant, recordingstore.PlatformLocal, key)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(uri, "sound:/var/lib/atsapbx/media-play/play-"), "got %q", uri)
	assert.False(t, strings.HasSuffix(uri, ".wav"), "Asterisk sound URI omits .wav")

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	fileName := entries[0].Name()
	assert.True(t, strings.HasPrefix(fileName, "play-") && strings.HasSuffix(fileName, ".wav"))

	fullPath := filepath.Join(dir, fileName)
	info, err := os.Stat(fullPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), info.Mode().Perm())

	got, err := os.ReadFile(fullPath)
	require.NoError(t, err)
	assert.Equal(t, payload, got)

	// Release removes the file and is idempotent.
	release()
	release()
	_, err = os.Stat(fullPath)
	assert.True(t, os.IsNotExist(err))
}

func TestTmpfsMediaStager_DeadlineSweepAndCleanAll(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	stager, err := acl.NewTmpfsMediaStager(dir, stubRecordingReader{data: []byte("audio")},
		acl.WithStageMaxAge(40*time.Millisecond),
		acl.WithStageClock(func() time.Time { return now }))
	require.NoError(t, err)
	defer func() { _ = stager.Close() }()

	tenant := shareddomain.NewTenantID()
	key := recordingstore.VoicemailMessageKey(tenant, uuid.New(), uuid.New())

	_, _, err = stager.Stage(context.Background(), tenant, "", key)
	require.NoError(t, err)

	// Never calling release: safety deadline removes it automatically.
	require.Eventually(t, func() bool {
		entries, _ := os.ReadDir(dir)
		return len(entries) == 0
	}, time.Second, 10*time.Millisecond)

	// Seed stale play-* file, fresh play-* file, and unrelated file.
	stalePath := filepath.Join(dir, "play-stale.wav")
	freshPath := filepath.Join(dir, "play-fresh.wav")
	otherPath := filepath.Join(dir, "keep.txt")
	for _, p := range []string{stalePath, freshPath, otherPath} {
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o640))
	}
	require.NoError(t, os.Chtimes(stalePath, now.Add(-20*time.Minute), now.Add(-20*time.Minute)))
	require.NoError(t, os.Chtimes(freshPath, now.Add(-1*time.Minute), now.Add(-1*time.Minute)))

	removed, err := stager.Sweep(10 * time.Minute)
	require.NoError(t, err)
	assert.Equal(t, 1, removed)
	_, err = os.Stat(stalePath)
	assert.True(t, os.IsNotExist(err))
	_, err = os.Stat(freshPath)
	assert.NoError(t, err)
	_, err = os.Stat(otherPath)
	assert.NoError(t, err)

	// CleanAll removes all remaining play-*.wav files on startup while leaving unrelated files.
	removed, err = stager.CleanAll()
	require.NoError(t, err)
	assert.Equal(t, 1, removed)
	_, err = os.Stat(freshPath)
	assert.True(t, os.IsNotExist(err))
	_, err = os.Stat(otherPath)
	assert.NoError(t, err)
}

func TestTmpfsMediaStager_ReadErrorLeavesNoFile(t *testing.T) {
	dir := t.TempDir()
	stager, err := acl.NewTmpfsMediaStager(dir, stubRecordingReader{err: errors.New("decrypt failed")})
	require.NoError(t, err)
	defer func() { _ = stager.Close() }()

	tenant := shareddomain.NewTenantID()
	key := recordingstore.VoicemailMessageKey(tenant, uuid.New(), uuid.New())

	_, _, err = stager.Stage(context.Background(), tenant, recordingstore.PlatformLocal, key)
	require.Error(t, err)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}
