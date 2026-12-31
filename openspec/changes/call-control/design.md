# Design: call control (hold, blind and announced transfer, 3-way conference)

This design is the R1.0 delivery of **LLD-01 §11–§15, §18 (ad hoc only)
and §22**, which already meet the Flow Definition of Ready (D-98), and of
HLD-21 §1. It does not restate those sections. It fixes what ships, how
it fits today's code, and the choices the LLD left open. Departures from
the LLD are listed at the end and written back into LLD-01 at task 6.3.

Grounding in today's code:
- **The call set is in memory.** Telephony's in-flight calls live in
  `application.Service` (`calls`, `bridges`, `arrived`, `ordered`), and
  every transition is persisted through `CallStore.SaveCall` with its
  outbox rows. One lock per live call (`lockCall`, pbx-queues 5.3)
  serialises the work on a call.
- **How calls are built.** A call arriving from a desk or browser phone,
  or from a carrier, enters through `CallArrived`. `pbx-core`'s
  `InboundRouter` answers with an `InboundDecision`: a destination URI,
  an IVR flow, voicemail, or a `NoAnswer` fallback continued through
  `InboundRouter.Continue`. A click-to-call is `PlaceCall` →
  `InitiateCall(Ordered)`. Both put the parties in one unnamed `mixing`
  bridge (`ensureBridge`).
- **The end rule.** `DisconnectParticipant` ends an Active call when
  fewer than two participants are Connected.
- **Usage.** Usage is batched at leave time from `AnsweredAt` to `LeftAt`
  (`GenerateUsageTicks`). `ConnectParticipant` sets `AnsweredAt` on every
  call to it.
- **Rating and trunks.** pbx rates trunk spend in `watchUsage`: the whole
  call for a placed call, the leg by its trunk URI for an IVR external
  leg. Trunk channels are rows in `placed_call_legs`, released when
  their call ends.
- **Queue media already uses** named bridges, bridge MOH,
  `RemoveChannelFromBridge` and `OriginateWithID` (LLD-01 §23.1).
- **Permissions.** AGENT holds `call.read`, `pbx.agent.self` and
  `pbx.self.voicemail`. Only TENANT_ADMIN (wildcard) can `call.place`.

## Decisions at a glance

| # | Decision | Source |
|---|---|---|
| CC-1 | Hold = take the party out of the main bridge `M` and play channel MOH. There is no holding bridge. | D-99, LLD-01 §11.4, §12 |
| CC-2 | A desk phone's hold (re-INVITE) is engine-side MOH, mirrored into the call from `ChannelHold`/`ChannelUnhold`. The browser phone never sends a SIP hold and uses the API. | LLD-01 §12 item 3; SPIKE-CC-2 |
| CC-3 | Blind transfer is originate-and-swap inside the same call; `redirect` is never used. | D-95, LLD-01 §13 |
| CC-4 | Transfer targets in this change: extension, extension voicemail, queue, call flow, dialled number (internal, external, emergency). | D-91 registry; this design D5 |
| CC-5 | An external target is screened exactly as if the transferor dialled it, through placement's own functions. | D-80, D-82, D-85, D-111, BR-06 |
| CC-6 | Identity: same call. The transferee keeps its Participant, the transferor leaves `transferred`, and the target is a new Participant. | D-17, D-99, PRD T-5 |
| CC-7 | Attended transfer uses a consult bridge `K` on the same call. Drop-completes is on. | LLD-01 §14 |
| CC-8 | The ad-hoc third party joins `M`, and the engine switches to softmix. When the initiator leaves, the others continue. | LLD-01 §18 |
| CC-9 | Desk-phone REFER is handled by the platform (`transfer_handling=ari-only`), with native-plus-reconcile as the fallback. | LLD-01 §15; SPIKE-CC-1 |
| CC-10 | The RPCs are on `PbxService`: pbx authorises, resolves, screens and audits, and telephony executes through `CallControl`. | LLD-01 §11.1, §11.11 |
| CC-11 | `call_operations` is the durable record of each multi-step action, with partial unique indexes. | LLD-01 §11.3, §11.9 |
| CC-12 | The end rule is LLD-01 §11.2's `EndDecision`. Hold and resume never reset `AnsweredAt`. | LLD-01 §11.2; T-5 |
| CC-13 | The console learns its call from `ListMyCalls`, polled at 1 s during a call. Targets are polled at 2 s while the dialog is open. | D-79; AC-03.3, AC-03.11 |
| CC-14 | Idempotency: a client `request_id` on creating RPCs, and state-based idempotency on resume, complete and cancel. | this design D12 |
| CC-15 | Failure: a step timeout with compensation, a reconcile on ARI reconnect, `Lost` on engine loss, and the startup sweep closes open operation rows. | LLD-01 §22; INV-03 |
| OQ-1…7 | Owner questions with recommendations. | proposal.md |

## D1. What of LLD-01 ships here, and what does not

**Ships:**
- §11 shared model: the canonical states except `Parked` (D-107); the
  operation kinds `hold`, `blind_transfer`, `attended_transfer` and
  `adhoc_add`; and the end rule.
- §12 hold, §13 blind, §14 attended, §15 REFER.
- §18 ad hoc only.
- §22: operation closing, the reconnect reconcile, and the startup sweep.

**Does not ship:**

| Not here | Where |
|---|---|
| park (§16) and device state (§21) | dropped (D-107) |
| pickup (§17) | `pbx-pickup` |
| rooms (§18 rooms) | `pbx-conference-rooms` |
| monitoring (§20) | `pbx-supervision` |
| call waiting (§19) | later; the browser phone has one call |
| MOH classes | `pbx-moh-classes`; the installation `default` class is used |
| ring groups as a target | `pbx-ring-groups` enables the kind |
| `CallEventSink` and the presence hub (LLD-03 §3.8) | presence here reads registration, `LiveCalls` and agent state |
| recording | LLD-09 |
| `MaintenanceGate` (LLD-12) | not built. When it is, legs inside a call are admitted (INV-03, LLD-01 §23). |

**The ring-plan runner is not built in general.** LLD-03 §3.5.2's
`RingPlan`/`Program` arrives with ring groups and forwarding. A transfer
target is resolved here through the seams that exist:
- `InboundDecision` with `DestinationURI` and `NoAnswer`;
- `IVRResolution` for a queue, a flow or voicemail;
- `InboundRouter.Continue` for the no-answer rule.

These sit behind one narrow internal type (`transferTarget`). The
ring-plan change replaces that type and nothing above it. This is a
recorded departure, because LLD-01 §13 says "each leg is a ring-plan
leg".

## D2. Participant states, the end rule and billing

- **States** (`domain.ParticipantState`): Invited, Ringing, Connected,
  OnHold, Transferring, Disconnected. `Parked` is not added (D-107).
  The migration's CHECK holds exactly these. The pure
  `NextParticipantState(from, ev)` implements LLD-01 §11.2's table,
  minus the park and pickup rows.
- **`left_reason`** is a closed list (CHECK and an exhaustive Go
  switch): `normal`, `api_hangup`, `transferred`, `transfer_failed`,
  `cancelled`, `busy`, `no_answer`, `rejected`, `unreachable`,
  `answered_elsewhere`, `rehomed`, `kicked`, `hold_abandoned`,
  `voicemail_dropped`, `leg_lost`, `engine_lost` and `app_restart`.
  Rows written before the migration get `normal`. The park and pickup
  reasons are added by the changes that ship them.
- **`hold_origin`** is `api`, `phone`, `consult`, `queue` or `system`.
  The queue's existing waiting caller is `queue`, which keeps
  pbx-queues' behaviour unchanged.
- **`Transferring` belongs to the transferee.** The transferor goes
  Connected → Disconnected(`transferred`). A consult is an operation
  state, not a participant state.
- **Billing (T-5).** `OnHold` and `Transferring` are billable (LLD-01
  §11.2). Hold, resume, swap, complete and the transferee's reconnection
  **never touch `AnsweredAt`**. They use new aggregate methods (`Hold`,
  `Resume`, `BeginBlindTransfer`, `TargetAnswered`, `CompleteConsult`),
  not `ConnectParticipant`, which sets `AnsweredAt` and would cut the
  transferee's usage in two. The batched ticks from `AnsweredAt` to
  `LeftAt` are therefore one unbroken run per participant.
- **End rule.** `(c *Call) EndDecision()` replaces `connectedCount() <
  2`. A standard call ends when all three of these hold:
  1. it has at most one live party (Connected, OnHold or Transferring);
  2. no open operation owns a pending leg (a transfer target, a recall,
     a consult target or an added party);
  3. the remaining live party, if any, is not OnHold or Transferring,
     and is not connected to an in-platform application (IVR,
     voicemail, a queue wait).

  An emergency call is never ended by a call-control timer or fallback,
  only by a party hanging up (INV-01). The existing scenarios ("either
  party hangs up", "one party hanging up releases the other") keep
  passing unchanged.
- **The call's state** stays `Active` through hold, transfer and
  conference (PRD §11.1, "Active (participants change)").

## D3. The operation record

`call_operations` follows LLD-01 §11.9, narrowed:
- **`kind`** is `hold`, `blind_transfer`, `attended_transfer` or
  `adhoc_add`;
- **`origin`** is `api`, `phone_refer`, `phone_native`, `phone_hold` or
  `timer`;
- the per-kind state CHECKs are as LLD-01 §11.9 without park and pickup;
- `outcome` equals `state` once ended;
- it gains a **`request_id` UUID** for D12 idempotency, `UNIQUE
  (tenant_id, request_id)` where not null;
- the indexes are `call_operations_open_subject` and
  `call_operations_open_transfer` (one open operation per subject, one
  open transfer per call);
- RLS is `ENABLE` + `FORCE` with the tenant policy, it is granted to
  `atsapbx_app` only, and rows are deleted `ON DELETE CASCADE` with the
  call.

The participant state, the operation row and the outbox events commit in
one transaction (`CallStore` gains `SaveCallWithOperation`). In memory,
the live call carries its open operations under the per-call lock. The
row is the restart truth (D15), the audit-grade record, and the source
of the unique-index guarantee.

## D4. Hold

**Mechanism (CC-1).** Hold is
`RemoveChannelFromBridge(M, A)` then `StartChannelMOH(A, "default")`.
Resume is `StopChannelMOH(A)` then `AddChannelToBridge(M, A)`. A channel
in Stasis outside a bridge keeps its media.

Rejected alternatives:
- *A holding bridge per hold.* An extra engine resource per hold that
  reconcile would have to track, and D-99 says hold has no bridge and
  `M` is never replaced.
- *Bridge MOH on `M`.* Every party in `M` would hear it, including the
  holder and the other members of a conference.

The main bridge is created by name, `atsa-m-<call_id>`
(`CreateBridgeWithID`, which exists). The reconcile (D15) and the
startup sweep then find it by name. This closes the LLD-01 §22 "As
built" note that the main bridge was unnamed.

**What each side hears:**
- the held party hears MOH of the installation `default` class until
  `pbx-moh-classes` supplies `HoldClass`;
- the holder is alone in `M` and hears silence, plus a short reminder
  tone every `ATSAPBX_HOLD_REMINDER` seconds (default 120, 0 turns it
  off; LLD-01 §11.7; OQ-5);
- in a three-party call, the others keep talking.

**Who can hold whom:**
- A live party may hold another live party of its own call
  (`call.control`).
- In a two-party call the subject defaults to the other party. With
  three or more live parties the request must name the subject.
- Nobody holds themselves ("Choose who to put on hold.").
- A supervisor or tenant administrator may hold on any call of the
  tenant (`call.control.any`, audited).
- Only a Connected subject can be held: not Ringing, not Transferring,
  not already in an operation.
- Resume is done by the holder's side (any live internal party of the
  call) or by `call.control.any`.

**State.** The participant goes Connected → OnHold(`api`). A `hold`
operation opens in state Held, and the call stays Active.

**Desk-phone hold (CC-2).** When B's phone sends a `sendonly` or
`inactive` re-INVITE:
- Asterisk's PJSIP channel passes the hold to its bridge peer, which
  hears MOH from the endpoint's `moh_suggest` (engine default
  `default`; no projection column is needed until MOH classes).
- The app records `ChannelHold(B)`: the peer goes OnHold(`phone`), and
  a `hold` operation opens with origin `phone_hold`. Nothing moves in
  the bridge. `ChannelUnhold(B)` resumes.
- With three or more parties, B is marked `muted` and the others keep
  talking.
- The console shows "On hold from the phone". `ResumeCall` on it is
  refused ("This call was put on hold from the phone. Resume it on the
  phone."), because the platform cannot take back the phone's own
  `sendonly`.
- **SPIKE-CC-2 (task 0.3)** confirms that the peer hears MOH in a
  two-party native-RTP bridge and in softmix, and that the events
  arrive. **Fallback:** on `ChannelHold`, the platform holds the peer
  exactly as an API hold (CC-1).

The browser phone never sends a SIP hold. Its Hold button calls
`HoldCall`, so a browser has one hold path, and the server state is
always the truth.

**Orphan hold (LLD-01 §12 item 4).** When the internal party whose
leaving orphans the hold hangs up (normally the holder):
1. The platform recalls that party's extension for 20 s. The recall is
   a new Participant, and the held party stays OnHold, hearing MOH.
2. On answer, the held party resumes with the new Participant.
3. With no answer, the extension's no-answer rule applies through
   `Continue` (its voicemail when it has a mailbox).
4. Otherwise `vm-goodbye` plays and the held party leaves with
   `hold_abandoned`.

An emergency call keeps recalling (INV-01). A party held by a supervisor
who is not on the call is recalled to the agent who was on it.

**Failure:**
- MOH fails to start: A goes back into `M`, and the operation ends with
  outcome Ended, reason `moh_failed` (`UNAVAILABLE`).
- `removeChannel` fails: nothing has changed (`UNAVAILABLE`).
- The held party hangs up: the operation ends with outcome Ended, and
  the end rule decides the call.
- A hold races a hang-up: the hang-up wins.

## D5. Blind transfer

**Sequence (LLD-01 §13, narrowed by D1):**
1. pbx authorises and resolves the destination (D6). An external
   destination is screened (D6) and gets a trunk channel.
2. Telephony, under the call lock and in one transaction: a
   `blind_transfer` operation opens in state TargetRinging; A goes to
   Transferring; B goes to Disconnected(`transferred`); C is a new
   Participant, Invited.
3. ACL: remove B from `M` and hang B up. A stays in `M` and hears
   ringback (`StartRinging(A)`).
4. Originate C with the destination's ring time (20 s default),
   `atsa-part-<C>-…`.
5. C answers: stop the ringback, add C to `M`. A and C are Connected,
   the operation is Completed, and `call.transferred` is emitted.

**Target kinds (CC-4):**

| Kind | Resolves to | Attended / add allowed |
|---|---|---|
| `extension` (ref = extension id) | its registered device(s); its own no-answer rule (voicemail when it has a mailbox, pbx-voicemail D3) | yes |
| `voicemail` (ref = extension id) | the mailbox deposit session (pbx-voicemail D6) for the transferee | no |
| `queue` (ref = queue id) | `QueueMedia` join for the transferee: out of `M`, into `Q` (pbx-queues D4) | no |
| `flow` (ref = flow id) | the flow's active revision pinned for the transferee (pbx-ivr-flow-graph D3) | no |
| `number` (a dialled string) | resolved exactly as the transferor dialling it: an extension number, an external number through routes, or an emergency number | yes (endpoint results only) |

- `hangup` and the disabled kinds (ring group, conference, park lot, AI
  agent) are refused: "That destination doesn't exist."
- Transferring to the transferor's own extension is refused: "You can't
  transfer a call to yourself."
- For the program kinds (voicemail, queue, flow), steps 4–5 do not
  happen. The transferee is handed to the program and the operation is
  Completed at once. The program's own audio replaces the ringback.

**No answer, busy or unreachable (OQ-2, recommended).** The target's own
no-answer rule runs through the existing `Continue` (causes `no_answer`,
`busy`, `unreachable`). When the target has no rule:
1. The platform recalls the transferor's extension for 20 s; the
   operation goes to Recalling.
2. On answer, the operation ends with outcome Recalled, and A talks to
   a new transferor Participant.
3. Otherwise `sound:pbx-invalid` plays, A leaves with
   `transfer_failed`, and the operation ends with outcome Failed.

For an emergency call, the platform recalls again instead of failing
(INV-01).

**The transferee hangs up while C rings.** C's legs are cancelled with
`cancelled`, and the operation ends with outcome TransfereeLeft
(`call.transfer_failed{reason: transferee_left}`). No orphan channel
remains on `GET /channels`.

**One transfer at a time.** A second transfer on a call with an open
transfer is refused: "A transfer is already in progress." This is
enforced by the per-call lock and the unique index.

**Transferring an originated leg.** The transferee may be the leg the
platform originated rather than the arriving caller (click-to-call, or
an outbound call to an external party). Today the IVR, voicemail and
queue runners address the *arriving* channel (`arrived[call].callerRef`).
Slice 2 generalises them to "any live participant's channel" through the
correlation registry. This is the slice's main engineering risk (Risks).

## D6. Resolution and screening of a destination

- **Resolution.** pbx resolves the destination inside the tenant with a
  new `Purpose` on the router path (`transfer`, `consult`, `add`; LLD-01
  §11.5 `InboundRequest.Purpose`). An unknown, deleted or another
  tenant's destination answers `NOT_FOUND` "That destination doesn't
  exist." (INV-10: identical either way).
- **External numbers (CC-5).** They go through placement's own
  functions, in placement's order, as if the transferor dialled the
  number:
  1. `ResolveDestination` with the tenant's effective emergency set
     first;
  2. `trialRouting` (D-111 DT-4);
  3. `checkOutboundClass` against **the outbound class of the internal
     party whose place the target takes**: the transferor for a blind or
     attended transfer, the initiator for an add;
  4. `checkFraudGuard` (D-85);
  5. `reserveTrunk` (D-80).

  When `call.control.any` is used by someone who is not a party, the
  class is that of the internal party being replaced. A call with no
  internal live party cannot reach an external target ("You can't
  transfer to that number.").
- **Emergency target.** `BypassScreening` is set only in
  `pbx/application`, from the dial plan's match (LLD-03 §10.1, the
  archtest). No trial rule, class, fraud guard or capacity check applies
  (INV-01, AC-08.3).
- **Presentation (BR-06, AC-03.16).** The external target is shown the
  identity the transferor's own outbound call presents, through the
  function placement uses. It is never the transferee's number, because
  a carrier caller's number is not a number the tenant owns. When
  `pbx-caller-id` (PB-24) ships, it changes that one function, and
  transfers follow it.
- **Refusals leave the call untouched (INV-03).** A screening refusal
  answers `PERMISSION_DENIED` "You can't transfer to that number." A
  full trunk plant answers `RESOURCE_EXHAUSTED` "No line is free right
  now." Both are decided before any participant moves.

## D7. Who pays, and capacity

- **The tenant pays for an external leg.** Its spend runs from that
  leg's answer to that leg's leave, at the chosen route's cost per
  minute, into the fraud-guard ledger. `watchUsage` rates **by
  participant id** instead of by leg URI. `CallOutcome.Legs` gains the
  participant id, because the same number can be dialled twice in one
  call. An inbound carrier leg stays unrated, as today. A placed call's
  whole-call rating is unchanged.
- **Trunk channels follow the leg.** `placed_call_legs` gains
  `participant_id`, and `legEnded` treats a leg as ended when that
  participant has left. A consult to an external number that is
  cancelled frees its channel at once, not when the call ends.
- **Licence (OQ-1).**
  - A blind-transfer target or a recall *replaces* a party, so it takes
    no new unit (LLD-01 §11.8).
  - Recommended: a consult leg and an added party take one unit each,
    with reservation key `<call_id>/<participant_id>`
    (`call_participants.capacity_key`), released when that participant
    leaves. Release is idempotent (D-58).
  - A refusal answers `RESOURCE_EXHAUSTED` and the call is untouched:
    no operation, no `K`, no originate, no unit.
  - Emergency targets are exempt.
- **Trial limit (D-111 DT-15).** It counts calls, and a consult or an
  added party is part of an existing call, so it is not counted
  (recommended, OQ-1).

## D8. Identity after a transfer (CC-6, T-5)

- **Same call.** The call keeps its `call_id`, its `source_number` and
  its `dest_number`, which describe how the call began.
- **The transferee keeps its Participant and its usage.**
- **The transferor's participant** is Disconnected(`transferred`) at the
  moment of the transfer, and its usage stops there.
- **The target** is a new Participant attributed to its own extension
  and principal at creation (D-87, D-99), with usage from its answer.
- **The operation row** links subject, initiator and target.
- **Attended REFER from a desk phone.** The consult arrived as its own
  Call 2. It is re-homed into Call 1 (LLD-01 §11.6): C's provisional
  participant leaves with `rehomed` at time t, and a new participant on
  Call 1 starts at the same t, with `rehomed_from` set. Call 2 is
  Terminated with reason `merged` and `merged_into_call_id` set. No
  second is lost or counted twice.
- **Reports** list participants per call already (D-88). The target
  appears, and the transferor's minutes stop at the transfer. Showing
  the reason ("transferred") in Reports is `reporting-cdr-ledger`'s
  (D-92), and is noted as a gap.
- **Agents.** An agent who transfers leaves the call, so wrap-up starts
  as on a hang-up (pbx-queues). A target agent shows as busy through
  `LiveCalls`.

## D9. Announced (attended) transfer

LLD-01 §14 as written, with D1's targets: endpoint results only (an
extension, or a number resolving to an extension or an external number).

- **Start.** `StartConsult` puts A on hold (OnHold(`consult`), channel
  MOH, out of `M`), creates `K` (`atsa-k-<operation>`), moves B into
  `K`, and originates C with a 30 s timeout (`transfer.consult_ring`).
  B hears ringback.
- **Answer.** When C answers, C is added to `K`, the operation goes to
  Consulting, and `call.consult_started` is emitted.
- **Swap.** It toggles which side B talks to. The side B leaves hears
  MOH.
- **Complete.** C and A are in `M`, B is hung up, and `K` is destroyed.
  A is Connected with C, B is Disconnected(`transferred`), and the
  operation is Completed. `M` was kept throughout.
- **Cancel.** C is hung up (`cancelled`), B goes back to `M`, and A is
  unheld.
- **The target refuses or does not answer** (486, 603, 480, or 30 s):
  the operation ends with outcome Cancelled (`target_no_answer`), and B
  is back with A automatically.
- **The target hangs up during the consult:** the operation ends with
  outcome Cancelled (`target_left`), and B is back with A.
- **The transferee hangs up mid-consult:** the operation ends with
  outcome TransfereeLeft. B and C (or B hearing C ring) move into `M`
  and continue as an ordinary call. Complete or Cancel afterwards
  answers "This transfer has already finished."
- **The transferor hangs up mid-consult** (`attended_drop_completes`,
  default on):
  - while Consulting, the transfer completes (A with C);
  - while ConsultRinging, it is converted to blind in one transaction
    (LLD-01 §14 "Conversion"). C keeps ringing for A, and D5's
    no-answer rules apply.

  This matches FreePBX's `atxferdropcall` and 3CX.
- **Not allowed during a conference.** Transfers of any kind on a call
  with three or more live parties are refused: "Transfer isn't
  available during a conference."

## D10. Ad-hoc conference

- **Add (`AddToCall`).** It opens an `adhoc_add` operation in state
  TargetRinging (subject C, initiator B) and originates C. Only the
  initiator hears ringback, and A and B keep talking. When C answers,
  C is added to `M` (`call.participant_added`), and Asterisk switches
  `M` to softmix. There is no bridge upgrade and no new bridge.
- **No answer, busy or rejected.** The operation ends with outcome
  NoAnswer, the initiator hears `beeperr` once, and the call is
  untouched. Any licence unit is released.
- **Cap (OQ-3).** `ATSAPBX_CONFERENCE_ADHOC_MAX`, default 3, range 3–5.
  At the cap the request answers `RESOURCE_EXHAUSTED` "This call already
  has the maximum number of people."
- **The initiator leaves.** The call continues while two or more live
  parties remain. There is no host concept (LLD-01 §18). If B leaves
  while C still rings, C keeps ringing and joins A. If every other
  party leaves while C rings, the operation ends with outcome Cancelled
  (`initiator_left`). OQ-4 governs two external parties left together.
- **Remove (`RemoveFromCall`).** The removed party is hung up with
  `kicked`. Removing a ringing add cancels it. Removing yourself answers
  `INVALID_ARGUMENT` "Hang up to leave the call". A removal that would
  leave no live party answers `FAILED_PRECONDITION` "Hang up the call
  instead".
- **Hold in a conference.** The API allows hold when the subject is
  named. The console offers Remove, not Hold, per participant in a
  conference (D14).
- **Only endpoint targets.** An application destination answers
  `FAILED_PRECONDITION` "You can only add a person or a number to a
  call".

## D11. Desk-phone transfer keys (SIP REFER)

**Decision (CC-9): the platform handles REFER.** Rejected alternative:
*let the engine perform it natively, and only observe.* A native
transfer to an external number bypasses the transferor's outbound class
and the fraud guard. It loses participant continuity, because the
transferee re-enters Stasis through `[stasis-in]`. It also produces a
record different from a console transfer (LLD-01 §15 item 12).

- **Primary (SPIKE-CC-1 passes).** `pbx-core`'s projector writes
  `ps_endpoints.transfer_handling = 'ari-only'` for every extension
  endpoint; trunks stay NULL. The column comes with the 5.1 migration,
  is drift-checked by `pbx reconcile`, and is written in the extension's
  own transaction (D-47).
  - Asterisk raises `ChannelTransfer`.
  - **Blind:** the `Refer-To` user part is resolved like a dialled
    number with the extension's own outbound class. There is no RBAC
    check, because a phone acts as its owner, as when it dials (LLD-01
    §15 item 1). D5 then runs with origin `phone_refer`. `POST
    /channels/{B}/transfer_progress` reports `channel_progress`, then
    `channel_answered` or `channel_declined`.
  - **Attended:** `Replaces` names B's consult Call 2. C is re-homed
    into Call 1 (D8), C is added to `M`, A is unheld, and B and B' are
    hung up. The operation is `attended_transfer` Completed with origin
    `phone_refer`.
  - A REFER while another operation is open, or to a refused or unknown
    target, gets `channel_declined` or `channel_unavailable`, and the
    call is unchanged.
  - A `Replaces` naming another tenant's dialog is refused (INV-10).
- **Fallback (the spike fails).** The engine performs the transfer.
  Telephony reconciles from `BridgeBlindTransfer` and
  `BridgeAttendedTransfer`, using the channels' `ATSA_*` variables. A
  correlated re-entry continues the transferee's Participant, and `GET
  /bridges/{M}` is the truth for membership. An event about an unknown
  channel is logged at ERROR and triggers that call's reconcile (D15).
- **Today.** Endpoints carry the engine default (transfers allowed, no
  handling), so a desk-phone transfer key is unmanaged. Task 0.4
  records what happens on the rig. If it corrupts call state, the
  interim measure until slice 5 is projecting `allow_transfer=no`. That
  choice is recorded in the spike result, and no owner trade-off is
  involved: transfer from the console works throughout.

## D12. API contract (CC-10, CC-14)

**Placement.** The control RPCs are on `PbxService` (LLD-01 §11.1 and
§11.11, on the `PlaceCall` precedent):
- `pbx-core` authorises, resolves destinations, screens, audits and
  calls telephony's new inbound port `CallControl` (LLD-01 §11.5).
- `CallService.HoldParticipant` and `TransferParticipant` are removed in
  favour of `CallControl`. Their only callers are tests.
- `TransferCommand` takes the LLD-01 §11.5 shape (subject, actor, a
  resolved target, never a raw dial string).

**RPCs** (all take `tenant_id`; `request_id` is an optional client UUID):

| RPC | Request | Response |
|---|---|---|
| `ListMyCalls` | — | `calls[]`: `LiveCall` where the caller has a live participant |
| `GetLiveCall` | `call_id` | `LiveCall` (party or `call.control.any`) |
| `HoldCall` | `call_id`, `participant_id?`, `request_id?` | `operation_id`, `participant_state` |
| `ResumeCall` | `call_id`, `operation_id` | `participant_state` |
| `BlindTransfer` | `call_id`, `participant_id?`, `destination`, `request_id?` | `operation_id` |
| `StartConsult` | `call_id`, `participant_id?`, `destination`, `request_id?` | `operation_id`, `target_participant_id` |
| `SwapConsult` | `operation_id` | `active_side` (`CALLER`/`TARGET`) |
| `CompleteTransfer` | `operation_id` | — |
| `CancelConsult` | `operation_id` | — |
| `AddToCall` | `call_id`, `destination`, `request_id?` | `operation_id`, `participant_id` |
| `RemoveFromCall` | `call_id`, `participant_id` | — |
| `ListTransferTargets` | `query?`, `page_size`, `page_token` | `targets[]`, `next_page_token` |

- **`CallDestination`** is `{kind: EXTENSION | VOICEMAIL | QUEUE | FLOW |
  NUMBER, ref}`.
- **`LiveCall`** is `{call_id, state, direction, started_at,
  answered_at, self_participant_id?, participants[], operations[]}`:
  - a **participant** is `{participant_id, state, hold_origin, muted,
    display_name, display_number, extension_id, is_self,
    state_changed_at}`;
  - an **operation** is `{operation_id, kind, state, active_side,
    subject_participant_id, target_participant_id, destination{kind,
    ref, label}, started_at}`;
  - display values are platform values (an extension's name and number,
    or the presented number of an external party), never an engine
    endpoint.
- **`TransferTarget`** is `{kind: EXTENSION | QUEUE | FLOW, id, number,
  name, availability, has_voicemail}`. `availability` is one of:
  - `AVAILABLE`: a device is registered and the extension is in no live
    call;
  - `ON_CALL`: a Connected, OnHold or Transferring participant on the
    extension;
  - `RINGING`;
  - `AWAY`: an agent who is NOT_READY or in WRAP_UP;
  - `OFFLINE`: no device registered;
  - `UNSPECIFIED`: for queues and flows.

**Authorization (OQ-7):**
- `call.control`: the actor has a live participant on the call
  (`call_participants.principal_id`).
- `call.control.any`: SUPERVISOR and TENANT_ADMIN. This is the
  `SeesTenantCalls` audience of `calls-role-scoping` D1, and its use is
  audited.
- An actor who is neither gets `NOT_FOUND` "This call has ended or isn't
  yours.", identical to an unknown or foreign call (`calls-role-scoping`
  D3, INV-10).
- `ListTransferTargets` needs `pbx.presence.read` (LLD-03 §3.5.3).
- **Grants:**
  - AGENT gains `call.control` and `pbx.presence.read`;
  - SUPERVISOR gains `call.control`, `call.control.any` and
    `pbx.presence.read`;
  - TENANT_ADMIN already holds the wildcard.
- *Departure:* LLD-01 §11.11 said "every role that can `call.place`",
  but AGENT has no `call.place` and is the main user.

**Idempotency:**
- `HoldCall`, `BlindTransfer`, `StartConsult` and `AddToCall` take
  `request_id`. A repeat within the call's life returns the first
  answer (the same `operation_id`) without a second action.
- `HoldCall` on a subject already held by an API hold returns that
  operation (OK). *Departure:* LLD-01 §12 item 7 refused it. A phone
  hold still answers "This call is already on hold."
- `ResumeCall`, `CompleteTransfer` and `CancelConsult` on an operation
  already in that outcome return OK, without a duplicate event (LLD-01
  §14 already makes Complete idempotent). In a different terminal
  outcome they answer "This transfer has already finished." or "This
  call isn't on hold."

**Refusals** (the texts are contract, as in pbx-queues "Refusal texts
are contract"; errors never carry an engine identifier):

| Case | Code | Text |
|---|---|---|
| no permission | `PERMISSION_DENIED` | "You don't have permission to do that." |
| call, participant or operation unknown, foreign or not yours | `NOT_FOUND` | "This call has ended or isn't yours." |
| destination unknown, deleted, foreign or disabled kind | `NOT_FOUND` | "That destination doesn't exist." |
| hold a non-Connected subject | `FAILED_PRECONDITION` | "Only a connected call can be put on hold." |
| already on hold from the phone | `FAILED_PRECONDITION` | "This call is already on hold." |
| resume a phone hold | `FAILED_PRECONDITION` | "This call was put on hold from the phone. Resume it on the phone." |
| resume when not held | `FAILED_PRECONDITION` | "This call isn't on hold." |
| subject missing with 3+ parties, or yourself | `INVALID_ARGUMENT` | "Choose who to put on hold." |
| transfer a subject not Connected or OnHold | `FAILED_PRECONDITION` | "This call can't be transferred right now." |
| a transfer is open | `FAILED_PRECONDITION` | "A transfer is already in progress." |
| transfer during a conference | `FAILED_PRECONDITION` | "Transfer isn't available during a conference." |
| to yourself | `INVALID_ARGUMENT` | "You can't transfer a call to yourself." |
| refused by trial, class or fraud guard | `PERMISSION_DENIED` | "You can't transfer to that number." |
| no trunk channel or licence unit | `RESOURCE_EXHAUSTED` | "No line is free right now." |
| consult capacity (OQ-1) | `RESOURCE_EXHAUSTED` | "No line is free for the consultation. Your caller is still on the line." |
| consult or add to an application kind | `FAILED_PRECONDITION` | "Use blind transfer for voicemail, queues and menus." / "You can only add a person or a number to a call." |
| swap before the target answers | `FAILED_PRECONDITION` | "Wait for them to answer before switching." |
| complete after the caller left | `FAILED_PRECONDITION` | "The caller hung up. You're still talking to your colleague." |
| complete or cancel a finished transfer | `FAILED_PRECONDITION` | "This transfer has already finished." |
| conference full | `RESOURCE_EXHAUSTED` | "This call already has the maximum number of people." |
| remove yourself | `INVALID_ARGUMENT` | "Hang up to leave the call." |
| removal leaves nobody | `FAILED_PRECONDITION` | "Hang up the call instead." |
| lost a race | `ABORTED` | "Someone else just changed this call. Try again." |
| engine not ready or step timeout | `UNAVAILABLE` | "Calls can't be changed right now. Your call is unaffected." |
| malformed id or destination | `INVALID_ARGUMENT` | "Check the destination and try again." |

## D13. Events, audit and reporting

- **Outbox events** (subject `tenant.<id>.event.call.<action>`;
  LLD-01 §11.10, narrowed):
  - `call.held` and `call.resumed` (`participant_id`, `hold_origin`,
    `held_seconds`), and `call.hold_reminder`;
  - `call.transfer_started` (`kind`, subject, transferor, `destination
    {kind, ref}`), `call.transferred`, `call.transfer_recalled` and
    `call.transfer_failed` (`reason`);
  - `call.consult_started`, `call.consult_swapped` and
    `call.consult_cancelled`;
  - `call.participant_added`, `call.participant_add_failed` and
    `call.participant_removed`;
  - `participant.state_changed` (`from`, `to`, `left_reason`,
    `extension_id`).

  Common fields are `call_id`, `operation_id`, `occurred_at` and
  `origin`. The ids are platform ids only. Delivery is asynchronous
  (INV-06).
- **Audit.** `pbx-core` writes one `audit_logs` row, in its own
  transaction, before it calls telephony, when the actor is not a party
  (`call.control.any`) and for every `RemoveFromCall`. Hold and transfer
  of one's own call are recorded by the events and the operation rows,
  and are not audited (LLD-01 §11.10).
- **Reporting and the CDR.** Reporting reads participants and usage per
  call (D-88, D-92 deviation). Transfers and conferences therefore show
  the extra participants with their own seconds and no other change.
  `call.terminated` v2 and dispositions are `reporting-cdr-ledger`'s.
  An I test pins that the Reports detail of a transferred call lists A,
  B and C with continuous seconds for A.

## D14. Console

- **One `CallControls` component** serves the browser phone (`/phone`
  and the in-call indicator on every page) and the click-to-call
  session bar. A softphone call has no API call id, so while a SIP
  session is up the provider polls `ListMyCalls` at 1 s (D-79). It
  matches the live call in which `is_self` is a WEBRTC participant of
  the connected extension. A desk-phone call of the same person shows
  in the session bar with the same controls (AC-03.2 from the console).
- **Controls by state:**

| Server state (self) | Controls |
|---|---|
| Connected, 2 parties | Hold, Transfer, Add person, Mute, Keypad, Hang up |
| I hold the other party | Resume, held timer "On hold 0:42", Transfer, Hang up |
| Held from the phone | label "On hold from the phone", no Resume |
| Consult ringing | "Calling Maria…", Cancel, "Transfer now" (Complete, converts to blind) |
| Consulting | "Caller on hold · talking to Maria", Swap, Complete transfer, Cancel |
| After a blind transfer | the call ends for me: "Transferred to Maria" |
| Conference (3) | participant list with Remove each, Mute, Keypad, Hang up; no Hold or Transfer |
| Adding a party | "Calling Maria…" with Cancel |

- **Transfer dialog.** One search box for a name or number. Sections
  list colleagues (extensions), queues and call flows from
  `ListTransferTargets`, polled at 2 s while the dialog is open
  (AC-03.3's 3 s).
  - Each colleague row shows name, number and an availability **label
    and icon** (Available, On a call, Ringing, Away, Offline; never
    colour alone), plus a "Voicemail" secondary action.
  - A typed number is offered as "Call 0201234567".
  - Primary actions are "Transfer now" (blind) and "Talk first"
    (announced; disabled for queues, flows and voicemail, with the
    reason). Add person uses the same dialog with one action, "Add to
    call".
- **Errors.** The server's refusal text is shown inside the dialog or
  panel that caused it (`role="alert"`). "Calls can't be changed right
  now. Your call is unaffected." covers `UNAVAILABLE`. On `ABORTED` or
  `FAILED_PRECONDITION` the console refetches. Success is shown only from
  the server's resulting state (AC-10.9).
- **Accessibility (WCAG 2.2 A/AA, D-103).**
  - A polite live region announces state changes ("Call on hold",
    "Calling Maria", "Transferred to Maria", "Maria joined").
  - The target list is a combobox with a listbox (arrow keys, Enter),
    and every action is reachable by keyboard.
  - Focus returns to the trigger when a dialog closes.
  - Buttons carry state names (`aria-pressed` on Hold is not used; the
    label changes to Resume).
  - Every new B and R spec runs the shared axe fixture.
- **Permissions.** A control the role lacks is not shown (AC-10.8), and
  the server refuses it anyway.
- **The browser phone never sends its own hold or REFER.** SIP.js
  `hold`/`refer` are not used, so a browser call has exactly one
  control path.

## D15. Failure model (CC-15)

| Case | Detect | Behaviour |
|---|---|---|
| An ARI step fails or exceeds `ATSAPBX_CONTROL_STEP_TIMEOUT` (5 s, 1–15) | the gateway's error | Compensate in reverse to the last stable position. A party in conversation before the operation began is never hung up (INV-03). Answer `UNAVAILABLE`. |
| Two operations race on a call | per-call lock, unique indexes | One proceeds; the other gets `ABORTED` or the state refusal. |
| ARI websocket gap, both alive | the event stream reconnects | **Reconcile the live calls.** `GET /channels` and `GET /bridges` run; each correlated channel that is missing gets a synthesised leave (`leg_lost`); then each open operation goes through the table below. |
| Asterisk restarted | the reconnect finds none of the app's channels | Every open operation ends `Lost` (`engine_lost`), live participants become Disconnected(`engine_lost`), and calls are Terminated(`engine_lost`). The licence and trunk channels are released. |
| App restarted, engine alive | startup | The existing sweep hangs up `atsa-` channels and the app's Stasis channels, and destroys `atsa-` bridges (FL-04 does not re-adopt). It now also closes every open `call_operations` row `Lost` (`app_restart`). Durable call rows not being closed is an existing PROGRESS gap and stays. |
| `ApplicationReplaced` (D-73) | event | Not ready, no reconcile. The new owner reconciles. |
| Stale console | polling, responses | Every response carries the resulting state. `ABORTED` and `FAILED_PRECONDITION` refetch, and the console never shows success the server did not report. |

**Per-operation reconcile** (only when the parties survive; LLD-01 §22,
narrowed):

| Operation found | Engine shows | Action |
|---|---|---|
| hold Held | A out of `M` | restart MOH on A, re-arm the reminder |
| hold Recalling, or blind TargetRinging/Recalling | plan legs absent | apply the no-answer rule again (legs are never resumed) |
| blind TargetRinging | C up, not in `M` | add C to `M`, Completed |
| attended ConsultRinging/Consulting | `K` missing | cancel: B (if alive) and A back to `M` |
| attended, any | A alone, B gone | orphan recall (D4) |
| adhoc_add TargetRinging | C's legs absent | NoAnswer; release; call untouched |
| adhoc_add TargetRinging | C up, not in `M` | add C to `M`, Completed |

This change adds the reconcile on reconnect. Today none exists, so a
held or consulting call would otherwise stay live in memory after an
engine restart. Emergency calls are never ended by any of these paths
except a party actually gone.

## D16. Delivery: contract first

As pbx-queues' "Delivery: contract first":
- every slice with public API starts with an **N.0c contract task**:
  the `pbx.proto` additions, regenerated Go, OpenAPI and TS,
  `docs/API.md` rows, handlers registered answering `Unimplemented`, and
  typed MSW mocks;
- the contract is **frozen** before the backend and console tasks of
  the slice run in parallel;
- a contract change after freezing is a new N.0c' task with a review.

Slices:
0. test plan, records and spikes;
1. foundation and hold;
2. blind transfer and targets;
3. announced transfer;
4. 3-way conference;
5. desk-phone REFER, reconcile and console polish;
6. change end.

## Departures from LLD-01 (written back at task 6.3)

1. No `Parked` state or park and pickup kinds and reasons (D-107; pickup
   arrives with `pbx-pickup`).
2. Transfer targets are resolved through today's `InboundDecision`,
   `IVRResolution` and `Continue`, behind `transferTarget`, not a
   general `RingPlan` runner (D1).
3. The transfer no-answer default is the target's rule, then a
   transferor recall (OQ-2). The per-tenant mode is not built.
4. `HoldCall` on an already API-held subject is idempotent (OK), not
   `FAILED_PRECONDITION` (D12).
5. `request_id` idempotency on creating RPCs and `call_operations`
   (D3, D12).
6. Grants: `call.control` to AGENT and SUPERVISOR explicitly
   (D12). LLD-01 tied it to `call.place`.
7. The ad-hoc cap defaults to 3, range 3–5 (OQ-3). LLD-01 had a default
   of 5 and a range of 3–10.
8. No transfer during a conference (D9). LLD-01 was silent.
9. Hold MOH uses the installation `default` class until
   `pbx-moh-classes` (D4).
10. Spend and trunk release per participant (D7). LLD-03 §3.5.2 tied
    reservation to the plan.

## Spikes

| Spike | Question on Asterisk 22.11.0 | Fallback | Task |
|---|---|---|---|
| SPIKE-CC-2 | A phone's `sendonly` re-INVITE in an ARI `mixing` bridge plays MOH to the peer, in two-party native RTP and in three-party softmix. Are `ChannelHold` and `ChannelUnhold` delivered to the app? Does a WEBRTC (DTLS-SRTP, opus) peer hear it? | Platform hold of the peer on `ChannelHold` (CC-1). | 0.3 |
| SPIKE-CC-1 | Does `transfer_handling=ari-only` (the option name as LLD-01 §15 gives it, verified here) raise `ChannelTransfer` for blind and attended (`Replaces`)? Does `POST /channels/{id}/transfer_progress` reach the phone? What does today's default do with a REFER inside an ARI bridge? | Native REFER and reconcile (D11). | 0.4 |

Both run on the rig with the `deploy-sipua-1` UAs on the spare ports
(`E2E_PHONE_PORT=5090…`, HANDOFF §6). The owner's baresip phones on
5070/5071 are not needed and are not stopped. A real Yealink,
Grandstream or Fanvil handset check is an owner step at task 6.2.

## Risks

- **Generalising the runners to an originated transferee** (D5). The
  IVR, voicemail and queue runners assume the arriving channel. *Mitigation:* slice 2
  starts with a U test matrix (arriving and originated transferee × each
  program kind) and an E test for each kind.
- **The end-rule change touches every call path.** *Mitigation:* the
  existing lifecycle scenarios are kept verbatim as U tests, and the
  slice-1 gate runs the full Go e2e suite and the phone UATs
  (`uat-auto`, `uat-inbound`), not only the new tests.
- **Engine behaviour on hold and REFER is unproven** (the spikes run
  before the slices that depend on them).
- **Softmix with WEBRTC parties** (transcoding opus and G.711 in a
  three-party mix). *Mitigation:* the slice-4 E test measures RTP to
  each party, as the IVR carrier tests do.
- **Supervisor breadth before `pbx-supervision` (OQ-7).**
  *Mitigation:* every non-party action is audited.
- **Machine instability under heavy tiers** (HANDOFF §6). The heavy
  tiers run one at a time, and a tool crash is rerun before it is
  debugged.
- **Contract churn across four slices.** *Mitigation:* each slice
  freezes only its RPCs, and messages are additive.

## Owner questions

OQ-1 to OQ-7 are in proposal.md, with recommendations. The scenarios in
the delta specs follow the recommendations. Task 0.2 rewrites any
scenario whose answer differs before the affected slice starts.
