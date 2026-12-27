# Acceptance map: pbx-queues

Written at propose time for the product owner (D-94, `docs/TESTING.md`
§8). Authority:

- `docs/BRD.md`: FBR-R1-01 (queues with position announcements),
  FBR-R1-06 (department routing), FBR-R1-08 (audit);
- `docs/PRD.md`: §5.1, EPIC-03 (US-03.9, AC-03.18), EPIC-10 (US-10.9,
  AC-10.5–10.9), principles 3 and 4, and INV-01, 03, 05, 07 and 10;
- `docs/hld/20-call-flow-catalogue.md`: IC-01, IC-02, IC-03, IC-04;
- `docs/DECISIONS.md`: D-87, D-91, D-97, D-99 and D-104.

The UAT procedure `docs/uat/queues.md` is written and run at task 6.1.
The product owner walks console and API steps (Playwright on
http://localhost:5173, `curl`, or the generated clients). **Every step
that needs a real call is an OWNER STEP.** It uses the owner's baresip
phones 1001/1002 (UDP 5070/5071) as agents, and the caller is the rig's
carrier simulator (the `uat-inbound` path) or a third handset. The main
session must ask the owner before the phones are stopped or used, and
restart them afterwards.

Every Verdict starts as `pending`. At task 6.2 the values are `accepted`,
`rejected (reason)` or `blocked (OWNER STEP)`.

**Personas**

| Persona | What they do here |
|---|---|
| Tenant administrator | Builds queues, members and reason codes, and routes a menu option to a queue |
| Agent | Logs in, changes state, takes queue calls |
| Supervisor | Reads queue status only in this change |
| Caller | Waits in the queue, on a handset |
| Partner developer | Does the same over the API (INV-07) |

## 1. Scenario map

| # | Delta-spec scenario(s) | PRD story / AC | BRD / invariant | Catalogue | Persona | How it is accepted | Verdict |
|---|---|---|---|---|---|---|---|
| S1 | Logging in makes the agent ready; One extension serves one logged-in agent; An extension with no phone connected is refused; A person in no queue cannot log in | US-10.9 | INV-10; D-87 | IC-03 | Agent | `queues.md` step 3: 1001's owner logs in on the Agent page and is Ready. Logging in at 1001 as a second agent is refused, naming the first. With 1001 stopped, login is refused with "has no phone connected" (OWNER STEP for the stop). | ACCEPT WITH NOTE (6.2) |
| S2 | Not ready needs a reason from the list; Ready is refused during a call; Logout during a call is pending; Wrap-up follows a queue call and can be finished early | US-10.9 | INV-03 | IC-03 | Agent | Step 9: during a queue call, the agent chooses Not ready ▸ Lunch and sees the "after this call" badge. The call is not cut. After hang-up, the wrap-up countdown runs, then Not ready (Lunch). Finish works on the next call (OWNER STEP). | ACCEPT WITH NOTE (6.2) |
| S3 | A device that stays offline makes the agent not ready | US-10.9 | — | IC-03 | Agent | Stop 1001 for over 60 s while Ready: the page shows Not ready (offline), and restarting the phone does not flip it back (OWNER STEP). | ACCEPT WITH NOTE (6.2) |
| S4 | Two missed offers pause the agent; A cancelled offer is not a miss | — (LLD-03 §3.1.1) | — | IC-03 | Agent, Caller | Step 10: 1002 lets two offers ring out, sees the toast and is Not ready (missed). In ring-all, the phone that did not answer is still Ready afterwards (OWNER STEP). | ACCEPT (6.2) |
| S5 | Two offers race for one agent; An orphaned reservation is released | — | INV-03 | IC-10 contract | — | Judged from I tests only (no visible behaviour). | ACCEPT (6.2) |
| S6 | An agent cannot change another agent; An administrator forces an agent not ready; Another tenant's agent is not found | AC-10.8 | FBR-R1-08; INV-10 | IC-03 | Agent, Tenant administrator, Partner developer | `curl` as an agent against another principal gives `PermissionDenied`. The administrator forces a busy agent Not ready: the change is pending and appears in the audit log with actor and target. Another tenant's principal id gives "not found". | ACCEPT WITH NOTE (6.2) |
| S7 | A queue without an overflow destination is refused; A value outside its range is refused; A queue cannot overflow to itself; Concurrent edits are detected; A refused queue save stays in the dialog | US-10.9; AC-10.9 | Principle 3 | IC-04 | Tenant administrator | Step 2: build the queue in the console. Saving without an overflow, with announcements every 20 s, or overflowing to itself is refused in plain words inside the dialog, with the input kept. Two tabs editing the same queue give "Someone else changed this queue; reload". | ACCEPT (6.2) |
| S8 | Adding a member creates their agent profile; A member without an extension is refused | US-10.9 | D-87 | IC-03 | Tenant administrator | Step 2: add the owners of 1001 and 1002 with penalty 0 at positions 1 and 2. Adding a user with no extension is refused naming them. | ACCEPT (6.2) |
| S9 | A menu option enters a queue; An administrator builds a queue in the console | US-03.7, US-10.9; **AC-10.5** | FBR-R1-06 (department routing) | IC-01; PB-04 | Tenant administrator, Caller | Step 4: in Call flows, option 2 goes to Queue "Support" at priority 0, then publish. A carrier call presses 2, is answered and hears music (OWNER STEP). Together with the existing extensions, trunk and IVR steps, this completes AC-10.5's console-only deployment apart from recording policy (not built). | ACCEPT WITH NOTE (6.2) |
| S10 | Longest idle rings the agent idle longest; Ring all rings every eligible agent and the first answer wins; Round robin…; Linear…; Fewest calls…; Random…; A higher penalty tier…; A higher-priority caller is offered first; An agent already on a call is not offered | US-03.9; PRD §5.1 "basic distribution" | FBR-R1-01 | IC-02 | Caller, Agent | Steps 5–6: under `longest_idle`, the agent who has been idle longer rings first. Switching to `ring_all` rings both, the first answer wins, and the other stops. With 1001 on a direct call, the queue skips it (OWNER STEP). The other strategies and priority are judged from U/I tests. | ACCEPT WITH NOTE (6.2) |
| S11 | A caller who hangs up while an agent rings is recorded as abandoned; An agent who answers after the caller left is released | US-03.9 | INV-03 | IC-01 | Caller, Agent | The caller hangs up while 1001 rings: 1001 stops ringing and stays Ready, with no missed toast (OWNER STEP). | ACCEPT (6.2) |
| S12 | The first announcement comes after the configured delay; An unknown expected wait is not spoken; The expected wait follows the recent handling time | **US-03.9**; **AC-03.18** (adopted, D-104) | FBR-R1-01 (position announcements) | IC-01 | Caller | Step 7: with both agents Not ready, the caller hears "caller number 1" about 15 s after joining and music again after it. On a fresh queue, no expected wait is spoken. The MOH gap is judged against SPIKE-Q2 (OWNER STEP). | PENDING OWNER UAT (6.2) |
| S13 | The maximum wait sends the caller to the overflow destination; A queue with nobody logged in refuses to hold the caller; Every agent logging out moves waiting callers after the grace period; A full queue with no full destination gives busy; A loop of queue destinations is cut | US-03.9; **AC-03.18** (adopted, D-104): "No caller waits without a defined end" | INV-03; principle 5 (never silent) | IC-04 | Caller | Step 8: with `max_wait` 30 s and nobody answering, the caller reaches the overflow extension 1002. With both agents logged out at join, the caller goes straight to the no-agents destination. With `max_waiting` 1, a second call hears busy (OWNER STEP). The loop cut is judged from I tests. | ACCEPT WITH NOTE (6.2) |
| S14 | Only one dispatcher holds a queue; Entries of calls that ended during a restart are closed; A database outage does not drop waiting callers | — | INV-03; HLD-09 | IC-01 | Caller | The database-outage hold is judged from the E test; the rest from I tests. Optional: a PO walk restarting the app with a caller waiting shows the call ends (FL-04) and the agent is released. | ACCEPT WITH NOTE (6.2) |
| S15 | A connected call leaves its trail; Recorded events cannot be changed | (feeds LLD-09) | FBR-R1-10 spirit | IC-01 | — | Judged from I tests. | ACCEPT (6.2) |
| S16 | A supervisor reads a queue's status; An agent cannot read queue status | US-10.9 | AC-10.8 | — (R1.0 subset of US-16.1) | Supervisor, Agent | Step 11: the supervisor opens Queues and sees one caller waiting, their wait, agent states and "updated N s ago". An agent sees no Queues entry, and `curl` as an agent gives `PermissionDenied`. | ACCEPT WITH NOTE (6.2) |
| S17 | An agent changes state from the Agent page; Queue configuration is not offered to agents | US-10.12; AC-10.8 | — | IC-03 | Agent | Step 3: the agent's navigation shows Agent and not Queues. Keyboard-only state change with a screen reader announcing the new state (PRD accessibility, D-103 manual spot-check). | ACCEPT WITH NOTE (6.2) |
| S18 | Deleting a queue a flow uses; A queue with waiting callers cannot be deleted; A missing or disabled queue is refused; A reserved destination kind is refused | AC-03.7; AC-10.9 | INV-12 spirit | AD-06 | Tenant administrator | Deleting "Support" while option 2 uses it is refused, naming the flow. Disabling the queue and republishing is refused, naming the node. The destination picker offers Queue, and Ring group is still not offered. | ACCEPT (6.2) |
| S19 | Queues are isolated per tenant | AC-10.4 spirit | INV-10 | — | Partner developer | With two tenants: `curl` reading or updating tenant B's queue id with a tenant A token gives "not found". I tier RLS. | ACCEPT (6.2) |

## 2. PRD criteria in scope without their own scenario (judged at UAT)

| AC / rule | Persona | How it is accepted | Verdict |
|---|---|---|---|
| **AC-03.18** *(adopted, D-104; PRD EPIC-03)*: a caller hears music, and within 15 s of joining and at the configured interval hears their position and the expected wait when it can be estimated. The caller is connected to a ready agent by the queue's strategy. After the maximum wait, or when no agent is logged in, the caller reaches the configured destination | Caller | Judged from S9, S10, S12 and S13 together. Judged at 6.2. Not blocked: OQ-4 is decided | PENDING OWNER UAT (6.2) |
| AC-10.5 complete deployment in the console (queue part) | Tenant administrator | S9: queue, members and flow option done entirely in the console, with no file and no command | ACCEPT WITH NOTE (6.2) |
| AC-10.6 nothing reveals Asterisk | Tenant administrator, Agent | No `acdo-`, `atsa-q-`, channel, bridge, `sound:` or `queue-*` file name appears on any screen, refusal, snapshot or API response. Caller ID on the agent's phone shows the queue name and the caller's number | ACCEPT WITH NOTE (6.2) |
| AC-10.7 every console action is in the API | Partner developer | Every step of S7, S8, S9 and S16, repeated with `curl` | ACCEPT (6.2) |
| AC-10.8 permissions server-side and reflected | Agent, Supervisor | S6, S16 and S17 | ACCEPT (6.2) |
| AC-10.9 never report success that is not live | Tenant administrator, Agent | After every save and every state change, the console shows what the server returned. A pending logout is shown as pending, never as logged out | ACCEPT (6.2) |
| INV-01 emergency never reaches a queue | — | An emergency number bypasses flows (existing tests stay green). A queue is never an emergency target | ACCEPT (6.2) |
| INV-03 no queue rule ends a connected call | Agent | S2 (logout and force while busy are pending) and S14 | ACCEPT (6.2) |
| INV-05 works with no AI | — | Nothing in the change touches AI | ACCEPT (6.2) |
| PRD accessibility (WCAG 2.2 AA) | Agent, Tenant administrator | axe in every B and R spec (D-103), plus the keyboard and screen-reader walk in S17 | ACCEPT WITH NOTE (6.2) |

## 3. Misses, contradictions and deferrals (for the main session)

- **X1. US-03.9 had no AC (A17, OQ-4).** Resolved by D-104: AC-03.18 is
  in `docs/PRD.md` and is judged at 6.2 (S12, S13 and section 2).
- **X2. HANDOFF scopes hot-desk (US-03.4) into this change. LLD-03 §12
  does not (OQ-1).** Under the recommended option, US-03.4 stays unmet,
  and PB-20 stays "Designed".
- **X3. AC-03.17 queue callback is R1.0 but deferred** to
  `pbx-queue-callback`. IC-05 stays open.
- **X4. AC-03.14 "reachable from a queue overflow"** cannot be shown until
  ring groups exist. The overflow accepts any shipped kind, so it needs
  no change when `ring_group` arrives.
- **X5. US-16.1 / AC-16.3 live freshness** is R2 per PRD §5.2. The 5 s
  poll is the R1.0 subset. Supervision (AC-16.1–16.2, R1.0) needs
  `pbx-supervision`.
- **X6. AC-10.5 "recording policy"** is not part of this change. AC-10.5
  as a whole closes only after the recording change.
- **X7. A queue does not record, so the BR-03 consent prompt before
  bridging is not needed yet.** The recording change must add it to the
  `Connect` path (LLD-03 §3.3.1 item 10).

## 4. Industry-flow comparison (3CX, VitalPBX, FreePBX), findings not blockers

- **F1.** 3CX and VitalPBX let agents log in from a phone code. Here that
  is console-only until feature codes ship (X2 and OQ-1).
- **F2.** FreePBX and VitalPBX offer "join announcement" and "periodic
  announcement" as uploaded recordings. Here they are sound names until
  the prompt library exists (the same finding as the IVR, AC-10.6).
- **F3.** 3CX offers a "least talk time" strategy. It is not in R1.0
  (LLD-03 §3.3.1 item 12).
- **F4.** 3CX queue reports (SLA, abandoned) are deferred to LLD-09
  reporting (PRD lists abandonment rate as an R2 metric).

## 5. Product-owner verdict (task 6.2), 2026-12-27

Judged against `docs/PRD.md` (US-03.9, AC-03.18 adopted by D-104, US-10.9,
AC-10.5 to AC-10.9, INV-01/03/05/10), `docs/BRD.md` FBR-R1-01 and FBR-R1-06,
HLD-20 IC-01 to IC-04, and the recorded results in `coverage.md`. HEAD
`773e74d`; the rig app is built at `4dbb73a`, and no product code has changed
since then.

**Evidence base.**
- Automated tiers, as recorded in `coverage.md`:
  - "Final verification after the race fix", row 3c: full Go e2e, 38 `ok`,
    2050 PASS, 0 FAIL. Every slice-3/4 `TestQueues_*` and `TestAgents_*`
    test passed, at spare ports 5090-5093 against a carrier container.
  - Race and I are green there.
  - "Change end (task 6.1)": `make console-check` (C 873, B 94, R 54,
    UAT 3) is green, as are `make quality` and `make coverage-ratchet`.
- **PO walk on the rig** (this task). Scratch Playwright run against the
  real API (console dev server on :5173, proxied to :8080), under the rig
  lock. It used a throwaway tenant with an administrator, an AGENT "Ana
  Agent" (who owns an extension with a seeded contact), a SUPERVISOR "Sam
  Supervisor" and an AGENT "Nora Noext" with no extension. Result:
  `1 passed (21.6s)`. Afterwards the tenant, users, contact, queue and flow
  were deleted (verified: 0 rows left, 0 engine channels, dev server
  stopped). No deploy and no restart. The owner's phones and UDP 5070/5071
  were not touched.

What the walk showed:
- **Administrator.**
  - Add queue → Create with no overflow: the dialog stays open and the
    Overflow field says "Choose where calls go after the maximum wait".
  - Repeat every 20: "Announcements every 20 s are too frequent (30-600)",
    with the name "Support" kept.
  - Edit → overflow Queue "Support": "A queue can't overflow to itself",
    and the dialog stays open.
  - Valid save: the toast "Queue Support created." appears, and the row
    reads `Support — Longest idle 0 Enabled`.
  - Members: Nora gives "Nora Noext has no extension. A person must own
    an extension to take queue calls." Ana gives "Ana Agent added."
  - Call flows → Publish: the option's "Then" list offers `… Extension |
    Another call flow | External number | Queue | Hang up …` with **no
    Ring group**. Option → Queue "Support" published.
  - Delete Support: "This queue cannot be deleted. Used by: PO menu." The
    administrator also sees the status panel.
- **Agent.**
  - After the session loads, the navigation shows **Agent** and no
    **Queues**.
  - On /agent: "Logged out" → **Log in** → "Ready", "Extension 777966".
  - The reasons offered are Admin, Break, Lunch, Meeting and Training.
  - Focus on **Not ready** and Enter (keyboard only) → "Not ready: Break".
  - /queues shows only "Viewing queues needs administrator or supervisor
    rights. Ask a tenant administrator for access." There is no panel.
  - API, with the agent's token: `GetQueueLive` → `403
    permission_denied "not permitted"`. `SetAgentState` on another
    principal → `403 permission_denied "You don't supervise this agent"`.
- **Supervisor.**
  - The navigation shows Queues.
  - /queues shows the queue list with **Members** only (no Add queue, no
    Delete) and **Queue status** "Updated 1 s ago".
  - The status table has Waiting 0, Longest wait —, and Not ready 1.
  - The live sentence reads "Support: 0 waiting. Agents: 0 ready, 0
    ringing, 0 on a call, 0 in wrap-up, 1 not ready, 0 logged out".
  - The agents table shows "Ana Agent | Not ready: Break | 4 s | Enabled".
    After 6 s it read "Updated 2 s ago", so the 5 s poll works.
  - The page text and the `GetQueueLive` JSON carry no engine identifier
    (`acdo-`, `atsa-`, channel, bridge, `sound:`, `queue-*`).
  - This walk had no waiting caller. The panel with a real waiting caller
    is the R spec "queues: status panel shows a waiting caller on the rig"
    (`1 passed (10.4s)`, then inside R `54 passed`).

### Per row

| Row | Verdict | Evidence / note |
|---|---|---|
| S1 | ACCEPT WITH NOTE | Walk: log in → Ready at an owned extension. In use: `TestAgentStore_ExtensionUniqueAmongLoggedInAgents` (I), `TestLoginAgent_ExtensionInUseIsAlreadyExistsWithName` (W). Unregistered: `TestLoginAgent_UnregisteredExtensionRefusedNamingIt` (I), C and B "has no phone connected". Not in a queue: U/W. E `TestAgents_LoginReadyNotReadyLogoutOverAPI` PASS. Note: the handset half (step 13) is still an owner step |
| S2 | ACCEPT WITH NOTE | E `TestQueues_LogoutDuringQueueCallIsPendingAndCallContinues` PASS: a real SIP call is not cut. U pending/wrap-up rows, `TestSweep_WrapUpExpiresToReady` (I), C/B countdown, pending badge and Finish. Note: "Not ready during a call" is proven at U, C and B only. On a live call, only logout is proven at E. UAT step 9 is still an owner step |
| S3 | ACCEPT WITH NOTE | E `TestAgents_UnregisteredSixtySecondsIsNotReadyOffline` PASS (71.24 s, Go UAS on 5092); U `…DeviceRegisteredDoesNotRestoreReady`. Note: the 60 s grace is timed in memory, so an app restart restarts it (design 1.3-1.5) |
| S4 | ACCEPT | E `TestQueues_TwoMissesPauseAgentAndCallGoesToOther` PASS, `TestQueues_RingAllSiblingStopsWithoutMiss` PASS; C/B autopause toast |
| S5 | ACCEPT | I `TestAgentStore_ConcurrentReserveExactlyOneWins` (-race), `TestDispatcher_ZeroRowsTriesNextCandidate`, `TestSweep_ExpiredQueueReservationReturnsEntryToWaiting`; I green at every gate |
| S6 | ACCEPT WITH NOTE | Walk: an agent targeting another principal gets 403. I `TestApply_AdminForceNotReadyWhileBusyIsPendingAndAudited`; W `TestLogoutAgent_OtherTenantPrincipalIsNotFound`. Notes: (a) an agent sees the wording "You don't supervise this agent", which is odd for that persona (wording finding); (b) forcing an agent is API-only, with no console control, until `pbx-supervision`; (c) supervisors act tenant-wide (design 1.3-1.5) |
| S7 | ACCEPT | Walk: all three refusals were shown in the dialog, in plain words, with the input kept. Stale etag: I `TestQueueStore_StaleEtagAborted`, W `TestUpdateQueue_StaleEtagIsAborted` (two tabs were not walked) |
| S8 | ACCEPT | Walk: "Nora Noext has no extension" in the member dialog; the member was added with a toast. I `TestAddQueueMember_CreatesLoggedOutAgentAndSeedsReasons` |
| S9 | ACCEPT WITH NOTE | Walk: the picker offers Queue, and the option was published to "Support" in the console only. R "an administrator creates a queue and publishes a flow option to it". E `TestQueues_CarrierCallThroughFlowOptionJoinsQueueWithPriority` PASS and `TestQueues_CallerHearsMOHInHoldingBridge` PASS: the bridge's MOH state is seen over ARI, but nobody has heard it. Note: hearing music and two-way audio on handsets is UAT step 4, still PENDING OWNER |
| S10 | ACCEPT WITH NOTE | E `TestQueues_LongestIdleDistributesToLongerIdleAgentFirst` PASS, `TestQueues_RingAllSiblingStopsWithoutMiss` PASS. U for every strategy, penalty tiers and priority. Note: "agent already on a call is skipped" is proven only at I with a `LiveCalls` fake (`TestDispatcher_SkipsAgentWhoseExtensionIsInALiveCall`). It is in-memory and single-instance (design Risks). UAT step 6, second half, is PENDING OWNER |
| S11 | ACCEPT | E `TestQueues_CallerHangsUpWhileRingingIsAbandoned` PASS; I `TestCallerLeft_AbandonsEntryCancelsOfferAgentReadyNotMissed`, `TestAnswered_NoOfferedEntryReturnsRejectAgentReady` |
| S12 | PENDING OWNER UAT | E `TestQueues_PositionAnnouncementPlaysOnCallerChannel` PASS (it sees `PlaybackStarted` of the position prompt, but nobody has heard it). U announcement timing and EWT. SPIKE-Q2 measured a MOH gap of about 60-120 ms. What the caller **hears** is only proven by UAT step 7. Customer-visible findings: **(a)** the core sounds have no "more than" and no "please continue to hold" recording. An EWT over 30 min, or an unknown EWT in wait-only mode, plays "Thank you for your patience" instead, so the caller loses the information (design 4.1 gap; it waits on the prompt library). **(b)** Known minor audio edges (design 4.2): a follow-on announcement can clip briefly after the agent is bridged, and MOH can overlap a prompt on a failed connect |
| S13 | ACCEPT WITH NOTE | E `TestQueues_MaxWaitThirtySecondsReachesOverflowExtension` PASS, `TestQueues_AllAgentsLogOutCallerReachesNoAgentsAfterGrace` PASS and `TestQueues_MaxWaitingOneSecondCallGets486AtCarrier` PASS. I `TestJoin_EmptyGoesToNoAgentsElseOverflowWithJoinEmpty` and `TestJoin_FiveHopsRefusedQueueLoop`. Note (customer-visible): **a logged-in agent whose phone is unregistered counts as staffed** for join-empty and leave-empty, unlike Asterisk's `joinempty=unavailable`. So a caller can wait on music for nobody until the maximum wait. The wait still has a defined end (overflow is mandatory), so AC-03.18 holds. Revisit with `pbx-presence` |
| S14 | ACCEPT WITH NOTE | E `TestQueues_AppRestartClosesEntriesLostNoAcdoChannelLeft` PASS and `TestQueues_PostgresStoppedTwentySecondsKeepsMOHThenOffers` PASS. I lock takeover and recovery. Notes, open in `docs/PROGRESS.md`: after a restart the `calls` rows stay Presenting, and an empty main bridge is left; the startup sweep treats every `voip-app` channel as ours; `LiveCalls` covers one instance only; the dispatcher's connections grow as queues × instances (design Risks) |
| S15 | ACCEPT | I `TestQueueEvents_ConnectedCallTrailWithWaitAndTalk`, `TestQueueEvents_UpdateAndDeleteRefusedForAppRole`, `TestQueueEvents_PartitionsTwoMonthsAheadAndDefault` |
| S16 | ACCEPT WITH NOTE | Walk (above), plus R with a real waiting caller, plus W `TestGetQueueLive_AgentRoleIsPermissionDenied` and `TestGetQueueLive_NoEngineIdentifiers`. Notes: **(a)** N+1. Every 5 s poll per open panel makes one identity `GetPrincipal` call per member (design Risks). Acceptable for pilot queue sizes; it needs a batch lookup before large queues or many supervisors. **(b)** The "Show details for" select is an unstyled native control stretched to full width, which looks unfinished next to 3CX/VitalPBX (cosmetic) |
| S17 | ACCEPT WITH NOTE | Walk: the agent sees Agent and no Queues, and the keyboard-only Not ready works. The state sits in `role=status` "Agent status", a live region. C `routes.test.tsx`, B "an agent sees the Agent page and no Queues entry". Notes: (a) nobody has listened to the screen reader (owner/human spot-check, D-103); (b) the agent's navigation also lists Users, Extensions and Trunks & routes (older screens, which show rights notices; outside this change), and a real agent would notice; (c) the Agent page does not list the agent's queues, although `GetMyAgent` returns them. 3CX shows queue membership on the agent's panel |
| S18 | ACCEPT | Walk: delete refused with "Used by: PO menu."; the picker offers Queue and no Ring group. Disabled queue at publish: I `TestPublishFlow_QueueMissingDisabledOrForeignRefusedNamingNode`, W, C, B. Waiting callers: I `TestDeleteQueue_LiveEntriesRefusedWithCount`, W |
| S19 | ACCEPT | I `TestQueueStore_RLSIsolatesTenants` (list, get, update, delete, members), W `TestGetQueue_OtherTenantIsNotFound`. The walk did not use a second tenant |
| AC-03.18 | PENDING OWNER UAT | Connected by strategy (S10) and the defined ends (S13) are accepted. The music and the spoken position and EWT (S12) are proven only to the playback-started level, and need UAT steps 4 and 7 heard on a handset. Finding S12(a) applies |
| AC-10.5 (queue part) | ACCEPT WITH NOTE | Walk: queue, members and flow option were built in the console only. AC-10.5 as a whole stays open until the recording policy exists (X6) |
| AC-10.6 | ACCEPT WITH NOTE | Walk: no engine identifier on the panel or in the snapshot JSON; W descriptor walk. Notes: the join and periodic prompts are typed in as "A sound name" (F2; a prompt library is needed). Caller ID on the agent's phone (queue name plus caller) is UAT step 4, PENDING OWNER |
| AC-10.7 | ACCEPT | Every console step has its RPC (W rows per scenario). The walk drove queues, members, flows and the snapshot over the same API |
| AC-10.8 | ACCEPT | Walk: agent 403 on `GetQueueLive` and on another agent; supervisor read-only (no Add or Delete; the Members dialog has no edit controls without `pbx.queue.write`); navigation by role |
| AC-10.9 | ACCEPT | Toasts appear only after the server answers (walk). C/B pending badge "after this call", never shown as logged out |
| INV-01 | ACCEPT | A queue is never an emergency target. Emergency e2e is green in the full suite (2050 PASS) |
| INV-03 | ACCEPT | S2 E (call continues), S14 E (restart, Postgres outage) |
| INV-05 | ACCEPT | Nothing in the change touches AI |
| WCAG 2.2 AA | ACCEPT WITH NOTE | axe runs in every B and R spec (B 94, R 54 green). The keyboard walk passes. The screen-reader listen is still to do (S17a) |

### Findings for the main session (not blockers)

1. **Missing recordings: "more than" and "please continue to hold"**
   (S12a). Callers hear "Thank you for your patience" where the LLD wording
   gives a wait or asks them to hold. Track it as a prompt-library
   follow-up, and say so in the UAT step 7 expectations.
2. **Unregistered agents count as staffed** (S13). A customer with a
   logged-in agent whose softphone is closed will see callers held until
   the maximum wait. Track it under `pbx-presence`. Until then, the admin
   help text for "Callers can join: When an agent is logged in" should
   say "logged in", not "available".
3. **Status-panel N+1** (S16a): add a batch principal lookup before
   larger queues.
4. **Minor audio clips at connect** (S12b): to be judged by ear at UAT
   step 4 and step 9.
5. **Wording and missing states** (S6a, S16b, S17b/c): "You don't
   supervise this agent" shown to an agent; the unstyled "Show details
   for" select; agent navigation showing administrator screens; no "your
   queues" list on the Agent page.
6. **`docs/PROGRESS.md` open gaps from this change** (S14): `calls` rows
   left Presenting after a restart; the anonymous main bridge; the sweep
   of every `voip-app` channel; the hang-up between lock release and
   origination; the leak on a failed `finalizeTermination`. All are rated
   Low or accepted. Task 6.3 should also update PROGRESS line 68 ("Next
   work: `pbx-queues`").
7. **Deferred R1.0 scope still open** (X2, X3): hot-desk US-03.4 and
   queue callback AC-03.17. FBR-R1-01's "queues with … callback" is
   therefore not met by this change alone.

### Overall

**ACCEPT WITH FINDINGS, with final acceptance conditional on the owner
UAT.** Every row that the automated tiers and the console walk can prove is
accepted: 18 of 19 scenario rows (all but S12), and every section-2 row except AC-03.18.
**S12 and AC-03.18 stay PENDING OWNER UAT.** UAT steps 4 and 7 (and the
owner halves of steps 6, 9 and 13) must be heard on the handsets, together
with `uat-auto`, `uat-placement` and `uat-inbound`, before the change is
archived. Nothing here is REJECT.
