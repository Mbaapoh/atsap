import type { Page } from "@playwright/test";
import { expect, test } from "./support/test";
import { WRONG_CREDENTIALS } from "../src/features/auth/copy";
import { mockEmptyTenant, mockLicence } from "./support/session";

// console-review-fixes task 5.3 in a real browser, API mocked
// (identity/authentication: "The start page is restored"; "A non-local
// return path is ignored"; "A refused Google sign-in reads like the
// console"; design decisions 9 and 10). Google itself is never reached:
// the redirect URL BeginGoogleSignIn returns is intercepted and answered
// with Google's redirect back to the console's callback. Live Google is
// docs/uat/google-sign-in.md.

const RETURN_TO_KEY = "atsapbx.google.returnTo";
const GOOGLE = "https://accounts.google.test/o/oauth2/v2/auth";
const TENANT = "11111111-1111-4111-8111-111111111111";

const json = (body: unknown, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });

// signedOutWithGoogle starts the console with no session to restore and
// Google configured. It returns what BeginGoogleSignIn was asked and
// whether the browser went to Google.
async function signedOutWithGoogle(page: Page, consent: string): Promise<{ begun: () => unknown; wentToGoogle: () => boolean }> {
  let begun: unknown;
  let wentToGoogle = false;
  await mockLicence(page);
  await mockEmptyTenant(page);
  await page.route("**/atsapbx.v1.AuthService/RefreshSession", (r) => r.fulfill(json({ code: "unauthenticated", message: "no session" }, 401)));
  await page.route("**/atsapbx.v1.AuthService/GetSignInOptions", (r) => r.fulfill(json({ googleEnabled: true })));
  await page.route("**/atsapbx.v1.AuthService/BeginGoogleSignIn", (r) => {
    begun = r.request().postDataJSON();
    return r.fulfill(json({ redirectUrl: `${GOOGLE}?state=s` }));
  });
  // Google's consent screen, answered at once: back to the callback.
  await page.route(`${GOOGLE}**`, (r) => {
    wentToGoogle = true;
    return r.fulfill({ status: 302, headers: { location: `http://localhost:5173/auth/google?${consent}` } });
  });
  await page.route("**/atsapbx.v1.ReportingService/ListCallRecords", (r) => r.fulfill(json({ records: [] })));
  return { begun: () => begun, wentToGoogle: () => wentToGoogle };
}

async function completeAccepts(page: Page): Promise<void> {
  await page.route("**/atsapbx.v1.AuthService/CompleteGoogleSignIn", (r) =>
    r.fulfill(json({
      access: { token: "e2e-google-token", tenantId: TENANT, principalId: "p", expiresAt: "2030-01-01T00:00:00Z" },
      memberships: [{ tenantId: TENANT, tenantName: "Acme", principalId: "p", roles: ["TENANT_ADMIN"] }],
    })));
}

test("google: the button redirects and the callback signs in and returns to the starting page", async ({ page }) => {
  const google = await signedOutWithGoogle(page, "code=c&state=s");
  await completeAccepts(page);

  await page.goto("/reports");
  await expect(page).toHaveURL(/\/sign-in$/);
  await page.getByRole("button", { name: "Continue with Google" }).click();

  await expect(page).toHaveURL(/\/reports$/);
  expect(google.begun()).toEqual({ returnTo: "/reports" });
  expect(google.wentToGoogle()).toBe(true);
  await expect(page.getByRole("heading", { level: 1, name: "Reports" })).toBeVisible();
  // Read once and deleted.
  expect(await page.evaluate((k) => sessionStorage.getItem(k), RETURN_TO_KEY)).toBeNull();
});

test("google: a cancelled consent screen is explained in sign-in wording", async ({ page }) => {
  const google = await signedOutWithGoogle(page, "error=access_denied&state=s");
  let completed = false;
  await page.route("**/atsapbx.v1.AuthService/CompleteGoogleSignIn", (r) => {
    completed = true;
    return r.fulfill(json({}, 500));
  });

  await page.goto("/sign-in");
  await page.getByRole("button", { name: "Continue with Google" }).click();

  await expect(page).toHaveURL(/\/auth\/google\?error=access_denied/);
  expect(google.wentToGoogle()).toBe(true);
  const alert = page.getByRole("alert");
  await expect(alert).toContainText("Google sign-in was cancelled.");
  await expect(alert).not.toContainText("access_denied");
  expect(completed).toBe(false);
  // The stored start page is read once on this exit too.
  expect(await page.evaluate((k) => sessionStorage.getItem(k), RETURN_TO_KEY)).toBeNull();
  await alert.getByRole("link", { name: "Back to sign in" }).click();
  await expect(page).toHaveURL(/\/sign-in$/);
});

test("google: an unlinked account is refused like a wrong password", async ({ page }) => {
  await signedOutWithGoogle(page, "code=c&state=s");
  await page.route("**/atsapbx.v1.AuthService/CompleteGoogleSignIn", (r) =>
    r.fulfill(json({ code: "unauthenticated", message: "no person is linked to this Google account" }, 401)));

  await page.goto("/sign-in");
  await page.getByRole("button", { name: "Continue with Google" }).click();

  const alert = page.getByRole("alert");
  await expect(alert).toContainText(WRONG_CREDENTIALS);
  await expect(alert).not.toContainText("linked");
  await expect(page).toHaveURL(/\/auth\/google/);
  await alert.getByRole("link", { name: "Back to sign in" }).click();
  await expect(page).toHaveURL(/\/sign-in$/);
});

for (const stored of ["//evil.example", "/\\evil.example", "/\t/evil.example"]) {
  test(`google: a returnTo of ${JSON.stringify(stored)} falls back to /`, async ({ page }) => {
    await signedOutWithGoogle(page, "code=c&state=s");
    await completeAccepts(page);
    // The stored path is tampered with between the redirect and the
    // callback (same tab, same origin).
    await page.addInitScript(([k, v]) => {
      if (location.pathname === "/auth/google") sessionStorage.setItem(k, v);
    }, [RETURN_TO_KEY, stored] as const);

    await page.goto("/auth/google?code=c&state=s");

    await expect(page).toHaveURL("http://localhost:5173/");
    await expect(page.getByRole("heading", { level: 1, name: "Overview" })).toBeVisible();
    expect(await page.evaluate((k) => sessionStorage.getItem(k), RETURN_TO_KEY)).toBeNull();
  });
}
