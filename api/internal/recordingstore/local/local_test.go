package local_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/local"
	"atsap-api/internal/recordingstore/recordingstoretest"
)

func TestLocalBackend_Contract(t *testing.T) {
	recordingstoretest.RunBackendContract(t, func(t *testing.T) recordingstore.Backend {
		t.Helper()
		b, err := local.New(t.TempDir())
		require.NoError(t, err)
		return b
	})
}

func TestLocalBackend_PermissionsAndTraversalRefused(t *testing.T) {
	root := filepath.Join(t.TempDir(), "rec")
	b, err := local.New(root)
	require.NoError(t, err)

	st, err := os.Stat(root)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), st.Mode().Perm())

	ctx := context.Background()
	const okPath = "t1/voicemail/m1/msg1"
	require.NoError(t, b.Put(ctx, okPath, bytes.NewReader([]byte("cipher")), 6))

	fst, err := os.Stat(filepath.Join(root, filepath.FromSlash(okPath)))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fst.Mode().Perm())

	for _, bad := range []string{"", "/etc/passwd", "../escape", "t1/../../escape", `t1\evil`, "."} {
		assert.ErrorIs(t, b.Put(ctx, bad, bytes.NewReader([]byte("x")), 1), recordingstore.ErrRefused, bad)
		_, _, gerr := b.Get(ctx, bad, nil)
		assert.ErrorIs(t, gerr, recordingstore.ErrRefused, bad)
		_, serr := b.Stat(ctx, bad)
		assert.ErrorIs(t, serr, recordingstore.ErrRefused, bad)
		assert.ErrorIs(t, b.Delete(ctx, bad), recordingstore.ErrRefused, bad)
	}

	// Partial temp files are ignored by List.
	require.NoError(t, os.WriteFile(filepath.Join(root, "t1", "orphan.partial"), []byte("half"), 0o600))
	listed, err := b.List(ctx, "t1/", "", 10)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, okPath, listed[0].Path)

	// Invalid range offset is refused.
	_, _, err = b.Get(ctx, okPath, &recordingstore.ByteRange{Offset: 99, Length: 5})
	require.ErrorIs(t, err, recordingstore.ErrRefused)

	// Empty dir is refused.
	_, err = local.New("   ")
	require.ErrorIs(t, err, recordingstore.ErrRefused)

	// Default list limit works when limit <= 0.
	listed, err = b.List(ctx, "t1/", "", 0)
	require.NoError(t, err)
	require.Len(t, listed, 1)

	// Cancelled context fails fast.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	require.ErrorIs(t, b.Put(cctx, okPath, bytes.NewReader([]byte("x")), 1), context.Canceled)
	_, _, err = b.Get(cctx, okPath, nil)
	require.ErrorIs(t, err, context.Canceled)
	_, err = b.Stat(cctx, okPath)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, b.Delete(cctx, okPath), context.Canceled)
	_, err = b.List(cctx, "t1/", "", 10)
	require.ErrorIs(t, err, context.Canceled)
}
