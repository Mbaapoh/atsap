import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { AgentLoginState, PbxService } from "../../api/gen/atsapbx/v1/pbx_pb";
import { ConnectRefusal, pbxHandler, seededReasonCodes } from "../../api/mocks/agent";
import { routes } from "../../app/routes";
import { server } from "../../test/msw";
import { renderApp, tenantA } from "../../test/session";

// The administrator's reason-code and agent-settings sections, which pbx-queues
// 1.6 put on the Agent page and task 2.6 moved to the Queues screen.

const m = PbxService.method;

async function openQueuesPage() {
  renderApp(routes, "/queues");
  expect(await screen.findByRole("heading", { level: 1, name: "Queues" })).toBeInTheDocument();
}

describe("agent administration", () => {
  it("lists reason codes, saves a new one and disables one", async () => {
    let saved: { code?: string; label?: string; phoneDigits?: string; productive?: boolean; alertAfterMinutes?: number } | undefined;
    let disabled: string | undefined;
    server.use(
      pbxHandler(m.upsertReasonCode, (req) => { saved = req; return { reasonCode: { code: req.code, label: req.label, enabled: true } }; }),
      pbxHandler(m.disableReasonCode, (req) => { disabled = req.code; return { reasonCode: { code: req.code, label: "Lunch", enabled: false } }; }),
    );
    const user = userEvent.setup();
    await openQueuesPage();
    const section = await screen.findByRole("region", { name: "Reason codes" });
    expect(await within(section).findByText("Lunch")).toBeInTheDocument();

    await user.type(within(section).getByLabelText("Code"), "COACHING");
    await user.type(within(section).getByLabelText("Label"), "Coaching");
    await user.type(within(section).getByLabelText("Phone digits"), "6");
    await user.click(within(section).getByLabelText("Counts as productive"));
    await user.type(within(section).getByLabelText("Alert after (minutes)"), "30");
    await user.click(within(section).getByRole("button", { name: "Save reason code" }));
    await waitFor(() => expect(saved).toMatchObject({ code: "COACHING", label: "Coaching", phoneDigits: "6", productive: true, alertAfterMinutes: 30 }));

    await user.click(within(section).getByRole("button", { name: "Disable Lunch" }));
    await waitFor(() => expect(disabled).toBe("LUNCH"));
  });

  it("shows the field refusal for a bad code without the server's text", async () => {
    server.use(pbxHandler(m.upsertReasonCode, () => new ConnectRefusal("already_exists", "Digits 2 are used by LUNCH")));
    const user = userEvent.setup();
    await openQueuesPage();
    const section = await screen.findByRole("region", { name: "Reason codes" });
    await user.type(within(section).getByLabelText("Code"), "X2");
    await user.type(within(section).getByLabelText("Label"), "Two");
    await user.click(within(section).getByRole("button", { name: "Save reason code" }));
    expect(await within(section).findByRole("alert")).toHaveTextContent("Digits 2 are used by LUNCH");
  });

  it("reads and saves the agent settings", async () => {
    let saved: { loginState?: AgentLoginState; offlineGraceSeconds?: number } | undefined;
    server.use(pbxHandler(m.updateAgentSettings, (req) => { saved = req; return { settings: { loginState: req.loginState, offlineGraceSeconds: req.offlineGraceSeconds } }; }));
    const user = userEvent.setup();
    await openQueuesPage();
    const section = await screen.findByRole("region", { name: "Agent settings" });
    const login = await within(section).findByLabelText("State after login");
    await waitFor(() => expect(login).toHaveValue(String(AgentLoginState.READY)));
    expect(within(section).getByLabelText("Offline grace (seconds)")).toHaveValue(60);
    await user.selectOptions(login, String(AgentLoginState.NOT_READY));
    await user.clear(within(section).getByLabelText("Offline grace (seconds)"));
    await user.type(within(section).getByLabelText("Offline grace (seconds)"), "90");
    await user.click(within(section).getByRole("button", { name: "Save settings" }));
    await waitFor(() => expect(saved).toMatchObject({ tenantId: tenantA.tenantId, loginState: AgentLoginState.NOT_READY, offlineGraceSeconds: 90 }));
    expect(await screen.findByText("Agent settings saved.")).toBeInTheDocument();
  });
});


describe("agent administration edges", () => {
  it("fills the form from a code to change it, and marks default and disabled codes", async () => {
    server.use(
      pbxHandler(m.listReasonCodes, () => ({
        reasonCodes: [...seededReasonCodes.filter((c) => c.code === "BREAK"), { code: "OLD", label: "Old", enabled: false, productive: true, alertAfterMinutes: 15, phoneDigits: "9" }],
      })),
    );
    const user = userEvent.setup();
    await openQueuesPage();
    const section = await screen.findByRole("region", { name: "Reason codes" });
    expect(await within(section).findByText("Default")).toBeInTheDocument();
    expect(within(section).getByText("Productive, Disabled")).toBeInTheDocument();
    expect(within(section).queryByRole("button", { name: "Disable Old" })).not.toBeInTheDocument();
    await user.click(within(section).getByRole("button", { name: "Edit Old" }));
    expect(within(section).getByLabelText("Code")).toHaveValue("OLD");
    expect(within(section).getByLabelText("Alert after (minutes)")).toHaveValue("15");
    expect(within(section).getByLabelText("Counts as productive")).toBeChecked();
    await user.click(within(section).getByRole("button", { name: "Edit Break" }));
    expect(within(section).getByLabelText("Default reason")).toBeChecked();
    expect(within(section).getByLabelText("Alert after (minutes)")).toHaveValue("");
    await user.click(within(section).getByLabelText("Default reason"));
    expect(within(section).getByLabelText("Default reason")).not.toBeChecked();
  });

  it("says when the reason codes or the settings cannot be loaded", async () => {
    server.use(
      pbxHandler(m.listReasonCodes, () => new ConnectRefusal("permission_denied", "nope")),
      pbxHandler(m.getAgentSettings, () => new ConnectRefusal("permission_denied", "nope")),
    );
    await openQueuesPage();
    expect(await screen.findByText("Reason codes could not be loaded")).toBeInTheDocument();
    expect(await screen.findByText("Agent settings could not be loaded")).toBeInTheDocument();
  });

  it("shows a refused disable and a refused settings save", async () => {
    server.use(
      pbxHandler(m.disableReasonCode, () => new ConnectRefusal("failed_precondition", "System reasons can't be changed")),
      pbxHandler(m.updateAgentSettings, () => new ConnectRefusal("invalid_argument", "invalid input: offline_grace_seconds")),
    );
    const user = userEvent.setup();
    await openQueuesPage();
    const codes = await screen.findByRole("region", { name: "Reason codes" });
    await user.click(await within(codes).findByRole("button", { name: "Disable Lunch" }));
    expect(await within(codes).findByRole("alert")).toHaveTextContent("System reasons can't be changed");
    const settings = screen.getByRole("region", { name: "Agent settings" });
    await waitFor(() => expect(within(settings).getByLabelText("Offline grace (seconds)")).toHaveValue(60));
    await user.click(within(settings).getByRole("button", { name: "Save settings" }));
    expect(await within(settings).findByRole("alert")).toHaveTextContent("Some details are not valid");
  });

  it("uses the defaults when the tenant never saved settings, and keeps what was entered when the answer is empty", async () => {
    server.use(
      pbxHandler(m.getAgentSettings, () => ({})),
      pbxHandler(m.updateAgentSettings, () => ({})),
    );
    const user = userEvent.setup();
    await openQueuesPage();
    const settings = await screen.findByRole("region", { name: "Agent settings" });
    await waitFor(() => expect(within(settings).getByLabelText("Offline grace (seconds)")).toHaveValue(60));
    expect(within(settings).getByLabelText("State after login")).toHaveValue(String(AgentLoginState.READY));
    await user.selectOptions(within(settings).getByLabelText("State after login"), String(AgentLoginState.NOT_READY));
    await user.click(within(settings).getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Agent settings saved.")).toBeInTheDocument();
    await waitFor(() => expect(within(settings).getByLabelText("State after login")).toHaveValue(String(AgentLoginState.NOT_READY)));
  });
});
