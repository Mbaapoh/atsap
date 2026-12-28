package local_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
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
		t.Cleanup(func() { _ = b.Close() })
		return b
	})
}

// newBackend opens a backend on a fresh root and closes it after the test.
func newBackend(t *testing.T, root string) *local.Backend {
	t.Helper()
	b, err := local.New(root)
	require.NoError(t, err)
	t.Cleanup(func() { _ = b.Close() })
	return b
}

// A symlink inside the root that points outside it must not let any
// operation reach outside the root (review of 90e5b8a: Put wrote through
// root/t1 -> /outside).
func TestLocalBackend_SymlinkOutOfRootRefused(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "rec")
	outside := filepath.Join(base, "outside")
	require.NoError(t, os.MkdirAll(filepath.Join(outside, "voicemail", "m"), 0o700))
	victim := filepath.Join(outside, "voicemail", "m", "existing")
	require.NoError(t, os.WriteFile(victim, []byte("secret"), 0o600))

	b := newBackend(t, root)
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "t1")))
	ctx := context.Background()

	err := b.Put(ctx, "t1/voicemail/m/new", bytes.NewReader([]byte("cipher")), 6)
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	_, statErr := os.Lstat(filepath.Join(outside, "voicemail", "m", "new"))
	require.ErrorIs(t, statErr, fs.ErrNotExist, "nothing may be written outside the root")
	entries, err := os.ReadDir(filepath.Join(outside, "voicemail", "m"))
	require.NoError(t, err)
	require.Len(t, entries, 1, "no temp file may be left outside the root")

	_, _, err = b.Get(ctx, "t1/voicemail/m/existing", nil)
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	_, err = b.Stat(ctx, "t1/voicemail/m/existing")
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	require.ErrorIs(t, b.Delete(ctx, "t1/voicemail/m/existing"), recordingstore.ErrRefused)
	_, err = os.Stat(victim)
	require.NoError(t, err, "Delete must not remove a file outside the root")

	_, err = b.List(ctx, "t1/", "", 10)
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	all, err := b.List(ctx, "", "", 10)
	require.NoError(t, err)
	assert.Empty(t, all, "List must not follow a symlink out of the root")

	// A leaf symlink to a file outside is refused too.
	require.NoError(t, os.MkdirAll(filepath.Join(root, "t2", "voicemail", "m"), 0o700))
	require.NoError(t, os.Symlink(victim, filepath.Join(root, "t2", "voicemail", "m", "leaf")))
	_, _, err = b.Get(ctx, "t2/voicemail/m/leaf", nil)
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	_, err = b.Stat(ctx, "t2/voicemail/m/leaf")
	require.ErrorIs(t, err, recordingstore.ErrRefused)
}

// Failures are classified into the port's errors and keep their cause.
func TestClassify(t *testing.T) {
	pathErr := func(e error) error { return &fs.PathError{Op: "open", Path: "x", Err: e} }
	notFound := errors.New("not-exist sentinel")

	cases := []struct {
		name string
		in   error
		want error
	}{
		{"no space is retryable", pathErr(syscall.ENOSPC), recordingstore.ErrUnavailable},
		{"io error is retryable", pathErr(syscall.EIO), recordingstore.ErrUnavailable},
		{"quota is retryable", pathErr(syscall.EDQUOT), recordingstore.ErrUnavailable},
		{"permission denied is refused", pathErr(syscall.EACCES), recordingstore.ErrRefused},
		{"not permitted is refused", pathErr(syscall.EPERM), recordingstore.ErrRefused},
		{"read-only fs is refused", pathErr(syscall.EROFS), recordingstore.ErrRefused},
		{"not a directory is refused", pathErr(syscall.ENOTDIR), recordingstore.ErrRefused},
		{"root escape is refused", pathErr(errors.New("path escapes from parent")), recordingstore.ErrRefused},
		{"missing maps to the caller's sentinel", pathErr(syscall.ENOENT), notFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := local.Classify("op", tc.in, notFound)
			require.ErrorIs(t, got, tc.want)
			require.ErrorIs(t, got, tc.in, "the cause must be kept")
		})
	}

	require.NoError(t, local.Classify("op", nil, notFound))
	require.ErrorIs(t, local.Classify("op", context.Canceled, notFound), context.Canceled)
	got := local.Classify("op", context.DeadlineExceeded, notFound)
	require.ErrorIs(t, got, context.DeadlineExceeded)
	require.NotErrorIs(t, got, recordingstore.ErrUnavailable)
}

func TestLocalBackend_PermissionDeniedIsRefused(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	root := filepath.Join(t.TempDir(), "rec")
	b := newBackend(t, root)
	require.NoError(t, os.Chmod(root, 0o500))
	t.Cleanup(func() { _ = os.Chmod(root, 0o700) })

	err := b.Put(context.Background(), "t1/voicemail/m/x", bytes.NewReader([]byte("x")), 1)
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	require.ErrorIs(t, err, fs.ErrPermission, "the cause must be kept")
}

func TestLocalBackend_PutKeepsReaderCause(t *testing.T) {
	b := newBackend(t, t.TempDir())
	boom := errors.New("spool read failed")
	err := b.Put(context.Background(), "t1/voicemail/m/x", failingReader{err: boom}, 10)
	require.ErrorIs(t, err, boom)
	_, statErr := b.Stat(context.Background(), "t1/voicemail/m/x")
	require.ErrorIs(t, statErr, recordingstore.ErrNotFound)
}

func TestLocalBackend_PutHonoursSize(t *testing.T) {
	root := t.TempDir()
	b := newBackend(t, root)
	ctx := context.Background()

	for _, tc := range []struct {
		name string
		size int64
	}{{"short source", 5}, {"long source", 2}} {
		t.Run(tc.name, func(t *testing.T) {
			path := "t1/voicemail/m/" + map[int64]string{5: "short", 2: "long"}[tc.size]
			err := b.Put(ctx, path, bytes.NewReader([]byte("abc")), tc.size)
			require.ErrorIs(t, err, recordingstore.ErrRefused)
			_, statErr := b.Stat(ctx, path)
			require.ErrorIs(t, statErr, recordingstore.ErrNotFound)
		})
	}
	entries, err := os.ReadDir(filepath.Join(root, "t1", "voicemail", "m"))
	require.NoError(t, err)
	assert.Empty(t, entries, "a refused put leaves no temp file")

	// A negative size means unknown: the whole reader is stored.
	require.NoError(t, b.Put(ctx, "t1/voicemail/m/unknown", bytes.NewReader([]byte("abc")), -1))
	info, err := b.Stat(ctx, "t1/voicemail/m/unknown")
	require.NoError(t, err)
	assert.Equal(t, int64(3), info.Size)
}

// List reads only the prefix's subtree: an unreadable directory elsewhere
// under the root does not affect it.
func TestLocalBackend_ListWalksOnlyThePrefix(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	root := t.TempDir()
	b := newBackend(t, root)
	ctx := context.Background()
	require.NoError(t, b.Put(ctx, "ta/voicemail/m/1", bytes.NewReader([]byte("x")), 1))
	require.NoError(t, b.Put(ctx, "ta/voicemail/m/2", bytes.NewReader([]byte("x")), 1))
	require.NoError(t, b.Put(ctx, "tb/voicemail/m/1", bytes.NewReader([]byte("x")), 1))
	locked := filepath.Join(root, "tb")
	require.NoError(t, os.Chmod(locked, 0o000))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })

	got, err := b.List(ctx, "ta/voicemail/", "", 10)
	require.NoError(t, err)
	require.Len(t, got, 2)
	got, err = b.List(ctx, "ta/voice", "", 10)
	require.NoError(t, err)
	require.Len(t, got, 2)

	_, err = b.List(ctx, "tb/", "", 10)
	require.ErrorIs(t, err, recordingstore.ErrRefused)

	for _, bad := range []string{"/abs", "../x", "ta/../../x", `ta\x`} {
		_, err = b.List(ctx, bad, "", 10)
		require.ErrorIs(t, err, recordingstore.ErrRefused, bad)
	}
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

func TestLocalBackend_PermissionsAndTraversalRefused(t *testing.T) {
	root := filepath.Join(t.TempDir(), "rec")
	b := newBackend(t, root)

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
