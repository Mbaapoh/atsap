package application

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
)

// EnsureQueueEventPartitions creates the queue_events DEFAULT partition
// and the monthly partitions from at's month to
// ports.QueueEventMonthsAhead after it (pbx-queues design D7). atsap-api
// calls it at start-up; it is idempotent, and the store serializes
// instances starting together under an advisory lock. The outcome is
// logged. A failure is returned for the caller to log, not to stop on:
// an event for a month with no partition lands in DEFAULT.
func EnsureQueueEventPartitions(ctx context.Context, pool *corepostgres.Pool, events ports.QueueEventStore, at time.Time, logger *slog.Logger) error {
	err := pgx.BeginFunc(ctx, pool.Unwrap(), func(tx pgx.Tx) error {
		return events.EnsureEventPartitions(ctx, tx, at)
	})
	if err != nil {
		logger.Error("pbx: queue event partitions not ensured; events land in the default partition", "error", err)
		return err
	}
	logger.Info("pbx: queue event partitions ensured", "from", at.UTC().Format("2006-01"), "months_ahead", ports.QueueEventMonthsAhead)
	return nil
}

// QueueEventPartitionsEvery is how often a running instance ensures the
// queue_events partitions again (design D7: daily).
const QueueEventPartitionsEvery = 24 * time.Hour

// KeepQueueEventPartitions ensures the partitions at once and then every
// interval from now's month until ctx ends (design D7, the daily re-run).
// Each run is EnsureQueueEventPartitions: serialized across instances,
// logged, and never fatal. now defaults to the UTC clock.
func KeepQueueEventPartitions(ctx context.Context, pool *corepostgres.Pool, events ports.QueueEventStore, every time.Duration, now func() time.Time, logger *slog.Logger) {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	for {
		_ = EnsureQueueEventPartitions(ctx, pool, events, now(), logger)
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}
