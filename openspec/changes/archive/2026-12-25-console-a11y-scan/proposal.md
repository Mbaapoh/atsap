## Why

The PRD (§14, accessibility) and HLD-19 §7 require the agent and admin
interfaces to meet WCAG AA, with full keyboard operation and screen-reader
labelling. Nothing checks this today. The console's primitives are
hand-built (D-36 row: no component kit), and the planned accessibility
linter was never installed (D-71: eslint-plugin-jsx-a11y needs
typescript-eslint, which does not support TypeScript 7). So a missing
label, a contrast regression or a dialog without a name ships unnoticed
unless someone walks the screen with a screen reader.

The owner approved on 2026-12-25 adding `@axe-core/playwright` as a dev
dependency and running an axe scan in every console Playwright spec.

## What Changes

- Add `@axe-core/playwright` 4.14.1 (exact pin, released 2026-11-24) as a
  console dev dependency. It brings `axe-core` (~4.14.1). Both are MPL-2.0,
  so they get a named, test-only licence exception in
  `quality/osv-scanner.toml`, following the lightningcss precedent
  (design §2). D-103 records this at task 1.1.
- One shared Playwright fixture (`console/e2e/support/test.ts`). After each
  test's page settles, it runs `AxeBuilder` with the WCAG 2.0/2.1/2.2 A and AA
  tags (`wcag2a`, `wcag2aa`, `wcag21a`, `wcag21aa`, `wcag22aa`). Any violation fails
  the test, and the report names the rule, the selector and the help link.
- Every spec in the `e2e` project (mocked transport, tier B) and the
  `integration` project (rig, tier R) imports `test` from that fixture. A
  guard test fails if a spec imports `test` straight from
  `@playwright/test`.
- A proof spec renders a fixture page with a known violation and shows
  that the fixture fails it.
- Violations found on the first full run are **fixed in the product**,
  not suppressed. If a fix is out of scope, the rule may go on one
  exclusion list (`console/e2e/support/a11y-exclusions.ts`). Each entry
  names the rule, the scope, the reason, an owner and an expiry date. An
  expired entry fails the run, as `ignoreUntil` does in the OSV config.
- Docs: `docs/TESTING.md` says the console browser tiers include the axe
  scan, and HANDOFF and PROGRESS are updated.

## Capabilities

### New Capabilities
None.

### Modified Capabilities
- `console/accessibility` (new capability): every console screen exercised by the browser tiers passes an automated WCAG 2.2 A/AA scan.

## Impact

- **Code:** `console/e2e/support/` (the fixture, the exclusion list, the
  guard), an import change in every `console/e2e/*.spec.ts` and
  `*.rig.spec.ts`, and product fixes in `console/src/` wherever the first
  run finds violations.
- **Dependencies:** one new dev dependency, approved by the owner. It is
  never part of the console bundle.
- **APIs, proto, database:** none.
- **Quality gates:** `make console-e2e`, `make console-integration` and so
  `make console-check` now fail on accessibility violations. `make sca`
  carries the new licence exception.
- **Decisions:** D-103 (new, at task 1.1). D-35 (licence allowlist) and
  D-71 (linter) are applied, not changed.
- **Not in scope:** the `uat` project (`*.uat.spec.ts`), manual
  screen-reader testing, and the WCAG 2.2-only rules (design §5).
