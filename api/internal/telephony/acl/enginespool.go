package acl

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"atsap-api/internal/telephony/acl/ari"
	"atsap-api/internal/telephony/ports"
)

// EngineSpoolAdapter implements ports.EngineSpool against ARI stored
// recordings (pbx-voicemail design D4).
type EngineSpoolAdapter struct {
	ari *ari.Client
}

var _ ports.EngineSpool = (*EngineSpoolAdapter)(nil)

// NewEngineSpoolAdapter returns an adapter backed by ariClient.
func NewEngineSpoolAdapter(ariClient *ari.Client) *EngineSpoolAdapter {
	return &EngineSpoolAdapter{ari: ariClient}
}

// Open streams the stored recording identified by name.
func (a *EngineSpoolAdapter) Open(ctx context.Context, name string) (io.ReadCloser, int64, error) {
	rc, size, err := a.ari.OpenStoredRecording(ctx, name)
	if err != nil {
		return nil, 0, fmt.Errorf("acl: open stored recording: %w", err)
	}
	return rc, size, nil
}

// Delete removes the stored recording identified by name; already gone (404)
// counts as success.
func (a *EngineSpoolAdapter) Delete(ctx context.Context, name string) error {
	if err := a.ari.DeleteStoredRecording(ctx, name); err != nil && !isNotFound(err) {
		return fmt.Errorf("acl: delete stored recording: %w", err)
	}
	return nil
}

// List returns stored recordings matching prefix. ARI's GET /recordings/stored
// does not report file modification times or sizes, so olderThan filtering
// for disk-backed sweeps is handled by a filesystem-aware lister or caller
// when timestamps are available; here every matching name is returned with
// zero Size and ModifiedAt.
func (a *EngineSpoolAdapter) List(ctx context.Context, prefix string, _ time.Time) ([]ports.SpoolEntry, error) {
	recs, err := a.ari.ListStoredRecordings(ctx)
	if err != nil {
		return nil, fmt.Errorf("acl: list stored recordings: %w", err)
	}
	var out []ports.SpoolEntry
	for _, r := range recs {
		if prefix != "" && !strings.HasPrefix(r.Name, prefix) {
			continue
		}
		out = append(out, ports.SpoolEntry{Name: r.Name})
	}
	return out, nil
}
