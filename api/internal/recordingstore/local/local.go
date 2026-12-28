// Package local implements recordingstore.Backend on a local directory
// (pbx-voicemail task 2.2, design D11). Writes go to a .partial sibling,
// are fsync'd, atomically renamed into place, and the parent directory is
// fsync'd. Directories are created 0700 and files 0600.
//
// Every filesystem operation goes through an os.Root opened on the
// configured directory, so the operating system confines access to it: a
// symlink inside the root that points outside is refused rather than
// followed (review of task 2.2). Paths are also checked as text first, so
// an obviously bad key is refused before any system call.
package local

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"

	"atsap-api/internal/recordingstore"
)

const (
	dirPerm  = 0o700
	filePerm = 0o600
	partial  = ".partial"
)

// Backend stores ciphertext blobs under one directory.
type Backend struct {
	root *os.Root
}

var _ recordingstore.Backend = (*Backend)(nil)

// New returns a local Backend rooted at dir, creating dir (0700) if needed.
// The caller closes it with Close when the process stops.
func New(dir string) (*Backend, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("recording local dir is empty: %w", recordingstore.ErrRefused)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve local dir: %w: %w", recordingstore.ErrRefused, err)
	}
	if err := os.MkdirAll(abs, dirPerm); err != nil {
		return nil, classify("create local dir", err, recordingstore.ErrUnavailable)
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return nil, classify("open local dir", err, recordingstore.ErrUnavailable)
	}
	return &Backend{root: root}, nil
}

// Close releases the root directory handle.
func (b *Backend) Close() error {
	return b.root.Close()
}

// validate checks a slash-delimited object path as text and returns it in
// the root's native form. The os.Root does the real confinement; this
// refuses absolute, traversing or empty paths early with ErrRefused.
func validate(keyPath string) (string, error) {
	if keyPath == "" || strings.HasPrefix(keyPath, "/") || strings.Contains(keyPath, "\\") || strings.ContainsRune(keyPath, 0) {
		return "", fmt.Errorf("invalid recording path %q: %w", keyPath, recordingstore.ErrRefused)
	}
	clean := path.Clean(keyPath)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("recording path escapes root %q: %w", keyPath, recordingstore.ErrRefused)
	}
	return filepath.FromSlash(clean), nil
}

// classify maps a filesystem error onto the port's errors, keeping the
// cause: a missing file becomes notExist (ErrNotFound for reads,
// ErrUnavailable for writes); permission, read-only and layout errors are
// ErrRefused (retrying cannot help until the configuration changes); any
// other system error (no space, I/O, quota) is ErrUnavailable. An error
// that is not a system errno comes from os.Root itself, a path escaping
// the root through a symlink, and is ErrRefused. Context errors pass
// through unchanged.
func classify(op string, err error, notExist error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w: %w", op, notExist, err)
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case syscall.EACCES, syscall.EPERM, syscall.EROFS, syscall.ENOTDIR, syscall.EISDIR,
			syscall.ELOOP, syscall.ENAMETOOLONG, syscall.EINVAL:
			return fmt.Errorf("%s: %w: %w", op, recordingstore.ErrRefused, err)
		default:
			return fmt.Errorf("%s: %w: %w", op, recordingstore.ErrUnavailable, err)
		}
	}
	return fmt.Errorf("%s: %w: %w", op, recordingstore.ErrRefused, err)
}

// sourceError marks a failure to read the caller's reader, which is the
// caller's to classify, not the backend's.
type sourceError struct{ err error }

func (e sourceError) Error() string { return e.err.Error() }
func (e sourceError) Unwrap() error { return e.err }

type sourceReader struct{ r io.Reader }

func (s sourceReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		err = sourceError{err: err}
	}
	return n, err
}

// Put writes r atomically to path: temp .partial sibling -> fsync -> rename
// -> dir fsync. A non-negative size must match the bytes read, or nothing
// is stored and ErrRefused is returned; a negative size means unknown.
func (b *Backend) Put(ctx context.Context, keyPath string, r io.Reader, size int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := validate(keyPath)
	if err != nil {
		return err
	}
	dir := filepath.Dir(target)
	if err := b.root.MkdirAll(dir, dirPerm); err != nil {
		return classify("create object dir", err, recordingstore.ErrUnavailable)
	}
	var rnd [8]byte
	_, _ = rand.Read(rnd[:]) // crypto/rand.Read never fails (Go 1.24+)
	tmpPath := target + "." + hex.EncodeToString(rnd[:]) + partial
	f, err := b.root.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, filePerm)
	if err != nil {
		return classify("create temp object", err, recordingstore.ErrUnavailable)
	}
	cleanup := func() {
		_ = f.Close()
		_ = b.root.Remove(tmpPath)
	}

	src := io.Reader(sourceReader{r: r})
	if size >= 0 {
		src = io.LimitReader(src, size+1) // one extra byte detects a long source
	}
	n, err := io.Copy(f, src)
	if err != nil {
		cleanup()
		var se sourceError
		if errors.As(err, &se) {
			return fmt.Errorf("read object source: %w", se.err)
		}
		return classify("write object", err, recordingstore.ErrUnavailable)
	}
	if size >= 0 && n != size {
		cleanup()
		return fmt.Errorf("object source gave %d bytes, want %d: %w", n, size, recordingstore.ErrRefused)
	}
	if err := ctx.Err(); err != nil {
		cleanup()
		return err
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return classify("fsync temp object", err, recordingstore.ErrUnavailable)
	}
	if err := f.Close(); err != nil {
		_ = b.root.Remove(tmpPath)
		return classify("close temp object", err, recordingstore.ErrUnavailable)
	}
	if err := b.root.Rename(tmpPath, target); err != nil {
		_ = b.root.Remove(tmpPath)
		return classify("rename object", err, recordingstore.ErrUnavailable)
	}
	if err := b.syncDir(dir); err != nil {
		return classify("fsync object dir", err, recordingstore.ErrUnavailable)
	}
	return nil
}

// open opens a regular object file through the root; anything else
// (a directory, a device) is reported as not found.
func (b *Backend) open(op, keyPath string) (*os.File, fs.FileInfo, error) {
	target, err := validate(keyPath)
	if err != nil {
		return nil, nil, err
	}
	f, err := b.root.Open(target)
	if err != nil {
		return nil, nil, classify(op, err, recordingstore.ErrNotFound)
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, classify(op, err, recordingstore.ErrNotFound)
	}
	if !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, fmt.Errorf("%s: %q is not an object: %w", op, keyPath, recordingstore.ErrNotFound)
	}
	return f, st, nil
}

// Get opens path and streams all bytes or the requested ByteRange using ReadAt.
func (b *Backend) Get(ctx context.Context, keyPath string, rng *recordingstore.ByteRange) (io.ReadCloser, int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	f, st, err := b.open("open object", keyPath)
	if err != nil {
		return nil, 0, err
	}
	size := st.Size()
	if rng == nil {
		return f, size, nil
	}
	if rng.Offset < 0 || rng.Offset > size {
		_ = f.Close()
		return nil, 0, fmt.Errorf("invalid range offset %d for size %d: %w", rng.Offset, size, recordingstore.ErrRefused)
	}
	length := size - rng.Offset
	if rng.Length > 0 && rng.Length < length {
		length = rng.Length
	}
	sr := io.NewSectionReader(f, rng.Offset, length)
	return struct {
		io.Reader
		io.Closer
	}{Reader: sr, Closer: f}, length, nil
}

// Stat returns the object's metadata, or ErrNotFound if absent.
func (b *Backend) Stat(ctx context.Context, keyPath string) (recordingstore.BlobInfo, error) {
	if err := ctx.Err(); err != nil {
		return recordingstore.BlobInfo{}, err
	}
	target, err := validate(keyPath)
	if err != nil {
		return recordingstore.BlobInfo{}, err
	}
	st, err := b.root.Stat(target)
	if err != nil {
		return recordingstore.BlobInfo{}, classify("stat object", err, recordingstore.ErrNotFound)
	}
	if !st.Mode().IsRegular() {
		return recordingstore.BlobInfo{}, fmt.Errorf("stat object: %q is not an object: %w", keyPath, recordingstore.ErrNotFound)
	}
	return recordingstore.BlobInfo{
		Path:       keyPath,
		Size:       st.Size(),
		ModifiedAt: st.ModTime().UTC(),
	}, nil
}

// Delete removes path idempotently (not-found is success).
func (b *Backend) Delete(ctx context.Context, keyPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := validate(keyPath)
	if err != nil {
		return err
	}
	err = b.root.Remove(target)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return classify("delete object", err, recordingstore.ErrUnavailable)
}

// List returns up to limit objects whose canonical path starts with prefix
// and sorts strictly after after (skipping .partial temp files and
// anything that is not a regular file). It walks only the directory that
// holds the prefix, not the whole root.
func (b *Backend) List(ctx context.Context, prefix string, after string, limit int) ([]recordingstore.BlobInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	start, err := listStart(prefix)
	if err != nil {
		return nil, err
	}
	var items []recordingstore.BlobInfo
	err = fs.WalkDir(b.root.FS(), start, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && !strings.HasPrefix(p+"/", prefix) && !strings.HasPrefix(prefix, p+"/") {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || strings.HasSuffix(d.Name(), partial) {
			return nil
		}
		if !strings.HasPrefix(p, prefix) || (after != "" && p <= after) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		items = append(items, recordingstore.BlobInfo{
			Path:       p,
			Size:       info.Size(),
			ModifiedAt: info.ModTime().UTC(),
		})
		return nil
	})
	if err != nil {
		return nil, classify("list objects", err, recordingstore.ErrUnavailable)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

// listStart returns the directory (in io/fs form) that holds every object
// starting with prefix: the prefix itself when it ends in "/", else its
// parent directory.
func listStart(prefix string) (string, error) {
	if prefix == "" {
		return ".", nil
	}
	if strings.HasPrefix(prefix, "/") || strings.ContainsAny(prefix, "\\\x00") || slices.Contains(strings.Split(prefix, "/"), "..") {
		return "", fmt.Errorf("invalid recording prefix %q: %w", prefix, recordingstore.ErrRefused)
	}
	dir := prefix
	if !strings.HasSuffix(prefix, "/") {
		dir = path.Dir(prefix)
		if dir == "." {
			return ".", nil
		}
	}
	clean, err := validate(strings.TrimSuffix(dir, "/"))
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(clean), nil
}

func (b *Backend) syncDir(dir string) error {
	df, err := b.root.Open(dir)
	if err != nil {
		return err
	}
	err = df.Sync()
	if closeErr := df.Close(); err == nil {
		err = closeErr
	}
	return err
}
