# Coverage — console-a11y-scan

Propose-time test plan (D-93, `docs/TESTING.md` §8). Every `#### Scenario`
in this change's delta spec is mapped below to the tiers that prove it and
the named test. Tests are written red before their task.

**Tiers:** U is unit (vitest, a pure function), C is component (vitest
with Testing Library), B is browser (Playwright `e2e`, mocked transport),
R is rig (Playwright `integration`, the real API) and A is UAT. No Go tier
is touched.

Commands (HANDOFF §4): U/C `cd console && mise exec -- npm test`; B `make
console-e2e`; R `make console-integration` after `mise exec -- make
rig-restore`; all `mise exec -- make console-check`.

Scenario count: **4**.

## console/accessibility

### Requirement: Every console screen passes an automated accessibility scan

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| A screen without violations passes | B | `console/e2e/a11y.spec.ts` : `"a11y: a clean page passes the scan"` | 1.2 |
| | B | every `console/e2e/*.spec.ts` test, through the auto fixture | 1.2, 1.3 |
| | R | every `console/e2e/*.rig.spec.ts` test, through the auto fixture | 1.2, 1.3 |
| | C | per fixed primitive: an accessible-name, label or role assertion in that primitive's existing test file | 1.3x |
| A violation fails the test that rendered it | B | `console/e2e/a11y.spec.ts` : `"a11y: an unlabelled field fails the scan"` (`test.fail()`; the failure message names `label`, the selector and the help link) | 1.2 |
| An expired exclusion fails the run | U | `console/e2e/support/a11y-exclusions.test.ts` : `"an expired entry fails and names its rule, owner and expiry"`; `"an unexpired entry is applied"` | 1.2 |
| A spec that skips the fixture is caught | U | `console/e2e/support/imports.test.ts` : `"every browser spec imports test from support/test"`; `"a spec importing test from @playwright/test is named"` (run against an in-memory sample) | 1.2 |
| | A | the product-owner walks two fixed screens by keyboard and screen reader | 1.4 |

## Gaps

- The `uat` project is not scanned (design, Non-Goals). Its screens are
  scanned through B and R.
- Automated rules catch only part of WCAG. Keyboard flow and
  screen-reader wording stay with the UAT walk (A).

## First-run findings (filled at task 1.2)

| # | Screen | Rule | Selector | Fix task |
|---|---|---|---|---|

B (`e2e`, mocked, 2026-12-25): **no findings**; all 58 tests green with an
empty exclusion list.

R (`integration`, rig, 2026-12-25, rig app build c91dc3e): after the
`rig-restore` recipe (run directly), in `console/` with Node 24.21.0:
`ATSAPBX_RIG_REQUIRED=1 npx playwright test --project=integration --workers=1`
→ `39 passed (2.7m)`. **No findings**; the exclusion list stays empty.
Every `*.rig.spec.ts` imports `test` from `support/test`, so all 39 tests
were scanned, including the three browser-phone specs (the owner's
baresip phones were not running; nothing was stopped). No functional
failures either.

## Change-end results (filled at task 1.4)

Run 2026-12-25 on `develop` at `cbd9843` (console code as at 1.2,
`cbb5ca8`; 1.3 changed no code). Console commands in `console/` with
Node 24.21.0 on `PATH`; `make` recipes run directly where `mise exec`
can hang (HANDOFF §1).

**Exclusion list:** `A11Y_EXCLUSIONS` in
`console/e2e/support/a11y-exclusions.ts` is `[]`. No `console-a11y-scan`
entry and no out-of-scope entry is left.

| Gate | Command | Result |
|---|---|---|
| Console lint | `npm run lint` (`oxlint --type-aware --deny-warnings src e2e`) | exit 0, no findings |
| Console typecheck | `npm run typecheck` (`tsc --noEmit`) | exit 0 |
| Console U/C + coverage | `npm run coverage` (`vitest run --coverage`) | `Test Files  42 passed (42)`, `Tests  638 passed (638)`; Statements 97.3% (3282/3373), Branches 90.25% (1981/2195), Functions 99% (1096/1107), Lines 98.39% (2890/2937) |
| Coverage ratchet (console part only) | `npm run coverage:ratchet` | coverage rose, so floors raised: `console floors: { statements: 97.3, branches: 90.2, functions: 99, lines: 98.3 }` (was 97.1 / 90.1 / 98.9 / 98.3) in `quality/coverage-floors.json`. The Go part was not run (no Go code in this change) |
| Production audit | `npm run audit:prod` (`npm audit --omit=dev --audit-level=high`) | `found 0 vulnerabilities` |
| Secrets | `gitleaks dir --no-banner --redact -c quality/gitleaks.toml --max-target-megabytes 5 ...` (the `make secrets` recipe) | `no leaks found` (exit 0; `bin/atsap-api` skipped as over 5 MB) |
| SCA, OSV | `osv-scanner scan source --config quality/osv-scanner.toml -L api/go.mod -L console/package-lock.json --licenses=<D-35 allowlist>` (the `make sca` recipe) | exit 0; 33 Go and 274 npm packages scanned; `ignoring license for package npm/@axe-core/playwright/4.14.1` and `npm/axe-core/4.14.1` (the D-103 overrides), plus the existing `lightningcss` ones |
| SCA, govulncheck | `go run golang.org/x/vuln/cmd/govulncheck@v1.7.0 ./...` in `api/` (Go 1.26.12) | exit 0: `Your code is affected by 0 vulnerabilities.` (3 in required modules, not called) |
| B (`e2e`) and R (`integration`) | not re-run at 1.4 | Ran green at 1.2 on the same console code (`cbb5ca8`): B 58 passed, R 39 passed, zero axe findings. They run again in the next `pbx-ivr-flow-graph` gate |

**Not run at 1.4:** Playwright B and R (above), console UAT, Go
unit/integration/e2e and the phone UATs (no Go or telephony code in this
change), the Go half of `make coverage-ratchet`.

**Acceptance (product-owner):** pending. With no first-run findings
there are no "fixed screens"; the keyboard and screen-reader spot-check
of two screens is still to be done and recorded in `acceptance.md`.
