## Context

The console has three Playwright projects (`console/playwright.config.ts`):
`e2e` (B, mocked transport, `e2e/*.spec.ts`), `integration` (R, the real
API on the Tilt rig, `e2e/*.rig.spec.ts`) and `uat`. Every spec imports
`test` and `expect` straight from `@playwright/test`. Helpers live in
`console/e2e/support/` (`session.ts`, `rig.ts`, `exposure.ts`). The
`exposure` specs already scan every rendered page for a forbidden pattern.
The axe scan follows the same idea, but as a fixture, so it reaches every
spec.

Accessibility targets: PRD §14 (keyboard operation, screen-reader labels,
no meaning carried by colour alone, WCAG 2.2 AA) and HLD-19 §7.

## Goals / Non-Goals

**Goals:**
- Every B and R spec runs one axe scan at the end of each test, and fails
  on a violation.
- First-run violations are fixed in `console/src/`.
- An exclusion is rare, named, reasoned, owned and time-boxed.

**Non-Goals:**
- Manual assistive-technology testing. It stays part of the UAT walk.
- The `uat` project. Its journeys revisit screens that B and R already
  scan, and its run needs the phones.
- Component-level axe in Vitest (jsdom cannot compute contrast).
- Replacing the missing JSX accessibility linter (D-71 remains open).

## Decisions

### 1. The delta spec lives in a new `console/accessibility` capability

No existing capability owns console-wide quality; the requirement is about
every screen, not sign-in, so it gets its own capability (see §5).

### 2. Licence: MPL-2.0 as a named, test-only exception

`@axe-core/playwright` and `axe-core` are MPL-2.0. D-35 (as clarified by
D-71) allows only permissive licences, but it governs what **ships**.
These packages run only inside Playwright, in the test browser. Nothing
in the `npm run build` output imports them. MPL-2.0 is file-level
copyleft that applies only when we distribute their files, which we never
do. This is the same reasoning as the lightningcss build-time exception in
`quality/osv-scanner.toml`. Task 1.1 adds two `[[PackageOverrides]]`
entries (`@axe-core/playwright`, `axe-core`), each with
`license.ignore = true` and a reason reading "test-only (Playwright axe
scan), never in the console bundle". It also verifies that no file under
`console/dist/` contains axe code. D-103 records the dependency, the
licence reasoning and the owner's approval (2026-12-25).

Alternative: run axe from a CDN script injected at test time. Rejected:
it adds a network dependency to a hermetic tier, and the licence position
is the same.

### 3. One fixture, enforced

`console/e2e/support/test.ts` exports `test` (extending the Playwright
base with an auto fixture) and re-exports `expect`. The fixture runs after
`use()`, so it scans the page as the test left it: the final state the
test asserted on. Before scanning, it waits for `networkidle` (bounded)
and for no `[aria-busy="true"]` element. It then calls `new
AxeBuilder({ page }).withTags(["wcag2a","wcag2aa","wcag21a","wcag21aa","wcag22aa"])`,
applies the exclusion list (§4), and fails with a readable summary (rule
id, impact, the first selectors, `helpUrl`) when violations remain. It
skips the scan when the test already failed, or when the page is
`about:blank` (rig specs that skip because the rig is down).

A spec that wants extra scans mid-journey (for example with a dialog open)
calls the exported `expectAccessible(page, label)` helper, which runs the
same builder.

The guard is a Vitest test (`console/e2e/support/imports.test.ts`, run by
`npm test`). It reads every `e2e/*.spec.ts` and `*.rig.spec.ts` and fails
if one imports `test` from `@playwright/test`, so a new spec cannot skip
the scan by mistake.

Alternative: a global `afterEach` in each spec. Rejected: it can be
forgotten and is not checked.

### 4. Exclusions: one file, named, expiring

`console/e2e/support/a11y-exclusions.ts` holds an array of
`{ rule, selector?, spec?, reason, owner, expires }`. The fixture fails
the run if any entry's `expires` is past (or not an ISO date), which
mirrors `ignoreUntil` in the OSV config. It starts empty. An entry is
allowed only when the fix needs a change out of this change's scope (for
example a design token decision), and the commit that adds it says why.

As built (corrected during apply), the exclusions are applied after the
scan, by filtering axe's violations (`applyExclusions`), not through
`AxeBuilder.exclude` or `disableRules`. A rule without a selector drops
the whole finding; a rule with one drops only the nodes whose reported
target is that selector. Filtering afterwards keeps the exclusion logic in
our code, beside the expiry check, so an expired entry is detected and
reported by rule, scope and owner rather than silently honoured by
axe. Also, `exclude` would hide the element from every other rule, and
`disableRules` cannot be narrowed to one element.

There is an extra, optional `spec` scope (the spec file's base name): the
entry applies only to tests in that file. Without it, an exclusion needed
for one page (for example a third-party widget on one screen) would hide
the same rule on every page the suite visits.

The guard (§3) also names a spec that takes `test` through an alias, a
default or namespace import of `@playwright/test`, or from any module
other than `support/test` (such as a helper re-exporting Playwright's
`test`). Types, `expect` and `devices` may still come from
`@playwright/test`.

### 5. WCAG 2.2 A/AA, as the PRD requires

PRD §14 and HLD-19 §7 name WCAG 2.2 AA, and requirements win, so the scan
uses the 2.0, 2.1 and 2.2 A/AA tags (`wcag22aa` adds the automated
target-size rule). Decided by the main session on 2026-12-25 under the
owner's approval of the scan; not a new trade-off.

The requirement lives in a new `console/accessibility` capability:
no existing capability owns console-wide quality, and placing it under
identity would mislead.

### 6. Fixing the first-run findings

Task 1.3 runs B and R in full. It groups the findings by screen and fixes
them in `console/src/` (labels, names, contrast tokens, landmarks, heading
order). If a fix changes a shared primitive or a token, that primitive's
component tests are updated in the same commit. Each screen's fixes are one
commit (1.3a, 1.3b, and so on) when there are many.

## Risks / Trade-offs

- [Slower browser tiers] → one scan per test, roughly 100 to 300 ms;
  acceptable for B and R.
- [Flaky scans on animating UI] → the settle step waits for network idle
  and `aria-busy`; the console uses no long transitions.
- [Contrast rules depend on the theme] → the scan runs in the default
  theme only. A dark theme, if added, gets its own pass.
- [Exclusions rot] → the expiry fails the run.
- [MPL-2.0 in the tree] → test-only, named and reasoned (§2). `make sca`
  still fails any other non-allowlisted licence.

## Migration Plan

Every commit keeps B and R green (AGENTS.md). Task 1.2 makes a discovery
run first. Each finding goes on the exclusion list as a temporary entry
with owner `console-a11y-scan`, the reason "first-run finding, fixed in
task 1.3x", and an expiry of the change end. Each 1.3x task fixes one
screen in `console/src/` and deletes that screen's entries. Task 1.4
checks that no `console-a11y-scan` entry remains. So the end state is
fixed, not suppressed, and no commit is red. Rollback: revert the import
change and the dependency.

## Open Questions


