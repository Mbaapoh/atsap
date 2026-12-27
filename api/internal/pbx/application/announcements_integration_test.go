//go:build integration

package application_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

// Task 4.3: announcements in the dispatcher tick (LLD-03 §3.3.1
// announcement rules, design D6). The expected wait comes from the
// queue's recent handling times, read from queue_entries.

// completedEntry stores a completed entry of the queue that talked for
// talk and ended at ended.
func (h *dispatchHarness) completedEntry(t *testing.T, talk time.Duration, ended time.Time) {
	t.Helper()
	require.NoError(t, h.pool.WithTenant(context.Background(), h.tenant, func(ctx context.Context, tx pgx.Tx) error {
		connected := ended.Add(-talk)
		_, err := tx.Exec(ctx, `INSERT INTO queue_entries
				(id, tenant_id, queue_id, call_id, status, entered_at, connected_at, ended_at, end_reason)
			VALUES ($1, $2, $3, $4, 'completed', $5, $5, $6, 'caller')`,
			uuid.New(), h.tenant.String(), h.queue.ID, uuid.New(), connected, ended)
		return err
	}))
}

// Scenario "The expected wait follows the recent handling time": the
// samples are the last 20 completed entries of the last 60 minutes
// (connected to ended, plus the queue's wrap-up). Older and less recent
// entries are ignored; with two staffed agents the first caller hears
// position 1 and "about 1 minute" (ceil(1 × 120 s / 2)), once, and the
// time is kept on the entry.
func TestAhtSamples_LastTwentyInSixtyMinutesFromEntries(t *testing.T) {
	h := newDispatchHarness(t, func(c *domain.QueueConfig) {
		c.WrapUpSeconds = 15
		c.AnnounceMode = domain.AnnounceBoth
	})
	now := time.Now().UTC()
	for i := range 20 {
		h.completedEntry(t, 105*time.Second, now.Add(-time.Duration(i+1)*time.Minute)) // 105 s + 15 s wrap-up
	}
	h.completedEntry(t, 50*time.Minute, now.Add(-30*time.Minute)) // within the hour, not among the last 20
	h.completedEntry(t, 50*time.Minute, now.Add(-40*time.Minute))
	h.completedEntry(t, 50*time.Minute, now.Add(-70*time.Minute)) // older than the hour
	h.completedEntry(t, 50*time.Minute, now.Add(-90*time.Minute))

	// Two staffed agents whose phones are not registered, so the caller
	// waits rather than being offered.
	for _, a := range []struct{ name, number string }{{"Ana Ndip", "2001"}, {"Ben Tabe", "2002"}} {
		p := h.readyAgent(t, a.name, a.number)
		h.regs.set(h.agentExtension(t, p), false)
	}
	entry := h.join(t)
	media := &dispatchMedia{}
	d := h.start(t, h.deps(media, 100*time.Millisecond))
	h.waitHeld(t, d)

	time.Sleep(1500 * time.Millisecond)
	require.Empty(t, media.announcements(entry), "nothing before announce_first_seconds")
	h.clock.advance(16 * time.Second)
	require.Eventually(t, func() bool { return len(media.announcements(entry)) == 1 }, 5*time.Second, 50*time.Millisecond)
	assert.Equal(t, []string{
		"sound:queue-thereare", "number:1", "sound:queue-callswaiting",
		"sound:queue-holdtime", "number:1", "sound:queue-minute",
	}, media.announcements(entry)[0])

	e := h.entryRow(t, entry)
	assert.False(t, e.LastAnnouncedAt.IsZero(), "the announcement time is kept on the entry")
	assert.True(t, e.LastPeriodicAt.IsZero())
	assert.Equal(t, domain.EntryWaiting, e.Status)

	time.Sleep(2500 * time.Millisecond)
	assert.Len(t, media.announcements(entry), 1, "the next one is announce_every_seconds later")
}
