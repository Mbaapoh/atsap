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
| Switching tenant disconnects the phone | C | `console/src/features/softphone/SoftphoneProvider.test.tsx` : it `"disconnects when the tenant changes and shows no extension from the old tenant"` | 4.1 |
| | R | `console/e2e/browser-phone.rig.spec.ts` : `"browser phone: switching tenant disconnects, and the engine holds no contact"` (`seedUser(["Acme", "Globex"])`, connect in Acme, switch through the tenant indicator, poll `ps_contacts`). Planned addition to 4.2's rig extension | 4.2 |
| Leaving during a call is confirmed | C | `console/src/features/softphone/SoftphoneProvider.test.tsx` : it `"asks before Sign out or Switch tenant ends a call; declining keeps the call and session"` (fake client in a call; `window.confirm` spied) | 4.1 |
| An expired session ends the phone | C | same file : it `"disconnects without asking when the session expires"` | 4.1 |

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

_Not run yet._

### Change end (task 6.1)

_Not run yet._ (`make console-check`, `make quality`, `make coverage-ratchet`,
full Go e2e and the phone UATs with owner consent for UDP 5070/5071,
`docs/uat/ivr-menu.md` republish step.)
