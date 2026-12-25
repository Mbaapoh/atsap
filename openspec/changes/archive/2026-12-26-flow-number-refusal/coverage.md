# Coverage — flow-number-refusal (D-93)

Tiers: U unit, I integration (`atsapbx_test`, `-p 1`), W wire
(`api/internal/pbx/rpc/handler_test.go`), C console component, B Playwright
mocked (`console/e2e/*.spec.ts`), A UAT (`docs/uat/ivr-menu.md`). Files
marked *(new)* do not exist today. No E or R tier: no engine behaviour; the
real-API path is covered by I and W.

Scenario count: **3 added** in `specs/pbx-core/call-flows/spec.md`
(the existing scenarios of the modified requirement are unchanged and keep
their tests).

| Scenario | Tiers | Tests |
|---|---|---|
| A number already used is refused and named | U, I, W, C, B, A | U `TestCreateFlow_NumberTakenNamesKind` (flow and inbound cases) in `pbx/application/flows_test.go`; I `TestFlowStore_DuplicateNumberIsNumberTaken` (`flow_store_integration_test.go`); W `TestCreateFlow_NumberTakenDetail` (code ALREADY_EXISTS, fixed message, `NumberTaken` detail); C `AddFlowDialog shows a taken number on the Number field` (focus, aria-invalid, aria-describedby, input kept; fallback without detail); B `flows.spec.ts` "a taken number is named on the field" *(new case)* |
| Adding an inbound number on a flow's number is named | U, W, C | U `TestCreateInboundNumber_FlowNumberNamesFlow`; W `TestCreateInboundNumber_NumberTakenDetail`; C `AddInboundNumberDialog shows a taken number on the Number field` |
| A number used by another tenant is not disclosed | I, W | I `TestCreateFlow_NumberInOtherTenantIsAllowed` (two tenants, same number, RLS; `flows_integration_test.go`); W `TestNumberTaken_NeverNamesAnotherTenant` (detail and message contain only the caller's number and kind) |

## Gaps

- A: one real-browser step added to `docs/uat/ivr-menu.md` at task 1.3
  (no handset needed; no owner phones involved).
- The publish half of F-A (a missing prompt) is out of scope; stated in
  `proposal.md`.

## Change end (task 1.3), 2026-12-26

HEAD 74d7ed1 plus test-only fixes below. Deployed to the rig without
BuildKit (host-built `atsap-api`, distroless, fresh scratch dir):
schema 29, not dirty; "licensing: entitlement in force" state Valid.

| Command | Result |
|---|---|
| `golangci-lint run --build-tags integration,e2e ./...` (first run) | `0 issues.` |
| `go test -count=1 ./...` | rc 0, 35 packages `ok` |
| `go test -tags integration -count=1 -p 1 ./...` (atsapbx_test) | rc=0, 45 `ok`, none failed |
| `make rig-restore`; `go test -tags e2e -count=1 -p 1 ./...` (no env) | FAIL: `relation "tenants" does not exist (SQLSTATE 42P01)` in identity, pbx e2e (test defect, below) |
| same, `E2E_DATABASE_URL=<rig db>` | rc=0, 38 `ok` |
| `npm run coverage` (console) | `Test Files  44 passed (44)`, `Tests  681 passed (681)` |
| `npx playwright test --project=e2e --workers=1` | `65 passed (2.5m)` (the a11y "unlabelled field" case is an expected failure and counts as passed) |
| R `ATSAPBX_RIG_REQUIRED=1 npx playwright test --project=integration --workers=1` (1st) | `1 failed`, `42 passed`: `telephony.rig.spec.ts:196 A4: assign an inbound number...` (test defect, below) |
| R, after the fix | `43 passed (2.7m)` |
| `npm run uat` (console UAT) | `3 passed (23.4s)` |
| `make quality` (after gofmt of my edits) | rc=0: `0 issues.`; `Go coverage (unit): 82.2% of 6285 statements (floor 82.2%)`; console `Test Files  44 passed (44)`; govulncheck `Your code is affected by 0 vulnerabilities.`; npm audit `found 0 vulnerabilities`; gitleaks `no leaks found` |
| `make coverage-ratchet` | `go.unit floors ratcheted: total 82.2%`; console floors `{ statements: 97.4, branches: 91, functions: 99, lines: 98.5 }`; no floor file changed |
| `make secrets` | `no leaks found` |
| `./scripts/check-docs.sh` | `== docs checks passed ==` |
| `openspec validate flow-number-refusal --strict` | `Change 'flow-number-refusal' is valid` |
| `openspec validate --specs --strict` | `Totals: 23 passed, 0 failed (23 items)` |
| Rig walk (throwaway Playwright spec, deleted) | passed; messages and raw 409s recorded in `acceptance.md` N1-N3 |

Test-only defects found and fixed (no product code changed):

1. Go e2e DB defaults. Commit 5b5f014 made the three e2e packages use
   `atsapbx_test`, but those tests write fixtures to the database the rig
   app serves, so a full e2e run failed. Each e2e package now reads
   `E2E_DATABASE_URL` (new `dburl_test.go`; default stays `atsapbx_test`,
   so `TestNoLiveDatabaseURLInTests` still holds). The e2e run needs
   `E2E_DATABASE_URL` set to the rig database.
2. `console/e2e/telephony.rig.spec.ts` A4 asserted the old banner text for a
   duplicate inbound number; task 1.2 correctly moves it to the Number
   field ("That number is already used by an inbound number."). The spec
   now asserts `aria-invalid` and the new text.

Open: Go unit coverage sits exactly on its floor (82.2%); F-A publish half
stays open (out of scope).

**Verdict: PASS.** Every tier green; N1-N3 accepted. Task 1.3 may be
ticked by the main session.
