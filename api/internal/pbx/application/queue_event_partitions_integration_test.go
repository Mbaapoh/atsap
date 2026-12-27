//go:build integration

package application_test

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/application"
	pbxpg "atsap-api/internal/pbx/postgres"
)

// queueEventPartitions names the attached partitions of queue_events.
func (h *harness) queueEventPartitions(t *testing.T) []string {
	t.Helper()
	rows, err := h.pool.Unwrap().Query(context.Background(), `SELECT c.relname FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid WHERE i.inhparent = 'queue_events'::regclass ORDER BY c.relname`)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		out = append(out, name)
	}
	require.NoError(t, rows.Err())
	return out
}

// Design D7: start-up ensures the monthly partitions two months ahead. It
// is idempotent, and instances starting together serialize on an
// advisory lock, so every one succeeds and each partition exists once.
func TestEnsureQueueEventPartitions_AtStartIdempotentAndConcurrentSafe(t *testing.T) {
	h := newHarness(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	events := pbxpg.NewQueueEventStore()
	at := time.Date(2033, time.March, 9, 8, 0, 0, 0, time.UTC)

	const instances = 8
	var wg sync.WaitGroup
	errs := make(chan error, instances)
	start := make(chan struct{})
	for range instances {
		wg.Go(func() {
			<-start
			errs <- application.EnsureQueueEventPartitions(context.Background(), h.pool, events, at, logger)
		})
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		assert.NoError(t, err, "every instance starting together succeeds")
	}

	parts := h.queueEventPartitions(t)
	for _, name := range []string{"queue_events_default", "queue_events_203303", "queue_events_203304", "queue_events_203305"} {
		assert.Contains(t, parts, name)
	}
	assert.NotContains(t, parts, "queue_events_203306", "no more than two months ahead")

	require.NoError(t, application.EnsureQueueEventPartitions(context.Background(), h.pool, events, at, logger),
		"a re-run is a no-op")
	assert.Equal(t, parts, h.queueEventPartitions(t))
}

// Design D7 (daily re-run, task 3.5): the keeper ensures the partitions
// at start and again every interval from the clock's month, so a
// long-running instance keeps two months ahead.
func TestKeepQueueEventPartitions_RerunsEveryInterval(t *testing.T) {
	h := newHarness(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	var mu sync.Mutex
	now := time.Date(2033, time.March, 9, 8, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		application.KeepQueueEventPartitions(ctx, h.pool, pbxpg.NewQueueEventStore(), 50*time.Millisecond, clock, logger)
	}()
	t.Cleanup(func() { cancel(); <-done })

	require.Eventually(t, func() bool {
		return slices.Contains(h.queueEventPartitions(t), "queue_events_203305")
	}, 5*time.Second, 20*time.Millisecond, "ensured at start")
	mu.Lock()
	now = time.Date(2033, time.May, 2, 8, 0, 0, 0, time.UTC)
	mu.Unlock()
	require.Eventually(t, func() bool { return slices.Contains(h.queueEventPartitions(t), "queue_events_203307") },
		5*time.Second, 20*time.Millisecond, "ensured again on the next run")
}
