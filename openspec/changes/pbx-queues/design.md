# Design: queues, agents and the `queue` destination

Context: LLD-03 §3.1.1, §3.3–§3.3.2, §3.3.4–§3.3.5 and §3.3.6; LLD-01
§23.1; HLD-21 §3; D-87, D-91, D-99, D-100. Read those first. This file
records only what the change decides on top of the LLD, and where it
departs from it. A departure is marked **Departure** with its reason.
Open owner questions OQ-1 to OQ-4 are in `proposal.md`. Sections that
depend on one name it.

## D1. Agents: the LLD-03 §3.1.1 state machine, console-only in this change

`NextAgentState(cur, ev, policy, now)` in `pbx/domain` is pure and
implements every row of LLD-03 §3.1.1 item 4 except the dialler rows
(`ClaimLongestReady`, `Leg*`, `CampaignStopped`, `ReservationReleased`,
`CallbackAborted`). The dialler rows come with `dialer-agent-session`,
and the `AgentStates` port keeps those names. Refused pairs return
`ErrIllegalTransition`.

- **Login extension.** The agent's owned extension (D-87
  `ExtensionAssignment`). With more than one, the request names one, or it
  is refused "Choose which of your extensions to use". The extension must
  have a registered device (the observed registration status, as the
  extensions screen shows it). Hot-desk (`EffectiveDevices`) is out of
  scope (OQ-1).
- **Triggers in this change:**
  - console RPCs;
  - the system events `OfferAnswered`, `OfferMissed`, `OfferCancelled`,
    `ReservationExpired`, `WorkEnded`, `WrapUpExpired` and
    `DeviceUnregistered`;
  - the extension being deleted, or the membership being removed from the
    agent's last queue.

  `DndOn` waits for `pbx-extension-routing`. `MembershipDisabled` waits
  for the identity hook (OPEN-DECISIONS §4). Until then a disabled member
  cannot log in (`PermissionDenied`), and an agent who is already logged
  in is logged out by the sweeper when the membership is no longer
  `Active`.
- **Phone codes** `*45`/`*46`: out of scope (they need the §3.13 feature
  code table).
- **Sweeper** (`AgentService.Sweep`, every 5 s, any instance). It:
  - returns a reservation past `reserved_until` to `Ready`, and returns its
    entry to `waiting`;
  - expires wrap-up;
  - applies `offline_grace_seconds` (60 s) to a `Ready` agent with no
    registered device.

  It reads candidate ids across tenants through a flag-guarded system read
  in the 0016 pattern (D-101), then acts per tenant under RLS.
- **Seeding.** The tenant's five reason codes (`BREAK`, `LUNCH`,
  `MEETING`, `TRAINING`, `ADMIN`) and its `tenant_agent_settings` row are
  created the first time the tenant adds a queue member, in that
  transaction. They are not inserted for every existing tenant by the
  migration.

## D2. Reservation is the one way out of `Ready`

This uses the LLD-03 §3.1.1 reservation SQL unchanged:
`UPDATE … WHERE state = 'Ready' AND pending_state IS NULL RETURNING
version`. Zero rows means another offer has the agent, and the
dispatcher tries the next candidate. No `FOR UPDATE` is taken across
dispatchers. The `agents_reserved` index serves the sweeper. Every
transaction that moves an agent into `Ready` sends `pg_notify('acd_wake',
tenant||':'||queue)` for each member queue. The payload carries ids only.

## D3. Queues, members and the destination kind

The `queues` table holds the LLD-03 DDL columns for the R1.0 scope only:

- **Kept:** `number`, `name`, `strategy`, `rr_last_position`, `weight`,
  `ring_seconds`, `retry_seconds`, `ring_in_use`,
  `autopause_after_missed`, `wrapup_seconds`, `max_wait_seconds`,
  `max_waiting`, `join_when`, `leave_when`, `leave_grace_seconds`,
  `overflow_destination`, `no_agents_destination`, `full_destination`,
  `join_prompt`, `announce_mode`, `announce_first_seconds`,
  `announce_every_seconds`, `periodic_prompt`, `periodic_every_seconds`,
  `agent_announce_prompt`, `sl_threshold_seconds`,
  `short_abandon_seconds` (stored for reporting) and `enabled`.
- **Not created yet**, each added by the change that uses it:
  - the `callback_*` columns (`pbx-queue-callback`);
  - `moh_class_id` (`pbx-moh-classes`);
  - `monitoring_allowed` (`pbx-supervision`);
  - `recording_policy` (the recording change).

  **Departure** from the LLD DDL: a column with no behaviour behind it is
  not shipped.

`queue_members` matches the LLD. `queue_supervisors` is deferred to
`pbx-supervision`.

**Departure: the queue number.** It is stored and unique per tenant, but
not dialled internally until the numbering plan (§3.5.5) and feature codes
exist. It is shown in the console only.

**Destination kind.** At start-up the application calls
`DestinationRegistry.Enable(FlowDestQueue)`. The ref is the JSON
`{"queue_id": "<uuid>", "priority": 0-9}` carried in the string
`FlowDestination.Ref`. The registry's `Check` parses it and refuses a bad
UUID or a priority outside 0–9 as `ErrDestinationRefInvalid`. The
`GraphValidator` refuses a queue that is missing, disabled or belongs to
another tenant. Another tenant's queue reads as "not found" under RLS,
naming the node. The D-91 D7 delete guard gains a `queue` case:
`DeleteQueue` locks the row `FOR UPDATE`, then refuses while any active
revision has a `goto queue` naming it, listing the flows. It also refuses
while the queue has a non-terminal entry ("3 callers are waiting").
Publish locks the queues it references `FOR KEY SHARE`, as it does for
extensions.

**Overflow targets.** A queue's three destinations are D-91 destinations,
validated with the same registry and the same per-aggregate checks as a
flow's `goto`. Accepted kinds: `extension`, `flow`, `external`, `hangup`
and `queue`. Saving refuses a queue that overflows to itself, and an
overflow chain across queues that cycles or is deeper than 5
(`FailedPrecondition` "A queue can't overflow to itself" / "These queues
overflow into each other").

## D4. Queue media in telephony (OQ-2 option (a))

Telephony owns two new ports in `telephony/ports`, named as in LLD-01
§23.1, and implements only the operations this change needs.

```go
type QueueMedia interface { // implemented by telephony, called by pbx
    Hold(ctx, entry QueueEntryID, call CallID, hold QueueHold) error // join prompt, then MOH; ErrAlreadyQueued, ErrCallGone
    Announce(ctx, entry QueueEntryID, prompts []string) error        // MOH off, play, MOH on; never fails the caller
    Offer(ctx, o QueueOffer) error                                   // explicit channel ids acdo-<offer>-<n>; idempotent
    Cancel(ctx, offer OfferID, reason string) error                  // idempotent
    Connect(ctx, offer OfferID, agent PrincipalID) error             // caller and agent into the call's main bridge; ErrCallGone, ErrOfferGone
    Leave(ctx, entry QueueEntryID, next IVRResolution) error         // overflow
    Refuse(ctx, entry QueueEntryID, reason string) error             // full queue with no destination: 486 before answer, busy then hang-up after
}
type QueueOutcome interface { // implemented by pbx
    Answered(ctx, offer OfferID, agent PrincipalID) (ConnectVerdict, error) // synchronous, 2 s deadline
    Missed(ctx, offer OfferID, agent PrincipalID, cause string) error
    Ended(ctx, entry QueueEntryID, reason string) error
    CallerLeft(ctx, entry QueueEntryID) error
}
type LiveCalls interface { List(ctx, tenant TenantID) ([]LiveCall, error) } // entry/offer ids and extension ids in live calls
```

`Prompt`, `DialCallback`, `CallbackConnected` and `DtmfPressed` are
`pbx-queue-callback`'s. These are the departures from LLD-01 §23.1, all
because `telephony-call-control` items 1–2 are not built:

1. **Entering a queue.** The IVR session already asks pbx to resolve a
   `goto` target (`IVRFlow.Resolve`). `IVRResolution` gains a fourth
   branch, `Queue *IVRQueueJoin{EntryID, JoinPrompt, MOHClass}`. pbx's
   `Resolve` for kind `queue` calls `QueueService.Join` (D5) and returns
   either that branch, or the resolution of the queue's no-agents or full
   destination when the join is refused, or `Refused: "queue_full"`. The
   session then runs `Hold`. No `InboundRouter.Continue` is needed.
2. **Overflow.** pbx resolves the overflow destination itself, through the
   same resolver the IVR adapter uses, and passes the resolution to
   `Leave`. Telephony removes the caller from the holding bridge and
   continues exactly as the IVR session does for that resolution: ring a
   destination, enter a flow (pinned), or hang up with the reason. The
   loop guard is the entry's `routing_hops` (D5).
3. **Caller Participant state.** The caller keeps its existing state while
   queued. No `OnHold(queue)` state or `hold_origin` column is added. The
   call's end rule already keeps a call that has an answered caller.
   `telephony-call-control` moves this onto its model later.
4. **Agent legs.** Each offered device becomes a Participant of the call
   (role `AGENT`, D-87 attribution) originated with the explicit id
   `acdo-<offer>-<n>` and the channel variables `ATSA_QUEUE_ENTRY` and
   `ATSA_QUEUE_OFFER`. `Connect` moves the caller from the holding bridge
   `atsa-q-<entry>` into the call's existing main bridge with the agent.
   The main bridge is never replaced (D-99). The sibling legs are deleted
   with cause 26 ("answered elsewhere"; SPIKE-CC-4 has not run, so this
   falls back to `normal`).
5. **`MediaGateway`** gains `StartBridgeMOH(bridge, class)`,
   `StopBridgeMOH(bridge)` and `OriginateWithID`.

**Spike fallbacks.**

| Spike | If it fails |
|---|---|
| SPIKE-Q2: the announcement gap is over 300 ms, or DTMF is not seen during MOH | Announcements still ship. The gap is recorded as a known limitation in `docs/uat/queues.md`. DTMF is not used in this change |
| SPIKE-Q3: a reused channel id does not return 409 | Before an offer is retried after a restart, `Offer` first checks for live channels with the offer's id prefix (`LiveCalls`) |

## D5. Join, dispatch, outcome: LLD-03 §3.3.1 with three narrowings

- **Join**, one transaction. It:
  - evaluates `JoinAllowed` (full, then join-empty, LLD-03 §3.3.2 order);
  - inserts a `waiting` entry with `routing_hops` (the D4 loop guard);
  - appends the `ENTERQUEUE` event and an outbox `pbx.queue_entry_joined`
    message through the shared outbox port;
  - sends `pg_notify('acd_wake', …)`.

  The partial unique index allows one live entry per call. A second join
  is treated as overflow. When `routing_hops ≥ 5` the join is refused and
  the call hangs up with `queue_loop`.
- **Dispatcher.** The LLD-03 §3.3.1 items 5–12 apply unchanged:
  - a session advisory lock on a dedicated connection, and every dispatch
    write on that connection (natural fencing);
  - `LISTEN acd_wake`, with a 1 s tick for timers;
  - the pure `PlanDispatch`;
  - the conditional reservation with TTL `ring_seconds + 10 s`;
  - entry `offered`, commit, then `QueueMedia.Offer`.

  A dispatcher manager in each instance tries every enabled queue's lock
  every 5 s, and runs one goroutine per lock it holds.
- **Eligibility.** The LLD-03 rules apply, with one substitution. The
  "busy or ringing presence" test (`ring_in_use = false`) reads
  telephony's `LiveCalls.List(tenant)` extension ids, because the presence
  hub (§3.8) is not built (OQ-1). `LiveCalls.List` is called once per plan
  and per tenant, not per candidate.
- **`Answered`.** One transaction under `SET LOCAL statement_timeout =
  '1500ms'`. It moves the entry `offered → connected` (`WHERE offer_id`),
  the agent `Reserved → Busy` (`WHERE reservation_id`), and the other
  ring-all agents through `OfferCancelled`. The result is `Connect`, or
  `Reject` when nothing matched.
- **Recovery** (FL-04 today: calls end on an app restart). When a
  dispatcher acquires a queue it reads `LiveCalls.List(tenant)`. Entries
  with no live call close as `abandoned` or `completed` with
  `end_reason = lost`. Their agents are released (`OfferCancelled`) or
  given `WorkEnded`. Offer legs with no `offered` entry are hung up.
  **Narrowing:** the "re-adopt" path (LLD-03 §3.3.1 E row 2) is not
  built, because FL-04 does not re-adopt.

## D6. Announcements and the end of the wait

The pure `DueAnnouncements` and `EstimateWait` follow the LLD-03 §3.3.1
announcement table exactly: first announcement at 15 s, then every 60 s,
10 s spacing, EWT from the last 20 completed entries in 60 min, unknown
below five samples or with nobody staffed, rounded to whole minutes,
"less than a minute" and "more than 30 minutes". AHT samples come from
`queue_entries` (`connected_at` to `ended_at`, plus the queue's
`wrapup_seconds`), not from `queue_events`.

Prompts are built from Asterisk core sounds and `number:` media
(`queue-thereare`, `queue-callswaiting`, `queue-holdtime`,
`queue-minutes`, `queue-less-than` and similar). A prompt name is never
shown to a user (AC-10.6). `periodic_prompt` and `join_prompt` are sound
names, as IVR prompts are today. A prompt library is a recorded IVR
follow-up.

The overflow order is LLD-03 §3.3.2: offer, full (join only), join-empty
(join only), max wait (an `offered` entry finishes its ring first), leave
empty after `leave_grace_seconds`, then announcements. The full refusal
with no `full_destination` is SIP 486 (Q.850 17) before answer. After
answer, which is the case for every flow-entered queue, it is 3 s of busy
tone and then hang-up with `queue_full`.

## D7. Queue event log

`queue_events` is the LLD-03 §3.3.5 table: partitioned by month, `GRANT
SELECT, INSERT` only, under RLS. Every agent transition and entry
transition appends one row in the same transaction. Partitions are
created two months ahead at start-up and daily by the sweeper. A
`DEFAULT` partition catches a missed month, so an insert never fails.
The 13-month retention drop and `ComputeQueueStats` are LLD-09's.

## D8. Snapshot, not stream

`GetQueueLive{queue_ids}` returns a `QueueSnapshot` that is a subset of
the LLD-03 §3.3.4 shape: `waiting`, `longest_wait_ms`, `agents_by_state`,
and `entries[{position, waited_ms, caller_number, status, priority}]`
and `agents[{name, state, reason_label, since, pending_state}]`. It is
built by a pure `BuildQueueSnapshot`. It has no `today` figures, and its
permission is `pbx.queue.read`. The console polls it every 5 s while the
Queues screen is open, and shows "updated N s ago". **Departure:** no
LiveHub, `StreamQueueLive` or `pbx_live` NOTIFY. Those are
`pbx-supervision`'s, which owns AC-16.3's 2 s freshness (R2 for the
workspace).

## D9. API and console

The RPCs on `PbxService`, with names, fields, permissions and refusal
texts from LLD-03 §3.1.1 item 7 and §3.3.1 item 7:

- `LoginAgent`, `LogoutAgent`, `SetAgentState`, `FinishWrapUp`,
  `GetMyAgent`;
- `ListReasonCodes`, `UpsertReasonCode`, `DisableReasonCode`,
  `UpdateAgentSettings`;
- `CreateQueue`, `UpdateQueue` (etag), `GetQueue`, `ListQueues`,
  `DeleteQueue`;
- `AddQueueMember`, `UpdateQueueMember`, `RemoveQueueMember`;
- `GetQueueLive`.

`SetQueueSupervisors` is deferred. Responses carry no engine identifier.
`Agent` carries `extension_number`, never an endpoint. Each RPC is
documented in `docs/API.md` and the OpenAPI.

In the console, the screens use only these RPCs (AC-10.7):

- **Agent** (`/agent`). Shown to members with an agent profile. It has a
  state picker with reasons, the pending badge "Not ready after this
  call", the wrap-up countdown with **Finish**, and the toast after an
  autopause.
- **Queues** (`/queues`). Shown with `pbx.queue.read`, and editable with
  `pbx.queue.write`. It has the list, the form with grouped settings and
  help text per strategy, members (add, order, penalty, enabled), reason
  codes, and the status panel (D8).
- **The flow destination picker** offers **Queue** with a queue chooser
  and a priority field.

Refusals show inside the open dialog (`console-review-fixes`). Every B
and R spec imports `test` from `./support/test` (axe, D-103).

## D10. Permissions

The actions and default roles:

| Action | Roles |
|---|---|
| `pbx.agent.self` | AGENT, SUPERVISOR |
| `pbx.queue.read` | SUPERVISOR |
| `pbx.queue.write`, `pbx.agent.manage` | TENANT_ADMIN, through its wildcard |

A TENANT_ADMIN may force an agent Not ready or logged out. That is
audited, with actor, target, from and to. SUPERVISOR force and scoping
come with `pbx-supervision`. This keeps a supervisor from gaining
tenant-wide force without the scoping the LLD requires. An agent's own
state change is not audited (D-65). Its history is in `queue_events`.

## Risks

- **Size.** This change has 30 tasks. The slices are vertical, and each
  gate leaves a releasable product.
- **The dispatcher lock across a connection pool.** The advisory lock
  needs a dedicated `pgx.Conn` per held queue, so connections scale with
  queues held. Up to 200 queues per tenant is acceptable for the pilot. A
  tenant-level lock is the fallback if the pool limit is reached, and is
  recorded at gate 3.7 if needed.
- **LISTEN connections.** One per instance, for `acd_wake`.
- **No presence hub.** `LiveCalls.List` is in memory. One instance owns
  each call today, so a multi-instance deployment would see only its own
  calls. This is recorded as a limitation until `pbx-presence`.
