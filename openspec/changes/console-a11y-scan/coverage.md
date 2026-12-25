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
