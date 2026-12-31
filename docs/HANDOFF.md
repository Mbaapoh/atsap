# Handoff — where AtsaPBX stands and how to continue

**Written:** 2026-11-01; **revised 2026-11-07** after an architecture
review, so that anyone (a person, Claude, DeepSeek or another model) can
pick up exactly here. Read this
first, then [PROGRESS.md](PROGRESS.md). When this file and PROGRESS,
DECISIONS or `openspec/specs/` disagree, **they** win; fix this file.

> **2026-12-27: `pbx-queues` is done** (37/37; migrations 0032–0035; PR #6
> and PR #7 merged). Agents, queues, the `queue`
> destination kind, the dispatcher, announcements, overflow and queue
> status all ship. **Pending the owner:** the handset UAT
> [`docs/uat/queues.md`](uat/queues.md). Next: §1 row 2 (`pbx-voicemail`).
> Antigravity has `ivr-menu-shortcuts` in draft PR #9. The new rig traps
> are in §6.
>
> **2026-12-25: nothing in flight.** `pbx-ivr-flow-graph`,
> `console-review-fixes`, `licensing-daily-confirmation` and
> `console-a11y-scan` are archived; the IVR change's working notes (how
> tasks were run, the rig traps met) are kept in
> [`continuation.md`](../openspec/changes/archive/2026-12-25-pbx-ivr-flow-graph/continuation.md).
> Next: §1 below.
>
> **Open questions settled 2026-12-26:** the `pbx-queues`, `calls-role-scoping`,
> IVR (F2, F4, no-input) and unattended-choice questions are all decided in
> [D-104](DECISIONS.md).

---

## 1. The next work, in order (revised 2026-12-27)

Phase A is **done** and pilot-ready (every A1–A5 flow and every
before-pilot item is closed; see PROGRESS). Phase B is in progress.

| # | What | State | How to start |
|---|---|---|---|
| −1 | **Owner decisions** in `docs/lld/OPEN-DECISIONS.md` (A1–A24: dependencies, security trade-offs, legal and scope), then the **spikes** listed there | LLDs ready (D-98, verified 2026-11-10; HLD-20 §11) | Walk the list with the owner; record answers as D-numbers |
| ✓ | **`console-review-fixes`**: Call flows republish no longer wipes the IVR menu, dialog refusals show in the dialog, the missing browser/real-API specs and the Medium/Low findings (PROGRESS R5–R7) | **Done** 2026-12-25 (18/18): 6.1 gate green, 6.2 accepted with findings F-A, F-B; archived 2026-12-25 | — |
| ✓ | **`licensing-daily-confirmation`**: `EntitlementConfirmer` port, `local` confirmer, hourly `ConfirmationWorker` (D-102) | **Done** 2026-12-25 (7/7); archived as `2026-12-25-licensing-daily-confirmation` | — |
| ✓ | **`console-a11y-scan`**: every console browser (B) and rig (R) test runs an axe WCAG 2.0/2.1/2.2 A/AA scan through one shared fixture; a Vitest guard catches specs that skip it (D-103) | **Done** 2026-12-25; archived as `2026-12-25-console-a11y-scan` (the exclusion list is empty) | — |
| ✓ | **`pbx-ivr-flow-graph`**: typed destinations, multi-level node graphs, IANA-zone schedules with override, re-prompt, direct dial, delete guards | **Done** 2026-12-25 (25/25, D-91), accepted with findings; archived 2026-12-25. Owner steps: `docs/uat/ivr-menu.md` 9-16 on a handset, the timed AC-03.6 walk | `/opsx:archive pbx-ivr-flow-graph` |
| ✓ | **`pbx-queues`**: ACD queues, console agents and state, the `queue` destination kind, queue status (LLD-03 §3.1.1, §3.3) | **Done** 2026-12-27 (37/37, D-104); archived as `2026-12-27-pbx-queues`. PR #6 and PR #7 merged. Owner step: `docs/uat/queues.md` on handsets | Hot-desk is `pbx-hot-desk`, callback is `pbx-queue-callback`, and listen/whisper/barge is `pbx-supervision` |
| 2 | **`pbx-voicemail`** (LLD-03 §3.4) with the shared encrypted recording store `internal/recordingstore` (`local` backend, `rewrap`); then **`recording-store-s3`** (the `s3` backend and bring your own bucket); then recording governance (LLD-09) | **In progress** (Claude Code): `pbx-voicemail` proposed, decisions VQ-1–VQ-16 recorded as D-106, PR #11; migrations 0036–0038. `recording-store-s3` proposed in PR #12 (migration 0039), **blocked** on the owner's approval of `github.com/minio/minio-go/v7` and the MinIO image (D-106 VQ-13) | Follow `openspec/changes/pbx-voicemail/tasks.md` from 0.3 (SPIKE-V1, SPIKE-V2), then slice 1. Next free migration for others: 0040 |
| 3 | **`reporting-cdr-ledger`**: an event-fed, INSERT-only CDR replaces the read over telephony tables | Flagged (D-92) | Before the R1.0 gate |
| 4 | **Call control**: hold, transfer, conference (FBR-R1-01; park dropped per D-107); `HoldParticipant` and `TransferParticipant` are stubs | Not ordered by the owner yet | Ask the owner where it goes |
| ✓ | **`calls-role-scoping`**: `ListCalls`/`GetCall` follow Reports' role rule (PROGRESS R3) | **Done** 2026-12-26; archived 2026-12-26 | `/opsx:archive calls-role-scoping` |
| 5b | **`ivr-menu-shortcuts`**: "Repeat this menu" and "Back to previous menu" editor shortcuts compiling to `goto` nodes (F2), and an optional per-menu direct-dial allow list (F4); D-104 | **Antigravity**, draft PR #9 (proposal) | Review Antigravity's PRs (proposal and first code approved at f597d33; PR #7 merged, rebased) |
| 6 | **MFA and company-domain SSO** (LLD-02 revision 4) | Designed | Before GA |

**Follow-ups found 2026-12-25** (none is proposed yet):
- **F-A, flow refusals name no field** (`console-review-fixes`
  acceptance): a refused create or publish shows only "Some details are
  not valid. Check them and try again.", so a taken DID is never named.
  Map the server's field violation to a field error on the DID (or
  prompt, or destination).
- **F-B, the browser phone outside /phone** (same acceptance): there is
  no in-call indicator on other pages, and a full page reload mid-call
  leaves the far end in call for more than 10 s (no BYE). Candidate for
  the softphone DTMF keypad and ringtone change, which is also still
  open (R7, out of scope in `console-review-fixes`).
- **IVR flow graph findings** (acceptance 2026-12-25, none proposed):
  prompts are free-text sound names (AC-10.6, needs a prompt library),
  no "not a valid option" announcement, no named repeat/back choice,
  direct dial reaches every extension, no e2e for the re-prompt, and the
  open question of a tenant-level outbound class for a flow's `external`
  destination (design D6, needs an owner decision).
- **Owner steps pending:** `docs/uat/ivr-menu.md` step 9 on a handset
  (republish without edits, digit 1 still routes), and live Google
  sign-in (`docs/uat/google-sign-in.md`). Neither blocks; the data path
  and the mocked Google flow are proven.
- **`licensing-remote-confirmer`**: the `remote` adapter (vendor
  entitlement service, D-14) behind the D-102 port. Until it ships, grace
  ends only on expiry or tamper.
- ~~**Integration tests that default to the live database**~~ — fixed
  2026-12-25: every test default is `atsapbx_test`, and
  `TestNoLiveDatabaseURLInTests` (`api/internal/testguard_test.go`) fails
  if a live-DB URL reappears. Still set both URLs explicitly (§4).
- ~~**App image build hangs** at `go mod download`~~ **Fixed 2026-12-26.**
  It never hung: the rig's link is ~0.4 MB/s, so the module download
  (hundreds of MB) plus a stale base image (`golang:1.26-bookworm` was
  re-pulled, ~170 s) took minutes with no output. `api/Dockerfile` now
  uses BuildKit cache mounts for `/go/pkg/mod` and the build cache. Cold
  `docker compose ... build app` was 5m18s (use `--progress=plain` to see
  it move); a warm one is seconds. Deploy with `build app` then
  `up -d --no-deps app`; the host-built-binary workaround is retired.
- **Console tests need Node 24** (`console/mise.toml`); the global mise
  default is 26, and `mise exec` can hang. Kill it after 60 s and run the
  underlying command.
- **Go toolchain is 1.26.12** (`.mise.toml`), but the race recipe's cached
  image is now pinned to `golang:1.26.12-bookworm` (fixed 2026-12-26; the Dockerfiles pin it too).
- ~~13 `ORPHANED` projected extension endpoints~~ **Closed 2026-12-25.**
  The browser-phone teardown ignored the delete's status and reused a
  token from a session the test had signed out. It now signs in afresh
  and fails on non-2xx. Reconcile `--fix` repaired 13; now 0 ORPHANED,
  and a spec run added none.

**Flows:** [hld/20-call-flow-catalogue.md](hld/20-call-flow-catalogue.md)
lists every PBX, contact-centre, outbound and predictive flow with its
status. Realtime sequences are in
[hld/21-media-and-call-control-flows.md](hld/21-media-and-call-control-flows.md)
(D-95, D-96). The catalogue's §10 is the remaining design backlog:
call-control spikes, then a telephony LLD revision, then
`telephony-call-control`.

The full list of what was kept and what was flagged is in
[PROGRESS.md § Architecture review 2026-11-07](PROGRESS.md).

**Scope (D-97, 2026-11-07):** BRD v1.1 and PRD v1.2 put these in R1.0:
- pickup, ring groups, forwarding, follow-me and DND;
- caller-ID presentation;
- queue callback;
- live listen, whisper and barge;
- jurisdiction abandonment rules for power dialling.

The AI voice agent is an R2 add-on. Omnichannel stays beyond R3.

**Scope update (D-107, 2026-12-27):** R1.0 desk-phone provisioning targets budget Chinese SIP families (Yealink T3x/T4U, Grandstream GRP260x/26xx, Fanvil X/V) plus generic RFC 3261 SIP onboarding with an opt-in CIDR-locked HTTPS claim window (A5, A16). Legacy Fax (EPIC-13 / FBR-R1-16), Call Park (PB-11), and hardware BLF lamps (SPIKE-P1) are dropped from scope; Hold, Transfer, Conference, ACD Queues, and Console Presence remain in R1.0.

**AI:** the BRD makes AI optional and provider-neutral (VP-5, D-23). No AI
code exists yet; LLD-10 is the design. The R1.0 gate requires call audio
streamed to two providers, so an audio-tap spike (snoop or external
media over ARI) should be scheduled before R1.0. Ask the owner when.

---

 and `--ignore-unfixed`).

---

## 2. What was done this week

### 2026-12-27 — voicemail decisions recorded (`pbx-voicemail` 0.2, D-106)

`pbx-voicemail` is proposed (PR #11) and its sixteen decisions VQ-1 to
VQ-16 are recorded as D-106, with the owner's answers of 2026-12-27: an
administrator listens to a mailbox only with an audited reason; audio is
kept on local disk or any S3-compatible service, with a tenant's own
bucket and encryption at rest on every backend; platform key rotation
(`rewrap`) is in scope; the S3 backend and bring your own bucket are the
follow-up change `recording-store-s3` (PR #12), blocked on the owner's
approval of `minio-go/v7` (VQ-13). PRD gains AC-03.20; A23's voicemail
half is adopted; HLD-04 §10 gains the "Shared infrastructure modules"
note for `internal/recordingstore`, and LLD-09 §2 and §4.5 point at it.
No code yet. Next: the spikes (tasks 0.3, 0.4), then slice 1.

### 2026-12-27 — queues and agents (`pbx-queues`, D-104)

Done (37/37). Archived as `2026-12-27-pbx-queues`. PR #6 (slice 1) is
merged, and PR #7 (slices 2-5) is open for a cross-agent review.
Migrations 0032 (agents), 0033 (queues), 0034 (queue entries) and 0035
(queue events) replace LLD-03's provisional 0045–0048 (D-100).
- **Built:**
  - console agent states with reason codes, wrap-up and the 5 s sweeper;
  - queues and members, with the `queue` destination kind in call flows;
  - one dispatcher per queue (session advisory lock, `acd_wake`, recovery);
  - six strategies in penalty tiers;
  - MOH with position and EWT announcements;
  - max wait, full, join-empty and leave-empty;
  - `queue_events`;
  - the polled `GetQueueLive` status panel.

  Telephony gained `QueueMedia` (LLD-01 §23.1 "As built"), one lock per
  live call and a startup sweep. LLD-03 §3.1.1 and §3.3 record the
  departures.
- **Gates found and fixed:**
  - after an app restart the offer leg kept ringing (3.7, the startup
    sweep);
  - a data race between `Leave` and a hang-up (5.3, the per-call lock);
  - four agent-facing console defects (6.2).
- **Proof:** the change's `coverage.md` has it: full Go e2e (38 ok), race,
  I, console C 873, B 94, R 54 and UAT 3, `make quality`, the ratchet and
  the three phone UATs. The product owner accepted it with notes.
- **Open:** the handset UAT `docs/uat/queues.md` (owner). The new gaps
  are in PROGRESS *Open gaps*: staffed counts unregistered phones, the
  `queue-thankyou` fallback, single-instance `LiveCalls`, the N+1 name
  lookup, and agents without a scoped own-extensions read.

### 2026-12-26 — calls follow the caller's role (`calls-role-scoping`, PROGRESS R3)

Done (archive pending). `identityapp.SeesTenantCalls` is the one rule
(administrators and supervisors see the tenant, everyone else only calls
they took part in); reporting and a new telephony `CallQueries` both use
it. `ListCalls` narrows by participant in the store; `GetCall` answers
`NotFound` "call not found" for unknown, foreign and not-a-participant ids
alike (no store text). In-flight calls stay in an agent's history (D-104).
The console words it ("Calls you took part in"); the server decides.
- **Proof:** Go e2e `TestCalls_AgentSeesOwnCallsOnly` on the running app,
  rig spec `calls.rig.spec.ts` (agent who owns an extension; administrator).
  Gate results are in the change's `coverage.md`.

### 2026-12-26 — IVR caller feedback (`ivr-caller-feedback`)

Done (archive pending). A wrong key (or an unknown dialled number) with
retries left plays `pm-invalid-option` then the prompt as one ARI playback
(`Play.Announce`); a timeout re-prompt and the last miss do not announce;
a v1-converted menu (retries 0) is unchanged. Publish refuses a `play`
step without a prompt, naming the node, and the console marks the Prompt
field (F1, the re-prompt e2e gap and the F-A publish half are closed).
- **Proof:** carrier e2e `TestIVR_CarrierWrongDigitHearsAnnouncementThenFallback`
  and `TestIVR_CarrierNoDigitRepromptsThenFallback` read the audio the
  caller receives (RTP bursts from the carrier container) against the GSM
  file lengths; full Go I (45 packages), e2e (38), race, console C 752, B
  74, R 49, UAT 3, `make quality`, ratchet, secrets.
- **Task 1.5:** the menu's no-input timer now starts when the prompt ends
  (120 s safety bound), so a re-prompt with the announcement (4.6 s) no
  longer eats the 5 s timeout; the wrong-digit e2e runs at the default 5 s.
- **Owner step:** hear the announcement on a handset (`docs/uat/ivr-menu.md`
  step 21). Questions Q1-Q3 are in the change's proposal.

### 2026-12-26 — in-call keypad and ringtone (`softphone-keypad-ringtone`, R7)

- **Done** (all tasks; archive pending): a Keypad on /phone while in a call
  (RFC 4733 via `sendDtmf`), a Web Audio ringtone for incoming calls with a
  remembered "Mute ringtone", and WEBRTC endpoints pin `dtmf_mode`
  `rfc4733` (drift-checked; after deploy `pbx reconcile --fix` repaired 30
  rows).
- **Proof:** rig R specs: browser A presses 1 and an IVR menu rings
  browser B; an `AudioContext` spy sees the ring graph start on the
  invitation and stop on Answer. Lint 0, Go U, full I, full Go e2e, console
  C (748), B (71), R (49), UAT (3), `make quality`, secrets. Results in the
  change's `coverage.md`.
- **Rig trap:** an extension cannot dial a call flow's number (flows are
  entered from a trunk). The R spec loops through the engine: a trunk to
  `asterisk:5060` recognising Asterisk's own address plus a `+44207` route.
  Never run `docker exec deploy-app-1 atsap-api` bare: it starts a second
  app that takes over the ARI Stasis app; `docker restart deploy-app-1`
  clears it.
- **Owner steps:** `docs/uat/browser-calling.md` 10-13 (ears, screen reader).

### 2026-12-26 — a call stays visible and a vanished page releases the far end (`softphone-call-presence`, F-B)

- **Done** (all tasks; archived 2026-12-26):
  an in-call region on every console route but /phone (who, ticking time,
  Return to call, Hang up/Cancel); `pagehide` ends the call (BYE/CANCEL);
  migration 0030 adds `rtp_timeout`/`rtp_timeout_hold` to `ps_endpoints`
  and the projector sets 30/300 on WEBRTC rows (SIP rows null), in the
  drift check. After deploy, `pbx reconcile --fix` repaired 33 existing rows.
- **Proof:** rig R specs (`browser-phone.rig.spec.ts`): region on another
  page and Hang up there ends it; reload and page close release the far end
  in under 3 s; a crashed renderer (no BYE) is hung up by Asterisk 30.3 s
  later (`@slow`). Lint 0, Go U, full I, full Go e2e, console C (697), B
  (69), R (47), UAT (3), SCA, secrets, audit green.
- **Coverage fix:** the gate was first 0.04% under the Go unit floor; the
  drift comparison moved into a pure, unit-tested `endpointDrift`, giving
  82.8% of 6294 statements (floor ratcheted to 82.7).
- **Done** (3/3, archive pending): `CreateFlow` and `CreateInboundNumber`
  refuse a number the tenant already uses with `ALREADY_EXISTS` and a
  `NumberTaken` detail (`number`, `used_by_kind`); Add flow and Add inbound
  number show it on the Number field. Never names another tenant's data.
- **Proof:** lint 0, Go U, full I on `atsapbx_test`, full Go e2e, console C
  (681), B (65), R (43), console UAT (3), `make quality`, `make secrets`,
  a rig walk. Results in the change's `coverage.md`.
- **Rig trap found:** commit 5b5f014 pointed the three Go e2e DB defaults
  at `atsapbx_test`, but the e2e tests must use the database the rig app
  serves, so the full e2e failed ("relation tenants does not exist"). Fixed
  test-only: set `E2E_DATABASE_URL` (live rig URL) for the Go e2e run
  (`dburl_test.go` in each e2e package; the default stays `atsapbx_test`).
- `console/e2e/telephony.rig.spec.ts` (A4) expected the old inbound
  duplicate text; it now expects the field message.
- **Still open:** F-A publish half (a missing prompt is not named).

### 2026-12-25 — IVR flow graph (D-91)

`pbx-ivr-flow-graph` (25/25; archived 2026-12-25). Typed destinations
(`extension`, `flow`, `hangup`, `external`), multi-level menus as a node
graph, weekly schedules in an IANA zone with a manual override, re-prompt
and direct dial, and delete guards for extensions, flows and schedules.
- Migrations 0026 (graph revisions), 0027 (carrier ingress matches a
  flow's DID), 0028 (schedules, tenant zone), 0029 (graph-only revisions).
  Pure code lives in `internal/pbx/ivrflow` and `pbx/postgres/flowdoc`.
- v1 revisions are converted to graphs on read, never rewritten; the v1
  `config` is accepted for one release.
- Delete refusals carry `ExtensionInUse`, `FlowInUse`, `ScheduleInUse`
  details; publish locks what it references `FOR KEY SHARE`.
- **Defects found by gates:** G7 (carrier calls never reached flows since
  D-77; migration 0027) and F5 (the Go unit coverage floor fell to 58%;
  fixed by moving unit-tested code into `ivrflow`/`flowdoc`, 82.2%).
- **Review catches:** a playback race, a deadlock between publishes that
  enter each other's flows (SHARE to KEY SHARE), flow fan-out multiplying
  validation work, and a wrong override end time.
- **Proof:** full Go I on `atsapbx_test`, full e2e (two-level carrier call
  with RFC 4733 digits, direct dial), race, console C/B/R, `uat-inbound`,
  `uat-auto`, `uat-placement`. **Not done (owner):** handset steps 9-16,
  the timed AC-03.6 walk. Accepted with findings; see PROGRESS gaps.

### 2026-12-25 — console accessibility scan (D-103)

`console-a11y-scan` (tasks 0.1–1.3 done; 1.4 in progress, not archived).
Console tests only, no product code:
- `@axe-core/playwright` 4.14.1 (with `axe-core` 4.14.1, MPL-2.0,
  dev-only), owner-approved, with a test-only licence override in
  `quality/osv-scanner.toml` (D-103).
- `console/e2e/support/test.ts`: an auto fixture scans the page at the
  end of every passing B and R test with the WCAG 2.0/2.1/2.2 A/AA tags;
  `expectAccessible` scans mid-test. Exclusions live in
  `e2e/support/a11y-exclusions.ts` (empty), filtered after the scan,
  scoped by rule, selector or spec, and fail when expired.
- Every `e2e/*.spec.ts` and `*.rig.spec.ts` imports `test` from
  `./support/test`; `e2e/support/imports.test.ts` enforces it.

**Proof:** at 1.2, B 58 passed and R 39 passed with zero axe findings, so
1.3 had nothing to fix. At 1.4 (same console code): console lint,
typecheck, U/C 638/638 with coverage (console floors ratcheted to
97.3/90.2/99/98.3), `npm audit --omit=dev` clean, gitleaks clean, OSV
and govulncheck clean. B and R were not re-run at 1.4; they run again in
the next `pbx-ivr-flow-graph` gate. **Not done:** the product-owner
keyboard and screen-reader spot-check (`acceptance.md`) and the archive.

### 2026-12-25 — console review fixes (PROGRESS R5–R7)

`console-review-fixes` (18/18; archived 2026-12-25). Console only, plus one
server defect the rig spec found:
- Call flows: one wire mapper, so republishing without edits keeps the
  menu, timeout and fallbacks; create and publish refusals show inside the
  open dialog; malformed menu entries are refused with a field error;
  rollback is confirmed; Call flows is offered to administrators only.
- `ListFlowVersions` returned 500 for every flow (the store query missed
  the D-90 menu columns); fixed, no RPC change.
- Outbound protection takes caps in route-cost units and validates before
  saving.
- The browser phone unregisters on sign-out, session end and tenant
  switch, and asks first during a call.
- Reports shows direction and end reason in plain words; the Google
  callback restores `returnTo` and uses the console's sign-in wording.

**Proof:** console C 617/617, B 51, R 36 and console UAT 3; full Go
integration on `atsapbx_test`, full Go e2e, race, the three phone UATs,
SCA, secrets and the coverage ratchet (`coverage.md`). The 6.1 gate first
failed on the licence rig specs (F1), govulncheck (F2) and the Go unit
coverage floor (F4); all three were fixed and re-run green. Acceptance:
ACCEPT WITH FINDINGS (F-A, F-B; §1). Not done: the DTMF keypad and
ringtone, and two owner steps (§1).

### 2026-12-25 — daily licence confirmation (D-102)

`licensing-daily-confirmation` (7/7, archived 2026-12-25). Nothing called
`VerifyDailyEntitlement` before, so every installation went Degraded seven
days after activation. Now:
- an `EntitlementConfirmer` port with a `local` adapter re-verifies the
  stored token's signature, expiry and instance;
- `VerifyDailyEntitlement` touches `last_confirmed_at` only when
  `Confirm` succeeds;
- `ConfirmationWorker` runs at boot, then hourly, and confirms when the
  last confirmation is at least 24 h old;
- `LICENSING_CONFIRMER` selects the confirmer (default `local`); an
  unknown value fails startup.

**Trade-off (owner, D-102):** until `remote` exists, grace ends only on
expiry or tamper. **Proof:** U, I and W on `atsapbx_test`, full Go e2e,
lint and race (§6 container), all green. On the rig, the worker
re-confirmed an aged `last_confirmed_at` at boot (`coverage.md`).
Follow-ups are listed in §1.

### 2026-11-07 — architecture review and documentation reconciliation

**Who did the 2026-11-02 to 2026-11-05 work.** The owner reports that
DeepSeek made it through the agent tooling. Every commit carries the
standard co-author line, so read authorship from this note, not the
trailer.

**What it covered.** The review checked every change from D-79 to D-90
against the BRD, PRD, HLD and vendor practice.
- **Most of it is aligned and kept.** The list is in PROGRESS.
- **Two designs are flagged for refactor.** The IVR model is D-91 and is
  next; reporting's cross-context read is D-92.

**Documents fixed.**
- `DECISIONS.md`: D-81 to D-90 had been inserted in reverse order and
  are now in number order, with content unchanged.
- `PROGRESS.md`: the stale "Active changes" row, the Phase B and LLD
  statuses, and the open gaps that were already closed.
- This file.
- `LLD-03` §3.2.1 (shipped versus the target IVR).
- `HLD 04` §5 (reporting implementation status).
- `PRIOR-ART` (IVR sources, and the CDR claim corrected).
- **OpenSpec repair.** The main specs `pbx-core/call-flows` and
  `reporting/call-records` had no `## Purpose`/`## Requirements` sections,
  so OpenSpec could not parse their requirements and would have refused
  the next archive. Both are repaired, and `openspec validate --specs
  --strict` passes 22/22. **Run it before every archive.**

**Process drift to stop.** From 2026-11-02 each change landed as one
squashed commit, and two commits bundle two changes each. From
`pbx-ivr-flow-graph` on, go back to one commit per task (§3.1).


### 2026-11-05 — IVR menu (D-90)

`pbx-ivr-menu` adds a prompt, up to ten DTMF branches, a timeout and
no-input/invalid destinations to an immutable flow revision. Telephony
answers, plays over ARI, collects a digit and routes; closed/holiday never
enters the menu; publish validation refuses a missing destination or a
prompt-less menu. The console Call flows editor exposes all fields. Unit,
integration, e2e and race tiers pass; a real handset pressing digits is
the documented UAT (`docs/uat/ivr-menu.md`).

### 2026-11-04 — missing Phase B/C LLDs written

The design gaps are closed on paper: `LLD-04` compliance (DNC, local-time
windows, opt-out, abandonment), `LLD-05` webhook delivery, `LLD-06` dialer
(preview/power R1, predictive R2), `LLD-09` full reporting (CDR, usage,
quality, recording metadata/retention/access audit) and `LLD-10` AI
pipeline. `LLD-02` gained MFA/company-SSO revision 4; `LLD-03` gained
IVR-menu, queues/agents/hot-desk and voicemail designs. Vendor research
(3CX, VitalPBX, Vodia, FusionPBX, Asterisk) and the deliberate differences
are in `docs/lld/PRIOR-ART.md`. All are **designs**, not implemented
except the slices already delivered.

### 2026-11-04 — IVR routing (D-89)

`pbx-ivr-routing` attaches a DID to a versioned flow with open/closed
destinations, UTC business hours and a holiday calendar. Inbound routing
checks flows before direct DIDs; a holiday or closed hours rings the
closed destination. Publish appends an immutable revision and rollback
moves the active pointer; both are audited. The console gains Call flows
and a holiday calendar. The DTMF menu/prompt is the next slice.

### 2026-11-04 — call-record reporting (D-88)

`pbx-reporting` adds participant attribution at call creation, a
read-only ReportingService over terminated calls, agent-scoped reads, an
audited CSV export and the console Reports page. The operational Call
history remains separate. Quality scores, recordings and retention are
the remaining LLD-09/recording slices.

### 2026-11-04 — image scan closed and Phase B opened (D-86, D-87)

The Asterisk image is now a multi-stage runtime (~0.8 GB) with no build
toolchain or Python. `make image-scan` passes: the API image is strict,
the Asterisk runtime fails on fixable HIGH/CRITICAL and ignores unfixed
Debian base CVEs, with the full SARIF retained; both SBOMs are produced.
`pbx-extension-ownership` opens Phase B: an extension has at most one
active owner, the console shows "Assigned to" and assigns/unassigns, the
change is audited, and deleting an extension removes the link. The full
integration, e2e on the hardened image, race, console-check and phone
UATs pass. Participant attribution and "my calls" follow with LLD-09.

### 2026-11-04 — TURN and the fraud guard (D-84, D-85)

`pbx-turn-media` adds installation-configured STUN/TURN through
`GetSipRegistrar`, the browser phone's peer connection and a dev coturn
service; the two-browser call still passes. `pbx-fraud-guard` adds rated
daily/monthly spend caps from route cost and answered duration, blocked
prefixes, an anomaly window that suspends outbound and emails the
administrators, and an explicit resume in Trunks & routes → Outbound
protection. Emergency and calls in progress are never affected. The
full integration, e2e, race, console-check and phone UATs pass.

### 2026-11-04 — Google sign-in (D-83)

`identity-oidc-google` archived. One installation-wide Google OIDC
client (config in the deployment secret store) is discoverable before an
email is typed. Sign-in finds a person by `(issuer, subject)` only and
never creates one; an invitation links only when Google's verified email
equals the invited email, and the account screen links after re-entering
the current password. Authorization requests use one-time state, PKCE
and a nonce; consumer mailbox domains stay unclaimable. Proven against a
local OIDC issuer, application and Postgres tests, RPC tests, the
console tiers, full integration, full e2e and SCA. Live Google is a
manual release check (`docs/uat/google-sign-in.md`).

### 2026-11-04 — outbound classes (D-82)

`pbx-outbound-classes` archived. Every extension holds INTERNAL,
NATIONAL or INTERNATIONAL, a new one is NATIONAL, and a trunk-bound
destination with a leading `+` is INTERNATIONAL. Placement refuses a
class the extension does not hold before reserving a channel or touching
the engine; emergency is exempt. The console shows and edits the class.
Proven by domain, RPC, integration and full e2e, console-check and the
phone UAT. AC-08.2 detection remains `compliance` work.

### 2026-11-03 — browser phone (D-81)

`console-browser-phone` archived. A WEBRTC extension is projected with a
WebRTC transport, DTLS, ICE, AVPF and RTCP mux; the console registers it
with SIP.js over WebSocket (WS on the rig, WSS in production) and offers
connect, dial, incoming answer/reject, mute and hang up. The SIP password
is entered per session and never stored. The two-browser rig spec proves
a real call over the rig's WS transport; the full Go e2e, console-check
and the three phone UATs pass. No TURN yet: a symmetric-NAT browser needs
a relay before a production pilot (recorded gap). The engine image has no
codec_opus, so the browser uses PCMU/PCMA.

### 2026-11-03 — trunk health T-6 and the BR-08 alert (D-80)

`pbx-trunk-health-thresholds` archived. Checks run every 10 s; a carrier
is Degraded after 3 consecutive failures or a call-setup failure rate
above 20 % over a rolling 60 s window (min 5); recovery needs 5 continuous
healthy minutes. Configuration failures stay Unhealthy at once. The
observations are in `trunk_health_samples` and `healthy_since`; a failure
transition emails the tenant administrators and
`ATSAPBX_CARRIER_ALERT_EMAILS` once, with no alert on recovery. Migration
0017, the pure decision, the prober and the call window are tested at
unit, integration and e2e (the alert is verified in Mailpit). The Asterisk
image scan was then owner-deferred; it closed on 2026-11-04 (D-86).

### 2026-11-02 — live call session and dialer (D-79)

`console-call-session` archived. A placed call is now a shell-level session:
the bar shows *ringing your extension*, *calling the destination*,
*connected with a duration*, or *ended with the reason*, with **Cancel call**
before the answer and **Hang up** after — one click, no confirmation. A
global **New call** dialer offers a searchable registered-extension picker, a
dial pad and recent numbers. Call history refreshes every second while a call
is in flight, ticks the duration, and gives live rows a direct Hang up.
`GetCall` now carries `started_at`, `answered_at`, `ended_at` and
`termination_reason`. The PRD/HLD/CONSOLE-DESIGN/API docs and D-79 record it;
the phone UATs, full Go e2e and `make console-check` pass.

### 2026-11-02 — click-to-call (D-78)

`console-click-to-call` archived. `InitiateCall` has an ordered mode: the
caller's extension rings first, the destination only on its answer, and a
30 s `ATSAPBX_PLACEMENT_CALLER_TIMEOUT` ends an unanswered caller with
`caller_no_answer` without ringing anyone else. The caller leg's engine
timeout is 5 s longer, so the platform owns the reason. The console's Call
history now has **Place a call** (registered extensions only) and **Hang
up** for administrators; refusals are console words. Proven by unit,
race, integration, live e2e and all three phone UATs, plus
`make console-check`; the docs and the UAT procedure are updated and the
floors ratcheted. Two live defects were fixed: the answer could race the
timer's arming, and the engine timeout preempted the placement timer.

### 2026-11-01 — the week's carrier work

There were 39 commits on `develop`, all pushed. Each change below was specified, implemented one commit per task, tested on every tier, documented, and archived with its specs synced.

| Change | Decision | What it gives |
|---|---|---|
| `pbx-trunk-host-resolution` | D-75 | One tenant's unresolvable trunk host (`locslhodt`) no longer stalls carrier calls for every tenant. The platform resolves names; the engine sees addresses only |
| `pbx-carrier-addresses` | D-76 | A trunk takes up to 20 published carrier signalling ranges. `localhost`, loopback, link-local and multicast hosts are refused. A name resolving only to those reads "Unhealthy · Address not allowed" |
| `pbx-carrier-ingress` | D-77 | Carrier calls enter through one engine endpoint, `carrier-ingress`, and the platform attributes each by transport source address plus dialled number. Two tenants on one carrier each receive their own numbers; an ambiguous number is refused 404 and logged |

**Fixes made along the way:**
- **Test budgets:** console tests had budgets that failed on a busy machine.
- **Dependency advisories:** Go 1.26.10, `x/crypto` 0.56.0, `klauspost/compress` 1.18.7, vitest 4.1.12, undici 7.30.1, and a dated OSV exception, `GO-2026-5932`, until 2026-12-01.
- **The registrar address:** it was refused by the carrier rule and the app would not start.
- **The identify column:** it was `VARCHAR(80)` (now TEXT, migration 0015).
- **An unreachable destination** was left ringing; it is now refused 480.
- **Refused calls held a licence channel**; every refusal now releases it.
- **E2e cleanups orphaned engine rows.**

**Also documented:**
- **Gaps recorded** against the BRD and HLD: T-6 not implemented, and BR-08 not alerted. Both are now #5 and #6.
- **UAT:** the browser procedure, with its executed record, is in [uat/trunk-host-resolution.md](uat/trunk-host-resolution.md).

---

## 3. How the project is run (read before changing anything)

### 3.1 Workflow
- **The product docs** are BRD, then PRD, then HLD (`docs/hld/`), then LLD (`docs/lld/`), then OpenSpec specs (`openspec/specs/`). **Never re-litigate a decision** in [DECISIONS.md](DECISIONS.md) (append-only, D-1 to D-97, in number order); say so explicitly if one must change.
- **Every piece of work is an OpenSpec change:**
  1. `/opsx:propose`: proposal, delta specs, design and tasks.
  2. `/opsx:apply`: one task at a time.
  3. `/opsx:archive`: syncs the delta specs into `openspec/specs/` and moves the change to `openspec/changes/archive/`.
- **Per task** (owner rule, "auto mode", shift-left since D-93; full
  cadence in [TESTING.md §8](TESTING.md)):
  1. `qa-engineer` subagent: write the task's tests and show them
     failing.
  2. `implementer` subagent: make them pass, then run the fast tiers
     (lint, unit, the affected integration package on `atsapbx_test`,
     console vitest).
  3. `code-reviewer` subagent: a read-only review of the diff, which must
     end `VERDICT: approve`.
  4. Main session: re-run the gates, tick the task in `tasks.md` with the
     proof, make **one commit per task** and push to `develop`.
  5. At the end of a slice, `qa-engineer` runs full integration, the
     slice's e2e and the browser specs. At the end of a change it runs
     full e2e, console-check, UAT and quality; `product-owner` then
     walks the UAT as the PRD persona and accepts per AC (D-94); `docs-steward` then
     updates the docs and runs `openspec validate --specs --strict`
     before `/opsx:archive`.

  Never batch tasks. Never skip tiers. Ratchet the coverage floors after green.
- **Stop and ask the owner** for any new dependency, security trade-off, or scope change.
- **New decisions** are recorded as the next D-number with alternatives, context and traceability to the BRD and PRD.
- **On archive, update PROGRESS.md** (Done row, gaps, *Last updated*).
- **Commits:** end every commit message with the co-author line the tooling asks for. Work on a `change/<name>` branch and merge into `develop` through a PR ([COLLABORATION.md](COLLABORATION.md)); `main` is the release line, merged only by the owner.

### 3.2 Tests are proof (owner rule)
A task is done only when its **proof ran green**: unit, integration, e2e and UAT for the backend, and the same four tiers for the console (component, browser e2e, rig integration, UAT). "Code merged" is not proof. Real defects keep turning up in the live tiers (this week: silent ringing, the licence leak, the registrar regression), so never skip them.

---

## 4. Commands

Run from the repo root; `mise` pins the toolchain (`.mise.toml`, `console/mise.toml`).

| Tier | Command | Notes |
|---|---|---|
| Lint | `mise exec -- make lint` | golangci-lint, must be **0 issues** (gocognit ≤ 30, goimports) |
| Go unit | `mise exec -- make test` | Plain `make test` may pick up a Go without `covdata` |
| Go integration | `cd api && DATABASE_URL=postgres://atsapbx_app:devpassword123@localhost:15432/atsapbx_test?sslmode=disable ENGINE_DATABASE_URL=postgres://asterisk_engine:devpassword123@localhost:15432/atsapbx_test?sslmode=disable mise exec -- go test -tags integration -timeout 30m -count=1 -p 1 ./...` | **Always on `atsapbx_test`**. Without these variables it migrates the rig's live database down and wipes the owner's data |
| Go e2e | `mise exec -- make rig-restore` then `cd api && E2E_DATABASE_URL=postgres://atsapbx_app:devpassword123@localhost:15432/atsapbx?sslmode=disable mise exec -- go test -tags e2e -count=1 -p 1 ./...` | Against the running rig app, so it reads the rig's own database: `E2E_DATABASE_URL` is required (test files may not name the live DB; `TestNoLiveDatabaseURLInTests` enforces it, so without it the e2e tests default to `atsapbx_test` and fail with "relation tenants does not exist"). Some tests need UDP 5070/5071 (see §6) |
| Phone UATs | `make uat-auto`, `make uat-placement`, `make uat-inbound` (each after `make rig-restore`) | Real baresip phones, media both ways |
| Console, all | `mise exec -- make console-check` | Component (vitest), browser e2e (Playwright), rig integration, UAT, audit |
| Quality gate | `mise exec -- make quality` | lint, unit coverage floors, console tests, SCA (OSV and govulncheck), gitleaks, npm audit |
| Docs | `mise exec -- make docs` | Link and decision checks; run before every docs commit |
| Floors | `mise exec -- make coverage-ratchet` | Raises `quality/coverage-floors.json`. **Never lower a floor**; add real tests instead |

---

## 5. Browser calling and the carrier alert — decisions taken (D-80, D-81, D-84)

- **Library:** SIP.js 0.21.2 (MIT; D-35/68 allowed).
- **Transport:** WS on the dev rig via Asterisk's HTTP server, WSS in production through the reverse proxy or a mounted `transport-wss` certificate; `SIP_WEBRTC_URL` selects it.
- **Who may use it:** an administrator chooses a WEBRTC extension and enters its one-time SIP password; ownership waits for Phase B (D-65).
- **NAT:** STUN/TURN is installation-configured and passed to the browser (`pbx-turn-media`, D-84); the rig runs a dev coturn. TURN credentials are static in Phase A (accepted gap).
- **BR-08 alert (D-80):** email through the existing mailer to tenant administrators and `ATSAPBX_CARRIER_ALERT_EMAILS`; webhooks wait for LLD-05.

---

## 6. The dev rig and its traps

- **Stack:** Docker Compose in `deploy/`, with containers `deploy-app-1`, `deploy-asterisk-1`, `deploy-postgres-1` (host port 15432), `deploy-sipua-1`, `deploy-mailpit-1` and `deploy-nats-1`. The owner normally develops under **Tilt** (`make tilt-up`), which live-updates the app. This week the app ran on the compose image instead.
  - **Rebuild only the app** with `docker compose --env-file .env -f deploy/docker-compose.yml build app`, then `docker compose --env-file .env -f deploy/docker-compose.yml up -d --no-deps --no-build app`.
  - **Do not use `make dev-app`** without Tilt: it also recompiles the Asterisk image (more than 30 minutes).
  - **Never run `make dev-app` while Tilt runs.**
- **The app binary** is `/out/app` under Tilt but `/usr/local/bin/atsap-api` in the compose image. Scripts and tests now read it from the container; do not hard-code either.
- **Reconcile:** `docker exec deploy-app-1 <binary> pbx reconcile [--fix]` should say "No divergence". The engine projection has one platform row, `carrier-ingress` (D-77); per-trunk identify rows must not exist.
- **The console** is at http://localhost:5173 (`make tilt-up`, or `cd console && npm run dev`). The login is `dev@example.test` / `e2e-fixture-operator-password`, tenant **Dev Acme** (`make dev-user` resets it). Mail lands in Mailpit at http://localhost:8025.
- **"Sign in with Google" on the rig talks to a local stand-in, never to Google** (D-83; self-signup-google 1.6). `deploy-oidc-test-issuer-1` (`api/cmd/oidc-test-issuer`, its own dev-only image, never in the production image) is an OIDC issuer with automatic consent on http://localhost:9099; the dev compose file points the app's `GOOGLE_OIDC_*` at it, so the rig reports Google enabled. It signs any identity: a test names it with `test_sub` and `test_email` on the authorization URL (Playwright rewrites the navigation; the Go e2e appends them); a person clicking through gets "Rig Person" (`rig.person@example.test`). Start it with `docker compose --env-file .env -f deploy/docker-compose.yml up -d --build oidc-test-issuer`, then recreate the app so it discovers the issuer (an unreachable issuer only disables Google). Because the sign-in page now shows "Continue with Google", rig specs must match the password button with `{ name: "Continue", exact: true }`.
- **The owner's own phones** run as `baresip -f ~/atsap-phones/1001` and `.../1002` (extensions 1001 Reception and 1002 in Dev Acme), **on UDP 5070 and 5071, the same ports the e2e inbound rig and the phone UATs use**.
  - Before those tests, ask the owner, then stop the phones.
  - Afterwards restart them with `setsid nohup baresip -f /home/mbaapoh/atsap-phones/1001 >/dev/null 2>&1 &` (and the same for 1002), and check they re-register (`select endpoint from ps_contacts`).
  - Their configs share `ctrl_tcp_listen 4444`, which is harmless but worth separating.
- **The owner's trunks** in Dev Acme are `test` and `trunk2test` (host `localhost`, now "Address not allowed" by design) and `testwithsteriskhost` (host `asterisk`, Healthy).
- **Test residue:** about 330 throwaway e2e tenants remain in the rig database. Their cleanup cannot delete a tenant that has call rows. They are harmless; making the cleanup complete is a small to-do.
- **Console browser specs must import `test` from `./support/test`
  (2026-12-25, D-103).** A new `e2e/*.spec.ts` or `*.rig.spec.ts` that
  imports `test` from `@playwright/test` (or a helper) would skip the axe
  scan, so the Vitest guard `e2e/support/imports.test.ts` fails `npm
  test` and names the file. Take `test` and `expect` from
  `./support/test`; types may still come from `@playwright/test`. A new
  axe violation fails the B or R test that rendered it: fix it rather
  than adding an entry to `e2e/support/a11y-exclusions.ts`.
- **Queue e2e on spare ports (2026-12-27).** The host firewall admits
  the Docker bridge on UDP 5070/5071 only, and those are the owner's
  phones. Run the e2e with `E2E_PHONE_PORT=5090 E2E_CARRIER_PORT=5091
  E2E_AGENT_A_PORT=5092 E2E_AGENT_B_PORT=5093` (plus
  `E2E_DISRUPTIVE=1` for the restart and outage tests). The agent UAs send
  an RFC 5626 CRLF keep-alive to the engine's 5060 every 10 s
  (`keepFirewallOpen`), which keeps the firewall path open. Do not change
  the firewall. Give the full suite `-timeout 60m`.
- **The rig lock must wrap each command.** Shell state does not persist
  between an agent's tool calls, so `exec 9>…` in one call holds nothing
  in the next. Run each rig step as `flock /tmp/atsapbx-rig.lock <cmd>`
  (COLLABORATION.md §5).
- **One integration run per scratch database at a time.** Each run
  migrates the database down and up, so two runs on the same
  `atsapbx_test_<agent>` wreck each other ("Dirty database version").
  Set `ENGINE_DATABASE_URL` to the `asterisk_engine` role, never the app
  role, or the engine-role schema tests fail. Give it `-timeout 30m`,
  because `internal/pbx/application` runs past go test's default 10 m.
- **The machine is unstable under heavy parallel load** (2026-11-01, morning and afternoon). Prebuilt tools (OSV-Scanner, govulncheck, golangci-lint, the Go compiler) and Node and Chrome workers died on internal runtime or V8 faults, and the kernel logged `segfault` and `trap int3`. Every gate passed on rerun or with fewer workers (`npx vitest run --coverage --maxWorkers=2`, `npx playwright test --workers=1`). The owner was advised to run a memory test. **A crash inside a tool is not a test failure: rerun before debugging.**
- **Docker can wedge after an interrupted `docker restart` (2026-11-04):**
  `docker start`/`rm` may hang and the container stays `Exited`. Restart
  the daemon (`sudo systemctl restart docker`), then `docker rm -f` the
  stuck container and `docker compose ... up -d` it again. The app,
  Postgres and coturn come back from their restart policies; re-check
  `pbx reconcile` for orphaned endpoints left by the interrupted run.
- **Owner phones bind UDP 5070/5071 (2026-11-04):** the owner's baresip
  profiles `/home/mbaapoh/atsap-phones/1001` and `/1002` listen on
  `0.0.0.0:5070` and `0.0.0.0:5071`, the same ports the Go e2e and the
  console phone UAT bind. Stop them (`pkill -x baresip`) before those
  tiers and restart them afterwards; otherwise calls fail with "call
  setup did not complete" and UAT refuses to run. Never use
  `pkill -f baresip` from a shell whose own command line contains it:
  it kills that shell too.
- **Host toolchain corruption (2026-11-02):** `/usr/lib/gcc/x86_64-pc-linux-gnu/16/libgcc.a` and `liblto_plugin.so` return `Input/output error` on `stat`, so the host's `go test -race` fails for **every** package with `relocation target __popcountdi2 not defined` — even an empty program. This is the filesystem, not the change. Until it is repaired (fsck / reinstall the toolchain), run the race tier in the local Go image:
  `docker run --rm -v /home/mbaapoh/atsap:/src -v /home/mbaapoh/go/pkg/mod:/gomod:ro -e GOMODCACHE=/gomod -e GOCACHE=/tmp/gocache -e GOPATH=/tmp/gopath -e GOFLAGS=-mod=mod -e GOTOOLCHAIN=local -w /src/api golang:1.26.12-bookworm go test ./... -race -cover -count=1`
  Non-race `go test`, `make lint`, integration and e2e are unaffected. Ask the owner before running fsck on a mounted filesystem.

---

## 7. Where things live

| Need | Look at |
|---|---|
| What is built and what is next | [PROGRESS.md](PROGRESS.md) (tracker, gaps, done changes) |
| Why things are the way they are | [DECISIONS.md](DECISIONS.md) (D-numbers) |
| Behaviour contracts | `openspec/specs/<context>/<capability>/spec.md` |
| Designs per bounded context | `docs/lld/` (LLD-03 `pbx-core` §7.5–7.7 describes carrier recognition) |
| Architecture and failure model | `docs/hld/` (T-6 trunk health is in `11-decisions.md`) |
| Tools and versions | [TOOLSET.md](TOOLSET.md); `.mise.toml` |
| Test conventions | [TESTING.md](TESTING.md); human UAT procedures in `docs/uat/` |
| Operations runbooks (deployed stacks) | [runbooks/rotate-secrets.md](runbooks/rotate-secrets.md) (engine secret rotation) |
| Archived change records (with proofs) | `openspec/changes/archive/<date>-<name>/tasks.md` and `coverage.md` |
