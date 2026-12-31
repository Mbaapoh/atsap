# Call control: hold, blind and announced transfer, 3-way conference

## Ownership

- Owner: Claude Code. Branch: `change/call-control` (from
  `origin/develop`), merged into `develop` by PR per slice gate or at the
  change end (docs/COLLABORATION.md §1).
- Migrations: **none reserved at propose time.** Three are expected. Each
  task that writes one reserves the next free number on the WORKBOARD at
  that task (D-100):
  - task 1.2: `call_operations`, and the participant columns
    (`left_reason`, `hold_origin`, `muted`, `state_changed_at`,
    `capacity_key`) with the state CHECK;
  - task 2.4: `placed_call_legs.participant_id`, so that a transfer
    leg's trunk channel is freed when that leg leaves;
  - task 5.1: `calls.merged_into_call_id`,
    `call_participants.rehomed_from` and, if SPIKE-CC-1 passes, the
    `ps_endpoints.transfer_handling` projection column.
- Contract files (additive only, `buf breaking` clean):
  - `api/proto/atsapbx/v1/pbx.proto`. `PbxService` gains the call-control
    RPCs, the live-call read and the transfer-target read. They are
    frozen slice by slice in tasks 1.0c, 2.0c, 3.0c and 4.0c.
  - `api/proto/atsapbx/v1/telephony.proto`: comment-only (the documented
    participant states).
- The WORKBOARD row (`call-control`) is updated by the lock commit of
  each task that reserves a migration.

## Why

The owner chose call control as the next business-priority change on
2026-12-31, ahead of the dialler (D-27 and D-45 keep predictive
dialling in R2, after power dialling and the compliance module). Hold,
blind and announced transfer and adding a third party are the
everyday actions a receptionist or agent performs on almost every
business call. Without them the platform is not yet a business phone
system:

- **BRD FBR-R1-01:** "hold, blind and announced transfer … conference";
- **PRD US-03.2:** an employee holds, transfers and adds a third party;
- **PRD US-03.3:** an employee sees who is available before
  transferring;
- **PRD AC-03.2:** hold, transfer and conference work in both
  directions between browser, desk phone and external parties;
- **PRD T-5:** per-participant identity and billable duration reflect
  continuous participation across a transfer.

Today `HoldParticipant` and `TransferParticipant` return
`ErrNotImplemented`
(`api/internal/telephony/application/service.go`), and `TransferCommand`
is a placeholder (`api/internal/telephony/ports/ports.go`). The call
ends as soon as fewer than two parties are Connected, so a held caller
would be hung up. A desk phone's own transfer key is not handled by the
platform at all: the engine's default applies, unscreened and
unrecorded.

The design already exists to the Flow Definition of Ready (D-98) in
**LLD-01 §11–§15, §18 and §22** and HLD-21 §1. D-17, D-18 and D-99 fix
the identity rules: the transferred party keeps its Participant, every
handling party is its own Participant, and the call's main bridge is
never replaced. D-95 fixes originate-and-swap instead of ARI
`redirect`. This change delivers that design, narrowed to R1.0 after
D-107 (no park, no lamps).

## What Changes

- **Hold and resume.** A party to a call (or a supervisor or tenant
  administrator) puts the other party on hold:
  - the held party leaves the main bridge and hears music on hold on
    its own channel (D-99; no extra bridge);
  - the holder hears silence, with a reminder tone every 120 s;
  - the participant becomes `OnHold`, which stays billable;
  - resume puts the party back in the same bridge, with the same
    participant and unbroken usage.

  A desk phone's own hold key (SIP re-INVITE) is handled by the
  engine, which plays music on hold to the peer. The platform records
  it from ARI `ChannelHold` and `ChannelUnhold` (SPIKE-CC-2 confirms
  this, and the fallback is a platform hold). If the holder hangs up,
  the platform rings the holder back, then follows their no-answer
  rule. A caller is never left on music with nobody behind it.
- **Blind transfer.** Originate-and-swap inside the same call (D-95).
  - **Targets:** an extension, an extension's voicemail, a queue, a call
    flow, or a dialled number (an extension number, an external number,
    or an emergency number with the INV-01 bypass).
  - **Screening:** an external number gets exactly a placed call's
    screening, as if the transferor had dialled it: the dial plan, the
    trial rule (D-111), the transferor's outbound class (D-82), the
    fraud guard (D-85), a trunk channel (D-80), and the BR-06
    presentation.
  - **No answer:** the target's own no-answer rule, otherwise a recall
    of the transferor (owner question OQ-2).
  - **Identity:** the same call. The transferee keeps its Participant,
    the transferor leaves with `transferred`, and the target is a new
    Participant (D-99, T-5).
- **Announced (attended) transfer.**
  - The caller is held while the transferor talks to the target in a
    consult bridge on the same call.
  - The transferor can swap between the two, complete or cancel.
  - If the target does not answer within 30 s, refuses or hangs up, the
    transferor is back with the caller automatically.
  - If the transferor hangs up mid-consult, the transfer completes
    (drop-completes, FreePBX and 3CX parity).
  - If the caller hangs up mid-consult, the transferor and the target
    keep talking.
- **3-way conference (ad hoc).** A party adds a person or a number to
  the call's own mixing bridge. The engine switches to softmix by itself,
  so no bridge upgrade is needed.
  - Only the initiator hears ringback while the new party rings.
  - A party can be removed.
  - When the initiator leaves, the others continue.
  - The cap for R1.0 is 3 parties (owner question OQ-3).
- **Desk-phone transfer keys (SIP REFER).** The platform handles REFER
  rather than the engine (LLD-01 §15 primary path, with endpoints set to
  `transfer_handling=ari-only` after SPIKE-CC-1). The `Refer-To` target
  is resolved like a dialled number, and the same transfer runs with
  origin `phone_refer`. An attended REFER with `Replaces` merges the
  phone's consult call into the original call. Native REFER with
  reconcile is the fallback if the spike fails.
- **Operation record.** Every multi-step action is one `call_operations`
  row: `hold`, `blind_transfer`, `attended_transfer` or `adhoc_add`.
  Partial unique indexes make "two transfers at once" impossible.
  Terminal outcomes are immutable (INV-08). Events are written in the
  same transaction as the state through the outbox.
- **End rule.** "Fewer than two Connected ends the call" is replaced by
  LLD-01 §11.2's rule. A held party, a transferee waiting on a ringing
  target, or a pending consult keeps the call alive. An emergency call is
  never ended by a call-control timer (INV-01).
- **API** (`PbxService`, LLD-01 §11.11, on the `PlaceCall` precedent):
  - the control RPCs: `HoldCall`, `ResumeCall`, `BlindTransfer`,
    `StartConsult`, `SwapConsult`, `CompleteTransfer`, `CancelConsult`,
    `AddToCall` and `RemoveFromCall`;
  - `ListMyCalls` and `GetLiveCall`, so a browser phone learns its call
    and the console shows live control state;
  - `ListTransferTargets`, a directory with availability (registered,
    on a call, ringing, away, offline) for US-03.3, polled within
    AC-03.3's 3 s.

  Permissions: `call.control` for a call's live parties (AGENT,
  SUPERVISOR, TENANT_ADMIN), with no control of a call one is not on
  in R1.0 (D-112); and `pbx.presence.read`. Requests are
  idempotent: a client `request_id` on creating RPCs, and state-based
  idempotency on resume, complete and cancel.
- **Console.**
  - The browser phone and the click-to-call session bar share one set
    of in-call controls: Hold or Resume, Transfer, Add person, Mute,
    Keypad and Hang up.
  - A transfer dialog has a searchable target list with availability
    labels (text, not colour only) and two actions: "Transfer now"
    (blind) and "Talk first" (announced).
  - A consult panel offers Swap, Complete transfer and Cancel.
  - A conference participant list offers Remove.
  - The server's refusal texts are shown in place, and state changes
    are announced to screen readers. Every B and R spec runs axe
    (D-103).
- **Failure model** (LLD-01 §22, narrowed):
  - every ARI step has a 5 s step timeout and compensates back to the
    last stable position (INV-03);
  - on an ARI reconnect, the live calls are reconciled against the
    engine's channels, and each open operation is resolved by the
    reconcile table;
  - after an engine restart, every open operation is `Lost`;
  - the app-restart sweep also closes open operation rows.

## Owner questions

Each has a recommendation. Task 0.2 records the answers as the next
free D-number (expected D-112). None blocks task 0.1 or the spikes.
**Answered 2026-12-31 (D-112).** The owner asked for the industry-standard answer for a 2026 PBX or UC system (Teams Phone, Zoom Phone, RingCentral, Webex Calling, 3CX, Genesys). OQ-1 to OQ-6 are answered as recommended below. OQ-7 is answered **no**: in R1.0 only a call's own parties control it; supervisor take-over comes with `pbx-supervision`, scoped to the supervisor's queues and audited, as contact-centre platforms do.

| # | Question | Recommendation | Needed before |
|---|---|---|---|
| OQ-1 | Does a consult leg, or a third party in a conference, take a licence channel? (LLD-01 OD-CC-1) Does it count against a trial's concurrent-call limit (D-111 DT-15)? | **Licence: yes,** one channel each, released when that leg leaves (3CX counts a consult as a call). A refusal reads "No line is free for the consultation. Your caller is still on the line." and the call is untouched. **Trial limit: no.** It counts calls, and a consult or added party is part of the same call. Emergency targets are exempt from both. | slice 3 |
| OQ-2 | What does an unanswered blind transfer do? (OD-CC-3) | The **target's own no-answer rule** (for an extension, its voicemail when it has a mailbox; 3CX behaviour). When the target has no rule, **ring the transferor back for 20 s**, then play an announcement and end. There is no per-tenant setting in this change. | slice 2 |
| OQ-3 | What is the maximum number of parties in an ad-hoc conference in R1.0? (LLD-01 default 5) | **3**, the approved "3-way" scope and US-03.2's "add a third party". The installation can raise it to 5 (`ATSAPBX_CONFERENCE_ADHOC_MAX`). Larger meetings are conference rooms (`pbx-conference-rooms`). | slice 4 |
| OQ-4 | May two external parties stay bridged after the internal party leaves? This happens when an external caller is blind-transferred to an external number, or when the initiator leaves a conference of two external parties. It is a toll-fraud trade-off. | **Allow**, governed by the transferor's outbound class (D-82), the fraud guard's spend caps and anomaly suspension (D-85) and the trial block (D-111). This is standard "transfer to my mobile" behaviour. No extra rule, and the leg's spend is rated (design D7). | slice 2 |
| OQ-5 | Should there be a forced maximum hold time that recalls even while the holder is still on the line? (OD-CC-2) | **Off.** A reminder tone reaches the holder every 120 s (`ATSAPBX_HOLD_REMINDER`, 0 turns it off). 3CX and FreePBX do not force one. | slice 1 |
| OQ-6 | Should in-call DTMF transfer codes (`*2`, `##`) exist? (OD-CC-4) | **Off in R1.0.** Phones use their transfer key (REFER, slice 5), and browsers use the console. | slice 5 |
| OQ-7 | May a supervisor control any call of the tenant before `pbx-supervision` scopes supervisors to their queues? | **Yes, audited.** It is the same audience that already sees every tenant call (`calls-role-scoping` D1), and LLD-01 §11.11 grants it. `pbx-supervision` narrows it later. | slice 1 |

## Capabilities

### New Capabilities

- `telephony-core/call-control`: how hold, resume, blind and attended
  transfer, ad-hoc conference and phone REFER are executed. It covers
  the operation record, the orphan-hold recall and the failure rules.
- `pbx-core/call-control`: the public control API, who may control a
  call, destination resolution, refusals, idempotency, the live-call
  view, transfer targets with availability, and audit.
- `console/call-controls`: the in-call controls, the transfer dialog,
  the consult panel and the conference list, with their texts,
  accessibility and permission rules.

### Modified Capabilities

- `telephony-core/call-lifecycle`:
  - "Call ends when the last connected participant leaves" becomes
    LLD-01 §11.2's end rule;
  - "Per-participant, per-second usage while connected" becomes
    "while live" (`OnHold` and `Transferring` stay billable, T-5).
- `pbx-core/call-placement` (ADDED requirements): an external number
  reached by transfer, consultation or an added party is screened like
  a placed call, and its spend and trunk channel follow that leg.

## Impact

- **Specs:** three new capabilities and two deltas, above.
- **Database:** three migrations, each taking the next free number at
  its task (Ownership). There is no data migration: no row ever stored a
  retired state name (LLD-01 §11.2).
- **Code:**
  - `telephony`:
    - **domain:** the participant transition table, the `left_reason`
      list, `EndDecision`, and the per-kind operation state machines;
    - **ports:** the `CallControl` inbound port replaces the
      `HoldParticipant`/`TransferParticipant` stubs, `TransferCommand`
      takes the LLD shape, and `InboundRequest` gains `Purpose`;
    - **application:** hold, the orphan recall, blind, attended, ad hoc,
      REFER, and the reconnect reconcile;
    - **acl:** channel MOH, ringback, `ChannelHold`, `ChannelUnhold` and
      `ChannelTransfer` translation, and a main bridge named
      `atsa-m-<call>`;
    - **postgres:** the operation store.
  - `pbx`:
    - authorization, transfer-target resolution and external screening,
      reusing placement's functions;
    - per-leg spend and trunk release;
    - audit;
    - `ListTransferTargets`, built from registration, `LiveCalls` and
      agent state;
    - the `transfer_handling` projection.
  - `identity`: `DefaultPermissions` gains `call.control` and
    `pbx.presence.read`.
  - Proto, OpenAPI and the TS clients.
  - `console/src/features/softphone` and `features/calls`: a shared
    `CallControls`, `TransferDialog`, `ConsultPanel` and
    `ConferenceList`.
- **Docs:**
  - the D-number recording the owner answers (task 0.2);
  - LLD-01 §11–§15, §18 and §22 marked as built, with this design's
    departures;
  - HLD-20 PB-08, PB-09, PB-10 and PB-13 rows;
  - a new `docs/uat/call-control.md`;
  - `docs/API.md`;
  - PROGRESS and HANDOFF.
- **Decisions:** works within D-17, D-18, D-19, D-27, D-45, D-79, D-80,
  D-82, D-85, D-88, D-95, D-97, D-99, D-103, D-104, D-107 and D-111,
  and re-decides none of them. LLD-01 departures are listed in design.md
  ("Departures from LLD-01"). None contradicts a D-number.
- **No new dependency.** ARI over the existing client, SIP.js 0.21.2
  (D-81), and no new console library.

## Out of scope (with where it goes)

- **Call park and BLF lamps:** dropped from R1.0 (D-107).
- **Drag-to-transfer and wallboards:** R2 (PRD §5 line 94, D-97).
- **Live listen, whisper and barge:** FBR-R1-18, `pbx-supervision`
  (LLD-01 §20, LLD-03 §3.17).
- **Predictive dialling:** R2 (D-27, D-45).
- **Call pickup (PB-12):** `pbx-pickup` (LLD-01 §17, LLD-03 §3.9).
- **Conference rooms with PINs:** `pbx-conference-rooms` (LLD-01 §18
  rooms, LLD-03 §3.11). This change ships ad-hoc only.
- **Ring groups as a transfer target:** enabled automatically when
  `pbx-ring-groups` ships the destination kind (D-91 registry).
- **Tenant music-on-hold classes:** `pbx-moh-classes` (LLD-03 §3.15).
  Hold uses the installation's `default` class until then.
- **Call waiting and automatic hold on answering a second call:** the
  browser phone has one call at a time (LLD-01 §19, later).
- **Caller-ID choice per call (PB-24):** `pbx-caller-id`. A transfer
  presents what the transferor's own outbound call presents, through the
  same function, so PB-24 applies to transfers when it ships.
- **Recording continuity:** LLD-09. The main bridge is kept, so a future
  bridge recording is continuous without change.
- **Re-adopting live calls after an app restart (FL-04):** unchanged,
  and the startup sweep still ends them.
