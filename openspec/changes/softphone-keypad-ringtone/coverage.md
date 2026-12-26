# Coverage — softphone-keypad-ringtone (D-93)

Tiers: U unit, I integration (`atsapbx_test`, `-p 1`), C console
component, B Playwright mocked, R Playwright on the rig, A UAT. Files
marked *(new)* do not exist today. Each console test ends with the axe scan
(D-103). R uses two Chromium contexts with fake media; it does not touch
the owner's phones.

Scenario count: **15** (11 identity/sessions, 4 endpoint-projection incl.
2 added).

| Scenario | Tiers | Tests |
|---|---|---|
| A pressed key sends one DTMF digit | C, B | C `Keypad press calls sendDigits("5") once`, `SipSoftphone.sendDigits uses sendDtmf` (fake SDH) *(new `Keypad.test.tsx`, `client` test)*; B `browser-phone.spec.ts` "keypad press" |
| A key typed in the keypad presses its button | C | C `typing 7 * # in the group sends once; repeat ignored` |
| Keys elsewhere on the page send nothing | C | C `typing in the number field sends nothing` |
| Digits reach an IVR menu | R | R `browser-phone.rig.spec.ts` "keypad digit routes an IVR menu" (written, passing 2026-12-26) |
| No keypad without an established call | C | C `no keypad idle, calling, incoming, ended` |
| The keypad is labelled and quiet | C, B | C group role + name, no `aria-live` in the keypad subtree; B axe scan with keypad |
| An incoming call rings | C, R | C `ring starts on incoming after unlock, stops on other states` (fake AudioContext); R `browser-phone.rig.spec.ts` "an invitation starts the audio graph and answering stops it" (written, passing 2026-12-26) |
| A muted ringtone is silent | C | C `muted: start() creates no oscillator` |
| The mute preference is remembered | C, B | C `localStorage round trip, storage throwing`; B reload keeps the checkbox |
| Audio not yet allowed never breaks the call | C | C `suspended context or no AudioContext: no throw, answer still works` |
| Ringing stops with the call | C | C `answer/reject/ended stop the ring` |
| A WEBRTC endpoint uses RFC 4733 DTMF | U, I | U `mediaFor` WEBRTC `dtmfMode`; I `TestProjectExtension_DtmfModeOnBrowserEndpointsOnly` |
| A stale DTMF mode is repaired | I | I `TestProjectExtension_ReportsAndRepairsStaleDtmfMode` |
| A SIP extension is unchanged (modified) | U, I | U `mediaFor` SIP has no `dtmfMode`; I SIP row column null |

## Gaps

- The sound itself is not measurable in CI: R asserts the audio graph via a
  spy, A (owner ears) confirms pleasantness and volume.
- The first-gesture policy is browser-specific; Chromium is tested, Firefox
  and Safari are UAT only.
- RFC 4733 detection on the engine is proven by the IVR route in 1.4; it
  assumes the IVR flow seeding of `flows.rig.spec.ts`.

## R specs written (tasks 1.4 and 3.4) and change-end gate (task 4.1), 2026-12-26

Rig app: HEAD 9df6b98 host-built with the Dockerfile ldflags (dev licence key), packaged on `distroless/static-debian12:nonroot` from a fresh scratch dir as `atsap-api:dev`, `up -d --no-build --no-deps app`. `schema_migrations` in `atsapbx`: `31|f`. Log: `licensing: entitlement in force","state":"Valid","channels":16`. `pbx reconcile --fix`: `Repaired 30 item(s).` / `Verified: the engine now matches the platform.`; then `No divergence: the engine matches the platform.`; `ps_endpoints.dtmf_mode`: `rfc4733|30` and 19 null (SIP). `pgrep -x baresip`: empty (phones not running).

**Design finding for 1.4.** An extension cannot dial a call flow's number: `resolveDeskPhoneCall` resolves only extensions, outbound routes and emergency numbers; flows are entered from a trunk (`resolveTrunkCall`). So "browser A calls an IVR flow number" is built as a loopback: the tenant's trunk points at `asterisk:5060` with `inboundAddresses` set to Asterisk's own address, an outbound route `+44207` sends the number to it, and the INVITE returns from the trunk's recognised address to the flow's DID. The spec creates and deletes the trunk, route, flow and extensions. The menu has one option, `1` to browser B's extension, and no other path to B, so B ringing proves the RFC 4733 digit reached `ChannelDtmfReceived`. Mutation check: with the keypad click removed the test fails (`Error: expect(locator).toBeVisible() failed`).

**Spy for 3.4.** The design names no page hook; the spec's init script wraps `window.AudioContext` and counts oscillators started and disconnected (the ringtone schedules a far-future `stop()` at start, so `stop` cannot tell a halt; `disconnect` can). Asserts: 0 before the call; at least 2 started on the invitation and 0 silenced; at least 2 silenced after Answer.

| Command | Result |
|---|---|
| `ATSAPBX_RIG_REQUIRED=1 npx playwright test --project=integration e2e/browser-phone.rig.spec.ts -g "keypad digit\|audio graph" --workers=1` (first run) | `1) [integration] › e2e/browser-phone.rig.spec.ts:322:1 › browser phone: keypad digit routes an IVR menu` `Locator: getByText('In call with 9249181260')` `Error: element(s) not found` (the extension-dials-a-flow route does not exist; see the finding) and `Expected: 0` `Received: 2` for the stop count (test defect, fixed with the disconnect spy) |
| same, after the loopback and spy fixes | `✓  1 [integration] › e2e/browser-phone.rig.spec.ts:323:1 › browser phone: keypad digit routes an IVR menu (5.5s)` and `✓  1 [integration] › e2e/browser-phone.rig.spec.ts:395:1 › browser phone: an invitation starts the audio graph and answering stops it (5.3s)` |
| `golangci-lint run --build-tags integration,e2e ./...` | `0 issues.` |
| `go test -count=1 ./...` | exit 0, no `FAIL`, every package `ok` |
| `DATABASE_URL=...atsapbx_test... ENGINE_DATABASE_URL=...atsapbx_test... go test -tags integration -count=1 -p 1 ./...` | `rc=0`; 30 `ok`, none failed; `ok  	atsap-api/internal/pbx/acl/asterisk	63.438s`; `ok  	atsap-api/internal/pbx/postgres	83.411s` |
| `make rig-restore` (recipe run directly) | `Objects found: 6` |
| `E2E_DATABASE_URL=...atsapbx... go test -tags e2e -count=1 -p 1 ./...` | `rc=0`; 38 `ok`; `ok  	atsap-api/internal/pbx/e2e	191.939s`; `ok  	atsap-api/internal/identity/e2e	1.367s`; `ok  	atsap-api/internal/telephony/e2e	6.002s` |
| `npm run coverage` (Node 24) | `Test Files  48 passed (48)` `Tests  748 passed (748)`; `Statements   : 97.5% ( 3904/4004 )` `Branches     : 91.31% ( 2418/2648 )` |
| `npm run lint` and `npm run typecheck` | lint first run: `e2e/browser-phone.rig.spec.ts:429:28: error typescript(no-unnecessary-type-assertion)` (two, my spy; fixed); then 0 findings; typecheck clean |
| `npm run e2e` (B) | `71 passed (1.3m)` |
| `npm run integration` (R, full) | `49 passed (2.1m)`; `far end released 30.4 s after the renderer crashed` |
| `npm run uat` | `3 passed (23.5s)` |
| `make quality TOOL=` (tools on PATH) | `0 issues.`; `Go coverage (unit): 82.8% of 6295 statements (floor 82.7%)`; `Tests  748 passed (748)`; `No vulnerabilities found.`; `no leaks found`; `found 0 vulnerabilities`; `rc=0` |
| `make coverage-ratchet TOOL=` | `go.unit floors ratcheted: total 82.7%`; `console floors: { statements: 97.5, branches: 91.3, functions: 99, lines: 98.5 }`; only `quality/coverage-floors.json` changed (console branches 91.2 to 91.3), uncommitted |
| `make secrets TOOL=` | `INF no leaks found` |

Not run: the owner-ears UAT steps (`docs/uat/browser-calling.md` 10-13) and K6 (screen reader).

**Main-session check:** the full Go integration suite re-run on
`atsapbx_test` with `-p 1` → EXIT=0, **45** packages `ok` (the "30" in
the change-end table above was a miscount of the log, not a smaller run).
