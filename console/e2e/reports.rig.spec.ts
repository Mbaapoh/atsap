import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import { FIXTURE_PASSWORD, rigAvailable, seedCalls, seedUser, signIn, type RigUser } from "./support/rig";

// console-review-fixes task 5.1 against the real API on the dev rig
// (reporting/call-records: "A terminated call is reported with its
// people"; "An in-flight call is not a record"; "Directions read as
// words"; "An export is attributable"). Calls are seeded as the
// telephony core stores them.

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

test("reports: seeded calls filter by date, read as words, and export a CSV", async ({ page, request }) => {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  seedCalls(tenantId, [
    { direction: "OUTBOUND", state: "Terminated", from: "1001", to: "+442071234567", startedAt: "2026-10-06T10:00:00Z", answeredAt: "2026-10-06T10:00:02Z", endedAt: "2026-10-06T10:01:02Z", reason: "normal clearing" },
    { direction: "INBOUND", state: "Terminated", from: "+237600000001", to: "1002", startedAt: "2026-10-05T09:00:00Z", endedAt: "2026-10-05T09:00:30Z", reason: "caller_no_answer" },
    { direction: "INTERNAL", state: "Terminated", from: "1003", to: "1004", startedAt: "2026-10-07T08:00:00Z", answeredAt: "2026-10-07T08:00:01Z", endedAt: "2026-10-07T08:00:11Z", reason: "carrier_said_no" },
    { direction: "INBOUND", state: "Terminated", from: "+237600000009", to: "1002", startedAt: "2026-09-20T08:00:00Z", endedAt: "2026-09-20T08:00:30Z", reason: "normal clearing" },
    // In flight: answered, never ended. Not a record.
    { direction: "INBOUND", state: "Answered", from: "+237600000077", to: "1001", startedAt: "2026-10-06T11:00:00Z", answeredAt: "2026-10-06T11:00:03Z" },
  ]);

  await signIn(page, user.email);
  await page.goto("/reports");
  const table = page.getByRole("table", { name: "Call records of this tenant" });
  // header + four terminated calls; the in-flight call is absent.
  await expect(table.getByRole("row")).toHaveCount(5);
  await expect(table).not.toContainText("+237600000077");

  const form = page.getByRole("form", { name: "Report filters" });
  await form.getByLabel("From").fill("2026-10-01");
  await form.getByLabel("To").fill("2026-10-31");
  await form.getByRole("button", { name: "Apply filters" }).click();
  await expect(table.getByRole("row")).toHaveCount(4);
  await expect(table).not.toContainText("+237600000009");
  await expect(table).not.toContainText("+237600000077");

  const outbound = table.getByRole("row", { name: /\+442071234567/ });
  await expect(outbound).toContainText("Outbound");
  await expect(outbound).toContainText("Hung up");
  const inbound = table.getByRole("row", { name: /\+237600000001/ });
  await expect(inbound).toContainText("Inbound");
  await expect(inbound).toContainText("Caller did not answer");
  const internal = table.getByRole("row", { name: /1003/ });
  await expect(internal).toContainText("Internal");
  await expect(internal.getByTitle("carrier_said_no")).toHaveText("Other");
  const words = (await table.textContent()) ?? "";
  expect(words).not.toMatch(/\bOUTBOUND\b|\bINBOUND\b|\bINTERNAL\b|caller_no_answer|normal clearing/);

  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Export CSV" }).click();
  const file = await download;
  expect(file.suggestedFilename()).toBe("call-records.csv");
  const csv = readFileSync(await file.path(), "utf8");
  const lines = csv.trim().split("\n");
  expect(lines[0]).toMatch(/^call_id,direction,source_number,dest_number,/);
  expect(lines).toHaveLength(4); // header + the three October records
  expect(csv).toContain(",OUTBOUND,1001,+442071234567,");
  expect(csv).toContain(",INBOUND,+237600000001,1002,");
  expect(csv).toContain(",caller_no_answer,");
  expect(csv).toContain(",normal clearing,");
  expect(csv).toContain(",INTERNAL,1003,1004,");
  expect(csv).not.toContain("+237600000009");
  expect(csv).not.toContain("+237600000077");

  // The export is audited, naming the person who ran it.
  const signedIn = await request.post("/atsapbx.v1.AuthService/SignIn", { data: { email: user.email, password: FIXTURE_PASSWORD } });
  const { access } = (await signedIn.json()) as { access: { token: string; principalId: string } };
  const audit = await request.post("/atsapbx.v1.IdentityService/ListAudit", {
    data: { tenantId, limit: 50 },
    headers: { Authorization: `Bearer ${access.token}` },
  });
  expect(audit.status()).toBe(200);
  const { records } = (await audit.json()) as { records?: { action: string; actorId: string; resourceType: string; afterStateJson?: string }[] };
  const exportEntry = (records ?? []).find((r) => r.action === "report.export");
  expect(exportEntry).toMatchObject({ actorId: access.principalId, resourceType: "call_records" });
  expect(JSON.parse(exportEntry?.afterStateJson ?? "{}")).toMatchObject({ count: 3 });
});
