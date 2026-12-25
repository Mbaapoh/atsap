import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { create, toBinary } from "@bufbuild/protobuf";
import { base64Encode } from "@bufbuild/protobuf/wire";
import { http, HttpResponse } from "msw";
import { describe, expect, it, vi } from "vitest";
import { FlowInUseSchema } from "../../api/gen/atsapbx/v1/pbx_pb";
import { routes } from "../../app/routes";
import { server } from "../../test/msw";
import { renderApp, signedIn, tenantA } from "../../test/session";

const BASE = "http://localhost:3000/atsapbx.v1.PbxService/";
const EXT_URL = BASE + "ListExtensions";
const flow = {
  flowId: "f1", number: "4420", name: "Main line", activeVersion: 2,
  config: { openExtensionId: "x1", closedExtensionId: "x2", businessStartMinute: 480, businessEndMinute: 1080, menu: { "1": "x1" } },
};

function ext(id: string, number: string) {
  return { extensionId: id, number, displayName: number, authUsername: "e_" + id, deviceType: "DEVICE_TYPE_SIP" };
}

describe("call flows", () => {
  it("lists a flow and creates a new one", async () => {
    let body: unknown;
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [flow] })),
      http.post(EXT_URL, () => HttpResponse.json({ extensions: [ext("x1", "1001"), ext("x2", "1002")] })),
      http.post(BASE + "CreateFlow", async ({ request }) => { body = await request.json(); return HttpResponse.json({ flow }); }),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
    );
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const table = within(await screen.findByRole("table", { name: "Call flows of this tenant" }));
    expect(table.getByRole("row", { name: /4420/ })).toHaveTextContent("Main line");
    expect(table.getByRole("row", { name: /4420/ })).toHaveTextContent("1001");
    await user.click(screen.getByRole("button", { name: "Add flow" }));
    const dialog = within(screen.getByRole("dialog", { name: "Add a call flow" }));
    await user.type(dialog.getByLabelText("DID number"), "4421");
    await user.type(dialog.getByLabelText("Name"), "Sales line");
    await user.selectOptions(dialog.getByLabelText("Open destination"), "x1");
    await user.clear(dialog.getByLabelText("Open from (UTC)"));
    await user.type(dialog.getByLabelText("Open from (UTC)"), "09:00");
    await user.clear(dialog.getByLabelText("Open until (UTC)"));
    await user.type(dialog.getByLabelText("Open until (UTC)"), "17:00");
    await user.type(dialog.getByLabelText("Prompt"), "sound:welcome");
    await user.type(dialog.getByLabelText("Menu (digit=extension, comma-separated)"), "1=1001,2=1002");
    await user.clear(dialog.getByLabelText("Menu timeout (seconds)"));
    await user.selectOptions(dialog.getByLabelText("No input destination"), "x2");
    await user.selectOptions(dialog.getByLabelText("Invalid input destination"), "x2");
    await user.click(dialog.getByRole("button", { name: "Create flow" }));
    await waitFor(() => expect(body).toMatchObject({ number: "4421", name: "Sales line", config: { openExtensionId: "x1" } }));
  });

  it("publishes a version and rolls back an older one", async () => {
    let published: unknown;
    let rolledBack: unknown;
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [flow] })),
      http.post(EXT_URL, () => HttpResponse.json({ extensions: [ext("x1", "1001"), ext("x2", "1002")] })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
      http.post(BASE + "PublishFlow", async ({ request }) => { published = await request.json(); return HttpResponse.json({ flow }); }),
      http.post(BASE + "ListFlowVersions", () => HttpResponse.json({ versions: [
        { version: 2, config: flow.config, publishedAt: "2026-11-04T10:00:00Z" },
        { version: 1, config: flow.config, publishedAt: "2026-11-03T10:00:00Z" },
      ] })),
      http.post(BASE + "RollbackFlow", async ({ request }) => { rolledBack = await request.json(); return HttpResponse.json({ flow }); }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    await user.click(within(row).getByRole("button", { name: "Publish…" }));
    const publish = within(screen.getByRole("dialog", { name: "Publish Main line" }));
    await user.selectOptions(publish.getByLabelText("Closed destination"), "x2");
    await user.click(publish.getByRole("button", { name: "Publish version" }));
    await waitFor(() => expect(published).toMatchObject({ flowId: "f1", config: { closedExtensionId: "x2" } }));

    vi.spyOn(window, "confirm").mockReturnValue(true);
    await user.click(within(row).getByRole("button", { name: "Versions" }));
    const versions = within(await screen.findByRole("dialog", { name: "Versions of Main line" }));
    await user.click(await versions.findByRole("button", { name: "Roll back" }));
    await waitFor(() => expect(rolledBack).toMatchObject({ flowId: "f1", version: 1 }));
  });

  it("adds and removes a holiday", async () => {
    let added: unknown;
    let removed: unknown;
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [] })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [{ day: "2026-12-25", name: "Christmas" }] })),
      http.post(BASE + "AddHoliday", async ({ request }) => { added = await request.json(); return HttpResponse.json({ holidays: [{ day: "2026-12-25", name: "Christmas" }] }); }),
      http.post(BASE + "DeleteHoliday", async ({ request }) => { removed = await request.json(); return HttpResponse.json({ holidays: [] }); }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    await user.type(await screen.findByLabelText("Day"), "2026-12-25");
    await user.type(screen.getByLabelText("Name"), "Christmas");
    await user.click(screen.getByRole("button", { name: "Add holiday" }));
    await waitFor(() => expect(added).toMatchObject({ day: "2026-12-25", name: "Christmas" }));
    await user.click(await screen.findByRole("button", { name: "Remove" }));
    await waitFor(() => expect(removed).toMatchObject({ day: "2026-12-25" }));
  });
});

describe("flow edges", () => {
  it("reports a load failure and an empty versions list", async () => {
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ code: "internal", message: "no" }, { status: 500 })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
    );
    const first = renderApp(routes, "/flows");
    expect(await screen.findByText("Call flows could not be loaded")).toBeInTheDocument();
    first.unmount();

    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [flow] })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
      http.post(EXT_URL, () => HttpResponse.json({ extensions: [] })),
      http.post(BASE + "ListFlowVersions", () => HttpResponse.json({ versions: [] })),
    );
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    await user.click(within(row).getByRole("button", { name: "Versions" }));
    expect(await screen.findByText("No versions.")).toBeInTheDocument();
  });

  it("deletes a flow after confirmation and reports failures", async () => {
    let deleted = false;
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [flow] })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
      http.post(EXT_URL, () => HttpResponse.json({ extensions: [ext("x1", "1001")] })),
      http.post(BASE + "DeleteFlow", () => { deleted = true; return HttpResponse.json({}); }),
      http.post(BASE + "CreateFlow", () => HttpResponse.json({ code: "invalid_argument", message: "no" }, { status: 400 })),
      http.post(BASE + "PublishFlow", () => HttpResponse.json({ code: "invalid_argument", message: "no" }, { status: 400 })),
      http.post(BASE + "AddHoliday", () => HttpResponse.json({ code: "invalid_argument", message: "no" }, { status: 400 })),
    );
    Object.defineProperty(window, "confirm", { configurable: true, value: () => true });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    await user.click(within(row).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(deleted).toBe(true));

    await user.click(screen.getByRole("button", { name: "Add flow" }));
    const add = within(screen.getByRole("dialog", { name: "Add a call flow" }));
    await user.type(add.getByLabelText("DID number"), "1");
    await user.type(add.getByLabelText("Name"), "x");
    await user.click(add.getByRole("button", { name: "Create flow" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();

    await user.click(within(row).getByRole("button", { name: "Publish…" }));
    const pub = within(screen.getByRole("dialog", { name: "Publish Main line" }));
    await user.click(pub.getByRole("button", { name: "Publish version" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();

    await user.type(screen.getByLabelText("Day"), "2026-12-25");
    await user.click(screen.getByRole("button", { name: "Add holiday" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
  });

  // pbx-ivr-flow-graph 5.2 (design D7), scenario "Deleting a flow another
  // flow enters": the refusal names the referring flow from the FlowInUse
  // detail, never the server's message, and the flow stays listed.
  it("shows a delete refusal naming the referring flow and keeps the flow", async () => {
    const user = setupDelete(() => inUse(["Night line"]));
    const row = await screen.findByRole("row", { name: /4420/ });
    await user.click(within(row).getByRole("button", { name: "Delete" }));
    expect(await screen.findByText("Call flow Main line is still entered by the call flow Night line. Change that flow first, then delete it.")).toBeInTheDocument();
    expect(screen.queryByText(/active IVR flow/)).not.toBeInTheDocument();
    expect(screen.queryByText("Call flow Main line deleted.")).not.toBeInTheDocument();
    expect(screen.getByRole("row", { name: /4420/ })).toHaveTextContent("Main line");
  });

  it("names every referring flow, or none when the refusal carries no detail", async () => {
    let withDetail = true;
    const user = setupDelete(() => (withDetail ? inUse(["Night line", "<b>Sales</b>"]) : inUse(null)));
    const row = await screen.findByRole("row", { name: /4420/ });
    await user.click(within(row).getByRole("button", { name: "Delete" }));
    expect(
      await screen.findByText("Call flow Main line is still entered by the call flows Night line, <b>Sales</b>. Change those flows first, then delete it."),
    ).toBeInTheDocument();

    withDetail = false;
    await user.click(within(row).getByRole("button", { name: "Delete" }));
    expect(await screen.findByText("Call flow Main line is still entered by another call flow. Change that flow first, then delete it.")).toBeInTheDocument();
  });
});

// inUse is the server's FAILED_PRECONDITION refusal of a flow delete, with
// a FlowInUse detail naming the referring flows (or none when null).
function inUse(flowNames: string[] | null) {
  const details =
    flowNames === null
      ? []
      : [{ type: "atsapbx.v1.FlowInUse", value: base64Encode(toBinary(FlowInUseSchema, create(FlowInUseSchema, { flowNames })), "std_raw") }];
  return HttpResponse.json({ code: "failed_precondition", message: "flow is entered by another active IVR flow", details }, { status: 400 });
}

// setupDelete lists one flow whose delete the server answers with refusal.
function setupDelete(refusal: () => Response) {
  server.use(
    http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [flow] })),
    http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
    http.post(EXT_URL, () => HttpResponse.json({ extensions: [ext("x1", "1001")] })),
    http.post(BASE + "DeleteFlow", refusal),
  );
  Object.defineProperty(window, "confirm", { configurable: true, value: () => true });
  renderApp(routes, "/flows");
  return userEvent.setup();
}

describe("flow failure paths", () => {
  it("cancels a delete, reports delete/rollback/holiday failures, and closes dialogs", async () => {
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [flow] })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [{ day: "2026-12-25", name: "Christmas" }] })),
      http.post(EXT_URL, () => HttpResponse.json({ extensions: [] })),
      http.post(BASE + "DeleteFlow", () => HttpResponse.json({ code: "internal", message: "no" }, { status: 500 })),
      http.post(BASE + "ListFlowVersions", () => HttpResponse.json({ versions: [
        { version: 2, config: flow.config, publishedAt: "2026-11-04T10:00:00Z" },
        { version: 1, config: flow.config, publishedAt: "2026-11-03T10:00:00Z" },
      ] })),
      http.post(BASE + "RollbackFlow", () => HttpResponse.json({ code: "internal", message: "no" }, { status: 500 })),
      http.post(BASE + "DeleteHoliday", () => HttpResponse.json({ code: "internal", message: "no" }, { status: 500 })),
    );
    Object.defineProperty(window, "confirm", { configurable: true, value: () => false });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    await user.click(within(row).getByRole("button", { name: "Delete" }));
    Object.defineProperty(window, "confirm", { configurable: true, value: () => true });
    await user.click(within(row).getByRole("button", { name: "Delete" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();

    await user.click(within(row).getByRole("button", { name: "Versions" }));
    const versions = within(await screen.findByRole("dialog", { name: "Versions of Main line" }));
    await user.click(await versions.findByRole("button", { name: "Roll back" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    await user.click(versions.getByRole("button", { name: "Close" }));

    await user.click(screen.getByRole("button", { name: "Remove" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Add flow" }));
    await user.keyboard("{Escape}");
    await user.click(screen.getByRole("button", { name: "Add flow" }));
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog", { name: "Add a call flow" })).not.toBeInTheDocument();
  });
});

// Spec call-flows "Rolling back a flow is confirmed" (task 2.2, design 2
// and 4): rollback asks first, naming the flow and the version, and a
// refusal is shown inside the Versions dialog, not behind it.
describe("rollback is confirmed", () => {
  function listing(rollback: Parameters<typeof http.post>[1]) {
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [flow] })),
      http.post(EXT_URL, () => HttpResponse.json({ extensions: [ext("x1", "1001"), ext("x2", "1002")] })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
      http.post(BASE + "ListFlowVersions", () => HttpResponse.json({ versions: [
        { version: 2, config: flow.config, publishedAt: "2026-11-04T10:00:00Z" },
        { version: 1, config: flow.config, publishedAt: "2026-11-03T10:00:00Z" },
      ] })),
      http.post(BASE + "RollbackFlow", rollback),
    );
  }

  it("asks before a rollback naming the flow and version; declining sends nothing, accepting sends one", async () => {
    const sent: unknown[] = [];
    listing(async ({ request }) => { sent.push(await request.json()); return HttpResponse.json({ flow: { ...flow, activeVersion: 1 } }); });
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(false);
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    await user.click(within(row).getByRole("button", { name: "Versions" }));
    const dialogEl = await screen.findByRole("dialog", { name: "Versions of Main line" });
    const versions = within(dialogEl);

    // Declined rollback changes nothing.
    await user.click(await versions.findByRole("button", { name: "Roll back" }));
    expect(confirm).toHaveBeenCalledTimes(1);
    const message = String(confirm.mock.calls[0]?.[0]);
    expect(message).toContain("Main line");
    expect(message).toMatch(/\bv1\b/);
    // Let any (wrongly) sent request land before asserting none was sent.
    await new Promise((r) => setTimeout(r, 50));
    expect(sent).toHaveLength(0);
    expect(screen.getByRole("dialog", { name: "Versions of Main line" })).toBe(dialogEl);
    expect(row).toHaveTextContent("v2");

    // Accepted rollback names what it does and sends exactly one request.
    confirm.mockReturnValue(true);
    await user.click(versions.getByRole("button", { name: "Roll back" }));
    expect(confirm).toHaveBeenCalledTimes(2);
    expect(String(confirm.mock.calls[1]?.[0])).toContain("Main line");
    expect(String(confirm.mock.calls[1]?.[0])).toMatch(/\bv1\b/);
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0]).toMatchObject({ flowId: "f1", version: 1 });
    await new Promise((r) => setTimeout(r, 50));
    expect(sent).toHaveLength(1);
  });

  it("shows a refused rollback inside the Versions dialog", async () => {
    listing(() => HttpResponse.json({ code: "failed_precondition", message: "refused" }, { status: 400 }));
    vi.spyOn(window, "confirm").mockReturnValue(true);
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    await user.click(within(row).getByRole("button", { name: "Versions" }));
    const dialogEl = await screen.findByRole("dialog", { name: "Versions of Main line" });
    const versions = within(dialogEl);
    await user.click(await versions.findByRole("button", { name: "Roll back" }));

    const alert = await versions.findByRole("alert");
    expect(alert.closest(".modal-body")).not.toBeNull();
    await waitFor(() => expect(alert).toHaveFocus());
    // The Versions dialog stays open, and nothing is shown behind it.
    expect(screen.getByRole("dialog", { name: "Versions of Main line" })).toBe(dialogEl);
    expect(document.querySelectorAll('[role="alert"]')).toHaveLength(1);
  });
});

describe("flow defaults", () => {
  it("renders a flow without config and a version without a date", async () => {
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [{ flowId: "f2", number: "4422", name: "Bare", activeVersion: 1 }] })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [{ day: "2026-12-25", name: "" }] })),
      http.post(EXT_URL, () => HttpResponse.json({ extensions: [] })),
      http.post(BASE + "ListFlowVersions", () => HttpResponse.json({ versions: [{ version: 1, config: {} }] })),
    );
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    expect(await screen.findByRole("row", { name: /4422/ })).toHaveTextContent("08:00–18:00");
    expect(screen.getByRole("row", { name: /2026-12-25/ })).toHaveTextContent("—");
    await user.click(within(screen.getByRole("row", { name: /4422/ })).getByRole("button", { name: "Versions" }));
    const versions = within(await screen.findByRole("dialog", { name: "Versions of Bare" }));
    expect(await versions.findByRole("row", { name: /v1/ })).toHaveTextContent("—");
  });
});

// Requirement "Call flows are offered to administrators only" (pbx-core/call-flows,
// console-review-fixes task 2.3, design 6).
describe("call flows are an administrator screen", () => {
  // Scenario: "A non-administrator opening the address is told why".
  it("tells an agent at /flows that administrator rights are needed and sends no flow or holiday request", async () => {
    let flowCalls = 0;
    let holidayCalls = 0;
    server.use(
      http.post(BASE + "ListFlows", () => { flowCalls++; return HttpResponse.json({ flows: [flow] }); }),
      http.post(BASE + "ListHolidays", () => { holidayCalls++; return HttpResponse.json({ holidays: [] }); }),
      http.post(EXT_URL, () => HttpResponse.json({ extensions: [] })),
    );
    renderApp(routes, "/flows", signedIn({ memberships: [{ ...tenantA, roles: ["AGENT"] }] }));
    expect(await screen.findByRole("heading", { level: 1, name: "Call flows" })).toBeInTheDocument();
    expect(await screen.findByText(/managing call flows needs administrator rights/i)).toBeInTheDocument();
    // Give any query a chance to fire before counting.
    await new Promise((r) => setTimeout(r, 50));
    expect(flowCalls).toBe(0);
    expect(holidayCalls).toBe(0);
    expect(screen.queryByRole("row", { name: /4420/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add flow" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Publish…" })).not.toBeInTheDocument();
  });
});

// Scenario: "Republishing without edits keeps the menu" (pbx-core/call-flows, console-review-fixes task 1.1).
describe("flow edit keeps the whole revision", () => {
  const fullConfig = {
    openExtensionId: "x1", closedExtensionId: "x2",
    businessStartMinute: 540, businessEndMinute: 1020,
    prompt: "sound:welcome",
    menu: { "1": "x1", "2": "x2" },
    menuTimeoutSeconds: 7,
    noInputExtensionId: "x2", invalidExtensionId: "x1",
  };

  async function publishUnchanged(config: Omit<typeof fullConfig, "menu"> & { menu: Record<string, string> }) {
    let published: { flowId?: string; config?: unknown } | undefined;
    const listed = { flowId: "f1", number: "4420", name: "Main line", activeVersion: 2, config };
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [listed] })),
      http.post(EXT_URL, () => HttpResponse.json({ extensions: [ext("x1", "1001"), ext("x2", "1002")] })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
      http.post(BASE + "PublishFlow", async ({ request }) => {
        published = (await request.json()) as typeof published;
        return HttpResponse.json({ flow: listed });
      }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    // The extension directory has loaded once the row names the destinations.
    await waitFor(() => expect(row).toHaveTextContent("1001"));
    await user.click(within(row).getByRole("button", { name: "Publish…" }));
    const dialog = within(screen.getByRole("dialog", { name: "Publish Main line" }));
    await user.click(dialog.getByRole("button", { name: "Publish version" }));
    await waitFor(() => expect(published).toBeDefined());
    return published!;
  }

  it("round-trips a wire config with every field set through read and publish", async () => {
    const published = await publishUnchanged(fullConfig);
    expect(published.flowId).toBe("f1");
    expect(published.config).toEqual(fullConfig);
  });

  it("republishes a flow with a menu unchanged", async () => {
    const listed = { ...fullConfig, businessStartMinute: 480, businessEndMinute: 1080, menu: { "1": "x1" }, menuTimeoutSeconds: 5 };
    const published = await publishUnchanged(listed);
    expect(published.config).toMatchObject({
      prompt: listed.prompt,
      menu: listed.menu,
      menuTimeoutSeconds: listed.menuTimeoutSeconds,
      noInputExtensionId: listed.noInputExtensionId,
      invalidExtensionId: listed.invalidExtensionId,
    });
  });
});

// Scenarios: "A refused publish is visible in the dialog" and "A refused create is
// visible in the dialog" (pbx-core/call-flows, console-review-fixes task 1.2).
describe("flow refusals stay in the dialog", () => {
  function listing(refusal: { rpc: "CreateFlow" | "PublishFlow"; code: string }) {
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [flow] })),
      http.post(EXT_URL, () => HttpResponse.json({ extensions: [ext("x1", "1001"), ext("x2", "1002")] })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
      http.post(BASE + refusal.rpc, () => HttpResponse.json({ code: refusal.code, message: "refused" }, { status: refusal.code === "already_exists" ? 409 : 400 })),
    );
  }

  it("shows a refused publish inside the open dialog and keeps the input", async () => {
    listing({ rpc: "PublishFlow", code: "invalid_argument" });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    await waitFor(() => expect(row).toHaveTextContent("1001"));
    await user.click(within(row).getByRole("button", { name: "Publish…" }));
    const dialogEl = screen.getByRole("dialog", { name: "Publish Main line" });
    const dialog = within(dialogEl);
    // A menu without a prompt; the server's refusal is mocked.
    await user.clear(dialog.getByLabelText("Prompt"));
    await user.clear(dialog.getByLabelText("Menu (digit=extension, comma-separated)"));
    await user.type(dialog.getByLabelText("Menu (digit=extension, comma-separated)"), "1=1001, 2=1002");
    await user.selectOptions(dialog.getByLabelText("Closed destination"), "x1");
    await user.click(dialog.getByRole("button", { name: "Publish version" }));

    const alert = await dialog.findByRole("alert");
    expect(alert).toHaveTextContent("Some details are not valid. Check them and try again.");
    expect(alert.closest(".modal-body")).not.toBeNull();
    await waitFor(() => expect(alert).toHaveFocus());
    expect(screen.getByRole("dialog", { name: "Publish Main line" })).toBe(dialogEl);
    expect(dialog.getByLabelText("Prompt")).toHaveValue("");
    expect(dialog.getByLabelText("Menu (digit=extension, comma-separated)")).toHaveValue("1=1001, 2=1002");
    expect(dialog.getByLabelText("Closed destination")).toHaveValue("x1");
    expect(screen.getAllByRole("alert")).toHaveLength(1);

    // Closing and reopening the dialog shows no stale refusal.
    await user.click(dialog.getByRole("button", { name: "Cancel" }));
    await user.click(within(row).getByRole("button", { name: "Publish…" }));
    expect(within(screen.getByRole("dialog", { name: "Publish Main line" })).queryByRole("alert")).toBeNull();
  });

  it("shows a refused create inside the open dialog and keeps the input", async () => {
    listing({ rpc: "CreateFlow", code: "already_exists" });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    await waitFor(() => expect(row).toHaveTextContent("1001"));
    await user.click(screen.getByRole("button", { name: "Add flow" }));
    const dialogEl = screen.getByRole("dialog", { name: "Add a call flow" });
    const dialog = within(dialogEl);
    // A DID already in use; the server's refusal is mocked.
    await user.type(dialog.getByLabelText("DID number"), "4420");
    await user.type(dialog.getByLabelText("Name"), "Second line");
    await user.selectOptions(dialog.getByLabelText("Open destination"), "x2");
    await user.click(dialog.getByRole("button", { name: "Create flow" }));

    const alert = await dialog.findByRole("alert");
    expect(alert).toHaveTextContent("That already exists.");
    expect(alert.closest(".modal-body")).not.toBeNull();
    await waitFor(() => expect(alert).toHaveFocus());
    expect(screen.getByRole("dialog", { name: "Add a call flow" })).toBe(dialogEl);
    expect(dialog.getByLabelText("DID number")).toHaveValue("4420");
    expect(dialog.getByLabelText("Name")).toHaveValue("Second line");
    expect(dialog.getByLabelText("Open destination")).toHaveValue("x2");
  });
});

// Requirement "Malformed menu entries are refused, never dropped" (pbx-core/call-flows,
// console-review-fixes task 2.1). Scenarios: "An unknown extension is named" and
// "A duplicate digit is refused". The error is a field error on the Menu input.
describe("menu input safety", () => {
  const MENU = "Menu (digit=extension, comma-separated)";

  async function publishWithMenu(text: string) {
    let publishes = 0;
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [flow] })),
      http.post(EXT_URL, () => HttpResponse.json({ extensions: [ext("x1", "1001"), ext("x2", "1002")] })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
      http.post(BASE + "PublishFlow", () => { publishes += 1; return HttpResponse.json({ flow }); }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    await waitFor(() => expect(row).toHaveTextContent("1001"));
    await user.click(within(row).getByRole("button", { name: "Publish…" }));
    const dialog = within(screen.getByRole("dialog", { name: "Publish Main line" }));
    await user.type(dialog.getByLabelText("Prompt"), "sound:welcome");
    await user.clear(dialog.getByLabelText(MENU));
    await user.type(dialog.getByLabelText(MENU), text);
    await user.click(dialog.getByRole("button", { name: "Publish version" }));
    return { dialog, publishes: () => publishes };
  }

  function literal(s: string) {
    return new RegExp(s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"));
  }

  it("names 2=9999 and sends no publish request", async () => {
    const { dialog, publishes } = await publishWithMenu("1=1001, 2=9999");
    const message = 'Menu entry "2=9999" names no extension of this tenant.';
    expect(await dialog.findByText(message)).toBeInTheDocument();
    const input = dialog.getByLabelText(MENU);
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(input).toHaveAccessibleDescription(literal(message));
    expect(input).toHaveValue("1=1001, 2=9999");
    expect(input).toHaveFocus();
    expect(screen.getByRole("dialog", { name: "Publish Main line" })).toBeInTheDocument();
    expect(publishes()).toBe(0);
  });

  it("names digit 1 for 1=1001, 1=1002 and sends no publish request", async () => {
    const { dialog, publishes } = await publishWithMenu("1=1001, 1=1002");
    const message = "Digit 1 is used more than once in the menu.";
    expect(await dialog.findByText(message)).toBeInTheDocument();
    const input = dialog.getByLabelText(MENU);
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(input).toHaveAccessibleDescription(literal(message));
    expect(input).toHaveFocus();
    expect(screen.getByRole("dialog", { name: "Publish Main line" })).toBeInTheDocument();
    expect(publishes()).toBe(0);
  });

  it("clears the field error once the menu is edited", async () => {
    const user = userEvent.setup();
    const { dialog } = await publishWithMenu("1=1001, 1=1002");
    const message = "Digit 1 is used more than once in the menu.";
    expect(await dialog.findByText(message)).toBeInTheDocument();
    await user.type(dialog.getByLabelText(MENU), "x");
    expect(dialog.queryByText(message)).toBeNull();
    expect(dialog.getByLabelText(MENU)).not.toHaveAttribute("aria-invalid");
  });

  it("refuses 2=9999 on create and sends no create request", async () => {
    let creates = 0;
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [flow] })),
      http.post(EXT_URL, () => HttpResponse.json({ extensions: [ext("x1", "1001"), ext("x2", "1002")] })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
      http.post(BASE + "CreateFlow", () => { creates += 1; return HttpResponse.json({ flow }); }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    await waitFor(() => expect(row).toHaveTextContent("1001"));
    await user.click(screen.getByRole("button", { name: "Add flow" }));
    const dialog = within(screen.getByRole("dialog", { name: "Add a call flow" }));
    await user.type(dialog.getByLabelText("DID number"), "4421");
    await user.type(dialog.getByLabelText("Name"), "Sales line");
    await user.type(dialog.getByLabelText("Prompt"), "sound:welcome");
    await user.type(dialog.getByLabelText(MENU), "1=1001, 2=9999");
    await user.click(dialog.getByRole("button", { name: "Create flow" }));
    expect(await dialog.findByText('Menu entry "2=9999" names no extension of this tenant.')).toBeInTheDocument();
    expect(dialog.getByLabelText(MENU)).toHaveFocus();
    expect(screen.getByRole("dialog", { name: "Add a call flow" })).toBeInTheDocument();
    expect(creates).toBe(0);
  });

  it("replaces an earlier server refusal with the local menu refusal", async () => {
    let publishes = 0;
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [flow] })),
      http.post(EXT_URL, () => HttpResponse.json({ extensions: [ext("x1", "1001"), ext("x2", "1002")] })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
      http.post(BASE + "PublishFlow", () => { publishes += 1; return HttpResponse.json({ code: "invalid_argument", message: "refused" }, { status: 400 }); }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    await waitFor(() => expect(row).toHaveTextContent("1001"));
    await user.click(within(row).getByRole("button", { name: "Publish…" }));
    const dialog = within(screen.getByRole("dialog", { name: "Publish Main line" }));
    await user.click(dialog.getByRole("button", { name: "Publish version" }));
    expect(await dialog.findByRole("alert")).toHaveTextContent("Some details are not valid. Check them and try again.");
    expect(publishes).toBe(1);

    await user.clear(dialog.getByLabelText(MENU));
    await user.type(dialog.getByLabelText(MENU), "1=1001, 1=1002");
    await user.click(dialog.getByRole("button", { name: "Publish version" }));
    expect(await dialog.findByText("Digit 1 is used more than once in the menu.")).toBeInTheDocument();
    expect(dialog.queryByRole("alert")).toBeNull();
    expect(publishes).toBe(1);
  });

  it("names a menu entry whose extension has since been deleted", async () => {
    const orphaned = { ...flow, config: { ...flow.config, menu: { "1": "x1", "2": "x9" } } };
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [orphaned] })),
      http.post(EXT_URL, () => HttpResponse.json({ extensions: [ext("x1", "1001"), ext("x2", "1002")] })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
    );
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    await waitFor(() => expect(row).toHaveTextContent("1001"));
    await user.click(within(row).getByRole("button", { name: "Publish…" }));
    const dialog = within(screen.getByRole("dialog", { name: "Publish Main line" }));
    expect(dialog.getByLabelText(MENU)).toHaveValue("1=1001, 2=x9");
    await user.click(dialog.getByRole("button", { name: "Publish version" }));
    expect(await dialog.findByText('Menu entry "2=x9" names an extension that no longer exists; choose another.')).toBeInTheDocument();
  });
});

// The dialog builds its menu text from the extension directory when it opens, so
// it cannot open before the directory has loaded (code review of task 2.1).
describe("flow dialog waits for the extension directory", () => {
  it("keeps Publish… and Add flow disabled until the directory loads, then shows numbers", async () => {
    let release: () => void = () => undefined;
    const gate = new Promise<void>((resolve) => { release = resolve; });
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [flow] })),
      http.post(EXT_URL, async () => { await gate; return HttpResponse.json({ extensions: [ext("x1", "1001"), ext("x2", "1002")] }); }),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
    );
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    expect(within(row).getByRole("button", { name: "Publish…" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Add flow" })).toBeDisabled();

    release();
    await waitFor(() => expect(within(row).getByRole("button", { name: "Publish…" })).toBeEnabled());
    expect(screen.getByRole("button", { name: "Add flow" })).toBeEnabled();
    await user.click(within(row).getByRole("button", { name: "Publish…" }));
    const dialog = within(screen.getByRole("dialog", { name: "Publish Main line" }));
    expect(dialog.getByLabelText("Menu (digit=extension, comma-separated)")).toHaveValue("1=1001");
  });

  it("shows the directory's load error and keeps the dialog shut", async () => {
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [flow] })),
      http.post(EXT_URL, () => HttpResponse.json({ code: "unavailable", message: "down" }, { status: 503 })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
    );
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    expect(await screen.findByText("Extensions could not be loaded")).toBeInTheDocument();
    expect(within(row).getByRole("button", { name: "Publish…" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Add flow" })).toBeDisabled();
  });
});
