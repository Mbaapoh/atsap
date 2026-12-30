package acl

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
	"strings"
	"sync"
	"time"

	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/ports"
)

// Staged file defaults chosen by SPIKE-V1 option (a) (pbx-voicemail design
// D4, D14): files play-<128-bit hex>.wav on the shared tmpfs volume
// (uid=api, gid=asterisk, mode=2750) written with mode 0640 so the engine
// group reads them without extra permissions, removed on release or at the
// 10-minute safety deadline.
const (
	stagedFilePrefix        = "play-"
	stagedFileSuffix        = ".wav"
	stagedFileMode          = 0o640
	DefaultMediaStageMaxAge = 10 * time.Minute
)

// RecordingReader is the narrow slice of recordingstore.RecordingStore
// needed by TmpfsMediaStager.
type RecordingReader interface {
	Get(ctx context.Context, tenant shareddomain.TenantID, ref recordingstore.StoreRef, key recordingstore.Key, rng *recordingstore.ByteRange) (io.ReadCloser, recordingstore.Info, error)
}

// TmpfsMediaStager implements ports.MediaStager by decrypting a recording
// into a RAM-only tmpfs directory shared with Asterisk (SPIKE-V1 option a).
// All file I/O is confined to the root directory via os.Root.
type TmpfsMediaStager struct {
	root      *os.Root
	dir       string
	engineDir string
	store     RecordingReader
	maxAge    time.Duration
	now       func() time.Time
	closeOnce sync.Once
	closeErr  error
}

var _ ports.MediaStager = (*TmpfsMediaStager)(nil)

// TmpfsStagerOption customizes TmpfsMediaStager.
type TmpfsStagerOption func(*TmpfsMediaStager)

// WithStageMaxAge overrides the safety deadline after which a staged file
// is automatically removed if its release closure was never called.
func WithStageMaxAge(d time.Duration) TmpfsStagerOption {
	return func(s *TmpfsMediaStager) {
		if d > 0 {
			s.maxAge = d
		}
	}
}

// WithStageEngineDir sets the directory path as Asterisk sees the shared
// volume when it differs from the API container's mount path.
func WithStageEngineDir(engineDir string) TmpfsStagerOption {
	return func(s *TmpfsMediaStager) {
		if engineDir != "" {
			s.engineDir = engineDir
		}
	}
}

// WithStageClock injects a clock for Sweep tests.
func WithStageClock(now func() time.Time) TmpfsStagerOption {
	return func(s *TmpfsMediaStager) {
		if now != nil {
			s.now = now
		}
	}
}

// NewTmpfsMediaStager opens dir with os.Root and returns a MediaStager.
func NewTmpfsMediaStager(dir string, store RecordingReader, opts ...TmpfsStagerOption) (*TmpfsMediaStager, error) {
	if dir == "" {
		return nil, errors.New("acl: media stager directory is required")
	}
	if store == nil {
		return nil, errors.New("acl: media stager recording store is required")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("acl: open media stager root: %w", err)
	}
	s := &TmpfsMediaStager{
		root:      root,
		dir:       dir,
		engineDir: dir,
		store:     store,
		maxAge:    DefaultMediaStageMaxAge,
		now:       func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		opt(s)
	}
	return s, nil
}

// Close releases the underlying os.Root handle.
func (s *TmpfsMediaStager) Close() error {
	s.closeOnce.Do(func() {
		s.closeErr = s.root.Close()
	})
	return s.closeErr
}

// Stage decrypts (tenant, ref, key) into play-<random>.wav (mode 0640) on
// the shared tmpfs and returns the Asterisk sound URI ("sound:<path>"
// without the .wav extension) and an idempotent release closure.
func (s *TmpfsMediaStager) Stage(ctx context.Context, tenant shareddomain.TenantID, ref recordingstore.StoreRef, key recordingstore.Key) (string, func(), error) {
	if ref == "" {
		ref = recordingstore.PlatformLocal
	}
	rc, _, err := s.store.Get(ctx, tenant, ref, key, nil)
	if err != nil {
		return "", nil, fmt.Errorf("acl: stage read recording: %w", err)
	}
	defer func() { _ = rc.Close() }()

	name, err := randomStagedName()
	if err != nil {
		return "", nil, fmt.Errorf("acl: stage generate name: %w", err)
	}
	f, err := s.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, stagedFileMode)
	if err != nil {
		return "", nil, fmt.Errorf("acl: stage create file: %w", err)
	}
	// Ensure exact 0640 regardless of process umask so the engine group
	// can read the file (SPIKE-V1).
	if err := f.Chmod(stagedFileMode); err != nil {
		_ = f.Close()
		_ = s.root.Remove(name)
		return "", nil, fmt.Errorf("acl: stage chmod file: %w", err)
	}
	if _, err := io.Copy(f, rc); err != nil {
		_ = f.Close()
		_ = s.root.Remove(name)
		return "", nil, fmt.Errorf("acl: stage write file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = s.root.Remove(name)
		return "", nil, fmt.Errorf("acl: stage close file: %w", err)
	}

	var once sync.Once
	var timer *time.Timer
	remove := func() {
		once.Do(func() {
			if timer != nil {
				timer.Stop()
			}
			_ = s.root.Remove(name)
		})
	}
	timer = time.AfterFunc(s.maxAge, remove)

	base := strings.TrimSuffix(name, stagedFileSuffix)
	uri := "sound:" + path.Join(s.engineDir, base)
	return uri, remove, nil
}

// CleanAll removes every play-*.wav file from the tmpfs directory at
// API start-up so no stale plaintext survives a crash (design D14).
func (s *TmpfsMediaStager) CleanAll() (int, error) {
	return s.sweepOlderThan(0, true)
}

// Sweep removes every play-*.wav file older than maxAge (or s.maxAge when
// maxAge <= 0). Intended to run every 10 minutes (design D14).
func (s *TmpfsMediaStager) Sweep(maxAge time.Duration) (int, error) {
	if maxAge <= 0 {
		maxAge = s.maxAge
	}
	return s.sweepOlderThan(maxAge, false)
}

func (s *TmpfsMediaStager) sweepOlderThan(maxAge time.Duration, all bool) (int, error) {
	entries, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return 0, fmt.Errorf("acl: read media stager dir: %w", err)
	}
	cutoff := s.now().Add(-maxAge)
	removed := 0
	var errs []error
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, stagedFilePrefix) || !strings.HasSuffix(name, stagedFileSuffix) {
			continue
		}
		if !all {
			info, err := entry.Info()
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					errs = append(errs, err)
				}
				continue
			}
			if info.ModTime().After(cutoff) {
				continue
			}
		}
		if err := s.root.Remove(name); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			continue
		}
		removed++
	}
	return removed, errors.Join(errs...)
}

func randomStagedName() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return stagedFilePrefix + hex.EncodeToString(raw[:]) + stagedFileSuffix, nil
}
