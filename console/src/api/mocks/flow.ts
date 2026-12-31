// Test-only MSW handlers for the call-flow destination contract additions
// in pbx-voicemail task 3.0c (voicemail and voicemail_main goto nodes).
import { create } from "@bufbuild/protobuf";
import {
  FlowSchema,
  PbxService,
  type FlowGraph,
} from "../gen/atsapbx/v1/pbx_pb";
import { ConnectRefusal, pbxHandler } from "./agent";
import { mailboxFixtures } from "./voicemail";

const m = PbxService.method;

const mailboxById = new Map(Object.values(mailboxFixtures).map((x) => [x.mailboxId, x]));

const enabledFlowDestinations = new Set([
  "extension",
  "flow",
  "queue",
  "voicemail",
  "voicemail_main",
  "external",
  "hangup",
]);

const allowSingle = /^[0-9]{1,16}$/;
const allowRange = /^([0-9]{1,16})-([0-9]{1,16})$/;

function isValidAllowEntry(entry: string): boolean {
  if (allowSingle.test(entry)) return true;
  const match = allowRange.exec(entry);
  if (!match) return false;
  const start = match[1] ?? "";
  const end = match[2] ?? "";
  return start.length === end.length && start <= end;
}

function refuseFlowGraph(graph: FlowGraph | undefined): ConnectRefusal | null {
  if (!graph) return null;
  for (const [nodeId, node] of Object.entries(graph.nodes)) {
    if (node.kind.case === "menu") {
      const allow = node.kind.value.directDialAllow;
      if (allow.length > 64 || allow.some((e) => !isValidAllowEntry(e))) {
        return new ConnectRefusal("invalid_argument", `invalid input: node "${nodeId}": direct dial allow list is invalid`);
      }
      continue;
    }
    if (node.kind.case !== "goto") continue;
    const dest = node.kind.value.destination;
    if (!dest || !enabledFlowDestinations.has(dest.kind)) {
      return new ConnectRefusal("invalid_argument", `invalid input: node "${nodeId}": destination kind is not yet available: "${dest?.kind ?? ""}"`);
    }
    if (dest.kind === "voicemail_main") {
      if (dest.ref !== "") {
        return new ConnectRefusal("invalid_argument", `invalid input: node "${nodeId}": voicemail_main takes no ref`);
      }
      continue;
    }
    if (dest.kind === "voicemail") {
      let parsed: unknown;
      try {
        parsed = JSON.parse(dest.ref);
      } catch {
        return new ConnectRefusal("invalid_argument", `invalid input: node "${nodeId}": voicemail ref must be {"mailbox_id": "<uuid>"}`);
      }
      const mbId =
        typeof parsed === "object" && parsed !== null && "mailbox_id" in parsed && typeof parsed.mailbox_id === "string"
          ? parsed.mailbox_id
          : "";
      const mb = mailboxById.get(mbId);
      if (!mb) {
        return new ConnectRefusal("invalid_argument", `invalid input: node "${nodeId}": Mailbox not found`);
      }
      if (!mb.enabled) {
        return new ConnectRefusal("invalid_argument", `invalid input: node "${nodeId}": Mailbox is disabled`);
      }
    }
  }
  return null;
}

export const flowIds = {
  main: "00000000-0000-4000-8000-000000000f01",
} as const;

// flowVoicemailHandlers answer CreateFlow and PublishFlow for tests exercising
// the slice-3 voicemail and voicemail_main flow destinations (task 3.0c).
export const flowVoicemailHandlers = [
  pbxHandler(m.createFlow, (req) => {
    const refusal = refuseFlowGraph(req.graph);
    if (refusal) return refusal;
    return {
      flow: create(FlowSchema, {
        flowId: flowIds.main,
        name: req.name,
        number: req.number,
        activeVersion: 1,
        graph: req.graph,
      }),
    };
  }),
  pbxHandler(m.publishFlow, (req) => {
    const refusal = refuseFlowGraph(req.graph);
    if (refusal) return refusal;
    return {
      flow: create(FlowSchema, {
        flowId: req.flowId,
        name: "Main menu",
        number: "+237222000100",
        activeVersion: 2,
        graph: req.graph,
      }),
    };
  }),
];
