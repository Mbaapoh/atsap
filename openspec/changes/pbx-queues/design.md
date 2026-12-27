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
   `StopBridgeMOH(bridge)` and `OriginateWithID`. Spike results (below)
   fix how they are used: `Announce` plays on the caller's **channel**
   (`POST /channels/{id}/play`), never on the holding bridge, and
   `OriginateWithID` maps HTTP 409 to `ErrOfferExists`, which `Offer`
   treats as "already offered".

**Spike fallbacks.**

| Spike | If it fails |
|---|---|
| SPIKE-Q2: the announcement gap is over 300 ms, or DTMF is not seen during MOH | Announcements still ship. The gap is recorded as a known limitation in `docs/uat/queues.md`. DTMF is not used in this change |
| SPIKE-Q3: a reused channel id does not return 409 | Before an offer is retried after a restart, `Offer` first checks for live channels with the offer's id prefix (`LiveCalls`) |

**Spike outcomes (details under "Spike results").** SPIKE-Q2 passed: the
gap is well under 300 ms and DTMF is seen in every state, so no fallback
row applies, but two rules are fixed (play on the channel, not the
bridge; stop bridge MOH before playing). SPIKE-Q3 passed: a reused id
returns 409, so the `LiveCalls` pre-check fallback is not needed. What
changed in this design: item 5 above (the `Announce` and `OriginateWithID` rules).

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

**Corrected during apply (task 3.2).** Start-up runs
`EnsureQueueEventPartitions` under a transaction-scoped advisory lock, so
instances starting together serialize; a failure is logged and the app
starts anyway (events land in `DEFAULT`). The daily re-run lands with the
3.4/3.5 sweeper. Agent rows: the domain's effect (`AGENT_LOGIN`,
`AGENT_LOGOUT`, `AGENT_PAUSE` with `reason_code`, `RINGNOANSWER` and
`RESERVATION_EXPIRED` with `offer_id`), plus `AGENT_WRAPUP` on entering
wrap-up and `AGENT_READY` on Ready from Not ready or wrap-up (the
wrap-up end AHT needs). Reserve, answer and a cancelled offer append
nothing for the agent: they are the entry's `OFFER`/`CONNECT`. Agent rows
name no queue. The `queue_entries_dispatch` index predicate is widened to
`OpenEntries`' (waiting, offered, connected).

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

- **Status panel name lookups (task 5.1 review).** `GetQueueLive` looks
  up each member's display name with one identity `GetPrincipal` call,
  outside the transaction, on every 5 s poll per open panel (N+1 on the
  identity port). Bounded today by queue membership size; add a batch
  principal lookup to the identity port before large queues or many
  supervisors (a follow-up outside this change's bounded context).

- **Dispatcher connections against `max_connections` (task 3.5).** Each
  held queue lock keeps one dedicated connection, outside the pool and
  uncapped; each instance also opens and closes a connection every 5 s
  per queue whose lock it does not hold. With many queues and several
  instances this grows as queues x instances. Acceptable at the current
  scale (200 queues per tenant at most, one or two instances); revisit
  with a shared lock connection or a per-instance cap before multi-tenant
  scale-out.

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

## Spike results

Run 2026-12-26 on the rig (Asterisk 22.11.0, ARI `localhost:8088`), with
a throwaway Stasis app `spikeq`, throwaway scripts outside the repo, and
no use of the owner's phones or real extensions. A temporary dialplan
context `spikeq-ctx` (`s,1,Stasis(spikeq,peer)`) was added at runtime
for the Local channels and removed afterwards. Every channel and bridge
created was deleted. Asterisk was not restarted.

### SPIKE-Q2: stop MOH, two prompts, restart MOH

Two harnesses, because neither one alone shows both the audio and DTMF.

**Run 1, audio timing.** An `externalMedia` channel
(`POST /channels/externalMedia?app=spikeq&external_host=172.18.0.1:<port>&format=ulaw&channelId=spike-q2-ch`,
200) whose RTP was received on a UDP socket and timed per packet. Holding
bridge `POST /bridges/spike-q2-br?type=holding` (200), then
`POST /bridges/spike-q2-br/addChannel?channel=spike-q2-ch&role=participant` (204).

| Step | Request | Response |
|---|---|---|
| MOH on | `POST /bridges/spike-q2-br/moh?mohClass=default` | 204. Audio RTP flowed from the first packets, no gap over 40 ms |
| MOH off | `DELETE /bridges/spike-q2-br/moh` | 204 |
| Prompt 1 | `POST /channels/spike-q2-ch/play/spk-p1?media=sound:hello-world` | 201 `state: queued`, then `PlaybackStarted`, then `PlaybackFinished state:done` 1.42 s later |
| Prompt 2, sent on `PlaybackFinished` | `POST /channels/spike-q2-ch/play/spk-p2?media=sound:vm-goodbye` | 201, `PlaybackStarted` 3 ms after the POST, `PlaybackFinished state:done` after 0.88 s |
| MOH on again | `POST /bridges/spike-q2-br/moh?mohClass=default` | 204, audio RTP resumed within 3 packets |

Timeline of the RTP stream by 20 ms packet, from the DELETE of MOH to the
end of prompt 2 (times in ms from script start; "silence" is mean
absolute sample under 30):
`AUDIO[5020-5100, 5] silence[5113-5152, 3] AUDIO[5172-6452, 65]
silence[6472-6576, 6] AUDIO[6596-7356, 39] silence[7376-7442, 3]
AUDIO[7461-7602, 8]`.

- MOH stop to first prompt audio: about 60 ms (3 silent packets). The
  prompt's own leading silence is included.
- Prompt 1 to prompt 2: about 120 ms (6 packets), of which part is the
  recordings' own trailing and leading silence. The ARI round trip was
  3 ms.
- Prompt 2 to MOH: about 60 ms, MOH restarted at once.
- The RTP stream never stopped: no inter-packet gap over 40 ms in any
  step except when channel MOH was stopped and started in the K step
  (one 528 ms gap, see below). The target of under 300 ms is met by a
  wide margin.

Events seen for the channel: `ChannelEnteredBridge`, `PlaybackStarted`,
`PlaybackFinished`; nothing for MOH start or stop (no `ChannelMohStart`
type exists in this ARI). No clicks were measurable at RTP level; this
was not judged by ear.

Variants, same run:

- `POST /bridges/spike-q2-br/play/spk-p3?media=sound:hello-world` on the
  holding bridge: 201, then `PlaybackStarted` and, in the same
  millisecond, `PlaybackFinished state:failed`. Bridge play does not work
  on a holding bridge. Use channel play.
- `POST /channels/spike-q2-ch/play/spk-p4` while bridge MOH was still on:
  201 and `PlaybackFinished state:done`, so a channel play does work with
  MOH running. Whether MOH is mixed under the prompt was not measured. The
  design still stops MOH first.
- Channel MOH (`POST /channels/{id}/moh`, 204, `DELETE .../moh`, 204)
  worked after bridge MOH was removed, with one 528 ms RTP gap at the
  switch. Bridge MOH is the one to use.

**Run 2, DTMF.** An `externalMedia` channel does not negotiate
telephone-event: RFC 2833 packets sent at payload types 101, 96, 97, 100,
126 and 127 produced no `ChannelDtmfReceived`. This is a harness limit,
not a result about queues. DTMF was therefore delivered as a frame on
a Local channel pair: `POST /channels?endpoint=Local/s@spikeq-ctx&app=spikeq&channelId=spk-dt-a&otherChannelId=spk-dt-b`
(200), the peer `spk-dt-b` answered (`POST /channels/spk-dt-b/answer`,
204), `spk-dt-a` put in the holding bridge, and the digit sent with
`POST /channels/spk-dt-b/dtmf?dtmf=<d>&duration=120` (204). Each digit
arrived at `spk-dt-a` as `ChannelDtmfReceived` with `duration_ms: 120`:

| State of `spk-dt-a` when the digit was sent | Event |
|---|---|
| Bridge MOH playing | digit 5 received |
| Prompt 1 playing | digit 6 received |
| Prompt 2 playing | digit 7 received |
| Bridge MOH restarted | digit 8 received |

DTMF delivery was therefore not blocked by MOH or by playback. What this
did not prove is the RTP-to-DTMF decode on a real SIP leg; that is
Asterisk's own path, and `pbx-queue-callback` (the first user of DTMF)
should include it in its rig proof.

### SPIKE-Q3: duplicate channel id on originate

With the Stasis app registered (websocket connected):

```
POST /channels/spk-dup?endpoint=Local/s@spikeq-ctx&app=spikeq&otherChannelId=spk-dup-peer
-> 200 {"id":"spk-dup","name":"Local/s@spikeq-ctx-0000000c;1","state":"Down",...}

POST /channels/spk-dup?endpoint=Local/s@spikeq-ctx&app=spikeq&otherChannelId=spk-dup-peer2     (first still live, Ring)
-> 409 Conflict {"message":"Channel with given unique ID already exists"}

POST /channels/spk-dup-peer/answer -> 204        (both legs Up)
POST /channels/spk-dup?endpoint=...&otherChannelId=spk-dup-peer3
-> 409 Conflict {"message":"Channel with given unique ID already exists"}

POST /channels?channelId=spk-dup&endpoint=...&app=spikeq        (query form)
-> 409 Conflict {"message":"Channel with given unique ID already exists"}
```

`GET /channels` after the refusals listed only the first pair
(`spk-dup`, `spk-dup-peer`); no duplicate or `peer2`/`peer3` channel was
created. After `DELETE /channels/spk-dup` (204) the same id was accepted
again (200). The `StasisStart` events were one pair per accepted
originate.

Caveat for the retest in the product: when the Stasis app has no
websocket connected, the originate returns 200 each time but the channel
is gone within a second, so a 409 only proves anything while the app is
registered. `Offer` runs inside the registered app, so this holds.

### What changed in this design

1. D4 item 5: `Announce` plays on the caller's channel, never the holding
   bridge, and stops bridge MOH first. `OriginateWithID` returns
   `ErrOfferExists` on 409 and `Offer` treats it as already offered.
2. D4 fallbacks: neither fallback row is taken. The `LiveCalls` pre-check
   for SPIKE-Q3 is dropped from the design.
3. DTMF is not used in this change, as before. The RTP decode on a real
   SIP leg is left to `pbx-queue-callback`.

## As built (task 1.1): agent state machine gaps filled

`NextAgentState` is pure with an injected clock and covers every in-scope
row of LLD-03 §3.1.1 item 4. Where the table was silent: `Reserve` is a
transition (ready to reserved); `SetReady` during wrap-up is refused
(`FinishWrapUp` is the explicit way to end wrap-up early); a pending
logout is not overwritten by a later `SetNotReady`; extension-deleted and
membership-ended events behave like `Logout`. Errors: `ErrIllegalTransition`
(wrapped by `ErrAgentLoggedOut` and `ErrAgentOnCall`),
`ErrAgentNotInAnyQueue`, `ErrAgentReasonNotSelectable`.


## Delivery: contract first (owner direction, 2026-12-26)

Each slice with a public API starts with a contract task (1.2c, 2.0c,
5.0c): the proto messages and RPCs, regenerated Go server interfaces,
OpenAPI and console TypeScript, and the `docs/API.md` rows, reviewed and
frozen (`buf breaking` guards later changes). The backend then implements
against the generated interface, testing with fakes behind its ports,
while the console builds against MSW mocks typed by the same generated
client, in parallel. The two halves meet at the slice gate (rig R specs
and Go e2e), which proves they agree. This is the industry contract-first
approach with the repo's existing tools (proto + `buf` + MSW) in place of
a separate mock server such as Microcks or Prism; consumer-driven
contract tests (Pact) are not needed while the console is the only
consumer.

**Deploy note (task 1.2 review):** migration 0032 adds `UNIQUE (tenant_id,
id)` on identity's `principals` when missing; `ADD CONSTRAINT UNIQUE` holds
an ACCESS EXCLUSIVE lock on `principals` while its index builds. The table
is small (one row per membership), so the lock is brief, but sign-in and
membership writes wait for it: deploy outside peak hours on a large
installation.

**Integrate per task, not only per slice.** Mocks are thin and short-lived:
the MSW handlers are a few lines typed by the generated client, so a
contract change breaks them at compile time. As soon as the backend task
for an RPC lands, the console's rig (R) spec for that feature runs
against the real API in the same step, so a mismatch shows up then, not
at the slice gate. The slice gate still re-runs everything. DDD and every
recorded decision are unchanged: contexts, ports, RLS, the API-first
console (HLD-19, D-68) and the reviews stay as they are; only the order
in which work starts changes.

**Contract notes (1.2c review).** `GetAgentSettings` joins the slice-1
contract (the admin form must read what `UpdateAgentSettings` replaces
whole). `GetMyAgentResponse` keeps field 2 free for the agent's member
queues with waiting counts (LLD-03 §3.1.1), added additively in slice 2.
The slice-5 `GetQueueLive` agent row carries the agent's `principal_id`,
so an administrator can force a named agent out (`LogoutAgent`) without a
separate `ListAgents`.

## As built (tasks 1.3-1.5): agent service, sweeper, API

- **Migration 0032 edited before first deploy.** The sweeper's flag-gated
  cross-tenant read (`agent_sweep_agents` policy and
  `agent_sweep_candidates()`, the 0016/0027/D-101 pattern: flag set and
  cleared inside the function, pinned `search_path`, PUBLIC revoked, ids
  only, no new role) was added to 0032 itself. Safe because no persistent
  database had applied 0032 (the rig was at schema 31; test databases
  rebuild every run). From the first deploy on, 0032 is frozen.
- **Offline grace is timed in memory.** No store records when a device was
  last seen, so `OfflineTracker` starts the grace when the sweeper first
  sees the extension unregistered; a restart or a second instance restarts
  the 60 s. Every change still goes through `Apply` and the row lock, so
  instances never conflict, they only differ on when the grace began.
- **Supervisors act tenant-wide.** `pbx.agent.manage` is checked per
  tenant, as D-88 scopes supervisors for reporting; per-queue supervision
  is a later refinement (no spec scenario needs it in R1.0).
- **Identity through pbx ports.** `cmd/atsap-api` passes identity's store
  where pbx's own `PrincipalReader` and audit ports are needed; pbx code
  sees only its ports (D-20, D-31). The composition root is the only place
  both are named.
- **Memberships until 2.3.** `AgentMemberships` is nil until task 2.3
  wires `queue_members`, so login cannot yet refuse "not in any queue" and
  the wake payload is tenant-wide; 2.3 completes both.
- **Errors.** UNAVAILABLE only for genuine connectivity and timeout
  errors; anything else is Internal with a fixed text and the cause logged
  (review fix).

**Contract notes (2.0c review).** Queue settings sit in a nested
`QueueSettings` message; no music-on-hold field yet (D3 defers it to
`pbx-moh-classes`; field 28 kept free). `QueueInUse` carries the flows
that enter the queue, the waiting-caller count, and the other queues
whose overflow, no-agents or full destination is this queue: a queue
another queue sends callers to cannot be deleted (owner direction via
D-104's "industry-standard" instruction, consistent with the delete
guards). `ExtensionInUse` and `FlowInUse` may gain `queue_names`
additively when queues reference them (2.3/2.4).

### Refusal texts are contract

The refusal texts documented in docs/API.md for the queue and agent RPCs are part of the frozen contract. The server pins them with W tests (task 2.5); the console maps them from one table, keyed by Connect code and text, and falls back to generic copy by code for any other wording, never the raw text. Where data is carried (QueueInUse, in-use details), a typed detail is used instead of text.

**As built (task 3.1): dispatch domain.** `Eligible(q, m)` reads the
higher-weight flag from the member rather than taking it as an argument;
`PlanDispatch` takes the round-robin cursor (`rrLast`) explicitly. The
retry rule needs the last agent an entry was offered to, so
`queue_entries` carries `last_offered_to` (task 3.2).

## Corrected during apply (task 3.3 review): queue media failure paths

- **A connect that fails half-way is undone.** Telephony runs the engine
  steps (caller out of `atsa-q-<entry>` into the main bridge, then the
  agent) before the call records the agent `Connected`. If a step fails,
  the caller goes back into the holding bridge and its MOH restarts, every
  leg of that agent in the offer is hung up, and pbx-core is told
  `Missed(offer, agent, "connect_failed")` (`ports.QueueMissedConnectFailed`).
  The caller keeps waiting and the dispatcher offers it again; the
  offer's other agents keep ringing. The main bridge can't be missing on
  this path: an arriving call's is made on arrival, and only an arriving
  caller is queued.
- **Outcome delivery is retried.** `Missed`, `Ended` and `CallerLeft` are
  delivered off the call path, in order per entry. Each entry has its own
  queue, so one entry's retries never hold up another's. A failed
  delivery is retried with backoff (250 ms doubling, at most 5 s apart)
  for about 30 s. After that it is logged as an error and dropped, and
  the sweeper and recovery repair the entry. **So pbx-core's
  `QueueOutcome` handling (task 3.4) must be idempotent:** the same
  `Missed`, `Ended` or `CallerLeft` can arrive more than once, and a
  `Missed` can arrive for an offer that is already closed.
- **The 3.5 dispatcher closes an entry when `Offer` returns
  `ErrCallGone`.** The caller left (or the call is not the tenant's), and
  `CallerLeft` may not have been delivered yet, or at all.
- **Hold tags the caller's channel.** It sets `ATSA_QUEUE_ENTRY=<entry>` on
  the caller channel (LLD-01 §23.1), through the new
  `MediaGateway.SetChannelVariable`. A failure is logged and never fails
  the hold.
- **Connect stops the entry's other offers.** When a caller connects, the
  live legs of the entry's other offers are hung up "answered elsewhere"
  and those offers are marked cancelled. So they are never reported as
  false misses, and a later `Connect` on them is `ErrOfferGone`.

## As built (task 3.4): join and outcome handling

- **Tenant of an outcome.** `QueueOutcome` names no tenant (LLD-01
  §23.1), and `queue_entries` is FORCE RLS. pbx-core finds the tenant by
  entry id, or by an offer still `offered` or `connected`, through
  `queue_entry_tenant(entry, offer)`: the D-101 flag-gated read (policy
  `queue_entry_locate`, pinned `search_path`, PUBLIC revoked, a tenant id
  out and nothing else), plus the index `queue_entries_offer_locate`.
  **Added to migration 0034 before its first deploy** (the rig is at
  schema 33; test databases rebuild every run), as 0032 was in task 1.3.
  From the first deploy on, 0034 is frozen. An unknown id is a no-op
  (`Answered`: Reject).
- **Reservation convention for the dispatcher (task 3.5).** Every agent of
  an offer is reserved with `reserved_kind = 'queue'` and **`reserved_ref
  = the offer id`** (LLD-03 §3.3.1 item 8 says the entry id). The agent
  events then match the offer directly (`OfferAnswered/Missed/Cancelled`,
  `WorkEnded` with `Ref = offer`), and the agent's `RINGNOANSWER` and
  `RESERVATION_EXPIRED` rows name the offer, as task 3.2's tests already
  assumed. `reservation_id` is a fresh id per agent.
- **One entry at a time.** Every outcome is one transaction under the
  tenant that locks the entry first (`LockEntry`, `LockEntryByOffer`),
  then the agents, so outcomes of one entry are serialized and the lock
  order is fixed. `CallerLeft` against `Answered`: whichever locks first
  wins; a `CallerLeft` on a connected entry is a no-op (telephony reports
  that caller's leaving as `Ended`).
- **Idempotency.** An outcome whose entry or offer has moved on returns
  nil and changes nothing; an agent event that no longer applies
  (`ErrIllegalTransition`, or no profile) is treated as already applied.
  A repeated `Answered` by the winner is `Connect` again.
- **Ring-all misses.** One agent's `Missed` releases that agent only; the
  entry returns to `waiting` (entry `RINGNOANSWER`, `acd_wake`) when no
  other agent of the offer is still reserved under it.
- **`connect_failed`** (task 3.3 correction) has a row in each machine:
  `EvEntryConnectFailed` (connected, same offer and agent → `waiting`,
  `RINGNOANSWER`) and `EvConnectFailed` (Busy under the offer → `Ready` or
  pending; the answer is undone in `calls_since_login`; not a miss). The
  store gains `UnconnectEntry`.
- **Event rows.** The entry's `RINGNOANSWER` on a miss names no agent (the
  agent's own row is `RINGNOANSWER` or `AGENT_PAUSE`, D7); on
  `connect_failed` it names the agent, which has no row of its own.
  `CONNECT` carries `waited_ms`, `COMPLETE*` carries `talk_ms`, `ABANDON`
  carries `waited_ms`, all naming the queue, entry and call.
- **Outbox.** No shared outbox writer existed, so pbx owns a small
  `OutboxWriter` port, implemented on the shared `outbox` table
  (`pbx/postgres.OutboxStore`) as telephony's call store does. Facts:
  `pbx.queue_entry_joined`, `_connected`, `_abandoned`, `_completed` with
  the LLD-03 payloads (`abandoned` without `position`, which needs the
  4.1 ranking). No fact for a return to waiting (the LLD lists none).
- **Join.** `Service.JoinQueue` (QueueService.Join; named so on the
  service that also serves extensions, and kept off the RPC-facing
  `ports.QueueService`, since only the call path calls it). The IVR
  resolver binds it to the call with the caller's and dialled numbers;
  `ivrflow.ResolveQueue` (pure, unit-tested) maps the result: Joined → the
  `Queue` branch (telephony runs `Hold`, D4 item 1), Next → resolved like
  any goto (a `hangup` destination ends the call with its reason, since a
  flow does that with a command, not a resolution), Refused → `Refused`.
  A second live join goes to the overflow destination (the insert uses
  `ON CONFLICT … DO NOTHING` on the live-call index, so the transaction
  stays usable); `routing_hops ≥ 5` is refused `queue_loop`; a missing or
  disabled queue is an error (the flow takes RouteFailed). MOH class is
  `default` until `pbx-moh-classes`.
- **`Ended(call_ended)`** (an API hang-up) is recorded as the caller's end
  (`COMPLETECALLER`).
- **Wiring.** `cmd/atsap-api` builds `QueueOutcomes` with the agent
  service and sets it on telephony (`SetQueueOutcome`), and sets
  telephony's service as its `QueueMedia` (`CallerLeft` confirms the
  cancel after commit). Neither context imports the other.

## As built (task 3.5): the dispatcher

- **Ports.** `DispatchLocker` (`TryLockQueue` → a `DispatchSession`:
  `InTenant`, `Ping`, `Close`), `AcdWakeListener` (`ListenAcdWake` →
  `Next`), `QueueDispatchCandidates` and `DispatchStore` (member snapshots
  in one query, the round-robin cursor). `pbx/postgres.DispatchSessions`
  opens each lock and the `LISTEN` on its own `pgx.Conn` outside the pool,
  with TCP keepalives idle 10 s, interval 5 s, count 3, set on the client
  dialer and asked of the server (`tcp_keepalives_*` runtime parameters),
  so a dead holder's lock goes in about 25 s.
- **Which queues to try.** The manager needs every tenant's enabled
  queues, so it reads them through `queue_dispatch_candidates()`: the
  D-101 flag-gated read (policy `queue_dispatch_list` on `queues`, flag
  `app.queue_dispatch`, pinned `search_path`, PUBLIC revoked, ids only).
  **Added to migration 0034 before its first deploy**, as
  `queue_entry_tenant` was in task 3.4 (it reads `queues`, but 0033 is
  deployed and frozen). A queue that is disabled or deleted is released on
  the next 5 s round.
- **Lock order.** An offer's transaction locks the entry first
  (`LockEntry`, still `waiting`), then reserves agents, then claims the
  entry, as the 3.4 outcomes do, so a dispatcher and an outcome cannot
  deadlock. A failed transaction rolls the reservations back with it.
- **One transaction per offer.** The plan is read in one transaction
  (queue, open entries, members, cursor); each planned offer is then its
  own transaction, committed before `QueueMedia.Offer`. `LiveCalls.List`
  and the registration read run once per plan, and only when a caller is
  waiting, so an idle queue's 1 s tick is one read transaction (which also
  notices a lost connection).
- **`Offer` failures.** `ErrOfferExists` counts as rung. `ErrCallGone`
  abandons the entry through the 3.4 `abandon` (ABANDON, outbox, agents
  released without a miss). Any other error (telephony returns
  `ErrEngineUnavailable` when no device could be rung) returns the entry
  to `waiting` with `RINGNOANSWER` cause `offer_failed` and releases the
  agents without a miss; the `retry_seconds` rule spaces the next try.
  `Offer` runs with a 10 s bound even while the dispatcher stops, since
  the offer is already committed.
- **Round robin.** `rr_last_position` takes the position of the agent
  actually reserved (the next candidate after a lost race), written in the
  offer's transaction; it does not bump the queue's `version`, so an
  editor's etag stays valid.
- **The partition re-run** is `KeepQueueEventPartitions` in
  `cmd/atsap-api` (at start, then every 24 h), not the agent sweeper, which
  runs every 5 s. Start-up's run moved into it, so it no longer blocks
  start-up; events land in `DEFAULT` until it has run.
- **Shutdown.** `Run` stops every queue goroutine and unlocks before
  returning; `cmd/atsap-api` waits up to 10 s for it after the HTTP server.
- **Not built here:** recovery on acquire (task 3.6), announcements, max
  wait and leave-empty timers (task 4.3), the `pbx_acd_db_unavailable`
  metric and alarm (LLD-03 §3.3.1 item 9 row 7: no metrics stack yet).

## As built (task 3.6): recovery and reservation expiry

- **When.** Recovery runs in the queue's goroutine right after the lock
  is acquired, before the first plan, on the lock's connection; a failed
  recovery is retried on the next wake or tick and no plan runs until it
  succeeds. The open entries are read before `LiveCalls.List`, so a
  caller who joins meanwhile is never taken for lost. Each entry is its
  own transaction that locks the entry before its agents.
- **Lost entries.** A waiting or offered entry whose call (by call id or
  `QueueEntry`) is not live closes `abandoned`, `end_reason = lost`, with
  `ABANDON` and `pbx.queue_entry_abandoned` (the 3.4 `abandon`, now taking
  the reason), its offer's agents released through `OfferCancelled` and
  the offer cancelled through `QueueMedia.Cancel` after commit. A connected
  one closes `completed`, `lost`, with `COMPLETECALLER`,
  `pbx.queue_entry_completed {reason: lost}` and `WorkEnded` (the 3.4
  `ended`). No migration was needed.
- **Stray legs.** A live offer leg on a call whose entry is this queue's
  and is not offered or connected under that offer is cancelled with
  `answered_elsewhere` (`CancelStrayLeg`). Legs on a call with no entry,
  or another queue's entry, are left to that queue's recovery.
- **Not built:** LLD-03 item 9 (b), an offered entry with a live call but
  no live offer leg returning to waiting at once. The sweeper returns it
  when the reservation expires (ring_seconds + 10 s). Recovery inherits
  the in-memory `LiveCalls` limitation (Risks): with two instances owning
  calls, a takeover would close the other instance's entries `lost`.
- **Sweeper.** `AgentSweeper.WithQueueOutcomes` (wired in
  `cmd/atsap-api`) sends an expired reservation with `reserved_kind =
  'queue'` to `QueueOutcomes.expireReservation`: one transaction that
  locks the entry by the offer id (`reserved_ref`), then the agent,
  re-checks the agent is still reserved under that offer and past its
  deadline, applies `ReservationExpired` (agent `RESERVATION_EXPIRED`
  naming the offer), and, when no other agent of the offer is still
  reserved under it, returns the entry to waiting with the entry's
  `RESERVATION_EXPIRED` and `acd_wake`. The offer's legs are not
  cancelled there (an answer on one is rejected, as for any moved offer).
  The `agent_sweep_candidates()` function is unchanged.

## As built (task 4.1): announcement, EWT and exit domain

Pure functions in `pbx/domain/queue_wait.go`; the clock is passed in.

- **`DueAnnouncements(q, e, h AnnouncementHistory, ewt, position, now)`**
  takes the two timestamps as `AnnouncementHistory{LastAnnouncedAt,
  LastPeriodicAt}`, not on `EntryView` (LLD signature): they already sit
  on `ports.QueueEntry`, and the same names on the embedded `EntryView`
  would shadow them. It returns **at most one** announcement. That is how
  the 10 s spacing works: whichever is due second plays on a later tick,
  10 s after the first one started. Only a `waiting` entry hears one
  (not an offered one, which is ringing). A periodic prompt is due
  `periodic_every_seconds` after entry, then after the last periodic. It
  plays even when `announce_mode = none`, and the prompt plays as
  configured, the same as `join_prompt`. `Announcement.Kind` tells the
  caller which timestamp to set. `Text` is English, for logs and tests,
  and is empty for a periodic prompt (AC-10.6).
- **Media.** Position: `queue-thereare`, `number:N`, `queue-callswaiting`.
  EWT: `queue-holdtime` and `number:N` with `queue-minute(s)`. Under a
  minute: `queue-less-than`, `number:1`, `queue-minute`. **Gap:** the
  engine's core sounds have no "more than" and no "please continue to
  hold" recording (checked on the rig). For now both play
  `queue-thankyou` ("Thank you for your patience"); `Text` keeps the LLD
  wording. Fixing this waits on the prompt library follow-up.
- **`EstimateWait`** rounds up to the nanosecond. The caller picks the
  samples (the last 20 in 60 min). Position < 1 is unknown.
- **`JoinAllowed(q, waiting, members) (bool, QueueExit)`.**
  `QueueExit{Reason, Event, Destination}`. A nil destination with
  `full` is the busy refusal. An unknown `join_when` refuses as
  join-empty.
- **The order table's tick rows** are `DueExit(q, e, members, now)`, and
  `NextEntryState` applies what it returns: max wait, then leave-empty.
  Neither applies to a non-waiting entry.
  - **Leave-empty grace** runs from the later of the latest logout (an
    enabled member's `StateSince`) and the caller's `entered_at`. So a
    caller who joined an `always` queue that was already empty still
    gets the full grace. Task 4.3's loader must therefore supply
    `StateSince` for logged-out members.
  - **Disabled memberships** count for nobody in join-empty and
    leave-empty, since they can never take the queue's call.

## As built (task 4.2): announce, leave and refuse

- **One playback at a time per waiting caller.** The join prompt and
  every announcement share one media state on the caller's channel
  (LLD-01 §23.1 item 4). `Announce` while a prompt plays (the join prompt
  included) queues its prompts behind it; MOH comes back only after the
  last. The 3.3 rules carry over: a finish that overtakes the play reply
  is buffered, a lost finish gives way at the prompt bound (the playback
  is stopped), and a failed play drops the queued prompts and restarts MOH
  (`Announce` returns nil). `Connect` stops the playing prompt and drops
  queued ones; a play request still out when `Connect` or `Leave` runs is
  stopped as soon as it returns.
- **New error `ErrNotQueued`** (LLD-01's name): `Announce`, `Leave` and
  `Refuse` on an entry whose caller is with an agent. An unknown or
  abandoned entry stays `ErrCallGone`.
- **`Leave`** cancels the entry's offers (no leg is reported missed),
  stops MOH, takes the caller out of `atsa-q-<entry>`, destroys it and
  clears `ATSA_QUEUE_ENTRY`. **pbx-core is not sent `CallerLeft` or
  `Ended` afterwards**: it decided the leave, so task 4.3 closes the entry
  and releases any reserved agents itself. For any resolution but a
  refusal the caller goes back into the call's main bridge, where an
  answered IVR caller is, and then follows the same code the IVR session
  uses (`followIVRResolution`): destination rung, flow pinned and entered,
  another queue joined (a fresh `Hold`), or the call ended with the
  reason. An empty resolution is refused before anything moves.
- **Busy refusal: `IVRResolution.Busy`.** A full queue's join is refused
  inside `IVRFlow.Resolve`, before any entry exists in telephony, so the
  only path that can give SIP 486 before answer is the resolution itself.
  `IVRResolution` gains `Busy bool` (with `Refused`); task 4.3's resolver
  returns `{Refused: "queue_full", Busy: true}`. Before answer the caller
  is refused with the new `RefusalBusy` (ARI reason `busy`, SIP 486,
  Q.850 17); after answer the call terminates with the reason, `tone:busy`
  plays on the caller's channel for 3 s and the channel is hung up (at
  once when the tone cannot play). `QueueMedia.Refuse(entry, reason)` does
  the same for a caller already held (always answered by `Hold`), and
  `Leave` with a busy refusal behaves the same way. The call terminates
  before the tone, so its bridges are gone and the tone timer holds only
  the channel to hang up.

**Known minor audio edges (task 4.2 review).** The playback-finished
handler and the prompt-bound timer in telephony/application/queue.go do
not take `queueMu`, so a follow-on announcement can start on the caller
channel just after Connect bridges the agent and is then stopped (a
brief clip); a late MOH start on the destroyed holding bridge logs a
misleading error. If a connect fails while a play request is out, MOH
restarts while that prompt plays (a short overlap). Neither loses a call
or leaks a resource; revisit if the slice-4 E tests or the UAT hear it.

## As built (task 4.3): timers, join refusals, exits and the loop cut

- **Join refusals** (`JoinQueue`, before the insert, in the join's
  transaction): `JoinAllowed` over `CountHolding` (waiting **and offered**
  entries: a ringing caller still holds a place, so `max_waiting = 1`
  refuses a second caller while the first rings) and the members
  (`DispatchStore.DispatchMembers`, read only when `join_when` is not
  `always`; `QueueEntryDeps.Members`). A refusal appends `FULL` or
  `JOINEMPTY` naming the queue and the call with **no entry id** (no entry
  is made) and no outbox fact. Full with no `full_destination` returns
  `QueueJoinResult{Refused: "queue_full", Busy: true}`, which
  `ivrflow.ResolveQueue` maps to `IVRResolution{Refused, Busy}` (task 4.2).
  Joins to one queue are **serialised**: before `CountHolding` the join
  takes `QueueEntryStore.LockJoins`, a transaction-scoped
  `pg_advisory_xact_lock(hashtextextended('pbx.queue.join:' || tenant ||
  ':' || queue_id, 0))` that only joins take, so concurrent joins cannot
  pass `max_waiting` together (integration test: eight concurrent joins on
  `max_waiting = 1` leave one waiting, seven refused `FULL`).
- **Staffed counts unregistered phones.** Join-empty (`join_when =
  staffed`) and leave-empty count a member who is logged in as staffed
  even when the phone at their extension is unregistered. A recorded
  choice that differs from Asterisk's `joinempty=unavailable`; revisit with
  `pbx-presence`.
- **routing_hops.** The flow resolver carries the call's hops
  (`ivrCall.hops`): whatever a queue sends the caller to instead (full,
  no-agents, a second join's overflow), and any flow entered from there,
  is resolved one hop further; an exit from entry `e` resolves at
  `e.routing_hops + 1`. A queue → flow → same queue bounce is refused
  `queue_loop` at the fifth join (direct queue cycles are already refused
  at save).
- **Dispatcher tick.** The plan no longer stops at "no members". Offers
  run first (order-table row 1; a claimed entry is marked offered in the
  plan), then the pure `PlanWaitTimers(q, entries, members, samples, now)`
  (new, `pbx/domain/queue_timers.go`): `DueExit` per waiting entry, then
  `DueAnnouncements` for the rest with the position among callers still
  holding (waiting or offered, exiting ones left out) and
  `EstimateWait` over `HandlingTimes(talk, wrapup_seconds)` and
  `StaffedMembers` (logged in, not NotReady). The samples
  (`RecentTalkTimes`: the last 20 completed entries that ended in the last
  60 min, `connected_at` to `ended_at`) are read only when a position/EWT
  announcement is due and the mode speaks the wait; index
  `queue_entries_completed (tenant_id, queue_id, ended_at DESC) WHERE
  status = 'completed'` **added to migration 0034 before its first
  deploy** (rig at schema 33). Leave-empty uses the logged-out members'
  `state_since`, already in `DispatchMembers`.
- **Announcements.** `MarkAnnounced` stores the dispatcher's `now` in
  `last_announced_at` or `last_periodic_at` (conditional on `waiting`, no
  version bump), commits, then `QueueMedia.Announce`; a failure is logged
  and never retried for that slot. No column was added.
- **Exits.** One transaction locks the entry, re-checks `DueExit` and runs
  `QueueOutcomes.overflow` (entry `overflowed` with the destination, the
  exit's event with `waited_ms`, outbox `pbx.queue_entry_overflowed
  {entry_id, reason, destination_kind, waited_ms}`, a ringing offer's
  agents released without a miss, entry locked before agents). After
  commit the destination resolves through `Service.ResolveQueueExit`
  (`DispatcherDeps.Overflow`; a `hangup` destination is `Refused` with its
  reason) and goes to `QueueMedia.Leave`. A destination that cannot be
  resolved, or a Leave that fails for another reason than the caller being
  gone, ends the call `overflow_failed` (a second `Leave`); a queue entry
  the resolution made for a caller who never reached it is abandoned
  through `CallerLeft`.
- **Test fixture.** The slice-3 outcome harness queue now uses `join_when
  = always`, since those scenarios join callers before any agent logs in.

## Contract notes (5.0c)

- **Shape.** `GetQueueLive{queue_ids}` → `GetQueueLiveResponse{snapshots}`,
  one `QueueSnapshot` per queue ordered by name. Empty `queue_ids` reads
  every queue of the tenant (at most 200, the queue cap); more than 200
  ids is INVALID_ARGUMENT; a repeated id is answered once; any missing or
  foreign id is NOT_FOUND "No such queue" for the whole call (no reveal).
- **Snapshot.** `queue_id`, `name` (no second read for the panel),
  `generated_at` (database clock; the console's "updated N s ago",
  LLD's `as_of`), `waiting` and `longest_wait_ms` over callers holding
  (`waiting` or `offered`, as 4.3's announced position counts them),
  `agents_by_state` as a typed `QueueAgentCounts` (one field per
  `AgentState`, not a map) counting every member enabled or not.
- **Entries.** Only holding callers (`QueueEntryStatus` `WAITING`,
  `OFFERED`); connected callers show as the agent's `BUSY`. Position
  follows the dispatch order (priority DESC, then join time). `entry_id`
  is the pbx row id, not an engine identifier. `caller_number` is the
  caller ID as received, unmasked, as telephony's `ListCalls` shows `source_number`
  (`pbx.queue.read` is a supervisor right); empty when withheld. Outbox
  masking (LLD-03 §3.3, last 4 digits) is unchanged.
- **Agents.** A dedicated `QueueSnapshotAgent` (not `Agent`: no version,
  extension or counters): `principal_id` (1.2c review: force out without
  `ListAgents`), `display_name`, `state`, `reason_code`/`reason_label`,
  `state_since`, `pending_state`, and the membership's `enabled`, ordered
  by member position. LLD's `alert`, call fields and `today` figures stay
  with `pbx-supervision` / reporting, added additively if needed.
- **No engine identifiers** is pinned by a W test walking every snapshot
  field. Mock fixtures are built at `queueLiveGeneratedAt` (fixed), so a
  console test pins its clock to show "updated N s ago".

## As built (task 5.1): the queue status snapshot

- **Domain.** `BuildQueueSnapshot(queueID, name, callers, members, now)`
  is pure. It takes `SnapshotCaller` (entry view + caller number) and
  `SnapshotMember` (`MemberSnapshot` + display name + reason label, both
  resolved by the application, so the domain stays free of identity and
  reason-code reads). Holding callers are re-sorted priority DESC, join
  time, entry id (the store's `ORDER BY priority DESC, entered_at, id`), so
  positions are stable between polls; a wait never runs below zero (clock
  skew). A reason code and label are emitted only in `NotReady`.
- **Clock.** `now` is injected into the domain; the application passes
  the database clock (`statement_timestamp()`, read in the same
  transaction as the rows), as the contract's `generated_at` says, not the
  service's `now`: `entered_at` is set by the database, so waits never mix
  clocks.
- **Reads.** A new `ports.QueueLiveReader` (`LiveClock`, `HoldingEntries`,
  `LiveMembers`), embedded in `QueueStore` and implemented by the queue
  store over `queue_entries`, `queue_members` and `agents` (all pbx tables,
  tenant RLS plus `tenant_id` filters), batch-reads every asked queue with
  `= ANY($2)` instead of one query per queue. The queue set comes from
  `ListQueues`, so the name order and the not-found rule (any id absent
  from the tenant's list fails the call) share one read. A member with no
  agent profile is left out, as `DispatchMembers` does (AddQueueMember
  always creates one).
- **Names.** Display names go through the existing principal reader once
  per principal (de-duplicated across queues); tenant reason labels are
  read once, only when a member is `NotReady` with a non-system reason.
- **Handler.** It parses and de-duplicates `queue_ids` and refuses more
  than 200 (`INVALID_ARGUMENT` "at most 200 queue_ids") before asking the
  service; errors go through `mapQueueErr` (`NOT_FOUND` "No such queue",
  `PERMISSION_DENIED` "not permitted"). The 5.0c `UNIMPLEMENTED` W test is
  replaced by `TestGetQueueLive_NoEngineIdentifiers` (values on the wire)
  and `TestGetQueueLive_AgentRoleIsPermissionDenied`; the descriptor walk
  `TestQueueSnapshot_CarriesNoEngineIdentifier` is unchanged. Without the
  queue service wired the RPC still answers `UNIMPLEMENTED`. The contract
  is unchanged.

## As built (task 5.2): the queue status panel

- **One read for every queue.** The panel calls `GetQueueLive` with empty
  `queue_ids` (every queue of the tenant, at most 200) and shows a
  "Status by queue" table (waiting, longest wait, agents per state), plus
  the details of one queue chosen with "Show details for" (default: the
  first queue with callers waiting, else the first): its waiting callers
  (position, caller or "Withheld", waited, priority, waiting or ringing an
  agent) and its agents (state with reason and pending state, time in
  state, membership enabled).
- **Polling.** React Query `refetchInterval` 5 s with
  `refetchIntervalInBackground: false`: no read while the tab is hidden,
  none after the screen unmounts. "Updated N s ago" counts from the
  snapshot's `generated_at` on a 1 s clock; a caller's "Waited" is as of
  the snapshot, not advanced by the clock.
- **Accessibility.** The chosen queue's counts are one sentence in a polite,
  atomic live region; the ticking age is outside it, so it announces only
  when a figure changes.
- **Gating.** The panel renders only with `pbx.queue.read` (administrator
  or supervisor); an agent gets no panel, no error and no request (the
  Queues screen itself already shows them the rights notice).
- **Failures.** A first read that fails shows "Queue status could not be
  loaded" with the generic copy for its code; a failed re-read keeps the
  last snapshot with a "could not be refreshed" warning (the age shows how
  old it is). No server text is shown.
- **R spec.** A seeded tenant never has a held caller, so the rig spec
  checks the panel against the API's snapshot and skips the waiting-caller
  assertions with the reason; the slice-5 gate (5.3) must hold a caller in
  the spec's tenant (or extend the spec) for that half to run.

## Corrected during apply (task 3.7 gate): the startup sweep and ID logging

The slice-3 E run (`TestQueues_AppRestartClosesEntriesLostNoAcdoChannelLeft`)
found that after an app restart the offer leg rang to its 60 s timeout and
the caller stayed in `atsa-q-…` until their own limit: LLD-01 §22 "App
restarted, engine alive" (no FL-04 re-adoption) asks for a startup sweep
and nothing did it. Recovery's `Cancel` no-ops for offers the new process
never made, and its stray-leg check reads the (empty) in-memory live calls.

- **The sweep is telephony's.** `application.SweepEngineAtStartup` over a
  new port `ports.EngineSweepGateway` (ARI adapter
  `acl.EngineSweepAdapter`: `GET /channels`, `GET /bridges`, hang up,
  destroy; 404 counts as swept). `main` runs it synchronously **before**
  the ARI event stream starts and before the queue dispatcher (so before
  its recovery). Listing is retried 5 times 2 s apart inside a 30 s bound;
  each failed step is logged and counted; it never fails startup. One info
  log gives `channels_hung_up`, `bridges_destroyed`, `failures`,
  `reason=app_restart`.
- **What is the app's.** Channels prefixed `atsa-` (participant and snoop
  legs) or `acdo-` (offer legs), **and any channel in the app's own Stasis
  application** (the inbound caller, whose id is Asterisk's; read from the
  channel's `dialplan.app_name=Stasis`, `app_data=<app>[,…]`); bridges
  prefixed `atsa-`. LLD-10's `aitap-`/`aixm-`/`aitapbr-` are never touched;
  nor is any other app's channel. Channels go before bridges.
- **Rows.** With the calls gone, the queue dispatcher's recovery closes
  every open entry `abandoned`/`lost` and releases its agents (unchanged).
  Telephony's `calls` rows are **not** closed with `app_restart`: nothing
  closes them on any loss today (`engine_lost` is not built either), and a
  cross-tenant read of open calls needs a role and query no design names.
  Left to FL-04 / LLD-01 §22's own change.
- **Known gap.** The main bridge `M` is still created anonymously
  (`CreateBridge`, Asterisk's id), not `atsa-m-<call>` as LLD-01 §5 names
  it, so a restart leaves an empty `M` in the engine (its channels are
  swept). Naming it is a separate call-control change.
- **ID logging.** slog's JSON handler marshals a `[16]byte`-based ID as a
  byte array (`"tenant_id":[189,85,…]`); it does not call `String`. Every
  UUID-based ID type (shared `TenantID` … `FlowID`, telephony
  `QueueEntryID`/`OfferID`, identity `UserID`/`SessionID`/
  `IdentityProviderID`) now implements `slog.LogValuer`, so every existing
  and future log site prints the canonical string.

## Corrected during apply (task 5.3 gate): one lock per live call

The slice-5 race tier (`go test -race ./internal/telephony/application/`)
failed in `TestQueueMedia_LeaveRacingTheCallerHangingUp`: `QueueMedia.Leave`
released `queueMu` and then, following the resolution, added the
destination participant to the live call (`connectArrived`) while the
event loop's `ParticipantLeft` read the call's participants. The design
assumed the event loop serialised every change to a live call; it does
not serialise the off-loop paths (pbx-core's dispatcher, the IVR and
placement timers, RPCs), and `queueMu` covers only the queue operations.

- **A live call's `*domain.Call` is read and written only under that
  call's lock** (`Service.lockCall`, a ref-counted mutex per call id,
  dropped when nobody holds or waits for it). It is taken at the entry
  points: `CallArrived`, `ParticipantAnswered`, `ParticipantLeft`,
  `IVRDigit`, `IVRPlaybackFinished` (event loop), `callerTimedOut`,
  `ivrTimeout` (timers), `InitiateCall`, `HangupCall` (RPCs), and the QueueMedia operations that touch the call (`Hold`,
  `Offer`, `Connect`, `Leave`, `Refuse`). `Leave` holds it across the
  resolution it follows. Internal helpers assume it is held; it is not
  reentrant. `Cancel`, `Announce` and the queue media steps touch no call
  aggregate and take none.
- **Lock order: call lock, then `queueMu`, then `mu`.** One call lock at a
  time; `mu` is held only briefly, never across an engine or store call
  and never while waiting. `askAnswered` waits for
  pbx-core's `Answered` under the call lock, which is safe because
  `Answered` never calls telephony; the other outcomes are still delivered
  off the caller's path, in order per entry (the 3.3/4.2 guarantees are
  unchanged).
- **`InitiateCall` holds the lock from before it stores the call until
  the call is Presenting.** (An earlier draft said it needed none because
  nothing reached its call before the first leg existed; review showed
  `List` and `HangupCall` reach it as soon as it is stored, while
  `InitiateCall` moves it through Screening to Presenting.) It releases
  the lock before creating the bridge and originating the legs, which it
  captured under the lock: holding it across origination would delay a
  leg's StasisStart past the engine's SDP window.
- **`List` takes no call lock.** A holder may keep one for seconds
  (`askAnswered` up to the answered deadline; `Offer`, `Leave`, `Hold`
  across ARI calls), and `List` is read by the dispatcher every tick and
  by recovery. Each call's immutable snapshot (`liveSnapshot`: its live
  participants) is published under `mu` when the call is stored and on
  every release of its lock, before the next holder gets in, so `List`
  sees the call as last committed; the queue entry and offers are joined
  from the queue maps at read time.
- **`ensureBridge` creates the bridge outside `mu`.** Under `mu` it looks
  up, reserves a per-call creation slot (`bridgeSlot`) or publishes; a
  concurrent caller for the same call waits on that slot, not on `mu`.
  Termination marks the call closed (`bridgeClosed`), so a bridge whose
  creation finishes after the call ended (a hang-up while `InitiateCall`
  creates it) is destroyed by its creator, and `InitiateCall` returns the
  call without originating, as for a screened-out call.
- Regression test `TestQueueMedia_LeaveAndHangupShareTheCallLock` holds
  `Leave` inside the destination's origination and asserts the hang-up
  waits; without the lock it fails (and `-race` reports the race).
  `live_calls_lock_test.go` covers the review fixes: `List` racing
  `InitiateCall` under `-race`, a hang-up waiting for screening, `List`
  returning within 100 ms while a call's lock is held, and bridge creation
  holding no service lock, shared by concurrent callers, and destroyed
  when the call is hung up meanwhile.
- **Known gap.** A hang-up landing after `InitiateCall` released the lock
  but before it originates may still let the legs be originated for an
  ended call (as before this change); closing it is call-control work.

## Corrected during apply (task 6.2 acceptance): agent-facing console

The product-owner walk (acceptance.md §5, S6a, S16b, S17b, S17c) found four
agent-facing console defects. Fixed in the console only; no backend
permission changed.

- **"You don't supervise this agent" (S6a).** The console never renders
  it: the Agent page acts on the caller only (no `principal_id` is sent,
  so the server takes the `pbx.agent.self` path), and the text is not in
  the page's fixed-refusal table, so a `PERMISSION_DENIED` there shows the
  generic "You do not have permission to do this." The walk met the text
  through a direct API call with another principal, which is the server's
  supervisor-path wording (D10). Pinned by C ("never shows a supervisor's
  refusal on the agent's own page", "acts on the caller only") and B.
- **The agent's queues (S17c).** The Agent page shows a "Your queues" card
  from `GetMyAgentResponse.queues`: "Support: 2 callers waiting", a
  disabled membership marked "(no calls offered to you)", and "You are not
  in any queue. Ask an administrator to add you to one." when empty. The
  change RPCs return no queues, so a change keeps the last read list until
  the next 3 s poll.
- **Navigation follows permissions (S17b).** From identity's
  `DefaultPermissions`: AGENT holds `call.read` and `pbx.agent.self`;
  SUPERVISOR adds `principal.read`, `call.terminate` and `pbx.queue.read`;
  `extension.read`, `trunk.read` and `route.read` come only with the
  administrator's wildcard. So Users needs `principal.read` (administrator,
  supervisor) and Extensions and Trunks & routes need the administrator.
  An agent now sees Overview, Agent, Call history, Reports; a supervisor
  also Users and Queues. The routes stay and still show their rights
  notices if opened directly.
- **"Show details for" (S16b)** uses the standard `.input` select inside a
  `.filters` row, so it is styled like every other picker and not
  stretched to the panel's width.

**Not anticipated (open).** The Agent page's extension chooser reads
`ListExtensions`, which needs `extension.read`: an AGENT or SUPERVISOR who
owns several extensions gets no chooser (the read is refused), so login
sends no extension and the server answers "Choose which of your extensions
to use". It needs an own-extensions read under `pbx.agent.self` (backend,
not changed here).
