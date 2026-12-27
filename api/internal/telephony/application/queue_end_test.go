package application_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

// pbx-queues task 4.2 (design D4, D6; LLD-01 §23.1): announcements to a
// waiting caller (MOH off, play on the caller's channel, MOH on), the
// caller leaving the queue for a resolution pbx-core chose (overflow), and
// the busy refusal of a full queue.

// numbered makes every later playback get its own id (pb-<n>).
func (q *queueHarness) numbered() {
	q.mediaGW.mu.Lock()
	defer q.mediaGW.mu.Unlock()
	q.mediaGW.numberPlaybacks = true
}

func (q *queueHarness) onPlayback(f func(id string)) {
	q.mediaGW.mu.Lock()
	defer q.mediaGW.mu.Unlock()
	q.mediaGW.onPlayback = f
}

func (q *queueHarness) finish(t *testing.T, id string) {
	t.Helper()
	require.NoError(t, q.svc.IVRPlaybackFinished(context.Background(), callerChan, id))
}

// opsSince is the op log after its first n ops.
func (q *queueHarness) opsSince(n int) []string { return q.mediaGW.opLog()[n:] }

func countIn(log []string, op string) int {
	n := 0
	for _, o := range log {
		if o == op {
			n++
		}
	}
	return n
}

// --- Announce -------------------------------------------------------------------

func TestQueueMedia_AnnounceStopsMOHPlaysRestartsMOH(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{MOHClass: "default"}, true)
	q.numbered()
	mark := len(q.mediaGW.opLog())

	require.NoError(t, q.svc.Announce(context.Background(), q.entry, []string{"sound:queue-thereare", "number:1"}))

	inOrder(t, q.opsSince(mark),
		"moh-off "+q.qBridge,
		"play "+callerChan+" sound:queue-thereare,number:1",
	)
	assert.Zero(t, countIn(q.opsSince(mark), "moh-on "+q.qBridge+" default"), "no music over the announcement")

	q.finish(t, "pb-other")
	assert.Zero(t, countIn(q.opsSince(mark), "moh-on "+q.qBridge+" default"), "another playback's finish restarts nothing")

	q.finish(t, "pb-1")
	inOrder(t, q.opsSince(mark),
		"moh-off "+q.qBridge,
		"play "+callerChan+" sound:queue-thereare,number:1",
		"moh-on "+q.qBridge+" default",
	)
	q.finish(t, "pb-1")
	assert.Equal(t, 1, countIn(q.opsSince(mark), "moh-on "+q.qBridge+" default"), "a repeated finish restarts the music once")
	assert.Equal(t, domain.CallPresenting, q.callStore.get(q.call.ID).State)
}

// LLD-01 §23.1 item 9: an announcement is not worth an error.
func TestQueueMedia_AnnounceFailureRestartsMOHReturnsNil(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{MOHClass: "default"}, true)
	mark := len(q.mediaGW.opLog())
	q.mediaGW.mu.Lock()
	q.mediaGW.failPlayback = errors.New("no such sound")
	q.mediaGW.mu.Unlock()

	require.NoError(t, q.svc.Announce(context.Background(), q.entry, []string{"sound:queue-thereare"}))

	inOrder(t, q.opsSince(mark), "moh-off "+q.qBridge, "moh-on "+q.qBridge+" default")
	assert.False(t, q.mediaGW.released(callerChan))
	assert.Equal(t, domain.CallPresenting, q.callStore.get(q.call.ID).State)
	time.Sleep(20 * time.Millisecond)
	assert.Empty(t, q.outcome.lefts())
}

// An announcement while one plays is queued behind it; the music comes
// back only after the last.
func TestQueueMedia_AnnounceWhileAnnouncingPlaysAfterTheCurrent(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	q.numbered()
	mark := len(q.mediaGW.opLog())
	ctx := context.Background()

	require.NoError(t, q.svc.Announce(ctx, q.entry, []string{"sound:first"}))
	require.NoError(t, q.svc.Announce(ctx, q.entry, []string{"sound:second"}))
	assert.False(t, q.mediaGW.hasOp("play "+callerChan+" sound:second"), "the second waits for the first")

	q.finish(t, "pb-1")
	assert.True(t, q.mediaGW.hasOp("play "+callerChan+" sound:second"))
	assert.Zero(t, countIn(q.opsSince(mark), "moh-on "+q.qBridge+" "), "no music between announcements")

	q.finish(t, "pb-2")
	assert.Equal(t, 1, countIn(q.opsSince(mark), "moh-on "+q.qBridge+" "))
	assert.Equal(t, 1, countIn(q.opsSince(mark), "moh-off "+q.qBridge))
}

// An announcement due while the join prompt still plays follows it.
func TestQueueMedia_AnnounceDuringTheJoinPromptFollowsIt(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{JoinPrompt: "sound:queue-welcome"}, true)
	q.numbered()
	ctx := context.Background()

	require.NoError(t, q.svc.Announce(ctx, q.entry, []string{"sound:queue-thereare"}))
	assert.False(t, q.mediaGW.hasOp("play "+callerChan+" sound:queue-thereare"))

	q.finish(t, "pb-1") // the join prompt (numbering counts it)
	assert.True(t, q.mediaGW.hasOp("play "+callerChan+" sound:queue-thereare"))
	assert.False(t, q.mediaGW.hasOp("moh-on "+q.qBridge+" "))

	q.finish(t, "pb-2")
	inOrder(t, q.mediaGW.opLog(),
		"play "+callerChan+" sound:queue-welcome",
		"play "+callerChan+" sound:queue-thereare",
		"moh-on "+q.qBridge+" ",
	)
}

// The finish may overtake the play reply (buffered, as in the IVR session).
func TestQueueMedia_AnnounceFinishOvertakingThePlayRestartsMOH(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	mark := len(q.mediaGW.opLog())
	q.onPlayback(func(id string) { _ = q.svc.IVRPlaybackFinished(context.Background(), callerChan, id) })

	require.NoError(t, q.svc.Announce(context.Background(), q.entry, []string{"sound:queue-thereare"}))

	inOrder(t, q.opsSince(mark), "moh-off "+q.qBridge, "play "+callerChan+" sound:queue-thereare", "moh-on "+q.qBridge+" ")
}

// A lost finish gives way to the music at the prompt bound; a late finish
// then changes nothing.
func TestQueueMedia_LostAnnouncementFinishRestartsMOHAtTheBound(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	q.svc.SetIVRPromptBound(30 * time.Millisecond)
	mark := len(q.mediaGW.opLog())

	require.NoError(t, q.svc.Announce(context.Background(), q.entry, []string{"sound:queue-thereare"}))

	eventually(t, func() bool { return countIn(q.opsSince(mark), "moh-on "+q.qBridge+" ") == 1 }, "MOH restarts at the bound")
	assert.Contains(t, q.mediaGW.stopped(), "pb-1", "the silent playback is stopped")
	q.finish(t, "pb-1")
	assert.Equal(t, 1, countIn(q.opsSince(mark), "moh-on "+q.qBridge+" "))
}

func TestQueueMedia_AnnounceRefusals(t *testing.T) {
	ctx := context.Background()
	t.Run("an unknown entry", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		require.ErrorIs(t, q.svc.Announce(ctx, ports.NewQueueEntryID(), []string{"sound:x"}), ports.ErrCallGone)
	})
	t.Run("the caller left", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		q.callerLeft(t)
		require.ErrorIs(t, q.svc.Announce(ctx, q.entry, []string{"sound:x"}), ports.ErrCallGone)
	})
	t.Run("the caller is with an agent", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		o := q.offer(t, q.agent("PJSIP/1001"))
		q.answerLeg(t, q.leg(t, o, 0))
		mark := len(q.mediaGW.opLog())
		require.ErrorIs(t, q.svc.Announce(ctx, q.entry, []string{"sound:x"}), ports.ErrNotQueued)
		assert.Empty(t, q.opsSince(mark), "nothing is played to a connected caller")
	})
	t.Run("no prompts", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		mark := len(q.mediaGW.opLog())
		require.NoError(t, q.svc.Announce(ctx, q.entry, nil))
		assert.Empty(t, q.opsSince(mark))
	})
}

// Connect during an announcement stops it (LLD-01 §23.1 item 4); its late
// finish neither restarts the music nor plays what was queued.
func TestQueueMedia_ConnectDuringAnAnnouncementStopsIt(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	q.numbered()
	ctx := context.Background()
	o := q.offer(t, q.agent("PJSIP/1001"))
	require.NoError(t, q.svc.Announce(ctx, q.entry, []string{"sound:first"}))
	require.NoError(t, q.svc.Announce(ctx, q.entry, []string{"sound:second"}))

	q.answerLeg(t, q.leg(t, o, 0))
	mark := len(q.mediaGW.opLog())

	assert.Contains(t, q.mediaGW.stopped(), "pb-1")
	q.finish(t, "pb-1")
	assert.Empty(t, q.opsSince(mark), "no music and no queued prompt after the connect")
}

// The engine's finish of one announcement starts the next while the agent
// answers: the next one, started as the connect happens, is stopped.
func TestQueueMedia_ConnectRacingTheNextAnnouncementStopsIt(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	q.numbered()
	ctx := context.Background()
	o := q.offer(t, q.agent("PJSIP/1001"))
	leg := q.leg(t, o, 0)
	require.NoError(t, q.svc.Announce(ctx, q.entry, []string{"sound:first"}))
	require.NoError(t, q.svc.Announce(ctx, q.entry, []string{"sound:second"}))

	// The agent answers while the second play request is out.
	q.onPlayback(func(string) { q.answerLeg(t, leg) })
	q.finish(t, "pb-1")

	assert.True(t, q.mediaGW.hasOp("add "+string(q.mainBridge(t))+" "+leg.ChannelID), "connected")
	assert.Contains(t, q.mediaGW.stopped(), "pb-2", "the announcement started during the connect is stopped")
	log := q.mediaGW.opLog()
	last := slices.Index(log, "add "+string(q.mainBridge(t))+" "+leg.ChannelID)
	assert.Zero(t, countIn(log[last:], "moh-on "+q.qBridge+" "))
}

// A hangup arriving while the announcement starts: the caller is reported
// gone once, the bridge goes, and nothing plays or restarts afterwards.
func TestQueueMedia_AnnounceRacingTheCallerHangingUp(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	q.numbered()
	// The engine's event loop blocks on the queue lock until Announce
	// returns, so the hangup runs on its own goroutine.
	done := make(chan error, 1)
	q.onPlayback(func(string) {
		go func() {
			done <- q.svc.ParticipantLeft(context.Background(), q.tenant.String(), q.call.ID.String(),
				q.call.Participants[0].ID.String())
		}()
	})

	require.NoError(t, q.svc.Announce(context.Background(), q.entry, []string{"sound:queue-thereare"}))
	require.NoError(t, <-done)

	eventually(t, func() bool { return slices.Contains(q.outcome.lefts(), q.entry) }, "CallerLeft")
	assert.True(t, q.mediaGW.hasOp("destroy-bridge "+q.qBridge))
	mark := len(q.mediaGW.opLog())
	q.finish(t, "pb-1")
	assert.Empty(t, q.opsSince(mark))
	assert.Len(t, q.outcome.lefts(), 1)
}

// --- Leave ------------------------------------------------------------------------

// playFlow is an overflow flow: entered, it plays one prompt.
type playFlow struct{ prompt string }

func (f *playFlow) Entry() string { return "overflow" }

func (f *playFlow) Step(node string, attempts int, ev ports.IVREvent, _ time.Time) (string, int, []ports.IVRCommand) {
	if ev.Kind != ports.IVREventEntered {
		return node, attempts, nil
	}
	return "menu", 0, []ports.IVRCommand{{Kind: ports.IVRCommandAnswer}, {Kind: ports.IVRCommandPlay, Prompt: f.prompt}}
}

func (f *playFlow) Resolve(context.Context, ports.IVRTarget) (ports.IVRResolution, error) {
	return ports.IVRResolution{}, errors.New("not used")
}

func (q *queueHarness) originatedTo(uri string) (ports.OriginateRequest, bool) {
	for _, req := range q.mediaGW.originated() {
		if req.EndpointURI == uri {
			return req, true
		}
	}
	return ports.OriginateRequest{}, false
}

// leftHoldingBridge asserts the caller left atsa-q-<entry> and it is gone.
func (q *queueHarness) leftHoldingBridge(t *testing.T, mark int) {
	t.Helper()
	inOrder(t, q.opsSince(mark),
		"moh-off "+q.qBridge,
		"remove "+q.qBridge+" "+callerChan,
		"destroy-bridge "+q.qBridge,
	)
}

func TestQueueMedia_LeaveContinuesAsResolution(t *testing.T) {
	ctx := context.Background()

	t.Run("destination", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		o := q.offer(t, q.agent("PJSIP/1001"))
		leg := q.leg(t, o, 0)
		ext := shareddomain.NewExtensionID()
		mark := len(q.mediaGW.opLog())

		require.NoError(t, q.svc.Leave(ctx, q.entry, ports.IVRResolution{
			Destination: &ports.IVRDestination{EndpointURI: "PJSIP/2001", ExtensionID: &ext},
		}))

		q.leftHoldingBridge(t, mark)
		main := q.mainBridge(t)
		inOrder(t, q.opsSince(mark), "destroy-bridge "+q.qBridge, "add "+string(main)+" "+callerChan)
		assert.True(t, q.mediaGW.hasOp("hangup "+leg.ChannelID), "the offer stops")
		dest, ok := q.originatedTo("PJSIP/2001")
		require.True(t, ok, "the overflow destination is rung")

		live, err := q.svc.List(ctx, q.tenant)
		require.NoError(t, err)
		require.Len(t, live, 1)
		assert.Nil(t, live[0].QueueEntry, "the caller is no longer queued")

		// The destination answers into the call's main bridge with the caller.
		require.NoError(t, q.svc.ParticipantAnswered(ctx, q.tenant.String(), q.call.ID.String(),
			dest.Variables["ATSA_PARTICIPANT_ID"], dest.ChannelID))
		assert.True(t, q.mediaGW.hasOp("add "+string(main)+" "+dest.ChannelID))

		// The cancelled leg ending is no miss and does not end the call.
		q.legLeft(t, leg)
		time.Sleep(20 * time.Millisecond)
		assert.Empty(t, q.outcome.misses())
		assert.Empty(t, q.outcome.lefts(), "pbx-core decided the leave; it is not told the caller left")
		assert.NotEqual(t, domain.CallTerminated, q.callStore.get(q.call.ID).State)
	})

	t.Run("flow", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		mark := len(q.mediaGW.opLog())

		require.NoError(t, q.svc.Leave(ctx, q.entry, ports.IVRResolution{Flow: &playFlow{prompt: "sound:overflow-menu"}}))

		q.leftHoldingBridge(t, mark)
		inOrder(t, q.opsSince(mark),
			"add "+string(q.mainBridge(t))+" "+callerChan,
			"play "+callerChan+" sound:overflow-menu",
		)
		assert.Zero(t, countIn(q.opsSince(mark), "answer "+callerChan), "an answered caller is not answered again")
	})

	t.Run("refused", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		mark := len(q.mediaGW.opLog())

		require.NoError(t, q.svc.Leave(ctx, q.entry, ports.IVRResolution{Refused: "no_agents"}))

		q.leftHoldingBridge(t, mark)
		call := q.callStore.get(q.call.ID)
		assert.Equal(t, domain.CallTerminated, call.State)
		assert.Equal(t, "no_agents", call.TerminationReason)
		assert.True(t, q.mediaGW.released(callerChan))
	})

	t.Run("another queue", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		next := ports.NewQueueEntryID()

		require.NoError(t, q.svc.Leave(ctx, q.entry, ports.IVRResolution{Queue: &ports.IVRQueueJoin{EntryID: next, MOHClass: "jazz"}}))

		nb := "atsa-q-" + next.String()
		inOrder(t, q.mediaGW.opLog(),
			"destroy-bridge "+q.qBridge,
			"create-bridge "+nb+" holding",
			"add "+nb+" "+callerChan,
			"moh-on "+nb+" jazz",
		)
		live, err := q.svc.List(ctx, q.tenant)
		require.NoError(t, err)
		require.NotNil(t, live[0].QueueEntry)
		assert.Equal(t, next, *live[0].QueueEntry)
	})
}

func TestQueueMedia_LeaveRefusals(t *testing.T) {
	ctx := context.Background()
	dest := ports.IVRResolution{Destination: &ports.IVRDestination{EndpointURI: "PJSIP/2001"}}

	t.Run("an unknown entry", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		require.ErrorIs(t, q.svc.Leave(ctx, ports.NewQueueEntryID(), dest), ports.ErrCallGone)
	})
	t.Run("the caller is with an agent", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		o := q.offer(t, q.agent("PJSIP/1001"))
		q.answerLeg(t, q.leg(t, o, 0))
		require.ErrorIs(t, q.svc.Leave(ctx, q.entry, dest), ports.ErrNotQueued)
	})
	// An empty resolution is refused before anything moves: the caller is
	// never left outside the holding bridge with nowhere to go.
	t.Run("an empty resolution", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		mark := len(q.mediaGW.opLog())
		require.Error(t, q.svc.Leave(ctx, q.entry, ports.IVRResolution{}))
		assert.Empty(t, q.opsSince(mark))
		live, err := q.svc.List(ctx, q.tenant)
		require.NoError(t, err)
		require.NotNil(t, live[0].QueueEntry, "the caller keeps waiting")
	})
}

// Leave during an announcement stops it; its late finish restarts nothing
// on the destroyed bridge.
func TestQueueMedia_LeaveDuringAnAnnouncementStopsIt(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	q.numbered()
	ctx := context.Background()
	require.NoError(t, q.svc.Announce(ctx, q.entry, []string{"sound:queue-thereare"}))
	require.NoError(t, q.svc.Announce(ctx, q.entry, []string{"sound:queue-callswaiting"}))

	require.NoError(t, q.svc.Leave(ctx, q.entry, ports.IVRResolution{Destination: &ports.IVRDestination{EndpointURI: "PJSIP/2001"}}))
	assert.Contains(t, q.mediaGW.stopped(), "pb-1")
	mark := len(q.mediaGW.opLog())

	q.finish(t, "pb-1")
	assert.Empty(t, q.opsSince(mark))
}

// An agent answering after the caller left the queue is hung up and never
// put to pbx-core.
func TestQueueMedia_AnswerAfterLeaveIsHungUp(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	o := q.offer(t, q.agent("PJSIP/1001"))
	leg := q.leg(t, o, 0)
	require.NoError(t, q.svc.Leave(context.Background(), q.entry, ports.IVRResolution{
		Destination: &ports.IVRDestination{EndpointURI: "PJSIP/2001"},
	}))

	q.answerLeg(t, leg)

	assert.Zero(t, q.outcome.answers())
	assert.True(t, q.mediaGW.hasOp("hangup "+leg.ChannelID))
}

// Leave and the caller hanging up race: whichever is first wins, and pbx-core
// hears CallerLeft only when the hangup was first.
func TestQueueMedia_LeaveRacingTheCallerHangingUp(t *testing.T) {
	ctx := context.Background()
	t.Run("the hangup first", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		q.callerLeft(t)
		require.ErrorIs(t, q.svc.Leave(ctx, q.entry, ports.IVRResolution{Refused: "queue_overflow"}), ports.ErrCallGone)
		eventually(t, func() bool { return len(q.outcome.lefts()) == 1 }, "CallerLeft")
	})
	t.Run("the leave first", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		require.NoError(t, q.svc.Leave(ctx, q.entry, ports.IVRResolution{Destination: &ports.IVRDestination{EndpointURI: "PJSIP/2001"}}))
		q.callerLeft(t)
		time.Sleep(20 * time.Millisecond)
		assert.Empty(t, q.outcome.lefts())
		assert.Equal(t, domain.CallTerminated, q.callStore.get(q.call.ID).State)
	})
	t.Run("concurrently", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		q.offer(t, q.agent("PJSIP/1001"))
		errc := make(chan error, 1)
		go func() {
			errc <- q.svc.Leave(ctx, q.entry, ports.IVRResolution{Destination: &ports.IVRDestination{EndpointURI: "PJSIP/2001"}})
		}()
		q.callerLeft(t)
		err := <-errc
		if err != nil {
			require.ErrorIs(t, err, ports.ErrCallGone)
			eventually(t, func() bool { return len(q.outcome.lefts()) == 1 }, "CallerLeft when the hangup won")
		}
		assert.Equal(t, 1, q.mediaGW.countOp("destroy-bridge "+q.qBridge), "the holding bridge is destroyed once")
		time.Sleep(20 * time.Millisecond)
		assert.LessOrEqual(t, len(q.outcome.lefts()), 1)
		assert.Empty(t, q.outcome.misses())
	})
}

// The task 5.3 gate's race tier: Leave adds the destination participant
// to the live call while the caller's hang-up reads its participants.
// Leave is held inside the destination's origination, after the add; the
// hang-up must wait for the call's lock until Leave is done. Without the
// lock it runs at once (this test fails) and `go test -race` reports
// AddParticipant against ParticipantLeft.
func TestQueueMedia_LeaveAndHangupShareTheCallLock(t *testing.T) {
	ctx := context.Background()
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	caller := q.call.Participants[0].ID.String() // read before Leave runs
	reached, release := make(chan struct{}), make(chan struct{})
	q.mediaGW.onOriginate = func(req ports.OriginateRequest) {
		if req.EndpointURI == "PJSIP/2001" {
			close(reached)
			<-release
		}
	}
	leaveErr := make(chan error, 1)
	go func() {
		leaveErr <- q.svc.Leave(ctx, q.entry, ports.IVRResolution{Destination: &ports.IVRDestination{EndpointURI: "PJSIP/2001"}})
	}()
	<-reached

	leftErr := make(chan error, 1)
	go func() {
		leftErr <- q.svc.ParticipantLeft(ctx, q.tenant.String(), q.call.ID.String(), caller)
	}()
	select {
	case err := <-leftErr:
		t.Fatalf("the hang-up ran while Leave was still changing the call (err %v)", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	require.NoError(t, <-leaveErr)
	require.NoError(t, <-leftErr)
	assert.Equal(t, domain.CallTerminated, q.callStore.get(q.call.ID).State)
}

// --- Refuse -----------------------------------------------------------------------

// refusingFlow is a flow whose goto queue is refused busy (a full queue
// with no full destination, design D6).
type refusingFlow struct{ answer bool }

func (f *refusingFlow) Entry() string { return "entry" }

func (f *refusingFlow) Step(node string, attempts int, ev ports.IVREvent, _ time.Time) (string, int, []ports.IVRCommand) {
	if ev.Kind != ports.IVREventEntered {
		return node, attempts, nil
	}
	route := ports.IVRCommand{Kind: ports.IVRCommandRoute, Target: ports.IVRTarget{Kind: "queue", Ref: `{"queue_id":"q"}`}}
	if f.answer {
		return "goto", 0, []ports.IVRCommand{{Kind: ports.IVRCommandAnswer}, route}
	}
	return "goto", 0, []ports.IVRCommand{route}
}

func (f *refusingFlow) Resolve(context.Context, ports.IVRTarget) (ports.IVRResolution, error) {
	return ports.IVRResolution{Refused: "queue_full", Busy: true}, nil
}

func TestQueueMedia_RefuseBeforeAnswer486AfterAnswerBusyThenHangup(t *testing.T) {
	t.Run("before answer: 486", func(t *testing.T) {
		h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(&refusingFlow{})})
		arriveTestCall(t, h, shareddomain.NewTenantID().String())

		call := lastSavedCall(t, h)
		assert.Equal(t, domain.CallTerminated, call.State)
		assert.Equal(t, "queue_full", call.TerminationReason)
		h.mediaGW.mu.Lock()
		defer h.mediaGW.mu.Unlock()
		require.Len(t, h.mediaGW.rejectedChans, 1)
		assert.Equal(t, ports.RefusalBusy, h.mediaGW.rejectedChans[0].cause)
		assert.Empty(t, h.mediaGW.answeredChans, "a busy refusal never answers")
	})

	t.Run("after answer: busy tone, then hang-up", func(t *testing.T) {
		h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(&refusingFlow{answer: true})})
		h.svc.SetQueueBusyTone(200 * time.Millisecond)
		arriveTestCall(t, h, shareddomain.NewTenantID().String())

		call := lastSavedCall(t, h)
		assert.Equal(t, domain.CallTerminated, call.State)
		assert.Equal(t, "queue_full", call.TerminationReason)
		assert.True(t, h.mediaGW.hasOp("play "+callerChan+" tone:busy"))
		assert.False(t, h.mediaGW.released(callerChan), "the caller hears busy first")
		eventually(t, func() bool { return h.mediaGW.released(callerChan) }, "hung up after the busy tone")
	})

	t.Run("a held caller", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		q.svc.SetQueueBusyTone(30 * time.Millisecond)
		o := q.offer(t, q.agent("PJSIP/1001"))
		leg := q.leg(t, o, 0)
		mark := len(q.mediaGW.opLog())

		require.NoError(t, q.svc.Refuse(context.Background(), q.entry, "queue_full"))

		q.leftHoldingBridge(t, mark)
		inOrder(t, q.opsSince(mark), "destroy-bridge "+q.qBridge, "play "+callerChan+" tone:busy")
		assert.True(t, q.mediaGW.hasOp("hangup "+leg.ChannelID))
		call := q.callStore.get(q.call.ID)
		assert.Equal(t, domain.CallTerminated, call.State)
		assert.Equal(t, "queue_full", call.TerminationReason)
		eventually(t, func() bool { return q.mediaGW.released(callerChan) }, "hung up after the busy tone")
		time.Sleep(20 * time.Millisecond)
		assert.Empty(t, q.outcome.lefts())
		assert.Empty(t, q.outcome.misses())
	})

	t.Run("a busy tone that cannot play hangs up at once", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		q.svc.SetQueueBusyTone(time.Hour)
		q.mediaGW.mu.Lock()
		q.mediaGW.failPlayback = errors.New("engine down")
		q.mediaGW.mu.Unlock()

		require.NoError(t, q.svc.Refuse(context.Background(), q.entry, "queue_full"))
		assert.True(t, q.mediaGW.released(callerChan))
	})

	t.Run("an unknown entry", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		require.ErrorIs(t, q.svc.Refuse(context.Background(), ports.NewQueueEntryID(), "queue_full"), ports.ErrCallGone)
	})
}

// Leave with a busy refusal refuses as Refuse does.
func TestQueueMedia_LeaveWithABusyRefusalPlaysBusy(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	q.svc.SetQueueBusyTone(10 * time.Millisecond)

	require.NoError(t, q.svc.Leave(context.Background(), q.entry, ports.IVRResolution{Refused: "queue_full", Busy: true}))

	assert.True(t, q.mediaGW.hasOp("play "+callerChan+" tone:busy"))
	eventually(t, func() bool { return q.mediaGW.released(callerChan) }, "hung up after the busy tone")
	assert.Equal(t, "queue_full", q.callStore.get(q.call.ID).TerminationReason)
}
