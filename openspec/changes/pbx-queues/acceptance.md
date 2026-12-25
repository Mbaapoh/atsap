# Acceptance map: pbx-queues

Written at propose time for the product owner (D-94, `docs/TESTING.md`
§8). Authority:

- `docs/BRD.md`: FBR-R1-01 (queues with position announcements),
  FBR-R1-06 (department routing), FBR-R1-08 (audit);
- `docs/PRD.md`: §5.1, EPIC-03 (US-03.9), EPIC-10 (US-10.9,
  AC-10.5–10.9), principles 3 and 4, and INV-01, 03, 05, 07 and 10;
- `docs/hld/20-call-flow-catalogue.md`: IC-01, IC-02, IC-03, IC-04;
- `docs/DECISIONS.md`: D-87, D-91, D-97 and D-99.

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
| S1 | Logging in makes the agent ready; One extension serves one logged-in agent; An extension with no phone connected is refused; A person in no queue cannot log in | US-10.9 | INV-10; D-87 | IC-03 | Agent | `queues.md` step 3: 1001's owner logs in on the Agent page and is Ready. Logging in at 1001 as a second agent is refused, naming the first. With 1001 stopped, login is refused with "has no phone connected" (OWNER STEP for the stop). | pending |
| S2 | Not ready needs a reason from the list; Ready is refused during a call; Logout during a call is pending; Wrap-up follows a queue call and can be finished early | US-10.9 | INV-03 | IC-03 | Agent | Step 9: during a queue call, the agent chooses Not ready ▸ Lunch and sees the "after this call" badge. The call is not cut. After hang-up, the wrap-up countdown runs, then Not ready (Lunch). Finish works on the next call (OWNER STEP). | pending |
| S3 | A device that stays offline makes the agent not ready | US-10.9 | — | IC-03 | Agent | Stop 1001 for over 60 s while Ready: the page shows Not ready (offline), and restarting the phone does not flip it back (OWNER STEP). | pending |
| S4 | Two missed offers pause the agent; A cancelled offer is not a miss | — (LLD-03 §3.1.1) | — | IC-03 | Agent, Caller | Step 10: 1002 lets two offers ring out, sees the toast and is Not ready (missed). In ring-all, the phone that did not answer is still Ready afterwards (OWNER STEP). | pending |
| S5 | Two offers race for one agent; An orphaned reservation is released | — | INV-03 | IC-10 contract | — | Judged from I tests only (no visible behaviour). | pending |
| S6 | An agent cannot change another agent; An administrator forces an agent not ready; Another tenant's agent is not found | AC-10.8 | FBR-R1-08; INV-10 | IC-03 | Agent, Tenant administrator, Partner developer | `curl` as an agent against another principal gives `PermissionDenied`. The administrator forces a busy agent Not ready: the change is pending and appears in the audit log with actor and target. Another tenant's principal id gives "not found". | pending |
| S7 | A queue without an overflow destination is refused; A value outside its range is refused; A queue cannot overflow to itself; Concurrent edits are detected; A refused queue save stays in the dialog | US-10.9; AC-10.9 | Principle 3 | IC-04 | Tenant administrator | Step 2: build the queue in the console. Saving without an overflow, with announcements every 20 s, or overflowing to itself is refused in plain words inside the dialog, with the input kept. Two tabs editing the same queue give "Someone else changed this queue; reload". | pending |
| S8 | Adding a member creates their agent profile; A member without an extension is refused | US-10.9 | D-87 | IC-03 | Tenant administrator | Step 2: add the owners of 1001 and 1002 with penalty 0 at positions 1 and 2. Adding a user with no extension is refused naming them. | pending |
| S9 | A menu option enters a queue; An administrator builds a queue in the console | US-03.7, US-10.9; **AC-10.5** | FBR-R1-06 (department routing) | IC-01; PB-04 | Tenant administrator, Caller | Step 4: in Call flows, option 2 goes to Queue "Support" at priority 0, then publish. A carrier call presses 2, is answered and hears music (OWNER STEP). Together with the existing extensions, trunk and IVR steps, this completes AC-10.5's console-only deployment apart from recording policy (not built). | pending |
| S10 | Longest idle rings the agent idle longest; Ring all rings every eligible agent and the first answer wins; Round robin…; Linear…; Fewest calls…; Random…; A higher penalty tier…; A higher-priority caller is offered first; An agent already on a call is not offered | US-03.9; PRD §5.1 "basic distribution" | FBR-R1-01 | IC-02 | Caller, Agent | Steps 5–6: under `longest_idle`, the agent who has been idle longer rings first. Switching to `ring_all` rings both, the first answer wins, and the other stops. With 1001 on a direct call, the queue skips it (OWNER STEP). The other strategies and priority are judged from U/I tests. | pending |
| S11 | A caller who hangs up while an agent rings is recorded as abandoned; An agent who answers after the caller left is released | US-03.9 | INV-03 | IC-01 | Caller, Agent | The caller hangs up while 1001 rings: 1001 stops ringing and stays Ready, with no missed toast (OWNER STEP). | pending |
| S12 | The first announcement comes after the configured delay; An unknown expected wait is not spoken; The expected wait follows the recent handling time | **US-03.9**; AC-03.18 *(if OQ-4 adopts it)* | FBR-R1-01 (position announcements) | IC-01 | Caller | Step 7: with both agents Not ready, the caller hears "caller number 1" about 15 s after joining and music again after it. On a fresh queue, no expected wait is spoken. The MOH gap is judged against SPIKE-Q2 (OWNER STEP). | pending |
| S13 | The maximum wait sends the caller to the overflow destination; A queue with nobody logged in refuses to hold the caller; Every agent logging out moves waiting callers after the grace period; A full queue with no full destination gives busy; A loop of queue destinations is cut | US-03.9; AC-03.18 *(if adopted)*: "No caller waits without a defined end" | INV-03; principle 5 (never silent) | IC-04 | Caller | Step 8: with `max_wait` 30 s and nobody answering, the caller reaches the overflow extension 1002. With both agents logged out at join, the caller goes straight to the no-agents destination. With `max_waiting` 1, a second call hears busy (OWNER STEP). The loop cut is judged from I tests. | pending |
| S14 | Only one dispatcher holds a queue; Entries of calls that ended during a restart are closed; A database outage does not drop waiting callers | — | INV-03; HLD-09 | IC-01 | Caller | The database-outage hold is judged from the E test; the rest from I tests. Optional: a PO walk restarting the app with a caller waiting shows the call ends (FL-04) and the agent is released. | pending |
| S15 | A connected call leaves its trail; Recorded events cannot be changed | (feeds LLD-09) | FBR-R1-10 spirit | IC-01 | — | Judged from I tests. | pending |
| S16 | A supervisor reads a queue's status; An agent cannot read queue status | US-10.9 | AC-10.8 | — (R1.0 subset of US-16.1) | Supervisor, Agent | Step 11: the supervisor opens Queues and sees one caller waiting, their wait, agent states and "updated N s ago". An agent sees no Queues entry, and `curl` as an agent gives `PermissionDenied`. | pending |
| S17 | An agent changes state from the Agent page; Queue configuration is not offered to agents | US-10.12; AC-10.8 | — | IC-03 | Agent | Step 3: the agent's navigation shows Agent and not Queues. Keyboard-only state change with a screen reader announcing the new state (PRD accessibility, D-103 manual spot-check). | pending |
| S18 | Deleting a queue a flow uses; A queue with waiting callers cannot be deleted; A missing or disabled queue is refused; A reserved destination kind is refused | AC-03.7; AC-10.9 | INV-12 spirit | AD-06 | Tenant administrator | Deleting "Support" while option 2 uses it is refused, naming the flow. Disabling the queue and republishing is refused, naming the node. The destination picker offers Queue, and Ring group is still not offered. | pending |
| S19 | Queues are isolated per tenant | AC-10.4 spirit | INV-10 | — | Partner developer | With two tenants: `curl` reading or updating tenant B's queue id with a tenant A token gives "not found". I tier RLS. | pending |

## 2. PRD criteria in scope without their own scenario (judged at UAT)

| AC / rule | Persona | How it is accepted | Verdict |
|---|---|---|---|
| **AC-03.18** *(proposed, OQ-4)*: a caller hears music, and within 15 s of joining and at the configured interval hears their position and the expected wait when it can be estimated. The caller is connected to a ready agent by the queue's strategy. After the maximum wait, or when no agent is logged in, the caller reaches the configured destination | Caller | Judged from S9, S10, S12 and S13 together. **Blocked until the owner rules on OQ-4.** Under option (c), US-03.9 alone is judged | pending |
| AC-10.5 complete deployment in the console (queue part) | Tenant administrator | S9: queue, members and flow option done entirely in the console, with no file and no command | pending |
| AC-10.6 nothing reveals Asterisk | Tenant administrator, Agent | No `acdo-`, `atsa-q-`, channel, bridge, `sound:` or `queue-*` file name appears on any screen, refusal, snapshot or API response. Caller ID on the agent's phone shows the queue name and the caller's number | pending |
| AC-10.7 every console action is in the API | Partner developer | Every step of S7, S8, S9 and S16, repeated with `curl` | pending |
| AC-10.8 permissions server-side and reflected | Agent, Supervisor | S6, S16 and S17 | pending |
| AC-10.9 never report success that is not live | Tenant administrator, Agent | After every save and every state change, the console shows what the server returned. A pending logout is shown as pending, never as logged out | pending |
| INV-01 emergency never reaches a queue | — | An emergency number bypasses flows (existing tests stay green). A queue is never an emergency target | pending |
| INV-03 no queue rule ends a connected call | Agent | S2 (logout and force while busy are pending) and S14 | pending |
| INV-05 works with no AI | — | Nothing in the change touches AI | pending |
| PRD accessibility (WCAG 2.2 AA) | Agent, Tenant administrator | axe in every B and R spec (D-103), plus the keyboard and screen-reader walk in S17 | pending |

## 3. Misses, contradictions and deferrals (for the main session)

- **X1. US-03.9 has no AC (A17, OQ-4).** Acceptance uses LLD-03 OD-7's
  wording only if the owner adopts it. Recorded in the proposal as
  blocking for 6.2.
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
