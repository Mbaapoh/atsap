import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
import { routes } from "../../app/routes";
import { mailboxIds } from "../../api/mocks/voicemail";
import { server } from "../../test/msw";
import { renderApp } from "../../test/session";

// The tree editor's less travelled paths (pbx-ivr-flow-graph task 3.4):
// a play step, linking to another step, removing an option, references
// the tenant no longer lists, and refusals the editor cannot place on a
// node. flows.test.tsx holds the contract; this file the edges.

const BASE = "http://localhost:3000/atsapbx.v1.PbxService/";

type Graph = { entry: string; nodes: Record<string, Record<string, unknown>> };
type Sent = { number?: string; name?: string; graph?: Graph; config?: unknown };

function setup(graph?: Graph, publish?: () => Response) {
  const created: Sent[] = [];
  const published: Sent[] = [];
  server.use(
    http.post(BASE + "ListFlows", () => HttpResponse.json({ flows: graph ? [{ flowId: "f1", number: "4420", name: "Main line", activeVersion: 1, graph }] : [] })),
    http.post(BASE + "ListExtensions", () => HttpResponse.json({ extensions: [{ extensionId: "x1", number: "1001", displayName: "A", authUsername: "a", deviceType: "DEVICE_TYPE_SIP" }] })),
    http.post(BASE + "ListHolidays", () => HttpResponse.json({ holidays: [] })),
    http.post(BASE + "ListSchedules", () => HttpResponse.json({ schedules: [{ scheduleId: "s1", name: "Office hours", timeZone: "UTC", ranges: [], override: "SCHEDULE_OVERRIDE_NONE" }] })),
    http.post(BASE + "CreateFlow", async ({ request }) => {
      created.push((await request.json()) as Sent);
      return HttpResponse.json({ flow: { flowId: "f9", number: "1", name: "x", activeVersion: 1 } });
    }),
    http.post(BASE + "PublishFlow", async ({ request }) => {
      published.push((await request.json()) as Sent);
      return publish ? publish() : HttpResponse.json({ flow: {} });
    }),
  );
  renderApp(routes, "/flows");
  return { user: userEvent.setup(), created, published };
}

const stepNamed = (scope: HTMLElement, id: string) => within(scope).getByRole("group", { name: new RegExp(`^Step ${id}\\b`) });
const then = (scope: HTMLElement, name: string) => within(within(scope).getByRole("group", { name })).getByLabelText("Then");

async function openAdd(user: ReturnType<typeof userEvent.setup>) {
  await waitFor(() => expect(screen.getByRole("button", { name: "Add flow" })).toBeEnabled());
  await user.click(screen.getByRole("button", { name: "Add flow" }));
  return screen.getByRole("dialog", { name: "Add a call flow" });
}

async function openPublish(user: ReturnType<typeof userEvent.setup>) {
  const row = await screen.findByRole("row", { name: /4420/ });
  await waitFor(() => expect(within(row).getByRole("button", { name: "Publish…" })).toBeEnabled());
  await user.click(within(row).getByRole("button", { name: "Publish…" }));
  return screen.getByRole("dialog", { name: "Publish Main line" });
}

describe("tree editor edges", () => {
  it("asks for the start before anything is sent", async () => {
    const { user, created } = setup();
    const dialogEl = await openAdd(user);
    await user.click(within(dialogEl).getByRole("button", { name: "Create flow" }));
    const start = then(dialogEl, "Start");
    expect(start).toHaveFocus();
    expect(start).toHaveAccessibleDescription("Start: choose where the call goes.");
    expect(created).toHaveLength(0);
  });

  it("builds a play step, links an option to another step and removes an option", async () => {
    const { user, created } = setup();
    const dialogEl = await openAdd(user);
    await user.type(within(dialogEl).getByLabelText("DID number"), "4425");
    await user.type(within(dialogEl).getByLabelText("Name"), "Play line");
    await user.selectOptions(then(dialogEl, "Start"), "Menu");
    const menu = stepNamed(dialogEl, "menu-1");
    await user.type(within(menu).getByLabelText("Prompt"), "sound:menu");
    await user.click(within(menu).getByLabelText("Allow direct dial"));
    await user.click(within(menu).getByRole("button", { name: "Add option" }));
    await user.click(within(menu).getByRole("button", { name: "Add option" }));
    await user.click(within(menu).getByRole("button", { name: "Remove option 2" }));
    const one = within(menu).getByRole("group", { name: "Option 1" });
    await user.type(within(one).getByLabelText("Key"), "9");
    await user.selectOptions(within(one).getByLabelText("Then"), "Play a prompt");
    const play = stepNamed(dialogEl, "play-1");
    await user.type(within(play).getByLabelText("Prompt"), "sound:bye");
    // The play goes back to the menu: Another step, then pick it.
    await user.selectOptions(then(play, "After the prompt"), "Another step");
    const after = within(play).getByRole("group", { name: "After the prompt" });
    expect(within(after).getByLabelText("Step")).toHaveValue("menu-1");
    await user.selectOptions(within(after).getByLabelText("Step"), "Step menu-1");
    await user.selectOptions(then(menu, "When the key is not valid"), "Schedule");
    const hours = stepNamed(dialogEl, "hours-1");
    await user.selectOptions(within(hours).getByLabelText("Schedule"), "Office hours");
    await user.selectOptions(then(hours, "When open"), "Hang up");
    await user.selectOptions(then(hours, "When closed"), "Hang up");
    await user.click(within(dialogEl).getByRole("button", { name: "Create flow" }));

    await waitFor(() => expect(created).toHaveLength(1));
    const g = created[0]!.graph!;
    expect(created[0]).not.toHaveProperty("config");
    expect(g.entry).toBe("menu-1");
    expect(g.nodes["menu-1"]).toEqual({ menu: { prompt: "sound:menu", timeoutSeconds: 5, retries: 2, directDial: true, options: { "9": "play-1" }, invalid: "hours-1" } });
    expect(g.nodes["play-1"]).toEqual({ play: { prompt: "sound:bye", next: "menu-1" } });
    expect(g.nodes["hours-1"]).toMatchObject({ schedule: { scheduleId: "s1" } });
  });

  it("keeps focus on a row when options are added and removed", async () => {
    const { user } = setup();
    const dialogEl = await openAdd(user);
    await user.selectOptions(then(dialogEl, "Start"), "Menu");
    const menu = stepNamed(dialogEl, "menu-1");
    const add = within(menu).getByRole("button", { name: "Add option" });
    const key = (n: number) => within(within(menu).getByRole("group", { name: `Option ${n}` })).getByLabelText("Key");
    await user.click(add);
    expect(key(1)).toHaveFocus();
    await user.click(add);
    expect(key(2)).toHaveFocus();
    await user.click(add);
    // Removing a middle row lands on the row that took its place...
    await user.click(within(menu).getByRole("button", { name: "Remove option 2" }));
    expect(key(2)).toHaveFocus();
    // ...the last row on the one before it...
    await user.click(within(menu).getByRole("button", { name: "Remove option 2" }));
    expect(key(1)).toHaveFocus();
    // ...and the only row on Add option.
    await user.click(within(menu).getByRole("button", { name: "Remove option 1" }));
    expect(add).toHaveFocus();
  });

  it("links a server refusal on a node to its field until the field changes", async () => {
    const graph: Graph = { entry: "t", nodes: { t: { goto: { destination: { kind: "flow", ref: "f2" } } } } };
    const { user } = setup(graph, () => HttpResponse.json({ code: "invalid_argument", message: 'invalid input: node "t": flow has no active revision' }, { status: 400 }));
    const dialogEl = await openPublish(user);
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    const field = within(dialogEl).getByLabelText("Call flow");
    await waitFor(() => expect(field).toHaveFocus());
    expect(field).toHaveAttribute("aria-invalid", "true");
    expect(field).toHaveAccessibleDescription("Start: what it points to no longer exists; choose another.");
    await user.selectOptions(field, "");
    expect(field).not.toHaveAttribute("aria-invalid");
    expect(field).not.toHaveAttribute("aria-describedby");
    expect(within(dialogEl).queryByRole("alert")).not.toBeInTheDocument();
  });

  it("shows a flow and a schedule the tenant no longer lists by their id", async () => {
    const { user } = setup({
      entry: "h",
      nodes: {
        h: { schedule: { scheduleId: "s-gone", open: "f", closed: "f" } },
        f: { goto: { destination: { kind: "flow", ref: "f-gone" } } },
      },
    });
    const dialogEl = await openPublish(user);
    expect(within(stepNamed(dialogEl, "h")).getByLabelText("Schedule")).toHaveDisplayValue("s-gone (no longer listed)");
    const open = within(stepNamed(dialogEl, "h")).getByRole("group", { name: "When open" });
    expect(within(open).getByLabelText("Call flow")).toHaveDisplayValue("f-gone (no longer listed)");
  });

  it("names a refusal it cannot place, and reads the server's reasons", async () => {
    let answer = { code: "invalid_argument", message: 'invalid input: node "ghost": unknown' };
    const graph: Graph = { entry: "t", nodes: { t: { goto: { destination: { kind: "flow", ref: "f2" } } } } };
    const { user, published } = setup(graph, () => HttpResponse.json(answer, { status: 400 }));
    const dialogEl = await openPublish(user);
    const publish = within(dialogEl).getByRole("button", { name: "Publish version" });

    await user.click(publish);
    const alert = await within(dialogEl).findByRole("alert");
    expect(alert).toHaveTextContent("Some details are not valid. Check them and try again.");
    await waitFor(() => expect(alert).toHaveFocus());

    answer = { code: "invalid_argument", message: 'invalid input: node "t": flow has no active revision' };
    await user.click(publish);
    expect(await within(dialogEl).findByText("Start: what it points to no longer exists; choose another.")).toBeInTheDocument();
    expect(within(dialogEl).getByLabelText("Call flow")).toHaveFocus();

    answer = { code: "invalid_argument", message: 'invalid input: node "t": something new' };
    await user.click(publish);
    expect(await within(dialogEl).findByText("Start: this step was refused; check its fields.")).toBeInTheDocument();

    answer = { code: "failed_precondition", message: 'node "t": busy' };
    await user.click(publish);
    expect(await within(dialogEl).findByText("This cannot be done in the current state. Reload and try again.")).toBeInTheDocument();
    expect(published).toHaveLength(4);
  });

  // pbx-voicemail 3.7 (coverage.md, "Flow nodes route to typed destinations"):
  // Voicemail with a mailbox chooser, Voicemail menu without a ref, and
  // disabled/missing mailbox refusals staying on the field.
  it("offers Voicemail with a mailbox chooser", async () => {
    const { user, created } = setup();
    const dialogEl = await openAdd(user);
    await user.type(within(dialogEl).getByLabelText("DID number"), "4460");
    await user.type(within(dialogEl).getByLabelText("Name"), "Voicemail line");
    const start = within(dialogEl).getByRole("group", { name: "Start" });
    await user.selectOptions(within(start).getByLabelText("Then"), "voicemail");
    const mailbox = await within(start).findByLabelText("Mailbox");
    expect(within(mailbox).getAllByRole("option").map((o) => o.textContent)).toEqual([
      "Choose a mailbox",
      "1001 · Ana Ndip",
      "1002 · Ben Tabi",
      "1003 · Lobby",
    ]);

    // Submitting before picking a mailbox refuses locally on the Mailbox field.
    await user.click(within(dialogEl).getByRole("button", { name: "Create flow" }));
    expect(mailbox).toBeInvalid();
    expect(mailbox).toHaveFocus();
    expect(within(dialogEl).getByText("Start: choose a mailbox.")).toBeInTheDocument();
    expect(created).toHaveLength(0);

    // Selecting, clearing, and re-selecting sends {"mailbox_id": "<uuid>"}.
    await user.selectOptions(mailbox, mailboxIds.ana);
    await user.selectOptions(mailbox, "");
    await user.selectOptions(mailbox, mailboxIds.ana);
    await user.click(within(dialogEl).getByRole("button", { name: "Create flow" }));
    await waitFor(() => expect(created).toHaveLength(1));
    const g = created[0]!.graph!;
    const node = g.nodes[g.entry] as { goto: { destination: { kind: string; ref: string } } };
    expect(node.goto.destination.kind).toBe("voicemail");
    expect(JSON.parse(node.goto.destination.ref)).toEqual({ mailbox_id: mailboxIds.ana });
  });

  it("offers Voicemail menu without a ref, keeps an unlisted mailbox, and places mailbox refusals", async () => {
    const gone = "00000000-0000-4000-8000-0000000000ff";
    const graph: Graph = {
      entry: "m",
      nodes: {
        m: { menu: { prompt: "sound:welcome", timeoutSeconds: 5, retries: 2, options: { "1": "vm", "2": "vmm" } } },
        vm: { goto: { destination: { kind: "voicemail", ref: JSON.stringify({ mailbox_id: gone }) } } },
        vmm: { goto: { destination: { kind: "voicemail_main" } } },
      },
    };
    let answer = { code: "invalid_argument", message: 'invalid input: node "vm": mailbox is disabled' };
    const { user, published } = setup(graph, () => HttpResponse.json(answer, { status: 400 }));
    const dialogEl = await openPublish(user);
    const menu = stepNamed(dialogEl, "m");
    const opt1 = within(menu).getByRole("group", { name: "Option 1" });
    const opt2 = within(menu).getByRole("group", { name: "Option 2" });
    expect(within(opt1).getByLabelText("Then")).toHaveValue("voicemail");
    expect(within(opt1).getByLabelText("Mailbox")).toHaveValue(gone);
    expect(within(opt1).getByRole("option", { name: `${gone} (no longer listed)` })).toBeInTheDocument();
    expect(within(opt2).getByLabelText("Then")).toHaveValue("voicemail_main");
    expect(within(opt2).queryByLabelText("Mailbox")).not.toBeInTheDocument();

    const publish = within(dialogEl).getByRole("button", { name: "Publish version" });
    await user.click(publish);
    const alert = await within(dialogEl).findByRole("alert");
    expect(alert).toHaveTextContent(/Step m, key 1: what it points to is disabled/);
    expect(within(opt1).getByLabelText("Mailbox")).toHaveFocus();

    answer = { code: "invalid_argument", message: 'invalid input: node "vm": Mailbox not found' };
    await user.click(publish);
    expect(await within(dialogEl).findByRole("alert")).toHaveTextContent(/Step m, key 1: what it points to no longer exists/);

    answer = { code: "invalid_argument", message: 'invalid input: node "vmm": destination kind is not yet available: "voicemail_main"' };
    await user.click(publish);
    expect(await within(dialogEl).findByRole("alert")).toHaveTextContent(
      /Step m, key 2: this destination is not available yet; choose another\./,
    );
    await waitFor(() => expect(within(opt2).getByLabelText("Then")).toHaveFocus());
    expect(published).toHaveLength(3);
    const sentVmm = published[0]!.graph!.nodes.vmm as { goto: { destination: { kind: string; ref?: string } } };
    expect(sentVmm.goto.destination.kind).toBe("voicemail_main");
    expect(sentVmm.goto.destination.ref ?? "").toBe("");
  });

  // ivr-menu-shortcuts 3.3: Repeat shortcut, Back shortcut (entry disabled,
  // direct parent, through play node, multi-parent sorted picker), and
  // direct_dial_allow round-trip & validation.
  it("supports Repeat this menu and Back to previous menu shortcuts without goto nodes", async () => {
    const graph: Graph = {
      entry: "main",
      nodes: {
        main: { menu: { prompt: "sound:main", timeoutSeconds: 5, retries: 1, options: { "1": "intro", "2": "sub" } } },
        intro: { play: { prompt: "sound:intro", next: "sub" } },
        sub: { menu: { prompt: "sound:sub", timeoutSeconds: 5, retries: 1, options: { "0": "bye", "*": "bye" } } },
        bye: { hangup: { reason: "done" } },
      },
    };
    const { user, published } = setup(graph);
    const dialogEl = await openPublish(user);

    // Entry menu: Back shortcut is disabled with helper note; Repeat works.
    const mainStep = stepNamed(dialogEl, "main");
    const mainOpt1 = within(mainStep).getByRole("group", { name: "Option 1" });
    expect(within(mainOpt1).getByRole("button", { name: "Back to previous menu" })).toBeDisabled();
    expect(within(mainOpt1).getByText("No previous menu")).toBeInTheDocument();

    // Submenu reached via direct edge and via play node: single enclosing parent "main".
    const subStep = stepNamed(dialogEl, "sub");
    const subOpt1 = within(subStep).getByRole("group", { name: "Option 1" });
    const subOpt2 = within(subStep).getByRole("group", { name: "Option 2" });
    await user.click(within(subOpt1).getByRole("button", { name: "Back to previous menu" }));
    await user.click(within(subOpt2).getByRole("button", { name: "Repeat this menu" }));

    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    await waitFor(() => expect(published).toHaveLength(1));
    const sent = published[0]!.graph!;
    expect(sent.nodes["sub"]).toEqual({
      menu: { prompt: "sound:sub", timeoutSeconds: 5, retries: 1, options: { "0": "main", "*": "sub" } },
    });
  });

  it("offers a sorted parent picker when a submenu has multiple enclosing parent menus", async () => {
    const graph: Graph = {
      entry: "root",
      nodes: {
        root: { menu: { prompt: "sound:root", timeoutSeconds: 5, retries: 1, options: { "1": "b-menu", "2": "a-menu" } } },
        "b-menu": { menu: { prompt: "sound:b", timeoutSeconds: 5, retries: 1, options: { "1": "shared" } } },
        "a-menu": { menu: { prompt: "sound:a", timeoutSeconds: 5, retries: 1, options: { "1": "shared" } } },
        shared: { menu: { prompt: "sound:shared", timeoutSeconds: 5, retries: 1, options: { "0": "bye" } } },
        bye: { hangup: { reason: "done" } },
      },
    };
    const { user, published } = setup(graph);
    const dialogEl = await openPublish(user);
    const sharedStep = stepNamed(dialogEl, "shared");
    const picker = within(sharedStep).getByLabelText("Back to previous menu for option 1");
    const labels = Array.from(picker.querySelectorAll("option")).map((o) => o.textContent);
    expect(labels).toEqual(["Back to previous menu…", "Step a-menu", "Step b-menu"]);

    await user.selectOptions(picker, "b-menu");
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    await waitFor(() => expect(published).toHaveLength(1));
    expect(published[0]!.graph!.nodes["shared"]).toMatchObject({ menu: { options: { "0": "b-menu" } } });
  });

  it("round-trips and validates direct_dial_allow locally and on server refusal", async () => {
    const graph: Graph = {
      entry: "main",
      nodes: {
        main: {
          menu: {
            prompt: "sound:main",
            timeoutSeconds: 5,
            retries: 1,
            directDial: true,
            directDialAllow: ["100", "200-299"],
            options: { "1": "bye" },
          },
        },
        bye: { hangup: { reason: "done" } },
      },
    };
    let refuse = false;
    const { user, published } = setup(graph, () =>
      refuse
        ? HttpResponse.json({ code: "invalid_argument", message: 'invalid input: node "main": direct dial allow list is invalid' }, { status: 400 })
        : HttpResponse.json({ flow: { flowId: "f1", number: "4420", name: "Main", activeVersion: 2, graph } }),
    );
    const dialogEl = await openPublish(user);
    const allowInput = within(stepNamed(dialogEl, "main")).getByLabelText("Allowed extensions (optional)");
    expect(allowInput).toHaveValue("100, 200-299");

    // Local validation rejects bad entry, descending range, mismatched length, and >64 entries.
    const publishBtn = within(dialogEl).getByRole("button", { name: "Publish version" });
    for (const bad of ["abc", "300-200", "90-110"]) {
      await user.clear(allowInput);
      await user.type(allowInput, bad);
      await user.click(publishBtn);
      expect(allowInput).toHaveAttribute("aria-invalid", "true");
      expect(published).toHaveLength(0);
    }
    const tooMany = Array.from({ length: 65 }, (_, i) => String(100 + i)).join(", ");
    await user.clear(allowInput);
    await user.type(allowInput, tooMany);
    await user.click(publishBtn);
    expect(allowInput).toHaveAttribute("aria-invalid", "true");
    expect(published).toHaveLength(0);

    // Server refusal on direct_dial_allow focuses the allow-list field.
    refuse = true;
    await user.clear(allowInput);
    await user.type(allowInput, "100, 0200-0299");
    await user.click(publishBtn);
    await waitFor(() => expect(allowInput).toHaveFocus());
    expect(allowInput).toHaveAttribute("aria-invalid", "true");

    // Valid publish round-trips trimmed entries.
    refuse = false;
    await user.click(publishBtn);
    await waitFor(() => expect(published).toHaveLength(2));
    expect(published[1]!.graph!.nodes["main"]).toMatchObject({
      menu: { directDial: true, directDialAllow: ["100", "0200-0299"] },
    });
  });

  it("republishes a menu with direct_dial_allow unchanged without editing the field", async () => {
    const graph: Graph = {
      entry: "main",
      nodes: {
        main: {
          menu: {
            prompt: "sound:main",
            timeoutSeconds: 5,
            retries: 1,
            directDial: true,
            directDialAllow: ["100", "0200-0299"],
            options: { "1": "bye" },
          },
        },
        bye: { hangup: { reason: "done" } },
      },
    };
    const { user, published } = setup(graph);
    const dialogEl = await openPublish(user);
    expect(within(stepNamed(dialogEl, "main")).getByLabelText("Allowed extensions (optional)")).toHaveValue("100, 0200-0299");
    await user.click(within(dialogEl).getByRole("button", { name: "Publish version" }));
    await waitFor(() => expect(published).toHaveLength(1));
    expect(published[0]!.graph!.nodes["main"]).toMatchObject({
      menu: { directDial: true, directDialAllow: ["100", "0200-0299"] },
    });
  });
});
