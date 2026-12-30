import type { Page } from "@playwright/test";
import { expect, test } from "./support/test";
import { FIXTURE_PASSWORD, rigAvailable, seedUser, type RigUser } from "./support/rig";

// self-signup-google task 1.5 against the real API on the dev rig: a
// platform administrator turns sign-up on in Settings → Sign-up and the
// sign-in page offers it. The rig must run the 1.3–1.4 API and have Google
// configured (the D-83 test issuer); the slice-1 gate (1.6) runs this with
// the full sign-up through Google. The setting is turned off again after,
// so other specs on the rig see sign-up off.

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
  await page.getByRole("button", { name: "Continue" }).click();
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
