import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { create, toBinary } from "@bufbuild/protobuf";
import { base64Encode } from "@bufbuild/protobuf/wire";
import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
import { ScheduleInUseSchema } from "../../api/gen/atsapbx/v1/pbx_pb";
import { routes } from "../../app/routes";
import { server } from "../../test/msw";
import { renderApp, tenantA } from "../../test/session";

// pbx-ivr-flow-graph task 2.4: the tenant time zone setting and the
// Schedules screen with its override (coverage.md, Requirement "A DID can
// route through a time-based flow" and "Schedules can be overridden by
// hand"). Every call goes through the generated clients to MSW.

const PBX = "http://localhost:3000/atsapbx.v1.PbxService/";
const IDENTITY = "http://localhost:3000/atsapbx.v1.IdentityService/";

// The wire form of a schedule (proto3 JSON: enums by name, zero ints
// omitted, so a Sunday range has no weekday field).
interface ScheduleWire {
  scheduleId: string;
  name: string;
  timeZone: string;
  ranges: { weekday?: number; startMinute?: number; endMinute?: number }[];
  override: string;
  overrideUntil?: string;
}

const weekdays = [1, 2, 3, 4, 5].map((weekday) => ({ weekday, startMinute: 480, endMinute: 1020 }));

const officeHours: ScheduleWire = {
  scheduleId: "s1",
  name: "Office hours",
  timeZone: "Africa/Douala",
  ranges: weekdays,
  override: "SCHEDULE_OVERRIDE_NONE",
};

describe("schedules", () => {
  // Scenario: "The time zone decides the local time". The administrator
  // sets the tenant zone; a new schedule takes it by default, and the
  // schedule's hours are shown as stored, in its own zone, never converted
  // into the browser's.
  it("sets the tenant time zone and shows schedule times in it", async () => {
    let tenantZone = "UTC";
    let setZone: unknown;
    let created: unknown;
    const schedules: ScheduleWire[] = [];
    server.use(
      http.post(IDENTITY + "GetTenantTimeZone", () => HttpResponse.json({ timeZone: tenantZone })),
      http.post(IDENTITY + "SetTenantTimeZone", async ({ request }) => {
        setZone = await request.json();
        tenantZone = (setZone as { timeZone: string }).timeZone;
        return HttpResponse.json({ timeZone: tenantZone });
      }),
      http.post(PBX + "ListSchedules", () => HttpResponse.json({ schedules })),
      http.post(PBX + "CreateSchedule", async ({ request }) => {
        created = await request.json();
        const body = created as { name: string; timeZone: string; ranges: ScheduleWire["ranges"] };
        const schedule = { scheduleId: "s1", name: body.name, timeZone: body.timeZone, ranges: body.ranges, override: "SCHEDULE_OVERRIDE_NONE" };
        schedules.push(schedule);
        return HttpResponse.json({ schedule });
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/schedules");
    expect(await screen.findByRole("heading", { level: 1, name: "Schedules" })).toBeInTheDocument();

    // The tenant zone: read, changed, saved, and shown as the server answered.
    const zone = screen.getByLabelText("Tenant time zone");
    await waitFor(() => expect(zone).toHaveValue("UTC"));
    await user.selectOptions(zone, "Africa/Douala");
    await user.click(screen.getByRole("button", { name: "Save time zone" }));
    await waitFor(() => expect(setZone).toEqual({ tenantId: tenantA.tenantId, timeZone: "Africa/Douala" }));
    await waitFor(() => expect(screen.getByLabelText("Tenant time zone")).toHaveValue("Africa/Douala"));

    // A new schedule defaults to the tenant zone; one range on the chosen days.
    expect(await screen.findByText("No schedules yet.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Add schedule" }));
    const dialog = within(screen.getByRole("dialog", { name: "Add a schedule" }));
    expect(dialog.getByLabelText("Time zone")).toHaveValue("Africa/Douala");
    await user.type(dialog.getByLabelText("Name"), "Office hours");
    for (const day of ["Monday", "Tuesday", "Wednesday", "Thursday", "Friday"]) {
      await user.click(dialog.getByRole("checkbox", { name: day }));
    }
    expect(dialog.getByRole("checkbox", { name: "Saturday" })).not.toBeChecked();
    expect(dialog.getByRole("checkbox", { name: "Sunday" })).not.toBeChecked();
    await user.clear(dialog.getByLabelText("Open from"));
    await user.type(dialog.getByLabelText("Open from"), "08:00");
    await user.clear(dialog.getByLabelText("Open until"));
    await user.type(dialog.getByLabelText("Open until"), "17:00");
    await user.click(dialog.getByRole("button", { name: "Create schedule" }));
    await waitFor(() =>
      expect(created).toEqual({ tenantId: tenantA.tenantId, name: "Office hours", timeZone: "Africa/Douala", ranges: weekdays }),
    );
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Add a schedule" })).not.toBeInTheDocument());

    // The row shows the hours in the schedule's zone, as stored (08:00 local).
    const table = within(await screen.findByRole("table", { name: "Schedules of this tenant" }));
    const row = await table.findByRole("row", { name: /Office hours/ });
    expect(row).toHaveTextContent("Africa/Douala");
    expect(row).toHaveTextContent("Mon");
    expect(row).toHaveTextContent("Fri");
    expect(row).toHaveTextContent("08:00–17:00");
    expect(row).not.toHaveTextContent("Sat");
    expect(row).toHaveTextContent("Following the schedule");
  });

  // Scenario: "Closed until the next transition". The administrator
  // forces the schedule closed until its next opening; the row shows the
  // state the server returned and when it ends, in the schedule's zone
  // (07:00 UTC on 28 Dec is 08:00 in Douala), never the browser's.
  it("sets closed until next and shows when it ends", async () => {
    let schedule: ScheduleWire = { ...officeHours };
    let sent: unknown;
    server.use(
      http.post(IDENTITY + "GetTenantTimeZone", () => HttpResponse.json({ timeZone: "Africa/Douala" })),
      http.post(PBX + "ListSchedules", () => HttpResponse.json({ schedules: [schedule] })),
      http.post(PBX + "SetScheduleOverride", async ({ request }) => {
        sent = await request.json();
        schedule = { ...schedule, override: "SCHEDULE_OVERRIDE_CLOSED_UNTIL_NEXT", overrideUntil: "2026-12-28T07:00:00Z" };
        return HttpResponse.json({ schedule });
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/schedules");
    const table = within(await screen.findByRole("table", { name: "Schedules of this tenant" }));
    const row = await table.findByRole("row", { name: /Office hours/ });
    expect(row).toHaveTextContent("Following the schedule");

    await user.click(within(row).getByRole("button", { name: "Override…" }));
    const dialog = within(screen.getByRole("dialog", { name: "Override Office hours" }));
    const choices = within(dialog.getByRole("radiogroup", { name: "Override" }));
    for (const label of ["Follow the schedule", "Open", "Closed", "Open until the next closing", "Closed until the next opening"]) {
      expect(choices.getByRole("radio", { name: label })).toBeInTheDocument();
    }
    expect(choices.getByRole("radio", { name: "Follow the schedule" })).toBeChecked();
    await user.click(choices.getByRole("radio", { name: "Closed until the next opening" }));
    await user.click(dialog.getByRole("button", { name: "Set override" }));
    await waitFor(() =>
      expect(sent).toEqual({ tenantId: tenantA.tenantId, scheduleId: "s1", override: "SCHEDULE_OVERRIDE_CLOSED_UNTIL_NEXT" }),
    );
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Override Office hours" })).not.toBeInTheDocument());

    const updated = await table.findByRole("row", { name: /Office hours/ });
    await waitFor(() => expect(updated).toHaveTextContent(/Closed until/));
    expect(updated).toHaveTextContent(/28/);
    expect(updated).toHaveTextContent(/\b0?8:00\b/);
    expect(updated).not.toHaveTextContent(/\b0?7:00\b/);
    expect(updated).not.toHaveTextContent("Following the schedule");
  });

  // Scenario: "Closed until the next transition", AC-10.9: a refused
  // override is said inside the open dialog, the choice is kept, and the
  // row still shows the schedule's real state.
  it("a refused override is shown in the dialog and the schedule is unchanged", async () => {
    server.use(
      http.post(IDENTITY + "GetTenantTimeZone", () => HttpResponse.json({ timeZone: "Africa/Douala" })),
      http.post(PBX + "ListSchedules", () => HttpResponse.json({ schedules: [officeHours] })),
      http.post(PBX + "SetScheduleOverride", () => HttpResponse.json({ code: "invalid_argument", message: "pq: bad override" }, { status: 400 })),
    );
    const user = userEvent.setup();
    renderApp(routes, "/schedules");
    const row = await screen.findByRole("row", { name: /Office hours/ });
    await user.click(within(row).getByRole("button", { name: "Override…" }));
    const dialog = within(screen.getByRole("dialog", { name: "Override Office hours" }));
    await user.click(dialog.getByRole("radio", { name: "Closed until the next opening" }));
    await user.click(dialog.getByRole("button", { name: "Set override" }));

    const alert = await dialog.findByRole("alert");
    expect(alert).toHaveTextContent("Some details are not valid. Check them and try again.");
    await waitFor(() => expect(alert).toHaveFocus());
    expect(dialog.getByRole("radio", { name: "Closed until the next opening" })).toBeChecked();
    expect(document.body.textContent).not.toMatch(/pq:/);
    await user.click(dialog.getByRole("button", { name: "Cancel" }));
    expect(screen.getByRole("row", { name: /Office hours/ })).toHaveTextContent("Following the schedule");
  });
});

// inUse is the server's FAILED_PRECONDITION refusal of a schedule delete,
// with a ScheduleInUse detail naming flows (or none when null).
function inUse(flowNames: string[] | null) {
  const details =
    flowNames === null
      ? []
      : [{ type: "atsapbx.v1.ScheduleInUse", value: base64Encode(toBinary(ScheduleInUseSchema, create(ScheduleInUseSchema, { flowNames })), "std_raw") }];
  return HttpResponse.json({ code: "failed_precondition", message: "schedule is used by an active IVR flow", details }, { status: 400 });
}

describe("deleting a schedule", () => {
  function setup(onDelete: (body: unknown) => Response) {
    let schedules: ScheduleWire[] = [officeHours];
    server.use(
      http.post(IDENTITY + "GetTenantTimeZone", () => HttpResponse.json({ timeZone: "Africa/Douala" })),
      http.post(PBX + "ListSchedules", () => HttpResponse.json({ schedules })),
      http.post(PBX + "DeleteSchedule", async ({ request }) => {
        const res = onDelete(await request.json());
        if (res.ok) schedules = [];
        return res;
      }),
    );
    renderApp(routes, "/schedules");
    return userEvent.setup();
  }

  it("deletes a schedule after confirmation", async () => {
    let sent: unknown;
    const user = setup((body) => { sent = body; return HttpResponse.json({}); });
    const row = await screen.findByRole("row", { name: /Office hours/ });
    await user.click(within(row).getByRole("button", { name: "Delete…" }));
    const confirm = within(screen.getByRole("dialog", { name: "Delete schedule Office hours?" }));
    await user.click(confirm.getByRole("button", { name: "Delete schedule" }));
    await waitFor(() => expect(sent).toEqual({ tenantId: tenantA.tenantId, scheduleId: "s1" }));
    expect(await screen.findByText("Schedule Office hours deleted.")).toBeInTheDocument();
    expect(await screen.findByText("No schedules yet.")).toBeInTheDocument();
  });

  // pbx-ivr-flow-graph 5.2 (design D7), scenario "Deleting a schedule a
  // flow uses": the refusal names the flow from the ScheduleInUse detail,
  // never the server's message, and the schedule stays.
  it("shows a delete refusal naming the referring flow and keeps the schedule", async () => {
    const user = setup(() => inUse(["Main line"]));
    const row = await screen.findByRole("row", { name: /Office hours/ });
    await user.click(within(row).getByRole("button", { name: "Delete…" }));
    const confirm = within(screen.getByRole("dialog", { name: "Delete schedule Office hours?" }));
    await user.click(confirm.getByRole("button", { name: "Delete schedule" }));
    expect(await confirm.findByText("Schedule Office hours is still used by the call flow Main line. Change that flow first, then delete it.")).toBeInTheDocument();
    expect(screen.queryByText(/active IVR flow/)).not.toBeInTheDocument();
    expect(screen.queryByText("Schedule Office hours deleted.")).not.toBeInTheDocument();
    await user.click(confirm.getByRole("button", { name: "Cancel" }));
    expect(screen.getByRole("row", { name: /Office hours/ })).toHaveTextContent("Africa/Douala");
  });

  it("names every flow, or none when the refusal carries no detail", async () => {
    let withDetail = true;
    const user = setup(() => (withDetail ? inUse(["Main line", "Night line"]) : inUse(null)));
    const row = await screen.findByRole("row", { name: /Office hours/ });
    await user.click(within(row).getByRole("button", { name: "Delete…" }));
    const confirm = within(screen.getByRole("dialog", { name: "Delete schedule Office hours?" }));
    await user.click(confirm.getByRole("button", { name: "Delete schedule" }));
    expect(
      await confirm.findByText("Schedule Office hours is still used by the call flows Main line, Night line. Change those flows first, then delete it."),
    ).toBeInTheDocument();

    withDetail = false;
    await user.click(confirm.getByRole("button", { name: "Delete schedule" }));
    expect(await confirm.findByText("Schedule Office hours is still used by a call flow. Change that flow first, then delete it.")).toBeInTheDocument();
  });
});
