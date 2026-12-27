# UAT — Queues and agents (two handsets)

User Acceptance Testing for `pbx-queues` (design D1–D10). The automated
tiers prove the state machine, dispatch, media and status snapshot (see
`openspec/changes/archive/2026-12-27-pbx-queues/coverage.md`). This pass is what the people
see and hear: an agent logs in on the Agent page, a caller comes in from a
carrier through a call flow into a queue, hears music and their position,
and is connected to an agent; the misses, the abandon and the ends of the
wait behave as configured; a supervisor watches the queue.

The step numbers 2 to 11 are the ones `openspec/changes/archive/2026-12-27-pbx-queues/acceptance.md`
cites (rows S1–S19). **Every step that needs a real call is an owner step**:
it uses the owner's handsets, and nobody else may stop or start them.

**Traceability:** BRD FBR-R1-01, FBR-R1-06, FBR-R1-08; PRD EPIC-03
(US-03.9, AC-03.18), EPIC-10 (US-10.9, AC-10.5–10.9); HLD-20 IC-01 to
IC-04; specs `openspec/changes/archive/2026-12-27-pbx-queues/specs/queues/spec.md` and
`specs/call-flows/spec.md`; D-87, D-91, D-104.

## 1. Environment

| Item | Detail |
|---|---|
| Stack | Dev rig (`make tilt-up`, or the compose stack) and console at **http://localhost:5173**, licensed (`make dev-licence`) |
| Administrator | `dev@example.test` / `e2e-fixture-operator-password`, tenant **Dev Acme** (TENANT_ADMIN) |
| Agents | Two users with role **AGENT**: *Agent A* owning extension **1001**, *Agent B* owning extension **1002** (Extensions → **Assign…**). Each signs in in a separate browser profile or private window |
| Supervisor | One user with role **SUPERVISOR** (no extension needed), in a third window |
| Handsets | The owner's `baresip` phones registered as 1001 and 1002 (UDP 5070/5071). Ask the owner before they are stopped, and restart them afterwards |
| Caller | A third phone that reaches the flow's DID through a trunk: a `baresip` acting as the carrier, set up as `scripts/uat-inbound.sh` does (trunk host = the Docker bridge gateway, a catch-all account sending to the engine's bridge address, `sip:<DID>@<engine>:5060`) on a free UDP port that is **not** 5070/5071; or a real handset calling through a real carrier |
| Sounds | Prompts are Asterisk core sounds; the position is "You are currently caller number *N*, waiting to speak with a representative" |

## 2. Procedure

Mark each step **Pass** or **Fail** and write what differed in the
executed record (section 3).

| # | Step | Expected | Pass/Fail |
|---|---|---|---|
| 1 | **Setup.** As the administrator, check that 1001 and 1002 read *Registered* on Extensions and are assigned to Agent A and Agent B. Create a trunk and a DID for the caller (section 1) | Both extensions are registered and assigned; the DID is listed under Inbound numbers | [ ] Pass [ ] Fail |
| 2 | **Build the queue.** Queues → **Add queue**: Name `Support`, Strategy **Longest idle**, Ring time 15, Retry after 5, Pause agent after missed calls 2, Wrap-up 10, Maximum wait 120, Maximum waiting callers 5, Callers can join **Always**, Overflow destination extension **1002**, Announce **Position in the queue**, First announcement after 15, Repeat every 30. Before saving, try: no overflow destination; Repeat every `20`; later, overflow to `Support` itself. Then save. Open **Members of Support** and add Agent A (position 1, penalty 0) and Agent B (position 2, penalty 0). Try adding a user with no extension | Each wrong save is refused **inside the dialog**, in plain words ("Choose where calls go after the maximum wait", "Announcements every 20 s are too frequent (30-600)", "A queue can't overflow to itself"), with the input kept. The valid save lists `Support`, Longest idle, 2 members. The user without an extension is refused naming them ("… has no extension"). Two tabs editing `Support`: the second save says "Someone else changed this queue; reload" | [ ] Pass [ ] Fail |
| 3 | **Agent login, ready and not ready.** As Agent A open **Agent** (`/agent`) and press **Log in**; then choose Reason **Lunch** and press **Not ready**; then **Ready**. Repeat the login as Agent B. Check each agent's navigation. Use the keyboard only for one state change, with a screen reader on | After Log in the status reads **Ready** and *Extension 1001*. Not ready shows **Not ready** with the reason; Ready returns to **Ready**. The agent's navigation shows **Agent** and no **Queues**. The screen reader announces the new state. Logging in a second agent at 1001 is refused "Extension 1001 is in use by …" | [ ] Pass [ ] Fail |
| 4 | **Carrier call into a flow, into the queue.** As the administrator, in Call flows add a menu on the DID (prompt `sound:demo-congrats`, option `2` → destination **Queue** `Support`, priority 0) and publish. Set Agent B **Not ready**, Agent A **Ready**. From the caller, dial the DID and press `2` | The destination picker offers **Queue** (and no Ring group). The caller is answered and, after the prompt and `2`, hears **music on hold**. 1001 rings within a few seconds; on answer, caller and agent hear each other both ways. Caller ID on 1001 shows the queue name and the caller's number; no engine name appears anywhere (AC-10.6) | [ ] Pass [ ] Fail |
| 5 | **Longest idle.** Both agents **Ready**; Agent A took the last call (step 4), Agent B has been idle longer. Call again and press `2` | **1002** rings first (idle longer), not 1001 | [ ] Pass [ ] Fail |
| 6 | **Ring all, first answer wins.** Edit `Support`: Strategy **Ring all**. Both agents Ready. Call and press `2`; answer on **1001** | Both handsets ring together; when 1001 answers, 1002 stops ringing at once. Agent B stays **Ready** and sees no "missed" toast (a cancelled offer is not a miss). Then, with **Ring agents already on a call** unticked, put 1001 on a direct call to any other phone (not 1002) and call the queue again: the queue skips 1001 and rings only 1002 | [ ] Pass [ ] Fail |
| 7 | **Position announcement.** Both agents **Not ready**. Call and press `2`; wait about 50 s, then hang up | Music plays; about **15 s** after joining the caller hears "You are currently caller number one, waiting to speak with a representative", then music again; it repeats about every 30 s. On this fresh queue **no expected wait** is spoken. The gap in the music around the announcement is short and acceptable (SPIKE-Q2) | [ ] Pass [ ] Fail |
| 8 | **Ends of the wait.** (a) Maximum wait 30, both agents **Not ready**: call and press `2`. (b) Callers can join **When an agent is logged in**, No-agents destination extension **1001**, both agents **Logged out**: call and press `2`. (c) Maximum waiting callers 1, no Full destination, Callers can join **Always**, both agents Not ready: hold one caller, then a second call presses `2` | (a) After about 30 s the caller leaves the music and **1002 rings** as the overflow destination. (b) The caller goes straight to **1001** without music. (c) The second caller hears **busy tone** for about 3 s and the call ends; the first caller keeps waiting. No caller is ever left in silence | [ ] Pass [ ] Fail |
| 9 | **Not ready during a call, wrap-up, Finish.** Restore join **Always**, Maximum waiting callers 5, Maximum wait 120. Agent A Ready, Agent B Not ready. Connect a queue call to 1001. During the call, Agent A chooses **Lunch** and presses **Not ready**. Hang up. On a second queue call, after hang-up press **Finish wrap-up** | During the call the page shows **On a call** and the badge **Not ready after this call** with *Reason: Lunch*; the call is **not** cut. After hang-up: **Wrap-up** with "Wrap-up ends in 0:10", then **Not ready** (Lunch). On the second call (Agent A Ready again), **Finish wrap-up** ends wrap-up at once and Agent A is Ready | [ ] Pass [ ] Fail |
| 10 | **Two misses pause the agent.** Strategy **Longest idle**, Agent A Not ready, Agent B Ready. Call and press `2`; let 1002 ring out (15 s) **twice** without answering | After the second miss Agent B sees the toast "You missed 2 calls and were set to Not ready" and the state **Not ready** (missed). 1002 stops being offered; the caller keeps hearing music until the maximum wait sends them to the overflow destination | [ ] Pass [ ] Fail |
| 11 | **Status panel: supervisor versus agent.** As the supervisor open **Queues** while a caller waits (both agents Not ready). Then as Agent A try `/queues`, and call `GetQueueLive` with Agent A's token | The supervisor sees **Queue status**: `Support` with **Waiting 1**, the longest wait growing, the agent counts by state, and under **Waiting callers** position 1 with the caller's number and *Waiting* (or *Ringing an agent*); "updated N s ago" stays under about 5 s. The supervisor has no **Add queue** or Delete. Agent A has no Queues entry, `/queues` does not show the panel, and the API returns `permission_denied` | [ ] Pass [ ] Fail |
| 12 | **Caller abandons.** Agent A Ready only. Call and press `2`; while 1001 rings, the caller hangs up | 1001 **stops ringing** at once. Agent A stays **Ready** and sees no "missed" toast. The status panel shows no caller waiting | [ ] Pass [ ] Fail |
| 13 | **Offline agent.** (Owner consent needed to stop a handset.) Agent B Ready; stop the 1002 phone for more than 60 s, then restart it | Agent B's page shows **Not ready** (offline) after about 60 s. Restarting the phone does **not** make Agent B Ready again. Logging in at an extension whose phone is stopped is refused "Extension 1002 has no phone connected" | [ ] Pass [ ] Fail |
| 14 | **Delete guards.** As the administrator, delete `Support` while option `2` uses it; disable `Support` and republish the flow; delete it while a caller waits | Each is refused naming the reason: the flow that enters it; the node that names a disabled queue; "1 caller is waiting" (or the count). `Support` remains | [ ] Pass [ ] Fail |
| 15 | **Administrator forces an agent.** During a queue call on 1001, the administrator forces Agent A **Not ready** (API `SetAgentState` with Agent A's principal); then check the audit log | The change is **pending** ("Not ready after this call") and the call continues; the audit log shows actor, target, from and to. An agent token setting another agent's state gets `permission_denied` | [ ] Pass [ ] Fail |

## 3. Executed record

| Step | Date | Who | Result |
|---|---|---|---|
| 1–15 | | Owner, two handsets and a caller | **OWNER STEP, pending.** The automated tiers that cover each step are listed per scenario in `openspec/changes/archive/2026-12-27-pbx-queues/coverage.md`; the carrier-to-agent call with music, position, ring all, missed offers, abandon, overflow and busy are proven by the Go e2e tier (`api/internal/pbx/e2e`, green at the "Final verification after the race fix" gate, 38 packages ok) and the status panel by the console R spec |
