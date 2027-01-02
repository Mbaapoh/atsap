import { expect, test } from "./support/test";
import { rigAvailable, seedTrial, seedUser, signIn, type RigUser } from "./support/rig";

// self-signup-google tasks 3.5 and 3.6 (R) against the real API on the dev
// rig: a platform administrator lists trials, then drives approve and
// extend from the Trials view; a tenant administrator is refused the page.
// The trial is written straight to the database (as a sign-up would leave
// it) and exercised only through the console.

let rig = false;
test.beforeAll(async () => {
  rig = await rigAvailable();
});
test.beforeEach(() => {
  test.skip(!rig, "the dev rig is not running (make tilt-up)");
});

let cleanups: (() => void)[] = [];
test.afterEach(() => {
  for (const c of cleanups.toReversed()) c();
  cleanups = [];
});

function seedTrialCompany(endsInDays = 10): RigUser {
  const owner = seedUser(["Rig Trial"]);
  cleanups.push(owner.cleanup);
  const tenant = owner.tenants[0];
  if (!tenant) throw new Error("seedUser made no tenant");
  cleanups.push(seedTrial(tenant.id, owner.email, endsInDays));
  return owner;
}

test("platform admin lists trials", async ({ page }) => {
  const owner = seedTrialCompany();
  const admin = seedUser(["Rig Platform"], { platformAdmin: true });
  cleanups.push(admin.cleanup);
  await signIn(page, admin.email);
  await page.getByRole("link", { name: "Trials" }).click();
  const row = page.getByRole("row", { name: new RegExp(owner.tenants[0]?.name ?? "") });
  await expect(row.getByText(owner.email)).toBeVisible();
  await expect(row.getByText("Active")).toBeVisible();
  await expect(row.getByText(/^(10|9) days left$/)).toBeVisible();
  await expect(row.getByText("0 of 5")).toBeVisible();
  await expect(row.getByText("Needs approval")).toBeVisible();
});

test("platform admin approves outbound and extends a trial from the Trials view", async ({ page }) => {
  const owner = seedTrialCompany(2);
  const company = owner.tenants[0]?.name ?? "";
  const admin = seedUser(["Rig Platform"], { platformAdmin: true });
  cleanups.push(admin.cleanup);
  await signIn(page, admin.email);
  await page.goto("/trials");
  const row = page.getByRole("row", { name: new RegExp(company) });

  await row.getByRole("button", { name: `Actions for ${company}` }).click();
  await page.getByRole("menuitem", { name: "Approve outbound calls" }).click();
  const approve = page.getByRole("dialog", { name: `Approve outbound calls for ${company}?` });
  await approve.getByRole("button", { name: "Approve outbound calls" }).click();
  await expect(page.getByText(`Outbound calls approved for ${company}.`)).toBeVisible();
  await expect(row.getByText("Approved")).toBeVisible();

  await row.getByRole("button", { name: `Actions for ${company}` }).click();
  await page.getByRole("menuitem", { name: "Extend trial" }).click();
  const extend = page.getByRole("dialog", { name: `Extend the trial of ${company}?` });
  await extend.getByLabel(/Days to add/).fill("7");
  await extend.getByRole("button", { name: "Extend trial" }).click();
  await expect(page.getByText(new RegExp(`^Trial of ${company} now ends`))).toBeVisible();
  await expect(row.getByText(/^(9|8) days left$/)).toBeVisible();
});

test("a tenant administrator is not offered Trials", async ({ page }) => {
  const owner = seedTrialCompany();
  await signIn(page, owner.email);
  await expect(page.getByRole("link", { name: "Trials" })).toHaveCount(0);
  await page.goto("/trials");
  await expect(page.getByText("Only a platform administrator can manage trials.")).toBeVisible();
});
