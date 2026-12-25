# Acceptance map: pbx-ivr-flow-graph (D-91)

Written by the product owner at propose time (D-94, `docs/TESTING.md` §8).
Authority: `docs/BRD.md` (FBR-R1-06, FBR-R1-08, FBR-R1-11), `docs/PRD.md`
(EPIC-03, EPIC-08, EPIC-10, INV-xx, §12.1), `docs/hld/20-call-flow-catalogue.md`
(AD-06, PB-04) and `docs/DECISIONS.md` (D-22, D-47, D-89, D-90, D-91).

The UAT procedure is written at task 6.1 by extending `docs/uat/ivr-menu.md`
(the D-90 steps 1–9 stay and must still pass). Console and API steps are
walked by the product owner (Playwright on http://localhost:5173, `curl` or
the generated clients). Every step that needs a real call is an
**OWNER STEP**: it uses the owner's baresip phones 1001/1002 (UDP
5070/5071), and the main session must ask the owner before they are
stopped or used, and restart them afterwards.

Every Verdict starts as `pending`. Values at task 6.1/6.2: `accepted`,
`rejected (reason)` or `blocked (OWNER STEP)`.

Personas: **Tenant administrator** (builds and publishes flows, sets
schedules), **Caller** (the external party on the DID; driven from a
handset), **Partner developer** (the same capability over the API, INV-07).

## 1. Scenario map

| # | Delta-spec scenario | PRD story / AC | BRD / invariant | Catalogue | Persona at UAT | How it is accepted (UAT step or test) | Verdict |
|---|---|---|---|---|---|---|---|
| S1 | Open hours ring the open destination | US-03.7; AC-03.6 | FBR-R1-06 (business hours) | PB-04 | Caller | Schedule Mon–Fri 08:00–17:00 in the tenant zone; call the DID inside a range. The open branch answers. OWNER STEP for the handset; E tier (carrier call) is the automated proof. | pending |
| S2 | Weekends are closed unless a range covers them | US-03.7; AC-03.6 | FBR-R1-06 | PB-04 | Tenant administrator, Caller | Same schedule; a Saturday call (or the E-tier clock) takes the closed branch. In UAT, if the walk is not on a weekend, judged from the E test plus a handset call with a range removed for today. | pending |
| S3 | The time zone decides the local time | US-03.7; PRD §Localisation ("tenant time zone respected everywhere") | FBR-R1-06 | PB-04 | Tenant administrator | Set the tenant zone to `Africa/Douala` in the console; the schedule screen shows ranges in local time and reloads unchanged. Routing at 07:30 UTC is judged from U/E tests (DST cases in U). | pending |
| S4 | Closed hours and holidays use the closed destination | US-03.7; AC-03.6 | FBR-R1-06 (holidays) | PB-04 | Caller | Add today as a tenant holiday; the holiday branch (or closed if none) answers and no menu prompt plays (`ivr-menu.md` step 6, extended). OWNER STEP. | pending |
| S5 | A closed flow with no destination refuses | AC-03.7 | Principle 5 | PB-04 | Caller | Judged from U/I only. **See X2**: for a v2 revision this should be impossible because publish refuses a dead end. | pending |
| S6 | A digit routes the caller | US-03.7; AC-03.6 | FBR-R1-06 | AD-06, PB-04 | Caller | `ivr-menu.md` steps 2–3, on the v2 tree editor. Prompt stops on the key. OWNER STEP. | pending |
| S7 | The menu re-prompts before falling back | US-03.7 | LLD-03 §3.2 | PB-04 | Caller | Press nothing: the prompt plays again (retries 2), then the no-input branch rings. OWNER STEP. | pending |
| S8 | No input or invalid input uses its fallback | US-03.7 | FBR-R1-06 | PB-04 | Caller | `ivr-menu.md` steps 4–5 after retries; with no fallback set, the call ends and Reports show the end reason in words (no `ivr_*` code on screen, AC-10.6). OWNER STEP for the call; console half by PO. | pending |
| S9 | Direct dial reaches an extension | US-03.7 | FBR-R1-06 | PB-04 | Caller | Direct dial on; key `1002` at the prompt; 1002 rings. Also press `*` and `#` options. OWNER STEP. | pending |
| S10 | Closed/holiday never enters the menu | US-03.7 | FBR-R1-06 | PB-04 | Caller | Covered by S4's walk: no prompt heard on the closed branch. OWNER STEP. | pending |
| S11 | A bad destination is refused | AC-03.7; AC-10.9 | FBR-R1-06 | AD-06 | Tenant administrator | In the tree editor, point an option at a missing extension and publish: the refusal names the node in the dialog; Versions still shows the previous active revision. PO walk. | pending |
| S12 | A reserved destination kind is refused | AC-10.8 (not offered), AC-10.9 | FBR-R1-06 | AD-06, IC-01 | Tenant administrator, Partner developer | Console: the destination picker does not offer Queue/Ring group/Voicemail (or shows them disabled with "not yet available"). API (`curl`): a `queue` destination is refused. | pending |
| S13 | Too deep a menu is refused | AC-03.7 | FBR-R1-06 | AD-06 | Partner developer | API publish of a six-level graph (including flow hops) is refused naming the node. W/U tiers. | pending |
| S14 | A menu option enters a second-level flow | US-03.7; **AC-03.6** | FBR-R1-06 (multi-level) | AD-06, PB-04 | Tenant administrator, Caller | **AC-03.6 timed walk:** the PO, acting as a non-engineer with only the console, builds a two-level IVR with business hours (schedule → menu → option to a second menu → extension) and publishes it; time recorded against the 30-minute limit, clicks noted vs 3CX/VitalPBX. The live call through both levels is an OWNER STEP. | pending |
| S15 | An external destination obeys the outbound policy | AC-08.6, US-08.2 | INV-09; FBR-R1-05 | PB-02, PB-04 | Tenant administrator | With the tenant policy national-only, publish an option to `+44…`: refused naming the node. **See X4** for the runtime half. | pending |
| S16 | Closed until the next transition | US-03.7; AC-10.9 | FBR-R1-06; FBR-R1-08 (audit) | PB-04 | Tenant administrator | Set "Closed until next opening" in the console during open hours: the schedule shows the override and when it ends; the audit log has one entry naming the person. A call follows the closed branch (OWNER STEP). | pending |
| S17 | Rolling back to an old revision | US-03.8; AC-03.8 | INV-12; FBR-R1-06 (rollback) | AD-06 | Tenant administrator | Roll back to the D-90 revision from `ivr-menu.md` step 1: it activates in under one minute and the Versions dialog still reads it correctly; `ivr-menu.md` step 7 (live call keeps its revision) re-run. OWNER STEP for the calls. | pending |
| S18 | Deleting an extension a flow uses | US-10.7; AC-03.7 (no dead end created later) | INV-03, INV-12 | AD-05, AD-06 | Tenant administrator | Delete the extension used by option 1: the console shows the refusal naming the flow, in plain words, and the extension remains. PO walk. | pending |

## 2. PRD criteria in scope without a scenario (judged at UAT anyway)

| AC | Persona | How it is accepted | Verdict |
|---|---|---|---|
| AC-03.6 two-level IVR, unaided, under 30 min | Tenant administrator | S14 timed walk (console only, no docs, no API). | pending |
| AC-03.7 refuses dead end **and unreachable step** | Tenant administrator | Build a node not reachable from entry, and a branch with no next: publish refused naming each. **No scenario yet (X1).** | pending |
| AC-03.8 publish applies to the next call, no effect on calls in progress | Caller | `ivr-menu.md` step 7 re-run on v2. Requirement text only, no scenario (X1). OWNER STEP. | pending |
| AC-10.5 / AC-10.7 / INV-07 every capability in the API | Partner developer | Publish a v2 graph, create a schedule, set and clear an override, set the tenant zone, all with `curl`; the console uses the same RPCs (W tier). | pending |
| AC-10.6 nothing reveals Asterisk | Tenant administrator | No context, channel or `sound:` file path appears in errors, node refusals, Reports or the editor. **See F3.** | pending |
| AC-10.8 permissions | Agent, Supervisor | Schedules and override are not offered to non-administrators and are refused by the API (`curl` as an agent). | pending |
| AC-10.9 never report success that is not live | Tenant administrator | After publish and after an override, the console shows the state the server returned; a refused publish keeps the dialog and input. | pending |
| INV-10 tenant isolation | Tenant administrator (two tenants) | A `flow` or `schedule` reference to another tenant's id is refused as "not found", without naming the other tenant's flow (API walk + I tier RLS on `ivr_schedules`). **No scenario (X5).** | pending |
| FBR-R1-08 override audited | Tenant administrator | Covered in S16. | pending |

## 3. Misses and contradictions (for the main session, before apply)

- **X1. AC-03.7 is only partly covered by scenarios.** The requirement lists
  missing entry, unreachable node, missing node reference, input-free cycle,
  missing flow/schedule; scenarios exist only for a bad extension, a
  reserved kind and depth. AC-03.7 names "unreachable step" explicitly: add
  scenarios for an unreachable node and a dead end (and an input-free
  cycle). AC-03.8 "calls in progress unaffected" and "a live call keeps its
  revision" are requirement text with no scenario.
  **Resolved (2026-12-25):** scenarios "An unreachable node is refused", "A dead end is refused", "A cycle without caller input is refused" and "A call in progress keeps the revision it started on" added; tasks 1.1, 1.5, 3.1, 3.2.
- **X2. "A closed flow with no destination refuses" contradicts AC-03.7.**
  A dead end is a publish-time refusal; a runtime refusal should only be
  reachable for v1 revisions read as v2, or after a referenced object
  disappeared. Restate the scenario as the v1/legacy or the
  stale-reference case, or drop it.
  **Resolved (2026-12-25):** "A closed flow with no destination refuses" keeps its name (archive cannot drop a living scenario) but is restated as a publish-time dead-end refusal (AC-03.7; task 3.1) plus "A branch that cannot be routed at call time ends the call with a reason" as defence in depth only (design D3; task 1.5).
- **X3. Deleting other referenced objects is unguarded.** Only extension
  deletion is checked. Deleting or deactivating a flow that another active
  revision enters (`flow` destination), or deleting a schedule an active
  revision uses, creates the dead end AC-03.7 forbids. Extend the guard, or
  define the runtime fallback and record it.
  **Resolved (2026-12-25):** guard extended to flows and schedules (design D7); scenarios "Deleting a flow another flow enters" and "Deleting a schedule a flow uses"; new task 5.2.
- **X4. Compliance on every dial (INV-09, AC-08.1, AC-08.6).** S15 checks
  the outbound policy at publish only. The policy, spend cap or suspension
  can change after publish, so the `external` route must be screened at dial
  time through placement (design task 3.2 says so; no scenario). Add a
  scenario "an external destination refused at dial time ends the call with
  a stated reason". Emergency (INV-01) is unaffected: it bypasses menus and
  inbound IVR is not on that path.
  **Resolved (2026-12-25):** design D9; scenario "An external destination refused at dial time ends the call with a stated reason"; task 3.2.
- **X5. Tenant isolation (INV-10)** for `flow` and `schedule` references and
  for node-naming refusals has no scenario. Error text must not name another
  tenant's flow.
  **Resolved (2026-12-25):** scenarios "A reference to another tenant's object is refused as not found" (task 3.1, design D6) and "Schedules are isolated per tenant" (RLS on `ivr_schedules`, task 2.2).
- **X6. US-03.8 / US-10.8 "test before publishing / see what a caller will
  experience"** is out of scope (`TestFlow` deferred; catalogue line 201).
  Accepted as a deferral, but US-03.8 and US-10.8 stay partially unmet after
  this change, and AD-06 should stay "Partial" until `TestFlow` ships.
  **Resolved (2026-12-25), deferral kept:** stated in proposal "Out of scope": US-03.8 and US-10.8 partly unmet; AD-06 stays Partial until `TestFlow` ships.
- **X7. FBR-R1-06 "department routing" and AC-03.14 (ring group reachable
  from a menu option)** depend on reserved kinds; correct to defer, record
  as open against `pbx-queues` and ring groups.
  **Resolved (2026-12-25), deferral kept:** stated in proposal "Out of scope": FBR-R1-06 department routing and AC-03.14 open against `pbx-queues` and ring groups.
- **X8. Reserved kinds disagree.** The spec lists `queue`, `ring_group`,
  `voicemail`; design D2 also lists `voicemail_main`, `conference`,
  `park_lot`, `ai_agent`. Align them.
  **Resolved (2026-12-25):** design D2 is the single list; the spec requirement now names all seven reserved kinds (`queue`, `ring_group`, `voicemail`, `voicemail_main`, `conference`, `park_lot`, `ai_agent`) instead of pointing at the design.

## 4. Industry-flow gaps (3CX, VitalPBX, FreePBX), findings not blockers

- **F1.** No invalid-input or timeout announcement before the re-prompt
  ("That is not a valid option"); VitalPBX and FreePBX have both. Today the
  same prompt simply replays.
- **F2.** No "repeat menu" or "back to previous menu" key; achievable with a
  `goto` to a node, but the editor should offer it as a named choice.
- **F3.** Prompts are still engine sound names (`sound:demo-congrats`)
  until prompt upload ships; this edges against AC-10.6 and principle 4.
  The editor should present a prompt picker with friendly names.
- **F4.** Direct dial reaches any tenant extension; 3CX/VitalPBX let the
  administrator restrict it. Acceptable for R1.0; note for later.
- **F5.** US-03.7 says "visually"; the tree editor is the D-91 decision
  (canvas later) and is not re-litigated here. AC-03.6's timed walk is the
  judge.

## 5. Overall

See "Acceptance 2026-12-25" below (the per-row Verdict columns above are left as written at propose time).

## Acceptance 2026-12-25

Product owner, at change end. Evidence: console walked on the rig (app at HEAD, schema 29) by re-running the real-API Playwright specs `flows.rig`, `schedules.rig`, `extensions.rig` (13 passed, 48 s, axe clean), a read of the editor source (`FlowEditor.tsx`), and the automated evidence in coverage.md ("Slice-3/4 gate", "Change end (6.1)"). Every call-path criterion rests on automated tiers (E carrier calls with RFC 4733 digits, U, I); handset steps are OWNER STEP and non-blocking because those tiers cover the data path. Baresip phones untouched. X6 (TestFlow) and X7 (department routing, AC-03.14) deferred, out of scope.

| Item | Verdict |
|---|---|
| S1, S2, S4, S10 open/closed/holiday routing | accepted (E `TestIVR_CarrierCallInsideHoursRingsOpenExtension`, `...UncoveredWeekday...`; U/I). Handset: OWNER STEP, pending |
| S3 zone | accepted (R "sets the tenant zone and adds a weekday schedule" re-run green; U DST cases) |
| S5 closed flow, no destination | accepted (restated per X2: publish-time dead-end refusal, runtime defence in depth) |
| S6, S9 digit and direct dial | accepted (E two-level and direct-dial carrier tests green); handset OWNER STEP, pending |
| S7, S8 re-prompt and fallbacks | accepted with finding: U and I only, no E for the re-prompt (recorded gap); handset OWNER STEP, pending |
| S11, S13, S15, S12 refusals naming the node | accepted (B "refused publish marks the named node", "external number the policy refuses is marked on its node"; R refusal in dialog). Reserved kinds are simply not offered in the editor; API refusal by W/U |
| S14, AC-03.6 two-level IVR, unaided under 30 min | blocked (OWNER STEP): the tree editor builds and republishes a two-level graph (R re-run green) but the timed non-engineer walk and 3CX/VitalPBX click comparison were not performed by anyone |
| S16 override, audit | accepted (R "forces closed until next and clears it" green; I `TestSetScheduleOverride_IsAudited`); call behaviour OWNER STEP |
| S17 rollback, AC-03.8 live call keeps revision | accepted for data path (B rollback specs, I/U); handset re-run of step 7 OWNER STEP, pending |
| S18 delete refusals (extension, flow, schedule) | accepted (R re-run: each refusal names the flow, the object remains) |
| AC-03.7 unreachable, dead end, cycle | accepted (I/W per X1 scenarios; B dead-end marked on node) |
| AC-10.5/10.7 INV-07 API parity | accepted (W tier; console uses the same RPCs) |
| AC-10.6 nothing reveals Asterisk | rejected for prompts, as a finding not a blocker: Prompt is a free-text field taking engine sound names (F3) |
| AC-10.8 permissions | accepted (B: agent not offered Call flows or Schedules; agent at /flows told admin rights are needed) |
| AC-10.9 no false success | accepted (refused publish keeps dialog and input) |
| INV-10 isolation | accepted (R "second tenant sees none of the first tenant's schedules", RLS I) |
| INV-01, calls in progress, AI out of path | no risk seen; inbound IVR is off the emergency path; D-91 keeps revision per call |

Findings (not blockers): F1 no "not a valid option" announcement; F2 no named repeat/back choice; F3 Prompt is free text of engine names, needs a friendly picker before prompt upload; F4 direct dial reaches every extension; no E for re-prompt; the timed AC-03.6 walk is still owed.

**Overall: ACCEPT WITH FINDINGS.** Owner steps 9-16 and 17-19 on handset/console and the AC-03.6 timed walk stay pending.
