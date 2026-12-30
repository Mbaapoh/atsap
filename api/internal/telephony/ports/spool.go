package ports

import (
	"context"
	"io"
	"time"
)

// SpoolEntry describes one stored recording in the engine spool directory.
type SpoolEntry struct {
	Name       string
	Size       int64
	ModifiedAt time.Time
}

// EngineSpool reads, deletes, and lists stored recordings held in the
// engine spool through ARI (pbx-voicemail design D4). It works whether or
// not the engine shares a file system with the API.
type EngineSpool interface {
	// Open streams the stored recording identified by name and returns its
	// content length when known (-1 when unknown).
	Open(ctx context.Context, name string) (io.ReadCloser, int64, error)
	// Delete removes the stored recording identified by name. Already gone
	// is treated as success.
	Delete(ctx context.Context, name string) error
	// List returns stored recordings whose name starts with prefix and,
	// when olderThan is non-zero, whose modification time is before it.
	List(ctx context.Context, prefix string, olderThan time.Time) ([]SpoolEntry, error)
}
