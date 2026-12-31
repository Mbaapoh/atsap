import { screen, waitFor, within } from "@testing-library/react";
import { errorDetail } from "../../api/testing";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { describe, expect, it, vi } from "vitest";
import { FlowInUseSchema, NumberTakenSchema } from "../../api/gen/atsapbx/v1/pbx_pb";
import { queueIds } from "../../api/mocks/queue";
import { routes } from "../../app/routes";
import { server } from "../../test/msw";
import { renderApp, signedIn, tenantA } from "../../test/session";

// pbx-core/call-flows, pbx-ivr-flow-graph task 3.4: the Call flows tree
// editor. A flow is a graph (FlowGraph: entry plus nodes by id); the
// console reads `graph`, publishes `graph` and never sends the deprecated
// `config`.
//
// UI contract the tests drive (all inside the Add or Publish dialog):
// - The tree is nested lists: a list named "Flow steps"; each schedule,
//   menu and play node is a step, a group (fieldset) whose accessible
//   name starts "Step <node id>", holding only its own fields. A step
//   reached from another step is in a list nested inside that step's
//   list item, never inside its fieldset.
// - Every outgoing branch is a group with a "Then" picker: "Start" (the
//   entry), a schedule's "When open", "When closed", "On a holiday", a
//   menu's "Option <n>" rows (with a "Key" input) plus "When no key is
//   pressed" and "When the key is not valid", and a play's "After the
//   prompt". "Then" offers Menu, Schedule, Play a prompt, Extension,
//   Another call flow, External number, Hang up and Another step, and
//   never a reserved kind. Choosing Extension shows an "Extension" input
//   (the number), Another call flow a "Call flow" select (other flows by
//   name), External number an "External number" input; a goto or hangup
//   node has no step of its own: its field is in the branch that leads
//   to it. Menu, Schedule and Play a prompt add a new step below.
// - A menu step has "Prompt", "Timeout (seconds)" (1-60, 5 for a new
//   menu), "Retries" (0-5, 2 for a new menu), an "Allow direct dial"
//   checkbox (the menu's direct_dial) and an "Add option" button; a
//   schedule step a "Schedule" select; a play step a "Prompt". The range
//   checks are a local field error only; the server stays authoritative,
//   and its refusal of a menu's timeout or retries focuses that field.
// - A local refusal is a field error (aria-invalid, described by the
//   message, focused) naming the step and key; nothing is sent. A server
//   refusal naming a node is an alert inside the dialog naming the step
//   (and the key, for a node reached from a menu option), never the raw
//   server message, and focus moves to that node's field, marked invalid.

const BASE = "http://localhost:3000/atsapbx.v1.PbxService/";
const EXT_URL = BASE + "ListExtensions";

function ext(id: string, number: string) {
  return { extensionId: id, number, displayName: number, authUsername: "e_" + id, deviceType: "DEVICE_TYPE_SIP" };
}

// Graphs in their proto3 JSON wire form: zero values are omitted, so an
// unchanged republish must send exactly this.
type Graph = { entry: string; nodes: Record<string, Record<string, unknown>> };

const goto = (kind: string, ref?: string) => ({ goto: { destination: ref === undefined ? { kind } : { kind, ref } } });

const hangupGraph: Graph = { entry: "bye", nodes: { bye: { hangup: { reason: "caller_done" } } } };

// menuGraph: one menu, two options to extensions, both fallbacks.
const menuGraph: Graph = {
  entry: "main",
  nodes: {
    main: { menu: { prompt: "sound:welcome", timeoutSeconds: 7, retries: 2, options: { "1": "a", "2": "b" }, noInput: "b", invalid: "a" } },
    a: goto("extension", "x1"),
    b: goto("extension", "x2"),
  },
};

// twoLevel uses every node kind and every in-scope destination kind: a
// schedule, a top menu with star and hash options and direct dial, a
// second-level menu, a play, a hangup, and gotos to an extension, another
// flow, an external number and hang-up. "bye" and "closed" are each
// reached from two branches.
const twoLevel: Graph = {
  entry: "hours",
  nodes: {
    hours: { schedule: { scheduleId: "s1", open: "main", closed: "closed", holiday: "closed" } },
    main: { menu: { prompt: "sound:welcome", timeoutSeconds: 7, retries: 2, directDial: true, options: { "1": "sales", "*": "sub", "#": "bye" }, noInput: "bye", invalid: "sorry" } },
    sub: { menu: { prompt: "sound:sub", timeoutSeconds: 5, retries: 1, options: { "1": "other-flow", "2": "out" } } },
    sorry: { play: { prompt: "sound:sorry", next: "bye" } },
    bye: { hangup: { reason: "caller_done" } },
    sales: goto("extension", "x1"),
    "other-flow": goto("flow", "f2"),
    out: goto("external", "+237699000000"),
    closed: goto("hangup"),
  },
};

// v1Converted is how the API answers a revision written before the graph
// (design D5): its v1 config and the graph it converts to.
const v1Config = {
  openExtensionId: "x1", closedExtensionId: "x2", businessStartMinute: 540, businessEndMinute: 1020,
  prompt: "sound:welcome", menu: { "1": "x1", "2": "x2" }, menuTimeoutSeconds: 7, noInputExtensionId: "x2", invalidExtensionId: "x1",
};
const v1Converted: Graph = {
  entry: "hours",
  nodes: {
    hours: { schedule: { scheduleId: "v1-utc-0540-1020", open: "menu", closed: "ext-x2" } },
    menu: { menu: { prompt: "sound:welcome", timeoutSeconds: 7, options: { "1": "ext-x1", "2": "ext-x2" }, noInput: "ext-x2", invalid: "ext-x1" } },
    "ext-x1": goto("extension", "x1"),
    "ext-x2": goto("extension", "x2"),
  },
};

interface FlowWire { flowId: string; number: string; name: string; activeVersion: number; graph?: Graph; config?: unknown }

const mainLine = (graph: Graph = twoLevel): FlowWire => ({ flowId: "f1", number: "4420", name: "Main line", activeVersion: 2, graph });
const nightLine: FlowWire = { flowId: "f2", number: "4430", name: "Night line", activeVersion: 1, graph: hangupGraph };
const flow = mainLine();

const officeHours = {
  scheduleId: "s1", name: "Office hours", timeZone: "Africa/Douala",
  ranges: [1, 2, 3, 4, 5].map((weekday) => ({ weekday, startMinute: 480, endMinute: 1020 })),
  override: "SCHEDULE_OVERRIDE_NONE",
};

type Sent = { tenantId?: string; flowId?: string; number?: string; name?: string; graph?: Graph; config?: unknown };

// listing answers the page's reads (flows, two extensions, one schedule,
// no holidays) and records every create and publish; publish and create
// answer with the refusal when one is given.
function listing(opts: { flows?: FlowWire[]; publish?: () => Response; create?: () => Response; extensions?: ReturnType<typeof ext>[] } = {}) {
  const flows = opts.flows ?? [mainLine(), nightLine];
  const published: Sent[] = [];
  const created: Sent[] = [];
  server.use(
    http.post(BASE + "ListFlows", () => HttpResponse.json({ flows })),
    http.post(EXT_URL, () => HttpResponse.json({ extensions: opts.extensions ?? [ext("x1", "1001"), ext("x2", "1002")] })),
    http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
    http.post(BASE + "ListSchedules", () => HttpResponse.json({ schedules: [officeHours] })),
    http.post(BASE + "PublishFlow", async ({ request }) => {
      const body = (await request.json()) as Sent;
      published.push(body);
      if (opts.publish) return opts.publish();
      const f = flows.find((x) => x.flowId === body.flowId) ?? flows[0]!;
      return HttpResponse.json({ flow: { ...f, activeVersion: f.activeVersion + 1, graph: body.graph } });
    }),
    http.post(BASE + "CreateFlow", async ({ request }) => {
      const body = (await request.json()) as Sent;
      created.push(body);
      if (opts.create) return opts.create();
      return HttpResponse.json({ flow: { flowId: "f9", number: body.number, name: body.name, activeVersion: 1, graph: body.graph } });
    }),
  );
  return { published, created };
}

// refusal is the server's InvalidArgument naming a node, in the API's
// canonical form (handler_test.go TestFlows_Wire).
function refusal(node: string, cause: string) {
  return () => HttpResponse.json({ code: "invalid_argument", message: `invalid input: node "${node}": ${cause}` }, { status: 400 });
}

function escape(s: string) {
  return s.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

function step(scope: HTMLElement, id: string): HTMLElement {
  return within(scope).getByRole("group", { name: new RegExp(`^Step ${escape(id)}\\b`) });
}

function steps(scope: HTMLElement): HTMLElement[] {
  return within(scope).getAllByRole("group", { name: /^Step / });
}

function branch(scope: HTMLElement, name: string): HTMLElement {
  return within(scope).getByRole("group", { name });
}

function options(stepEl: HTMLElement): HTMLElement[] {
  return within(stepEl).queryAllByRole("group", { name: /^Option \d+$/ });
}

// option finds a menu step's option row by the value of its Key input.
function option(stepEl: HTMLElement, key: string): HTMLElement {
  const row = options(stepEl).find((o) => within(o).getByLabelText<HTMLInputElement>("Key").value === key);
  if (!row) throw new Error(`no option with key ${key} in ${stepEl.getAttribute("aria-label") ?? "step"}`);
  return row;
}

// addOption adds an option to a menu step, keys it and picks its kind.
async function addOption(user: UserEvent, stepEl: HTMLElement, key: string, then: string): Promise<HTMLElement> {
  const before = options(stepEl).length;
  await user.click(within(stepEl).getByRole("button", { name: "Add option" }));
  const row = options(stepEl)[before]!;
  await user.type(within(row).getByLabelText("Key"), key);
  await user.selectOptions(within(row).getByLabelText("Then"), then);
  return row;
}

async function setNumber(user: UserEvent, input: HTMLElement, value: string) {
  await user.clear(input);
  await user.type(input, value);
}

async function openPublish(user: UserEvent, name = "Main line", number = "4420"): Promise<HTMLElement> {
  const row = await screen.findByRole("row", { name: new RegExp(number) });
  // The dialog opens once the extension directory has loaded.
  await waitFor(() => expect(within(row).getByRole("button", { name: "Publish…" })).toBeEnabled());
  await user.click(within(row).getByRole("button", { name: "Publish…" }));
  return screen.getByRole("dialog", { name: `Publish ${name}` });
}

async function openAdd(user: UserEvent): Promise<HTMLElement> {
  await waitFor(() => expect(screen.getByRole("button", { name: "Add flow" })).toBeEnabled());
  await user.click(screen.getByRole("button", { name: "Add flow" }));
  return screen.getByRole("dialog", { name: "Add a call flow" });
}

// shapeOf turns a graph into an id-free tree from its entry, so a graph
// built in the editor (whose new node ids are the editor's own) can be
// compared by shape. A hangup node and a goto to hang-up both read as
// "hang up".
function shapeOf(g: Graph, id = g.entry, depth = 0): unknown {
  if (depth > 12) return `↺${id}`;
  const n = g.nodes[id];
  if (!n) return `missing:${id}`;
  const r = (to: unknown) => (typeof to === "string" && to !== "" ? shapeOf(g, to, depth + 1) : undefined);
  if (n.schedule) {
    const s = n.schedule as Record<string, string>;
    return { schedule: s.scheduleId, open: r(s.open), closed: r(s.closed), ...(s.holiday ? { holiday: r(s.holiday) } : {}) };
  }
  if (n.menu) {
    const m = n.menu as Record<string, unknown>;
    const opts = Object.fromEntries(Object.entries((m.options ?? {}) as Record<string, string>).map(([k, to]) => [k, r(to)]));
    return {
      menu: m.prompt, timeoutSeconds: m.timeoutSeconds, retries: m.retries ?? 0, directDial: m.directDial ?? false, options: opts,
      ...(m.noInput ? { noInput: r(m.noInput) } : {}), ...(m.invalid ? { invalid: r(m.invalid) } : {}),
    };
  }
  if (n.play) {
    const p = n.play as Record<string, string>;
    return { play: p.prompt, next: r(p.next) };
  }
  if (n.hangup) return "hang up";
  const d = (n.goto as { destination: { kind: string; ref?: string } }).destination;
  return d.kind === "hangup" ? "hang up" : { [d.kind]: d.ref };
}

// expectNamedRefusal asserts a server refusal is shown inside the open
// dialog naming the step (and key), never the raw server message, and
// that focus is on an invalid field inside `where`.
async function expectNamedRefusal(dialogEl: HTMLElement, names: RegExp[], where: HTMLElement) {
  const alert = await within(dialogEl).findByRole("alert");
  expect(alert.closest(".modal-body")).not.toBeNull();
  for (const n of names) expect(alert).toHaveTextContent(n);
  expect(alert).not.toHaveTextContent(/invalid input|node "/);
  await waitFor(() => expect(where.contains(document.activeElement)).toBe(true));
  expect(document.activeElement).toHaveAttribute("aria-invalid", "true");
  expect(screen.getAllByRole("alert")).toHaveLength(1);
}

describe("call flows", () => {
  it("lists the tenant's flows with their versions", async () => {
    listing();
    renderApp(routes, "/flows");
    const table = within(await screen.findByRole("table", { name: "Call flows of this tenant" }));
    expect(table.getByRole("row", { name: /4420/ })).toHaveTextContent("Main line");
    expect(table.getByRole("row", { name: /4420/ })).toHaveTextContent("v2");
    expect(table.getByRole("row", { name: /4430/ })).toHaveTextContent("Night line");
  });

  it("publishes an edited version and rolls back an older one", async () => {
    const { published } = listing();
    let rolledBack: unknown;
    server.use(
      http.post(BASE + "ListFlowVersions", () => HttpResponse.json({ versions: [
        { version: 2, graph: twoLevel, publishedAt: "2026-11-04T10:00:00Z" },
        { version: 1, graph: hangupGraph, publishedAt: "2026-11-03T10:00:00Z" },
      ] })),
      http.post(BASE + "RollbackFlow", async ({ request }) => { rolledBack = await request.json(); return HttpResponse.json({ flow }); }),
    );
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    await setNumber(user, within(step(dialogEl, "main")).getByLabelText("Prompt"), "sound:hello");
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    await waitFor(() => expect(published).toHaveLength(1));
    expect(published[0]!.flowId).toBe("f1");
    expect(published[0]!.graph).toEqual({ ...twoLevel, nodes: { ...twoLevel.nodes, main: { menu: { ...twoLevel.nodes.main!.menu as object, prompt: "sound:hello" } } } });
    expect(published[0]).not.toHaveProperty("config");

    vi.spyOn(window, "confirm").mockReturnValue(true);
    const row = screen.getByRole("row", { name: /4420/ });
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

// Requirement "Flow nodes route to typed destinations" and "Menu revisions
// are validated before publish" (pbx-core/call-flows, task 3.4).
describe("tree editor", () => {
  // Scenario "A menu option enters a second-level flow" (C), with the
  // schedule node's open and closed branches ("Closed hours and holidays
  // use the closed destination") and a destination of every in-scope kind.
  it("builds a two-level menu with a flow destination and publishes the graph", async () => {
    const { created } = listing();
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openAdd(user);
    const dialog = within(dialogEl);
    await user.type(dialog.getByLabelText("DID number"), "4421");
    await user.type(dialog.getByLabelText("Name"), "Sales line");

    // Start → a schedule step; open → a menu, closed → hang up.
    await user.selectOptions(within(branch(dialogEl, "Start")).getByLabelText("Then"), "Schedule");
    const hours = steps(dialogEl)[0]!;
    await user.selectOptions(within(hours).getByLabelText("Schedule"), "Office hours");
    await user.selectOptions(within(branch(hours, "When open")).getByLabelText("Then"), "Menu");
    await user.selectOptions(within(branch(hours, "When closed")).getByLabelText("Then"), "Hang up");

    const main = steps(dialogEl)[1]!;
    await user.type(within(main).getByLabelText("Prompt"), "sound:welcome");
    await setNumber(user, within(main).getByLabelText("Timeout (seconds)"), "7");
    await setNumber(user, within(main).getByLabelText("Retries"), "1");
    const one = await addOption(user, main, "1", "Extension");
    await user.type(within(one).getByLabelText("Extension"), "1001");
    const two = await addOption(user, main, "2", "External number");
    await user.type(within(two).getByLabelText("External number"), "+237699000000");
    const three = await addOption(user, main, "3", "Another call flow");
    // A flow can enter another flow, never one being edited (none here).
    await user.selectOptions(within(three).getByLabelText("Call flow"), "Night line");
    await addOption(user, main, "4", "Menu");
    await user.selectOptions(within(branch(main, "When no key is pressed")).getByLabelText("Then"), "Hang up");

    const sub = steps(dialogEl)[2]!;
    await user.type(within(sub).getByLabelText("Prompt"), "sound:sub");
    await setNumber(user, within(sub).getByLabelText("Timeout (seconds)"), "5");
    await setNumber(user, within(sub).getByLabelText("Retries"), "2");
    const subOne = await addOption(user, sub, "1", "Extension");
    await user.type(within(subOne).getByLabelText("Extension"), "1002");
    await addOption(user, sub, "#", "Hang up");

    // The tree is nested lists: the second-level menu's step sits in a
    // list inside the first menu's list item, not inside its fieldset.
    expect(dialog.getByRole("list", { name: "Flow steps" })).toContainElement(main);
    const mainItem = main.closest("li")!;
    expect(mainItem).toContainElement(sub);
    expect(sub.closest("li")).not.toBe(mainItem);
    expect(main).not.toContainElement(sub);

    await user.click(dialog.getByRole("button", { name: "Create flow" }));
    await waitFor(() => expect(created).toHaveLength(1));
    const body = created[0]!;
    expect(body).toMatchObject({ number: "4421", name: "Sales line" });
    expect(body).not.toHaveProperty("config");
    expect(shapeOf(body.graph!)).toEqual({
      schedule: "s1",
      open: {
        menu: "sound:welcome", timeoutSeconds: 7, retries: 1, directDial: false,
        options: {
          "1": { extension: "x1" },
          "2": { external: "+237699000000" },
          "3": { flow: "f2" },
          "4": {
            menu: "sound:sub", timeoutSeconds: 5, retries: 2, directDial: false,
            options: { "1": { extension: "x2" }, "#": "hang up" },
          },
        },
        noInput: "hang up",
      },
      closed: "hang up",
    });
    await waitFor(() => expect(screen.queryByRole("dialog", { name: "Add a call flow" })).not.toBeInTheDocument());
  });

  // Scenario "A reserved destination kind is refused" (C): the picker
  // lists the enabled kinds only.
  it("offers only the enabled destination kinds", async () => {
    listing();
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openAdd(user);
    const then = within(branch(dialogEl, "Start")).getByLabelText("Then");
    const offered = within(then).getAllByRole("option").map((o) => o.textContent);
    for (const kind of ["Menu", "Schedule", "Play a prompt", "Extension", "Another call flow", "External number", "Queue", "Voicemail", "Voicemail menu", "Hang up"]) {
      expect(offered).toContain(kind);
    }
    expect(offered.join(" ")).not.toMatch(/ring group|conference|park|ai agent/i);
  });

  // Scenario "A menu option enters a queue" (C, pbx-queues 2.6): Queue is a
  // destination kind with a queue chooser and a priority (0-9, default 0);
  // the node is a goto whose ref is the JSON {"queue_id", "priority"}.
  it("offers Queue in the destination picker with priority", async () => {
    const sent = listing();
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openAdd(user);
    await user.type(within(dialogEl).getByLabelText("DID number"), "4450");
    await user.type(within(dialogEl).getByLabelText("Name"), "Support line");
    const start = branch(dialogEl, "Start");
    await user.selectOptions(within(start).getByLabelText("Then"), "queue");
    const queue = await within(start).findByLabelText("Queue");
    expect(within(queue).getAllByRole("option").map((o) => o.textContent)).toEqual(["Choose a queue", "Billing", "Sales", "Support"]);
    expect(within(start).getByLabelText("Priority")).toHaveValue(0);
    await user.selectOptions(queue, queueIds.support);
    await setNumber(user, within(start).getByLabelText("Priority"), "3");
    await user.click(within(dialogEl).getByRole("button", { name: "Create flow" }));
    await waitFor(() => expect(sent.created).toHaveLength(1));
    const graph = sent.created[0]!.graph!;
    const node = graph.nodes[graph.entry] as { goto: { destination: { kind: string; ref: string } } };
    expect(node.goto.destination.kind).toBe("queue");
    expect(JSON.parse(node.goto.destination.ref)).toEqual({ queue_id: queueIds.support, priority: 3 });
  });

  it("asks for a queue before sending", async () => {
    const sent = listing();
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openAdd(user);
    await user.type(within(dialogEl).getByLabelText("DID number"), "4450");
    await user.type(within(dialogEl).getByLabelText("Name"), "Support line");
    const start = branch(dialogEl, "Start");
    await user.selectOptions(within(start).getByLabelText("Then"), "queue");
    await user.click(within(dialogEl).getByRole("button", { name: "Create flow" }));
    const queue = within(start).getByLabelText("Queue");
    expect(queue).toBeInvalid();
    expect(queue).toHaveFocus();
    expect(within(dialogEl).getByText("Start: choose a queue.")).toBeInTheDocument();
    expect(sent.created).toHaveLength(0);
  });

  it("reads a saved queue option back, and keeps a queue that is no longer listed", async () => {
    const gone = "00000000-0000-4000-8000-0000000000ff";
    const sent = listing({ flows: [mainLine({ entry: "to", nodes: { to: goto("queue", JSON.stringify({ queue_id: gone, priority: 5 })) } }), nightLine] });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    const start = branch(dialogEl, "Start");
    expect(within(start).getByLabelText("Then")).toHaveValue("queue");
    expect(within(start).getByLabelText("Queue")).toHaveValue(gone);
    expect(within(start).getByRole("option", { name: `${gone} (no longer listed)` })).toBeInTheDocument();
    expect(within(start).getByLabelText("Priority")).toHaveValue(5);
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    await waitFor(() => expect(sent.published).toHaveLength(1));
    const n = sent.published[0]!.graph!.nodes.to as { goto: { destination: { kind: string; ref: string } } };
    expect(JSON.parse(n.goto.destination.ref)).toEqual({ queue_id: gone, priority: 5 });
  });

  // Scenario "A missing or disabled queue is refused" (C): the refusal names
  // the node; it shows on the branch that leads there.
  it("shows the queue refusal on the node", async () => {
    const ref = JSON.stringify({ queue_id: queueIds.support, priority: 0 });
    listing({
      flows: [mainLine({ entry: "to", nodes: { to: goto("queue", ref) } }), nightLine],
      publish: refusal("to", "queue is disabled"),
    });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    const start = branch(dialogEl, "Start");
    await expectNamedRefusal(dialogEl, [/Start/, /disabled/], start);
    expect(within(start).getByLabelText("Queue")).toHaveFocus();
    expect(within(start).getByLabelText("Queue")).toHaveValue(queueIds.support);
  });

  it("reads only the documented queue causes, not any text containing disabled", async () => {
    const ref = JSON.stringify({ queue_id: queueIds.support, priority: 0 });
    listing({
      flows: [mainLine({ entry: "to", nodes: { to: goto("queue", ref) } }), nightLine],
      publish: refusal("to", "trunk disabled by operator"),
    });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    await expectNamedRefusal(dialogEl, [/Start/, /was refused/], branch(dialogEl, "Start"));
    expect(within(dialogEl).queryByText(/disabled/)).not.toBeInTheDocument();
  });

  // Scenario "A closed flow with no destination refuses" (C).
  it("shows a dead-end refusal on the schedule node without a closed branch", async () => {
    listing({ publish: refusal("hours", "node is a dead end") });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    await expectNamedRefusal(dialogEl, [/Step hours/], step(dialogEl, "hours"));
    expect(screen.getByRole("dialog", { name: "Publish Main line" })).toBe(dialogEl);
  });

  // Scenario "A bad destination is refused" (C): the extension behind
  // key 1 of step main is gone at publish; the refusal names the step and
  // key, marks that option's Extension field, and the tree is kept.
  it("shows a server refusal on the node it names and keeps the tree", async () => {
    listing({ publish: refusal("sales", "extension not found") });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    const main = step(dialogEl, "main");
    const extension = within(option(main, "1")).getByLabelText("Extension");
    await expectNamedRefusal(dialogEl, [/Step main/, /key 1/i], option(main, "1"));
    expect(extension).toHaveFocus();
    expect(within(main).getByLabelText("Prompt")).toHaveValue("sound:welcome");
    expect(within(option(step(dialogEl, "sub"), "2")).getByLabelText("External number")).toHaveValue("+237699000000");
  });

  // Scenario "Too deep a menu is refused" (C).
  it("shows a depth refusal on the sixth menu", async () => {
    const nodes: Graph["nodes"] = { end: goto("hangup") };
    for (let i = 1; i <= 6; i++) {
      nodes[`m${i}`] = { menu: { prompt: `sound:level${i}`, timeoutSeconds: 5, options: { "1": i < 6 ? `m${i + 1}` : "end" } } };
    }
    listing({ flows: [mainLine({ entry: "m1", nodes }), nightLine], publish: refusal("m6", "menus are nested too deep") });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    expect(steps(dialogEl)).toHaveLength(6);
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    await expectNamedRefusal(dialogEl, [/Step m6/], step(dialogEl, "m6"));
  });

  // Scenario "A dead end is refused" (C).
  it("shows a dead-end refusal on a play node without next", async () => {
    listing({ publish: refusal("sorry", "node is a dead end") });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    await expectNamedRefusal(dialogEl, [/Step sorry/], step(dialogEl, "sorry"));
    expect(within(step(dialogEl, "sorry")).getByLabelText("Prompt")).toHaveValue("sound:sorry");
  });

  // Scenario "An external destination obeys the outbound policy" (C).
  it("shows the outbound-policy refusal on the external node", async () => {
    listing({ publish: refusal("out", "external number is refused by the outbound policy") });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    const row = option(step(dialogEl, "sub"), "2");
    await expectNamedRefusal(dialogEl, [/Step sub/, /key 2/i], row);
    expect(within(row).getByLabelText("External number")).toHaveFocus();
    expect(within(row).getByLabelText("External number")).toHaveValue("+237699000000");
  });

  // Scenario "Rolling back to an old revision" (C): a revision written
  // before the graph opens as the tree it converts to, and republishes as
  // that graph, without its config.
  it("opens a v1 revision as its equivalent tree", async () => {
    const { published } = listing({ flows: [{ ...mainLine(v1Converted), config: v1Config }, nightLine] });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    const hours = step(dialogEl, "hours");
    expect(within(hours).getByLabelText("Schedule")).toHaveDisplayValue(/09:00.*17:00/);
    const menu = step(dialogEl, "menu");
    expect(within(menu).getByLabelText("Prompt")).toHaveValue("sound:welcome");
    expect(within(option(menu, "1")).getByLabelText("Extension")).toHaveValue("1001");
    expect(within(option(menu, "2")).getByLabelText("Extension")).toHaveValue("1002");
    expect(within(branch(hours, "When closed")).getByLabelText("Extension")).toHaveValue("1002");
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    await waitFor(() => expect(published).toHaveLength(1));
    expect(published[0]!.graph).toEqual(v1Converted);
    expect(published[0]).not.toHaveProperty("config");
  });
});

// Requirement "Editing a flow in the console starts from its whole active
// revision" (pbx-core/call-flows; console-review-fixes 1.1, rewritten for
// the graph at task 3.4).
describe("flow edit keeps the whole revision", () => {
  async function publishUnchanged(graph: Graph) {
    const { published } = listing({ flows: [mainLine(graph), nightLine] });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    await waitFor(() => expect(published).toHaveLength(1));
    return { body: published[0]!, dialogEl };
  }

  // Scenario "Republishing without edits keeps the menu".
  it("republishes a flow with a menu unchanged", async () => {
    const { body } = await publishUnchanged(menuGraph);
    expect(body.flowId).toBe("f1");
    expect(body.graph).toEqual(menuGraph);
    expect(body).not.toHaveProperty("config");
  });

  it("round-trips a wire graph with every field set through read and publish", async () => {
    const every: Graph = { ...twoLevel, nodes: { ...twoLevel.nodes, hours: { schedule: { scheduleId: "s1", open: "main", closed: "closed", holiday: "sorry" } } } };
    const { body } = await publishUnchanged(every);
    expect(body.graph).toEqual(every);
    expect(body).not.toHaveProperty("config");
  });

  // Scenario "Republishing a multi-level flow keeps every level".
  it("republishes a two-level flow with star and hash options unchanged", async () => {
    listing();
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    // The editor shows both levels as read.
    expect(within(branch(dialogEl, "Start")).getByLabelText("Then")).toHaveDisplayValue("Schedule");
    expect(within(step(dialogEl, "hours")).getByLabelText("Schedule")).toHaveDisplayValue("Office hours");
    const main = step(dialogEl, "main");
    expect(within(main).getByLabelText("Retries")).toHaveValue(2);
    expect(within(main).getByLabelText("Allow direct dial")).toBeChecked();
    expect(within(option(main, "*")).getByLabelText("Then")).toHaveDisplayValue("Menu");
    expect(within(option(main, "#")).getByLabelText("Then")).toHaveDisplayValue("Hang up");
    const sub = step(dialogEl, "sub");
    const flowPick = within(option(sub, "1")).getByLabelText("Call flow");
    expect(flowPick).toHaveDisplayValue("Night line");
    // A flow is never offered as a destination of itself.
    expect(within(flowPick).queryByRole("option", { name: "Main line" })).toBeNull();

    const { published } = listing();
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    await waitFor(() => expect(published).toHaveLength(1));
    expect(published[0]!.graph).toEqual(twoLevel);
    expect(published[0]).not.toHaveProperty("config");
  });
});

// Scenarios "A refused publish is visible in the dialog" and "A refused
// create is visible in the dialog" (console-review-fixes 1.2; the publish
// refusal now names the node, task 3.4).
describe("flow refusals stay in the dialog", () => {
  it("shows a refused publish inside the open dialog and keeps the input", async () => {
    listing({ publish: refusal("sub", "menu needs a prompt") });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    // A menu without a prompt; the console leaves the prompt to the server.
    const sub = step(dialogEl, "sub");
    await user.clear(within(sub).getByLabelText("Prompt"));
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));

    await expectNamedRefusal(dialogEl, [/Step sub/], sub);
    const prompt = within(step(dialogEl, "sub")).getByLabelText("Prompt");
    expect(prompt).toHaveFocus();
    expect(prompt).toHaveValue("");
    expect(screen.getByRole("dialog", { name: "Publish Main line" })).toBe(dialogEl);
    expect(within(step(dialogEl, "main")).getByLabelText("Prompt")).toHaveValue("sound:welcome");
    expect(within(option(step(dialogEl, "sub"), "2")).getByLabelText("External number")).toHaveValue("+237699000000");

    // Closing and reopening the dialog shows no stale refusal.
    await user.click(within(dialogEl).getByRole("button", { name: "Cancel" }));
    const again = await openPublish(user);
    expect(within(again).queryByRole("alert")).toBeNull();
    expect(within(step(again, "sub")).getByLabelText("Prompt")).not.toHaveAttribute("aria-invalid", "true");
  });

  it("shows a refused create inside the open dialog and keeps the input", async () => {
    listing({ create: () => HttpResponse.json({ code: "already_exists", message: "refused" }, { status: 409 }) });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openAdd(user);
    const dialog = within(dialogEl);
    // A DID already in use; the server's refusal is mocked.
    await user.type(dialog.getByLabelText("DID number"), "4420");
    await user.type(dialog.getByLabelText("Name"), "Second line");
    const start = branch(dialogEl, "Start");
    await user.selectOptions(within(start).getByLabelText("Then"), "Extension");
    await user.type(within(start).getByLabelText("Extension"), "1002");
    await user.click(dialog.getByRole("button", { name: "Create flow" }));

    const alert = await dialog.findByRole("alert");
    expect(alert).toHaveTextContent("That already exists.");
    expect(alert.closest(".modal-body")).not.toBeNull();
    // No node is named, so the alert itself takes focus.
    await waitFor(() => expect(alert).toHaveFocus());
    expect(screen.getByRole("dialog", { name: "Add a call flow" })).toBe(dialogEl);
    expect(dialog.getByLabelText("DID number")).toHaveValue("4420");
    expect(dialog.getByLabelText("Name")).toHaveValue("Second line");
    expect(within(start).getByLabelText("Then")).toHaveDisplayValue("Extension");
    expect(within(start).getByLabelText("Extension")).toHaveValue("1002");
  });
});

// Requirement "Malformed menu entries are refused, never dropped"
// (console-review-fixes 2.1; rewritten for the tree at task 3.4).
// Scenarios "An unknown extension is named" and "A duplicate digit is
// refused". The error is a field error on the option's field.
describe("menu input safety", () => {
  function literal(s: string) {
    return new RegExp(escape(s));
  }

  async function openMenu(graph: Graph = menuGraph) {
    const sent = listing({ flows: [mainLine(graph), nightLine] });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    return { user, dialogEl, main: step(dialogEl, "main"), ...sent };
  }

  it("names key 2 with extension 9999 and sends no publish request", async () => {
    const { user, dialogEl, main, published } = await openMenu();
    const input = within(option(main, "2")).getByLabelText("Extension");
    await setNumber(user, input, "9999");
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    const message = "Step main, key 2: 9999 is not an extension of this tenant.";
    expect(await within(dialogEl).findByText(message)).toBeInTheDocument();
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(input).toHaveAccessibleDescription(literal(message));
    expect(input).toHaveValue("9999");
    expect(input).toHaveFocus();
    expect(screen.getByRole("dialog", { name: "Publish Main line" })).toBe(dialogEl);
    expect(published).toHaveLength(0);
  });

  it("names key 1 for two options on key 1 and sends no publish request", async () => {
    const { user, dialogEl, main, published } = await openMenu();
    const second = options(main)[1]!;
    await setNumber(user, within(second).getByLabelText("Key"), "1");
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    const message = "Step main: key 1 is used more than once.";
    expect(await within(dialogEl).findByText(message)).toBeInTheDocument();
    const key = within(second).getByLabelText("Key");
    expect(key).toHaveAttribute("aria-invalid", "true");
    expect(key).toHaveAccessibleDescription(literal(message));
    expect(key).toHaveFocus();
    expect(published).toHaveLength(0);
  });

  it("clears the field error once the option is edited", async () => {
    const { user, dialogEl, main } = await openMenu();
    const key = within(options(main)[1]!).getByLabelText("Key");
    await setNumber(user, key, "1");
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    const message = "Step main: key 1 is used more than once.";
    expect(await within(dialogEl).findByText(message)).toBeInTheDocument();
    await setNumber(user, key, "3");
    expect(within(dialogEl).queryByText(message)).toBeNull();
    expect(key).not.toHaveAttribute("aria-invalid");
  });

  it("refuses extension 9999 on create and sends no create request", async () => {
    const { created } = listing();
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openAdd(user);
    await user.type(within(dialogEl).getByLabelText("DID number"), "4421");
    await user.type(within(dialogEl).getByLabelText("Name"), "Sales line");
    await user.selectOptions(within(branch(dialogEl, "Start")).getByLabelText("Then"), "Menu");
    const main = steps(dialogEl)[0]!;
    await user.type(within(main).getByLabelText("Prompt"), "sound:welcome");
    const two = await addOption(user, main, "2", "Extension");
    await user.type(within(two).getByLabelText("Extension"), "9999");
    await user.click(within(dialogEl).getByRole("button", { name: "Create flow" }));
    // A new step's id is the editor's own; the message names it all the same.
    expect(await within(dialogEl).findByText(/^Step .+, key 2: 9999 is not an extension of this tenant\.$/)).toBeInTheDocument();
    expect(within(two).getByLabelText("Extension")).toHaveFocus();
    expect(screen.getByRole("dialog", { name: "Add a call flow" })).toBe(dialogEl);
    expect(created).toHaveLength(0);
  });

  it("replaces an earlier server refusal with the local refusal", async () => {
    const sent = listing({ flows: [mainLine(menuGraph), nightLine], publish: refusal("main", "menu needs a prompt") });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    expect(await within(dialogEl).findByRole("alert")).toHaveTextContent(/Step main/);
    expect(sent.published).toHaveLength(1);

    const main = step(dialogEl, "main");
    await setNumber(user, within(options(main)[1]!).getByLabelText("Key"), "1");
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    expect(await within(dialogEl).findByText("Step main: key 1 is used more than once.")).toBeInTheDocument();
    expect(within(dialogEl).queryByRole("alert")).toBeNull();
    expect(sent.published).toHaveLength(1);
  });

  it("names an option whose extension has since been deleted", async () => {
    const orphaned: Graph = { ...menuGraph, nodes: { ...menuGraph.nodes, b: goto("extension", "x9") } };
    const { user, dialogEl, main, published } = await openMenu(orphaned);
    const input = within(option(main, "2")).getByLabelText("Extension");
    expect(input).toHaveValue("x9");
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    expect(await within(dialogEl).findByText("Step main, key 2: that extension no longer exists; choose another.")).toBeInTheDocument();
    expect(input).toHaveFocus();
    expect(published).toHaveLength(0);
  });
});

// Scenario "Star and hash are accepted keys" (C).
describe("menu node", () => {
  it("accepts options on star and hash and sends them in the publish", async () => {
    const { created } = listing();
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openAdd(user);
    await user.type(within(dialogEl).getByLabelText("DID number"), "4421");
    await user.type(within(dialogEl).getByLabelText("Name"), "Keys line");
    await user.selectOptions(within(branch(dialogEl, "Start")).getByLabelText("Then"), "Menu");
    const main = steps(dialogEl)[0]!;
    await user.type(within(main).getByLabelText("Prompt"), "sound:welcome");
    await addOption(user, main, "*", "Hang up");
    const hash = await addOption(user, main, "#", "Extension");
    await user.type(within(hash).getByLabelText("Extension"), "1002");
    await user.click(within(dialogEl).getByRole("button", { name: "Create flow" }));
    await waitFor(() => expect(created).toHaveLength(1));
    expect(shapeOf(created[0]!.graph!)).toMatchObject({ menu: "sound:welcome", options: { "*": "hang up", "#": { extension: "x2" } } });
    expect(created[0]).not.toHaveProperty("config");
  });

  // Scenario "Direct dial reaches an extension" (C, task 4.2).
  it("turns direct dial on and sends direct_dial in the publish", async () => {
    const { published } = listing({ flows: [mainLine(menuGraph), nightLine] });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    const main = step(dialogEl, "main");
    const direct = within(main).getByLabelText("Allow direct dial");
    expect(direct).not.toBeChecked();
    await user.click(direct);
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    await waitFor(() => expect(published).toHaveLength(1));
    expect(published[0]!.graph).toEqual({ ...menuGraph, nodes: { ...menuGraph.nodes, main: { menu: { ...menuGraph.nodes.main!.menu as object, directDial: true } } } });
  });

  it("starts a new menu with two retries, a five second timeout and direct dial off", async () => {
    const { created } = listing();
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openAdd(user);
    await user.type(within(dialogEl).getByLabelText("DID number"), "4421");
    await user.type(within(dialogEl).getByLabelText("Name"), "Defaults line");
    await user.selectOptions(within(branch(dialogEl, "Start")).getByLabelText("Then"), "Menu");
    const main = steps(dialogEl)[0]!;
    expect(within(main).getByLabelText("Retries")).toHaveValue(2);
    expect(within(main).getByLabelText("Timeout (seconds)")).toHaveValue(5);
    expect(within(main).getByLabelText("Allow direct dial")).not.toBeChecked();
    await user.type(within(main).getByLabelText("Prompt"), "sound:welcome");
    await addOption(user, main, "1", "Hang up");
    await user.click(within(dialogEl).getByRole("button", { name: "Create flow" }));
    await waitFor(() => expect(created).toHaveLength(1));
    expect(shapeOf(created[0]!.graph!)).toMatchObject({ timeoutSeconds: 5, retries: 2, directDial: false });
  });

  it.each([
    ["Retries", "6", "Step main: retries must be a whole number from 0 to 5."],
    ["Retries", "-1", "Step main: retries must be a whole number from 0 to 5."],
    ["Retries", "", "Step main: retries must be a whole number from 0 to 5."],
    ["Timeout (seconds)", "0", "Step main: the timeout must be a whole number of seconds from 1 to 60."],
    ["Timeout (seconds)", "61", "Step main: the timeout must be a whole number of seconds from 1 to 60."],
  ])("refuses %s %j on its field and sends nothing", async (label, value, message) => {
    const { published } = listing({ flows: [mainLine(menuGraph), nightLine] });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    const input = within(step(dialogEl, "main")).getByLabelText(label);
    await user.clear(input);
    if (value !== "") await user.type(input, value);
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    expect(await within(dialogEl).findByText(message)).toBeInTheDocument();
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(input).toHaveAccessibleDescription(message);
    expect(input).toHaveFocus();
    expect(published).toHaveLength(0);
  });

  it.each([
    ["Retries", "menu retries must be 0-5", /retries/],
    ["Timeout (seconds)", "menu timeout must be 1-60 seconds", /timeout/],
  ])("focuses %s when the server refuses it", async (label, cause, named) => {
    listing({ flows: [mainLine(menuGraph), nightLine], publish: refusal("main", cause) });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    const main = step(dialogEl, "main");
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    await expectNamedRefusal(dialogEl, [/Step main/, named], main);
    expect(within(main).getByLabelText(label)).toHaveFocus();
  });
});

describe("publish refusals land on the node's field (ivr-caller-feedback 3.1)", () => {
  it.each([
    ["menu", "main", "menu needs a prompt", "Prompt"],
    ["play", "sorry", "play needs a prompt", "Prompt"],
    ["menu timeout", "main", "menu timeout must be 1-60 seconds", "Timeout (seconds)"],
  ])("a refused %s marks, focuses and describes its field, then clears on edit", async (_k, node, cause, label) => {
    listing({ publish: refusal(node, cause) });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openPublish(user);
    const field = within(step(dialogEl, node)).getByLabelText(label);
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    const alert = await within(dialogEl).findByRole("alert");
    await waitFor(() => expect(field).toHaveFocus());
    expect(field).toHaveAttribute("aria-invalid", "true");
    expect(field).toHaveAccessibleDescription(alert.textContent ?? "");
    expect(field.getAttribute("aria-describedby")).toBeTruthy();
    expect(alert).not.toHaveTextContent(/invalid input|node "/);
    await user.type(field, "1");
    expect(field).not.toHaveAttribute("aria-invalid", "true");
    expect(within(dialogEl).queryByRole("alert")).toBeNull();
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

    listing();
    server.use(http.post(BASE + "ListFlowVersions", () => HttpResponse.json({ versions: [] })));
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    await user.click(within(row).getByRole("button", { name: "Versions" }));
    expect(await screen.findByText("No versions.")).toBeInTheDocument();
  });

  it("deletes a flow after confirmation and reports failures", async () => {
    let deleted = false;
    listing({
      flows: [flow],
      create: () => HttpResponse.json({ code: "invalid_argument", message: "no" }, { status: 400 }),
      publish: () => HttpResponse.json({ code: "invalid_argument", message: "no" }, { status: 400 }),
    });
    server.use(
      http.post(BASE + "DeleteFlow", () => { deleted = true; return HttpResponse.json({}); }),
      http.post(BASE + "AddHoliday", () => HttpResponse.json({ code: "invalid_argument", message: "no" }, { status: 400 })),
    );
    Object.defineProperty(window, "confirm", { configurable: true, value: () => true });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    await user.click(within(row).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(deleted).toBe(true));

    const add = await openAdd(user);
    await user.type(within(add).getByLabelText("DID number"), "1");
    await user.type(within(add).getByLabelText("Name"), "x");
    await user.selectOptions(within(branch(add, "Start")).getByLabelText("Then"), "Hang up");
    await user.click(within(add).getByRole("button", { name: "Create flow" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    await user.click(within(add).getByRole("button", { name: "Cancel" }));

    const pub = await openPublish(user);
    await user.click(within(pub).getByRole("button", { name: "Publish version" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    await user.click(within(pub).getByRole("button", { name: "Cancel" }));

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

  // pbx-queues review: a queue whose overflow, no-agents or full
  // destination is the flow also refuses the delete; the detail's
  // queue_names are named, alone or with the flows.
  it("names the queues that send callers to the flow", async () => {
    let flows: string[] = [];
    let queues = ["Sales"];
    const user = setupDelete(() => inUse(flows, queues));
    const row = await screen.findByRole("row", { name: /4420/ });
    await user.click(within(row).getByRole("button", { name: "Delete" }));
    expect(await screen.findByText("Call flow Main line is still entered by the queue Sales. Change that queue first, then delete it.")).toBeInTheDocument();

    queues = ["Billing", "Sales"];
    await user.click(within(row).getByRole("button", { name: "Delete" }));
    expect(await screen.findByText("Call flow Main line is still entered by the queues Billing, Sales. Change those queues first, then delete it.")).toBeInTheDocument();

    flows = ["Night line"];
    queues = ["Sales"];
    await user.click(within(row).getByRole("button", { name: "Delete" }));
    expect(
      await screen.findByText("Call flow Main line is still entered by the call flow Night line and the queue Sales. Change those first, then delete it."),
    ).toBeInTheDocument();
    expect(screen.getByRole("row", { name: /4420/ })).toHaveTextContent("Main line");
  });
});

// inUse is the server's FAILED_PRECONDITION refusal of a flow delete, with
// a FlowInUse detail naming the referring flows and queues (or no detail
// when flowNames is null).
function inUse(flowNames: string[] | null, queueNames: string[] = []) {
  const details =
    flowNames === null
      ? []
      : [errorDetail(FlowInUseSchema, { flowNames, queueNames })];
  return HttpResponse.json({ code: "failed_precondition", message: "flow is entered by another active IVR flow", details }, { status: 400 });
}

// setupDelete lists one flow whose delete the server answers with refusal.
function setupDelete(refusalResponse: () => Response) {
  listing({ flows: [flow] });
  server.use(http.post(BASE + "DeleteFlow", refusalResponse));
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
        { version: 2, graph: twoLevel, publishedAt: "2026-11-04T10:00:00Z" },
        { version: 1, graph: hangupGraph, publishedAt: "2026-11-03T10:00:00Z" },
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
  function versionsListing(rollback: Parameters<typeof http.post>[1]) {
    listing({ flows: [flow] });
    server.use(
      http.post(BASE + "ListFlowVersions", () => HttpResponse.json({ versions: [
        { version: 2, graph: twoLevel, publishedAt: "2026-11-04T10:00:00Z" },
        { version: 1, graph: hangupGraph, publishedAt: "2026-11-03T10:00:00Z" },
      ] })),
      http.post(BASE + "RollbackFlow", rollback),
    );
  }

  it("asks before a rollback naming the flow and version; declining sends nothing, accepting sends one", async () => {
    const sent: unknown[] = [];
    versionsListing(async ({ request }) => { sent.push(await request.json()); return HttpResponse.json({ flow: { ...flow, activeVersion: 1 } }); });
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
    versionsListing(() => HttpResponse.json({ code: "failed_precondition", message: "refused" }, { status: 400 }));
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
  it("renders a flow without a graph and a version without a date", async () => {
    server.use(
      http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: [{ flowId: "f2", number: "4422", name: "Bare", activeVersion: 1 }] })),
      http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [{ day: "2026-12-25", name: "" }] })),
      http.post(EXT_URL, () => HttpResponse.json({ extensions: [] })),
      http.post(BASE + "ListFlowVersions", () => HttpResponse.json({ versions: [{ version: 1 }] })),
    );
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    expect(await screen.findByRole("row", { name: /4422/ })).toHaveTextContent("v1");
    expect(screen.getByRole("row", { name: /2026-12-25/ })).toHaveTextContent("—");
    await user.click(within(screen.getByRole("row", { name: /4422/ })).getByRole("button", { name: "Versions" }));
    const versions = within(await screen.findByRole("dialog", { name: "Versions of Bare" }));
    expect(await versions.findByRole("row", { name: /v1/ })).toHaveTextContent("—");
    await user.click(versions.getByRole("button", { name: "Close" }));

    // A flow read without a graph opens with nothing chosen at the start.
    const dialogEl = await openPublish(user, "Bare", "4422");
    expect(within(branch(dialogEl, "Start")).getByLabelText("Then")).toHaveValue("");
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

// The dialog shows extension numbers from the directory, so it cannot open
// before the directory has loaded (code review of task 2.1).
describe("flow dialog waits for the extension directory", () => {
  it("keeps Publish… and Add flow disabled until the directory loads, then shows numbers", async () => {
    let release: () => void = () => undefined;
    const gate = new Promise<void>((resolve) => { release = resolve; });
    listing({ flows: [mainLine(menuGraph)] });
    server.use(http.post(EXT_URL, async () => { await gate; return HttpResponse.json({ extensions: [ext("x1", "1001"), ext("x2", "1002")] }); }));
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const row = await screen.findByRole("row", { name: /4420/ });
    expect(within(row).getByRole("button", { name: "Publish…" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Add flow" })).toBeDisabled();

    release();
    await waitFor(() => expect(within(row).getByRole("button", { name: "Publish…" })).toBeEnabled());
    expect(screen.getByRole("button", { name: "Add flow" })).toBeEnabled();
    await user.click(within(row).getByRole("button", { name: "Publish…" }));
    const dialogEl = screen.getByRole("dialog", { name: "Publish Main line" });
    expect(within(option(step(dialogEl, "main"), "1")).getByLabelText("Extension")).toHaveValue("1001");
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

describe("a taken number on create", () => {
  const taken = (usedByKind: string) => () =>
    HttpResponse.json(
      { code: "already_exists", message: "number is already in use", details: [errorDetail(NumberTakenSchema, { number: "4420", usedByKind })] },
      { status: 409 },
    );

  async function submitDuplicate(create: () => Response) {
    listing({ create });
    const user = userEvent.setup();
    renderApp(routes, "/flows");
    const dialogEl = await openAdd(user);
    const dialog = within(dialogEl);
    await user.type(dialog.getByLabelText("DID number"), "4420");
    await user.type(dialog.getByLabelText("Name"), "Second line");
    await user.selectOptions(within(branch(dialogEl, "Start")).getByLabelText("Then"), "Hang up");
    await user.click(dialog.getByRole("button", { name: "Create flow" }));
    return dialog;
  }

  it.each([
    ["flow", "That number is already used by a call flow."],
    ["inbound_number", "That number is already used by an inbound number."],
  ])("names what uses it (%s) on the Number field", async (kind, text) => {
    const dialog = await submitDuplicate(taken(kind));
    const field = dialog.getByLabelText("DID number");
    await waitFor(() => expect(field).toHaveFocus());
    expect(field).toHaveAttribute("aria-invalid", "true");
    expect(field).toHaveAccessibleDescription(text);
    expect(dialog.queryByRole("alert")).not.toBeInTheDocument();
    expect(document.body.textContent).not.toContain("number is already in use");
    expect(field).toHaveValue("4420");
    expect(dialog.getByLabelText("Name")).toHaveValue("Second line");

    // Editing the number clears the refusal.
    await userEvent.setup().type(field, "1");
    expect(field).not.toHaveAttribute("aria-invalid", "true");
    expect(field).not.toHaveAccessibleDescription(text);
  });

  it("falls back to generic copy when the refusal carries no detail", async () => {
    const dialog = await submitDuplicate(() => HttpResponse.json({ code: "already_exists", message: "number is already in use" }, { status: 409 }));
    expect(await dialog.findByRole("alert")).toBeInTheDocument();
    expect(document.body.textContent).not.toContain("number is already in use");
  });
});
