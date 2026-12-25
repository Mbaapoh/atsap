# Tasks — console accessibility scan (axe, WCAG 2.2 A/AA)

Shift-left cadence (D-93, `docs/TESTING.md` §8). Each task is one commit,
pushed after its gates pass: `qa-engineer` writes the failing test,
`implementer` makes it pass and runs the fast tiers (console vitest, `npm
run lint`, `tsc` in `console/`), `code-reviewer` approves, then the main
session ticks the task, commits and pushes. B and R stay green at every
commit (design, Migration Plan). The test plan is `coverage.md` and the
acceptance map is `acceptance.md`. Tiers: U is unit, C is component
(vitest), B is browser (Playwright `e2e`, mocked transport), R is rig
(Playwright `integration`).

## 0. Test plan

- [x] 0.1 `coverage.md` and `acceptance.md` map every delta-spec
  scenario. Verify: every `#### Scenario` appears in `coverage.md`, and
  `openspec validate console-a11y-scan --strict` passes.

## 1. Slice: the axe scan in every console browser spec

- [x] 1.1 Add the dependency, the licence exception and D-103.
  - `npm install -D -E @axe-core/playwright@4.14.1` in `console/`
    (owner-approved 2026-12-25; released 2026-11-24, more than two weeks
    old). The lockfile resolves `axe-core` within ~4.14.1.
  - `quality/osv-scanner.toml`: `[[PackageOverrides]]` for
    `@axe-core/playwright` and `axe-core`, each with `license.ignore =
    true` and a test-only reason (design §2).
  - D-103 in `docs/DECISIONS.md`: the dependency, the MPL-2.0
    test-only reasoning (the lightningcss precedent, D-35, D-71), the
    WCAG 2.2 A/AA tag set (PRD §14) and the owner's approval.
    Amend the D-36 package table by reference.
  - Verify: `make sca` passes; `npm run build` then `grep -rl axe
    console/dist` finds nothing; `npm audit --omit=dev --audit-level=high`
    is clean.
- [x] 1.2 The shared fixture, wired into both projects, with its proofs.
  - `console/e2e/support/test.ts`: auto fixture, settle, `AxeBuilder`
    with `wcag2a`, `wcag2aa`, `wcag21a`, `wcag21aa`, `wcag22aa`, a readable failure,
    `expectAccessible(page, label)`; `a11y-exclusions.ts` with the
    expiry check (design §3, §4).
  - Every `e2e/*.spec.ts` and `e2e/*.rig.spec.ts` imports `test` and
    `expect` from `./support/test`.
  - Red first. B `e2e/a11y.spec.ts`: a fixture page (`page.setContent`)
    with an unlabelled input fails the scan; the proof asserts the
    failure (rule `label`, selector, help link) through
    `test.fail()`. A clean fixture page passes. U
    `e2e/support/a11y-exclusions.test.ts`: an expired entry throws,
    naming the rule, owner and expiry. U
    `e2e/support/imports.test.ts`: a spec importing `test` from
    `@playwright/test` is named.
  - Discovery run of B and R in full (`make rig-restore` first). Every
    finding goes on the exclusion list as a temporary
    `console-a11y-scan` entry naming its screen and its 1.3x task. Paste
    the finding list into `coverage.md`.
  - Verify: B and R green, with the temporary entries; console vitest
    and lint green.
- [x] 1.3 *(No first-run findings: B 58 and R 39 passed with zero violations at 1.2, so there was nothing to fix and no sub-tasks were needed.)* Fix every first-run finding in `console/src/`, one commit per
  screen or shared primitive, as 1.3a, 1.3b and so on, numbered from
  the 1.2 finding list. Each one deletes its exclusion entries, adds or
  updates the component test for the fixed primitive (an accessible name,
  a label or a role), and leaves B and R green.
  - Verify per sub-task: the B and R specs for that screen are green
    with its entries removed, and console vitest and lint are green.
- [x] 1.4 Change end.
  - No `console-a11y-scan` entry is left in `a11y-exclusions.ts`. Any
    remaining entry is out of scope, with an owner, a reason and an
    expiry, and the owner has accepted it.
  - `make console-check` (lint, component, B, R, UAT, audit, secrets),
    `make quality` (including `sca`) and `make coverage-ratchet`. Record
    the results in `coverage.md`.
  - Docs: `docs/TESTING.md` (the console browser tiers run an axe WCAG
    2.2 A/AA scan per test; where the fixture and exclusions live); the
    HANDOFF next-steps row and the PROGRESS Done row with *Last updated*;
    `make docs`; `openspec validate --specs --strict`.
  - Acceptance (product-owner): spot-check two fixed screens by keyboard
    and screen reader, and give the verdicts in `acceptance.md`.
