import { basename } from "node:path";
import AxeBuilder from "@axe-core/playwright";
import { test as base, expect, type Page, type TestInfo } from "@playwright/test";
import { A11Y_EXCLUSIONS, applyExclusions, assertUnexpired, type A11yViolation } from "./a11y-exclusions";

// The console's browser specs (e2e and integration projects) import `test`
// and `expect` from here, never from @playwright/test: the auto fixture
// below runs an axe WCAG 2.2 A/AA scan at the end of every test, on the
// page as the test left it (console-a11y-scan, design §3). The guard is
// e2e/support/imports.test.ts.

export const WCAG_TAGS = ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"];

const MAX_NODES = 5;

// settle waits, bounded, for the network to go quiet and for no element to
// be marked busy, so the scan sees what the user sees.
async function settle(page: Page): Promise<void> {
  await page.waitForLoadState("networkidle", { timeout: 3_000 }).catch(() => undefined);
  await page.waitForFunction(() => !document.querySelector('[aria-busy="true"]'), undefined, { timeout: 3_000 }).catch(() => undefined);
}

export function formatViolations(label: string, violations: A11yViolation[]): string {
  const parts = violations.map((v) => {
    const targets = v.nodes.slice(0, MAX_NODES).map((n) => `      ${n.target.flat(3).map(String).join(" ")}`);
    const more = v.nodes.length > MAX_NODES ? [`      … and ${v.nodes.length - MAX_NODES} more`] : [];
    return [`  [${v.impact ?? "unknown"}] ${v.id}: ${v.help}`, `    ${v.helpUrl}`, "    targets:", ...targets, ...more].join("\n");
  });
  return `Accessibility scan of ${label} found ${violations.length} violation(s) (WCAG 2.2 A/AA):\n${parts.join("\n")}`;
}

// scan runs the shared axe builder and returns the violations left after
// the exclusion list.
async function scan(page: Page, spec: string): Promise<A11yViolation[]> {
  const results = await new AxeBuilder({ page }).withTags(WCAG_TAGS).analyze();
  return applyExclusions(results.violations, A11Y_EXCLUSIONS, spec);
}

function specOf(info: TestInfo): string {
  return basename(info.file);
}

// expectAccessible scans the page now (for a mid-journey state, such as an
// open dialog) and throws a readable error naming each rule, its first
// targets and its guidance link.
export async function expectAccessible(page: Page, label: string): Promise<void> {
  const info = base.info();
  assertUnexpired(A11Y_EXCLUSIONS);
  await settle(page);
  const violations = await scan(page, specOf(info));
  if (violations.length > 0) throw new Error(formatViolations(label, violations));
}

export const test = base.extend<{ axeScan: void }>({
  axeScan: [
    async ({ page }, use, testInfo) => {
      assertUnexpired(A11Y_EXCLUSIONS);
      await use();
      // Only a test that passed so far is scanned: a failure or skip
      // already reports itself. An about:blank page is not a console
      // screen: either nothing was rendered (a rig spec that only used the
      // API) or a spec set synthetic markup with page.setContent.
      if (testInfo.status !== "passed" || page.isClosed() || page.url() === "about:blank") return;
      await expectAccessible(page, `"${testInfo.title}" at ${page.url()}`);
    },
    { auto: true },
  ],
});

export { expect };
