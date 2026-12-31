import type { Page } from "@playwright/test";
import { expect, test } from "./support/test";
import { mockEmptyTenant, mockLicence } from "./support/session";

// self-signup-google task 1.5 in a real browser, API mocked
// (identity/self-signup: "A new person signs up"; "A linked person who
// signs up is signed in"). Google itself is never reached: the redirect
// URL BeginGoogleSignUp returns is intercepted and answered with Google's
// redirect back to the console's callback.

const GOOGLE = "https://accounts.google.test/o/oauth2/v2/auth";
const NEW_TENANT = "33333333-3333-4333-8333-333333333333";
const OLD_TENANT = "11111111-1111-4111-8111-111111111111";

const json = (body: unknown, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });

// signUpOn starts the console signed out with sign-up offered. It
// returns what BeginGoogleSignUp was asked.
async function signUpOn(page: Page, complete: unknown): Promise<{ begun: () => unknown }> {
  let begun: unknown;
  await mockLicence(page);
  await mockEmptyTenant(page);
  await page.route("**/atsapbx.v1.AuthService/RefreshSession", (r) => r.fulfill(json({ code: "unauthenticated", message: "no session" }, 401)));
  await page.route("**/atsapbx.v1.AuthService/GetSignInOptions", (r) =>
    r.fulfill(json({ googleEnabled: true, signupEnabled: true, signupTermsUrl: "https://example.cm/terms", signupTermsVersion: "2026-12" })));
  await page.route("**/atsapbx.v1.AuthService/BeginGoogleSignUp", (r) => {
    begun = r.request().postDataJSON();
    return r.fulfill(json({ redirectUrl: `${GOOGLE}?state=s` }));
  });
  await page.route(`${GOOGLE}**`, (r) => r.fulfill({ status: 302, headers: { location: "http://localhost:5173/auth/google?code=c&state=s" } }));
  await page.route("**/atsapbx.v1.AuthService/CompleteGoogleSignIn", (r) => r.fulfill(json(complete)));
  await page.route("**/atsapbx.v1.ReportingService/ListCallRecords", (r) => r.fulfill(json({ records: [] })));
  return { begun: () => begun };
}

async function signUpThroughThePage(page: Page): Promise<void> {
  await page.goto("/sign-in");
  await page.getByRole("link", { name: "Sign up with Google" }).click();
  await expect(page).toHaveURL(/\/signup$/);
  await page.getByLabel("Company name").fill("Acme Dental");
  const submit = page.getByRole("button", { name: "Sign up with Google" });
  await expect(submit).toBeDisabled();
  await page.getByRole("checkbox").check();
  await submit.click();
}

test("signup: sign-up opens the console with the trial banner", async ({ page }) => {
  const endsAt = new Date(Date.now() + 14 * 86_400_000).toISOString();
  const google = await signUpOn(page, {
    access: { token: "e2e-signup-token", tenantId: NEW_TENANT, principalId: "p", expiresAt: "2030-01-01T00:00:00Z" },
    memberships: [{
      tenantId: NEW_TENANT, tenantName: "Acme Dental", principalId: "p", roles: ["TENANT_ADMIN"],
      trial: true, trialEndsAt: endsAt, trialState: "TRIAL_STATE_ACTIVE",
    }],
    signupOutcome: "SIGN_UP_OUTCOME_TENANT_CREATED",
  });

  await signUpThroughThePage(page);

  await expect(page).toHaveURL(/localhost:5173\/$/);
  expect(google.begun()).toEqual({ companyName: "Acme Dental", termsVersion: "2026-12", returnTo: "/" });
  await expect(page.getByText("Trial: 14 days left")).toBeVisible();
  await expect(page.getByText("Acme Dental").first()).toBeVisible();
  // The sign-up mark is read once and deleted.
  expect(await page.evaluate(() => sessionStorage.getItem("atsapbx.google.signUp"))).toBeNull();
});

test("signup: existing account is signed in with the notice", async ({ page }) => {
  await signUpOn(page, {
    access: { token: "e2e-signup-token", tenantId: OLD_TENANT, principalId: "p", expiresAt: "2030-01-01T00:00:00Z" },
    memberships: [{ tenantId: OLD_TENANT, tenantName: "Acme", principalId: "p", roles: ["TENANT_ADMIN"] }],
    signupOutcome: "SIGN_UP_OUTCOME_EXISTING_ACCOUNT_SIGNED_IN",
  });

  await signUpThroughThePage(page);

  await expect(page.getByText("You already have an account, so we signed you in")).toBeVisible();
  await expect(page.getByText(/Trial:/)).toHaveCount(0);
});

test("signup: an unapproved trial sees why outbound and trunks are closed (2.5)", async ({ page }) => {
  const endsAt = new Date(Date.now() + 14 * 86_400_000).toISOString();
  await signUpOn(page, {
    access: { token: "e2e-signup-token", tenantId: NEW_TENANT, principalId: "p", expiresAt: "2030-01-01T00:00:00Z" },
    memberships: [{
      tenantId: NEW_TENANT, tenantName: "Acme Dental", principalId: "p", roles: ["TENANT_ADMIN"],
      trial: true, trialEndsAt: endsAt, trialState: "TRIAL_STATE_ACTIVE", trialOutboundApproved: false,
    }],
    signupOutcome: "SIGN_UP_OUTCOME_TENANT_CREATED",
  });

  await signUpThroughThePage(page);

  await expect(page.getByText("Trial: 14 days left")).toBeVisible();
  await expect(page.getByText("Outbound calls need approval", { exact: true })).toBeVisible();

  await page.getByRole("link", { name: "Trunks & routes" }).first().click();
  await expect(page.getByRole("heading", { name: "Trunks", exact: true })).toBeVisible();
  await expect(page.getByText(/Carrier trunks need approval during your trial/)).toBeVisible();
  await expect(page.getByRole("button", { name: "Add trunk" })).toHaveCount(0);
});
