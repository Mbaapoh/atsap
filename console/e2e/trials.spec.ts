import type { Page } from "@playwright/test";
import { SignUpRefusalReason, SignUpRefusalSchema } from "../src/api/gen/atsapbx/v1/auth_pb";
import { errorDetail } from "../src/api/testing";
import { expect, expectAccessible, test } from "./support/test";
import { mockLicence, mockEmptyTenant, mockSession } from "./support/session";

// self-signup-google task 3.5 in a real browser, API mocked
// (identity/trial-tenants "The Trials view lists every trial", "Extending
// a trial", "Signing in to an ended trial explains itself"), with axe on
// the list, an open confirmation and the "Your trial has ended" page.

const json = (body: unknown, status = 200) => ({ status, contentType: "application/json", body: JSON.stringify(body) });
const DAY = 86_400_000;
const iso = (days: number) => new Date(Date.now() + days * DAY).toISOString();
const ACME = "10000000-0000-4000-8000-000000000001";

// Fixed before the page opens, so the page counts just under 10 days.
const ACME_END = iso(10);

function trials(approved: boolean, acmeEnd = ACME_END) {
  return {
    trials: [
      {
        tenantId: ACME, tenantName: "Acme Dental", state: "TRIAL_STATE_ACTIVE", startedAt: iso(-4), endsAt: acmeEnd,
        maxExtensions: 5, maxConcurrentCalls: 2, extensionsUsed: 3, adminEmail: "owner@acme.example", etag: approved ? "2" : "1",
        ...(approved ? { outboundApprovedAt: iso(0) } : {}),
      },
      {
        tenantId: "10000000-0000-4000-8000-000000000003", tenantName: "Old Garage", state: "TRIAL_STATE_PURGE_DUE",
        startedAt: iso(-60), endsAt: iso(-46), expiredAt: iso(-46), purgeDueAt: iso(-16), maxExtensions: 5, maxConcurrentCalls: 2,
        extensionsUsed: 1, adminEmail: "boss@garage.example", etag: "3",
      },
    ],
    purgeDueCount: 1,
  };
}

async function platformAdmin(page: Page): Promise<{ approvals: () => unknown[] }> {
  await mockSession(page, ["PLATFORM_ADMIN"]);
  let approved = false;
  const approvals: unknown[] = [];
  await page.route("**/atsapbx.v1.IdentityService/ListTrials", (r) => r.fulfill(json(trials(approved))));
  await page.route("**/atsapbx.v1.IdentityService/ApproveTrialOutbound", (r) => {
    approvals.push(r.request().postDataJSON());
    approved = true;
    return r.fulfill(json({ trial: trials(true).trials[0], etag: "2" }));
  });
  return { approvals: () => approvals };
}

test("trials: a platform administrator sees every trial and the purge-due count", async ({ page }) => {
  await platformAdmin(page);
  await page.goto("/trials");
  await expect(page.getByRole("heading", { name: "Trials", level: 1 })).toBeVisible();
  const acme = page.getByRole("row", { name: /Acme Dental/ });
  await expect(acme.getByText("10 days left")).toBeVisible();
  await expect(acme.getByText("3 of 5")).toBeVisible();
  await expect(acme.getByText("Needs approval")).toBeVisible();
  await expect(page.getByRole("row", { name: /Old Garage/ }).getByText("Purge due")).toBeVisible();
  await expect(page.getByText(/^1 trial is due for purge/)).toBeVisible();
});

test("trials: approving outbound calls asks first, then shows the approval", async ({ page }) => {
  const api = await platformAdmin(page);
  await page.goto("/trials");
  await page.getByRole("button", { name: "Actions for Acme Dental" }).click();
  await page.getByRole("menuitem", { name: "Approve outbound calls" }).click();
  const dialog = page.getByRole("dialog", { name: "Approve outbound calls for Acme Dental?" });
  await expect(dialog).toBeVisible();
  await expectAccessible(page, "the approve confirmation");
  await dialog.getByRole("button", { name: "Approve outbound calls" }).click();
  await expect(page.getByText("Outbound calls approved for Acme Dental.")).toBeVisible();
  await expect(page.getByRole("row", { name: /Acme Dental/ }).getByText("Approved")).toBeVisible();
  expect(api.approvals()).toEqual([{ tenantId: ACME, etag: "1" }]);
});

test("trials: a tenant administrator has no Trials entry and is told the page is not theirs", async ({ page }) => {
  await mockSession(page, ["TENANT_ADMIN"]);
  await page.goto("/trials");
  await expect(page.getByText("Only a platform administrator can manage trials.")).toBeVisible();
  await expect(page.getByRole("link", { name: "Trials" })).toHaveCount(0);
});

test("trials: signing in to an ended trial opens 'Your trial has ended' with the contact", async ({ page }) => {
  await mockLicence(page);
  await mockEmptyTenant(page);
  const ended = json({
    code: "failed_precondition",
    message: "Your trial has ended",
    details: [errorDetail(SignUpRefusalSchema, { reason: SignUpRefusalReason.TRIAL_ENDED, operatorContact: "sales@operator.example" })],
  }, 400);
  await page.route("**/atsapbx.v1.AuthService/RefreshSession", (r) => r.fulfill(json({ code: "unauthenticated", message: "no session" }, 401)));
  await page.route("**/atsapbx.v1.AuthService/GetSignInOptions", (r) => r.fulfill(json({ googleEnabled: false })));
  await page.route("**/atsapbx.v1.AuthService/DiscoverSignIn", (r) => r.fulfill(json({ method: "SIGN_IN_METHOD_PASSWORD" })));
  await page.route("**/atsapbx.v1.AuthService/SignIn", (r) => r.fulfill(ended));
  await page.goto("/sign-in");
  await page.getByLabel("Email").fill("owner@acme.example");
  await page.getByRole("button", { name: "Continue" }).click();
  await page.getByRole("textbox", { name: "Password" }).fill("correct horse battery");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { name: "Your trial has ended" })).toBeVisible();
  await expect(page.getByRole("link", { name: "sales@operator.example" })).toHaveAttribute("href", "mailto:sales@operator.example");
});
