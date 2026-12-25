import type { Page } from "@playwright/test";
import { expect, expectAccessible, test } from "./support/test";

// Proof that the shared axe fixture works (console-a11y-scan): a clean
// page passes, and a page with an unlabelled field fails, with a report
// that names the rule, the element and the guidance link. The pages are
// served on the console's origin through a route, because the fixture
// does not scan about:blank (where page.setContent would leave them).

const FIXTURE_URL = "/__a11y-fixture";

const html = (body: string) =>
  `<!doctype html><html lang="en"><head><title>a11y fixture</title></head><body><main><h1>Fixture</h1>${body}</main></body></html>`;

const unlabelled = html(`<form><input id="callerName" type="text"></form>`);
const clean = html(`<form><label for="callerName">Caller name</label><input id="callerName" type="text"></form>`);

async function show(page: Page, body: string): Promise<void> {
  await page.unrouteAll();
  await page.route(`**${FIXTURE_URL}`, (r) => r.fulfill({ contentType: "text/html", body }));
  await page.goto(FIXTURE_URL);
}

test("a11y: a clean page passes the scan", async ({ page }) => {
  await show(page, clean);
  await expectAccessible(page, "the clean fixture page");
});

test("a11y: the report names the rule, the field and the help link", async ({ page }) => {
  await show(page, unlabelled);
  const err = await expectAccessible(page, "the unlabelled fixture page").then(
    () => null,
    (e: unknown) => e as Error,
  );
  expect(err).not.toBeNull();
  expect(err!.message).toContain("label:");
  expect(err!.message).toContain("#callerName");
  expect(err!.message).toMatch(/https:\/\/dequeuniversity\.com\/rules\/axe\/[\d.]+\/label/);
  // Leave a clean page so the end-of-test scan passes.
  await show(page, clean);
});

test("a11y: an unlabelled field fails the scan", async ({ page }) => {
  // The end-of-test scan must fail this test; test.fail() turns that
  // expected failure green and would turn a silent pass red.
  test.fail();
  await show(page, unlabelled);
});
