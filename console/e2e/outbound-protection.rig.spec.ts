import { expect, test } from "@playwright/test";
import { FIXTURE_PASSWORD, rigAvailable, seedUser, signIn, type RigUser } from "./support/rig";

// console-review-fixes task 3.2 against the real API on the dev rig
// (pbx-core/call-placement: "A cap in units is stored as micros";
// "Server-valid settings are accepted"). The policy row belongs to the
// throwaway tenant and goes with it (ON DELETE CASCADE).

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

test("outbound protection: a cap saved in units reads back the same after reload", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;

  await signIn(page, user.email);
  await page.goto("/trunks");
  const s = page.getByRole("region", { name: "Outbound protection" });
  const daily = s.getByLabel("Daily spend cap");
  const threshold = s.getByLabel("Fraud calls before suspension");
  const start = s.getByLabel("Business hours start (UTC)");
  const end = s.getByLabel("Business hours end (UTC)");
  // The defaults first, so the reload below proves a change.
  await expect(threshold).toHaveValue("20");

  await daily.fill("5.25");
  await threshold.fill("0");
  await start.fill("22:00");
  await end.fill("06:00");
  await s.getByRole("button", { name: "Save outbound protection" }).click();
  await expect(page.getByText("Outbound protection saved.")).toBeVisible();

  await page.reload();
  await expect(daily).toHaveValue("5.25");
  await expect(threshold).toHaveValue("0");
  await expect(start).toHaveValue("22:00");
  await expect(end).toHaveValue("06:00");

  // What the server stored, read through the public API: micros as an
  // int64 JSON string; proto3 JSON omits a zero threshold.
  const signedIn = await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: user.email, password: FIXTURE_PASSWORD } });
  const token = ((await signedIn.json()) as { access: { token: string } }).access.token;
  const res = await request.post("/atsapbx.v1.PbxService/GetOutboundPolicy", { data: { tenantId }, headers: { Authorization: `Bearer ${token}` } });
  expect(res.status()).toBe(200);
  const policy = ((await res.json()) as { policy: Record<string, unknown> }).policy;
  expect(policy.dailySpendCapMicros).toBe("5250000");
  expect(policy.anomalyCallThreshold ?? 0).toBe(0);
  expect(policy.businessStartMinute).toBe(1320);
  expect(policy.businessEndMinute).toBe(360);
});
