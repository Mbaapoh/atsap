package handoff

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
)

// Default orphan sweep parameters (pbx-voicemail design D11, D12).
const (
	DefaultSweepInterval = 10 * time.Minute
	DefaultSpoolPrefix   = "vm-"
	DefaultSpoolMaxAge   = time.Hour
	DefaultStoreMaxAge   = 24 * time.Hour
	DefaultSweepPageSize = 500
)

// SweepStats reports counts only — never keys, paths, or spool names.
type SweepStats struct {
	Scanned int
	Deleted int
}

// OwnerCheckFunc reports which keys in keys are still owned by tenant's
// hand-off journal or by the namespace's registered KeyOwner. It MUST run
// under tenant's RLS transaction.
type OwnerCheckFunc func(ctx context.Context, tenant shareddomain.TenantID, namespace string, keys []string) (map[string]bool, error)

// SpoolKnownFunc reports which spool names are still referenced by the
// hand-off journal (D-101 recording_spool_known).
type SpoolKnownFunc func(ctx context.Context, names []string) (map[string]bool, error)

// SweeperConfig configures the orphan Sweeper.
type SweeperConfig struct {
	Spool          Spool
	SpoolKnown     SpoolKnownFunc
	SpoolPrefix    string
	SpoolMaxAge    time.Duration
	Backend        recordingstore.Backend
	OwnerCheck     OwnerCheckFunc
	PlatformPrefix string // optional safety prefix; when set, keys outside it are ignored
	StoreMaxAge    time.Duration
	PageSize       int
	Interval       time.Duration
	Now            func() time.Time
	Logger         *slog.Logger
}

// Sweeper removes forgotten engine spool files and orphaned encrypted
// objects without ever deleting live or young recordings (design D11, D12).
type Sweeper struct {
	cfg SweeperConfig
}

// NewSweeper returns a configured Sweeper.
func NewSweeper(cfg SweeperConfig) *Sweeper {
	if cfg.SpoolPrefix == "" {
		cfg.SpoolPrefix = DefaultSpoolPrefix
	}
	if cfg.SpoolMaxAge <= 0 {
		cfg.SpoolMaxAge = DefaultSpoolMaxAge
	}
	if cfg.StoreMaxAge <= 0 {
		cfg.StoreMaxAge = DefaultStoreMaxAge
	}
	if cfg.PageSize <= 0 {
		cfg.PageSize = DefaultSweepPageSize
	}
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultSweepInterval
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Sweeper{cfg: cfg}
}

// Run executes SweepSpool and SweepStore on Interval until ctx is canceled.
func (s *Sweeper) Run(ctx context.Context) {
	ticker := time.NewTicker(s.cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if stats, err := s.SweepSpool(ctx); err != nil {
				s.cfg.Logger.Warn("recording spool orphan sweep failed", "error", err)
			} else if stats.Deleted > 0 {
				s.cfg.Logger.Info("recording spool orphan sweep completed", "scanned", stats.Scanned, "deleted", stats.Deleted)
			}
			if stats, err := s.SweepStore(ctx); err != nil {
				s.cfg.Logger.Warn("recording store orphan sweep failed", "error", err)
			} else if stats.Deleted > 0 {
				s.cfg.Logger.Info("recording store orphan sweep completed", "scanned", stats.Scanned, "deleted", stats.Deleted)
			}
		}
	}
}

// SweepSpool deletes spool files with SpoolPrefix older than SpoolMaxAge
// that are not known to SpoolKnown.
func (s *Sweeper) SweepSpool(ctx context.Context) (SweepStats, error) {
	if s.cfg.Spool == nil || s.cfg.SpoolKnown == nil {
		return SweepStats{}, nil
	}
	cutoff := s.cfg.Now().Add(-s.cfg.SpoolMaxAge)
	entries, err := s.cfg.Spool.List(ctx, s.cfg.SpoolPrefix, cutoff)
	if err != nil {
		return SweepStats{}, fmt.Errorf("handoff: list spool orphans: %w", err)
	}
	var candidates []string
	for _, e := range entries {
		if s.cfg.SpoolPrefix != "" && !strings.HasPrefix(e.Name, s.cfg.SpoolPrefix) {
			continue
		}
		if !e.ModifiedAt.IsZero() && !e.ModifiedAt.Before(cutoff) {
			continue
		}
		candidates = append(candidates, e.Name)
	}
	stats := SweepStats{Scanned: len(candidates)}
	if len(candidates) == 0 {
		return stats, nil
	}
	known, err := s.cfg.SpoolKnown(ctx, candidates)
	if err != nil {
		return stats, fmt.Errorf("handoff: check known spool files: %w", err)
	}
	for _, name := range candidates {
		if known[name] {
			continue
		}
		if err := s.cfg.Spool.Delete(ctx, name); err != nil {
			return stats, fmt.Errorf("handoff: delete orphan spool file: %w", err)
		}
		stats.Deleted++
	}
	return stats, nil
}

type sweepGroupKey struct {
	tenant    shareddomain.TenantID
	namespace string
}

// SweepStore deletes stored objects older than StoreMaxAge (only under
// PlatformPrefix when set) that are owned by neither the hand-off journal
// nor the namespace's registered KeyOwner under each tenant's RLS.
func (s *Sweeper) SweepStore(ctx context.Context) (SweepStats, error) {
	if s.cfg.Backend == nil || s.cfg.OwnerCheck == nil {
		return SweepStats{}, nil
	}
	cutoff := s.cfg.Now().Add(-s.cfg.StoreMaxAge)
	var stats SweepStats
	after := ""

	for {
		blobs, err := s.cfg.Backend.List(ctx, s.cfg.PlatformPrefix, after, s.cfg.PageSize)
		if err != nil {
			return stats, fmt.Errorf("handoff: list store objects: %w", err)
		}
		if len(blobs) == 0 {
			break
		}
		after = blobs[len(blobs)-1].Path

		groups, scanned := s.groupOrphanCandidates(blobs, cutoff)
		stats.Scanned += scanned

		for gk, keys := range groups {
			deleted, err := s.deleteUnownedGroup(ctx, gk, keys)
			stats.Deleted += deleted
			if err != nil {
				return stats, err
			}
		}

		if len(blobs) < s.cfg.PageSize {
			break
		}
	}
	return stats, nil
}

func (s *Sweeper) groupOrphanCandidates(blobs []recordingstore.BlobInfo, cutoff time.Time) (map[sweepGroupKey][]string, int) {
	groups := make(map[sweepGroupKey][]string)
	scanned := 0
	for _, b := range blobs {
		if s.cfg.PlatformPrefix != "" && !strings.HasPrefix(b.Path, s.cfg.PlatformPrefix) {
			continue
		}
		if !b.ModifiedAt.IsZero() && !b.ModifiedAt.Before(cutoff) {
			continue
		}
		tenant, ns, ok := parseTenantAndNamespace(b.Path)
		if !ok {
			continue
		}
		gk := sweepGroupKey{tenant: tenant, namespace: ns}
		groups[gk] = append(groups[gk], b.Path)
		scanned++
	}
	return groups, scanned
}

func (s *Sweeper) deleteUnownedGroup(ctx context.Context, gk sweepGroupKey, keys []string) (int, error) {
	owned, err := s.cfg.OwnerCheck(ctx, gk.tenant, gk.namespace, keys)
	if err != nil {
		return 0, fmt.Errorf("handoff: check object ownership: %w", err)
	}
	deleted := 0
	for _, k := range keys {
		if owned[k] {
			continue
		}
		if err := s.cfg.Backend.Delete(ctx, k); err != nil {
			return deleted, fmt.Errorf("handoff: delete orphan object: %w", err)
		}
		deleted++
	}
	return deleted, nil
}

func parseTenantAndNamespace(path string) (shareddomain.TenantID, string, bool) {
	parts := strings.Split(path, "/")
	if len(parts) < 3 {
		return shareddomain.TenantID{}, "", false
	}
	tenant, err := shareddomain.ParseTenantID(parts[0])
	if err != nil || tenant.IsZero() {
		return shareddomain.TenantID{}, "", false
	}
	if parts[1] == "" {
		return shareddomain.TenantID{}, "", false
	}
	return tenant, parts[1], true
}
