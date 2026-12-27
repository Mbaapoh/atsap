# Tasks: queues

Shift-left cadence (D-93, `docs/TESTING.md` §8). Each task is one
commit, pushed after its gates pass:

1. `qa-engineer` writes the task's tests and shows them failing.
2. `implementer` makes them pass and runs the fast tiers (lint, unit, the
   affected integration package on `atsapbx_test`, wire, and console
   vitest with lint).
3. `code-reviewer` approves.
4. The main session ticks, commits and pushes.

Each section ends with a **separate slice-gate task**. The gate runs:

- full Go integration (`-p 1`, `DATABASE_URL` and `ENGINE_DATABASE_URL`
  both on `atsapbx_test`);
- the slice's e2e after `mise exec -- make rig-restore`;
- the slice's console B and R specs (axe, D-103);
- race (§6 container recipe).

The test plan is `coverage.md`, and the acceptance map is
`acceptance.md`.

Tiers:

| Tier | What it is |
|---|---|
| U | Go unit |
| I | Go integration (`atsapbx_test` only) |
| W | RPC wire |
| E | Go e2e on the rig |
| C | console component (vitest) |
| B | Playwright with mocked transport |
| R | Playwright on the rig API (`*.rig.spec.ts`) |
| A | UAT |

**Owner questions: decided (D-104, 2026-12-26), option (a) of each.** No
task is blocked. 1.2 adds `UNIQUE (tenant_id, id)` on `principals`
idempotently (OQ-3); 6.2 judges AC-03.18, now in the PRD (OQ-4). Starts
after `calls-role-scoping`.

## 0. Test plan and spikes

> Migration numbers renumbered 2026-12-26 (+2): 0030 and 0031 were taken by
> softphone-call-presence and softphone-keypad-ringtone; this change uses
> 0032-0035.

- [x] 0.1 `coverage.md` and `acceptance.md` reviewed against the final delta specs. Every scenario is mapped to tiers and named tests, and gaps carry reasons (qa-engineer, product-owner).
- [x] 0.2 SPIKE-Q2, on the rig, throwaway code. A channel in a holding bridge with bridge MOH: stop MOH, play two prompts, restart MOH. Measure the gap (target < 300 ms) and confirm that DTMF arrives during MOH and during playback. Record the result and the fallback taken (design D4) in `design.md`. No product commit beyond the note.
- [x] 0.3 SPIKE-Q3, on the rig. Send `POST /channels/{channelId}` twice with the same id on Asterisk 22. Record whether the second call returns 409 and creates nothing, and the fallback taken (design D4).

## 1. Slice: agents log in and set their state (console only)

- [x] 1.1 Domain: `NextAgentState` with every in-scope row of LLD-03 §3.1.1 item 4 and every refused pair (`ErrIllegalTransition`); autopause after N; pending logout and pending not-ready; `ResolveReasonDigits` is not built (no phone codes) (design D1). Tier: U.
- [x] 1.2 Migration 0032 (`agents`, `agent_reason_codes`, `tenant_agent_settings`, RLS and grants; the principal reference per OQ-3) and `pbx/postgres` agent store, including the reservation SQL and the release (design D2). Also lazy seeding of the five reason codes and the settings row (D1). Tier: I (two goroutines reserve one agent and exactly one wins; RLS; a foreign key refuses another tenant's extension).
- [x] 1.2c **Contract (slice 1), frozen before 1.3-1.6 run in parallel.** The proto messages and RPCs task 1.5 names (`LoginAgent`, `LogoutAgent`, `SetAgentState`, `FinishWrapUp`, `GetMyAgent`, `ListReasonCodes`, `UpsertReasonCode`, `DisableReasonCode`, settings), regenerated Go, OpenAPI and console TS, `docs/API.md` rows; handlers registered but answering `Unimplemented` until 1.5; console MSW handlers built from the generated types. `buf breaking` clean — W (contract shape)
- [x] 1.3 Application: `AgentService.Apply` (lock, compute, write, `acd_wake` notify; `queue_events` rows are appended from 3.2 on). Permissions `pbx.agent.self`, `pbx.queue.read`, `pbx.queue.write` and `pbx.agent.manage` added to identity `DefaultPermissions` (D10). Administrator force is audited. Tiers: U, I.
- [x] 1.4 Application: the sweeper. It expires reservations (and returns their entry later, in 3.6), expires wrap-up, applies the offline grace from the observed registration, and logs out an agent whose membership is no longer active, through a flag-guarded cross-tenant id read (0016 pattern, D-101). Tier: I.
- [x] 1.5 API (implements the 1.2c contract): `LoginAgent`, `LogoutAgent`, `SetAgentState`, `FinishWrapUp`, `GetMyAgent`, `ListReasonCodes`, `UpsertReasonCode`, `DisableReasonCode` and `UpdateAgentSettings`, with the LLD refusal texts. Also proto, OpenAPI, TS clients and `docs/API.md`. Tier: W.
- [x] 1.6 Console (against the 1.2c contract and MSW, in parallel with 1.3-1.5): the Agent page (`/agent`), with state picker, reasons, pending badge, wrap-up countdown with Finish, and the autopause toast, offered only to members with an agent profile. Reason codes are managed under Queues settings for administrators. Tiers: C, B, R.
- [x] 1.7 **Slice-1 gate.** Full I on `atsapbx_test`; E: log in at 1001 and go not ready, ready and logged out through the API; unregister for 60 s, which gives `NotReady(offline)` (needs owner consent for 1001); B and R for the Agent page; lint, unit, race. Tier: E.

## 2. Slice: queues are configured and can be a flow destination

- [x] 2.0c **Contract (slice 2).** The queue and member RPCs task 2.5 names, regenerated Go, OpenAPI and TS, `docs/API.md` rows, handlers `Unimplemented` until 2.5, console MSW handlers — W
- [x] 2.1 Domain: `QueueConfig` validation (ranges, overflow required, strategy names); the queue destination ref `{queue_id, priority}` parsed by `DestinationRegistry.Check`; the overflow-cycle check over a queue graph (design D3). Tier: U.
- [x] 2.2 Migration 0033 (`queues`, `queue_members`, RLS, composite foreign keys) and the `pbx/postgres` queue store with members and etag. Tier: I (round trip; RLS; one position per queue).
- [x] 2.3 Application: queue and member CRUD with audit. `AddQueueMember` creates the agent profile and refuses a member who owns no extension. Self-overflow and cycles are refused at save. Tiers: U, I.
- [x] 2.4 Application: enable the `queue` kind at start-up. `GraphValidator` refuses a missing, disabled or other-tenant queue and locks it `FOR KEY SHARE`. `DeleteQueue` refuses while an active revision enters it or entries are live (design D3). Tier: I.
- [x] 2.5 API (implements the 2.0c contract): `CreateQueue`, `UpdateQueue`, `GetQueue`, `ListQueues`, `DeleteQueue`, `AddQueueMember`, `UpdateQueueMember` and `RemoveQueueMember`, plus the `queue` destination on flow messages. Also proto, OpenAPI, TS clients and `docs/API.md`. Tier: W.
- [x] 2.6 Console (against the 2.0c contract and MSW, in parallel with 2.1-2.5): the Queues screen (list, grouped form with strategy help, members with order, penalty and enabled), and **Queue** in the flow destination picker with a priority field. Refusals stay in the dialog. Tiers: C, B, R.
- [x] 2.7 **Slice-2 gate.** Full I; R: an administrator creates a queue with two members and publishes a flow option to it; W/I: publishing to a deleted queue is refused, and deleting a queue in use is refused; B and R axe; lint, unit, race. Tier: E (none new: no call path yet; recorded).

## 3. Slice: a caller waits on music and reaches an agent

- [x] 3.1 Domain: `Eligible`, `SelectCandidates` (six strategies inside penalty tiers, seeded random), `PlanDispatch` (priority then age, one offer per entry) and `NextEntryState` (every row of LLD-03 §3.3.1 item 4 except the callback rows). Tier: U.
- [x] 3.2 Migrations 0034 (`queue_entries` with the live-call and dispatch indexes; `routing_hops`) and 0035 (`queue_events`, monthly partitions plus `DEFAULT`, INSERT-only grant), the stores, and partition creation at start-up. Agent transitions from 1.3 now append events (design D7). Tier: I (one live entry per call; UPDATE and DELETE on `queue_events` refused for the app role).
- [x] 3.3 Telephony: the `QueueMedia`, `QueueOutcome` and `LiveCalls` ports; `IVRResolution.Queue`; `MediaGateway` bridge MOH and explicit-id originate; `Hold`, `Offer`, `Cancel` and `Connect` over the fake ARI. The caller goes into the holding bridge and then the call's main bridge; siblings stop with "answered elsewhere"; the 2 s `Answered` deadline counts as Reject (design D4). Tier: U.
- [x] 3.4 Application: `QueueService.Join` behind `IVRFlow.Resolve` for kind `queue`, and the `QueueOutcome` implementation. `Answered` runs under a 1.5 s statement timeout. `Missed` triggers autopause. `Ended` triggers `WorkEnded` and wrap-up. `CallerLeft` abandons the entry and cancels the offer. Outbox `pbx.queue_entry_*` events (design D5). Tiers: U, I.
- [x] 3.5 Application: the dispatcher. It holds a session advisory lock per queue on a dedicated connection, with the manager retrying every 5 s. It listens on `LISTEN acd_wake` with a 1 s tick, plans, reserves, marks the entry offered, commits, then calls `Offer`. On no answer it re-offers or waits `retry_seconds`. The in-use filter reads `LiveCalls.List` (design D5). Tier: I (two dispatchers, one lock; takeover after the connection is killed; the notify arrives only after commit).
- [x] 3.6 Application: recovery on acquiring a queue (lock order: the entry before its agents, as the 3.4 outcomes do, or the sweeper and an outcome can deadlock) (entries with no live call close `lost`, agents are released or get `WorkEnded`, stray offer legs are hung up). The sweeper returns an expired queue reservation's entry to `waiting`. Tier: I.
- [x] 3.7 **Slice-3 gate.** E: a carrier call goes to a flow, then a queue, then an agent; `longest_idle` order over two agents; `ring_all` where the first answer wins and the sibling stops without a miss; two misses give `NotReady(missed)` and the call goes to the other agent; the caller hangs up while an agent rings and is recorded as abandoned; an app restart closes entries `lost`; a 20 s Postgres stop keeps MOH and makes no offer. Also full I, race and lint. Owner consent for 1001 and 1002. Tier: E.

## 4. Slice: announcements and the end of the wait

- [x] 4.1 Domain: `EstimateWait`, `DueAnnouncements` (first, repeat, collision spacing, rounding texts), `JoinAllowed` and the overflow order table (LLD-03 §3.3.2). Tier: U.
- [x] 4.2 Telephony: `QueueMedia.Announce` (MOH off, play, MOH on; a failed playback restarts MOH and returns nil), `Leave(entry, IVRResolution)` (continues as the IVR session does for that resolution) and `Refuse` (486 before answer, busy then hang-up after) (design D4, D6). Tier: U.
- [x] 4.3 Application: announcement timers in the dispatcher tick (AHT samples from `queue_entries`), join refusals (full, join-empty), max wait, leave-empty after grace, the `routing_hops` loop cut, and the overflow destination resolved through the flow resolver. Tiers: U, I.
- [x] 4.4 **Slice-4 gate.** E: with `max_wait_seconds = 30` the caller reaches the overflow extension; all agents log out and after 30 s grace the caller reaches the no-agents destination; `max_waiting = 1` and a second carrier call gets 486 at the carrier; the caller hears the position announcement (the playback is observed on the channel). Also full I, race and lint. Tier: E.

## 5. Slice: queue status

- [x] 5.0c **Contract (slice 5).** `GetQueueLive` proto and snapshot messages (no engine identifiers), regenerated Go, OpenAPI and TS, `docs/API.md` row, MSW handler — W
- [x] 5.1 Domain and application: `BuildQueueSnapshot` and `GetQueueLive` (`pbx.queue.read`, no engine identifiers), plus proto, OpenAPI, TS and `docs/API.md` (design D8). Tiers: U, I, W.
- [x] 5.2 Console: the status panel on the Queues screen, polled every 5 s with "updated N s ago", not offered to agents. Tiers: C, B, R.
- [x] 5.3 **Slice-5 gate.** R: with a caller waiting on the rig, the panel shows one waiting and the agent states; full I; console C, B and R; race. Tier: E.

## 6. Change end

- [x] 6.1 Full Go e2e; `make console-check`; the phone UATs `uat-auto`, `uat-placement` and `uat-inbound` (owner consent); `docs/uat/queues.md` written and run with handsets (owner steps); `make quality`; `make coverage-ratchet` (qa-engineer). — *Handset UAT `docs/uat/queues.md` pending the owner (owner decision 2026-12-27: run later; recorded in coverage.md).*
- [x] 6.2 Product-owner acceptance as the PRD personas: a verdict per row of `acceptance.md`. AC-03.18 is judged (adopted, D-104).
- [x] 6.3 Docs:
  - mark LLD-03 §3.1.1 and §3.3 as implemented;
  - replace the provisional 0045–0048 with 0032–0035 (D-100) and record the design departures in the LLD;
  - update LLD-01 §23.1 with what is built;
  - update PROGRESS, HANDOFF and HLD-20 (IC-01 to IC-04);
  - run `make docs` and `openspec validate --specs --strict` (docs-steward);
  - then `/opsx:archive`.
