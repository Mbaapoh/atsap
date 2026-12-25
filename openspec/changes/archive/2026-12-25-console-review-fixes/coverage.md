# Coverage — console-review-fixes (PROGRESS R5–R7)

Propose-time test plan (D-93, `docs/TESTING.md` §8). Every `#### Scenario`
in this change's delta specs is mapped below to the tier(s) that prove it
and the test each tier will contain. Tests are written red before the task
that makes them pass (`test-driven-development`); the test name is the
contract, the file is where it lives.

**Tiers** (console-only change; no Go tier is touched):
- **U**: unit (vitest, a pure function, no rendering).
- **C**: component (vitest + Testing Library + MSW), `console/src/features/**`.
- **B**: browser, Playwright `e2e` project, mocked transport
  (`console/e2e/*.spec.ts`, `e2e/support/session.ts` `mockSession`).
- **R**: rig, Playwright `integration` project, the real API on the Tilt rig
  (`console/e2e/*.rig.spec.ts`, `e2e/support/rig.ts`: `rigAvailable`,
  `seedUser`, `seedCalls`, `signIn`). Each spec seeds its own throwaway
  tenant through `seedUser` and cleans up in `afterEach` (design D10).
- **A**: UAT, a manual procedure under `docs/uat/` or the product-owner walk
  (task 6.2).

Commands (HANDOFF §4): C `cd console && mise exec -- npm run coverage`
(`make console-test`); B `make console-e2e`; R `make console-integration`
after `mise exec -- make rig-restore`; all `mise exec -- make console-check`.

Scenario count: **20** (call-flows 8, call-placement 4, sessions 4,
authentication 3, call-records 3; revised after the product-owner review). Every one has at least one automated tier; every one is
UI-visible and has a C row.

## pbx-core/call-flows

### Requirement: Editing a flow in the console starts from its whole active revision

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Republishing without edits keeps the menu | U/C | `console/src/features/flows/flows.test.tsx` : describe `"flow edit keeps the whole revision"` / it `"round-trips a wire config with every field set through read and publish"` (one `configFromWire`, D1; a `FlowConfig` with prompt, menu, timeout, no-input and invalid destinations and business hours, i.e. all nine `FlowConfig` fields, goes ListFlows → dialog → `PublishFlow` request unchanged) | 1.1 |
| | C | same file : it `"republishes a flow with a menu unchanged"` (today's failing case: Publish… on a menu flow, submit unchanged, the request carries the menu, timeout and fallbacks) | 1.1 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: create a flow, then publish it unchanged and keep its menu"` (asserts the intercepted `PublishFlow` body) | 1.3 |
| | R | `console/e2e/flows.rig.spec.ts` : `"call flows: a flow with a menu republished unchanged has the same menu in v2"` (creates the flow and two extensions through the API, republishes in the console, reads `ListFlowVersions` and compares v1 and v2 config) | 1.3 |
| | I | `api/internal/pbx/postgres/flow_store_integration_test.go` : `TestFlowStore_VersionsKeepMenuTimeoutAndFallbacks` (creates a flow with prompt, two menu branches, timeout 7, no-input and invalid destinations, republishes it unchanged, and asserts `Versions` returns v2 and v1 with the whole config and publisher; red today on the 8-vs-12 column scan) | 1.3a |
| | A | `docs/uat/ivr-menu.md` gains the step "Republish without edits; the menu still routes digit 1" | 6.1 |
| A refused publish is visible in the dialog | C | `console/src/features/flows/flows.test.tsx` : it `"shows a refused publish inside the open dialog and keeps the input"` (alert inside `modal-body`, focused, dialog open, fields unchanged) | 1.2 |
| A refused create is visible in the dialog | C | same file : it `"shows a refused create inside the open dialog and keeps the input"` | 1.2 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: a refused publish is announced inside the dialog"` (mocked `PublishFlow` returns `invalid_argument`; the alert is within the dialog's role, not behind the backdrop) | 1.3 |
| | R | `console/e2e/flows.rig.spec.ts` : `"call flows: the server's refusal of a menu without a prompt shows in the dialog"` (the server refusal is real; the console's `parseMenu` does not check the prompt, so the request reaches the API) | 1.3 |

### Requirement: Malformed menu entries are refused, never dropped

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| An unknown extension is named | U | `console/src/features/flows/menu.test.ts` : describe `"parseMenu"` / it.each `"accepts the server's shapes: %j"` and it.each `"refuses %s naming %s"` (table: `1=1001`, `0=1001, 9=1002`, whitespace; refused: `2=9999` unknown, `x=1001`, `10=1001`, `1-1001`, `1=`, empty entry) | 2.1 |
| | C | `console/src/features/flows/flows.test.tsx` : describe `"menu input safety"` / it `"names 2=9999 and sends no publish request"` | 2.1 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: a malformed menu entry is named and nothing is sent"` (counts intercepted `PublishFlow` calls = 0) | 2.3 |
| A duplicate digit is refused | U | `console/src/features/flows/menu.test.ts` : it `"refuses a repeated digit and names it"` | 2.1 |
| | C | `console/src/features/flows/flows.test.tsx` : it `"names digit 1 for 1=1001, 1=1002 and sends no publish request"` | 2.1 |
| | B | covered by the same browser test as above (second input, `1=1001, 1=1002`) | 2.3 |

### Requirement: Rolling back a flow is confirmed

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Declined rollback changes nothing | C | `console/src/features/flows/flows.test.tsx` : it `"asks before a rollback naming the flow and version; declining sends nothing, accepting sends one"` (`window.confirm` spied; the existing `"publishes a version and rolls back an older one"` gains the confirm stub) | 2.2 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: rollback asks first, and declining sends nothing"` (`page.once("dialog", d => d.dismiss())`, zero `RollbackFlow` calls, active version label unchanged) | 2.3 |
| Accepted rollback names what it does | C | same component test (the confirm message contains the flow name and `v1`; accepting sends one `RollbackFlow` with version 1) | 2.2 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: an accepted rollback names the flow and version"` | 2.3 |

### Requirement: Call flows are offered to administrators only

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A non-administrator is not offered Call flows | C | `console/src/app/routes.test.tsx` : describe `"Phase A route tree"` / it.each `"hides Call flows from a %s"` (AGENT, SUPERVISOR) | 2.3 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: an agent is not offered Call flows"` (`mockSession(page, ["AGENT"])`) | 2.3 |
| A non-administrator opening the address is told why | C | `console/src/features/flows/flows.test.tsx` : it `"tells an agent at /flows that administrator rights are needed and sends no flow or holiday request"` (MSW counts zero `ListFlows`/`ListHolidays`) | 2.3 |
| | B | `console/e2e/flows.spec.ts` : `"call flows: an agent at /flows is told administrator rights are needed"` | 2.3 |
| (administrator holidays, R6) | R | `console/e2e/flows.rig.spec.ts` : `"call flows: an administrator adds and removes a holiday"` | 2.3 |

## pbx-core/call-placement

### Requirement: Outbound protection is entered in route-cost units and validated

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A cap in units is stored as micros | C | `console/src/features/telephony/outbound-protection.test.tsx` : describe `"outbound protection in currency units"` / it `"sends a 5.25 daily cap as 5,250,000 micros and shows 5.25"` (also asserts the labels read "Daily spend cap" with no "micros" and the hint "Same units as route cost; 0 means unlimited"); the existing `"shows the guard and saves the administrator's settings"` and `"saves empty fields as their defaults and accepts midnight hours"` are updated to units | 3.1 |
| | B | `console/e2e/outbound-protection.spec.ts` : `"outbound protection: saves caps in units, then resumes a suspension"` (intercepted `UpdateOutboundPolicy` body carries micros) | 3.2 |
| | R | `console/e2e/outbound-protection.rig.spec.ts` : `"outbound protection: a cap saved in units reads back the same after reload"` (also reads `GetOutboundPolicy` through the API and asserts 5,250,000) | 3.2 |
| A malformed cap is refused in the form | C | `console/src/features/telephony/outbound-protection.test.tsx` : it.each `"refuses a cap of %s with a field error and sends nothing"` (`-1`, `abc`, seven decimals) | 3.1 |
| | C | same file : it `"refuses a negative or fractional threshold or window"` | 3.1 |
| | B | `console/e2e/outbound-protection.spec.ts` : `"outbound protection: a malformed cap shows a field error and nothing is sent"` | 3.2 |
| A malformed blocked prefix is refused | C | same file : it `"names 9a in '+44, 9a' and sends nothing"` | 3.1 |
| Server-valid settings are accepted | C | same file : it `"saves threshold 0 and an overnight 22:00–06:00 window as entered"` (also equal start and end) | 3.1 |
| | R | `console/e2e/outbound-protection.rig.spec.ts` : the reload test also saves threshold 0 and 22:00–06:00 and reads them back | 3.2 |

## identity/sessions

### Requirement: The browser phone ends with the session or the tenant

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Signing out unregisters the phone | C | `console/src/features/softphone/SoftphoneProvider.test.tsx` : describe `"softphone follows the session"` / it `"disconnects the phone when the session signs out"` (fake client sees `disconnect`; the stored number and password are gone) | 4.1 |
| | C | same file : it `"awaits the disconnect before the server sign-out, and signs out anyway after 2 s"` (fake timers; order of `disconnect` then `SignOut`) | 4.1 |
| | C | `console/src/features/softphone/PhonePage.test.tsx` : it `"shows a disconnected phone with no extension to the next person"` | 4.1 |
| | R | `console/e2e/browser-phone.rig.spec.ts` : `"browser phone: signing out unregisters, and the engine holds no contact"` (connect, sign out, poll `ps_contacts` for the endpoint until empty; needs a new read-only helper `engineContacts(endpointId)` in `e2e/support/rig.ts`) | 4.2 |
| | C | same file : describe `"softphone follows the session when the unregister fails"` / it `"signs out when the unregister fails"` (added at 6.1; Account's Sign out swallows the rejected unregister and still calls `SignOut`) | 6.1 |
| Switching tenant disconnects the phone | C | `console/src/features/softphone/SoftphoneProvider.test.tsx` : it `"disconnects when the tenant changes and shows no extension from the old tenant"` | 4.1 |
| | R | `console/e2e/browser-phone.rig.spec.ts` : `"browser phone: switching tenant disconnects, and the engine holds no contact"` (`seedUser(["Acme", "Globex"])`, connect in Acme, switch through the tenant indicator, poll `ps_contacts`). Planned addition to 4.2's rig extension | 4.2 |
| | C | same file : it `"switches tenant from a call when the old tenant's unregister fails"` (added at 6.1; the switch is confirmed, the rejected unregister is swallowed, tenant B shows no error) and, in describe `"softphone connect races a scope change"`, it `"shows no error when a connect whose tenant changed fails and its unregister fails"` | 6.1 |
| Leaving during a call is confirmed | C | `console/src/features/softphone/SoftphoneProvider.test.tsx` : it `"asks before Sign out or Switch tenant ends a call; declining keeps the call and session"` (fake client in a call; `window.confirm` spied) | 4.1 |
| An expired session ends the phone | C | same file : it `"disconnects without asking when the session expires"` | 4.1 |
| | C | same file : it `"ends the phone when the session expires and the unregister fails"` (added at 6.1) | 6.1 |

## reporting/call-records

### Requirement: Call records are shown in plain words

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Directions read as words | U | `console/src/features/reports/copy.test.ts` : it.each `"reads %s as %s"` (every direction, `INBOUND`/`OUTBOUND`/`INTERNAL`, and every termination reason the server writes) and it `"reads an unknown value as Other"` | 5.1 |
| | C | `console/src/features/reports/reports.test.tsx` : it `"shows direction and end reason in words, and an unknown reason as Other"` (the existing `"lists terminated records with the person and exports CSV"` keeps proving the CSV is unchanged) | 5.1 |
| | B | `console/e2e/reports.spec.ts` : `"reports: an outbound call reads Outbound, and the export downloads"` (R6 proof debt; the wire value is `OUTBOUND`) | 5.1 |
| | R | `console/e2e/reports.rig.spec.ts` : `"reports: seeded calls filter by date, read as words, and export a CSV"` (`seedCalls` with OUTBOUND/INBOUND/INTERNAL; the download is a CSV with the raw rows) | 5.1 |
| | A | product-owner walk, task 6.2 | 6.2 |
| End reasons read as words | U | `console/src/features/reports/copy.test.ts` : the same it.each (includes `caller_no_answer`) | 5.1 |
| | C | `console/src/features/reports/reports.test.tsx` : the same component test | 5.1 |
| An unknown value is still visible | U | `console/src/features/reports/copy.test.ts` : it `"reads an unknown value as Other"` | 5.1 |
| | C | `console/src/features/reports/reports.test.tsx` : it `"shows an unknown reason as Other with the raw value as its title"` | 5.1 |

## identity/authentication

### Requirement: Google sign-in returns the person to where they started

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| The start page is restored | C | `console/src/features/auth/google.test.tsx` : it `"returns to the stored local path after the callback"` | 5.3 |
| | B | `console/e2e/google.spec.ts` : `"google: the button redirects and the callback signs in and returns to the starting page"` | 5.3 |
| A non-local return path is ignored | C | same file : it `"falls back to / for //evil and for an absolute URL"`, it `"falls back to / when sessionStorage throws"` | 5.3 |
| | B | `console/e2e/google.spec.ts` : `"google: a returnTo of //evil falls back to /"` | 5.3 |
| A refused Google sign-in reads like the console | C | same file : it `"uses the console's sign-in wording for a callback error"` | 5.3 |
| | B | `console/e2e/google.spec.ts` : `"google: an unlinked account is refused like a wrong password"` | 5.3 |

## R6 proof debt per screen

Browser (mocked) and rig specs for the screens ticked with component tests
only. Each test traces to a living-spec scenario (named in brackets) or to
one of this change's delta scenarios above.

| Screen | B (`e2e` project, mocked) | R (`integration` project, rig) | Task |
|---|---|---|---|
| Reports | `console/e2e/reports.spec.ts` : `"reports: an outbound call reads Outbound, and the export downloads"` [reporting/call-records: Directions read as words; An export is attributable] | `console/e2e/reports.rig.spec.ts` : `"reports: seeded calls filter by date, read as words, and export a CSV"` [A terminated call is reported with its people; An in-flight call is not a record (a seeded ANSWERED call without `endedAt` is absent)] | 5.1 |
| Call flows (with IVR menu) | `console/e2e/flows.spec.ts` : the five tests above | `console/e2e/flows.rig.spec.ts` : the three tests above [pbx-core/call-flows: Publishing a revision; Rolling back is proven server-side by Go integration] | 1.3, 2.3 |
| Outbound protection | `console/e2e/outbound-protection.spec.ts` : the two tests above, plus `"outbound protection: a suspension is explained and resumed"` [pbx-core/call-placement: A fraud pattern suspends the tenant] | `console/e2e/outbound-protection.rig.spec.ts` : the test above | 3.2 |
| Extension ownership | `console/e2e/ownership.spec.ts` : `"ownership: the assign dialog sets and clears Assigned to"` [pbx-core/extension-management: An administrator assigns an owner] | `console/e2e/ownership.rig.spec.ts` : `"ownership: assign an extension, see Assigned to, unassign, and find both audit entries"` (`ListAudit` shows `extension.assigned` and `extension.unassigned`) [An administrator assigns an owner; Unassigned and deleted extensions] | 5.2 |
| Google sign-in | `console/e2e/google.spec.ts` : `"google: the button redirects and the callback signs in and returns to the starting page"`, `"google: a cancelled consent screen is explained in sign-in wording"`, `"google: an unlinked account is refused like a wrong password"`, `"google: a returnTo of //evil falls back to /"` (mocked `BeginGoogleSignIn` / `CompleteGoogleSignIn`) [identity/authentication: Configured Google is offered before an email is typed; A linked person signs in; An unlinked Google account is refused] | none, gap G1 | 5.3 |

Google `returnTo` (task 5.3, design 9) is now a delta scenario set under
identity/authentication above.

## Gaps

| # | Gap | Severity | Reason / where it is proven instead |
|---|---|---|---|
| G1 | No rig (R) spec for Google sign-in | Accepted | The rig has no stub OIDC issuer; adding one is a new dependency needing owner approval (design 10). B covers the console over mocked `Begin`/`Complete`; the server half is the Go integration suite against a local issuer; live Google is `docs/uat/google-sign-in.md`. A rig spec is a follow-up change if the owner wants it |
| G2 | No B tier for the browser phone scenarios | Accepted | The `e2e` project has no SIP-over-WS mock; C uses the fake softphone client and R uses real registration on the rig's WS transport. R does not bind UDP 5070/5071 (browser uses WS); if it ever does, stop with `NEEDS OWNER CONSENT: phones 1001/1002` |
| G3 | No R spec for the non-administrator Call flows view | Accepted | `seedUser` creates administrator memberships only; the gate is client-side and proven by C and B, and the server's refusal (`flow.manage`) of flows and holidays to non-administrators is proven by the existing Go tests |
| G4 | No R spec for a declined rollback or a malformed menu/cap | Accepted | Declining and pre-send validation send nothing, so the real API adds no evidence; C and B assert zero requests. The server-side validation (D-85, D-90) stays proven by Go tests |
| G5 | `parseMenu` could drift from the server's menu validation | Low | The U table lists the server's accepted shapes (design risk); the R "refusal of a menu without a prompt" proves the server stays authoritative |

## Results

Filled in at each gate with the exact command and its pass/fail output.

### Slice 1 gate (task 1.3): Call flows stop losing data

Run 2026-12-07, against the rig app rebuilt with the 1.3a fix.
- C: flows vitest green (38/38 at 2.1; 40/40 at 2.2).
- B: `npx playwright test --project=e2e e2e/flows.spec.ts --workers=1` →
  2 passed.
- R: `npx playwright test --project=integration e2e/flows.rig.spec.ts
  --workers=1` → 2 passed. This run first found the `ListFlowVersions`
  500 (task 1.3a).
- I (full): `go test -tags integration -count=1 -p 1 ./...` on
  `atsapbx_test` → 40 packages ok, 0 FAIL.
- `-race`: not run. The host toolchain is still broken (HANDOFF §6), and
  the only Go change is a SQL column list. Run it at change end in the
  §6 container.

### Slice 2 gate (task 2.3): Call flows input safety

Run 2026-12-07.
- C: app and flows vitest 57/57; oxlint and tsc clean.
- B: `npx playwright test --project=e2e e2e/flows.spec.ts --workers=1` →
  7 passed (agent nav, the agent at /flows, malformed menu, rollback
  declined and accepted).
- R: `npx playwright test --project=integration e2e/flows.rig.spec.ts
  --workers=1` → 3 passed (holiday add and remove included).
- Full I: there was no Go change in slice 2, so the slice-1 run stands
  (40 packages ok).
- Code review: 2.3 approve. The menu and rollback tasks 2.1 and 2.2 were
  reviewed separately.

### Slice 3 gate (task 3.2): Outbound protection in currency units

Run 2026-12-07.
- C: telephony vitest 78/78 (task 3.1).
- B: `npx playwright test --project=e2e e2e/outbound-protection.spec.ts
  --workers=1` → 3 passed. The exact `UpdateOutboundPolicy` wire body has
  int64 micros as strings; the read-back runs after a reload.
- R: `npx playwright test --project=integration
  e2e/outbound-protection.rig.spec.ts --workers=1` → 1 passed. 5.25,
  threshold 0 and 22:00–06:00 read back after a reload, and
  `GetOutboundPolicy` returns 5250000 / 0 / 1320 / 360.
- Full I: there was no Go change in slice 3, so the slice-1 run stands.
- Code review: approve. The read-back was fixed to reload first.

### Slice 4 gate (task 4.2): the browser phone follows the session

Run 2026-12-07.
- C: the 4.1 proof stands (the whole console vitest run, 613/613).
- R: `npx playwright test --project=integration
  e2e/browser-phone.rig.spec.ts --workers=1` → 3 passed (the existing
  call test plus both new tests). Each new test first waits for exactly
  one `ps_contacts` row for the endpoint, then for none after Sign out or
  Switch tenant. After the switch, the phone page shows "No WEBRTC
  extension yet" and no Acme number. The new read-only helper is
  `engineContacts(endpointId)` in `e2e/support/rig.ts`.
- Control (a throwaway spec, since deleted): with no sign-out, the
  contact was still there after 11 s, so the 10 s empty poll measures the
  disconnect and not the registration expiring. The contact URI carries
  `transport=ws`, and the owner's 1000/1001 contacts on 5070 were not
  touched. No UDP 5070/5071 was used.
- Typecheck and `oxlint --type-aware --deny-warnings src e2e` are clean.
- Full I: there was no Go change in slice 4, so the slice-1 run stands.
- Found: the older call test's teardown posts to
  `/atsapbx.v1/PbxService/DeleteExtension` (a slash where the dot should
  be), so its two extensions are never deleted through the API. The
  orphan `e_` rows in `ps_endpoints` rose from 11 to 13 in one run. This
  is a test bug, not a product bug, and is left for the main session.

### Slice 5 gate (tasks 5.1–5.3): Reports, ownership and Google proof

Run 2026-12-07 (qa-engineer, task 6.1), after `mise exec -- make
rig-restore`.
- B: `npx playwright test --project=e2e e2e/reports.spec.ts
  e2e/ownership.spec.ts e2e/google.spec.ts --workers=1 --output=<private>`
  → 8 passed (google 6, ownership 1, reports 1).
- R: `ATSAPBX_RIG_REQUIRED=1 npx playwright test --project=integration
  e2e/reports.rig.spec.ts e2e/ownership.rig.spec.ts --workers=1` → 2
  passed.
- C: the whole console vitest run, 617/617 (see change end).
- Full I (task 5.2 changed Go): `DATABASE_URL=…/atsapbx_test
  ENGINE_DATABASE_URL=…/atsapbx_test mise exec -- go test -tags
  integration -count=1 -p 1 ./...` → exit 0, 40 packages ok, 0 FAIL.

### Change end (task 6.1)

Run 2026-12-07 (qa-engineer). Before every rig tier: `mise exec -- make
rig-restore`. The owner's baresip phones were not running and UDP
5070/5071 were free at each check, so no phone was stopped.

**Verdict: not green.** Three gates fail. None of the failures is in this
change's code, and none is a tool crash. Details are under F1 to F3
below.

| Tier | Command | Result |
|---|---|---|
| Console lint | `make console-lint` (inside console-check and quality) | PASS |
| C | `make console-test`, first run | **FAIL**: 613/613 tests passed, but `ERROR: Coverage for lines (98.18%) does not meet global threshold (98.2%)` and `ERROR: Coverage for functions (98.55%) does not meet global threshold (98.7%)`. The cause is in this change: four `.catch(() => undefined)` / stale-catch paths on a rejected unregister had no test (AccountPage.tsx:47, TenantIndicator.tsx:36, SoftphoneProvider.tsx:136-137 and :173). Four C tests were added (identity/sessions rows above) |
| C | `make console-test`, rerun | PASS: 617/617; statements 97.18%, branches 90.14%, functions 98.94%, lines 98.33% |
| B | `make console-e2e` (in console-check) | PASS: 51 passed |
| R | `make console-integration` (in console-check) | **FAIL** (F1): 34 passed, 2 failed, `licence.rig.spec.ts:32` (`Licence: Valid · 16 channels` not found) and `licence.rig.spec.ts:56` (`Expected: "Valid" Received: "Degraded"`). Every spec this change added passed: flows ×3, outbound protection, reports, ownership, browser phone ×3 |
| UAT (console) | `make console-uat` | **FAIL** (F1): 2 passed, 1 failed, `a1-first-login.uat.spec.ts:29` (`Expected: "Valid" Received: "Degraded"`) |
| Audit | `make console-audit` | **FAIL** (F2): `react-router 8.0.0 - 8.5.0 Severity: high` (GHSA-2rq8-3rm6-2w8f, GHSA-qhgm-jj2j-75wj); pinned 8.4.0 |
| Secrets | `make secrets` | PASS: `no leaks found` |
| Go e2e | `cd api && mise exec -- go test -tags e2e -count=1 -p 1 ./...` | **FAIL** (F1): every package ok except `atsap-api/internal/pbx/e2e`, with `--- FAIL: TestConsoleAPIs_Licence`, `expected: "LICENSE_STATE_VALID" actual: "LICENSE_STATE_DEGRADED"` |
| Phone UAT | `make uat-auto` | PASS: `phone 1000 media: tx=163 rx=162 packets, errors=0`, `phone 1001 media: tx=162 rx=163 packets, errors=0`, `PASS: automated UAT green` |
| Phone UAT | `make uat-placement`, first run | **FAIL** (F3): `PlaceCall refused: {"code":"permission_denied","message":"this extension's outbound class does not permit that destination"}` |
| Phone UAT | `make uat-placement`, rerun with the fixture fixed | PASS: `phone media: tx=305 rx=304 packets, errors=0`, `carrier media: tx=305 rx=304`, `PASS: a call placed through the public API crossed a carrier trunk` |
| Phone UAT | `make uat-inbound` | PASS: carrier→DID, desk phone out and phone-to-phone, media both ways, `PASS` |
| Race | the HANDOFF §6 container recipe, `go test ./... -race -cover -count=1` | PASS: exit 0, 30 packages ok, no `DATA RACE` |
| Quality | `make quality` | **FAIL** (F2) at `sca`. lint `0 issues`; Go unit coverage `79.8% of 5240 statements (floor 79.7%)`; console-test 617/617 at the floors; OSV: `4 known vulnerabilities (0 Critical, 2 High …)`, which are GO-2026-6940 gobwas/ws 1.3.2 (fixed 1.5.0), GO-2026-6278 gorilla/websocket 1.5.3, and the two react-router advisories. The OSV ignore `GO-2026-5932` is now unused |
| govulncheck | `go run golang.org/x/vuln/cmd/govulncheck@v1.7.0 ./...` (skipped by make after the OSV failure, then run alone) | **FAIL** (F2): 3 reachable: GO-2026-6940 (gobwas/ws via sipgo, `cmd/sip-ua`), GO-2026-6278 (gorilla/websocket, ARI events), GO-2026-6859 (`net/http@go1.26.10`, fixed in go1.26.11) |
| Floors | `make coverage-ratchet` | PASS. Console floors raised: statements 96.9→97.1, branches 89.6→90.1, functions 98.7→98.9, lines 98.2→98.3. The Go unit floor stays 79.7 |
| A | `docs/uat/ivr-menu.md` step 9, "Republish without edits; the menu still routes digit 1", with the Versions dialog listing both versions | **OWNER STEP, pending.** It needs a real handset; nothing was faked |

**F1. The rig licence is Degraded, and the daily confirmation never
runs (product finding, outside this change).** `licensing_state.last_confirmed_at` is
2026-11-05 23:22 UTC, so the 7-day grace (`GracePeriod`) elapsed around
2026-11-12. `Entitlement` re-evaluates the grace on every read, so the
state is Degraded, at the floor of 4 channels. The app's logs show the
boot state change at its first restart after a month (2026-12-06 21:07 UTC). Nothing in `api/` calls
`VerifyDailyEntitlement`: LLD-08 §6 calls it "a scheduled worker's job",
and no worker exists. So every installation degrades 7 days after its
key is applied. `make dev-licence` cannot reset the rig, because the
existing seed and fixed claims give an identical token, which
`ApplyLicenseKey` treats as a no-op by design. The missing lower tier is
an application or wiring test showing that the running app schedules a
confirmation and that `last_confirmed_at` advances. The proposed fix is
a daily worker in the app's wiring that calls `VerifyDailyEntitlement`
(a follow-up change). To unblock the rig, someone must decide whether
to rotate the dev seed (`.dev-licence/ed25519.seed`, then `make
dev-licence`) or touch `last_confirmed_at`; not done here.

**F2. New advisories (date-driven, outside this change).** react-router
8.4.0→8.5.1+, gobwas/ws 1.3.2→1.5.0 (via sipgo), gorilla/websocket
1.5.3→a fixed pseudo-version, and Go 1.26.10→1.26.11. Each is a
dependency or toolchain bump and needs the owner's approval
(AGENTS.md). The stale `GO-2026-5932` ignore in
`quality/osv-scanner.toml` can be removed.

**F3. A stale UAT fixture, fixed.** `scripts/uat-placement.sh` dialled
`+442071234567` from an extension created without `outboundClass`, which
is NATIONAL since D-82. The refusal is correct product behaviour (Go
e2e `placement_test.go` proves it). The script now creates the UAT
extension as `OUTBOUND_CLASS_INTERNATIONAL`, and the rerun passes. No
lower-tier test is missing: the classifier and the refusal are already
proven by U, W and E tests.

### Re-run 2026-12-25, part A (console tiers)

After F1 (seed rotated, licensing-daily-confirmation worker live, rig
licence Valid) and F2 (react-router 8.5.5, vite 8.3.7, Go 1.26.12).
Node 24.21.0; recipes' underlying commands run directly; Playwright with
`--workers=1`; sequential. baresip was not running (`pgrep -x baresip`
empty), so nothing was stopped.

| Command | Result (verbatim) |
|---|---|
| `make rig-restore` (recipe run directly) | `Objects found: 9` (exit 0) |
| console lint (`npm run lint`) | `oxlint --type-aware --deny-warnings src e2e` exit 0, no findings |
| `make console-test` (C) | typecheck exit 0; `Test Files  38 passed (38)`, `Tests  617 passed (617)`; coverage Statements 97.18%, Branches 90.14%, Functions 98.94%, Lines 98.33% (exit 0) |
| `make console-e2e` (B) | `51 passed (1.2m)` |
| `make console-integration` (R, rig) | `36 passed (1.8m)` |
| `make console-uat` | `3 passed (29.0s)` |
| `make console-audit` | `found 0 vulnerabilities` |
| `make secrets` | `no leaks found` |

Part A verdict: green. F1 and F2 no longer block the console tiers.

### Re-run 2026-12-25, part B (Go, phones, gate, specs)

Sequential, after part A. Go 1.26.12 (GOROOT unset), Node 24.21.0.
`pgrep -x baresip` was empty and nothing held UDP 5070/5071, so the
owner's phones were not running; nothing was stopped or started.

| Command | Result (verbatim) |
|---|---|
| `make rig-restore` (recipe run directly) | `Objects found: 9` (exit 0) |
| Go e2e `go test -tags e2e -count=1 -p 1 ./...` | exit 0; 35 packages `ok`, incl. `ok  atsap-api/internal/pbx/e2e 152.204s`, `ok  atsap-api/internal/telephony/e2e 5.582s`, `ok  atsap-api/internal/identity/e2e 1.502s`; no FAIL |
| `make uat-auto` | `UAT-AUTO: PASS: automated UAT green — signaling, records, events, and bidirectional media on real phones` |
| `make uat-placement` | `UAT-PLACEMENT: PASS: a call placed through the public API crossed a carrier trunk between real phones, with media both ways` |
| `make uat-inbound` | `UAT-INBOUND: PASS: a carrier's call to a DID, a desk phone's call out and a call between two phones all connected real phones with media both ways, were recorded with their direction and caller, and one hang-up released both` |
| `make quality` (via `mise exec`, no hang) | **FAIL** at `coverage`: lint `0 issues.`; console-lint clean; `DONE 1071 tests, 1 skipped`; `Go coverage (unit): 47.7% of 8862 statements (floor 79.7%)` / `BELOW FLOOR: total 47.7% < 79.7%` / `make: *** [Makefile:236: coverage] Error 1` |
| remaining gate steps (`make -k console-test sca secrets console-audit`) | exit 0: `Tests  617 passed (617)`; OSV `No vulnerabilities found.`; govulncheck `Your code is affected by 0 vulnerabilities.`; gitleaks `no leaks found`; npm audit `found 0 vulnerabilities` |
| `openspec validate --specs --strict` | `Totals: 22 passed, 0 failed (22 items)` |
| `openspec validate console-review-fixes --strict` | `Change 'console-review-fixes' is valid` |
| `docker exec deploy-app-1 /usr/local/bin/atsap-api pbx reconcile` (no `--fix`) | exit 1; 13 `ORPHANED  projected endpoint for extension …, which no longer exists`; `Nothing was changed.` (count unchanged from slice 4) |

**F4. Go unit coverage is a measurement shift, not lost tests.** At
4265525 the same unit run measures `79.8%` (5240 statements); at HEAD it
measures 47.7% (8862) on both Go 1.26.10 and 1.26.12, so the toolchain
bump is not the cause. `licensing-daily-confirmation` 1.4 added
`api/cmd/atsap-api/licensing_test.go`, the first untagged unit test in
`package main`. Its test binary links every package, so `-coverpkg`
now writes metadata into the unit tier for integration-only code
(`pbx/application` 1468, `pbx/postgres` 733, `identity/postgres` 626,
`cmd/atsap-api` 434, other postgres/mail/nats adapters), all at 0%.
Proposed fix (main session, not done here): move the tested licensing
helper out of `package main` into a testable package, or give that test
the `integration` tag. Do not lower the floor.

6.1 verdict (part B): **not green**. Every tier except one passes; the
exception is `make quality`, which fails the Go unit coverage floor (F4).
The 13 orphaned endpoints remain (HANDOFF, teardown fix pending).

**F4 resolved (main session, 2026-12-25).** `confirmer.New` replaces
`newConfirmer` in package main and its test moved to
`internal/licensing/confirmer/new_test.go`. `TIERS=unit
./scripts/coverage-go.sh` → `Go coverage (unit): 79.9% of 5296
statements (floor 79.7%)`; lint (integration,e2e tags) 0 issues;
licensing, config and cmd unit tests and the `cmd/atsap-api`
integration package on `atsapbx_test` ok. With part A and the rest of
part B green, **6.1 verdict: green.**

## Acceptance 2026-12-25 (task 6.2, product owner)

Walked as the tenant administrator (an agent for S6/S6b, an employee with
the browser phone for S9–S10b) against the running rig with Playwright
(Node 24.21.0, `--workers=1`). baresip was not touched. Evidence:

- R specs re-run: `flows`, `outbound-protection`, `reports`,
  `browser-phone`, `ownership` → `9 passed (24.6s)`.
- B specs re-run: `google`, `flows`, `outbound-protection` → `16 passed`.
- Scratch persona walk (not committed) for S2b, S3, S4, S5, S5b, S6, S6b,
  S8, S8b and S10b: all observed as specified, with 0 PublishFlow,
  RollbackFlow (on cancel), save, ListFlows or ListHolidays requests where
  nothing should be sent. Observed text is in
  `docs/uat/console-review-fixes.md`, Executed record.

| Item | Verdict |
|---|---|
| R5 (S1, S2, S2b) | accepted. S1's handset step is OWNER STEP, pending (`docs/uat/ivr-menu.md` step 9), non-blocking: the C test, the B and R `flows*` specs and `TestFlowStore_VersionsKeepMenuTimeoutAndFallbacks` cover the data path from the dialog to the stored revision, and the rig showed v2 equal to v1 |
| R6 proof (P1 ownership, P2 reports, P3 Google) | accepted. P3 is mocked at B; live Google is OWNER STEP, pending (gap G1, design D10) |
| R7 call flows (S3, S4, S5, S5b, S6, S6b) | accepted |
| R7 outbound protection (S7, S8, S8b, S8c) | accepted |
| R7 browser phone (S9, S10, S10b, S10c) | accepted; S10c on C evidence only (expiry not walked live) |
| R7 Low reports (S11, S11b, S11c) | accepted |
| R7 Low Google (S12, S13, S14) | accepted (mocked B) |

Findings (non-blocking): **F-A** refused publish/create shows only the
generic "Some details are not valid…", so a taken DID is not named.
**F-B** no call indicator away from /phone; a full reload during a browser
call left the far end in call for more than 10 s. Both outside R5–R7.

**Overall: ACCEPT WITH FINDINGS.** Per-scenario verdicts are in
`acceptance.md`.
