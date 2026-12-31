import { describe, expect, it } from "vitest";
import type { FlowGraph } from "../../api/gen/atsapbx/v1/pbx_pb";
import {
  addOption,
  backToParentMenu,
  branchName,
  chooseThen,
  draftFromWire,
  draftToWire,
  entrySlot,
  localProblem,
  parentMenus,
  patchMenu,
  removeOption,
  repeatMenu,
  serverProblem,
  setOptionKey,
  setPrompt,
  setSchedule,
  setValue,
  slotLabel,
  targetOf,
  thenOf,
  valueOf,
  walk,
  type Draft,
} from "./graph";

// The tree editor's draft model (pbx-ivr-flow-graph task 3.4): reading a
// graph, editing branches without changing a shared node under another
// branch, sending only what the entry reaches, and naming problems on the
// field they belong to.

const extensions = [
  { id: "x1", number: "1001" },
  { id: "x2", number: "1002" },
];

// A graph as the generated client hands it over (the oneof form).
const wire = {
  entry: "hours",
  nodes: {
    hours: { kind: { case: "schedule", value: { scheduleId: "s1", open: "main", closed: "closed", holiday: "sorry" } } },
    main: {
      kind: {
        case: "menu",
        value: { prompt: "sound:welcome", timeoutSeconds: 7, retries: 2, directDial: true, options: { "1": "sales", "*": "main", "#": "bye" }, noInput: "bye", invalid: "gone" },
      },
    },
    sorry: { kind: { case: "play", value: { prompt: "sound:sorry", next: "bye" } } },
    bye: { kind: { case: "hangup", value: { reason: "caller_done" } } },
    sales: { kind: { case: "goto", value: { destination: { kind: "extension", ref: "x1" } } } },
    gone: { kind: { case: "goto", value: { destination: { kind: "extension", ref: "x9" } } } },
    closed: { kind: { case: "goto", value: { destination: { kind: "hangup", ref: "" } } } },
  },
};
const graph = wire as unknown as FlowGraph;

describe("draft", () => {
  it("reads a graph and sends it back unchanged", () => {
    const { draft, retired } = draftFromWire(graph, extensions);
    expect(retired).toEqual(new Set(["x9"]));
    expect(draft.nodes.sales).toEqual({ type: "goto", kind: "extension", value: "1001" });
    expect(draft.nodes.gone).toEqual({ type: "goto", kind: "extension", value: "x9" });
    expect(draftToWire(draft, extensions)).toEqual(wire);
  });

  it("keeps direct_dial_allow when reading a graph and sending it back unchanged", () => {
    const wireWithAllow = {
      entry: "main",
      nodes: {
        main: {
          kind: {
            case: "menu",
            value: {
              prompt: "sound:welcome",
              timeoutSeconds: 7,
              retries: 2,
              directDial: true,
              directDialAllow: ["100", "0200-0299"],
              options: { "1": "sales" },
              noInput: "bye",
              invalid: "bye",
            },
          },
        },
        bye: { kind: { case: "hangup", value: { reason: "caller_done" } } },
        sales: { kind: { case: "goto", value: { destination: { kind: "extension", ref: "x1" } } } },
      },
    };
    const { draft } = draftFromWire(wireWithAllow as unknown as FlowGraph, extensions);
    expect(draftToWire(draft, extensions)).toEqual(wireWithAllow);
  });

  it("reads no graph as an empty draft and skips an empty node", () => {
    expect(draftFromWire(undefined, extensions)).toEqual({ draft: { entry: "", nodes: {} }, retired: new Set() });
    const odd = { entry: "a", nodes: { a: { kind: { case: undefined } }, b: { kind: { case: "goto", value: {} } } } } as unknown as FlowGraph;
    expect(draftFromWire(odd, extensions).draft.nodes).toEqual({ b: { type: "goto", kind: "", value: "" } });
  });

  it("sends only the nodes the entry reaches", () => {
    const { draft } = draftFromWire(graph, extensions);
    const sent = draftToWire({ ...draft, entry: "sorry" }, extensions);
    expect(Object.keys(sent.nodes ?? {}).toSorted()).toEqual(["bye", "sorry"]);
  });

  it("shows a step on the first branch reaching it and Another step elsewhere", () => {
    const { draft } = draftFromWire(graph, extensions);
    const w = walk(draft);
    expect(w.steps).toEqual(["hours", "main", "sorry"]);
    expect(thenOf(draft, w, { from: "hours", branch: "open" })).toBe("menu");
    expect(thenOf(draft, w, { from: "main", branch: 1 })).toBe("step");
    expect(thenOf(draft, w, { from: "main", branch: 2 })).toBe("hangup");
    expect(thenOf(draft, w, { from: "hours", branch: "closed" })).toBe("hangup");
    expect(thenOf(draft, w, { from: "nowhere", branch: "open" })).toBe("");
    const reserved: Draft = { entry: "q", nodes: { q: { type: "goto", kind: "ring_group", value: "q1" } } };
    expect(thenOf(reserved, walk(reserved), entrySlot)).toBe("");
    expect(valueOf(draft, { from: "main", branch: 2 })).toBe("");
    expect(valueOf(draft, { from: "main", branch: 1 })).toBe("main");
    expect(valueOf(draft, { from: "main", branch: 9 })).toBe("");
  });

  it("reads a branch's target only from a node of the right kind", () => {
    const { draft } = draftFromWire(graph, extensions);
    expect(targetOf(draft, { from: "main", branch: "open" })).toBe("");
    expect(targetOf(draft, { from: "hours", branch: "noInput" })).toBe("");
    expect(targetOf(draft, { from: "hours", branch: 0 })).toBe("");
    expect(targetOf(draft, { from: "main", branch: "next" })).toBe("");
    expect(targetOf(draft, { from: "sorry", branch: "next" })).toBe("bye");
  });

  it("points a branch at a new node of each kind, an existing step or nothing", () => {
    const { draft } = draftFromWire(graph, extensions);
    const w = walk(draft);
    const open = { from: "hours", branch: "open" } as const;
    for (const kind of ["menu", "schedule", "play", "extension", "flow", "external", "hangup"] as const) {
      const next = chooseThen(draft, w, open, kind);
      const id = targetOf(next, open);
      expect(draft.nodes[id]).toBeUndefined();
      expect(thenOf(next, walk(next), open)).toBe(kind);
    }
    expect(targetOf(chooseThen(draft, w, open, ""), open)).toBe("");
    expect(targetOf(chooseThen(draft, w, { from: "sorry", branch: "next" }, "step"), { from: "sorry", branch: "next" })).toBe("hours");
    const alone: Draft = { entry: "", nodes: {} };
    expect(chooseThen(alone, walk(alone), entrySlot, "step").entry).toBe("");
    // A second new menu gets the next free id.
    const one = chooseThen(alone, walk(alone), entrySlot, "menu");
    const two = chooseThen(one, walk(one), { from: "menu-1", branch: "noInput" }, "menu");
    expect(targetOf(two, { from: "menu-1", branch: "noInput" })).toBe("menu-2");
  });

  it("leaves a draft alone when a branch or step does not fit the node", () => {
    const { draft } = draftFromWire(graph, extensions);
    const w = walk(draft);
    expect(chooseThen(draft, w, { from: "missing", branch: "open" }, "hangup").nodes.missing).toBeUndefined();
    expect(setValue(draft, { from: "sales", branch: 0 }, "x")).toBe(draft);
    expect(setValue(draft, { from: "hours", branch: 0 }, "x")).toBe(draft);
    expect(setValue(draft, { from: "hours", branch: "next" }, "x")).toBe(draft);
    expect(patchMenu(draft, "hours", { prompt: "x" })).toBe(draft);
    expect(setPrompt(draft, "hours", "x")).toBe(draft);
    expect(setSchedule(draft, "main", "s2")).toBe(draft);
    expect(addOption(draft, "hours")).toBe(draft);
    expect(removeOption(draft, "hours", 0)).toBe(draft);
    expect(setOptionKey(draft, "hours", 0, "1")).toBe(draft);
  });

  it("edits steps and options", () => {
    const { draft } = draftFromWire(graph, extensions);
    expect(setPrompt(draft, "sorry", "sound:x").nodes.sorry).toMatchObject({ prompt: "sound:x" });
    expect(setSchedule(draft, "hours", "s2").nodes.hours).toMatchObject({ scheduleId: "s2" });
    const added = setOptionKey(addOption(draft, "main"), "main", 3, "4");
    expect(added.nodes.main).toMatchObject({ options: [{ key: "1" }, { key: "*" }, { key: "#" }, { key: "4", to: "" }] });
    expect(removeOption(added, "main", 0).nodes.main).toMatchObject({ options: [{ key: "*" }, { key: "#" }, { key: "4" }] });
    expect(setValue(draft, { from: "main", branch: 1 }, "sorry").nodes.main).toMatchObject({ options: [{ to: "sales" }, { to: "sorry" }, { to: "bye" }] });
  });

  it("copies a shared goto before changing it, and changes an unshared one in place", () => {
    const shared: Draft = {
      entry: "m",
      nodes: {
        m: { type: "menu", prompt: "p", timeout: "5", retries: "0", directDial: false, options: [{ key: "1", to: "t" }, { key: "2", to: "t" }], noInput: "", invalid: "" },
        t: { type: "goto", kind: "extension", value: "1001" },
      },
    };
    const copied = setValue(shared, { from: "m", branch: 1 }, "1002");
    expect(copied.nodes.t).toEqual({ type: "goto", kind: "extension", value: "1001" });
    expect(copied.nodes["to-1"]).toEqual({ type: "goto", kind: "extension", value: "1002" });
    const inPlace = setValue(copied, { from: "m", branch: 0 }, "1002");
    expect(inPlace.nodes.t).toMatchObject({ value: "1002" });
    expect(draftToWire(inPlace, extensions).nodes?.t).toEqual({ kind: { case: "goto", value: { destination: { kind: "extension", ref: "x2" } } } });
  });

  it("names every branch", () => {
    const { draft } = draftFromWire(graph, extensions);
    expect(branchName(entrySlot)).toBe("Start");
    expect(branchName({ from: "main", branch: 0 })).toBe("Option 1");
    expect(branchName({ from: "sorry", branch: "next" })).toBe("After the prompt");
    expect(slotLabel(draft, entrySlot)).toBe("Start");
    expect(slotLabel(draft, { from: "main", branch: 2 })).toBe("Step main, key #");
    expect(slotLabel(draft, { from: "hours", branch: 0 })).toBe("Step hours, key ");
    expect(slotLabel(draft, { from: "main", branch: 7 })).toBe("Step main, key ");
    expect(slotLabel(draft, { from: "hours", branch: "holiday" })).toBe("Step hours, on a holiday");
  });
});

describe("localProblem", () => {
  it("asks for the start first", () => {
    expect(localProblem({ entry: "", nodes: {} }, extensions, new Set())).toEqual({ target: "slot:/entry:then", message: "Start: choose where the call goes.", server: false });
  });

  it("names a menu option's field", () => {
    const { draft, retired } = draftFromWire(graph, extensions);
    expect(localProblem(setOptionKey(draft, "main", 1, "1"), extensions, retired)).toEqual({
      target: "slot:main/1:key", message: "Step main: key 1 is used more than once.", server: false,
    });
  });

  it("names a destination on another branch and skips an unset one", () => {
    const { draft, retired } = draftFromWire(graph, extensions);
    expect(localProblem(draft, extensions, retired)).toEqual({
      target: "slot:main/invalid:value", message: "Step main, when the key is not valid: that extension no longer exists; choose another.", server: false,
    });
    const closed = { from: "hours", branch: "closed" } as const;
    const empty = chooseThen(draft, walk(draft), closed, "flow");
    const fixed = setValue(empty, { from: "main", branch: "invalid" }, "1002");
    expect(localProblem(fixed, extensions, retired)?.message).toBe("Step hours, when closed: choose a call flow.");
    const unset = chooseThen(fixed, walk(fixed), closed, "");
    expect(localProblem(unset, extensions, retired)).toBeNull();
    const external = chooseThen(unset, walk(unset), closed, "external");
    expect(localProblem(external, extensions, retired)?.message).toBe("Step hours, when closed: enter an external number.");
  });

  it("asks for a step on an Another step option with none chosen", () => {
    const d: Draft = {
      entry: "m",
      nodes: { m: { type: "menu", prompt: "p", timeout: "5", retries: "0", directDial: false, options: [{ key: "1", to: "m" }], noInput: "", invalid: "" } },
    };
    expect(localProblem(d, extensions, new Set())).toBeNull();
  });
});

describe("serverProblem", () => {
  const { draft } = draftFromWire(graph, extensions);

  it("places a step's refusal on its own field", () => {
    expect(serverProblem(draft, "main", "prompt")).toEqual({ target: "step:main", message: "Step main: a menu needs a prompt.", server: true });
  });

  it("words a play step's prompt refusal for a play step", () => {
    expect(serverProblem(draft, "sorry", "prompt")).toEqual({ target: "step:sorry", message: "Step sorry: a play step needs a prompt.", server: true });
  });

  it("places a goto's refusal on the branch that leads to it", () => {
    expect(serverProblem(draft, "sales", "missing")).toEqual({
      target: "slot:main/0:value", message: "Step main, key 1: what it points to no longer exists; choose another.", server: true,
    });
    expect(serverProblem(draft, "closed", "other")?.target).toBe("slot:hours/closed:then");
    expect(serverProblem(draft, "bye", "dead-end")?.target).toBe("slot:main/2:then");
  });

  it("names nothing for a node not in the draft or not reached", () => {
    expect(serverProblem(draft, "nope", "other")).toBeNull();
    const orphan: Draft = { ...draft, nodes: { ...draft.nodes, lost: { type: "goto", kind: "external", value: "+1" } } };
    expect(serverProblem(orphan, "lost", "policy")).toBeNull();
  });
});

describe("menu shortcuts", () => {
  const menu = (options: { key: string; to: string }[], extra?: { noInput?: string; invalid?: string }): Draft["nodes"][string] => ({
    type: "menu",
    prompt: "p",
    timeout: "5",
    retries: "0",
    directDial: false,
    options,
    noInput: extra?.noInput ?? "",
    invalid: extra?.invalid ?? "",
  });

  it("returns no parent menus for the entry menu, missing nodes, or non-menu nodes", () => {
    const d: Draft = {
      entry: "hours",
      nodes: {
        hours: { type: "schedule", scheduleId: "s1", open: "main", closed: "bye", holiday: "" },
        main: menu([{ key: "*", to: "main" }, { key: "1", to: "sub" }]),
        sub: menu([{ key: "*", to: "main" }, { key: "9", to: "backPlay" }]),
        backPlay: { type: "play", prompt: "p", next: "main" },
        bye: { type: "hangup", reason: "done" },
      },
    };
    expect(parentMenus(d, "main")).toEqual([]);
    expect(parentMenus(d, "missing")).toEqual([]);
    expect(parentMenus(d, "hours")).toEqual([]);
    expect(parentMenus(d, "sub")).toEqual(["main"]);
  });

  it("finds a direct parent and parents reached through play or schedule branches", () => {
    const d: Draft = {
      entry: "root",
      nodes: {
        root: menu([
          { key: "1", to: "direct" },
          { key: "2", to: "intro" },
          { key: "3", to: "hoursOpen" },
          { key: "4", to: "hoursClosed" },
          { key: "5", to: "hoursHoliday" },
          { key: "6", to: "missing" },
          { key: "7", to: "" },
        ]),
        direct: menu([]),
        intro: { type: "play", prompt: "p", next: "afterPlay" },
        afterPlay: menu([]),
        hoursOpen: { type: "schedule", scheduleId: "s1", open: "viaOpen", closed: "", holiday: "" },
        viaOpen: menu([]),
        hoursClosed: { type: "schedule", scheduleId: "s2", open: "", closed: "viaClosed", holiday: "" },
        viaClosed: menu([]),
        hoursHoliday: { type: "schedule", scheduleId: "s3", open: "", closed: "", holiday: "viaHoliday" },
        viaHoliday: menu([]),
      },
    };
    expect(parentMenus(d, "direct")).toEqual(["root"]);
    expect(parentMenus(d, "afterPlay")).toEqual(["root"]);
    expect(parentMenus(d, "viaOpen")).toEqual(["root"]);
    expect(parentMenus(d, "viaClosed")).toEqual(["root"]);
    expect(parentMenus(d, "viaHoliday")).toEqual(["root"]);
  });

  it("returns only the nearest enclosing menu in a 3-level chain with back-edges", () => {
    const d: Draft = {
      entry: "root",
      nodes: {
        root: menu([{ key: "1", to: "mid" }]),
        mid: menu([{ key: "1", to: "leaf" }, { key: "*", to: "root" }]),
        leaf: menu([{ key: "*", to: "mid" }]),
      },
    };
    expect(parentMenus(d, "root")).toEqual([]);
    expect(parentMenus(d, "mid")).toEqual(["root"]);
    expect(parentMenus(d, "leaf")).toEqual(["mid"]);
  });

  it("returns multiple parent menus sorted deterministically by node ID", () => {
    const d: Draft = {
      entry: "top",
      nodes: {
        top: menu([{ key: "1", to: "menuZ" }, { key: "2", to: "menuA" }]),
        menuZ: menu([{ key: "1", to: "shared" }]),
        menuA: menu([{ key: "1", to: "shared" }]),
        shared: menu([]),
      },
    };
    expect(parentMenus(d, "shared")).toEqual(["menuA", "menuZ"]);
  });

  it("terminates safely on cycles among intermediate non-menu nodes", () => {
    const d: Draft = {
      entry: "main",
      nodes: {
        main: menu([{ key: "1", to: "playA" }]),
        playA: { type: "play", prompt: "a", next: "playB" },
        playB: { type: "play", prompt: "b", next: "playA" },
        sub: menu([]),
      },
    };
    const cyclic: Draft = {
      ...d,
      nodes: {
        ...d.nodes,
        hours: { type: "schedule", scheduleId: "s1", open: "playA", closed: "sub", holiday: "" },
        playB: { type: "play", prompt: "b", next: "hours" },
      },
    };
    expect(parentMenus(cyclic, "sub")).toEqual(["main"]);
  });

  it("ignores menu noInput and invalid branches when discovering parent menus", () => {
    const d: Draft = {
      entry: "main",
      nodes: {
        main: menu([], { noInput: "onNoInput", invalid: "onInvalid" }),
        onNoInput: menu([]),
        onInvalid: menu([]),
      },
    };
    expect(parentMenus(d, "onNoInput")).toEqual([]);
    expect(parentMenus(d, "onInvalid")).toEqual([]);
  });

  it("compiles repeatMenu to a menu option edge without creating a goto node", () => {
    const d: Draft = {
      entry: "main",
      nodes: {
        main: menu([{ key: "*", to: "sales" }]),
        sales: { type: "goto", kind: "extension", value: "1001" },
      },
    };
    const next = repeatMenu(d, "main", 0);
    expect(next.nodes.main).toMatchObject({ options: [{ key: "*", to: "main" }] });
    expect(thenOf(next, walk(next), { from: "main", branch: 0 })).toBe("step");
    expect(valueOf(next, { from: "main", branch: 0 })).toBe("main");
    const sent = draftToWire(next, extensions);
    expect(sent.nodes?.main).toMatchObject({ kind: { case: "menu", value: { options: { "*": "main" } } } });
    expect(Object.keys(sent.nodes ?? {})).toEqual(["main"]);

    expect(repeatMenu(d, "missing", 0)).toBe(d);
    expect(repeatMenu(d, "sales", 0)).toBe(d);
    expect(repeatMenu(d, "main", -1)).toBe(d);
    expect(repeatMenu(d, "main", 1)).toBe(d);
  });

  it("compiles backToParentMenu to a menu option edge without creating a goto node", () => {
    const single: Draft = {
      entry: "main",
      nodes: {
        main: menu([{ key: "1", to: "sub" }]),
        sub: menu([{ key: "*", to: "sales" }]),
        sales: { type: "goto", kind: "extension", value: "1001" },
      },
    };
    const wiredSingle = backToParentMenu(single, "sub", 0);
    expect(wiredSingle.nodes.sub).toMatchObject({ options: [{ key: "*", to: "main" }] });
    expect(thenOf(wiredSingle, walk(wiredSingle), { from: "sub", branch: 0 })).toBe("step");
    expect(valueOf(wiredSingle, { from: "sub", branch: 0 })).toBe("main");
    const sent = draftToWire(wiredSingle, extensions);
    expect(sent.nodes?.sub).toMatchObject({ kind: { case: "menu", value: { options: { "*": "main" } } } });
    expect(Object.keys(sent.nodes ?? {}).toSorted()).toEqual(["main", "sub"]);

    const multi: Draft = {
      entry: "top",
      nodes: {
        top: menu([{ key: "1", to: "menuZ" }, { key: "2", to: "menuA" }]),
        menuZ: menu([{ key: "1", to: "shared" }]),
        menuA: menu([{ key: "1", to: "shared" }]),
        shared: menu([{ key: "*", to: "" }]),
      },
    };
    expect(backToParentMenu(multi, "shared", 0)).toBe(multi);
    expect(backToParentMenu(multi, "shared", 0, "top")).toBe(multi);
    expect(backToParentMenu(multi, "shared", 0, "menuZ").nodes.shared).toMatchObject({ options: [{ key: "*", to: "menuZ" }] });

    const entryOnly: Draft = { entry: "main", nodes: { main: menu([{ key: "*", to: "" }]) } };
    expect(backToParentMenu(entryOnly, "main", 0)).toBe(entryOnly);
    expect(backToParentMenu(single, "missing", 0)).toBe(single);
    expect(backToParentMenu(single, "sales", 0)).toBe(single);
    expect(backToParentMenu(single, "sub", -1)).toBe(single);
    expect(backToParentMenu(single, "sub", 1)).toBe(single);
  });
});
