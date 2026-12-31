package application_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/application"
	"atsap-api/internal/telephony/domain"
	"atsap-api/internal/telephony/ports"
)

// pbx-queues task 3.3 (design D4; LLD-01 §23.1): queue media over the fake
// ARI. The caller waits in the entry's holding bridge on MOH, agents ring
// on legs with explicit ids, the first answer is confirmed with pbx-core
// under a 2 s deadline, and the caller moves into the call's main bridge
// with that agent while the siblings stop "answered elsewhere".

// --- fake gateway: queue operations -----------------------------------------

func (f *fakeMediaGateway) CreateBridgeWithID(_ context.Context, id ports.BridgeID, bridgeType string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failCreateBridgeWithID != nil {
		return f.failCreateBridgeWithID
	}
	f.ops = append(f.ops, fmt.Sprintf("create-bridge %s %s", id, bridgeType))
	return nil
}

func (f *fakeMediaGateway) RemoveChannelFromBridge(_ context.Context, id ports.BridgeID, ref ports.ChannelRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = append(f.ops, fmt.Sprintf("remove %s %s", id, ref))
	return nil
}

func (f *fakeMediaGateway) StartBridgeMOH(_ context.Context, id ports.BridgeID, class string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failStartMOH != nil {
		return f.failStartMOH
	}
	f.ops = append(f.ops, fmt.Sprintf("moh-on %s %s", id, class))
	return nil
}

func (f *fakeMediaGateway) StopBridgeMOH(_ context.Context, id ports.BridgeID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = append(f.ops, fmt.Sprintf("moh-off %s", id))
	return nil
}

func (f *fakeMediaGateway) OriginateWithID(_ context.Context, req ports.OriginateRequest) (ports.ChannelRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.originateWithIDErr[req.ChannelID]; err != nil {
		return "", err
	}
	f.originateCalls = append(f.originateCalls, req)
	f.ops = append(f.ops, fmt.Sprintf("originate %s", req.ChannelID))
	return ports.ChannelRef(req.ChannelID), nil
}

func (f *fakeMediaGateway) SetChannelVariable(_ context.Context, ref ports.ChannelRef, name, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failSetVar != nil {
		return f.failSetVar
	}
	f.ops = append(f.ops, fmt.Sprintf("setvar %s %s=%s", ref, name, value))
	return nil
}

func (f *fakeMediaGateway) StartRecording(_ context.Context, ref ports.ChannelRef, req ports.RecordRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failRecord != nil {
		return f.failRecord
	}
	f.recorded = append(f.recorded, req)
	f.ops = append(f.ops, fmt.Sprintf("record %s %s", ref, req.Name))
	return nil
}

func (f *fakeMediaGateway) countOp(op string) int {
	n := 0
	for _, o := range f.opLog() {
		if o == op {
			n++
		}
	}
	return n
}

func (f *fakeMediaGateway) opLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ops...)
}

func (f *fakeMediaGateway) hasOp(op string) bool { return slices.Contains(f.opLog(), op) }

// inOrder asserts want appear in the op log in this order (other ops may
// come between).
func inOrder(t *testing.T, log []string, want ...string) {
	t.Helper()
	i := 0
	for _, op := range log {
		if i < len(want) && op == want[i] {
			i++
		}
	}
	assert.Equal(t, len(want), i, "ops %v should contain %v in order", log, want)
}

// --- fake outcome (pbx-core's side) ----------------------------------------

type missedCall struct {
	offer ports.OfferID
	agent shareddomain.PrincipalID
	cause string
}

type endedCall struct {
	entry  ports.QueueEntryID
	reason string
}

type fakeQueueOutcome struct {
	mu         sync.Mutex
	verdict    ports.ConnectVerdict
	err        error
	delay      time.Duration
	answered   []shareddomain.PrincipalID
	missed     []missedCall
	ended      []endedCall
	callerLeft []ports.QueueEntryID
	// fail makes the next n deliveries of an outcome kind ("missed",
	// "ended", "caller_left") fail; attempts counts every delivery tried
	// and delivered is every delivery that succeeded, in order.
	fail      map[string]int
	attempts  map[string]int
	delivered []string
	// stuck is an entry whose CallerLeft always fails.
	stuck ports.QueueEntryID
}

// try records a delivery attempt and reports whether it fails. The caller
// holds f.mu.
func (f *fakeQueueOutcome) try(kind string) error {
	if f.attempts == nil {
		f.attempts = map[string]int{}
	}
	f.attempts[kind]++
	if f.fail[kind] > 0 {
		f.fail[kind]--
		return errors.New("pbx-core unavailable")
	}
	return nil
}

func (f *fakeQueueOutcome) failNext(kind string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail == nil {
		f.fail = map[string]int{}
	}
	f.fail[kind] = n
}

func (f *fakeQueueOutcome) attemptsOf(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attempts[kind]
}

func (f *fakeQueueOutcome) deliveries() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.delivered...)
}

func (f *fakeQueueOutcome) Answered(ctx context.Context, _ ports.OfferID, agent shareddomain.PrincipalID) (ports.ConnectVerdict, error) {
	f.mu.Lock()
	f.answered = append(f.answered, agent)
	verdict, err, delay := f.verdict, f.err, f.delay
	f.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return ports.ConnectVerdictReject, ctx.Err()
		}
	}
	return verdict, err
}

func (f *fakeQueueOutcome) Missed(_ context.Context, offer ports.OfferID, agent shareddomain.PrincipalID, cause string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.try("missed"); err != nil {
		return err
	}
	f.missed = append(f.missed, missedCall{offer, agent, cause})
	f.delivered = append(f.delivered, "missed "+cause)
	return nil
}

func (f *fakeQueueOutcome) Ended(_ context.Context, entry ports.QueueEntryID, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.try("ended"); err != nil {
		return err
	}
	f.ended = append(f.ended, endedCall{entry, reason})
	f.delivered = append(f.delivered, "ended "+reason)
	return nil
}

func (f *fakeQueueOutcome) CallerLeft(_ context.Context, entry ports.QueueEntryID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.try("caller_left"); err != nil {
		return err
	}
	if !f.stuck.IsZero() && entry == f.stuck {
		return errors.New("pbx-core cannot take this entry")
	}
	f.callerLeft = append(f.callerLeft, entry)
	f.delivered = append(f.delivered, "caller_left")
	return nil
}

func (f *fakeQueueOutcome) answers() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.answered)
}

func (f *fakeQueueOutcome) misses() []missedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]missedCall(nil), f.missed...)
}

func (f *fakeQueueOutcome) ends() []endedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]endedCall(nil), f.ended...)
}

func (f *fakeQueueOutcome) lefts() []ports.QueueEntryID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ports.QueueEntryID(nil), f.callerLeft...)
}

// --- a flow that sends the caller to a queue --------------------------------

// queueFlow is pbx's view of a goto queue: the route resolves to the entry
// pbx-core joined the caller to (design D4 item 1). answer makes the flow
// answer first (a menu); without it the call reaches the queue unanswered
// (a schedule straight to the queue).
type queueFlow struct {
	join   ports.IVRQueueJoin
	answer bool
}

func (f *queueFlow) Entry() string { return "entry" }

func (f *queueFlow) Step(node string, attempts int, ev ports.IVREvent, _ time.Time) (string, int, []ports.IVRCommand) {
	if ev.Kind != ports.IVREventEntered {
		return node, attempts, nil
	}
	route := ports.IVRCommand{Kind: ports.IVRCommandRoute, Target: ports.IVRTarget{Kind: "queue", Ref: `{"queue_id":"q"}`}}
	if f.answer {
		return "goto", 0, []ports.IVRCommand{{Kind: ports.IVRCommandAnswer}, route}
	}
	return "goto", 0, []ports.IVRCommand{route}
}

func (f *queueFlow) Resolve(_ context.Context, t ports.IVRTarget) (ports.IVRResolution, error) {
	if t.Kind != "queue" {
		return ports.IVRResolution{}, errors.New("not a queue")
	}
	join := f.join
	return ports.IVRResolution{Queue: &join}, nil
}

// --- harness ------------------------------------------------------------------

type queueHarness struct {
	*harness
	outcome *fakeQueueOutcome
	tenant  shareddomain.TenantID
	entry   ports.QueueEntryID
	call    *domain.Call
	qBridge string
	// callerID is the caller's participant id, read once at construction:
	// q.call is the service's live call, so a test that hangs up while
	// Leave runs must not read its participants without the call's lock.
	callerID string
}

const callerChan = "chan-arriving"

// queuedCaller arrives a carrier call whose flow answers and goes to a
// queue, and returns the harness with the caller waiting in the entry.
func queuedCaller(t *testing.T, join ports.IVRQueueJoin, answer bool) *queueHarness {
	t.Helper()
	if join.EntryID.IsZero() {
		join.EntryID = ports.NewQueueEntryID()
	}
	outcome := &fakeQueueOutcome{verdict: ports.ConnectVerdictConnect}
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(&queueFlow{join: join, answer: answer})})
	h.svc.SetQueueOutcome(outcome)
	tenant := shareddomain.NewTenantID()
	arriveTestCall(t, h, tenant.String())
	call := lastSavedCall(t, h)
	return &queueHarness{
		harness: h, outcome: outcome, tenant: tenant, entry: join.EntryID,
		call: call, qBridge: "atsa-q-" + join.EntryID.String(), callerID: call.Participants[0].ID.String(),
	}
}

func (q *queueHarness) agent(devices ...string) ports.OfferedAgent {
	return ports.OfferedAgent{
		PrincipalID: shareddomain.NewPrincipalID(), ExtensionID: shareddomain.NewExtensionID(),
		DeviceURIs: devices,
	}
}

func (q *queueHarness) offer(t *testing.T, agents ...ports.OfferedAgent) ports.QueueOffer {
	t.Helper()
	o := ports.QueueOffer{
		OfferID: ports.NewOfferID(), Entry: q.entry, TenantID: q.tenant, CallID: q.call.ID,
		Agents: agents, RingSeconds: 15, CallerID: "Sales: +1555000111",
	}
	require.NoError(t, q.svc.Offer(context.Background(), o))
	return o
}

// leg is the originate request of offer leg n.
func (q *queueHarness) leg(t *testing.T, o ports.QueueOffer, n int) ports.OriginateRequest {
	t.Helper()
	id := fmt.Sprintf("acdo-%s-%d", o.OfferID, n)
	for _, req := range q.mediaGW.originated() {
		if req.ChannelID == id {
			return req
		}
	}
	t.Fatalf("no leg %s originated", id)
	return ports.OriginateRequest{}
}

func (q *queueHarness) answerLeg(t *testing.T, leg ports.OriginateRequest) {
	t.Helper()
	require.NoError(t, q.svc.ParticipantAnswered(context.Background(), q.tenant.String(), q.call.ID.String(),
		leg.Variables["ATSA_PARTICIPANT_ID"], leg.ChannelID))
}

func (q *queueHarness) legLeft(t *testing.T, leg ports.OriginateRequest) {
	t.Helper()
	require.NoError(t, q.svc.ParticipantLeft(context.Background(), q.tenant.String(), q.call.ID.String(),
		leg.Variables["ATSA_PARTICIPANT_ID"]))
}

func (q *queueHarness) callerLeft(t *testing.T) {
	t.Helper()
	require.NoError(t, q.svc.ParticipantLeft(context.Background(), q.tenant.String(), q.call.ID.String(),
		q.callerID))
}

// mainBridge is the call's main bridge: the caller was joined to it when
// the flow answered.
func (q *queueHarness) mainBridge(t *testing.T) ports.BridgeID {
	t.Helper()
	q.mediaGW.mu.Lock()
	defer q.mediaGW.mu.Unlock()
	for _, a := range q.mediaGW.addedToBridge {
		if a.channelRef == callerChan && !strings.HasPrefix(string(a.bridgeID), "atsa-q-") {
			return a.bridgeID
		}
	}
	t.Fatal("caller was never in the main bridge")
	return ""
}

func eventually(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	require.Eventually(t, cond, 2*time.Second, 5*time.Millisecond, msg)
}

// --- Hold ------------------------------------------------------------------------

// LLD-01 §23.1 test "caller answered by a queue decision → Hold": the
// caller leaves the main bridge for atsa-q-<entry> with MOH, and the call
// is not ended.
func TestQueue_GotoQueueHoldsTheCallerOnMusic(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{MOHClass: "default"}, true)
	m := q.mainBridge(t)

	inOrder(t, q.mediaGW.opLog(),
		"create-bridge "+q.qBridge+" holding",
		fmt.Sprintf("remove %s %s", m, callerChan),
		"add "+q.qBridge+" "+callerChan,
		"moh-on "+q.qBridge+" default",
	)
	assert.Equal(t, domain.CallPresenting, q.callStore.get(q.call.ID).State, "a waiting caller keeps the call")
	assert.False(t, q.mediaGW.released(callerChan))
}

// A flow that routes straight to the queue without answering: Hold
// answers the caller first, and it is never put into the main bridge.
func TestQueue_HoldAnswersAnUnansweredCaller(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, false)

	inOrder(t, q.mediaGW.opLog(),
		"answer "+callerChan,
		"create-bridge "+q.qBridge+" holding",
		"add "+q.qBridge+" "+callerChan,
		"moh-on "+q.qBridge+" ",
	)
	for _, op := range q.mediaGW.opLog() {
		assert.False(t, strings.HasPrefix(op, "remove "), "an unbridged caller is not removed from anything: %s", op)
	}
	caller := q.callStore.get(q.call.ID).Participants[0]
	assert.Equal(t, domain.ParticipantConnected, caller.State)
}

// The join prompt plays on the caller's channel first; MOH starts when it
// finishes (design D4: play on the channel, never on the holding bridge).
func TestQueue_JoinPromptThenMusic(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{JoinPrompt: "sound:queue-welcome"}, true)

	assert.True(t, q.mediaGW.hasOp("play "+callerChan+" sound:queue-welcome"))
	assert.False(t, q.mediaGW.hasOp("moh-on "+q.qBridge+" "), "no music over the join prompt")

	require.NoError(t, q.svc.IVRPlaybackFinished(context.Background(), callerChan, "pb-other"))
	assert.False(t, q.mediaGW.hasOp("moh-on "+q.qBridge+" "), "another playback's finish starts nothing")

	require.NoError(t, q.svc.IVRPlaybackFinished(context.Background(), callerChan, "pb-1"))
	inOrder(t, q.mediaGW.opLog(), "play "+callerChan+" sound:queue-welcome", "moh-on "+q.qBridge+" ")
}

// The join prompt's finish may overtake the play response; MOH still starts.
func TestQueue_JoinPromptFinishOvertakingThePlayStartsMusic(t *testing.T) {
	join := ports.IVRQueueJoin{EntryID: ports.NewQueueEntryID(), JoinPrompt: "sound:queue-welcome"}
	outcome := &fakeQueueOutcome{}
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(&queueFlow{join: join, answer: true})})
	h.svc.SetQueueOutcome(outcome)
	h.mediaGW.onPlayback = func(id string) { _ = h.svc.IVRPlaybackFinished(context.Background(), callerChan, id) }
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	assert.True(t, h.mediaGW.hasOp("moh-on atsa-q-"+join.EntryID.String()+" "))
}

// A join prompt that never reports finished still gives way to MOH.
func TestQueue_LostJoinPromptFinishStillStartsMusic(t *testing.T) {
	join := ports.IVRQueueJoin{EntryID: ports.NewQueueEntryID(), JoinPrompt: "sound:queue-welcome"}
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(&queueFlow{join: join, answer: true})})
	h.svc.SetQueueOutcome(&fakeQueueOutcome{})
	h.svc.SetIVRPromptBound(30 * time.Millisecond)
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	eventually(t, func() bool { return h.mediaGW.hasOp("moh-on atsa-q-" + join.EntryID.String() + " ") },
		"MOH starts at the prompt bound")
}

// LLD-01 §23.1 item 9: MOH failing at Hold leaves the caller held,
// degraded and logged; the call goes on.
func TestQueue_MusicFailureDoesNotEndTheCall(t *testing.T) {
	join := ports.IVRQueueJoin{EntryID: ports.NewQueueEntryID()}
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(&queueFlow{join: join, answer: true})})
	outcome := &fakeQueueOutcome{}
	h.svc.SetQueueOutcome(outcome)
	h.mediaGW.failStartMOH = errors.New("moh class missing")
	arriveTestCall(t, h, shareddomain.NewTenantID().String())

	assert.True(t, h.mediaGW.hasOp("add atsa-q-"+join.EntryID.String()+" "+callerChan))
	assert.False(t, h.mediaGW.released(callerChan))
	assert.Empty(t, outcome.lefts())
}

// The holding bridge cannot be made: the caller is not left in silence;
// the call ends with a stated reason and pbx-core is told the caller left.
func TestQueue_HoldingBridgeFailureEndsTheCallAndReportsCallerLeft(t *testing.T) {
	join := ports.IVRQueueJoin{EntryID: ports.NewQueueEntryID()}
	h := arrivedHarness(&fakeInboundRouter{decision: flowDecision(&queueFlow{join: join, answer: true})})
	outcome := &fakeQueueOutcome{}
	h.svc.SetQueueOutcome(outcome)
	h.mediaGW.failCreateBridgeWithID = errors.New("engine down")
	tenant := shareddomain.NewTenantID()
	require.NoError(t, h.svc.CallArrived(context.Background(), tenant.String(), "e_caller", "", "2000", "+1555000111", callerChan))

	call := lastSavedCall(t, h)
	assert.Equal(t, domain.CallTerminated, call.State)
	assert.Equal(t, "queue_unavailable", call.TerminationReason)
	eventually(t, func() bool { return slices.Contains(outcome.lefts(), join.EntryID) }, "pbx-core abandons the entry")
}

func TestQueue_HoldRefusals(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	ctx := context.Background()

	t.Run("a second entry for the call", func(t *testing.T) {
		err := q.svc.Hold(ctx, ports.NewQueueEntryID(), q.call.ID, ports.QueueHold{TenantID: q.tenant})
		require.ErrorIs(t, err, ports.ErrAlreadyQueued)
	})
	t.Run("an unknown call", func(t *testing.T) {
		err := q.svc.Hold(ctx, ports.NewQueueEntryID(), shareddomain.NewCallID(), ports.QueueHold{TenantID: q.tenant})
		require.ErrorIs(t, err, ports.ErrCallGone)
	})
	// LLD-01 §23.1 test "tenant B entry id in a tenant A call → refused".
	t.Run("another tenant's call", func(t *testing.T) {
		other := queuedCaller(t, ports.IVRQueueJoin{}, false)
		err := q.svc.Hold(ctx, ports.NewQueueEntryID(), other.call.ID, ports.QueueHold{TenantID: q.tenant})
		require.ErrorIs(t, err, ports.ErrCallGone)
	})
}

// --- Offer ---------------------------------------------------------------------

func TestQueue_OfferRingsEveryDeviceWithExplicitIDs(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	a1, a2 := q.agent("PJSIP/1001"), q.agent("PJSIP/1002", "PJSIP/1002-desk")
	o := q.offer(t, a1, a2)

	legs := []ports.OriginateRequest{q.leg(t, o, 0), q.leg(t, o, 1), q.leg(t, o, 2)}
	assert.Equal(t, []string{"PJSIP/1001", "PJSIP/1002", "PJSIP/1002-desk"},
		[]string{legs[0].EndpointURI, legs[1].EndpointURI, legs[2].EndpointURI})
	for _, leg := range legs {
		assert.Equal(t, 15, leg.TimeoutSeconds)
		assert.Equal(t, "Sales: +1555000111", leg.CallerID)
		assert.Equal(t, q.entry.String(), leg.Variables["ATSA_QUEUE_ENTRY"])
		assert.Equal(t, o.OfferID.String(), leg.Variables["ATSA_QUEUE_OFFER"])
		assert.Equal(t, q.call.ID.String(), leg.Variables["ATSA_CALL_ID"])
		assert.Equal(t, q.tenant.String(), leg.Variables["ATSA_TENANT_ID"])
	}

	// Each device is an AGENT participant attributed to its agent (D-87).
	call := q.callStore.get(q.call.ID)
	var agents []*domain.CallParticipant
	for _, p := range call.Participants {
		if p.Role == domain.RoleAgent {
			agents = append(agents, p)
		}
	}
	require.Len(t, agents, 3)
	assert.Equal(t, a1.PrincipalID, *agents[0].PrincipalID)
	assert.Equal(t, a1.ExtensionID, *agents[0].ExtensionID)
	assert.Equal(t, a2.PrincipalID, *agents[2].PrincipalID)
	assert.Equal(t, legs[0].Variables["ATSA_PARTICIPANT_ID"], agents[0].ID.String())
}

func TestQueue_OfferIsIdempotent(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	o := q.offer(t, q.agent("PJSIP/1001"))
	require.NoError(t, q.svc.Offer(context.Background(), o))
	assert.Len(t, q.mediaGW.originated(), 1, "one leg per device")
}

// SPIKE-Q3: the engine refuses a reused id with 409; the offer is
// already out, so it is not an error.
func TestQueue_OfferTreatsAnExistingLegAsOffered(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	id := ports.NewOfferID()
	q.mediaGW.mu.Lock()
	q.mediaGW.originateWithIDErr = map[string]error{
		fmt.Sprintf("acdo-%s-0", id): fmt.Errorf("acl: %w", ports.ErrOfferExists),
	}
	q.mediaGW.mu.Unlock()
	err := q.svc.Offer(context.Background(), ports.QueueOffer{
		OfferID: id, Entry: q.entry, TenantID: q.tenant, CallID: q.call.ID,
		Agents: []ports.OfferedAgent{q.agent("PJSIP/1001")}, RingSeconds: 15,
	})
	require.NoError(t, err)
	assert.Empty(t, q.outcome.misses())
}

func TestQueue_OfferRefusals(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	ctx := context.Background()
	base := ports.QueueOffer{Entry: q.entry, TenantID: q.tenant, CallID: q.call.ID,
		Agents: []ports.OfferedAgent{q.agent("PJSIP/1001")}, RingSeconds: 15}

	t.Run("another entry", func(t *testing.T) {
		o := base
		o.OfferID, o.Entry = ports.NewOfferID(), ports.NewQueueEntryID()
		require.ErrorIs(t, q.svc.Offer(ctx, o), ports.ErrCallGone)
	})
	t.Run("another tenant", func(t *testing.T) {
		o := base
		o.OfferID, o.TenantID = ports.NewOfferID(), shareddomain.NewTenantID()
		require.ErrorIs(t, q.svc.Offer(ctx, o), ports.ErrCallGone)
	})
	t.Run("an unknown call", func(t *testing.T) {
		o := base
		o.OfferID, o.CallID = ports.NewOfferID(), shareddomain.NewCallID()
		require.ErrorIs(t, q.svc.Offer(ctx, o), ports.ErrCallGone)
	})
	assert.Empty(t, q.mediaGW.originated())
}

// Every device failing is an engine failure pbx-core retries; a retry
// with the same id rings again.
func TestQueue_OfferWithNoLegPlacedFailsAndCanBeRetried(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	id := ports.NewOfferID()
	o := ports.QueueOffer{OfferID: id, Entry: q.entry, TenantID: q.tenant, CallID: q.call.ID,
		Agents: []ports.OfferedAgent{q.agent("PJSIP/1001")}, RingSeconds: 15}
	q.mediaGW.mu.Lock()
	q.mediaGW.originateWithIDErr = map[string]error{fmt.Sprintf("acdo-%s-0", id): errors.New("engine down")}
	q.mediaGW.mu.Unlock()

	require.ErrorIs(t, q.svc.Offer(context.Background(), o), ports.ErrEngineUnavailable)
	assert.Equal(t, domain.CallPresenting, q.callStore.get(q.call.ID).State, "the caller keeps waiting")

	q.mediaGW.mu.Lock()
	q.mediaGW.originateWithIDErr = nil
	q.mediaGW.mu.Unlock()
	require.NoError(t, q.svc.Offer(context.Background(), o))
	assert.Len(t, q.mediaGW.originated(), 1)
}

// --- first answer, Connect -----------------------------------------------------

// LLD-01 §23.1 test "ring-all offer of two agents, first answers":
// Answered once; caller and agent in the main bridge; the other leg
// stopped with no missed call; the holding bridge destroyed.
func TestQueue_FirstAnswerConnectsAndStopsTheSiblings(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	m := q.mainBridge(t)
	a1, a2 := q.agent("PJSIP/1001"), q.agent("PJSIP/1002")
	o := q.offer(t, a1, a2)
	winner, sibling := q.leg(t, o, 0), q.leg(t, o, 1)

	q.answerLeg(t, winner)

	assert.Equal(t, 1, q.outcome.answers())
	inOrder(t, q.mediaGW.opLog(),
		"moh-off "+q.qBridge,
		"remove "+q.qBridge+" "+callerChan,
		fmt.Sprintf("add %s %s", m, callerChan),
		fmt.Sprintf("add %s %s", m, winner.ChannelID),
		"destroy-bridge "+q.qBridge,
	)
	assert.True(t, q.mediaGW.hasOp("hangup "+sibling.ChannelID), "the sibling stops (answered elsewhere)")
	assert.False(t, q.mediaGW.hasOp("hangup "+winner.ChannelID))
	assert.Equal(t, domain.CallActive, q.callStore.get(q.call.ID).State)

	// The sibling's leg ending is not a missed call, and does not end the call.
	q.legLeft(t, sibling)
	q.answerLeg(t, sibling) // a late answer from the stopped leg changes nothing
	assert.Equal(t, 1, q.outcome.answers())
	time.Sleep(20 * time.Millisecond)
	assert.Empty(t, q.outcome.misses())
	assert.Equal(t, domain.CallActive, q.callStore.get(q.call.ID).State)

	// pbx-core's own Connect for the connected agent is a no-op.
	require.NoError(t, q.svc.Connect(context.Background(), o.OfferID, a1.PrincipalID))
	require.ErrorIs(t, q.svc.Connect(context.Background(), o.OfferID, a2.PrincipalID), ports.ErrOfferGone)
}

// LLD-01 §23.1 test "Answered returns Reject / times out": the agent leg
// is hung up and the caller stays on MOH.
func TestQueue_RejectedOrLateAnswerHangsUpTheAgentLeg(t *testing.T) {
	cases := map[string]func(*queueHarness){
		"reject": func(q *queueHarness) { q.outcome.verdict = ports.ConnectVerdictReject },
		"error":  func(q *queueHarness) { q.outcome.err = errors.New("db down") },
		"timeout": func(q *queueHarness) {
			q.outcome.delay = time.Second
			q.svc.SetQueueAnsweredDeadline(30 * time.Millisecond)
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			q := queuedCaller(t, ports.IVRQueueJoin{}, true)
			setup(q)
			o := q.offer(t, q.agent("PJSIP/1001"))
			leg := q.leg(t, o, 0)

			q.answerLeg(t, leg)

			assert.True(t, q.mediaGW.hasOp("hangup "+leg.ChannelID))
			assert.False(t, q.mediaGW.hasOp("moh-off "+q.qBridge), "the caller stays on music")
			assert.False(t, q.mediaGW.hasOp("destroy-bridge "+q.qBridge))
			q.legLeft(t, leg)
			time.Sleep(20 * time.Millisecond)
			assert.Empty(t, q.outcome.misses(), "a rejected answer is not a missed call")
			assert.Equal(t, domain.CallPresenting, q.callStore.get(q.call.ID).State, "the caller keeps waiting")
		})
	}
}

// The deadline is 2 s by default (design D4).
func TestQueue_AnsweredDeadlineIsTwoSeconds(t *testing.T) {
	assert.Equal(t, 2*time.Second, ports.QueueAnsweredDeadline)
}

func TestQueue_ConnectRefusals(t *testing.T) {
	ctx := context.Background()
	t.Run("an unknown offer", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		require.ErrorIs(t, q.svc.Connect(ctx, ports.NewOfferID(), shareddomain.NewPrincipalID()), ports.ErrOfferGone)
	})
	t.Run("a cancelled offer", func(t *testing.T) {
		q := queuedCaller(t, ports.IVRQueueJoin{}, true)
		a := q.agent("PJSIP/1001")
		o := q.offer(t, a)
		require.NoError(t, q.svc.Cancel(ctx, o.OfferID, "timeout"))
		require.ErrorIs(t, q.svc.Connect(ctx, o.OfferID, a.PrincipalID), ports.ErrOfferGone)
	})
}

// Connect names an agent whose leg must have answered.
func TestQueue_ConnectRefusesAnUnansweredLeg(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	q.outcome.verdict = ports.ConnectVerdictReject
	a := q.agent("PJSIP/1001")
	o := q.offer(t, a)
	require.ErrorIs(t, q.svc.Connect(context.Background(), o.OfferID, a.PrincipalID), ports.ErrOfferGone,
		"an agent whose leg has not answered cannot be connected")
}

// --- misses, cancel, caller leaving, agent leaving ----------------------------

// LLD-01 §23.1 test "agent no answer": Missed(no_answer); the caller is
// still queued.
func TestQueue_UnansweredLegIsAMissAndTheCallerKeepsWaiting(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	a := q.agent("PJSIP/1001")
	o := q.offer(t, a)

	q.legLeft(t, q.leg(t, o, 0))

	eventually(t, func() bool { return len(q.outcome.misses()) == 1 }, "pbx-core hears of the miss")
	assert.Equal(t, missedCall{o.OfferID, a.PrincipalID, ports.QueueMissedNoAnswer}, q.outcome.misses()[0])
	assert.Equal(t, domain.CallPresenting, q.callStore.get(q.call.ID).State)
	assert.False(t, q.mediaGW.released(callerChan))
	assert.False(t, q.mediaGW.hasOp("destroy-bridge "+q.qBridge))

	// The caller can be offered again.
	o2 := q.offer(t, a)
	assert.Equal(t, "PJSIP/1001", q.leg(t, o2, 0).EndpointURI)
}

// An agent with two devices misses once, when the last device stops.
func TestQueue_AnAgentMissesOnceForAllDevices(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	o := q.offer(t, q.agent("PJSIP/1001", "PJSIP/1001-desk"))

	q.legLeft(t, q.leg(t, o, 0))
	time.Sleep(20 * time.Millisecond)
	assert.Empty(t, q.outcome.misses())
	q.legLeft(t, q.leg(t, o, 1))
	eventually(t, func() bool { return len(q.outcome.misses()) == 1 }, "one miss for the agent")
}

func TestQueue_CancelStopsTheLegsWithoutAMiss(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	o := q.offer(t, q.agent("PJSIP/1001"), q.agent("PJSIP/1002"))

	require.NoError(t, q.svc.Cancel(context.Background(), o.OfferID, "agent_logged_out"))
	require.NoError(t, q.svc.Cancel(context.Background(), o.OfferID, "agent_logged_out"), "idempotent")
	require.NoError(t, q.svc.Cancel(context.Background(), ports.NewOfferID(), "x"), "an unknown offer is a no-op")

	l0, l1 := q.leg(t, o, 0), q.leg(t, o, 1)
	assert.True(t, q.mediaGW.hasOp("hangup "+l0.ChannelID))
	assert.True(t, q.mediaGW.hasOp("hangup "+l1.ChannelID))
	q.legLeft(t, l0)
	q.legLeft(t, l1)
	q.answerLeg(t, l0) // an answer racing the cancel is hung up
	time.Sleep(20 * time.Millisecond)
	assert.Empty(t, q.outcome.misses())
	assert.Zero(t, q.outcome.answers(), "a cancelled offer is never put to pbx-core")
	assert.Equal(t, domain.CallPresenting, q.callStore.get(q.call.ID).State)
}

// LLD-01 §23.1 test "caller hangs up while offered": CallerLeft; agent
// legs cancelled; the holding bridge destroyed.
func TestQueue_CallerHangingUpWhileOfferedIsReportedAndCancelsTheLegs(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	o := q.offer(t, q.agent("PJSIP/1001"))
	leg := q.leg(t, o, 0)

	q.callerLeft(t)

	eventually(t, func() bool { return slices.Contains(q.outcome.lefts(), q.entry) }, "CallerLeft")
	assert.True(t, q.mediaGW.hasOp("hangup "+leg.ChannelID))
	assert.True(t, q.mediaGW.hasOp("destroy-bridge "+q.qBridge))
	assert.Equal(t, domain.CallTerminated, q.callStore.get(q.call.ID).State)
	time.Sleep(20 * time.Millisecond)
	assert.Empty(t, q.outcome.misses(), "the agent did not miss a call the caller abandoned")
	assert.Len(t, q.outcome.lefts(), 1)
}

func TestQueue_ConnectAfterTheCallerLeftIsCallGone(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	a := q.agent("PJSIP/1001")
	o := q.offer(t, a)
	q.callerLeft(t)
	require.ErrorIs(t, q.svc.Connect(context.Background(), o.OfferID, a.PrincipalID), ports.ErrCallGone)
}

func TestQueue_AgentLeavingAfterConnectEndsTheEntry(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	o := q.offer(t, q.agent("PJSIP/1001"))
	leg := q.leg(t, o, 0)
	q.answerLeg(t, leg)

	q.legLeft(t, leg)

	eventually(t, func() bool { return len(q.outcome.ends()) == 1 }, "Ended")
	assert.Equal(t, endedCall{q.entry, ports.QueueEndedAgentLeft}, q.outcome.ends()[0])
	assert.Equal(t, domain.CallTerminated, q.callStore.get(q.call.ID).State)
	assert.True(t, q.mediaGW.released(callerChan))
	assert.Empty(t, q.outcome.lefts())
}

func TestQueue_CallerLeavingAfterConnectEndsTheEntry(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	o := q.offer(t, q.agent("PJSIP/1001"))
	q.answerLeg(t, q.leg(t, o, 0))

	q.callerLeft(t)

	eventually(t, func() bool { return len(q.outcome.ends()) == 1 }, "Ended")
	assert.Equal(t, endedCall{q.entry, ports.QueueEndedCallerLeft}, q.outcome.ends()[0])
	assert.Empty(t, q.outcome.lefts())
}

// An API hang-up of a queued call abandons the entry.
func TestQueue_HangupOfAQueuedCallReportsCallerLeft(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	o := q.offer(t, q.agent("PJSIP/1001"))
	require.NoError(t, q.svc.HangupCall(context.Background(), q.call.ID, "admin"))

	eventually(t, func() bool { return slices.Contains(q.outcome.lefts(), q.entry) }, "CallerLeft")
	assert.True(t, q.mediaGW.hasOp("hangup "+q.leg(t, o, 0).ChannelID))
	assert.True(t, q.mediaGW.hasOp("destroy-bridge "+q.qBridge))
}

// --- LiveCalls -------------------------------------------------------------------

func TestQueue_LiveCallsListsEntriesOffersAndExtensions(t *testing.T) {
	q := queuedCaller(t, ports.IVRQueueJoin{}, true)
	a := q.agent("PJSIP/1001")
	o := q.offer(t, a)

	live, err := q.svc.List(context.Background(), q.tenant)
	require.NoError(t, err)
	require.Len(t, live, 1)
	assert.Equal(t, q.call.ID, live[0].CallID)
	require.NotNil(t, live[0].QueueEntry)
	assert.Equal(t, q.entry, *live[0].QueueEntry)

	var leg *ports.LiveParticipant
	for i, p := range live[0].Participants {
		if p.Role == domain.RoleAgent {
			leg = &live[0].Participants[i]
		}
	}
	require.NotNil(t, leg)
	require.NotNil(t, leg.QueueOffer)
	assert.Equal(t, o.OfferID, *leg.QueueOffer)
	assert.Equal(t, a.ExtensionID, *leg.ExtensionID)
	assert.Equal(t, a.PrincipalID, *leg.PrincipalID)

	// INV-10: another tenant sees nothing.
	other, err := q.svc.List(context.Background(), shareddomain.NewTenantID())
	require.NoError(t, err)
	assert.Empty(t, other)

	// A leg that left is not listed.
	q.legLeft(t, q.leg(t, o, 0))
	live, err = q.svc.List(context.Background(), q.tenant)
	require.NoError(t, err)
	for _, p := range live[0].Participants {
		assert.NotEqual(t, domain.RoleAgent, p.Role)
	}
}

// The ports compile against the service (the composition root wires it
// as pbx-core's QueueMedia and LiveCalls).
var (
	_ ports.QueueMedia = (*application.Service)(nil)
	_ ports.LiveCalls  = (*application.Service)(nil)
)
