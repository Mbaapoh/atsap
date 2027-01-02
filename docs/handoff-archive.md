# Handoff Archive — Weekly History

Historical diary entries moved from [HANDOFF.md](HANDOFF.md) so agents do
not load old session notes on every cold start. Look up specific entries by
grep/date only when needed (L3 memory tier).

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

