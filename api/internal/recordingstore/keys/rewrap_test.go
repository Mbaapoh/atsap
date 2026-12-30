package keys

import (
	"context"
	"crypto/rand"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/envelope"
	shareddomain "atsap-api/internal/shared/domain"
)

func randomKEK(t *testing.T) []byte {
	t.Helper()
	b := make([]byte, envelope.DEKSize)
	_, err := rand.Read(b)
	require.NoError(t, err)
	return b
}

func TestCheckKEKsInUse(t *testing.T) {
	kr, err := envelope.NewLocalKeyring("kek-b", randomKEK(t), "kek-a", randomKEK(t))
	require.NoError(t, err)

	assert.NoError(t, CheckKEKsInUse([]KEKUsage{
		{KEKID: "kek-a", Count: 2},
		{KEKID: "kek-b", Count: 5},
		{KEKID: "kek-ignored", Count: 0},
	}, kr))

	err = CheckKEKsInUse([]KEKUsage{
		{KEKID: "kek-old", Count: 3},
	}, kr)
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	assert.Contains(t, err.Error(), "kek-old")
	assert.Contains(t, err.Error(), "3 keys")
}

type fakeRepo struct {
	keys []WrappedKey
}

func (r *fakeRepo) KeysWrappedBy(_ context.Context, kekID string, limit int) ([]KeyRef, error) {
	var out []KeyRef
	for _, k := range r.keys {
		if k.KEKID != kekID {
			continue
		}
		out = append(out, KeyRef{TenantID: k.TenantID, Version: k.Version})
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (r *fakeRepo) RewrapTenant(_ context.Context, tenant shareddomain.TenantID, versions []uint32, prevID string, rewrapFn func(k WrappedKey) (string, []byte, error), onAudit func(tx pgx.Tx, count int) error) (int, error) {
	want := make(map[uint32]bool, len(versions))
	for _, v := range versions {
		want[v] = true
	}
	rewrapped := 0
	for i := range r.keys {
		k := &r.keys[i]
		if k.TenantID != tenant || !want[k.Version] || k.KEKID != prevID {
			continue
		}
		newID, newWrapped, err := rewrapFn(*k)
		if err != nil {
			return rewrapped, err
		}
		k.KEKID = newID
		k.Wrapped = newWrapped
		rewrapped++
	}
	if rewrapped > 0 && onAudit != nil {
		if err := onAudit(nil, rewrapped); err != nil {
			return rewrapped, err
		}
	}
	return rewrapped, nil
}

type fakeAuditor struct {
	events []recordingstore.AuditEvent
}

func (a *fakeAuditor) AppendAudit(_ context.Context, _ pgx.Tx, ev recordingstore.AuditEvent) error {
	a.events = append(a.events, ev)
	return nil
}

func TestRewrap_DryRunAndFull(t *testing.T) {
	ctx := context.Background()
	keyA := randomKEK(t)
	keyB := randomKEK(t)

	krA, err := envelope.NewLocalKeyring("kek-a", keyA, "", nil)
	require.NoError(t, err)
	krBoth, err := envelope.NewLocalKeyring("kek-b", keyB, "kek-a", keyA)
	require.NoError(t, err)
	krB, err := envelope.NewLocalKeyring("kek-b", keyB, "", nil)
	require.NoError(t, err)

	t1 := shareddomain.NewTenantID()
	t2 := shareddomain.NewTenantID()
	dek1 := randomKEK(t)
	dek2 := randomKEK(t)
	_, w1, err := krA.Wrap(t1.String(), 1, dek1)
	require.NoError(t, err)
	_, w2, err := krA.Wrap(t2.String(), 1, dek2)
	require.NoError(t, err)

	repo := &fakeRepo{keys: []WrappedKey{
		{TenantID: t1, Version: 1, KEKID: "kek-a", Wrapped: w1},
		{TenantID: t2, Version: 1, KEKID: "kek-a", Wrapped: w2},
	}}
	aud := &fakeAuditor{}

	// Validation refusals.
	_, err = Rewrap(ctx, repo, krBoth, aud, RewrapOptions{PreviousID: ""})
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	_, err = Rewrap(ctx, repo, krBoth, aud, RewrapOptions{PreviousID: "kek-b"})
	require.ErrorIs(t, err, recordingstore.ErrRefused)
	_, err = Rewrap(ctx, repo, krB, aud, RewrapOptions{PreviousID: "kek-a"})
	require.ErrorIs(t, err, recordingstore.ErrRefused)

	// Dry-run counts keys without mutating or auditing.
	dry, err := Rewrap(ctx, repo, krBoth, aud, RewrapOptions{PreviousID: "kek-a", DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, 2, dry.KeysFound)
	assert.Equal(t, 0, dry.KeysRewrapped)
	assert.Empty(t, aud.events)

	// Real run re-wraps both tenants and emits one redacted audit row per tenant.
	sum, err := Rewrap(ctx, repo, krBoth, aud, RewrapOptions{PreviousID: "kek-a", PageSize: 1})
	require.NoError(t, err)
	assert.Equal(t, 2, sum.KeysRewrapped)
	assert.Equal(t, 2, sum.TenantsAudited)
	assert.Len(t, aud.events, 2)
	for _, ev := range aud.events {
		assert.Equal(t, "storage.key_rewrapped", ev.Action)
		assert.Equal(t, "kek-a", ev.Before["kek_id"])
		assert.Equal(t, "kek-b", ev.After["kek_id"])
	}

	// B alone unwraps both; A alone unwraps neither.
	for _, k := range repo.keys {
		got, err := krB.Unwrap(k.KEKID, k.TenantID.String(), k.Version, k.Wrapped)
		require.NoError(t, err)
		assert.Len(t, got, envelope.DEKSize)
		_, err = krA.Unwrap(k.KEKID, k.TenantID.String(), k.Version, k.Wrapped)
		require.ErrorIs(t, err, recordingstore.ErrRefused)
	}

	// Re-run after completion is a no-op.
	sum2, err := Rewrap(ctx, repo, krBoth, aud, RewrapOptions{PreviousID: "kek-a"})
	require.NoError(t, err)
	assert.Equal(t, 0, sum2.KeysFound)
	assert.Equal(t, 0, sum2.KeysRewrapped)
	assert.Len(t, aud.events, 2)
}
