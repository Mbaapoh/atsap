//go:build integration

package postgres_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"atsap-api/internal/identity/ports"
)

func TestSignUpThrottle_WindowCounts(t *testing.T) {
	store, _, _ := newStore(t)
	ctx := context.Background()
	key := digest("src:192.0.2.1")
	hour := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

	for i := range 10 {
		ok, err := store.Hit(ctx, key, "begin_h", hour, 10)
		require.NoError(t, err)
		require.True(t, ok, "attempt %d is within 10 an hour", i+1)
	}
	ok, err := store.Hit(ctx, key, "begin_h", hour, 10)
	require.NoError(t, err)
	require.False(t, ok, "the 11th begin in the hour is refused")

	// Another bucket, another window and another key each count apart.
	ok, err = store.Hit(ctx, key, "trial_d", hour, 3)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = store.Hit(ctx, key, "begin_h", hour.Add(time.Hour), 10)
	require.NoError(t, err)
	require.True(t, ok, "a new window starts from zero")
	ok, err = store.Hit(ctx, digest("src:192.0.2.2"), "begin_h", hour, 10)
	require.NoError(t, err)
	require.True(t, ok)

	ok, err = store.Hit(ctx, key, "begin_h", hour, 0)
	require.NoError(t, err)
	require.False(t, ok, "a zero limit refuses")
}

func TestSignUpThrottle_ConcurrentHitsNeverOvershoot(t *testing.T) {
	store, _, _ := newStore(t)
	ctx := context.Background()
	key, window := digest("global"), time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for range 25 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := store.Hit(ctx, key, "global_h", window, 20)
			if err == nil && ok {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	require.EqualValues(t, 20, allowed.Load())
}

func TestSignUpThrottle_StoresDigestsOnly(t *testing.T) {
	store, _, _ := newStore(t)
	ctx := context.Background()
	for _, bad := range []string{"192.0.2.1", "ana@example.cm", digest("x")[:63], "G" + digest("x")[1:]} {
		_, err := store.Hit(ctx, bad, "begin_h", time.Now(), 10)
		require.ErrorIs(t, err, ports.ErrInvalidInput, "key %q", bad)
	}
	// The table refuses a non-digest key even past the store.
	_, err := adminConn(t).Exec(ctx, `INSERT INTO signup_throttle (key_digest, bucket, window_start, count) VALUES ('192.0.2.1', 'begin_h', NOW(), 1)`)
	require.Error(t, err)
}
