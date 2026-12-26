# Coverage — ivr-caller-feedback (D-93)

Tiers: U unit, I integration (`atsapbx_test`, `-p 1`), E carrier e2e
(`api/internal/pbx/e2e/ivr_test.go`), C console component, B Playwright
mocked, R real API (`flows.rig.spec.ts`), A UAT (`docs/uat/ivr-menu.md`).
Test names are proposed; qa-engineer fixes them at 0.1. Files marked
*(new)* do not exist today.

Scenario count: **3 new + 1 new on the console field + 1 play prompt = 5 added**, 2 existing
scenarios restated, in `specs/pbx-core/call-flows/spec.md`.

| Scenario | Tiers | Tests |
|---|---|---|
| A wrong key is announced before the re-prompt | U, I, E, A | U `TestStepMenu_InvalidKeyRepromptAnnounces` incl. unknown dialled number (`domain/interpreter_test.go`); I `TestIVR_InvalidKeyPlaysAnnouncementThenPrompt` (`telephony/application`, one playback, media order); E `TestIVR_CarrierWrongDigitHearsAnnouncementThenFallback` *(new)* |
| A timeout re-prompts without the announcement | U, E | U `TestStepMenu_TimeoutRepromptIsSilent`; E `TestIVR_CarrierNoDigitRepromptsThenFallback` *(new)* |
| The last miss falls back without the announcement | U | U `TestStepMenu_LastMissNoAnnouncement` |
| A converted v1 menu is unchanged | U, I | U `TestStepMenu_RetriesZeroNoAnnouncement`; I existing converted-v1 test still green |
| A refused prompt is shown on the node's field | C, B, R | C `FlowEditor places a prompt refusal on the Prompt field` (focus, aria-invalid, aria-describedby, input kept; menu and play); B `flows.spec.ts` "a refused prompt is marked on its field" (extends the alert case); R `flows.rig.spec.ts` publish a menu without a prompt on the real API |
| A play step without a prompt is refused | U, W, C | U `graph_test.go` row "play without prompt"; W `TestFlows_GraphWire` "a play step without a prompt is InvalidArgument naming the node" (`rpc/handler_test.go`); C `serverProblem` names a play step (`draft.test.ts`) |
| Menu revisions refused naming the node (modified requirement) | existing | existing tests unchanged |

## Gaps

- A: handset hearing of the announcement is an owner step (step added to
  `docs/uat/ivr-menu.md`); the file's wording ("not a valid option") is
  confirmed by listening during acceptance.
- No unit test can prove ARI plays several media in order; I and E cover it.

## Slice gate and change end (tasks 1.3, 2.1, 4.1; 2026-12-26)

Deployed HEAD `db03ce4` on the rig: `docker compose --env-file .env -f
deploy/docker-compose.yml build app` (Image atsap-api:dev Built, 9.8 s,
cached), `up -d --no-deps app`. Schema `31 | f` (version 31, not dirty);
app log `licensing: entitlement in force` state `Valid`;
`atsap-api pbx reconcile`: "No divergence: the engine matches the
platform." The owner's baresip phones were not running (no `baresip`
process, UDP 5070/5071 free) and were not touched.

### 1.3 Carrier e2e (E, `api/internal/pbx/e2e/ivr_test.go`)

How it observes the caller's hearing: the caller script now also records
the RTP audio the engine sends it (payload type 0; packets less than 0.3 s
apart are one burst) and prints `audio <start> <end>` lines. The sound
lengths are read from the engine container (GSM, 33 bytes per 20 ms):
`hello-world` 1.42 s, `pm-invalid-option` 3.22 s.

| Scenario | Test | Result |
|---|---|---|
| A wrong key is announced before the re-prompt | `TestIVR_CarrierWrongDigitHearsAnnouncementThenFallback` | PASS. Heard `[{0.02 1.42} {2.66 7.24}]`: the prompt (1.40 s), then after the `9` one stretch of 4.58 s = announcement 3.22 s + prompt 1.42 s. The second `9` (retries exhausted) rings the invalid branch's extension, not the no-input one |
| A timeout re-prompts without the announcement | `TestIVR_CarrierNoDigitRepromptsThenFallback` | PASS. Two stretches, each about the prompt's length (1.42 s), nothing else; then the no-input branch's extension rings, not the invalid one |

Command: `cd api && E2E_DATABASE_URL=... go test -tags e2e -count=1 -p 1 -run 'TestIVR_Carrier(WrongDigit|NoDigit)' -v ./internal/pbx/e2e/`
- `--- PASS: TestIVR_CarrierWrongDigitHearsAnnouncementThenFallback (14.13s)`
- `--- PASS: TestIVR_CarrierNoDigitRepromptsThenFallback (12.32s)`
- `ok  	atsap-api/internal/pbx/e2e	26.448s`

Fails without the feature (by measurement, not by rebuilding the app,
which would mean changing product code): the no-input test measures the
re-prompt without an announcement at 1.42 s; the wrong-digit test asserts
4.64 s +/- 0.6 s for the stretch after a wrong key, so a build that only
re-plays the prompt fails it on length. The announcement file is proven
to play (rig proof for 2.1).

**Defect found at 1.3 (FIXED by task 1.5, commit 501df79): the no-input timer ran from the
start of a playback, not its end** (`awaitIVR` starts `time.AfterFunc` when
the playback is requested; `claimIVRPlayback` leaves a menu waiting with
that timer). First run of the wrong-digit test with `timeoutSeconds` 3:
the re-prompt (announcement + prompt, 4.6 s) outlasts the 3 s timer, the
timeout fires mid-playback and the no-input branch rang before the
caller's second key. Verbatim: `the invalid branch rings after the retries
(open e_4d95..., closed e_6f7f...; UAS saw: "sip:e_6f7f...@172.18.0.8:5062")`
(the closed extension is the no-input branch in that test). The default
menu timeout is 5 s, so with the announcement a caller has about 0.4 s
after a re-prompt before the no-input branch is taken. Proposed fix: start
the timer when the playback finishes (arm it from the PlaybackFinished that
the menu waits for; keep the generation guard), with a unit/integration
test on a prompt longer than the timeout and an e2e. Done as task 1.5; the e2e used `timeoutSeconds` 10 for the wrong-digit case so that it
tested the announcement, with a comment pointing here. After 1.5 the e2e uses the default 5 s timeout and passes (see the re-run table).

### 2.1 + 4.1 tiers (each run alone, in this order)

| Tier | Command | Result |
|---|---|---|
| Lint | `cd api && golangci-lint run --build-tags integration,e2e ./...` | first run `1 issues: * gocritic: 1` (`ivr_test.go:519:3: ifElseChain`, fixed with a switch); rerun `0 issues.` |
| Go unit | `cd api && go test -count=1 ./...` | 35 packages `ok`, none failed |
| Go integration | `cd api && DATABASE_URL=...atsapbx_test... ENGINE_DATABASE_URL=...atsapbx_test... go test -tags integration -count=1 -p 1 ./...` | exit 0; 45 packages `ok`, none failed |
| Race | HANDOFF §6 container recipe, `golang:1.26.12-bookworm`, `go test ./... -race -cover -count=1` | exit 0; 35 packages `ok` |
| Go e2e | `make rig-restore`, then `cd api && E2E_DATABASE_URL=...atsapbx... go test -tags e2e -count=1 -p 1 ./...` | exit 0; 38 packages `ok`, incl. `ok  	atsap-api/internal/pbx/e2e	214.301s` (the new tests among them) |
| Console C | `cd console && npx tsc --noEmit` then `npx vitest run --coverage` (Node 24.21.0) | typecheck clean; `Test Files  48 passed (48)`, `Tests  752 passed (752)`; Statements 97.5%, Branches 91.32%, Functions 99.04%, Lines 98.53% |
| Console lint | `npm run lint` | exit 0 |
| Console B | `npx playwright test --project e2e` | `74 passed (1.4m)` |
| Console R | `ATSAPBX_RIG_REQUIRED=1 npx playwright test --project integration` | `49 passed (2.2m)` (includes the real-API publish of a menu without a prompt) |
| Console UAT | `ATSAPBX_RIG_REQUIRED=1 npx playwright test --project uat` | `3 passed (23.5s)` |
| Quality | `make quality` | exit 0: lint `0 issues.`; `Go coverage (unit): 82.8% of 6305 statements (floor 82.7%)`; console `Tests  752 passed (752)`; SCA `No vulnerabilities found.`; gitleaks `no leaks found`; `npm audit` `found 0 vulnerabilities` |
| Ratchet | `make coverage-ratchet` | `go.unit floors ratcheted: total 82.8%`; `console floors: { statements: 97.5, branches: 91.3, functions: 99, lines: 98.5 }` (only `quality/coverage-floors.json` go.unit total 82.7 to 82.8 changed; nothing lowered) |
| Secrets | `make secrets` | `no leaks found` |

Not run: handset hearing of the announcement (owner step, uat step 21).

## Re-run after 1.5 (2026-12-26, app rebuilt and redeployed; schema 31, licence Valid)

Timer defect: fixed by 1.5 (timer armed when the prompt ends, 120 s safety
bound). The wrong-digit e2e now runs at the default 5 s timeout.

| Command | Result |
|---|---|
| `make rig-restore` then `go test -tags e2e -count=1 -p 1 -run 'TestIVR_' -v ./internal/pbx/e2e/` | PASS, 7 of 7: CarrierCallThroughConvertedV1Flow, CarrierCallInsideHoursRingsOpenExtension, CallOnAnUncoveredWeekdayTakesClosedBranch, CarrierCallThroughTwoLevelFlow, CarrierCallDirectDialsAnExtension, CarrierWrongDigitHearsAnnouncementThenFallback (14.23s, 5 s timeout), CarrierNoDigitRepromptsThenFallback; `ok atsap-api/internal/pbx/e2e 59.164s` |
| `go test -tags e2e -count=1 -p 1 ./...` (full Go e2e) | exit 0, every package `ok` |
| `TIERS=unit ./scripts/coverage-go.sh` | 1504 tests, 1 skipped (injected-key build only); 82.9% of 6316 statements (floor 82.8%) |
| `make quality` | govulncheck 0 affecting, gitleaks no leaks, npm audit 0 |
