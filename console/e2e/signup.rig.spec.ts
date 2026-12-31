import type { Page } from "@playwright/test";
import { expect, test } from "./support/test";
import { FIXTURE_PASSWORD, forgetSignedUp, rigAvailable, seedUser, type RigUser } from "./support/rig";

// self-signup-google tasks 1.5 and 1.6 against the real API on the dev
// rig: a platform administrator turns sign-up on in Settings → Sign-up and
// the sign-in page offers it; a visitor signs up through the rig's local
// OIDC issuer (D-83, api/cmd/oidc-test-issuer, which signs the identity
// named by test_sub/test_email on its authorization URL) and lands in the
// new company with the trial banner. The setting is turned off again
// after, so other specs on the rig see sign-up off.

let rig = false;
test.beforeAll(async () => {
  rig = await rigAvailable();
});
test.beforeEach(() => {
  test.skip(!rig, "the dev rig is not running (make tilt-up)");
});

let user: RigUser | undefined;
test.afterEach(() => {
  user?.cleanup();
  user = undefined;
});

async function signIn(page: Page, email: string) {
  await page.goto("/sign-in");
  await page.getByLabel("Email").fill(email);
  await page.getByRole("button", { name: "Continue", exact: true }).click();
  await page.getByLabel("Password", { exact: true }).fill(FIXTURE_PASSWORD);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Overview" })).toBeVisible();
}

async function setSignUp(page: Page, on: boolean) {
  await page.getByRole("link", { name: "Sign-up settings" }).click();
  const box = page.getByRole("checkbox", { name: /Offer "Sign up with/ });
  await box.setChecked(on);
  if (on) {
    await page.getByLabel("Terms of service URL").fill("https://example.test/terms");
    await page.getByLabel("Terms version").fill("rig-1");
  }
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Sign-up settings saved.")).toBeVisible();
}

test("platform admin turns sign-up on and the sign-in page offers it", async ({ page, browser }) => {
  user = seedUser(["Rig Platform"], { platformAdmin: true });
  await signIn(page, user.email);
  await setSignUp(page, true);
  try {
    const visitor = await browser.newPage();
    await visitor.goto("/sign-in");
    await expect(visitor.getByRole("link", { name: "Sign up with Google" })).toBeVisible();
    await visitor.close();
  } finally {
    await setSignUp(page, false);
  }
});

test("a tenant administrator is not offered Settings → Sign-up", async ({ page }) => {
  user = seedUser(["Rig Tenant"]);
  await signIn(page, user.email);
  await expect(page.getByRole("link", { name: "Sign-up settings" })).toHaveCount(0);
  await page.goto("/settings/signup");
  await expect(page.getByText("Only a platform administrator can manage sign-up.")).toBeVisible();
});

test("trial banner shows days left", async ({ page, browser }) => {
  user = seedUser(["Rig Platform"], { platformAdmin: true });
  await signIn(page, user.email);
  await setSignUp(page, true);
  const tag = Date.now().toString(36);
  const company = `Rig Signup ${tag}`;
  const email = `rig-signup-${tag}@example.test`;
  try {
    const visitor = await browser.newPage();
    // Name the person the local issuer signs, on the way to its consent.
    await visitor.route("http://localhost:9099/authorize**", (route) => {
      const url = new URL(route.request().url());
      url.searchParams.set("test_sub", `rig-sub-${tag}`);
      url.searchParams.set("test_email", email);
      return route.continue({ url: url.toString() });
    });
    await visitor.goto("/sign-in");
    await visitor.getByRole("link", { name: "Sign up with Google" }).click();
    await visitor.getByLabel("Company name").fill(company);
    await visitor.getByRole("checkbox").check();
    await visitor.getByRole("button", { name: "Sign up with Google" }).click();
    // A refusal on the callback page says why; report it instead of a
    // bare "banner not found".
    const banner = visitor.getByText(/^Trial: \d+ days? left/);
    const refusal = visitor.getByRole("alert");
    await expect(banner.or(refusal).first()).toBeVisible({ timeout: 15_000 });
    expect(await refusal.allInnerTexts(), "the callback refused the sign-up").toEqual([]);
    await expect(banner).toBeVisible();
    await expect(visitor.getByText(company).first()).toBeVisible();
    // A new trial starts unapproved (2.5): the banner says so, and Trunks
    // says why it offers no Add trunk.
    await expect(visitor.getByText("Outbound calls need approval", { exact: true })).toBeVisible();
    await visitor.getByRole("link", { name: "Trunks & routes" }).first().click();
    await expect(visitor.getByText(/Carrier trunks need approval during your trial/)).toBeVisible();
    await expect(visitor.getByRole("button", { name: "Add trunk" })).toHaveCount(0);
    await visitor.close();
  } finally {
    await setSignUp(page, false);
    forgetSignedUp(company, email);
  }
});
