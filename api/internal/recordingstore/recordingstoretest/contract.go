// Package recordingstoretest holds the shared Backend contract suite
// (pbx-voicemail task 2.0c, design D11). Every storage adapter (`local`,
// and later `s3` in `recording-store-s3`) must pass RunBackendContract.
package recordingstoretest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/recordingstore"
)

// RunBackendContract verifies atomic Put, Stat, full and ranged Get,
// not-found semantics, idempotent Delete, and deterministic paginated List
// by prefix.
func RunBackendContract(t *testing.T, newBackend func(t *testing.T) recordingstore.Backend) {
	t.Helper()
	ctx := context.Background()

	t.Run("put stat get and ranged get", func(t *testing.T) {
		b := newBackend(t)
		payload := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
		const path = "tenant-a/voicemail/mb-1/msg-1"

		require.NoError(t, b.Put(ctx, path, bytes.NewReader(payload), int64(len(payload))))

		info, err := b.Stat(ctx, path)
		require.NoError(t, err)
		assert.Equal(t, path, info.Path)
		assert.Equal(t, int64(len(payload)), info.Size)
		assert.False(t, info.ModifiedAt.IsZero())

		rc, sz, err := b.Get(ctx, path, nil)
		require.NoError(t, err)
		got, err := io.ReadAll(rc)
		require.NoError(t, rc.Close())
		require.NoError(t, err)
		assert.Equal(t, int64(len(payload)), sz)
		assert.Equal(t, payload, got)

		// Middle range
		rc, sz, err = b.Get(ctx, path, &recordingstore.ByteRange{Offset: 10, Length: 6})
		require.NoError(t, err)
		got, err = io.ReadAll(rc)
		require.NoError(t, rc.Close())
		require.NoError(t, err)
		assert.Equal(t, int64(6), sz)
		assert.Equal(t, payload[10:16], got)

		// Open-ended range
		rc, sz, err = b.Get(ctx, path, &recordingstore.ByteRange{Offset: 30, Length: 0})
		require.NoError(t, err)
		got, err = io.ReadAll(rc)
		require.NoError(t, rc.Close())
		require.NoError(t, err)
		assert.Equal(t, int64(6), sz)
		assert.Equal(t, payload[30:], got)
	})

	t.Run("not found and idempotent delete", func(t *testing.T) {
		b := newBackend(t)
		const missing = "tenant-a/voicemail/mb-1/does-not-exist"

		_, err := b.Stat(ctx, missing)
		require.ErrorIs(t, err, recordingstore.ErrNotFound)

		_, _, err = b.Get(ctx, missing, nil)
		require.ErrorIs(t, err, recordingstore.ErrNotFound)

		require.NoError(t, b.Delete(ctx, missing))

		const path = "tenant-a/voicemail/mb-1/temp"
		require.NoError(t, b.Put(ctx, path, bytes.NewReader([]byte("x")), 1))
		require.NoError(t, b.Delete(ctx, path))
		require.NoError(t, b.Delete(ctx, path))
		_, err = b.Stat(ctx, path)
		require.ErrorIs(t, err, recordingstore.ErrNotFound)
	})

	t.Run("list by prefix with pagination", func(t *testing.T) {
		b := newBackend(t)
		paths := []string{
			"tenant-a/voicemail/mb-1/001",
			"tenant-a/voicemail/mb-1/002",
			"tenant-a/voicemail/mb-1/003",
			"tenant-b/voicemail/mb-9/001",
		}
		for _, p := range paths {
			require.NoError(t, b.Put(ctx, p, bytes.NewReader([]byte("data")), 4))
		}

		page1, err := b.List(ctx, "tenant-a/voicemail/", "", 2)
		require.NoError(t, err)
		require.Len(t, page1, 2)
		assert.Equal(t, paths[0], page1[0].Path)
		assert.Equal(t, paths[1], page1[1].Path)

		page2, err := b.List(ctx, "tenant-a/voicemail/", page1[1].Path, 2)
		require.NoError(t, err)
		require.Len(t, page2, 1)
		assert.Equal(t, paths[2], page2[0].Path)

		empty, err := b.List(ctx, "tenant-c/", "", 10)
		require.NoError(t, err)
		assert.Empty(t, empty)
	})

	t.Run("atomic put leaves no object on reader error", func(t *testing.T) {
		b := newBackend(t)
		const path = "tenant-a/voicemail/mb-1/broken"
		err := b.Put(ctx, path, errReader{}, 10)
		require.Error(t, err)
		_, statErr := b.Stat(ctx, path)
		require.ErrorIs(t, statErr, recordingstore.ErrNotFound)
	})
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom") }
