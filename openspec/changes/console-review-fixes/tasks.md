# Tasks — console review fixes (PROGRESS R5–R7)


Shift-left cadence (D-93, `docs/TESTING.md` §8). Each task is one commit,
pushed after its gates pass:
1. `qa-engineer` writes the task's tests and shows them failing.
2. `implementer` makes them pass and runs the fast tiers: console vitest
   for the changed components, then `npm run lint` and `tsc` in `console/`.
3. `code-reviewer` approves.
4. The main session ticks the task, commits and pushes.

The test plan is `coverage.md` and the acceptance map is `acceptance.md`.
Tiers: C is component (vitest), B is browser (Playwright `e2e`, mocked
transport), R is rig (Playwright `integration`, the real API) and A is UAT.

## 0. Test plan

- [x] 0.1 `coverage.md` maps every delta-spec scenario to tiers and named
  tests, and `acceptance.md` maps the scenarios to PRD stories and ACs
  (qa-engineer, product-owner). Verify: both files exist, every
  `#### Scenario` appears in `coverage.md`, and `openspec validate
  console-review-fixes --strict` passes.

## 1. Slice: Call flows stop losing data (R5)

- [x] 1.1 One `configFromWire` mapper for `useFlows` and
  `useFlowVersions`, so republishing without edits keeps the menu,
  timeout and fallbacks.
  - C: a wire config with every field set round-trips read → dialog →
    publish request unchanged.
  - C: the failing case today is "Publish… on a flow with a menu, submit
    unchanged".
  - Proof (2026-12-06): red 2/10 then green 10/10 in `flows.test.tsx`;
    console vitest 516/516, oxlint 0, `tsc --noEmit` clean;
    code-reviewer approve.
- [x] 1.2 Create and publish refusals render inside the open `FlowDialog`
  (with focus), and the dialog keeps its input.
  - C: a server refusal on publish shows an alert in the dialog, and the
    dialog stays open.
  - Proof (2026-12-06): red 2/12 then green 12/12 (plus a stale-alert
    check after reopening); oxlint src 0, tsc clean for flows;
    code-reviewer approve.
- [x] 1.3a Fix `ListFlowVersions`, which returns 500 for every flow: the
  store's `Versions` query selects 8 columns but `scanVersion` reads 12
  (since D-90 added the menu columns). Found by the 1.3 rig spec.
  - I: `flow_store_integration_test.go` calls `Versions` on `atsapbx_test`
    and asserts the menu, timeout and fallbacks round-trip (red, then
    green). Run `make lint`, `make test` and the pbx integration package.
  - Proof (2026-12-07): `TestFlowStore_VersionsKeepMenuTimeoutAndFallbacks`
    red (8 vs 12 columns), then green on `atsapbx_test`; make lint 0,
    make test ok, `./internal/pbx/...` integration ok; one shared
    `flowVersionColumns` for both queries; code-reviewer approve.
- [x] 1.3 Slice gate.
  - B: a Call flows browser spec (mocked transport) covers create, then
    publish unchanged with the menu kept, then the refusal visible in the
    dialog.
  - R: `flows.rig.spec.ts` on the real API covers create a flow with a
    menu, republish unchanged, and `ListFlowVersions` showing the same
    menu in v2.
  - Run `make rig-restore` first.

## 2. Slice: Call flows input safety (R7)

- [x] 2.1 A pure `parseMenu` with the server's rules (digit 0–9, no
  repeated digit, a known extension). The dialog names the first bad
  entry and sends nothing.
  - U/C: a table test of accepted and refused shapes.
  - C: `2=9999` is named and no request is sent.
  - Proof (2026-12-07): red (menu.ts missing, publish still sent), then
    flows 38/38. A refusal renders the field error, then focuses it.
    "Add flow" and "Publish…" wait for the extension directory, so menu
    text is never built from raw ids. A since-deleted extension is named
    as such. code-reviewer: changes requested, then approve.
- [x] 2.2 Rollback asks for confirmation, naming the flow and the
  version; declining sends nothing.
  - C: declining sends no request; accepting sends one.
  - A refused rollback is shown inside the Versions dialog, not behind it
    (1.2 review finding; design 2). C: a refused rollback's alert is
    within the Versions dialog.
  - Proof (2026-12-07): red 2/40, then flows 40/40. The confirmation names
    the flow and version; a refusal is focused inside the Versions
    dialog; its buttons are disabled while a rollback runs.
    code-reviewer approve.
- [x] 2.3 Call flows is an administrator screen (design 6): the nav entry
  is hidden from non-administrators, and /flows shows "needs
  administrator rights" without sending flow or holiday requests.
  - C: an agent sees no Call flows nav entry; an agent at /flows sees the
    statement and no request is sent.
  - B: extend the Call flows browser spec with the agent view.
  - Slice gate: R, the holiday add and remove as an administrator in
    `flows.rig.spec.ts`.

## 3. Slice: Outbound protection in currency units (R7)

- [x] 3.1 Caps entered and shown in units through
  `parseCost`/`formatCost`, with per-field validation that refuses only
  what the server refuses (negative values) plus malformed numbers and
  prefixes, and labels without "micros" (design 5).
  - C: `5.25` is sent as 5,250,000.
  - C: `-1` and `abc` each show an error and send nothing; `+44, 9a`
    names `9a`.
  - C: threshold 0 and hours 22:00–06:00 are saved as entered.
  - Proof (2026-12-06): red 9/14 then green 78/78 telephony; a refused
    save focuses the first invalid field (review should-fix, applied);
    caps are bigint end to end. Accepted nit: `parseCost` allows 12 whole
    digits, below the server's int64 ceiling. code-reviewer: changes
    requested, then fixed.
  - C: the existing outbound-protection tests are updated.
- [x] 3.2 Slice gate.
  - B: a mocked browser spec covers save, validation and resume.
  - R: `outbound-protection.rig.spec.ts` saves a cap in units, reloads,
    and sees the same value.

## 4. Slice: the browser phone follows the session (R7)

- [x] 4.1 `SoftphoneProvider` disconnects (hang up, unregister, forget
  the number and password) when the session leaves `signed-in` or the
  tenant changes. Sign-out awaits the disconnect, with a 2 s timeout.
  - C: a fake softphone client sees `disconnect` on sign-out, on
    tenant switch and on session expiry.
  - C: after the switch, the phone shows no extension.
  - C: during a call, Sign out and Switch tenant ask to confirm;
    declining keeps the call and the session; expiry does not ask.
  - Proof (2026-12-07): 6 red, then whole console vitest 613/613. The
    provider now sits above the routes (design 7 amended). Disconnect is
    idempotent and detaches the old client, and a connect whose scope
    changes mid-load is abandoned. Each race fix was mutation-checked.
    code-reviewer approve, then its should-fixes applied.
- [ ] 4.2 Slice gate.
  - R: extend `browser-phone.rig.spec.ts`: connect, sign out, then check
    that the engine shows no contact for the extension (`ps_contacts`).
  - **Needs owner consent** only if the spec binds UDP 5070/5071. It
    should not, because the browser uses WS.

## 5. Slice: Reports, ownership and Google proof (R6, R7 Low)

- [x] 5.1 Reports shows direction and end reason through a copy table;
  an unknown value reads "Other" with the raw value as the cell's title.
  - C: `OUTBOUND` reads "Outbound", `caller_no_answer`
    reads a plain phrase, and an unknown reason reads "Other" with its
    raw value exposed.
  - R: `reports.rig.spec.ts` seeds calls with `seedCalls`, filters them,
    sees words, and the export downloads a CSV.
  - Proof (2026-12-07): red (no `./copy`; raw values shown), then reports
    and calls vitest 95/95. B `reports.spec.ts` 1/1; R `reports.rig.spec.ts`
    1/1 on the rig (words; the in-flight call absent; CSV raw;
    `report.export` audit entry). The table covers all 16 reasons the
    server writes. Call history's reasons are a follow-up (design 8).
    code-reviewer approve.
- [x] 5.2 Proof for extension ownership.
  - Defect found by the rig spec (2026-12-07): `toProtoExtension` sends
    the all-zeros UUID as `assignedPrincipalId` for an unowned extension,
    so the row reads "Unassigned" but offers "Change owner…". Fix: send
    an empty value. U/W: the rpc test shows an unassigned extension
    carries no `assignedPrincipalId`.
  - Proof (2026-12-07): the Go unit and W tests went red (zeros UUID),
    then green. make lint 0, make test ok, pbx integration on
    `atsapbx_test` ok. With the fix on the rig: B `ownership.spec.ts` 1/1
    and R `ownership.rig.spec.ts` 1/1 (assign, reload, unassign, both
    audit entries). This matches the proto contract ("empty when the
    extension has no owner", D-65). code-reviewer approve.
  - R: `ownership.rig.spec.ts` assigns an extension to a user, sees
    "Assigned to", unassigns it, and checks the audit entry.
  - B: a mocked spec covers the assign dialog.
  - No product change is expected. If a defect appears, add the
    lower-tier test in the same commit.
- [x] 5.3 The Google callback restores `returnTo` from `sessionStorage`
  (local paths only, `/` as the fallback, try/catch) and uses the
  console's sign-in wording for errors.
  - C: `returnTo` is honoured; `//evil` falls back to `/`; storage that
    throws falls back to `/`.
  - B: a `google.spec.ts` on mocked transport covers the redirect, the
    callback, the cancelled state and the error state.
  - Live Google stays `docs/uat/google-sign-in.md`. The recorded gap
    (design D10) is that there is no rig IdP.

  - Proof (2026-12-07): red (start page lost, key never cleared), then
    auth vitest 110/110 and B `google.spec.ts` 6/6. One `isLocalPath`
    refuses `//`, backslashes and control characters (the review found
    that `/\evil` and `/<tab>/evil` resolve off-site). The key is removed
    on every callback exit. code-reviewer: changes requested, then
    approve.
## 6. Change end

- [ ] 6.1 Run the change-end tiers (qa-engineer) and record the results
  in `coverage.md`.
  - `make console-check` (component, browser, rig, UAT, audit),
    `make quality` and `make coverage-ratchet`.
  - The full Go e2e and the phone UATs, **with owner consent for UDP
    5070/5071**.
  - `docs/uat/ivr-menu.md`: add the "republish keeps the menu" step and
    run it.
- [ ] 6.2 Acceptance (product-owner): walk Call flows, Outbound
  protection, Reports and the browser phone sign-out as the PRD
  administrator persona, and give a verdict per AC in `acceptance.md`.
  Verify: no `REJECT`.
- [ ] 6.3 Docs (docs-steward).
  - Close R5–R7 in PROGRESS (Done row, gaps, *Last updated*), and mark
    HANDOFF §1 row 0 done.
  - Run `make docs` and `openspec validate --specs --strict`, then
    `/opsx:archive`.
