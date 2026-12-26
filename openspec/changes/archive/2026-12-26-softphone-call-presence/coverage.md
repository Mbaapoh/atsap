# Coverage — softphone-call-presence (D-93)

Tiers: U unit, I integration (`atsapbx_test`, `-p 1`), C console component,
B Playwright mocked, R Playwright on the rig, A UAT. Files marked *(new)* do
not exist today. Each console test ends with the axe scan (D-103). R needs
the dev rig and two Chromium contexts with fake media; it does not touch
the owner's baresip phones.

Scenario count: **9** (2 added + 1 modified-with-2 added on
identity/sessions, 1 modified requirement with 2 added scenarios on
endpoint-projection, 4 new on the indicator).

| Scenario | Tiers | Tests |
|---|---|---|
| Reloading the page during a call releases the far end | C, B, R | C `SoftphoneProvider ends a call on pagehide once` (fake client `endForUnload` called once) in `SoftphoneProvider.test.tsx`; B `browser-phone.spec.ts` "reload sends BYE" *(new; mocked signalling frame)*; R `browser-phone.rig.spec.ts` "reload mid-call releases the far end in 3 s" *(new)* |
| A page unload with no call sends nothing | C | C `pagehide with no call does nothing` and `listener removed on disconnect` |
| A call stays visible after navigating away | C, B, R | C `InCallIndicator shows who, duration, return link, hang up` *(new `InCallIndicator.test.tsx`)*; provider `answeredAt` transitions; B `shell.spec.ts` "in-call region on another page" (a11y scan on it); R `browser-phone.rig.spec.ts` "call visible from another page" |
| Hanging up from another page ends the call | C, R | C `Hang up calls hangup; Cancel while calling`; R as above (far end sees BYE) |
| The region is operable and announced | C, B | C role=region + accessible name, `role=status` text, no focus steal, keyboard activation of link and button; B axe scan with the region visible |
| Nothing is shown without a call | C | C `renders nothing when idle, not connected, or on /phone` |
| A browser that vanishes mid-call releases the far end | I, R | I `TestProjectExtension_MediaTimeoutOnBrowserEndpointsOnly` (rows hold 30/300; migration 0030 adds the columns) in `projector_integration_test.go`; U `mediaFor` WEBRTC values; R "offline then close, far end ends within timeout" *(slow, change end only)* |
| A stale media timeout is repaired | I | I `TestProjectExtension_ReportsAndRepairsStaleMediaTimeout` (clear the columns, `DiffExtension` reports `rtp_timeout`/`rtp_timeout_hold`, re-projection — what `Reconciler.Repair` does — repairs) in `projector_integration_test.go` |
| A SIP extension is unchanged (modified) | U, I | U `mediaFor` SIP has no timeout; I `TestProjectExtension_MediaTimeoutOnBrowserEndpointsOnly` asserts the SIP row's columns are null; `TestProjectExtension_SwitchToSIPClearsMediaTimeout` (a timeout on a SIP row is drift, re-projection clears it) |

## Gaps

- A real page death during a call cannot be proven in jsdom; B asserts the
  signalling frame, R proves the far end releases (design D4).
- Audio is not measured (UAT only). The engine's actual hang-up on RTP
  timeout is proven in R with real media loss, not by unit test; I proves
  only the projected rows.
- The front half (Asterisk honours `rtp_timeout` on a WebRTC leg when the
  browser is silent) is an assumption until task 2.3 runs; if it does not
  hold, the task stops and the design is revised.

## Change-end gate (tasks 1.3, 2.3, 3.1), 2026-12-26

Deploy: host-built `atsap-api` (dev licence key ldflags) on distroless as
`atsap-api:dev`, `up -d --no-build --no-deps app`; schema 30, not dirty;
licence `state":"Valid"`; `pbx reconcile` listed `[rtp_timeout rtp_timeout_hold]`
on WEBRTC rows; `pbx reconcile --fix`: "Repaired 33 item(s). Verified: the
engine now matches the platform."; re-run: "No divergence: the engine
matches the platform." baresip was not running (`pgrep -x baresip` empty).

R specs added to `console/e2e/browser-phone.rig.spec.ts` (all pass):
"a call stays visible on another page and Hang up there ends it",
"reload mid-call releases the far end in 3 s", "closing the page mid-call
releases the far end promptly", and the slow
"a browser that dies without a BYE is hung up by the engine within the
media timeout @slow" (renderer crash via `chrome://crash`, so no pagehide
and no BYE): `far end released 30.3 s after the renderer crashed`,
`47 passed (1.9m)` in the full R run. The front-half assumption (Asterisk
honours `rtp_timeout` on a WebRTC leg) holds.

| Tier | Command | Result |
|---|---|---|
| Lint | `golangci-lint run --build-tags integration,e2e ./...` | `0 issues.` |
| Go U | `go test -count=1 ./...` | all ok, exit 0 |
| Go I | `go test -tags integration -count=1 -p 1 ./...` on `atsapbx_test` | 45 ok, `EXIT=0` |
| Go e2e | `make rig-restore`, then `E2E_DATABASE_URL=...atsapbx go test -tags e2e -count=1 -p 1 ./...` | `ok .../identity/e2e 1.362s`, `ok .../pbx/e2e 182.364s`, `ok .../telephony/e2e 6.073s`, `EXIT=0` |
| Console C | `npm run typecheck`, `npm run coverage` | `Test Files  45 passed (45)`, `Tests  697 passed (697)`, exit 0 |
| Console B | `npm run e2e` | `69 passed (1.2m)` |
| Console R | `npm run integration` | `47 passed (1.9m)` |
| Console UAT | `npm run uat` | `3 passed (23.6s)` |
| quality | `make quality` | **FAILED** at `coverage`: `Go coverage (unit): 82.2% of 6291 statements (floor 82.2%)` / `BELOW FLOOR: total 82.2% < 82.2%` / `make: *** [Makefile:236: coverage] Error 1` |
| quality (rest, run singly) | `make console-lint secrets console-audit`; `make sca` | oxlint clean; `no leaks found`; `found 0 vulnerabilities`; govulncheck `Your code is affected by 0 vulnerabilities.`, exit 0 |
| ratchet | `make coverage-ratchet` | Go floors unchanged (`merged.out` is 82.165%, below the 82.2 floor); console floors raised to 97.5 / 91.2 / 99 / 98.5 |

**Defect (product-side, unfixed by QA):** Go unit coverage is 82.165%
against a floor of 82.2%. The cause is the new `expectInt` closure in
`DiffExtension` (`api/internal/pbx/acl/asterisk/projector.go`), covered
only by integration tests. Proposed fix for the implementer: hoist it to a
package-level pure function and add a table unit test; do not lower the
floor. Then rerun `make quality`.

**Coverage gate fixed (main session).** `endpointDrift` extracted as a
pure, unit-tested function (`TestEndpointDrift`): `Go coverage (unit):
82.8% of 6294 statements (floor 82.2%)`; floor ratcheted to 82.7. With
every other tier green, **3.1 verdict: green.**
