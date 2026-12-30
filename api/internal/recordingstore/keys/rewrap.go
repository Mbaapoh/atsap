// Package keys implements platform KEK rotation checks and re-wrapping
// of per-tenant data keys (pbx-voicemail design D13).
package keys

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/envelope"
	shareddomain "atsap-api/internal/shared/domain"
)

// DefaultRewrapPageSize is the default batch size when paging
// storage_keys_wrapped_by.
const DefaultRewrapPageSize = 200

// KEKUsage summarizes how many tenant data keys are wrapped by a KEK id.
type KEKUsage struct {
	KEKID string
	Count int64
}

// KeyRef identifies one tenant_storage_keys row.
type KeyRef struct {
	TenantID shareddomain.TenantID
	Version  uint32
}

// WrappedKey is the encrypted DEK stored in tenant_storage_keys.
type WrappedKey struct {
	TenantID shareddomain.TenantID
	Version  uint32
	KEKID    string
	Wrapped  []byte
}

// CheckKEKsInUse verifies that every KEK id currently referenced by
// tenant_storage_keys is loaded in wrapper. Error messages name only the
// key id and count — never key material.
func CheckKEKsInUse(usages []KEKUsage, wrapper envelope.KeyWrapper) error {
	var missing []string
	for _, u := range usages {
		if u.Count <= 0 {
			continue
		}
		if !wrapper.HasID(u.KEKID) {
			missing = append(missing, fmt.Sprintf("%s (%d keys)", u.KEKID, u.Count))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("storage KEK id(s) in use but missing from keyring: %s: %w", strings.Join(missing, ", "), recordingstore.ErrRefused)
	}
	return nil
}

// KeyRepo is the persistence port used by Rewrap. Each call to RewrapTenant
// MUST run under tenant's RLS transaction.
type KeyRepo interface {
	KeysWrappedBy(ctx context.Context, kekID string, limit int) ([]KeyRef, error)
	RewrapTenant(ctx context.Context, tenant shareddomain.TenantID, versions []uint32, prevID string, rewrapFn func(k WrappedKey) (newKEKID string, newWrapped []byte, err error), onAudit func(tx pgx.Tx, count int) error) (int, error)
}

// RewrapOptions configures a Rewrap run.
type RewrapOptions struct {
	PreviousID string
	DryRun     bool
	PageSize   int
	Now        func() time.Time
}

// RewrapSummary contains counts only — never key material.
type RewrapSummary struct {
	PreviousID     string
	CurrentID      string
	KeysFound      int
	KeysRewrapped  int
	TenantsAudited int
	DryRun         bool
}

// Rewrap pages every tenant DEK still wrapped by opts.PreviousID, re-wraps
// it under wrapper's current KEK with a conditional update (WHERE kek_id =
// previous), and emits one redacted storage.key_rewrapped audit row per
// tenant when auditor is non-nil.
func Rewrap(ctx context.Context, repo KeyRepo, wrapper envelope.KeyWrapper, auditor recordingstore.Auditor, opts RewrapOptions) (RewrapSummary, error) {
	curID := wrapper.CurrentID()
	prevID, pageSize, now, err := validateRewrapOptions(wrapper, opts)
	summary := RewrapSummary{
		PreviousID: prevID,
		CurrentID:  curID,
		DryRun:     opts.DryRun,
	}
	if err != nil {
		return summary, err
	}

	if opts.DryRun {
		refs, err := repo.KeysWrappedBy(ctx, prevID, pageSize)
		if err != nil {
			return summary, fmt.Errorf("list keys wrapped by %q: %w", prevID, err)
		}
		summary.KeysFound = len(refs)
		return summary, nil
	}

	for {
		if ctx.Err() != nil {
			return summary, ctx.Err()
		}
		refs, err := repo.KeysWrappedBy(ctx, prevID, pageSize)
		if err != nil {
			return summary, fmt.Errorf("list keys wrapped by %q: %w", prevID, err)
		}
		if len(refs) == 0 {
			break
		}
		summary.KeysFound += len(refs)

		order, byTenant := groupKeyRefsByTenant(refs)
		progress := 0
		for _, tenant := range order {
			n, err := rewrapOneTenant(ctx, repo, wrapper, auditor, tenant, byTenant[tenant], prevID, curID, now)
			if err != nil {
				return summary, fmt.Errorf("rewrap tenant keys: %w", err)
			}
			if n > 0 {
				summary.KeysRewrapped += n
				summary.TenantsAudited++
				progress += n
			}
		}

		if len(refs) < pageSize && progress == 0 {
			break
		}
	}
	return summary, nil
}

func validateRewrapOptions(wrapper envelope.KeyWrapper, opts RewrapOptions) (string, int, func() time.Time, error) {
	prevID := strings.TrimSpace(opts.PreviousID)
	curID := wrapper.CurrentID()
	if prevID == "" {
		return prevID, 0, nil, fmt.Errorf("previous KEK id is required: %w", recordingstore.ErrRefused)
	}
	if prevID == curID {
		return prevID, 0, nil, fmt.Errorf("previous KEK id %q must differ from current id: %w", prevID, recordingstore.ErrRefused)
	}
	if !wrapper.HasID(prevID) {
		return prevID, 0, nil, fmt.Errorf("previous KEK id %q is not loaded in keyring: %w", prevID, recordingstore.ErrRefused)
	}
	pageSize := opts.PageSize
	if pageSize <= 0 {
		pageSize = DefaultRewrapPageSize
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return prevID, pageSize, now, nil
}

func groupKeyRefsByTenant(refs []KeyRef) ([]shareddomain.TenantID, map[shareddomain.TenantID][]uint32) {
	byTenant := make(map[shareddomain.TenantID][]uint32)
	var order []shareddomain.TenantID
	for _, r := range refs {
		if _, seen := byTenant[r.TenantID]; !seen {
			order = append(order, r.TenantID)
		}
		byTenant[r.TenantID] = append(byTenant[r.TenantID], r.Version)
	}
	return order, byTenant
}

func rewrapOneTenant(ctx context.Context, repo KeyRepo, wrapper envelope.KeyWrapper, auditor recordingstore.Auditor, tenant shareddomain.TenantID, versions []uint32, prevID, curID string, now func() time.Time) (int, error) {
	auditFn := func(tx pgx.Tx, count int) error {
		if auditor == nil || count == 0 {
			return nil
		}
		return auditor.AppendAudit(ctx, tx, recordingstore.AuditEvent{
			TenantID:     tenant,
			Action:       "storage.key_rewrapped",
			ResourceType: "tenant_storage_key",
			ResourceID:   tenant.String(),
			Before:       map[string]any{"kek_id": prevID},
			After:        map[string]any{"kek_id": curID, "keys_rewrapped": count},
			At:           now(),
		})
	}
	rewrapFn := func(k WrappedKey) (string, []byte, error) {
		dek, err := wrapper.Unwrap(k.KEKID, k.TenantID.String(), k.Version, k.Wrapped)
		if err != nil {
			return "", nil, err
		}
		newID, newWrapped, err := wrapper.Wrap(k.TenantID.String(), k.Version, dek)
		clear(dek)
		if err != nil {
			return "", nil, err
		}
		return newID, newWrapped, nil
	}
	return repo.RewrapTenant(ctx, tenant, versions, prevID, rewrapFn, auditFn)
}
