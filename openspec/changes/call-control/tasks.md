# Tasks: call control (hold, blind and announced transfer, 3-way conference)

**Planning only. Nothing below starts until the owner approves the
proposal and answers (or delegates) OQ-1 to OQ-7.**

Shift-left cadence (D-93, `docs/TESTING.md` §8). Each task is one
commit, pushed after its gates pass. Lock the task on
`docs/WORKBOARD.md` before starting, and release the lock on push.

1. `qa-engineer` writes the task's tests (named in `coverage.md`) and
   shows them failing.
2. `implementer` makes them pass and runs the fast tiers: lint, unit,
   the affected integration package on `atsapbx_test_<agent>`, wire, and
   console vitest with lint and typecheck.
3. `code-reviewer` approves (`VERDICT: approve`).
4. The main session ticks the task with its evidence (the test names
   that passed, the commands, coverage), commits and pushes.

**Migrations.** A task that writes one reserves **the next free number
on the WORKBOARD at that task** (D-100) in its lock commit. No number is
written here.

**Contract first** (design D16). Each slice with public API starts with
an **N.0c** task:
- the `pbx.proto` additions only;
- regenerated Go, OpenAPI and console TS;
- `docs/API.md` rows;
- handlers registered and answering `Unimplemented`;
- typed MSW mocks;
- `buf breaking` clean.

The contract is frozen before that slice's backend and console tasks run
in parallel.

**Slice gate.** Each slice ends with a separate gate task. It runs:
- full Go integration (`-p 1`, both URLs on the scratch database,
  `-timeout 30m`);
- the slice's e2e after `mise exec -- make rig-restore`, each command
  under `flock /tmp/atsapbx-rig.lock`, with the spare ports
  `E2E_PHONE_PORT=5090 E2E_CARRIER_PORT=5091 E2E_AGENT_A_PORT=5092
  E2E_AGENT_B_PORT=5093`;
- the slice's console B and R specs (axe, D-103);
- race (the HANDOFF §6 container recipe);
- lint, `make secrets` and `./scripts/check-docs.sh`.

The owner's baresip phones on 5070/5071 are never stopped without the
owner's consent.

**Tiers**

| Tier | What it is |
|---|---|
| U | Go unit (fake gateway, memstore) |
| I | Go integration, scratch database only |
| W | Connect handlers over `httptest` |
| E | Go e2e on the rig (Asterisk 22.11.0, the `deploy-sipua-1` UAs, the carrier simulator), RTP measured |
| C | console component (vitest, Testing Library, MSW) |
| B | Playwright with mocked transport (axe) |
| R | Playwright on the rig API (`*.rig.spec.ts`, axe) |
| K | configuration check (`pbx reconcile` drift on the projected column; `buf breaking`) |
| A | UAT `docs/uat/call-control.md`: real handsets and browsers. **OWNER STEP.** |
| S | staging with a real carrier, both directions. **OWNER STEP, with the owner's consent and number.** |

X (an outside probe) is not used: no port or exposure changes.

## 0. Test plan, records and spikes

- [ ] 0.1 `coverage.md` and `acceptance.md` reviewed against the final
  delta specs (qa-engineer, product-owner):
  - every scenario is mapped to tiers and named tests (101 scenarios,
    checked by script);
  - the gaps carry reasons;
  - the identifiers the plan relies on still exist (`lockCall`,
    `ensureBridge`, `CreateBridgeWithID`, `RemoveChannelFromBridge`,
    `InboundRouter.Continue`, `IVRResolution`, `placed_call_legs`,
    `watchUsage`, `checkOutboundClass`, `checkFraudGuard`,
    `trialRouting`, `SeesTenantCalls`, `DefaultPermissions`).

  No code. Tier: —.
- [ ] 0.2 Records:
  - the owner's answers to OQ-1 to OQ-7 as the next free D-number
    (expected D-112), with the alternatives;
  - every delta-spec scenario whose answer differs from the
    recommendation, rewritten before its slice;
  - LLD-01's status line ("§11–§15, §18 ad hoc, §22 in delivery by
    `call-control`");
  - HLD-20 PB-08, PB-09, PB-10 and PB-13 rows marked "In delivery".

  `make docs`. No code. Tier: —.
- [ ] 0.3 **SPIKE-CC-2** on the rig: a sipua UA holds by re-INVITE
  (`sendonly`) in an ARI `mixing` bridge, two-party (native RTP) and
  three-party (softmix), with a G.711 peer and a WEBRTC/opus peer.
  - Record whether the peer hears MOH (RTP energy measured as in the
    IVR carrier tests).
  - Record whether `ChannelHold` and `ChannelUnhold` reach the app, and
    the event payloads.
  - Choose the primary or fallback path of design D4.

  The result goes in `design.md` "Spike results". No product commit
  beyond the note and a throwaway test harness under `api/internal/telephony/e2e/spike_*` (deleted
  or kept as the E test of 1.4). Tier: E.
- [ ] 0.4 **SPIKE-CC-1** on the rig:
  - Does `transfer_handling=ari-only` (verify the option name on
    22.11.0) raise `ChannelTransfer` for a blind REFER and for an
    attended REFER with `Replaces`?
  - Does `POST /channels/{id}/transfer_progress` reach the UA?
  - What does today's default do with a REFER inside an ARI bridge?

  Record, choose the primary or fallback path of design D11, and decide
  the interim `allow_transfer=no` if today's default corrupts call
  state. Tier: E.

## 1. Slice: foundation and hold

- [ ] 1.0c **Contract (slice 1).**
  - `pbx.proto`: `ListMyCalls`, `GetLiveCall`, `HoldCall`, `ResumeCall`;
    the messages `LiveCall`, `LiveParticipant`, `CallOperation` and
    `CallDestination` (all kinds declared, used from slice 2); the enums
    `OperationKind`, `OperationState`, `HoldOrigin` and `ActiveSide`;
    `request_id` fields.
  - `telephony.proto` comment-only (the documented participant states).
  - Regenerated Go, OpenAPI and TS; `docs/API.md` rows; handlers
    `Unimplemented`; MSW mocks with the refusal texts of design D12.

  Tier: W (every RPC is mounted, answers `Unimplemented`, and no
  response field can carry an engine identifier).
- [ ] 1.1 Domain (`telephony/domain`, pure, 100 % covered):
  - `NextParticipantState` (LLD-01 §11.2 without park and pickup);
  - `LeftReason` with an exhaustive switch, and `HoldOrigin`;
  - `(*Call).Hold/Resume`, which never touch `AnsweredAt`;
  - `EndDecision` replacing `connectedCount() < 2`;
  - `NextOperationState(hold, …)`.

  The existing lifecycle scenarios stay green unchanged. Tier: U.
- [ ] 1.2 Migration (reserve the next free number on the WORKBOARD at
  this task):
  - `call_operations` (design D3: four kinds, the origin set, the
    per-kind CHECKs, `request_id`, the partial unique indexes, RLS
    `ENABLE`/`FORCE`, grants);
  - `call_participants`: `left_reason` (backfilled `normal`),
    `hold_origin`, `muted`, `state_changed_at` and `capacity_key`, with
    the state CHECK and the `left_reason` CHECK.

  The store gains `SaveCallWithOperation` (participants, operation and
  outbox in one transaction) and operation reads.

  I tests:
  - the unique open-subject and open-transfer indexes;
  - a terminal outcome is immutable;
  - RLS hides another tenant's operation;
  - down and up are re-runnable.

  Tier: I.
- [ ] 1.3 ACL and `MediaGateway`:
  - `StartChannelMOH`/`StopChannelMOH`, `StartRinging`/`StopRinging`,
    and `PlayToChannel` for the reminder and error tones;
  - the main bridge created as `atsa-m-<call_id>` (`CreateBridgeWithID`);
  - a per-step timeout of `ATSAPBX_CONTROL_STEP_TIMEOUT`;
  - the event loop translates `ChannelHold`/`ChannelUnhold` (per the
    0.3 result).

  The mediatest conformance suite gains the new primitives. Tiers: U,
  E (contract test against the rig's ARI).
- [ ] 1.4 Application:
  - `CallControl` port (LLD-01 §11.5 shape); the
    `HoldParticipant`/`TransferParticipant` stubs removed;
  - `Hold` and `Resume` under the call lock, with D4's compensation;
  - the reminder timer (`ATSAPBX_HOLD_REMINDER`);
  - phone hold from `ChannelHold`/`ChannelUnhold` (0.3 path), including
    mute with three or more parties;
  - the orphan-hold recall: the extension 20 s, then `Continue` to its
    no-answer rule, then goodbye with `hold_abandoned`; an emergency
    call keeps recalling;
  - the startup sweep closes open operations `Lost`/`app_restart`;
  - events `call.held`, `call.resumed`, `call.hold_reminder` and
    `participant.state_changed`.

  Tiers: U (fake gateway: every scenario of the hold, desk-phone hold
  and orphan requirements, and the lifecycle end-rule scenarios), I.
- [ ] 1.5 pbx and API (implements 1.0c):
  - authorization (`call.control` as a live party, `call.control.any`);
    `NOT_FOUND` for not-mine;
  - the audit of non-party actions;
  - `HoldCall`/`ResumeCall` with `request_id` and idempotent repeats;
  - `ListMyCalls`/`GetLiveCall` built from telephony's live snapshot and
    pbx display names;
  - identity `DefaultPermissions`: AGENT gains `call.control` and
    `pbx.presence.read`; SUPERVISOR gains `call.control`,
    `call.control.any` and `pbx.presence.read`;
  - refusal mapping per design D12.

  Tiers: U, W, I (the audit row, the permission matrix).
- [ ] 1.6 Console (against 1.0c and MSW, in parallel with 1.1–1.5):
  - `CallControls` in `features/softphone` (`/phone`, the in-call
    indicator) and in the `CallSessionBar`;
  - the browser call matched through `ListMyCalls` (1 s poll while a SIP
    session is up);
  - Hold and Resume, the hold timer, "On hold from the phone";
  - refusal texts in place; the live region;
  - controls hidden without the permission;
  - SIP.js `hold` never called (a spy test).

  Tiers: C, B.
- [ ] 1.7 **Slice-1 gate.**
  - E, with RTP measured:
    - an API hold of a browser party and of a sipua party: MOH on the
      held side, silence on the holder;
    - resume restores two-way audio;
    - a sipua re-INVITE hold;
    - holder hangs up → recall → voicemail;
    - usage continuity in the database.
  - R `call-controls.rig.spec.ts`: hold and resume between two browser
    phones.
  - Because the end rule changed: the **full Go e2e suite**, plus
    `make uat-auto` and `make uat-inbound`, on spare ports or with the
    owner's consent for 5070/5071.
  - Full I, race, lint, and B and R axe.

  Tiers: E, R.

## 2. Slice: blind transfer and transfer targets

*Starts after the owner answers OQ-2 and OQ-4.*

- [ ] 2.0c **Contract (slice 2).** `pbx.proto`: `BlindTransfer`,
  `ListTransferTargets`, `TransferTarget` and `Availability`;
  regenerated code, `docs/API.md`, `Unimplemented` handlers and MSW
  mocks. Tier: W.
- [ ] 2.1 Domain:
  - `NextOperationState(blind_transfer, …)`;
  - `(*Call).BeginBlindTransfer/TargetAnswered/RecallAnswered/FailTransfer`;
  - the transferee's `AnsweredAt` untouched; the conference guard (3+
    live parties refuse).

  Tier: U.
- [ ] 2.2 pbx resolution and screening (design D6):
  - `Purpose` on the router path;
  - the destination kinds extension, voicemail, queue, flow and number
    (via `ResolveDestination` with the emergency set first);
  - self and disabled kinds refused;
  - an external target goes through `trialRouting`, then
    `checkOutboundClass` of the replaced internal party, then
    `checkFraudGuard`, then `reserveTrunk`;
  - emergency sets `BypassScreening` in `pbx/application` only (the
    archtest still passes);
  - the presentation through placement's function (BR-06);
  - `transferTarget` as the narrow resolved type.

  Tiers: U, I (each refusal leaves no reserved leg).
- [ ] 2.3 Telephony blind execution (design D5):
  - B removed and hung up; the transferee's ringback;
  - C originated with the ring time; on answer, into `M`;
  - program targets (voicemail, queue, flow) hand the transferee over;
    the runners are generalised from the arriving channel to any live
    participant's channel;
  - the no-answer rule via `Continue`, then the transferor recall
    (OQ-2), then the announcement with `transfer_failed`;
  - the transferee leaving cancels C; the emergency path recalls;
  - events.

  Tiers: U (the matrix of arriving and originated transferee × each
  target kind), I.
- [ ] 2.4 Migration (reserve the next free number on the WORKBOARD at
  this task): `placed_call_legs.participant_id`.
  - `legEnded` releases a leg when its participant left;
  - `CallOutcome.Legs` carries the participant id;
  - `watchUsage` rates a transfer leg by participant (design D7).

  Tiers: I (a channel is freed while the call continues; only the
  external leg's time is rated).
- [ ] 2.5 API (implements 2.0c):
  - `BlindTransfer` with `request_id`;
  - `ListTransferTargets` (`pbx.presence.read`): registration, live
    calls (`LiveCalls`), agent state and voicemail flag; search and
    paging; tenant-only.

  Tiers: W, I (availability matrix, no cross-tenant entry).
- [ ] 2.6 Console (against 2.0c, in parallel with 2.1–2.5):
  - `TransferDialog` with the combobox, the 2 s targets poll,
    availability labels and icons, the typed number, "Transfer now",
    "Voicemail", and "Talk first" shown disabled until slice 3;
  - "Transferred to …" on completion;
  - refusals in the dialog.

  Tiers: C, B.
- [ ] 2.7 **Slice-2 gate.** E:
  - blind to a sipua extension (A and C connected; B `transferred`;
    usage continuity checked in `usage_seconds`);
  - to an unanswering extension with a mailbox (voicemail greeting
    heard);
  - to no rule (transferor recall);
  - to a queue (MOH heard, agent offered);
  - to a flow (first prompt);
  - to an external number through the carrier simulator (spend rated
    from the leg's answer; trunk channel released at its leave);
  - a class-refused external (call untouched);
  - transferee hangs up while the target rings (no orphan channel);
  - a click-to-call originated party transferred.

  R: browser to browser blind transfer with the picker. Full I, race,
  lint, and B and R axe. Tiers: E, R.

## 3. Slice: announced transfer

*Starts after the owner answers OQ-1.*

- [ ] 3.0c **Contract (slice 3).** `pbx.proto`: `StartConsult`,
  `SwapConsult`, `CompleteTransfer` and `CancelConsult`; regenerated
  code, `docs/API.md`, `Unimplemented` handlers and MSW mocks. Tier: W.
- [ ] 3.1 Domain: `NextOperationState(attended_transfer, …)`, covering
  every row of LLD-01 §14:
  - the conversion to blind in one step (attended row ended first);
  - the transferor leaving under drop-completes;
  - the transferee leaving;
  - the target refusing, not answering or leaving.

  Tier: U.
- [ ] 3.2 Telephony attended execution:
  - `K` as `atsa-k-<operation>`; the transferee on consult hold;
  - the consult originate with the 30 s timeout; swap; complete;
    cancel;
  - drop-completes (`ATSAPBX_TRANSFER_DROP_COMPLETES`, default on);
  - the OQ-1 licence unit (`<call_id>/<participant_id>`, released on
    leave; a refusal leaves no operation, `K`, originate or unit);
  - compensation in reverse on a failed step;
  - events.

  Tiers: U, I.
- [ ] 3.3 API (implements 3.0c): the four RPCs, idempotent Complete and
  Cancel, refusals per design D12, and endpoint-only destinations.
  Tier: W.
- [ ] 3.4 Console (against 3.0c, in parallel): `ConsultPanel` (ringing:
  Cancel and "Transfer now"; consulting: Swap, Complete transfer and
  Cancel); the "didn't answer" and "caller hung up" states; "Talk
  first" enabled. Tiers: C, B.
- [ ] 3.5 **Slice-3 gate.** E:
  - consult, complete (A and C in the same `M`);
  - swap twice (MOH alternates, measured);
  - the target does not answer for 30 s (auto-resume);
  - the target hangs up; the transferee hangs up (B and C continue);
  - the transferor hangs up while consulting (completes) and while
    ringing (becomes blind);
  - the licence at capacity (refused, call untouched);
  - consult to an external number through the carrier simulator.

  R: browser consult, swap and complete. Full I, race, lint, and B and
  R axe. Tiers: E, R.

## 4. Slice: 3-way conference

*Starts after the owner answers OQ-3.*

- [ ] 4.0c **Contract (slice 4).** `pbx.proto`: `AddToCall` and
  `RemoveFromCall`; regenerated code, `docs/API.md`, `Unimplemented`
  handlers and MSW mocks. Tier: W.
- [ ] 4.1 Domain: `NextOperationState(adhoc_add, …)`, the cap check
  (`ATSAPBX_CONFERENCE_ADHOC_MAX`), `Kick`, and the last-party guard.
  Tier: U.
- [ ] 4.2 Telephony:
  - originate C, with ringback to the initiator only;
  - on answer, into `M` (softmix by the engine);
  - NoAnswer with `beeperr`; the initiator leaving keeps C ringing;
  - everyone else leaving cancels;
  - remove with `kicked`;
  - the OQ-1 licence unit;
  - events.

  Tiers: U, I.
- [ ] 4.3 API (implements 4.0c): `AddToCall` with `request_id`;
  `RemoveFromCall` with the audit row; refusals. Tiers: W, I.
- [ ] 4.4 Console (against 4.0c, in parallel): Add person through the
  dialog's "Add to call"; `ConferenceList` with Remove; Hold and
  Transfer hidden in a conference; full-cap text. Tiers: C, B.
- [ ] 4.5 **Slice-4 gate.** E:
  - three-way between a browser (opus), a sipua (G.711) and the carrier
    simulator; each party hears the other two (RTP energy per
    direction);
  - add unanswered (call untouched);
  - the initiator leaves (the others continue);
  - remove;
  - the cap refuses a fourth.

  R: browser adds and removes. Full I, race, lint, and B and R axe.
  Tiers: E, R.

## 5. Slice: desk-phone transfer keys, reconcile and console polish

*Starts after SPIKE-CC-1 (0.4) and the owner's answer to OQ-6.*

- [ ] 5.1 Migration (reserve the next free number on the WORKBOARD at
  this task):
  - `calls.merged_into_call_id`, `call_participants.rehomed_from`;
  - if 0.4 passed, `ps_endpoints.transfer_handling`;
  - the pbx projector writes `ari-only` on extension endpoints, in the
    extension's transaction (D-47), and `pbx reconcile` checks it for
    drift.

  Tiers: I, K (reconcile reports no divergence after `--fix` on the
  rig).
- [ ] 5.2 Telephony REFER (design D11):
  - `ChannelTransfer` → blind (the extension's class, origin
    `phone_refer`, `transfer_progress`) or attended with `Replaces`
    (re-home C from Call 2 into Call 1, LLD-01 §11.6; Call 2 merged);
  - declined or unavailable answers;
  - another tenant's `Replaces` refused;
  - or, on the fallback path, reconcile from `BridgeBlindTransfer` and
    `BridgeAttendedTransfer` with correlated re-entry.

  Tiers: U, I (re-home usage continuity).
- [ ] 5.3 Reconcile on ARI reconnect (design D15):
  - synthesised leaves for missing channels;
  - the per-operation table;
  - an engine restart → `Lost`/`engine_lost`, with the licence and
    trunk channels released.

  Tiers: U (every table row), E (fault-injected: the websocket dropped
  10 s while a target answers; the engine restarted with a held and a
  consulting call).
- [ ] 5.4 Console polish:
  - the session bar shows the person's live desk-phone call with the
    same controls;
  - the in-call indicator on other pages shows hold, consult and
    conference state;
  - a keyboard-only walk;
  - state announcements reviewed with a screen reader in the B spec's
    accessibility snapshot.

  Tiers: C, B, R.
- [ ] 5.5 **Slice-5 gate.** E:
  - sipua blind REFER;
  - attended REFER with `Replaces` (usage continuous across the merge);
  - REFER to a class-refused number (declined, call unchanged);
  - the reconcile faults of 5.3.

  R: a desk-phone call controlled from the console. Full I, race, lint,
  and B and R axe. Tiers: E, R, K.

## 6. Change end

- [ ] 6.1 Full tiers (qa-engineer):
  - full Go e2e (`-timeout 60m`, spare ports, `E2E_DISRUPTIVE=1` for the
    restart tests);
  - `make console-check`, `make quality`, `make coverage-ratchet`
    (floors only rise), `make secrets`;
  - the phone UATs (`uat-auto`, `uat-placement`, `uat-inbound`) with the
    owner's consent for 5070/5071;
  - `docs/uat/call-control.md` written: the AC-03.2 matrix of hold,
    blind, announced and conference × browser, desk phone and external,
    in both directions.

  Every result line goes in `coverage.md`.
- [ ] 6.2 Product-owner acceptance as the PRD personas (employee,
  receptionist, agent, supervisor): a verdict per row of
  `acceptance.md`.
  - **OWNER STEP (A):** the UAT on the owner's handsets. The owner's
    baresip phones, and a Yealink, Grandstream or Fanvil desk phone if
    available, are used only with the owner's consent and stopped and
    restarted as HANDOFF §6 says. This covers the desk-phone hold and
    transfer keys and the browser.
  - **OWNER STEP (S):** on staging with the owner's real carrier
    number, an inbound carrier caller is held, blind-transferred and
    consult-transferred to an external number, and a conference with an
    external party, both directions. Spend in the ledger is checked
    afterwards.
- [ ] 6.3 Docs (docs-steward):
  - LLD-01 §11–§15, §18 and §22 marked as built, with design.md's
    "Departures from LLD-01" written back;
  - LLD-03 §3.5.1 and §3.5.3 aligned (the `Purpose` and the grants);
  - HLD-16 §4, HLD-21 §1 and HLD-20 PB-08, PB-09, PB-10 and PB-13 rows
    marked Done;
  - `docs/API.md`;
  - PROGRESS (Done row, gaps: the Reports disposition, call rows not
    closed on app restart, supervisor scoping) and HANDOFF (§1 row 4
    done, any new rig traps);
  - the DECISIONS entry of 0.2 amended with as-built notes;
  - the WORKBOARD row released;
  - `make docs` and `openspec validate --specs --strict`, then
    `/opsx:archive`.
