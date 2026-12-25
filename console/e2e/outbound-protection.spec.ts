import type { Page } from "@playwright/test";
import { expect, test } from "./support/test";
import { mockSession } from "./support/session";

// console-review-fixes task 3.2 in a real browser, API mocked
// (pbx-core/call-placement: "A cap in units is stored as micros"; "A
// malformed cap is refused in the form"; "A fraud pattern suspends the
// tenant"). Outbound protection lives on /trunks.

const TENANT = "11111111-1111-4111-8111-111111111111";
const REASON = "anomaly: high-volume international calling outside business hours";

// The policy as the server sends it: proto3 JSON, so int64 micros are
// strings and zero values may be absent.
const suspendedPolicy = {
  dailySpendCapMicros: "1000000",
  monthlySpendCapMicros: "20000000",
  blockedPrefixes: ["+1900"],
  anomalyCallThreshold: 20,
  anomalyWindowSeconds: 600,
  businessStartMinute: 480,
  businessEndMinute: 1080,
  suspended: true,
  suspendedAt: "2026-11-04T00:00:00Z",
  suspendedReason: REASON,
};

interface Calls {
  updates: unknown[];
  resumes: unknown[];
}

// mockOutbound answers the /trunks page's reads, and keeps one stored
// policy that UpdateOutboundPolicy and ResumeOutbound change, recording
// each request body exactly as it went over the wire.
async function mockOutbound(page: Page, initial: Record<string, unknown>): Promise<Calls> {
  const calls: Calls = { updates: [], resumes: [] };
  let stored: Record<string, unknown> = { ...initial };
  const empty = { contentType: "application/json", body: "{}" };
  for (const p of ["ListInboundNumbers", "GetEmergencyProfile"]) {
    await page.route(`**/atsapbx.v1.PbxService/${p}`, (r) => r.fulfill(empty));
  }
  await page.route("**/atsapbx.v1.PbxService/GetOutboundPolicy", (r) =>
    r.fulfill({ contentType: "application/json", body: JSON.stringify({ policy: stored }) }),
  );
  await page.route("**/atsapbx.v1.PbxService/UpdateOutboundPolicy", (r) => {
    const body = r.request().postDataJSON() as Record<string, unknown>;
    calls.updates.push(body);
    const { tenantId: _tenant, ...settings } = body;
    stored = { ...stored, anomalyCallThreshold: 0, ...settings };
    return r.fulfill({ contentType: "application/json", body: JSON.stringify({ policy: stored }) });
  });
  await page.route("**/atsapbx.v1.PbxService/ResumeOutbound", (r) => {
    calls.resumes.push(r.request().postDataJSON());
    stored = { ...stored, suspended: false, suspendedAt: undefined, suspendedReason: "" };
    return r.fulfill({ contentType: "application/json", body: JSON.stringify({ policy: stored }) });
  });
  return calls;
}

function section(page: Page) {
  return page.getByRole("region", { name: "Outbound protection" });
}

test("outbound protection: saves caps in units, then resumes a suspension", async ({ page }) => {
  await mockSession(page);
  const calls = await mockOutbound(page, suspendedPolicy);
  await page.goto("/trunks");
  const s = section(page);

  // Stored micros read back as units.
  await expect(s.getByLabel("Daily spend cap")).toHaveValue("1");
  await expect(s.getByLabel("Monthly spend cap")).toHaveValue("20");

  await s.getByLabel("Daily spend cap").fill("5.25");
  await s.getByLabel("Monthly spend cap").fill("120");
  await s.getByLabel("Blocked prefixes").fill("+1900, +239");
  await s.getByLabel("Fraud calls before suspension").fill("5");
  await s.getByLabel("Fraud window (seconds)").fill("300");
  await s.getByLabel("Business hours start (UTC)").fill("22:00");
  await s.getByLabel("Business hours end (UTC)").fill("06:00");
  await s.getByRole("button", { name: "Save outbound protection" }).click();
  await expect(page.getByText("Outbound protection saved.")).toBeVisible();

  // The exact wire form: int64 micros as JSON strings, minutes as numbers.
  expect(calls.updates).toEqual([
    {
      tenantId: TENANT,
      dailySpendCapMicros: "5250000",
      monthlySpendCapMicros: "120000000",
      blockedPrefixes: ["+1900", "+239"],
      anomalyCallThreshold: 5,
      anomalyWindowSeconds: 300,
      businessStartMinute: 1320,
      businessEndMinute: 360,
    },
  ]);
  // After a reload the stored micros are read back and shown in units
  // (the inputs are uncontrolled, so only a fresh render proves it).
  await page.reload();
  await expect(s.getByLabel("Daily spend cap")).toHaveValue("5.25");
  await expect(s.getByLabel("Monthly spend cap")).toHaveValue("120");

  // The saved request carried no suspension field (exact body above);
  // resuming is what lifts the suspension.
  await expect(s.getByText("Outbound calling is suspended")).toBeVisible();
  await s.getByRole("button", { name: "Resume outbound calling" }).click();
  await expect(page.getByText("Outbound calling resumed.")).toBeVisible();
  expect(calls.resumes).toEqual([{ tenantId: TENANT }]);
  await expect(s.getByText("Outbound calling is suspended")).toHaveCount(0);
  await expect(s.getByRole("button", { name: "Resume outbound calling" })).toHaveCount(0);
});

test("outbound protection: a malformed cap shows a field error and nothing is sent", async ({ page }) => {
  await mockSession(page);
  const calls = await mockOutbound(page, { ...suspendedPolicy, suspended: false, suspendedAt: undefined, suspendedReason: "" });
  await page.goto("/trunks");
  const s = section(page);
  const daily = s.getByLabel("Daily spend cap");
  const monthly = s.getByLabel("Monthly spend cap");
  await expect(daily).toHaveValue("1");

  for (const bad of ["-1", "abc"]) {
    await daily.fill(bad);
    await monthly.fill(bad);
    await s.getByRole("button", { name: "Save outbound protection" }).click();
    await expect(daily).toHaveAttribute("aria-invalid", "true");
    await expect(monthly).toHaveAttribute("aria-invalid", "true");
    await expect(s.getByText("Enter 0 or more, like 5.25 (up to 6 decimals); 0 means unlimited.")).toHaveCount(2);
    // The first invalid field takes focus, so the refusal is announced.
    await expect(daily).toBeFocused();
  }

  // A malformed prefix is named.
  await daily.fill("5.25");
  await monthly.fill("0");
  await s.getByLabel("Blocked prefixes").fill("+44, 9a");
  await s.getByRole("button", { name: "Save outbound protection" }).click();
  await expect(s.getByText(/Not a prefix: 9a\./)).toBeVisible();
  await expect(daily).not.toHaveAttribute("aria-invalid", "true");

  expect(calls.updates).toEqual([]);
  await expect(page.getByText("Outbound protection saved.")).toHaveCount(0);
});

test("outbound protection: a suspension is explained and resumed", async ({ page }) => {
  await mockSession(page);
  const calls = await mockOutbound(page, suspendedPolicy);
  await page.goto("/trunks");
  const s = section(page);

  // Why it is suspended, and what still works.
  await expect(s.getByText("Outbound calling is suspended")).toBeVisible();
  await expect(s.getByText(REASON)).toBeVisible();
  await expect(s.getByText(/Emergency numbers still work; calls in progress are unaffected\./)).toBeVisible();

  await s.getByRole("button", { name: "Resume outbound calling" }).click();
  await expect(page.getByText("Outbound calling resumed.")).toBeVisible();
  expect(calls.resumes).toEqual([{ tenantId: TENANT }]);
  expect(calls.updates).toEqual([]);
  await expect(s.getByText("Outbound calling is suspended")).toHaveCount(0);
  await expect(s.getByRole("button", { name: "Resume outbound calling" })).toHaveCount(0);
});
