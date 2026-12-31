import { act, screen, waitFor, within } from "@testing-library/react";
import { errorDetail } from "../../api/testing";
import userEventLib from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { describe, expect, it, vi } from "vitest";
import { ExtensionInUseSchema } from "../../api/gen/atsapbx/v1/pbx_pb";
import { routes } from "../../app/routes";
import { PAGE_SIZE } from "../../components/Pager";
import { OVERVIEW_URLS, server } from "../../test/msw";
import { renderApp, tenantA } from "../../test/session";
import { REGISTRATION_REFRESH_MS } from "./adapter";

// console-admin-screens task 3.1: the extensions list (HLD-18 A3).

export const ENGINE_ID = "e_0123456789abcdef0123456789abcdef";
export const ext1001 = { extensionId: "x1", number: "1001", displayName: "Reception", authUsername: ENGINE_ID, deviceType: "DEVICE_TYPE_SIP", registration: "REGISTRATION_STATUS_REGISTERED" };
export const ext1002 = { extensionId: "x2", number: "1002", displayName: "Kitchen", authUsername: "e_fedcba9876543210fedcba9876543210", deviceType: "DEVICE_TYPE_WEBRTC", registration: "REGISTRATION_STATUS_NOT_REGISTERED" };
export const ext1003 = { extensionId: "x3", number: "1003", displayName: "Spare", authUsername: "e_00000000000000000000000000000003", deviceType: "DEVICE_TYPE_SIP" };
export const ext1004 = { extensionId: "x4", number: "1004", displayName: "Sales", authUsername: "e_00000000000000000000000000000004", deviceType: "DEVICE_TYPE_SIP", outboundClass: "OUTBOUND_CLASS_INTERNATIONAL" };

describe("extensions list", () => {
  it("shows number, name, device and observed registration, for the session's tenant", async () => {
    const bodies: unknown[] = [];
    server.use(http.post(OVERVIEW_URLS.extensions, async ({ request }) => {
      bodies.push(await request.json());
      return HttpResponse.json({ extensions: [ext1001, ext1002, ext1003, ext1004] });
    }));
    renderApp(routes, "/extensions");
    const table = within(await screen.findByRole("table", { name: "Extensions of this tenant" }));
    expect(table.getByRole("row", { name: /1001/ })).toHaveTextContent("Reception");
    expect(table.getByRole("row", { name: /1001/ })).toHaveTextContent("Registered");
    expect(table.getByRole("row", { name: /1002/ })).toHaveTextContent("Not registered");
    expect(table.getByRole("row", { name: /1002/ })).toHaveTextContent("Browser phone (WebRTC)");
    // A status the server did not report is Unknown, never "Not registered".
    expect(table.getByRole("row", { name: /1003/ })).toHaveTextContent("Unknown");
    expect(table.getByRole("row", { name: /1001/ })).toHaveTextContent("National", { normalizeWhitespace: true });
    expect(table.getByRole("row", { name: /1004/ })).toHaveTextContent("International", { normalizeWhitespace: true });
    expect(bodies[0]).toEqual({ tenantId: tenantA.tenantId, limit: PAGE_SIZE });
  });

  it("never renders a SIP username in the list", async () => {
    server.use(http.post(OVERVIEW_URLS.extensions, () => HttpResponse.json({ extensions: [ext1001, ext1002] })));
    renderApp(routes, "/extensions");
    await screen.findByRole("table", { name: "Extensions of this tenant" });
    expect(document.body.innerHTML).not.toMatch(/e_[0-9a-f]{32}/);
  });

  it("re-reads registration while open", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    let reads = 0;
    server.use(http.post(OVERVIEW_URLS.extensions, () => {
      reads++;
      return HttpResponse.json({ extensions: [{ ...ext1001, registration: reads > 1 ? "REGISTRATION_STATUS_NOT_REGISTERED" : "REGISTRATION_STATUS_REGISTERED" }] });
    }));
    renderApp(routes, "/extensions");
    const row = await screen.findByRole("row", { name: /1001/ });
    expect(row).toHaveTextContent("Registered");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(REGISTRATION_REFRESH_MS + 100);
    });
    expect(await screen.findByText("Not registered")).toBeInTheDocument();
    vi.useRealTimers();
  });

  it("an empty tenant is told how to start", async () => {
    renderApp(routes, "/extensions");
    expect(await screen.findByText("No extensions yet")).toBeInTheDocument();
  });

  it("a refusal reads as console copy", async () => {
    server.use(http.post(OVERVIEW_URLS.extensions, () => HttpResponse.json({ code: "permission_denied", message: "x" }, { status: 403 })));
    renderApp(routes, "/extensions");
    expect(await screen.findByText("Your role cannot see this tenant's extensions.")).toBeInTheDocument();
  });
});

describe("creating an extension", () => {
  const CREATE = "http://localhost:3000/atsapbx.v1.PbxService/CreateExtension";
  const SECRET = "KZXW6YTBOI4TCMRTGQ2DKNRXHA4TS2LB";

  async function openAndFill(user: ReturnType<typeof import("@testing-library/user-event").default.setup>, number = "1004", name = "Lobby") {
    await user.click(await screen.findByRole("button", { name: "Add extension" }));
    const dialog = within(screen.getByRole("dialog", { name: "Add an extension" }));
    if (number) await user.type(dialog.getByLabelText("Number"), number);
    if (name) await user.type(dialog.getByLabelText("Name"), name);
    return dialog;
  }

  it("creates once, then shows server, SIP username and password once", async () => {
    const userEvent = (await import("@testing-library/user-event")).default;
    let body: unknown;
    let lists = 0;
    server.use(
      http.post(OVERVIEW_URLS.extensions, () => {
        lists++;
        return HttpResponse.json({ extensions: [ext1001] });
      }),
      http.post(CREATE, async ({ request }) => {
        body = await request.json();
        return HttpResponse.json({ extension: { ...ext1001, extensionId: "x4", number: "1004", displayName: "Lobby", authUsername: ENGINE_ID }, secret: SECRET });
      }),
    );
    const user = userEvent.setup();
    const { queryClient } = renderApp(routes, "/extensions");
    const dialog = await openAndFill(user);
    await user.selectOptions(dialog.getByLabelText("Outbound calling"), dialog.getByRole("option", { name: "International" }));
    await user.click(dialog.getByRole("button", { name: "Add extension" }));

    const panel = within(await screen.findByRole("dialog", { name: "Extension 1004 created" }));
    expect(body).toEqual({ tenantId: tenantA.tenantId, number: "1004", displayName: "Lobby", deviceType: "DEVICE_TYPE_SIP", outboundClass: "OUTBOUND_CLASS_INTERNATIONAL" });
    expect(panel.getByText("localhost")).toBeInTheDocument();
    expect(panel.getByText("5060")).toBeInTheDocument();
    expect(panel.getByText("UDP")).toBeInTheDocument();
    expect(panel.getByText(SECRET)).toBeInTheDocument();
    const username = panel.getByText(ENGINE_ID);
    expect(username).toHaveAttribute("data-sip-username");
    expect(lists).toBeGreaterThan(1);

    await user.click(panel.getByRole("checkbox", { name: "I have saved these details" }));
    await user.click(panel.getByRole("button", { name: "Done" }));
    expect(document.body.textContent).not.toContain(SECRET);
    expect(JSON.stringify(queryClient.getMutationCache().getAll().map((m) => m.state.data))).not.toContain(SECRET);
    expect(JSON.stringify(queryClient.getQueryCache().getAll().map((q) => q.state.data))).not.toContain(SECRET);
    expect(window.location.href).not.toContain(SECRET);
  });

  it("refuses an over-long name before calling the server", async () => {
    const userEvent = (await import("@testing-library/user-event")).default;
    const user = userEvent.setup();
    renderApp(routes, "/extensions");
    const dialog = await openAndFill(user);
    await user.clear(dialog.getByLabelText("Name"));
    await user.type(dialog.getByLabelText("Name"), "x".repeat(101));
    await user.click(dialog.getByRole("button", { name: "Add extension" }));
    expect(screen.getByText("Use at most 100 characters.")).toBeInTheDocument();
  });

  it("says when the SIP server address is not configured", async () => {
    const userEvent = (await import("@testing-library/user-event")).default;
    const { REGISTRAR_URL } = await import("../../test/msw");
    server.use(
      http.post(REGISTRAR_URL, () => HttpResponse.json({ configured: false })),
      http.post(CREATE, () => HttpResponse.json({ extension: { ...ext1001, number: "1004" }, secret: SECRET })),
    );
    const user = userEvent.setup();
    renderApp(routes, "/extensions");
    const dialog = await openAndFill(user);
    await user.click(dialog.getByRole("button", { name: "Add extension" }));
    const panel = within(await screen.findByRole("dialog", { name: "Extension 1004 created" }));
    expect(panel.getByText("The SIP server address is not configured")).toBeInTheDocument();
    expect(panel.queryByText("SIP server", { selector: "dt" })).not.toBeInTheDocument();
  });

  it("says a trial's extension limit, not the licence text (self-signup-google 2.5)", async () => {
    const userEvent = (await import("@testing-library/user-event")).default;
    server.use(http.post(CREATE, () => HttpResponse.json({ code: "failed_precondition", message: "Your trial allows 5 extensions" }, { status: 400 })));
    const user = userEvent.setup();
    renderApp(routes, "/extensions");
    const dialog = await openAndFill(user, "1099");
    await user.click(dialog.getByRole("button", { name: "Add extension" }));
    expect(await dialog.findByText("Your trial allows 5 extensions")).toBeInTheDocument();
    expect(dialog.queryByText(/licence does not allow/)).not.toBeInTheDocument();
  });

  it("tells a taken number from a full licence", async () => {
    const userEvent = (await import("@testing-library/user-event")).default;
    let reply = { code: "already_exists", message: "extension number already exists in this tenant" };
    server.use(http.post(CREATE, () => HttpResponse.json(reply, { status: reply.code === "already_exists" ? 409 : 400 })));
    const user = userEvent.setup();
    renderApp(routes, "/extensions");
    const dialog = await openAndFill(user, "1001");
    await user.click(dialog.getByRole("button", { name: "Add extension" }));
    expect(await dialog.findByText("Extension 1001 already exists in this tenant.")).toBeInTheDocument();

    reply = { code: "failed_precondition", message: "licence entitlement exceeded: extension limit reached" };
    await user.clear(dialog.getByLabelText("Number"));
    await user.type(dialog.getByLabelText("Number"), "1099");
    await user.click(dialog.getByRole("button", { name: "Add extension" }));
    expect(await dialog.findByText("The licence does not allow another extension: none is applied yet, or its limit is reached. See the Licence page.")).toBeInTheDocument();
    expect(screen.queryByText(/entitlement exceeded/)).not.toBeInTheDocument();

    // Before a licence is applied (phase-a-hardening task 3.1): the same
    // console copy, never the server's text.
    reply = { code: "failed_precondition", message: "no licence is applied" };
    await user.click(dialog.getByRole("button", { name: "Add extension" }));
    expect(await dialog.findByText(/none is applied yet/)).toBeInTheDocument();
    expect(screen.queryByText(/no licence is applied/)).not.toBeInTheDocument();
  });

  it("checks the number and name before sending", async () => {
    const userEvent = (await import("@testing-library/user-event")).default;
    let sent = 0;
    server.use(http.post(CREATE, () => {
      sent++;
      return HttpResponse.json({});
    }));
    const user = userEvent.setup();
    renderApp(routes, "/extensions");
    const dialog = await openAndFill(user, "1a", "");
    await user.click(dialog.getByRole("button", { name: "Add extension" }));
    expect(dialog.getByLabelText("Number")).toHaveAccessibleDescription("Use 2 to 20 digits, like 1001.");
    expect(dialog.getByLabelText("Name")).toHaveAccessibleDescription("Enter a name, like Reception.");
    expect(sent).toBe(0);
  });

  it("is offered to administrators only", async () => {
    const { signedIn } = await import("../../test/session");
    renderApp(routes, "/extensions", signedIn({ memberships: [{ ...tenantA, roles: ["SUPERVISOR"] }] }));
    await screen.findByRole("heading", { level: 1, name: "Extensions" });
    expect(screen.queryByRole("button", { name: "Add extension" })).not.toBeInTheDocument();
  });
});

describe("editing, rotating and deleting", () => {
  const UPDATE = "http://localhost:3000/atsapbx.v1.PbxService/UpdateExtension";
  const ROTATE = "http://localhost:3000/atsapbx.v1.PbxService/RegenerateSecret";
  const DELETE = "http://localhost:3000/atsapbx.v1.PbxService/DeleteExtension";
  const NEW_SECRET = "KZXW6YTBOI4TCMRTGQ2DKNRXHA4TS2LB";

  async function setup() {
    const userEvent = (await import("@testing-library/user-event")).default;
    server.use(http.post(OVERVIEW_URLS.extensions, () => HttpResponse.json({ extensions: [ext1001] })));
    const user = userEvent.setup();
    const view = renderApp(routes, "/extensions");
    await user.click(await screen.findByRole("button", { name: "Actions for extension 1001" }));
    return { user, ...view };
  }

  it("edits the name and device, never the number", async () => {
    let body: unknown;
    server.use(http.post(UPDATE, async ({ request }) => {
      body = await request.json();
      return HttpResponse.json({});
    }));
    const { user } = await setup();
    await user.click(screen.getByRole("menuitem", { name: "Edit…" }));
    const dialog = within(screen.getByRole("dialog", { name: "Edit extension 1001" }));
    expect(dialog.queryByLabelText("Number")).not.toBeInTheDocument();
    await user.clear(dialog.getByLabelText("Name"));
    await user.type(dialog.getByLabelText("Name"), "Front desk");
    await user.selectOptions(dialog.getByLabelText("Device"), dialog.getByRole("option", { name: "Browser phone (WebRTC)" }));
    await user.selectOptions(dialog.getByLabelText("Outbound calling"), dialog.getByRole("option", { name: "International" }));
    await user.click(dialog.getByRole("button", { name: "Save changes" }));
    expect(await screen.findByText("Extension 1001 updated.")).toBeInTheDocument();
    expect(body).toEqual({ tenantId: tenantA.tenantId, extensionId: "x1", displayName: "Front desk", deviceType: "DEVICE_TYPE_WEBRTC", outboundClass: "OUTBOUND_CLASS_INTERNATIONAL" });
  });

  it("rotates after confirmation and shows the new password once", async () => {
    server.use(http.post(ROTATE, () => HttpResponse.json({ extension: ext1001, secret: NEW_SECRET })));
    const { user, queryClient } = await setup();
    await user.click(screen.getByRole("menuitem", { name: "Rotate SIP password…" }));
    const confirm = within(screen.getByRole("dialog", { name: "Rotate the SIP password of extension 1001?" }));
    expect(confirm.getByText(/stops working at once/)).toBeInTheDocument();
    await user.click(confirm.getByRole("button", { name: "Rotate password" }));
    const panel = within(await screen.findByRole("dialog", { name: "New SIP password for extension 1001" }));
    expect(panel.getByText(NEW_SECRET)).toBeInTheDocument();
    await user.click(panel.getByRole("checkbox", { name: "I have saved these details" }));
    await user.click(panel.getByRole("button", { name: "Done" }));
    expect(document.body.textContent).not.toContain(NEW_SECRET);
    expect(JSON.stringify(queryClient.getMutationCache().getAll().map((m) => m.state.data))).not.toContain(NEW_SECRET);
  });

  it("deletes after a confirmation that says the phone stops and its numbers go", async () => {
    let body: unknown;
    server.use(http.post(DELETE, async ({ request }) => {
      body = await request.json();
      return HttpResponse.json({});
    }));
    const { user } = await setup();
    await user.click(screen.getByRole("menuitem", { name: "Delete extension…" }));
    const confirm = within(screen.getByRole("dialog", { name: "Delete extension 1001?" }));
    expect(confirm.getByText("Its phone stops working at once, and any inbound numbers assigned to it are removed. This cannot be undone.")).toBeInTheDocument();
    expect(confirm.getByRole("button", { name: "Cancel" })).toHaveFocus();
    await user.click(confirm.getByRole("button", { name: "Delete extension" }));
    expect(await screen.findByText("Extension 1001 deleted.")).toBeInTheDocument();
    expect(body).toEqual({ tenantId: tenantA.tenantId, extensionId: "x1" });
  });

  it("an extension already gone is explained, not shown as an error code", async () => {
    server.use(http.post(DELETE, () => HttpResponse.json({ code: "not_found", message: "not found" }, { status: 404 })));
    const { user } = await setup();
    await user.click(screen.getByRole("menuitem", { name: "Delete extension…" }));
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Delete extension" }));
    expect(await screen.findByText("This extension no longer exists. It may have been removed.")).toBeInTheDocument();
  });

  // pbx-ivr-flow-graph 5.1 (design D7): the server refuses while an active
  // flow revision routes to the extension and names those flows in an
  // ExtensionInUse error detail; its message names nothing.
  it("shows the refusal naming the flow and keeps the extension", async () => {
    server.use(http.post(DELETE, () => inUse(["Main menu"])));
    const { user } = await setup();
    await user.click(screen.getByRole("menuitem", { name: "Delete extension…" }));
    const confirm = within(screen.getByRole("dialog", { name: "Delete extension 1001?" }));
    await user.click(confirm.getByRole("button", { name: "Delete extension" }));
    expect(await confirm.findByText("Extension 1001 is still used by the call flow Main menu. Change that flow first, then delete it.")).toBeInTheDocument();
    expect(screen.queryByText(/active IVR flow/)).not.toBeInTheDocument();
    expect(screen.queryByText("Extension 1001 deleted.")).not.toBeInTheDocument();
    expect(screen.getByRole("dialog", { name: "Delete extension 1001?" })).toBeInTheDocument();
  });

  it("names every flow, or none when the refusal carries no detail", async () => {
    let withDetail = true;
    server.use(http.post(DELETE, () => (withDetail ? inUse(["Main menu", "<b>After hours</b>"]) : inUse(null))));
    const { user } = await setup();
    await user.click(screen.getByRole("menuitem", { name: "Delete extension…" }));
    const confirm = within(screen.getByRole("dialog"));
    await user.click(confirm.getByRole("button", { name: "Delete extension" }));
    expect(
      await confirm.findByText(
        "Extension 1001 is still used by the call flows Main menu, <b>After hours</b>. Change those flows first, then delete it.",
      ),
    ).toBeInTheDocument();

    withDetail = false;
    await user.click(confirm.getByRole("button", { name: "Delete extension" }));
    expect(await confirm.findByText("Extension 1001 is still used by a call flow. Change that flow first, then delete it.")).toBeInTheDocument();
  });

  // pbx-queues review: a queue whose overflow, no-agents or full
  // destination is the extension also refuses the delete; the detail's
  // queue_names are named, alone or with the flows.
  it("names the queues that send callers to the extension", async () => {
    let flows: string[] = [];
    let queues = ["Sales"];
    server.use(http.post(DELETE, () => inUse(flows, queues)));
    const { user } = await setup();
    await user.click(screen.getByRole("menuitem", { name: "Delete extension…" }));
    const confirm = within(screen.getByRole("dialog"));
    await user.click(confirm.getByRole("button", { name: "Delete extension" }));
    expect(await confirm.findByText("Extension 1001 is still used by the queue Sales. Change that queue first, then delete it.")).toBeInTheDocument();

    queues = ["Billing", "Sales"];
    await user.click(confirm.getByRole("button", { name: "Delete extension" }));
    expect(await confirm.findByText("Extension 1001 is still used by the queues Billing, Sales. Change those queues first, then delete it.")).toBeInTheDocument();

    flows = ["Main menu"];
    queues = ["Sales"];
    await user.click(confirm.getByRole("button", { name: "Delete extension" }));
    expect(
      await confirm.findByText("Extension 1001 is still used by the call flow Main menu and the queue Sales. Change those first, then delete it."),
    ).toBeInTheDocument();
    expect(screen.queryByText("Extension 1001 deleted.")).not.toBeInTheDocument();
  });
});

// inUse is the server's FAILED_PRECONDITION refusal of an extension
// delete, with an ExtensionInUse detail naming flows and queues (or no
// detail when flowNames is null).
function inUse(flowNames: string[] | null, queueNames: string[] = []) {
  const details =
    flowNames === null
      ? []
      : [errorDetail(ExtensionInUseSchema, { flowNames, queueNames })];
  return HttpResponse.json({ code: "failed_precondition", message: "extension is used by an active IVR flow", details }, { status: 400 });
}

describe("assigning an owner", () => {
  const ASSIGN = "http://localhost:3000/atsapbx.v1.PbxService/AssignExtension";
  const UNASSIGN = "http://localhost:3000/atsapbx.v1.PbxService/UnassignExtension";

  it("shows the owner and assigns a membership", async () => {
    let body: unknown;
    server.use(
      http.post(OVERVIEW_URLS.extensions, () => HttpResponse.json({ extensions: [{ ...ext1001, assignedPrincipalId: "p1", assignedPrincipalName: "Ana", assignedPrincipalEmail: "ana@example.test" }] })),
      http.post(OVERVIEW_URLS.principals, () => HttpResponse.json({ principals: [{ principal: { principalId: "p1", displayName: "Ana", email: "ana@example.test", status: "PRINCIPAL_STATUS_ACTIVE" }, roleBindings: [] }] })),
      http.post(ASSIGN, async ({ request }) => {
        body = await request.json();
        return HttpResponse.json({});
      }),
    );
    const user = userEventLib.setup();
    renderApp(routes, "/extensions");
    const row = await screen.findByRole("row", { name: /1001/ });
    expect(row).toHaveTextContent("Ana · ana@example.test");
    await user.click(within(row).getByRole("button", { name: "Actions for extension 1001" }));
    await user.click(screen.getByRole("menuitem", { name: "Change owner…" }));
    const dialog = within(screen.getByRole("dialog", { name: "Assign extension 1001" }));
    await screen.findByRole("option", { name: /Ana/ });
    await user.selectOptions(dialog.getByLabelText("Assigned to"), "p1");
    await user.click(dialog.getByRole("button", { name: "Save assignment" }));
    await waitFor(() => expect(body).toMatchObject({ tenantId: tenantA.tenantId, extensionId: "x1", principalId: "p1" }));
  });

  it("removes an owner by choosing no owner", async () => {
    let called = false;
    server.use(
      http.post(OVERVIEW_URLS.extensions, () => HttpResponse.json({ extensions: [{ ...ext1001, assignedPrincipalId: "p1", assignedPrincipalName: "Ana", assignedPrincipalEmail: "ana@example.test" }] })),
      http.post(UNASSIGN, () => {
        called = true;
        return HttpResponse.json({});
      }),
    );
    const user = userEventLib.setup();
    renderApp(routes, "/extensions");
    const row = await screen.findByRole("row", { name: /1001/ });
    await user.click(within(row).getByRole("button", { name: "Actions for extension 1001" }));
    await user.click(screen.getByRole("menuitem", { name: "Change owner…" }));
    const dialog = within(screen.getByRole("dialog", { name: "Assign extension 1001" }));
    await user.selectOptions(dialog.getByLabelText("Assigned to"), "");
    await user.click(dialog.getByRole("button", { name: "Save assignment" }));
    await waitFor(() => expect(called).toBe(true));
  });
});

describe("assignment edges", () => {
  const ASSIGN = "http://localhost:3000/atsapbx.v1.PbxService/AssignExtension";
  it("shows Unassigned and offers Assign…", async () => {
    server.use(
      http.post(OVERVIEW_URLS.extensions, () => HttpResponse.json({ extensions: [ext1001] })),
      http.post(OVERVIEW_URLS.principals, () => HttpResponse.json({ principals: [{ principal: { principalId: "p2", displayName: "Disabled", email: "off@example.test", status: "PRINCIPAL_STATUS_DISABLED" }, roleBindings: [] }] })),
    );
    const user = userEventLib.setup();
    renderApp(routes, "/extensions");
    const row = await screen.findByRole("row", { name: /1001/ });
    expect(row).toHaveTextContent("Unassigned");
    await user.click(within(row).getByRole("button", { name: "Actions for extension 1001" }));
    await user.click(screen.getByRole("menuitem", { name: "Assign…" }));
    const dialog = within(screen.getByRole("dialog", { name: "Assign extension 1001" }));
    expect(dialog.queryByRole("option", { name: /Disabled/ })).not.toBeInTheDocument();
  });

  it("explains an invalid assignment and can cancel", async () => {
    server.use(
      http.post(OVERVIEW_URLS.extensions, () => HttpResponse.json({ extensions: [ext1001] })),
      http.post(OVERVIEW_URLS.principals, () => HttpResponse.json({ principals: [{ principal: { principalId: "p1", displayName: "Ana", email: "ana@example.test", status: "PRINCIPAL_STATUS_ACTIVE" }, roleBindings: [] }] })),
      http.post(ASSIGN, () => HttpResponse.json({ code: "invalid_argument", message: "no" }, { status: 400 })),
    );
    const user = userEventLib.setup();
    renderApp(routes, "/extensions");
    const row = await screen.findByRole("row", { name: /1001/ });
    await user.click(within(row).getByRole("button", { name: "Actions for extension 1001" }));
    await user.click(screen.getByRole("menuitem", { name: "Assign…" }));
    const dialog = within(screen.getByRole("dialog", { name: "Assign extension 1001" }));
    await screen.findByRole("option", { name: /Ana/ });
    await user.selectOptions(dialog.getByLabelText("Assigned to"), "p1");
    await user.click(dialog.getByRole("button", { name: "Save assignment" }));
    expect(await screen.findByText("Choose an active member of this tenant.")).toBeInTheDocument();
    await user.click(dialog.getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("dialog", { name: "Assign extension 1001" })).not.toBeInTheDocument();
  });
});

describe("assignment fallbacks", () => {
  const ASSIGN = "http://localhost:3000/atsapbx.v1.PbxService/AssignExtension";
  it("handles a principal without a name and a generic save failure", async () => {
    server.use(
      http.post(OVERVIEW_URLS.extensions, () => HttpResponse.json({ extensions: [ext1001] })),
      http.post(OVERVIEW_URLS.principals, () => HttpResponse.json({ principals: [{ principal: { principalId: "p9", status: "PRINCIPAL_STATUS_ACTIVE" }, roleBindings: [] }] })),
      http.post(ASSIGN, () => HttpResponse.json({ code: "internal", message: "no" }, { status: 500 })),
    );
    const user = userEventLib.setup();
    renderApp(routes, "/extensions");
    const row = await screen.findByRole("row", { name: /1001/ });
    await user.click(within(row).getByRole("button", { name: "Actions for extension 1001" }));
    await user.click(screen.getByRole("menuitem", { name: "Assign…" }));
    const dialog = within(screen.getByRole("dialog", { name: "Assign extension 1001" }));
    const option = await screen.findByRole("option", { name: "" });
    expect(option).toHaveValue("p9");
    await user.selectOptions(dialog.getByLabelText("Assigned to"), "p9");
    await user.click(dialog.getByRole("button", { name: "Save assignment" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
  });
});

describe("assignment modal close", () => {
  it("closes when idle and stays while busy", async () => {
    server.use(
      http.post(OVERVIEW_URLS.extensions, () => HttpResponse.json({ extensions: [{ ...ext1001, assignedPrincipalId: "p1", assignedPrincipalName: "Ana", assignedPrincipalEmail: "ana@example.test" }] })),
      http.post(OVERVIEW_URLS.principals, () => HttpResponse.json({ principals: [{ principal: { principalId: "p1", displayName: "Ana", email: "ana@example.test", status: "PRINCIPAL_STATUS_ACTIVE" }, roleBindings: [] }] })),
      http.post("http://localhost:3000/atsapbx.v1.PbxService/AssignExtension", async () => {
        await new Promise((resolve) => setTimeout(resolve, 150));
        return HttpResponse.json({});
      }),
    );
    const user = userEventLib.setup();
    renderApp(routes, "/extensions");
    const row = await screen.findByRole("row", { name: /1001/ });
    await user.click(within(row).getByRole("button", { name: "Actions for extension 1001" }));
    await user.click(screen.getByRole("menuitem", { name: /Assign…|Change owner…/ }));
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Assign extension 1001" })).not.toBeInTheDocument());

    await user.click(within(row).getByRole("button", { name: "Actions for extension 1001" }));
    await user.click(screen.getByRole("menuitem", { name: /Assign…|Change owner…/ }));
    await user.click(screen.getByRole("button", { name: "Save assignment" }));
    await user.keyboard("{Escape}");
    expect(screen.getByRole("dialog", { name: "Assign extension 1001" })).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Assign extension 1001" })).not.toBeInTheDocument());
  });
});
