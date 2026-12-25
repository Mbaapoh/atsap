import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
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
