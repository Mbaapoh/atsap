import type { FlowGraph } from "../../api/gen/atsapbx/v1/pbx_pb";
import type { GraphInit, RefusalReason } from "./adapter";
import { parseQueueRef } from "../queues/adapter";
import { parseVoicemailRef } from "../voicemail/adapter";

// The Call flows tree editor's model (pbx-ivr-flow-graph task 3.4, design
// D1). The editor edits a Draft: the flow graph with the node ids it was
// read with, so a republish without edits sends the very graph it read.
// Steps (schedule, menu, play) are shown as groups; a goto or hangup node
// has no step of its own and is edited in the branch that leads to it.
//
// The server stays authoritative (design D6): the checks here mirror only
// the obvious structure, so a mistake is named next to its field before
// anything is sent.

// ThenKind is what a branch's "Then" picker offers: a new step, an
// in-scope destination kind (design D2), or another existing step.
export type ThenKind = "" | "menu" | "schedule" | "play" | "extension" | "flow" | "external" | "queue" | "voicemail" | "voicemail_main" | "hangup" | "step";

export interface DirectoryEntry {
  id: string;
  number: string;
}

// A menu option as validateGraph sees it: its key, the kind picked in its
// "Then" picker, and that kind's value (the typed extension number, the
// flow id, the E.164 number or the step id).
export interface OptionDraft {
  key: string;
  kind: ThenKind;
  value: string;
}

export interface MenuDraft {
  step: string;
  options: OptionDraft[];
}

export type ProblemField = "key" | "then" | "value";

export interface MenuProblem {
  step: string;
  option: number;
  field: ProblemField;
  message: string;
}

const KEY = /^[0-9*#]$/;

// destinationProblem names what is missing or wrong in a destination of
// the given kind, or null when nothing obvious is.
function destinationProblem(
  kind: ThenKind,
  value: string,
  extensions: readonly DirectoryEntry[],
  retired: ReadonlySet<string>,
): { field: ProblemField; text: string } | null {
  switch (kind) {
    case "":
      return { field: "then", text: "choose where the call goes." };
    case "extension":
      if (value === "") return { field: "value", text: "choose an extension." };
      if (extensions.some((x) => x.number === value)) return null;
      if (retired.has(value)) return { field: "value", text: "that extension no longer exists; choose another." };
      return { field: "value", text: `${value} is not an extension of this tenant.` };
    case "flow":
      return value === "" ? { field: "value", text: "choose a call flow." } : null;
    case "external":
      return value === "" ? { field: "value", text: "enter an external number." } : null;
    case "queue":
      return parseQueueRef(value).queueId === "" ? { field: "value", text: "choose a queue." } : null;
    case "voicemail":
      return parseVoicemailRef(value) === "" ? { field: "value", text: "choose a mailbox." } : null;
    case "step":
      return value === "" ? { field: "value", text: "choose a step." } : null;
    case "voicemail_main":
    case "menu":
    case "schedule":
    case "play":
    case "hangup":
    default:
      return null;
  }
}

// validateGraph checks every menu's options in order and returns the first
// problem, naming the menu step and the key; null when nothing is wrong.
// `retired` holds extension ids a saved option still points at that the
// directory no longer lists (shown as their raw id).
export function validateGraph(
  menus: readonly MenuDraft[],
  extensions: readonly DirectoryEntry[],
  retired: ReadonlySet<string> = new Set(),
): MenuProblem | null {
  for (const menu of menus) {
    const seen = new Set<string>();
    for (const [option, o] of menu.options.entries()) {
      const at = (field: ProblemField, message: string): MenuProblem => ({ step: menu.step, option, field, message });
      if (o.key === "") return at("key", `Step ${menu.step}: option ${option + 1} needs a key.`);
      if (!KEY.test(o.key)) return at("key", `Step ${menu.step}: key "${o.key}" must be 0–9, * or #.`);
      if (seen.has(o.key)) return at("key", `Step ${menu.step}: key ${o.key} is used more than once.`);
      seen.add(o.key);
      const problem = destinationProblem(o.kind, o.value, extensions, retired);
      if (problem) return at(problem.field, `Step ${menu.step}, key ${o.key}: ${problem.text}`);
    }
  }
  return null;
}

// ---- The draft ----

export interface MenuOption {
  key: string;
  to: string;
}

export type DraftNode =
  | { type: "schedule"; scheduleId: string; open: string; closed: string; holiday: string }
  | { type: "menu"; prompt: string; timeout: string; retries: string; directDial: boolean; directDialAllow?: string; options: MenuOption[]; noInput: string; invalid: string }
  | { type: "play"; prompt: string; next: string }
  | { type: "goto"; kind: string; value: string }
  | { type: "hangup"; reason: string };

export interface Draft {
  entry: string;
  nodes: Record<string, DraftNode>;
}

// A branch is one outgoing edge: the entry, a schedule's open, closed and
// holiday, a menu's options (by index), no-input and invalid, a play's next.
export type Branch = "entry" | "open" | "closed" | "holiday" | "noInput" | "invalid" | "next" | number;

export interface Slot {
  // from is the step the branch leaves, or "" for the entry.
  from: string;
  branch: Branch;
}

export const entrySlot: Slot = { from: "", branch: "entry" };

export function slotKey(s: Slot): string {
  return `${s.from}/${String(s.branch)}`;
}

export function isStep(n: DraftNode | undefined): n is Extract<DraftNode, { type: "schedule" | "menu" | "play" }> {
  return n?.type === "schedule" || n?.type === "menu" || n?.type === "play";
}

export function childSlots(d: Draft, id: string): Slot[] {
  const n = d.nodes[id];
  if (!n) return [];
  switch (n.type) {
    case "schedule":
      return (["open", "closed", "holiday"] as const).map((branch) => ({ from: id, branch }));
    case "menu":
      return [...n.options.map((_, i) => ({ from: id, branch: i })), { from: id, branch: "noInput" }, { from: id, branch: "invalid" }];
    case "play":
      return [{ from: id, branch: "next" }];
    case "goto":
    case "hangup":
    default:
      return [];
  }
}

export function targetOf(d: Draft, s: Slot): string {
  if (s.branch === "entry") return d.entry;
  const n = d.nodes[s.from];
  if (!n) return "";
  if (typeof s.branch === "number") return n.type === "menu" ? (n.options[s.branch]?.to ?? "") : "";
  switch (s.branch) {
    case "open":
    case "closed":
    case "holiday":
      return n.type === "schedule" ? n[s.branch] : "";
    case "noInput":
    case "invalid":
      return n.type === "menu" ? n[s.branch] : "";
    case "next":
    default:
      return n.type === "play" ? n.next : "";
  }
}

function setTarget(d: Draft, s: Slot, to: string): Draft {
  if (s.branch === "entry") return { ...d, entry: to };
  const n = d.nodes[s.from];
  if (!n) return d;
  const put = (node: DraftNode): Draft => ({ ...d, nodes: { ...d.nodes, [s.from]: node } });
  const branch = s.branch;
  if (typeof branch === "number") {
    return n.type === "menu" ? put({ ...n, options: n.options.map((o, i) => (i === branch ? { ...o, to } : o)) }) : d;
  }
  if (n.type === "schedule" && (branch === "open" || branch === "closed" || branch === "holiday")) return put({ ...n, [branch]: to });
  if (n.type === "menu" && (branch === "noInput" || branch === "invalid")) return put({ ...n, [branch]: to });
  if (n.type === "play" && branch === "next") return put({ ...n, next: to });
  return d;
}

// Walk is the draft read from its entry in display order: which branch
// shows each step (its owner: the first branch to reach it), the first
// branch that reaches each node, and every reachable node.
export interface Walk {
  owner: Map<string, string>;
  firstSlot: Map<string, Slot>;
  steps: string[];
  reachable: Set<string>;
}

export function walk(d: Draft): Walk {
  const w: Walk = { owner: new Map(), firstSlot: new Map(), steps: [], reachable: new Set() };
  const visit = (s: Slot) => {
    const t = targetOf(d, s);
    const n = d.nodes[t];
    if (!n) return;
    if (!w.firstSlot.has(t)) w.firstSlot.set(t, s);
    if (w.reachable.has(t)) return;
    w.reachable.add(t);
    if (!isStep(n)) return;
    w.owner.set(t, slotKey(s));
    w.steps.push(t);
    for (const c of childSlots(d, t)) visit(c);
  };
  visit(entrySlot);
  return w;
}

// thenOf is what a branch's "Then" picker shows: the step's kind on the
// branch that owns it, "step" on any other branch reaching it, and the
// destination kind of a goto.
export function thenOf(d: Draft, w: Walk, s: Slot): ThenKind {
  const t = targetOf(d, s);
  const n = d.nodes[t];
  if (!n) return "";
  if (isStep(n)) return w.owner.get(t) === slotKey(s) ? n.type : "step";
  if (n.type === "hangup") return "hangup";
  switch (n.kind) {
    case "extension":
    case "flow":
    case "external":
    case "queue":
    case "voicemail":
    case "voicemail_main":
    case "hangup":
      return n.kind;
    default:
      return "";
  }
}

// valueOf is a branch's destination value: the goto's value, or the id of
// the step it reaches.
export function valueOf(d: Draft, s: Slot): string {
  const t = targetOf(d, s);
  const n = d.nodes[t];
  if (!n || n.type === "hangup") return "";
  return n.type === "goto" ? n.value : t;
}

function freshId(d: Draft, prefix: string): string {
  for (let i = 1; ; i++) {
    const id = `${prefix}-${i}`;
    if (!(id in d.nodes)) return id;
  }
}

const fresh: Record<"menu" | "schedule" | "play", () => DraftNode> = {
  menu: () => ({ type: "menu", prompt: "", timeout: "5", retries: "2", directDial: false, directDialAllow: "", options: [], noInput: "", invalid: "" }),
  schedule: () => ({ type: "schedule", scheduleId: "", open: "", closed: "", holiday: "" }),
  play: () => ({ type: "play", prompt: "", next: "" }),
};

// chooseThen points a branch at a new node of the chosen kind (a shared
// node is never changed under another branch), at an existing step, or at
// nothing.
export function chooseThen(d: Draft, w: Walk, s: Slot, kind: ThenKind): Draft {
  switch (kind) {
    case "":
      return setTarget(d, s, "");
    case "step":
      return setTarget(d, s, w.steps.find((id) => id !== s.from) ?? "");
    case "menu":
    case "schedule":
    case "play": {
      const id = freshId(d, kind === "schedule" ? "hours" : kind);
      return setTarget({ ...d, nodes: { ...d.nodes, [id]: fresh[kind]() } }, s, id);
    }
    case "extension":
    case "flow":
    case "external":
    case "queue":
    case "voicemail":
    case "voicemail_main":
    case "hangup":
    default: {
      const id = freshId(d, "to");
      return setTarget({ ...d, nodes: { ...d.nodes, [id]: { type: "goto", kind, value: "" } } }, s, id);
    }
  }
}

function references(d: Draft, id: string): number {
  let n = d.entry === id ? 1 : 0;
  for (const from of Object.keys(d.nodes)) {
    for (const s of childSlots(d, from)) if (targetOf(d, s) === id) n++;
  }
  return n;
}

// setValue sets a branch's destination value: a goto's value (copied first
// when another branch shares it), or the step an "Another step" branch
// reaches.
export function setValue(d: Draft, s: Slot, value: string): Draft {
  const t = targetOf(d, s);
  const n = d.nodes[t];
  if (n?.type !== "goto") return setTarget(d, s, value);
  if (references(d, t) > 1) {
    const id = freshId(d, "to");
    return setTarget({ ...d, nodes: { ...d.nodes, [id]: { ...n, value } } }, s, id);
  }
  return { ...d, nodes: { ...d.nodes, [t]: { ...n, value } } };
}

type MenuNode = Extract<DraftNode, { type: "menu" }>;

// patchMenu changes a menu step's own fields.
export function patchMenu(d: Draft, id: string, patch: Partial<Omit<MenuNode, "type" | "options">>): Draft {
  const n = d.nodes[id];
  if (n?.type !== "menu") return d;
  return { ...d, nodes: { ...d.nodes, [id]: { ...n, ...patch } } };
}

// setPrompt changes a menu or play step's prompt.
export function setPrompt(d: Draft, id: string, prompt: string): Draft {
  const n = d.nodes[id];
  if (n?.type !== "menu" && n?.type !== "play") return d;
  return { ...d, nodes: { ...d.nodes, [id]: { ...n, prompt } } };
}

export function setSchedule(d: Draft, id: string, scheduleId: string): Draft {
  const n = d.nodes[id];
  if (n?.type !== "schedule") return d;
  return { ...d, nodes: { ...d.nodes, [id]: { ...n, scheduleId } } };
}

export function addOption(d: Draft, id: string): Draft {
  const n = d.nodes[id];
  if (n?.type !== "menu") return d;
  return { ...d, nodes: { ...d.nodes, [id]: { ...n, options: [...n.options, { key: "", to: "" }] } } };
}

export function removeOption(d: Draft, id: string, index: number): Draft {
  const n = d.nodes[id];
  if (n?.type !== "menu") return d;
  return { ...d, nodes: { ...d.nodes, [id]: { ...n, options: n.options.filter((_, i) => i !== index) } } };
}

export function setOptionKey(d: Draft, id: string, index: number, key: string): Draft {
  const n = d.nodes[id];
  if (n?.type !== "menu") return d;
  return { ...d, nodes: { ...d.nodes, [id]: { ...n, options: n.options.map((o, i) => (i === index ? { ...o, key } : o)) } } };
}

// ---- Menu shortcuts (ivr-menu-shortcuts, design D1) ----

// buildParentReverseEdges indexes incoming step edges along the paths
// that enclose a submenu: menu.options, play.next, and
// schedule.{open,closed,holiday} (menu.noInput and menu.invalid excluded
// per design D1), and records which node IDs are menus.
function buildParentReverseEdges(d: Draft): { incoming: Map<string, string[]>; menus: Set<string> } {
  const incoming = new Map<string, string[]>();
  const menus = new Set<string>();
  const add = (from: string, to: string) => {
    if (to === "") return;
    const list = incoming.get(to);
    if (list) list.push(from);
    else incoming.set(to, [from]);
  };
  for (const [id, node] of Object.entries(d.nodes)) {
    switch (node.type) {
      case "menu":
        menus.add(id);
        for (const opt of node.options) add(id, opt.to);
        break;
      case "play":
        add(id, node.next);
        break;
      case "schedule":
        add(id, node.open);
        add(id, node.closed);
        add(id, node.holiday);
        break;
      case "goto":
      case "hangup":
        break;
    }
  }
  return { incoming, menus };
}

// reachableWithout returns every node reachable from d.entry without
// passing through `blocked`. Nodes outside this set are either
// unreachable or descendants reachable only through `blocked` (e.g. a
// child menu whose Back option points back to `blocked`).
function reachableWithout(d: Draft, blocked: string): Set<string> {
  const seen = new Set<string>();
  const visit = (id: string) => {
    if (id === "" || id === blocked || seen.has(id) || !(id in d.nodes)) return;
    seen.add(id);
    for (const slot of childSlots(d, id)) visit(targetOf(d, slot));
  };
  visit(d.entry);
  return seen;
}

// parentMenus returns the nearest enclosing menu node ID(s) that reach
// `menuId` via menu.options, play.next, or schedule.{open,closed,holiday},
// sorted deterministically by node ID. Cycle-safe: stops on visited nodes
// and ignores back-edges from descendants reachable only through `menuId`.
export function parentMenus(d: Draft, menuId: string): string[] {
  if (d.nodes[menuId]?.type !== "menu") return [];
  const allowed = reachableWithout(d, menuId);
  const { incoming, menus } = buildParentReverseEdges(d);
  const visited = new Set<string>([menuId]);
  const parents = new Set<string>();
  const walkBack = (cur: string) => {
    for (const prev of incoming.get(cur) ?? []) {
      if (visited.has(prev) || !allowed.has(prev)) continue;
      visited.add(prev);
      if (menus.has(prev)) parents.add(prev);
      else walkBack(prev);
    }
  };
  walkBack(menuId);
  return [...parents].toSorted();
}

// repeatMenu compiles the "Repeat this menu" shortcut to a menu.options
// edge pointing back to `menuId` (not a goto node).
export function repeatMenu(d: Draft, menuId: string, optionIndex: number): Draft {
  const n = d.nodes[menuId];
  if (n?.type !== "menu" || optionIndex < 0 || optionIndex >= n.options.length) return d;
  return setTarget(d, { from: menuId, branch: optionIndex }, menuId);
}

// backToParentMenu compiles the "Back to previous menu" shortcut to a
// menu.options edge pointing at an enclosing parent menu (not a goto
// node). When `parentId` is omitted it applies only when there is a
// single unambiguous parent; when provided it must be one of
// parentMenus(d, menuId).
export function backToParentMenu(d: Draft, menuId: string, optionIndex: number, parentId?: string): Draft {
  const n = d.nodes[menuId];
  if (n?.type !== "menu" || optionIndex < 0 || optionIndex >= n.options.length) return d;
  const parents = parentMenus(d, menuId);
  let target: string | undefined;
  if (parentId !== undefined) {
    if (parents.includes(parentId)) target = parentId;
  } else if (parents.length === 1) {
    target = parents[0];
  }
  if (target === undefined) return d;
  return setTarget(d, { from: menuId, branch: optionIndex }, target);
}

// ---- Wire conversion ----

// draftFromWire reads a flow's graph (a v1 revision arrives converted by
// the server, design D5). An extension shows as its number; one the
// directory no longer lists shows as its raw id and is returned in retired.
export function draftFromWire(g: FlowGraph | undefined, extensions: readonly DirectoryEntry[]): { draft: Draft; retired: Set<string> } {
  const retired = new Set<string>();
  const nodes: Record<string, DraftNode> = {};
  for (const [id, node] of Object.entries(g?.nodes ?? {})) {
    const k = node.kind;
    switch (k.case) {
      case "schedule":
        nodes[id] = { type: "schedule", scheduleId: k.value.scheduleId, open: k.value.open, closed: k.value.closed, holiday: k.value.holiday };
        break;
      case "menu":
        nodes[id] = {
          type: "menu", prompt: k.value.prompt, timeout: String(k.value.timeoutSeconds), retries: String(k.value.retries),
          directDial: k.value.directDial, directDialAllow: (k.value.directDialAllow ?? []).join(", "),
          options: Object.entries(k.value.options).map(([key, to]) => ({ key, to })),
          noInput: k.value.noInput, invalid: k.value.invalid,
        };
        break;
      case "play":
        nodes[id] = { type: "play", prompt: k.value.prompt, next: k.value.next };
        break;
      case "goto": {
        const kind = k.value.destination?.kind ?? "";
        let value = k.value.destination?.ref ?? "";
        if (kind === "extension") {
          const ext = extensions.find((x) => x.id === value);
          if (ext) value = ext.number;
          else retired.add(value);
        }
        nodes[id] = { type: "goto", kind, value };
        break;
      }
      case "hangup":
        nodes[id] = { type: "hangup", reason: k.value.reason };
        break;
      case undefined:
        break;
    }
  }
  return { draft: { entry: g?.entry ?? "", nodes }, retired };
}

function wireNode(n: DraftNode, extensions: readonly DirectoryEntry[]): NonNullable<GraphInit["nodes"]>[string] {
  switch (n.type) {
    case "schedule":
      return { kind: { case: "schedule", value: { scheduleId: n.scheduleId, open: n.open, closed: n.closed, holiday: n.holiday } } };
    case "menu": {
      const allow = parseDirectDialAllow(n.directDialAllow ?? "");
      return {
        kind: {
          case: "menu",
          value: {
            prompt: n.prompt, timeoutSeconds: Number(n.timeout) || 0, retries: Number(n.retries) || 0,
            directDial: n.directDial, ...(allow.length > 0 ? { directDialAllow: allow } : {}),
            options: Object.fromEntries(n.options.map((o) => [o.key, o.to])), noInput: n.noInput, invalid: n.invalid,
          },
        },
      };
    }
    case "play":
      return { kind: { case: "play", value: { prompt: n.prompt, next: n.next } } };
    case "goto": {
      const ref = n.kind === "extension" ? (extensions.find((x) => x.number === n.value)?.id ?? n.value) : n.value;
      return { kind: { case: "goto", value: { destination: { kind: n.kind, ref: n.kind === "hangup" || n.kind === "voicemail_main" ? "" : ref } } } };
    }
    case "hangup":
    default:
      return { kind: { case: "hangup", value: { reason: n.reason } } };
  }
}

// draftToWire is the graph to publish: every node reachable from the
// entry, with extension numbers turned back into ids. Nodes the editor
// left behind (a branch pointed elsewhere) are not sent. Dropping them
// loses nothing stored: the server refuses unreachable nodes at publish
// (design D6), so no stored graph has any for a draft to carry.
export function draftToWire(d: Draft, extensions: readonly DirectoryEntry[]): GraphInit {
  const w = walk(d);
  const nodes: NonNullable<GraphInit["nodes"]> = {};
  for (const id of w.reachable) {
    const n = d.nodes[id];
    if (n) nodes[id] = wireNode(n, extensions);
  }
  return { entry: d.entry, nodes };
}

// ---- Naming problems ----

const branchNames: Record<Exclude<Branch, number | "entry">, string> = {
  open: "When open",
  closed: "When closed",
  holiday: "On a holiday",
  noInput: "When no key is pressed",
  invalid: "When the key is not valid",
  next: "After the prompt",
};

// branchName is a branch's group name in the editor.
export function branchName(s: Slot): string {
  if (s.branch === "entry") return "Start";
  if (typeof s.branch === "number") return `Option ${s.branch + 1}`;
  return branchNames[s.branch];
}

// slotLabel names a branch in a message: "Start", "Step main, key 1" or
// "Step hours, when closed".
export function slotLabel(d: Draft, s: Slot): string {
  if (s.branch === "entry") return "Start";
  if (typeof s.branch === "number") {
    const n = d.nodes[s.from];
    const key = n?.type === "menu" ? (n.options[s.branch]?.key ?? "") : "";
    return `Step ${s.from}, key ${key}`;
  }
  return `Step ${s.from}, ${branchNames[s.branch].toLowerCase()}`;
}

// Problem is a refusal the editor shows on a field: target is the field
// (see fieldTarget), server marks one the server returned.
export interface Problem {
  target: string;
  message: string;
  server: boolean;
}

export function fieldTarget(s: Slot, field: ProblemField): string {
  return `slot:${slotKey(s)}:${field}`;
}

export function stepTarget(id: string): string {
  return `step:${id}`;
}

// MenuLimit is a menu step's numeric field: its own target and range.
export type MenuLimit = "timeout" | "retries";

export function limitTarget(id: string, limit: MenuLimit): string {
  return `${stepTarget(id)}:${limit}`;
}

// MaxDirectDialAllowEntries mirrors domain.MaxDirectDialAllowEntries (D-104).
export const MAX_DIRECT_DIAL_ALLOW_ENTRIES = 64;

const ALLOW_SINGLE = /^[0-9]{1,16}$/;
const ALLOW_RANGE = /^([0-9]{1,16})-([0-9]{1,16})$/;

export function allowListTarget(id: string): string {
  return `${stepTarget(id)}:directDialAllow`;
}

// parseDirectDialAllow splits a comma-separated allow-list string into
// trimmed entries (design D2: the console trims comma-separated tokens
// before submitting; empty input returns an empty list).
export function parseDirectDialAllow(raw: string): string[] {
  if (raw.trim() === "") return [];
  return raw.split(",").map((part) => part.trim());
}

// validateDirectDialAllow validates raw against design D2's rules: at most
// 64 entries, each a single numeric extension `^[0-9]{1,16}$` or an
// ascending same-length inclusive range `start-end`. Returns null when valid.
export function validateDirectDialAllow(raw: string): string | null {
  const entries = parseDirectDialAllow(raw);
  if (entries.length === 0) return null;
  if (entries.length > MAX_DIRECT_DIAL_ALLOW_ENTRIES) {
    return `enter at most ${MAX_DIRECT_DIAL_ALLOW_ENTRIES} numbers or ranges.`;
  }
  for (const entry of entries) {
    if (ALLOW_SINGLE.test(entry)) continue;
    const m = ALLOW_RANGE.exec(entry);
    if (m) {
      const start = m[1] ?? "";
      const end = m[2] ?? "";
      if (start.length === end.length && start <= end) continue;
    }
    return "use single numbers or ascending same-length ranges (for example 200-299).";
  }
  return null;
}

const limits: Record<MenuLimit, { min: number; max: number; text: string }> = {
  timeout: { min: 1, max: 60, text: "the timeout must be a whole number of seconds from 1 to 60." },
  retries: { min: 0, max: 5, text: "retries must be a whole number from 0 to 5." },
};

// limitProblem mirrors the server's menu limits (design D6) as a field
// error only; the server stays authoritative.
function limitProblem(id: string, n: { timeout: string; retries: string }): Problem | null {
  for (const limit of ["timeout", "retries"] as const) {
    const raw = n[limit].trim();
    const v = Number(raw);
    const { min, max, text } = limits[limit];
    if (raw === "" || !Number.isInteger(v) || v < min || v > max) {
      return { target: limitTarget(id, limit), message: `Step ${id}: ${text}`, server: false };
    }
  }
  return null;
}

// localProblem checks the draft before anything is sent: the start is
// chosen, then every menu (validateGraph), then the destinations of the
// other branches.
export function localProblem(
  d: Draft,
  extensions: readonly DirectoryEntry[],
  retired: ReadonlySet<string>,
): Problem | null {
  const w = walk(d);
  if (thenOf(d, w, entrySlot) === "") return { target: fieldTarget(entrySlot, "then"), message: "Start: choose where the call goes.", server: false };

  const menus: MenuDraft[] = [];
  for (const id of w.steps) {
    const n = d.nodes[id];
    if (n?.type !== "menu") continue;
    const limit = limitProblem(id, n);
    if (limit) return limit;
    const allowErr = validateDirectDialAllow(n.directDialAllow ?? "");
    if (allowErr) return { target: allowListTarget(id), message: `Step ${id}: ${allowErr}`, server: false };
    menus.push({
      step: id,
      options: n.options.map((o, i) => {
        const s = { from: id, branch: i };
        return { key: o.key, kind: thenOf(d, w, s), value: valueOf(d, s) };
      }),
    });
  }
  const menuProblem = validateGraph(menus, extensions, retired);
  if (menuProblem) {
    return { target: fieldTarget({ from: menuProblem.step, branch: menuProblem.option }, menuProblem.field), message: menuProblem.message, server: false };
  }

  for (const s of [entrySlot, ...w.steps.flatMap((id) => childSlots(d, id))]) {
    if (typeof s.branch === "number") continue;
    const kind = thenOf(d, w, s);
    // An unset branch is left to the server: some are optional (D6).
    if (kind === "") continue;
    const problem = destinationProblem(kind, valueOf(d, s), extensions, retired);
    if (problem) return { target: fieldTarget(s, problem.field), message: `${slotLabel(d, s)}: ${problem.text}`, server: false };
  }
  return null;
}

const reasons: Record<RefusalReason, string> = {
  "dead-end": "it has no next step; choose where the call goes next.",
  "too-deep": "menus are nested too deep (at most 5 levels, counting other call flows).",
  prompt: "a menu needs a prompt.",
  policy: "the outbound policy refuses this number.",
  missing: "what it points to no longer exists; choose another.",
  disabled: "what it points to is disabled; choose another or enable it.",
  "not-available": "this destination is not available yet; choose another.",
  timeout: limits.timeout.text,
  retries: limits.retries.text,
  "direct-dial-allow": "use up to 64 single numbers or ascending same-length ranges (for example 200-299).",
  other: "this step was refused; check its fields.",
};

// serverProblem places a server refusal naming a node on that node's
// field: a step's own first field, or the destination field of the branch
// that leads to a goto. Null when the node is not in the draft.
export function serverProblem(d: Draft, node: string, reason: RefusalReason): Problem | null {
  const n = d.nodes[node];
  if (!n) return null;
  if (n.type === "menu" && (reason === "timeout" || reason === "retries")) {
    return { target: limitTarget(node, reason), message: `Step ${node}: ${reasons[reason]}`, server: true };
  }
  if (n.type === "menu" && reason === "direct-dial-allow") {
    return { target: allowListTarget(node), message: `Step ${node}: ${reasons[reason]}`, server: true };
  }
  if (isStep(n)) {
    const text = n.type === "play" && reason === "prompt" ? "a play step needs a prompt." : reasons[reason];
    return { target: stepTarget(node), message: `Step ${node}: ${text}`, server: true };
  }
  const s = walk(d).firstSlot.get(node);
  if (!s) return null;
  const field: ProblemField = n.type === "goto" && n.kind !== "hangup" && n.kind !== "voicemail_main" ? "value" : "then";
  return { target: fieldTarget(s, field), message: `${slotLabel(d, s)}: ${reasons[reason]}`, server: true };
}
