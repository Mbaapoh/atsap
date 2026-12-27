// Package local implements recordingstore.Backend on a local directory
// (pbx-voicemail task 2.2, design D11). Writes go to a .partial sibling,
// are fsync'd, atomically renamed into place, and the parent directory is
// fsync'd. Directories are created 0700 and files 0600. Every path is
// resolved strictly inside Root; traversal attempts are refused.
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
	"path/filepath"
	"sort"
	"strings"

	"atsap-api/internal/recordingstore"
)

const (
	dirPerm  = 0o700
	filePerm = 0o600
	partial  = ".partial"
)

// Backend stores ciphertext blobs under Root.
type Backend struct {
	root string
}

var _ recordingstore.Backend = (*Backend)(nil)

// New returns a local Backend rooted at dir, creating dir (0700) if needed.
func New(dir string) (*Backend, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("recording local dir is empty: %w", recordingstore.ErrRefused)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve local dir: %w", err)
	}
	if err := os.MkdirAll(abs, dirPerm); err != nil {
		return nil, fmt.Errorf("create local dir: %w", err)
	}
	return &Backend{root: abs}, nil
}

// resolve maps a slash-delimited object key path strictly under b.root.
func (b *Backend) resolve(keyPath string) (string, error) {
	if keyPath == "" || strings.HasPrefix(keyPath, "/") || strings.Contains(keyPath, "\\") || strings.ContainsRune(keyPath, 0) {
		return "", fmt.Errorf("invalid recording path %q: %w", keyPath, recordingstore.ErrRefused)
	}
	clean := filepath.Clean(filepath.FromSlash(keyPath))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("recording path escapes root %q: %w", keyPath, recordingstore.ErrRefused)
	}
	full := filepath.Join(b.root, clean)
	rel, err := filepath.Rel(b.root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("recording path escapes root %q: %w", keyPath, recordingstore.ErrRefused)
	}
	return full, nil
}

// Put writes r atomically to path: temp .partial sibling -> fsync -> rename -> dir fsync.
func (b *Backend) Put(ctx context.Context, path string, r io.Reader, _ int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := b.resolve(path)
	if err != nil {
		return err
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, recordingstore.ErrUnavailable)
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return fmt.Errorf("temp name: %w", err)
	}
	tmpPath := target + "." + hex.EncodeToString(rnd[:]) + partial
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, filePerm) //nolint:gosec // target is confined to b.root by resolve
	if err != nil {
		return fmt.Errorf("open temp: %w", recordingstore.ErrUnavailable)
	}
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := io.Copy(f, r); err != nil {
		cleanup()
		return fmt.Errorf("write object: %w", err)
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("fsync temp: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp: %w", err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename object: %w", err)
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("fsync dir: %w", err)
	}
	return nil
}

// Get opens path and streams all bytes or the requested ByteRange using ReadAt.
func (b *Backend) Get(ctx context.Context, path string, rng *recordingstore.ByteRange) (io.ReadCloser, int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	target, err := b.resolve(path)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(target) //nolint:gosec // target is confined to b.root by resolve
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, recordingstore.ErrNotFound
		}
		return nil, 0, fmt.Errorf("open object: %w", err)
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, fmt.Errorf("stat object: %w", err)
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
func (b *Backend) Stat(ctx context.Context, path string) (recordingstore.BlobInfo, error) {
	if err := ctx.Err(); err != nil {
		return recordingstore.BlobInfo{}, err
	}
	target, err := b.resolve(path)
	if err != nil {
		return recordingstore.BlobInfo{}, err
	}
	st, err := os.Stat(target) //nolint:gosec // target is confined to b.root by resolve
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return recordingstore.BlobInfo{}, recordingstore.ErrNotFound
		}
		return recordingstore.BlobInfo{}, fmt.Errorf("stat object: %w", err)
	}
	return recordingstore.BlobInfo{
		Path:       path,
		Size:       st.Size(),
		ModifiedAt: st.ModTime().UTC(),
	}, nil
}

// Delete removes path idempotently (not-found is success).
func (b *Backend) Delete(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := b.resolve(path)
	if err != nil {
		return err
	}
	if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete object: %w", err)
	}
	return nil
}

// List returns up to limit objects whose canonical path starts with prefix
// and sorts strictly after after (skipping .partial temp files).
func (b *Backend) List(ctx context.Context, prefix string, after string, limit int) ([]recordingstore.BlobInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	var items []recordingstore.BlobInfo
	err := filepath.WalkDir(b.root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasSuffix(d.Name(), partial) {
			return nil
		}
		rel, err := filepath.Rel(b.root, p)
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(rel)
		if !strings.HasPrefix(slash, prefix) || (after != "" && slash <= after) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		items = append(items, recordingstore.BlobInfo{
			Path:       slash,
			Size:       info.Size(),
			ModifiedAt: info.ModTime().UTC(),
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list objects: %w", err)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func syncDir(dir string) error {
	df, err := os.Open(dir) //nolint:gosec // dir is confined to b.root by resolve
	if err != nil {
		return err
	}
	err = df.Sync()
	if closeErr := df.Close(); err == nil {
		err = closeErr
	}
	return err
}
