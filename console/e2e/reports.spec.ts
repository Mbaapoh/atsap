import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import { mockSession } from "./support/session";

// console-review-fixes task 5.1 in a real browser, API mocked
// (reporting/call-records: "Directions read as words"; "An unknown value
// is still visible"; "An export is attributable" — the export is the
// server's CSV, downloaded unchanged).

const record = {
  callId: "c1", direction: "OUTBOUND", sourceNumber: "1001", destNumber: "+442071234567",
  startedAt: "2026-11-04T10:00:00Z", answeredAt: "2026-11-04T10:00:01Z", endedAt: "2026-11-04T10:01:00Z",
  durationSeconds: 59, terminationReason: "caller_no_answer", participants: [],
};

const CSV = "call_id,direction,termination_reason\nc1,OUTBOUND,caller_no_answer\nc2,INBOUND,carrier_said_no\n";

test("reports: an outbound call reads Outbound, and the export downloads", async ({ page }) => {
  await mockSession(page);
  await page.route("**/atsapbx.v1.ReportingService/ListCallRecords", (route) =>
    route.fulfill({
      contentType: "application/json",
      body: JSON.stringify({ records: [
        record,
        { ...record, callId: "c2", direction: "INBOUND", sourceNumber: "+237600000001", destNumber: "1002", terminationReason: "carrier_said_no" },
      ] }),
    }),
  );
  let exported: unknown;
  await page.route("**/atsapbx.v1.ReportingService/ExportCallRecords", (route) => {
    exported = route.request().postDataJSON();
    return route.fulfill({ contentType: "application/json", body: JSON.stringify({ csv: Buffer.from(CSV).toString("base64") }) });
  });

  await page.goto("/reports");
  const table = page.getByRole("table", { name: "Call records of this tenant" });
  const outbound = table.getByRole("row", { name: /\+442071234567/ });
  await expect(outbound).toContainText("Outbound");
  await expect(outbound).toContainText("Caller did not answer");
  await expect(outbound).not.toContainText("OUTBOUND");
  await expect(outbound).not.toContainText("caller_no_answer");

  const inbound = table.getByRole("row", { name: /\+237600000001/ });
  await expect(inbound).toContainText("Inbound");
  const other = inbound.getByTitle("carrier_said_no");
  await expect(other).toHaveText("Other");
  await expect(inbound).not.toContainText("carrier_said_no");

  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Export CSV" }).click();
  const file = await download;
  expect(file.suggestedFilename()).toBe("call-records.csv");
  const path = await file.path();
  expect(readFileSync(path, "utf8")).toBe(CSV);
  expect(exported).toMatchObject({ tenantId: "11111111-1111-4111-8111-111111111111" });
});
