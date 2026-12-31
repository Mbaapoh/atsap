import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { PbxService, QueueAnnounceMode, QueueInUseSchema, QueueJoinWhen, QueueLeaveWhen, QueueStrategy } from "../../api/gen/atsapbx/v1/pbx_pb";
import { ConnectRefusal, pbxHandler } from "../../api/mocks/agent";
import { principalIds, queueFixtures, queueIds, queueLiveFixtures, queueLiveGeneratedAt } from "../../api/mocks/queue";
import { mailboxIds } from "../../api/mocks/voicemail";
import { errorDetail } from "../../api/testing";
import { routes } from "../../app/routes";
import { server } from "../../test/msw";
import { renderApp, signedIn, tenantA } from "../../test/session";
import { http, HttpResponse } from "msw";

// pbx-queues task 2.6 (coverage.md, "A tenant administrator configures
// queues through the public API" and "Queues and agent state are managed in
// the console by role"): the Queues screen against the frozen 2.0c contract,
// answered by the typed MSW handlers in api/mocks/queue.ts.
//
// UI contract the tests drive:
// - "Queues" lists the tenant's queues (a table named "Queues of this
//   tenant"); an administrator has "Add queue" and per-row "Edit <name>",
//   "Members of <name>" and "Delete <name>"; a supervisor can read only.
// - The queue dialog groups its fields (General, Ringing and agents,
//   Waiting callers, Destinations, Announcements, Reporting). Each of the
//   three destinations is a group named "Overflow destination",
//   "No-agents destination" and "Full destination", whose "Type" picker
//   offers Hang up, Extension, Another call flow, External number and Queue
//   (and "Not set" for the optional two), with the value field of the kind
//   and, for a queue, a "Priority".
// - A refusal stays in the open dialog: on the field it names, else in an
//   alert, never as the server sent it.
// - The members dialog ("Members of <name>") lists members by position and
//   has the form "Add or change a member".

const m = PbxService.method;
const LIST_PRINCIPALS = "http://localhost:3000/atsapbx.v1.IdentityService/ListPrincipals";

const person = (principalId: string, displayName: string) => ({
  principal: { principalId, displayName, email: `${displayName.split(" ")[0]?.toLowerCase() ?? "x"}@acme.test`, status: "PRINCIPAL_STATUS_ACTIVE" },
});

function people() {
  server.use(
    http.post(LIST_PRINCIPALS, () =>
      HttpResponse.json({
        principals: [
          person(principalIds.ana, "Ana Ndip"),
          person(principalIds.ben, "Ben Tabi"),
          person(principalIds.chi, "Chi Fon"),
          person(principalIds.dora, "Dora Ewane"),
          { principal: { principalId: "gone", displayName: "Gone Away", email: "g@acme.test", status: "PRINCIPAL_STATUS_DISABLED" } },
        ],
      }),
    ),
  );
}

async function openQueues(state = signedIn()) {
  renderApp(routes, "/queues", state);
  expect(await screen.findByRole("heading", { level: 1, name: "Queues" })).toBeInTheDocument();
  return userEvent.setup({ delay: null });
}

// openAdd opens the Add dialog once the destination lookups have loaded.
async function openAdd(user: UserEvent) {
  const add = await screen.findByRole("button", { name: "Add queue" });
  await waitFor(() => expect(add).toBeEnabled());
  await user.click(add);
}

async function rowOf(name: string) {
  const table = await screen.findByRole("table", { name: "Queues of this tenant" });
  return within(await within(table).findByRole("row", { name: new RegExp(name) }));
}

async function openDialog(user: UserEvent, name: string, action: "Edit" | "Members of" | "Delete") {
  const row = await rowOf(name);
  const button = row.getByRole("button", { name: `${action} ${name}` });
  await waitFor(() => expect(button).toBeEnabled());
  await user.click(button);
  return screen.findByRole("dialog");
}

const group = (scope: ReturnType<typeof within>, name: string) => scope.getByRole("group", { name });

describe("queue list", () => {
  it("lists the tenant's queues with strategy, members and state", async () => {
    await openQueues();
    const support = await rowOf("Support");
    expect(support.getByText("600")).toBeInTheDocument();
    expect(support.getByText("Longest idle")).toBeInTheDocument();
    expect(support.getByText("2")).toBeInTheDocument();
    expect(support.getByText("Enabled")).toBeInTheDocument();
    expect((await rowOf("Sales")).getByText("Ring all")).toBeInTheDocument();
  });

  it("says so when there are no queues, and when they cannot be read", async () => {
    server.use(pbxHandler(m.listQueues, () => ({ queues: [] })));
    await openQueues();
    expect(await screen.findByText("No queues yet.")).toBeInTheDocument();
  });

  it("reports an unreadable list in console words", async () => {
    server.use(pbxHandler(m.listQueues, () => new ConnectRefusal("permission_denied", "pq: leaked")));
    await openQueues();
    expect(await screen.findByText("Queues could not be loaded")).toBeInTheDocument();
    expect(screen.queryByText(/pq:/)).not.toBeInTheDocument();
  });

  it("marks a disabled queue", async () => {
    server.use(pbxHandler(m.listQueues, () => ({ queues: [{ ...queueFixtures.sales, settings: { ...queueFixtures.sales.settings!, enabled: false } }] })));
    await openQueues();
    expect((await rowOf("Sales")).getByText("Disabled")).toBeInTheDocument();
  });

  it("gives a supervisor the list and the members to read, and no way to change them", async () => {
    const user = await openQueues(signedIn({ memberships: [{ ...tenantA, roles: ["SUPERVISOR"] }] }));
    expect(screen.queryByRole("button", { name: "Add queue" })).not.toBeInTheDocument();
    const dialog = await openDialog(user, "Support", "Members of");
    expect(await within(dialog).findByText("Ana Ndip")).toBeInTheDocument();
    expect(within(dialog).queryByRole("form", { name: "Add or change a member" })).not.toBeInTheDocument();
    expect(within(dialog).queryByRole("button", { name: "Remove Ana Ndip" })).not.toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "Close" }));
    const support = await rowOf("Support");
    expect(support.queryByRole("button", { name: "Edit Support" })).not.toBeInTheDocument();
    expect(support.queryByRole("button", { name: "Delete Support" })).not.toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Reason codes" })).not.toBeInTheDocument();
  });

  it("tells a member who may not read queues so, and sends nothing", async () => {
    let asked = false;
    server.use(pbxHandler(m.listQueues, () => { asked = true; return { queues: [] }; }));
    renderApp(routes, "/queues", signedIn({ memberships: [{ ...tenantA, roles: ["AGENT"] }] }));
    expect(await screen.findByText(/needs administrator or supervisor rights/)).toBeInTheDocument();
    expect(asked).toBe(false);
  });
});

describe("queue form", () => {
  it("creates a queue with two members and an overflow", async () => {
    people();
    let created: { settings?: { name?: string; strategy?: number; overflowDestination?: { kind?: string }; ringSeconds?: number; maxWaitSeconds?: number } } | undefined;
    server.use(pbxHandler(m.createQueue, (req) => { created = req; return { queue: { queueId: queueIds.created, settings: req.settings, etag: "1" } }; }));
    const added: { principalId: string; position: number; penalty: number; enabled: boolean }[] = [];
    server.use(pbxHandler(m.addQueueMember, (req) => {
      added.push(req);
      return { member: { principalId: req.principalId, displayName: "x", position: req.position, penalty: req.penalty, enabled: req.enabled } };
    }));
    const user = await openQueues();
    await openAdd(user);
    const dialog = await screen.findByRole("dialog", { name: "Add a queue" });
    await user.type(within(dialog).getByLabelText("Name"), "Help desk");
    await user.selectOptions(within(dialog).getByLabelText("Strategy"), String(QueueStrategy.ROUND_ROBIN));
    const overflow = group(within(dialog), "Overflow destination");
    await user.selectOptions(within(overflow).getByLabelText("Type"), "hangup");
    await user.click(within(dialog).getByRole("button", { name: "Create queue" }));
    await waitFor(() => expect(created?.settings).toMatchObject({ name: "Help desk", strategy: QueueStrategy.ROUND_ROBIN, overflowDestination: { kind: "hangup" }, ringSeconds: 15, maxWaitSeconds: 600 }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(await screen.findByText("Queue Help desk created.")).toBeInTheDocument();

    // Two members, in order, one with a penalty (Sales has none yet).
    const members = await openDialog(user, "Sales", "Members of");
    const form = await within(members).findByRole("form", { name: "Add or change a member" });
    await user.selectOptions(await within(form).findByLabelText("Person"), principalIds.ana);
    await user.click(within(form).getByRole("button", { name: "Add member" }));
    await waitFor(() => expect(added).toHaveLength(1));
    await user.selectOptions(within(form).getByLabelText("Person"), principalIds.ben);
    await user.clear(within(form).getByLabelText("Position"));
    await user.type(within(form).getByLabelText("Position"), "2");
    await user.type(within(form).getByLabelText("Penalty"), "1");
    await user.click(within(form).getByRole("button", { name: "Add member" }));
    await waitFor(() => expect(added).toHaveLength(2));
    expect(added[0]).toMatchObject({ principalId: principalIds.ana, position: 1, penalty: 0, enabled: true });
    expect(added[1]).toMatchObject({ principalId: principalIds.ben, position: 2, penalty: 1, enabled: true });
    expect(within(form).queryByRole("option", { name: "Gone Away" })).not.toBeInTheDocument();
  });

  it("shows help for each of the six strategies", async () => {
    const user = await openQueues();
    await openAdd(user);
    const dialog = await screen.findByRole("dialog");
    const strategy = within(dialog).getByLabelText("Strategy");
    const expected: [QueueStrategy, RegExp][] = [
      [QueueStrategy.RING_ALL, /every available member at once/],
      [QueueStrategy.LONGEST_IDLE, /longest since their last queue call/],
      [QueueStrategy.ROUND_ROBIN, /turns/],
      [QueueStrategy.FEWEST_CALLS, /fewest queue calls/],
      [QueueStrategy.LINEAR, /always .* listed order/i],
      [QueueStrategy.RANDOM, /random/],
    ];
    for (const [value, text] of expected) {
      await user.selectOptions(strategy, String(value));
      expect(strategy).toHaveAccessibleDescription(text);
    }
  });

  it("edits a queue with the etag it read and sends the whole settings", async () => {
    let sent: { queueId?: string; etag?: string; settings?: { name?: string; ringSeconds?: number; overflowDestination?: { kind?: string }; number?: string } } | undefined;
    server.use(pbxHandler(m.updateQueue, (req) => { sent = req; return { queue: { queueId: req.queueId, settings: req.settings, etag: "2" } }; }));
    const user = await openQueues();
    const dialog = await openDialog(user, "Support", "Edit");
    expect(within(dialog).getByLabelText("Name")).toHaveValue("Support");
    expect(within(dialog).getByLabelText("Number (optional)")).toHaveValue("600");
    const ring = within(dialog).getByLabelText("Ring time (seconds)");
    await user.clear(ring);
    await user.type(ring, "25");
    await user.click(within(dialog).getByRole("button", { name: "Save queue" }));
    await waitFor(() => expect(sent).toMatchObject({ queueId: queueIds.support, etag: "1", settings: { name: "Support", number: "600", ringSeconds: 25, overflowDestination: { kind: "hangup" } } }));
    expect(await screen.findByText("Queue Support saved.")).toBeInTheDocument();
  });

  it("asks for an overflow before sending anything", async () => {
    let sent = false;
    server.use(pbxHandler(m.createQueue, () => { sent = true; return {}; }));
    const user = await openQueues();
    await openAdd(user);
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("Name"), "Help desk");
    await user.click(within(dialog).getByRole("button", { name: "Create queue" }));
    const type = within(group(within(dialog), "Overflow destination")).getByLabelText("Type");
    expect(type).toBeInvalid();
    expect(type).toHaveAccessibleDescription(expect.stringContaining("Choose where calls go after the maximum wait"));
    expect(type).toHaveFocus();
    expect(sent).toBe(false);
  });

  it("keeps the dialog and input on a self-overflow refusal", async () => {
    const user = await openQueues();
    const dialog = await openDialog(user, "Support", "Edit");
    const overflow = group(within(dialog), "Overflow destination");
    await user.selectOptions(within(overflow).getByLabelText("Type"), "queue");
    await user.selectOptions(within(overflow).getByLabelText("Queue"), queueIds.support);
    await user.clear(within(dialog).getByLabelText("Name"));
    await user.type(within(dialog).getByLabelText("Name"), "Support 2");
    await user.click(within(dialog).getByRole("button", { name: "Save queue" }));
    const type = within(group(within(dialog), "Overflow destination")).getByLabelText("Type");
    await waitFor(() => expect(type).toHaveAccessibleDescription(expect.stringContaining("A queue can't overflow to itself")));
    expect(type).toBeInvalid();
    expect(screen.getByRole("dialog")).toBe(dialog);
    expect(within(dialog).getByLabelText("Name")).toHaveValue("Support 2");
  });

  it("shows the range error on the announcement field", async () => {
    const user = await openQueues();
    const dialog = await openDialog(user, "Support", "Edit");
    const every = within(dialog).getByLabelText("Repeat announcement every (seconds)");
    await user.clear(every);
    await user.type(every, "20");
    await user.click(within(dialog).getByRole("button", { name: "Save queue" }));
    await waitFor(() => expect(every).toHaveAccessibleDescription(expect.stringContaining("Announcements every 20 s are too frequent (30-600)")));
    expect(every).toBeInvalid();
    expect(every).toHaveFocus();
    expect(screen.getByRole("dialog")).toBe(dialog);
  });

  it("shows a duplicate name on the Name field", async () => {
    const user = await openQueues();
    const dialog = await openDialog(user, "Support", "Edit");
    const name = within(dialog).getByLabelText("Name");
    await user.clear(name);
    await user.type(name, "Sales");
    await user.click(within(dialog).getByRole("button", { name: "Save queue" }));
    await waitFor(() => expect(name).toHaveAccessibleDescription(expect.stringContaining("A queue called Sales exists")));
  });

  it("explains a stale save with the standard copy and reloads on request", async () => {
    server.use(pbxHandler(m.updateQueue, () => new ConnectRefusal("aborted", "Someone else changed this queue; reload")));
    const user = await openQueues();
    const dialog = await openDialog(user, "Support", "Edit");
    const name = within(dialog).getByLabelText("Name");
    await user.type(name, " 2");
    await user.click(within(dialog).getByRole("button", { name: "Save queue" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("This cannot be done in the current state. Reload and try again.");
    expect(within(dialog).getByRole("button", { name: "Save queue" })).toBeDisabled();
    await user.click(within(dialog).getByRole("button", { name: "Reload queue" }));
    await waitFor(() => expect(within(screen.getByRole("dialog")).getByLabelText("Name")).toHaveValue("Support"));
    expect(within(screen.getByRole("dialog")).queryByRole("alert")).not.toBeInTheDocument();
    expect(within(screen.getByRole("dialog")).getByRole("button", { name: "Save queue" })).toBeEnabled();
  });

  it("never shows server text it does not recognise", async () => {
    server.use(pbxHandler(m.updateQueue, () => new ConnectRefusal("invalid_argument", "pq: relation queues leaked")));
    const user = await openQueues();
    const dialog = await openDialog(user, "Support", "Edit");
    await user.click(within(dialog).getByRole("button", { name: "Save queue" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("Some details are not valid");
    expect(screen.queryByText(/pq:/)).not.toBeInTheDocument();
  });

  it("falls back to generic copy by code when a documented text is reworded", async () => {
    server.use(pbxHandler(m.updateQueue, () => new ConnectRefusal("invalid_argument", "Choose an overflow, please")));
    const user = await openQueues();
    const dialog = await openDialog(user, "Support", "Edit");
    await user.click(within(dialog).getByRole("button", { name: "Save queue" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("Some details are not valid");
    expect(screen.queryByText(/Choose an overflow/)).not.toBeInTheDocument();
  });

  it("sends every setting group as edited", async () => {
    let sent: Record<string, unknown> | undefined;
    server.use(pbxHandler(m.updateQueue, (req) => { sent = { ...req.settings }; return { queue: { queueId: req.queueId, settings: req.settings, etag: "2" } }; }));
    const user = await openQueues();
    const dialog = await openDialog(user, "Support", "Edit");
    const d = within(dialog);
    // Typing every field one key at a time is slow under coverage: set them.
    const number = (label: string, value: string) => fireEvent.change(d.getByLabelText(label), { target: { value } });
    await user.selectOptions(d.getByLabelText("Strategy"), String(QueueStrategy.LINEAR));
    number("Weight", "3");
    await user.click(d.getByLabelText("Queue enabled"));
    number("Ring time (seconds)", "30");
    number("Retry after (seconds)", "10");
    number("Pause agent after missed calls", "4");
    number("Wrap-up (seconds)", "45");
    await user.click(d.getByLabelText("Ring agents already on a call"));
    number("Maximum wait (seconds)", "900");
    number("Maximum waiting callers", "80");
    number("Leave grace (seconds)", "60");
    await user.selectOptions(d.getByLabelText("Callers can join"), String(QueueJoinWhen.READY));
    await user.selectOptions(d.getByLabelText("Callers leave when"), String(QueueLeaveWhen.NEVER));
    await user.selectOptions(d.getByLabelText("Announce"), String(QueueAnnounceMode.EWT));
    number("First announcement after (seconds)", "20");
    number("Repeat announcement every (seconds)", "90");
    number("Periodic prompt every (seconds)", "120");
    number("Join prompt", "welcome");
    number("Periodic prompt", "hold");
    number("Agent announcement prompt", "agent");
    number("Service level threshold (seconds)", "30");
    number("Short abandon threshold (seconds)", "8");
    await user.click(d.getByRole("button", { name: "Save queue" }));
    await waitFor(() => expect(sent).toBeDefined());
    expect(sent).toMatchObject({
      strategy: QueueStrategy.LINEAR, weight: 3, enabled: false, ringSeconds: 30, retrySeconds: 10, autopauseAfterMissed: 4, wrapupSeconds: 45,
      ringInUse: true, maxWaitSeconds: 900, maxWaiting: 80, leaveGraceSeconds: 60, joinWhen: QueueJoinWhen.READY, leaveWhen: QueueLeaveWhen.NEVER,
      announceMode: QueueAnnounceMode.EWT, announceFirstSeconds: 20, announceEverySeconds: 90, periodicEverySeconds: 120,
      joinPrompt: "welcome", periodicPrompt: "hold", agentAnnouncePrompt: "agent", slThresholdSeconds: 30, shortAbandonSeconds: 8,
    });
  });

  it("closes on Escape unless a save is running", async () => {
    const user = await openQueues();
    await openDialog(user, "Support", "Edit");
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("closes without saving on Cancel", async () => {
    const user = await openQueues();
    const dialog = await openDialog(user, "Support", "Edit");
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });
});

describe("queue destinations", () => {
  async function fill(user: UserEvent) {
    await openAdd(user);
    const dialog = await screen.findByRole("dialog");
    await user.type(within(dialog).getByLabelText("Name"), "Help desk");
    return dialog;
  }

  it("sends an extension, a call flow, an external number and a queue with its priority", async () => {
    server.use(
      http.post("http://localhost:3000/atsapbx.v1.PbxService/ListExtensions", () => HttpResponse.json({ extensions: [{ extensionId: "x1", number: "1001", displayName: "Reception" }] })),
      http.post("http://localhost:3000/atsapbx.v1.PbxService/ListFlows", () => HttpResponse.json({ flows: [{ flowId: "f1", number: "4420", name: "Main line", activeVersion: 1 }] })),
    );
    let created: { settings?: { overflowDestination?: { kind?: string; ref?: string }; noAgentsDestination?: { kind?: string; ref?: string }; fullDestination?: { kind?: string; ref?: string } } } | undefined;
    server.use(pbxHandler(m.createQueue, (req) => { created = req; return { queue: { queueId: queueIds.created, settings: req.settings, etag: "1" } }; }));
    const user = await openQueues();
    const dialog = await fill(user);
    const overflow = group(within(dialog), "Overflow destination");
    await user.selectOptions(within(overflow).getByLabelText("Type"), "queue");
    await user.selectOptions(within(overflow).getByLabelText("Queue"), queueIds.sales);
    await user.clear(within(overflow).getByLabelText("Priority"));
    await user.type(within(overflow).getByLabelText("Priority"), "3");
    const noAgents = group(within(dialog), "No-agents destination");
    await user.selectOptions(within(noAgents).getByLabelText("Type"), "extension");
    await user.selectOptions(await within(noAgents).findByLabelText("Extension"), "x1");
    const full = group(within(dialog), "Full destination");
    await user.selectOptions(within(full).getByLabelText("Type"), "external");
    await user.type(within(full).getByLabelText("External number"), "+237699000000");
    await user.click(within(dialog).getByRole("button", { name: "Create queue" }));
    await waitFor(() => expect(created).toBeDefined());
    const s = created?.settings;
    expect(s?.overflowDestination?.kind).toBe("queue");
    expect(JSON.parse(s?.overflowDestination?.ref ?? "")).toEqual({ queue_id: queueIds.sales, priority: 3 });
    expect(s?.noAgentsDestination).toMatchObject({ kind: "extension", ref: "x1" });
    expect(s?.fullDestination).toMatchObject({ kind: "external", ref: "+237699000000" });
  });

  it("offers another call flow and clears an optional destination with Not set", async () => {
    server.use(http.post("http://localhost:3000/atsapbx.v1.PbxService/ListFlows", () => HttpResponse.json({ flows: [{ flowId: "f1", number: "4420", name: "Main line", activeVersion: 1 }] })));
    let created: { settings?: { noAgentsDestination?: { kind?: string; ref?: string }; fullDestination?: unknown } } | undefined;
    server.use(pbxHandler(m.createQueue, (req) => { created = req; return { queue: { queueId: queueIds.created, settings: req.settings, etag: "1" } }; }));
    const user = await openQueues();
    const dialog = await fill(user);
    await user.selectOptions(within(group(within(dialog), "Overflow destination")).getByLabelText("Type"), "hangup");
    const noAgents = group(within(dialog), "No-agents destination");
    await user.selectOptions(within(noAgents).getByLabelText("Type"), "flow");
    await user.selectOptions(await within(noAgents).findByLabelText("Call flow"), "f1");
    const full = group(within(dialog), "Full destination");
    await user.selectOptions(within(full).getByLabelText("Type"), "hangup");
    await user.selectOptions(within(full).getByLabelText("Type"), "");
    await user.click(within(dialog).getByRole("button", { name: "Create queue" }));
    await waitFor(() => expect(created).toBeDefined());
    expect(created?.settings?.noAgentsDestination).toMatchObject({ kind: "flow", ref: "f1" });
    expect(created?.settings?.fullDestination).toBeUndefined();
  });

  it("reads a saved destination back into its fields", async () => {
    server.use(
      http.post("http://localhost:3000/atsapbx.v1.PbxService/ListQueues", () =>
        HttpResponse.json({
          queues: [{
            queueId: queueIds.support,
            etag: "1",
            memberCount: 2,
            settings: {
              name: "Support",
              strategy: "QUEUE_STRATEGY_LONGEST_IDLE",
              joinWhen: "QUEUE_JOIN_WHEN_STAFFED",
              leaveWhen: "QUEUE_LEAVE_WHEN_UNSTAFFED",
              announceMode: "QUEUE_ANNOUNCE_MODE_BOTH",
              overflowDestination: { kind: "queue", ref: JSON.stringify({ queue_id: queueIds.sales, priority: 4 }) },
              fullDestination: { kind: "external", ref: "+237600" },
              enabled: true,
            },
          }],
        }),
      ),
    );
    const user = await openQueues();
    const dialog = await openDialog(user, "Support", "Edit");
    const overflow = group(within(dialog), "Overflow destination");
    expect(within(overflow).getByLabelText("Queue")).toHaveValue(queueIds.sales);
    expect(within(overflow).getByLabelText("Priority")).toHaveValue(4);
    expect(within(group(within(dialog), "Full destination")).getByLabelText("External number")).toHaveValue("+237600");
  });

  // pbx-voicemail 3.7 (coverage.md, "A queue can send waiting callers to a mailbox"):
  // Voicemail is offered in overflow, no-agents and full pickers.
  it("offers Voicemail in the overflow picker", async () => {
    let created: { settings?: { overflowDestination?: { kind?: string; ref?: string }; noAgentsDestination?: { kind?: string; ref?: string }; fullDestination?: { kind?: string; ref?: string } } } | undefined;
    server.use(pbxHandler(m.createQueue, (req) => { created = req; return { queue: { queueId: queueIds.created, settings: req.settings, etag: "1" } }; }));
    const user = await openQueues();
    const dialog = await fill(user);
    const overflow = group(within(dialog), "Overflow destination");
    await user.selectOptions(within(overflow).getByLabelText("Type"), "voicemail");
    const overflowMailbox = within(overflow).getByLabelText("Mailbox");
    expect(within(overflowMailbox).getAllByRole("option").map((o) => o.textContent)).toEqual([
      "Choose a mailbox",
      "1001 · Ana Ndip",
      "1002 · Ben Tabi",
      "1003 · Lobby",
    ]);
    await user.selectOptions(overflowMailbox, mailboxIds.ana);
    await user.selectOptions(overflowMailbox, "");
    await user.selectOptions(overflowMailbox, mailboxIds.ana);

    const noAgents = group(within(dialog), "No-agents destination");
    await user.selectOptions(within(noAgents).getByLabelText("Type"), "voicemail");
    await user.selectOptions(within(noAgents).getByLabelText("Mailbox"), mailboxIds.ben);

    const full = group(within(dialog), "Full destination");
    await user.selectOptions(within(full).getByLabelText("Type"), "voicemail");
    await user.selectOptions(within(full).getByLabelText("Mailbox"), mailboxIds.ana);

    await user.click(within(dialog).getByRole("button", { name: "Create queue" }));
    await waitFor(() => expect(created).toBeDefined());
    expect(created?.settings?.overflowDestination?.kind).toBe("voicemail");
    expect(JSON.parse(created?.settings?.overflowDestination?.ref ?? "")).toEqual({ mailbox_id: mailboxIds.ana });
    expect(created?.settings?.noAgentsDestination?.kind).toBe("voicemail");
    expect(JSON.parse(created?.settings?.noAgentsDestination?.ref ?? "")).toEqual({ mailbox_id: mailboxIds.ben });
    expect(created?.settings?.fullDestination?.kind).toBe("voicemail");
    expect(JSON.parse(created?.settings?.fullDestination?.ref ?? "")).toEqual({ mailbox_id: mailboxIds.ana });
  });
});

describe("queue members", () => {
  async function members(user: UserEvent, name = "Support") {
    people();
    const dialog = await openDialog(user, name, "Members of");
    const form = await within(dialog).findByRole("form", { name: "Add or change a member" });
    await within(form).findByRole("option", { name: "Dora Ewane" });
    return { dialog, form };
  }

  it("lists members in order with their penalty and state", async () => {
    const user = await openQueues();
    const { dialog } = await members(user);
    const rows = within(dialog).getAllByRole("row").slice(1);
    expect(rows[0]).toHaveTextContent("1Ana Ndip0Enabled");
    expect(rows[1]).toHaveTextContent("2Ben Tabi1Enabled");
  });

  it("shows 'Ana has no extension' in the member dialog", async () => {
    const user = await openQueues();
    const { dialog, form } = await members(user);
    await user.selectOptions(within(form).getByLabelText("Person"), principalIds.chi);
    await user.clear(within(form).getByLabelText("Position"));
    await user.type(within(form).getByLabelText("Position"), "3");
    await user.click(within(form).getByRole("button", { name: "Add member" }));
    const personField = within(form).getByLabelText("Person");
    await waitFor(() => expect(personField).toHaveAccessibleDescription(expect.stringContaining("Chi Fon has no extension")));
    expect(personField).toBeInvalid();
    expect(screen.getByRole("dialog")).toBe(dialog);
  });

  it("refuses a person who is already a member", async () => {
    const user = await openQueues();
    const { form } = await members(user);
    await user.selectOptions(within(form).getByLabelText("Person"), principalIds.ana);
    await user.clear(within(form).getByLabelText("Position"));
    await user.type(within(form).getByLabelText("Position"), "3");
    await user.click(within(form).getByRole("button", { name: "Add member" }));
    await waitFor(() => expect(within(form).getByLabelText("Person")).toHaveAccessibleDescription(expect.stringContaining("Ana Ndip is already in this queue")));
  });

  it("shows a taken position and a refused penalty on their fields", async () => {
    server.use(pbxHandler(m.addQueueMember, (req) => (req.penalty === 9 ? new ConnectRefusal("invalid_argument", "Penalty must be 0-9") : new ConnectRefusal("already_exists", "Position 1 is taken"))));
    const user = await openQueues();
    const { form } = await members(user, "Sales");
    await user.selectOptions(within(form).getByLabelText("Person"), principalIds.dora);
    await user.click(within(form).getByRole("button", { name: "Add member" }));
    await waitFor(() => expect(within(form).getByLabelText("Position")).toHaveAccessibleDescription(expect.stringContaining("Position 1 is taken")));
    await user.type(within(form).getByLabelText("Penalty"), "9");
    await user.click(within(form).getByRole("button", { name: "Add member" }));
    await waitFor(() => expect(within(form).getByLabelText("Penalty")).toHaveAccessibleDescription(expect.stringContaining("Penalty must be 0-9")));
  });

  it("changes a member's order, penalty and enabled flag", async () => {
    let sent: { principalId?: string; position?: number; penalty?: number; enabled?: boolean } | undefined;
    server.use(pbxHandler(m.updateQueueMember, (req) => { sent = req; return { member: { principalId: req.principalId, displayName: "Ben Tabi", position: req.position, penalty: req.penalty, enabled: req.enabled } }; }));
    const user = await openQueues();
    const { dialog, form } = await members(user);
    await user.click(within(dialog).getByRole("button", { name: "Edit Ben Tabi" }));
    expect(within(form).getByLabelText("Person")).toBeDisabled();
    expect(within(form).getByLabelText("Position")).toHaveValue(2);
    expect(within(form).getByLabelText("Penalty")).toHaveValue(1);
    await user.clear(within(form).getByLabelText("Position"));
    await user.type(within(form).getByLabelText("Position"), "5");
    await user.clear(within(form).getByLabelText("Penalty"));
    await user.type(within(form).getByLabelText("Penalty"), "4");
    await user.click(within(form).getByLabelText("Enabled"));
    await user.click(within(form).getByRole("button", { name: "Save member" }));
    await waitFor(() => expect(sent).toMatchObject({ principalId: principalIds.ben, position: 5, penalty: 4, enabled: false }));
    expect(await screen.findByText("Ben Tabi saved.")).toBeInTheDocument();
  });

  it("removes a member after asking", async () => {
    let removed: string | undefined;
    server.use(pbxHandler(m.removeQueueMember, (req) => { removed = req.principalId; return {}; }));
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(true);
    const user = await openQueues();
    const { dialog } = await members(user);
    await user.click(within(dialog).getByRole("button", { name: "Remove Ana Ndip" }));
    expect(confirm).toHaveBeenCalledWith(expect.stringContaining("Ana Ndip"));
    await waitFor(() => expect(removed).toBe(principalIds.ana));
    confirm.mockReturnValue(false);
    removed = undefined;
    await user.click(within(dialog).getByRole("button", { name: "Remove Ben Tabi" }));
    expect(removed).toBeUndefined();
    confirm.mockRestore();
  });

  it("shows a refused removal in the dialog", async () => {
    server.use(pbxHandler(m.removeQueueMember, () => new ConnectRefusal("not_found", "No such member")));
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(true);
    const user = await openQueues();
    const { dialog } = await members(user);
    await user.click(within(dialog).getByRole("button", { name: "Remove Ana Ndip" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("This item no longer exists");
    confirm.mockRestore();
  });

  it("says when a queue has no members, and when they cannot be read", async () => {
    server.use(pbxHandler(m.getQueue, () => new ConnectRefusal("permission_denied", "pq: leaked")));
    const user = await openQueues();
    const dialog = await openDialog(user, "Sales", "Members of");
    expect(await within(dialog).findByText("Members could not be loaded")).toBeInTheDocument();
  });

  it("closes on Escape", async () => {
    const user = await openQueues();
    await members(user);
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });

  it("asks for a person before sending, and lets a change be cancelled", async () => {
    let sent = false;
    server.use(pbxHandler(m.addQueueMember, () => { sent = true; return {}; }));
    const user = await openQueues();
    const { dialog, form } = await members(user);
    await user.click(within(form).getByRole("button", { name: "Add member" }));
    expect(within(form).getByLabelText("Person")).toHaveAccessibleDescription(expect.stringContaining("Choose a person"));
    expect(sent).toBe(false);
    await user.click(within(dialog).getByRole("button", { name: "Edit Ana Ndip" }));
    await user.click(within(form).getByRole("button", { name: "Cancel change" }));
    expect(within(form).getByLabelText("Person")).toBeEnabled();
    expect(within(form).getByLabelText("Person")).toHaveValue("");
  });

  it("shows a refusal that names no field as an alert in the dialog", async () => {
    server.use(pbxHandler(m.addQueueMember, () => new ConnectRefusal("resource_exhausted", "A queue can have 500 members")));
    const user = await openQueues();
    const { dialog, form } = await members(user);
    await user.selectOptions(within(form).getByLabelText("Person"), principalIds.dora);
    await user.click(within(form).getByRole("button", { name: "Add member" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("A queue can have 500 members");
  });

  it("says when there are no members yet", async () => {
    const user = await openQueues();
    const { dialog } = await members(user, "Sales");
    expect(within(dialog).getByText("No members yet.")).toBeInTheDocument();
    expect(within(dialog).getByLabelText("Position")).toHaveValue(1);
  });
});

describe("deleting a queue", () => {
  async function confirmDelete(user: UserEvent, name: string) {
    const dialog = await openDialog(user, name, "Delete");
    expect(dialog).toHaveAccessibleName(`Delete queue ${name}?`);
    await user.click(within(dialog).getByRole("button", { name: "Delete queue" }));
    return dialog;
  }

  it("deletes after asking", async () => {
    let deleted: string | undefined;
    server.use(pbxHandler(m.deleteQueue, (req) => { deleted = req.queueId; return {}; }));
    const user = await openQueues();
    await confirmDelete(user, "Support");
    await waitFor(() => expect(deleted).toBe(queueIds.support));
    expect(await screen.findByText("Queue Support deleted.")).toBeInTheDocument();
  });

  it("shows 'Used by: Main menu' when deleting a queue in use", async () => {
    const user = await openQueues();
    const dialog = await confirmDelete(user, "Sales");
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("Used by: Main menu");
    expect(screen.getByRole("dialog")).toBe(dialog);
  });

  it("names the other queues that send callers here", async () => {
    server.use(pbxHandler(m.listQueues, () => ({ queues: [{ ...queueFixtures.support, queueId: queueIds.overflowTarget, settings: { ...queueFixtures.support.settings!, name: "Overflow" } }] })));
    const user = await openQueues();
    const dialog = await confirmDelete(user, "Overflow");
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("Other queues send callers here: Sales overflow");
  });

  it("gives the count of waiting callers", async () => {
    const user = await openQueues();
    const dialog = await confirmDelete(user, "Billing");
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("3 callers are waiting");
  });

  it("says it plainly when the server names nothing", async () => {
    server.use(pbxHandler(m.deleteQueue, () => new ConnectRefusal("failed_precondition", "something", [errorDetail(QueueInUseSchema, { waitingCallers: 1 })])));
    const user = await openQueues();
    const dialog = await confirmDelete(user, "Support");
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("1 caller is waiting");
    server.use(pbxHandler(m.deleteQueue, () => new ConnectRefusal("failed_precondition", "pq: raw")));
    await user.click(within(dialog).getByRole("button", { name: "Delete queue" }));
    await waitFor(() => expect(within(dialog).getByRole("alert")).toHaveTextContent("This cannot be done in the current state"));
    expect(screen.queryByText(/pq:/)).not.toBeInTheDocument();
  });

  it("lets Cancel close the question", async () => {
    const user = await openQueues();
    const dialog = await openDialog(user, "Support", "Delete");
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
  });
});

// pbx-queues task 5.2 (coverage.md, "Queue status is readable by permitted
// roles"): the status panel on the Queues screen against the frozen 5.0c
// GetQueueLive contract, answered by api/mocks/queue.ts.
//
// UI contract the tests drive:
// - a region "Queue status" with "Updated N s ago" (from the snapshot's
//   generated_at), a table "Status by queue" (Queue, Waiting, Longest wait
//   and the agents per state), a "Show details for" picker, and for the
//   chosen queue a polite live line with its counts, the table "Waiting
//   callers in <name>" (Position, Caller, Waited, Priority, Status) and
//   the table "Agents in <name>" (Agent, State, For, In this queue);
// - it is re-read every 5 s while the page is visible, not while the tab
//   is hidden or after the screen is left;
// - a member without pbx.queue.read (AGENT) gets no panel and no request.
describe("queue status panel", () => {
  const GET_QUEUE_LIVE = "http://localhost:3000/atsapbx.v1.PbxService/GetQueueLive";
  const supervisor = () => signedIn({ memberships: [{ ...tenantA, roles: ["SUPERVISOR"] }] });

  // countLive answers GetQueueLive with the default fixtures and counts the
  // requests.
  function countLive() {
    const seen = { reads: 0 };
    server.use(pbxHandler(m.getQueueLive, () => {
      seen.reads++;
      return { snapshots: [queueLiveFixtures.billing, queueLiveFixtures.sales, queueLiveFixtures.support] };
    }));
    return seen;
  }

  // atClock fakes the intervals and the clock (not timeouts, which MSW and
  // the transport use), pinned `seconds` after the fixtures were built.
  function atClock(seconds: number) {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"] });
    vi.setSystemTime(new Date(queueLiveGeneratedAt.getTime() + seconds * 1000));
  }

  const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });

  function setVisibility(state: DocumentVisibilityState) {
    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => state });
    window.dispatchEvent(new Event("visibilitychange"));
  }

  afterEach(() => {
    vi.useRealTimers();
    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => "visible" });
  });

  async function panel() {
    return within(await screen.findByRole("region", { name: "Queue status" }));
  }

  it("shows waiting, positions, agent states and 'updated N s ago'", async () => {
    atClock(7);
    renderApp(routes, "/queues", supervisor());
    const p = await panel();
    expect(await p.findByText("Updated 7 s ago")).toBeInTheDocument();

    const byQueue = within(p.getByRole("table", { name: "Status by queue" }));
    const support = within(byQueue.getByRole("row", { name: /Support/ }));
    expect(support.getByRole("cell", { name: "2" })).toBeInTheDocument();
    expect(support.getByText("1 min 35 s")).toBeInTheDocument();

    // Support is shown first: it is the queue with callers waiting.
    expect(p.getByLabelText("Show details for")).toHaveDisplayValue("Support");
    const callers = within(p.getByRole("table", { name: "Waiting callers in Support" }));
    const first = within(callers.getByRole("row", { name: /\+237670000001/ }));
    expect(first.getByText("1")).toBeInTheDocument();
    expect(first.getByText("1 min 35 s")).toBeInTheDocument();
    expect(first.getByText("5")).toBeInTheDocument();
    expect(first.getByText("Ringing an agent")).toBeInTheDocument();
    const second = within(callers.getByRole("row", { name: /Withheld/ }));
    expect(second.getByText("2")).toBeInTheDocument();
    expect(second.getByText("40 s")).toBeInTheDocument();
    expect(second.getByText("Waiting")).toBeInTheDocument();

    const agents = within(p.getByRole("table", { name: "Agents in Support" }));
    expect(within(agents.getByRole("row", { name: /Ana Ndip/ })).getByText("Ringing")).toBeInTheDocument();
    const ben = within(agents.getByRole("row", { name: /Ben Tabi/ }));
    expect(ben.getByText("Not ready: Lunch")).toBeInTheDocument();
    expect(ben.getByText("30 min 7 s")).toBeInTheDocument();

    // The counts are a polite live region; the ticking age is not in it.
    const live = p.getByRole("status");
    expect(live).toHaveAttribute("aria-live", "polite");
    expect(live).toHaveTextContent("Support: 2 waiting, longest 1 min 35 s. Agents: 0 ready, 1 ringing, 0 on a call, 0 in wrap-up, 1 not ready, 0 logged out.");
    expect(live).not.toHaveTextContent(/Updated/);

    await advance(3000);
    expect(p.getByText("Updated 10 s ago")).toBeInTheDocument();
  });

  it("shows another queue's details on request", async () => {
    const user = userEvent.setup();
    renderApp(routes, "/queues", supervisor());
    const p = await panel();
    const picker = await p.findByLabelText("Show details for");
    // The console's standard select, in a filter row so it is not stretched
    // to the panel's width (product-owner verdict S16b, task 6.2).
    expect(picker).toHaveClass("input");
    expect(picker.closest(".field")?.parentElement).toHaveClass("filters");
    await user.selectOptions(picker, "Sales");
    expect(p.getByText("No callers waiting.")).toBeInTheDocument();
    expect(p.getByText("No members.")).toBeInTheDocument();
    expect(p.getByRole("status")).toHaveTextContent("Sales: 0 waiting.");
  });

  it("re-reads every 5 s while the page is visible", async () => {
    atClock(0);
    const seen = countLive();
    renderApp(routes, "/queues", supervisor());
    await panel();
    await waitFor(() => expect(seen.reads).toBe(1));
    await advance(4900);
    expect(seen.reads).toBe(1);
    await advance(200);
    await waitFor(() => expect(seen.reads).toBe(2));
    await advance(5000);
    await waitFor(() => expect(seen.reads).toBe(3));
  });

  it("stops while the tab is hidden and reads again when it is shown", async () => {
    atClock(0);
    const seen = countLive();
    renderApp(routes, "/queues", supervisor());
    await panel();
    await waitFor(() => expect(seen.reads).toBe(1));
    act(() => setVisibility("hidden"));
    await advance(20_000);
    expect(seen.reads).toBe(1);
    // Shown again: read at once (the tab regained focus) and on the next tick.
    act(() => setVisibility("visible"));
    await advance(5000);
    await waitFor(() => expect(seen.reads).toBeGreaterThanOrEqual(2));
  });

  it("stops when the screen is left", async () => {
    atClock(0);
    const seen = countLive();
    const view = renderApp(routes, "/queues", supervisor());
    await panel();
    await waitFor(() => expect(seen.reads).toBe(1));
    view.unmount();
    await advance(20_000);
    expect(seen.reads).toBe(1);
  });

  it("is shown to an administrator, who reads pbx.queue.read through the wildcard", async () => {
    await openQueues();
    expect(await (await panel()).findByRole("table", { name: "Status by queue" })).toBeInTheDocument();
  });

  it("is not offered to an agent: no panel, no error and no request", async () => {
    const seen = countLive();
    renderApp(routes, "/queues", signedIn({ memberships: [{ ...tenantA, roles: ["AGENT"] }] }));
    expect(await screen.findByText(/needs administrator or supervisor rights/)).toBeInTheDocument();
    expect(screen.queryByRole("region", { name: "Queue status" })).not.toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(seen.reads).toBe(0);
  });

  it("says it is loading until the first answer", async () => {
    let release: () => void = () => undefined;
    const gate = new Promise<void>((r) => { release = r; });
    server.use(http.post(GET_QUEUE_LIVE, async () => { await gate; return HttpResponse.json({ snapshots: [{ queueId: queueIds.support, name: "Support" }] }); }));
    renderApp(routes, "/queues", supervisor());
    const p = await panel();
    expect(await p.findByText("Loading queue status…")).toBeInTheDocument();
    release();
    expect(await p.findByRole("table", { name: "Status by queue" })).toBeInTheDocument();
    expect(p.queryByText("Loading queue status…")).not.toBeInTheDocument();
  });

  it("says when there are no queues to show", async () => {
    server.use(pbxHandler(m.getQueueLive, () => ({ snapshots: [] })));
    renderApp(routes, "/queues", supervisor());
    expect(await (await panel()).findByText("No queues to show yet.")).toBeInTheDocument();
  });

  it("reports an unreadable status in console words, never the server's text", async () => {
    server.use(http.post(GET_QUEUE_LIVE, () => HttpResponse.json({ code: "internal", message: "pq: leaked" }, { status: 500 })));
    renderApp(routes, "/queues", supervisor());
    const p = await panel();
    expect(await p.findByText("Queue status could not be loaded")).toBeInTheDocument();
    expect(screen.queryByText(/pq:/)).not.toBeInTheDocument();
  });

  it("keeps the last status and says so when a re-read fails", async () => {
    atClock(2);
    let fail = false;
    server.use(pbxHandler(m.getQueueLive, () => ({ snapshots: [queueLiveFixtures.support] })));
    server.use(http.post(GET_QUEUE_LIVE, () => (fail ? HttpResponse.json({ code: "unavailable", message: "pq: down" }, { status: 503 }) : undefined)));
    renderApp(routes, "/queues", supervisor());
    const p = await panel();
    expect(await p.findByRole("table", { name: "Waiting callers in Support" })).toBeInTheDocument();
    fail = true;
    await advance(5000);
    expect(await p.findByText("Queue status could not be refreshed")).toBeInTheDocument();
    expect(p.getByRole("table", { name: "Waiting callers in Support" })).toBeInTheDocument();
    expect(p.getByText("Updated 7 s ago")).toBeInTheDocument();
    expect(screen.queryByText(/pq:/)).not.toBeInTheDocument();
  });
});
