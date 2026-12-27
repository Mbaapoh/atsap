//go:build integration

package postgres_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pbxdomain "atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	pbxpostgres "atsap-api/internal/pbx/postgres"
	shareddomain "atsap-api/internal/shared/domain"
)

// someAgent is an offer's agent where the test is not about who rang.
var someAgent = []shareddomain.PrincipalID{shareddomain.NewPrincipalID()}

// entryHarness adds the entry store to the queue harness, with one queue
// in tenant A.
type entryHarness struct {
	queueHarness
	entries *pbxpostgres.QueueEntryStore
	queue   uuid.UUID
}

func newEntryHarness(t *testing.T) entryHarness {
	t.Helper()
	h := newQueueHarness(t)
	return entryHarness{queueHarness: h, entries: pbxpostgres.NewQueueEntryStore(),
		queue: h.createQueue(t, h.tenantA, queueConfig("Support"))}
}

func (h entryHarness) join(t *testing.T, e ports.QueueEntry) (ports.QueueEntry, error) {
	t.Helper()
	var out ports.QueueEntry
	err := h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = h.entries.JoinEntry(ctx, tx, h.tenantA, e)
		return err
	})
	return out, err
}

func (h entryHarness) entry(t *testing.T, fn func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error)) (ports.QueueEntry, error) {
	t.Helper()
	var out ports.QueueEntry
	err := h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = fn(ctx, tx)
		return err
	})
	return out, err
}

func (h entryHarness) newEntry(priority int) ports.QueueEntry {
	return ports.QueueEntry{EntryView: pbxdomain.EntryView{ID: uuid.New(), Priority: priority}, QueueID: h.queue,
		CallID: uuid.New(), CallerNumber: "+237670000001", DialledNumber: "+237222000000", RoutingHops: 1}
}

// Design D5: an entry joins waiting, is claimed under an offer, connects
// to the agent who answered that offer and completes; every column
// round-trips and each step bumps the version.
func TestQueueEntryStore_JoinClaimConnectComplete(t *testing.T) {
	h := newEntryHarness(t)
	agent, other := h.member(t, h.tenantA), shareddomain.NewPrincipalID()
	in := h.newEntry(3)

	joined, err := h.join(t, in)
	require.NoError(t, err)
	assert.Equal(t, pbxdomain.EntryWaiting, joined.Status)
	assert.Equal(t, in.CallID, joined.CallID)
	assert.Equal(t, 3, joined.Priority)
	assert.Equal(t, 1, joined.RoutingHops)
	assert.Empty(t, joined.LastOfferedTo)
	assert.Equal(t, "+237670000001", joined.CallerNumber)
	assert.Equal(t, "+237222000000", joined.DialledNumber)
	assert.WithinDuration(t, time.Now(), joined.EnteredAt, time.Minute)
	assert.Zero(t, joined.Version)

	offer := uuid.New()
	claimed, err := h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.ClaimEntry(ctx, tx, h.tenantA, in.ID, offer, []shareddomain.PrincipalID{agent, other})
	})
	require.NoError(t, err)
	assert.Equal(t, pbxdomain.EntryOffered, claimed.Status)
	assert.Equal(t, offer, claimed.OfferID)
	assert.Equal(t, 1, claimed.OfferedCount)
	assert.Equal(t, []shareddomain.PrincipalID{agent, other}, claimed.LastOfferedTo)
	assert.False(t, claimed.LastOfferAt.IsZero())
	assert.Equal(t, int64(1), claimed.Version)

	connected, err := h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.ConnectEntry(ctx, tx, h.tenantA, offer, agent)
	})
	require.NoError(t, err)
	assert.Equal(t, pbxdomain.EntryConnected, connected.Status)
	assert.Equal(t, agent, connected.AgentPrincipalID)
	assert.False(t, connected.ConnectedAt.IsZero())

	done, err := h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.CloseEntry(ctx, tx, h.tenantA, in.ID, ports.QueueEntryClose{Status: pbxdomain.EntryCompleted, EndReason: pbxdomain.EndReasonAgent})
	})
	require.NoError(t, err)
	assert.Equal(t, pbxdomain.EntryCompleted, done.Status)
	assert.Equal(t, pbxdomain.EndReasonAgent, done.EndReason)
	assert.False(t, done.EndedAt.IsZero())
	assert.Equal(t, int64(3), done.Version)

	got, err := h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.GetEntry(ctx, tx, h.tenantA, in.ID)
	})
	require.NoError(t, err)
	assert.Equal(t, done, got)
}

// A missed offer returns the entry to waiting; an overflow records where
// the caller went; an abandon ends a waiting or offered entry.
func TestQueueEntryStore_ReturnOverflowAbandon(t *testing.T) {
	h := newEntryHarness(t)
	e := h.newEntry(0)
	_, err := h.join(t, e)
	require.NoError(t, err)
	offer := uuid.New()
	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.ClaimEntry(ctx, tx, h.tenantA, e.ID, offer, someAgent)
	})
	require.NoError(t, err)

	back, err := h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.ReturnEntry(ctx, tx, h.tenantA, offer)
	})
	require.NoError(t, err)
	assert.Equal(t, pbxdomain.EntryWaiting, back.Status)
	assert.Equal(t, uuid.Nil, back.OfferID, "the offer is cleared")
	assert.Equal(t, 1, back.OfferedCount, "the offer stays counted")
	assert.Equal(t, someAgent, back.LastOfferedTo, "the missed agents stay for the retry rule")

	dest := &pbxdomain.FlowDestination{Kind: pbxdomain.FlowDestExtension, Ref: uuid.NewString()}
	over, err := h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.CloseEntry(ctx, tx, h.tenantA, e.ID, ports.QueueEntryClose{Status: pbxdomain.EntryOverflowed, EndReason: pbxdomain.EndReasonMaxWait, Overflow: dest})
	})
	require.NoError(t, err)
	assert.Equal(t, pbxdomain.EntryOverflowed, over.Status)
	assert.Equal(t, dest, over.Overflow)

	offered := h.newEntry(0)
	_, err = h.join(t, offered)
	require.NoError(t, err)
	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.ClaimEntry(ctx, tx, h.tenantA, offered.ID, uuid.New(), someAgent)
	})
	require.NoError(t, err)
	gone, err := h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.CloseEntry(ctx, tx, h.tenantA, offered.ID, ports.QueueEntryClose{Status: pbxdomain.EntryAbandoned, EndReason: pbxdomain.EndReasonAbandoned})
	})
	require.NoError(t, err)
	assert.Equal(t, pbxdomain.EntryAbandoned, gone.Status)
	assert.Equal(t, uuid.Nil, gone.OfferID, "the offer is cleared")
}

// Every change is conditional on the state it applies to (LLD-03 §3.3.1
// item 4): no claim of an offered entry, no connect or return under a
// stale offer, no completion before connection, nothing out of a
// terminal state.
func TestQueueEntryStore_TransitionsAreConditional(t *testing.T) {
	h := newEntryHarness(t)
	agent := h.member(t, h.tenantA)
	e := h.newEntry(0)
	_, err := h.join(t, e)
	require.NoError(t, err)
	moved := func(fn func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error), msg string) {
		t.Helper()
		_, err := h.entry(t, fn)
		assert.ErrorIs(t, err, ports.ErrQueueEntryMoved, msg)
	}

	moved(func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.CloseEntry(ctx, tx, h.tenantA, e.ID, ports.QueueEntryClose{Status: pbxdomain.EntryCompleted, EndReason: "x"})
	}, "a waiting entry cannot complete")
	moved(func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.CloseEntry(ctx, tx, h.tenantA, e.ID, ports.QueueEntryClose{Status: pbxdomain.EntryWaiting, EndReason: "x"})
	}, "waiting is not an end")
	offer := uuid.New()
	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.ClaimEntry(ctx, tx, h.tenantA, e.ID, offer, someAgent)
	})
	require.NoError(t, err)
	moved(func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.ClaimEntry(ctx, tx, h.tenantA, e.ID, uuid.New(), someAgent)
	}, "an offered entry is not claimed again")
	moved(func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.ConnectEntry(ctx, tx, h.tenantA, uuid.New(), agent)
	}, "connect needs the entry's own offer")
	moved(func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.ReturnEntry(ctx, tx, h.tenantA, uuid.New())
	}, "return needs the entry's own offer")
	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.ConnectEntry(ctx, tx, h.tenantA, offer, agent)
	})
	require.NoError(t, err)
	moved(func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.ConnectEntry(ctx, tx, h.tenantA, offer, agent)
	}, "a second answer to the same offer is rejected")
	moved(func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.CloseEntry(ctx, tx, h.tenantA, e.ID, ports.QueueEntryClose{Status: pbxdomain.EntryAbandoned, EndReason: "x"})
	}, "a connected entry completes, it is not abandoned")
	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.CloseEntry(ctx, tx, h.tenantA, e.ID, ports.QueueEntryClose{Status: pbxdomain.EntryCompleted, EndReason: pbxdomain.EndReasonLost})
	})
	require.NoError(t, err)
	moved(func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.CloseEntry(ctx, tx, h.tenantA, e.ID, ports.QueueEntryClose{Status: pbxdomain.EntryCompleted, EndReason: "again"})
	}, "nothing leaves a terminal state")
}

// One live entry per call (the queue_entries_live_call index): a second
// join is ErrQueueEntryLive, also when two joins race; once the entry
// ends the call may join again.
func TestQueueEntryStore_OneLiveEntryPerCall(t *testing.T) {
	h := newEntryHarness(t)
	first := h.newEntry(0)
	_, err := h.join(t, first)
	require.NoError(t, err)
	second := h.newEntry(0)
	second.CallID = first.CallID
	_, err = h.join(t, second)
	assert.ErrorIs(t, err, ports.ErrQueueEntryLive)

	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.CloseEntry(ctx, tx, h.tenantA, first.ID, ports.QueueEntryClose{Status: pbxdomain.EntryAbandoned, EndReason: pbxdomain.EndReasonAbandoned})
	})
	require.NoError(t, err)
	_, err = h.join(t, second)
	require.NoError(t, err, "an ended entry frees the call")

	call := uuid.New()
	const racers = 8
	errs := make([]error, racers)
	var wg sync.WaitGroup
	for i := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e := h.newEntry(0)
			e.CallID = call
			_, errs[i] = h.join(t, e)
		}()
	}
	wg.Wait()
	var won, live int
	for _, err := range errs {
		switch {
		case err == nil:
			won++
		case errors.Is(err, ports.ErrQueueEntryLive):
			live++
		default:
			t.Errorf("unexpected join error: %v", err)
		}
	}
	assert.Equal(t, 1, won, "exactly one racing join wins")
	assert.Equal(t, racers-1, live, "the others are told the call is live")
}

// Two dispatchers claiming the same entry: one wins, the other is told
// the entry moved.
func TestQueueEntryStore_ConcurrentClaimsOneWinner(t *testing.T) {
	h := newEntryHarness(t)
	e := h.newEntry(0)
	_, err := h.join(t, e)
	require.NoError(t, err)
	const racers = 8
	errs := make([]error, racers)
	var wg sync.WaitGroup
	for i := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
				return h.entries.ClaimEntry(ctx, tx, h.tenantA, e.ID, uuid.New(), someAgent)
			})
		}()
	}
	wg.Wait()
	var won int
	for _, err := range errs {
		if err == nil {
			won++
			continue
		}
		assert.ErrorIs(t, err, ports.ErrQueueEntryMoved)
	}
	assert.Equal(t, 1, won)
}

// The queue must be the tenant's; another tenant's entry is not found and
// cannot be moved; open entries come in dispatch order; the queue's
// waiting count is its open entries.
func TestQueueEntryStore_TenantScopeOrderAndWaitingCount(t *testing.T) {
	h := newEntryHarness(t)
	foreign := h.createQueue(t, h.tenantB, queueConfig("Support"))
	bad := h.newEntry(0)
	bad.QueueID = foreign
	_, err := h.join(t, bad)
	assert.ErrorIs(t, err, ports.ErrQueueNotFound, "another tenant's queue reads as not found")
	assert.ErrorIs(t, err, ports.ErrNotFound)

	low, high, later := h.newEntry(1), h.newEntry(5), h.newEntry(1)
	for _, e := range []ports.QueueEntry{low, high, later} {
		_, err := h.join(t, e)
		require.NoError(t, err)
		time.Sleep(5 * time.Millisecond) // entered_at is the transaction time
	}
	ended := h.newEntry(9)
	_, err = h.join(t, ended)
	require.NoError(t, err)
	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.CloseEntry(ctx, tx, h.tenantA, ended.ID, ports.QueueEntryClose{Status: pbxdomain.EntryAbandoned, EndReason: pbxdomain.EndReasonAbandoned})
	})
	require.NoError(t, err)

	var open []ports.QueueEntry
	var waiting int
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if open, err = h.entries.OpenEntries(ctx, tx, h.tenantA, h.queue); err != nil {
			return err
		}
		waiting, err = h.queues.WaitingCallers(ctx, tx, h.tenantA, h.queue)
		return err
	}))
	ids := make([]uuid.UUID, 0, len(open))
	for _, e := range open {
		ids = append(ids, e.ID)
	}
	assert.Equal(t, []uuid.UUID{high.ID, low.ID, later.ID}, ids, "priority first, then age; ended entries left out")
	assert.Equal(t, 3, waiting, "the waiting count is the open entries")

	require.NoError(t, h.run(h.tenantB, func(ctx context.Context, tx pgx.Tx) error {
		_, err := h.entries.GetEntry(ctx, tx, h.tenantB, low.ID)
		assert.ErrorIs(t, err, ports.ErrNotFound, "another tenant's entry is not found")
		_, err = h.entries.ClaimEntry(ctx, tx, h.tenantB, low.ID, uuid.New(), someAgent)
		assert.ErrorIs(t, err, ports.ErrQueueEntryMoved, "and cannot be moved")
		var n int
		n, err = h.queues.WaitingCallers(ctx, tx, h.tenantB, h.queue)
		assert.Zero(t, n)
		return err
	}))
}

// Task 3.4: QueueOutcome names no tenant (LLD-01 §23.1), so the locator
// finds an entry's tenant by entry id, or by an offer that is still
// ringing or connected, through the flag-gated read of migration 0034
// (D-101). Unknown ids, and an offer the entry no longer has, are not
// found; the read leaves no cross-tenant visibility behind.
func TestQueueEntryLocator_FindsTenantByEntryOrLiveOffer(t *testing.T) {
	h := newEntryHarness(t)
	locator := pbxpostgres.NewQueueEntryLocator(h.pool)
	ctx := context.Background()
	in := h.newEntry(0)
	_, err := h.join(t, in)
	require.NoError(t, err)

	got, ok, err := locator.EntryTenant(ctx, in.ID)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, h.tenantA, got)
	_, ok, err = locator.EntryTenant(ctx, uuid.New())
	require.NoError(t, err)
	assert.False(t, ok)

	offer := uuid.New()
	_, ok, err = locator.OfferTenant(ctx, offer)
	require.NoError(t, err)
	assert.False(t, ok, "not offered yet")
	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.ClaimEntry(ctx, tx, h.tenantA, in.ID, offer, someAgent)
	})
	require.NoError(t, err)
	got, ok, err = locator.OfferTenant(ctx, offer)
	require.NoError(t, err)
	require.True(t, ok, "a ringing offer is found")
	assert.Equal(t, h.tenantA, got)

	agent := h.member(t, h.tenantA)
	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.ConnectEntry(ctx, tx, h.tenantA, offer, agent)
	})
	require.NoError(t, err)
	_, ok, err = locator.OfferTenant(ctx, offer)
	require.NoError(t, err)
	assert.True(t, ok, "a connected offer is found")

	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.CloseEntry(ctx, tx, h.tenantA, in.ID, ports.QueueEntryClose{Status: pbxdomain.EntryCompleted, EndReason: pbxdomain.EndReasonCaller})
	})
	require.NoError(t, err)
	_, ok, err = locator.OfferTenant(ctx, offer)
	require.NoError(t, err)
	assert.False(t, ok, "a completed entry's offer is over")
	_, ok, err = locator.EntryTenant(ctx, in.ID)
	require.NoError(t, err)
	assert.True(t, ok, "the entry itself is still found, so a repeated outcome is a no-op, not an error")

	// The flag does not outlive the function: in the same transaction, a
	// plain read with no tenant set still sees nothing.
	require.NoError(t, pgx.BeginFunc(ctx, h.pool.Unwrap(), func(tx pgx.Tx) error {
		var tenant *string
		if err := tx.QueryRow(ctx, `SELECT queue_entry_tenant($1, NULL)::text`, in.ID).Scan(&tenant); err != nil {
			return err
		}
		require.NotNil(t, tenant)
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM queue_entries`).Scan(&n); err != nil {
			return err
		}
		assert.Zero(t, n, "no row is visible outside the function")
		return nil
	}))
}

// Task 3.4: the outcome handlers lock the entry first (by id, or by its
// live offer), so outcomes of one entry run one at a time; a connect the
// engine could not complete returns the connected entry to waiting.
func TestQueueEntryStore_LockByOfferAndUnconnect(t *testing.T) {
	h := newEntryHarness(t)
	agent := h.member(t, h.tenantA)
	in := h.newEntry(0)
	_, err := h.join(t, in)
	require.NoError(t, err)
	offer := uuid.New()

	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.LockEntryByOffer(ctx, tx, h.tenantA, offer)
	})
	require.ErrorIs(t, err, ports.ErrQueueEntryMoved, "no entry has the offer")
	locked, err := h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.LockEntry(ctx, tx, h.tenantA, in.ID)
	})
	require.NoError(t, err)
	assert.Equal(t, pbxdomain.EntryWaiting, locked.Status)

	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.ClaimEntry(ctx, tx, h.tenantA, in.ID, offer, []shareddomain.PrincipalID{agent})
	})
	require.NoError(t, err)
	byOffer, err := h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.LockEntryByOffer(ctx, tx, h.tenantA, offer)
	})
	require.NoError(t, err)
	assert.Equal(t, in.ID, byOffer.ID)

	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.UnconnectEntry(ctx, tx, h.tenantA, offer, agent)
	})
	require.ErrorIs(t, err, ports.ErrQueueEntryMoved, "only a connected entry is undone")
	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.ConnectEntry(ctx, tx, h.tenantA, offer, agent)
	})
	require.NoError(t, err)
	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.UnconnectEntry(ctx, tx, h.tenantA, offer, shareddomain.NewPrincipalID())
	})
	require.ErrorIs(t, err, ports.ErrQueueEntryMoved, "only for the agent who answered")
	back, err := h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.UnconnectEntry(ctx, tx, h.tenantA, offer, agent)
	})
	require.NoError(t, err)
	assert.Equal(t, pbxdomain.EntryWaiting, back.Status)
	assert.Equal(t, uuid.Nil, back.OfferID)
	assert.True(t, back.AgentPrincipalID.IsZero())
	assert.True(t, back.ConnectedAt.IsZero())
	assert.Equal(t, []shareddomain.PrincipalID{agent}, back.LastOfferedTo)

	// Another tenant's entry cannot be locked.
	_, err = h.entry(t, func(ctx context.Context, tx pgx.Tx) (ports.QueueEntry, error) {
		return h.entries.LockEntry(ctx, tx, h.tenantB, in.ID)
	})
	require.ErrorIs(t, err, ports.ErrNotFound)
}

// Task 3.4 (design D5): queue entry facts go to the shared outbox in the
// transition's transaction, under the tenant.
func TestOutboxStore_AppendsInTheTransaction(t *testing.T) {
	h := newEntryHarness(t)
	outbox := pbxpostgres.NewOutboxStore()
	aggregate := uuid.NewString()
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return outbox.AppendOutbox(ctx, tx, h.tenantA, "pbx.queue_entry_joined", aggregate, map[string]any{"entry_id": aggregate})
	}))
	_ = h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		if err := outbox.AppendOutbox(ctx, tx, h.tenantA, "pbx.queue_entry_joined", aggregate, map[string]any{}); err != nil {
			return err
		}
		return errors.New("roll back")
	})
	var n int
	var payload string
	require.NoError(t, h.run(h.tenantA, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*), min(payload::text) FROM outbox
			WHERE aggregate_id = $1 AND event_type = 'pbx.queue_entry_joined' AND tenant_id = $2`,
			aggregate, h.tenantA.String()).Scan(&n, &payload)
	}))
	assert.Equal(t, 1, n, "the rolled-back row is gone")
	assert.JSONEq(t, `{"entry_id":"`+aggregate+`"}`, payload)
}
