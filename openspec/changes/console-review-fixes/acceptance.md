# Acceptance map: console-review-fixes (PROGRESS R5–R7)

Written by the product owner at propose time (D-94, `docs/TESTING.md` §8).
Authority: `docs/BRD.md`, `docs/PRD.md`, `docs/hld/20-call-flow-catalogue.md`
and `docs/DECISIONS.md`. The UAT procedure is written at task 6.2, in
`docs/uat/console-review-fixes.md`, with the republish step also added to
`docs/uat/ivr-menu.md`.

The Verdict column was filled at task 6.2 (2026-12-25). Its values will be
`accepted`, `rejected (reason)` or `blocked (OWNER STEP)`.

## 1. Scenario map

| # | Delta-spec scenario | PRD story / AC | BRD / invariant | Catalogue flow | Persona at UAT | Expected observable outcome (UAT) | Verdict |
|---|---|---|---|---|---|---|---|
| S1 | call-flows: Republishing without edits keeps the menu | US-03.7, US-03.8, US-10.8; AC-03.8, AC-10.9 | FBR-R1-06 (versioning); INV-12; principle 5 | AD-06, PB-04 | Tenant administrator | Open Publish on a flow with a menu and submit unchanged. Versions then shows v(n+1) with the same prompt, digits, timeout and no-input and invalid destinations as v(n). A test call still reaches the menu (that step is an OWNER STEP). |  accepted (v2 equals v1 on the rig; handset step OWNER STEP, pending, non-blocking: C/B/R/Go integration cover the data path) |
| S2 | call-flows: A refused publish is visible in the dialog | US-10.8; AC-03.7, AC-10.9 | Principle 5 (never lie about state) | AD-06 | Tenant administrator | Publish a menu with no prompt. The refusal appears inside the dialog, is focused and read by a screen reader, the dialog stays open, and the input is kept. |  accepted (finding F-A: generic wording) |
| S3 | call-flows: An unknown extension is named | US-03.7; AC-03.7 (no dead end) | FBR-R1-06; D-90 | AD-06 | Tenant administrator | `1=1001, 2=9999` shows a field error naming `2=9999`. Network shows no PublishFlow request. |  accepted |
| S4 | call-flows: A duplicate digit is refused | US-03.7; AC-03.7 | FBR-R1-06; D-90 | AD-06 | Tenant administrator | `1=1001, 1=1002` shows an error naming digit 1, and nothing is sent. |  accepted |
| S5 | call-flows: Declined rollback changes nothing | US-03.8; AC-03.8 | FBR-R1-06 (rollback); INV-12 | AD-06 | Tenant administrator | Roll back asks for confirmation, naming the flow and the version. Cancel leaves the active version unchanged and sends no request. |  accepted |
| S2b | call-flows: A refused create is visible in the dialog | US-10.8; AC-10.9 | Principle 5 | AD-06 | Tenant administrator | Add a flow on a DID already in use. The refusal appears inside the Add dialog and the input is kept. |  accepted (finding F-A) |
| S5b | call-flows: Accepted rollback names what it does | US-03.8; AC-03.8 | FBR-R1-06; INV-12 | AD-06 | Tenant administrator | The confirmation names the flow and v1. Accepting makes v1 active. |  accepted |
| S6 | call-flows: A non-administrator is not offered Call flows | US-10.12; AC-10.8 | FBR-R1-08 | AD-06 | Supervisor or agent | No Call flows entry in the navigation. (Resolves C1.) |  accepted |
| S6b | call-flows: A non-administrator opening the address is told why | US-10.12; AC-10.8; principle 5 | FBR-R1-08 | AD-06 | Agent | /flows says administrator rights are needed. Network shows no flow or holiday request. |  accepted |
| S7 | call-placement: A cap in units is stored as micros | US-08.1, US-01.6; AC-08.1 | FBR-R1-05; D-85 | PB-02 | Partner engineer or tenant administrator | Enter `5.25`, save and reload. The form shows `5.25`. GetOutboundPolicy (curl) returns 5250000. The labels no longer say "micros". |  accepted |
| S8 | call-placement: A malformed cap is refused in the form | US-08.1; AC-08.1, AC-10.9 | FBR-R1-05 | PB-02 | Partner engineer or tenant administrator | `-1` and `abc` each show a field error, and no Save request is sent. The stored policy is unchanged. |  accepted |
| S8b | call-placement: A malformed blocked prefix is refused | US-08.1; AC-08.1 | FBR-R1-05 | PB-02 | Tenant administrator | `+44, 9a` names `9a`; nothing is sent. |  accepted |
| S8c | call-placement: Server-valid settings are accepted | US-08.1; AC-08.1, AC-08.2 | FBR-R1-05; D-85; INV-07 | PB-02 | Tenant administrator | Threshold 0 and hours 22:00–06:00 save and read back as entered. (Resolves C2.) |  accepted |
| S9 | sessions: Signing out unregisters the phone | US-03.12; AC-03.12, AC-01.5 | INV-11; HLD-19 §4, §6 | PB-07 | Employee (or the administrator in AC-03.12) | Connect the browser phone and sign out. The engine shows no contact for the extension. The next person to sign in sees "Disconnected" and no extension. Done over WS, so it needs no owner phones. |  accepted |
| S10 | sessions: Switching tenant disconnects the phone | US-03.12; AC-03.12, AC-01.1 | INV-10, INV-11; HLD-19 §4 ("A change of person or Tenant empties…") | PB-07 | Partner engineer with two memberships | Register in tenant A and switch to B. The phone shows Disconnected and nothing from tenant A's extension or number. **See C4** (a call in progress). |  accepted |
| S10b | sessions: Leaving during a call is confirmed | US-03.12; AC-03.10, AC-03.12 | INV-03 | PB-07 | Employee | In a browser-phone call, Sign out and Switch tenant ask first; declining keeps the call and the session. (Resolves C4.) |  accepted (finding F-B) |
| S10c | sessions: An expired session ends the phone | AC-03.12, AC-01.5 | INV-11 | PB-07 | Employee | After expiry the engine shows no contact; nothing was asked. |  accepted (C tier only; expiry not walked live) |
| S11 | call-records: Directions read as words | US-07.6; AC-10.6, principle 4 | FBR-R1-10; D-88 | RC-04 | Support engineer (tenant administrator in R1.0 roles) | The Reports Direction column reads Inbound, Outbound or Internal, and no `CALL_DIRECTION_*` appears. The CSV export downloads unchanged. |  accepted |
| S11b | call-records: End reasons read as words | US-07.6; AC-10.6 | FBR-R1-10 | RC-04 | Tenant administrator | `caller_no_answer` reads as a plain phrase. |  accepted |
| S11c | call-records: An unknown value is still visible | US-07.6; principle 5 | HLD-19 §6 | RC-04 | Tenant administrator | An unknown reason reads "Other" and its tooltip shows the server's value. |  accepted |
| S12 | authentication: The start page is restored | US-01.8; AC-01.8 | — | AD-11 | Employee | Sent to sign in from /reports, Google sign-in returns to /reports (mocked at B; live is an OWNER STEP). |  accepted (mocked B; live Google OWNER STEP, pending) |
| S13 | authentication: A non-local return path is ignored | US-01.8 | T-9 (open redirect) | AD-11 | Employee | A stored `//evil.example` lands on the Overview. |  accepted |
| S14 | authentication: A refused Google sign-in reads like the console | US-01.8; AC-01.8 | Principle 5 | AD-11 | Employee | An unlinked Google account shows the console's wrong-credentials wording and a link back. |  accepted (mocked B) |

## 2. Proof-only rows (R6: no delta scenario, accepted by UAT walk)

| # | Item | PRD story / AC | Catalogue | Persona | Expected outcome | Verdict |
|---|---|---|---|---|---|---|
| P1 | Extension ownership, "Assigned to" | US-10.7; AC-01.3 (audit), AC-10.7 | AD-05 (D-87) | Tenant administrator | Assign an extension to a user and the row shows "Assigned to <name>". Unassign it and the row is cleared. The audit log has one entry for each action. |  accepted |
| P2 | Reports filter and CSV export | US-07.6, US-07.7; AC-07.5 (export audited) | RC-04 (D-88) | Tenant administrator | Filter the seeded calls. The CSV downloads, and one audit entry names the person and the range. |  accepted |
| P3 | Google callback `returnTo` and wording | US-01.8; AC-01.8 | AD-11 | Employee | Start from a deep link and sign in with Google, and you land back on that page. A cancelled or refused sign-in reads in the console's sign-in words. Live Google is an OWNER STEP (`docs/uat/google-sign-in.md`). |  accepted (mocked B; live Google OWNER STEP, pending, non-blocking per design D10/G1) |

## 3. Conflicts (resolved 2026-12-06 before apply)

All three were adopted by the main session: the specs, proposal, design
and tasks were revised and `openspec validate --strict` passes. C1 → S6/S6b;
C2 → S8b/S8c and design 5; C3 → proposal corrected; C4 → S10b. The
scenario-less requirement text below now has scenarios (S2b, S5b, S8b,
S10c, S11b, S11c, S12–S14). The "Other" value keeps the raw value as a
tooltip; the hint says "same units as route cost". The record below is
kept as written at review.

**C1: S6 cannot happen on the real API.**
- `ListFlows`, `ListHolidays`, `AddHoliday` and `DeleteHoliday` all require
  `flow.manage`
  (`api/internal/pbx/application/flows.go:91`, `:215`, `:236`;
  `service.go:36`). Only TENANT_ADMIN and PLATFORM_ADMIN hold it, through
  the wildcard (`api/internal/identity/application/service.go:43-48`).
- An AGENT or SUPERVISOR therefore gets PermissionDenied for the list, and
  never sees it. The mocked browser spec in task 2.3 would fake a response
  that the server never gives.
- The requirement "Everyone who may view call flows SHALL still see the
  holiday list" (`specs/pbx-core/call-flows/spec.md:47-48`) describes an
  empty set of people.
- Meanwhile "Call flows" is in the nav for every role
  (`console/src/app/nav.ts:15`). AC-10.8 and US-10.12 ask that it be not
  offered, not refused after the fact.
- Recommend that S6 becomes: "a person without administration rights is
  not offered Call flows, or is shown an honest not-permitted state".
  Hiding the form stays as defence in depth.

**C2: S8's requirement refuses policies the server accepts and uses
(D-85).** The requirement is at `specs/pbx-core/call-placement/spec.md:9-11`.
- *"Non-positive call threshold or window".* The server accepts 0
  (`api/internal/pbx/domain/fraud.go:55-60`), and a threshold of 0
  **disables** anomaly detection (`fraud.go:126`). The console's own hint
  says "0 disables it" (`OutboundProtectionSection.tsx:97`).
- *"End time not after start time".* The server supports overnight windows
  and treats start == end as "business all day" (`fraud.go:97-109`).
- Either refusal would block valid configurations, and would make a policy
  set through the API (INV-07) impossible to save from the console. This
  contradicts design D3 and its Risks section ("rules copied from the
  server").
- Fix: refuse only a *negative* threshold or window, and drop the
  end-after-start rule.
- If the product wants to forbid disabling fraud detection (AC-08.2), that
  needs a decision and a server change, which is out of scope here.

**C3: the proposal contradicts the design about Google proof.**
- `proposal.md:22` promises Google sign-in "against the rig's stub OIDC
  issuer".
- `design.md` decision 9 records that no rig IdP exists, and that adding
  one needs owner approval.
- Correct the proposal so that acceptance P3 is judged against what is
  actually promised.

## 4. Concerns and coverage gaps

**C4: a call in progress is ended by a tenant switch or a sign-out without
warning.**
- Spec: `specs/identity/sessions/spec.md:5-7`.
- AC-03.10 says a call survives navigating anywhere in the app. INV-03 is
  in the same spirit.
- Hanging up on sign-out is defensible, because the person chose it. A
  tenant switch that silently drops a live customer call is not.
- 3CX's web client warns before logout during a call.
- Recommend a confirmation ("You are on a call. Switching tenant will end
  it.") when the phone has an active call. Add a scenario for it, or record
  it as a finding at UAT.

**Requirement text with no scenario.** Each of these will be judged at UAT,
but has no scenario:

| Requirement text | Where | Gap |
|---|---|---|
| A **create** refusal shown in the dialog | `call-flows/spec.md:9-10` | S2 covers publish only |
| Accepting a rollback sends exactly one request, and the dialog names the flow and the version | `call-flows/spec.md:37-38` | Only the decline is a scenario |
| End reason in words, and an unknown value reads "Other" | `call-records/spec.md:5-8` | S11 covers direction only |
| Blocked-prefix validation, and caps shown back in units after a reload | `call-placement/spec.md:7-10` | S7 and S8 cover caps only |
| "When their session ends" (expiry or refresh failure), and "SHALL not reconnect in the new tenant" | `sessions/spec.md:5-8` | Only sign-out and switch are scenarios |
| Google `returnTo` and callback wording (R7 Low) | `proposal.md:37-39` | No delta spec at all. The behaviour change is unspecified, so P3 rests on tasks.md 5.3 alone |

Smaller points:

- **"Other" in S11.** An unknown reason shown as "Other" hides real state
  (principle 5; HLD-19 §6 "derived labels never replace lifecycle state").
  It is acceptable only because the CSV keeps the raw value. Suggest
  keeping the value available, for example "Other (code)" in a tooltip, for
  the support engineer (US-07.6).
- **Currency wording.** There is no billing currency (D-85;
  `fraud.go:29`). `design.md:117` says "the hint states the currency". The
  hint must say "same units as route cost", not a currency name it cannot
  know.
- **D-91 forward note.** `parseMenu` encodes 0–9 and extension-only
  targets. `pbx-ivr-flow-graph` (D-91 items 1 and 4) adds `*`, `#` and
  typed destinations, so the console rule must widen in that change.
  This is not a conflict now.
- **Invariants.** Emergency (INV-01, AC-08.3) is untouched: the change is
  console only, and the guard stays on the server. AI (INV-04/05) is not
  involved. Tenant isolation (INV-10) is strengthened by S10. No compliance
  dial path is touched.
- **Catalogue.** AD-06 stays "Partial" and PB-07 stays "no DTMF keypad, no
  ringtone". That is correctly out of scope (`proposal.md:40-41`). The
  standard IVR behaviour "republish is a no-op" (Amazon Connect
  versioning, D-91) is restored by S1.

## 5. Overall

**ACCEPT WITH FINDINGS** (task 6.2, 2026-12-25). Every scenario and proof row is accepted; evidence and findings F-A, F-B are in `docs/uat/console-review-fixes.md` and the "Acceptance 2026-12-25" section of `coverage.md`. OWNER STEPs pending (non-blocking): `docs/uat/ivr-menu.md` step 9 handset half, live Google (`docs/uat/google-sign-in.md`).
