import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";
import { server } from "../../test/msw";
import { createApiClients } from "../clients";
import { FlowDestinationSchema, FlowGraphSchema, FlowNodeSchema } from "../gen/atsapbx/v1/pbx_pb";
import { createApiTransport } from "../transport";
import { flowIds, flowVoicemailHandlers } from "./flow";
import { queueIds, settingsWith } from "./queue";
import { mailboxIds } from "./voicemail";

const pbx = () => createApiClients(createApiTransport({ baseUrl: "http://localhost:3000" })).pbx;

const fail = (p: Promise<unknown>) =>
  p.then(
    () => undefined,
    (e: unknown) => e,
  );
const codeOf = (err: unknown) => (err instanceof ConnectError ? err.code : undefined);
const messageOf = (err: unknown) => (err instanceof ConnectError ? err.rawMessage : undefined);

describe("slice-3 flow and queue voicemail destination mocks (3.0c)", () => {
  it("accepts voicemail overflow, no-agents and full destinations on queues, and refuses disabled or missing mailboxes", async () => {
    const c = pbx();
    const vmAna = create(FlowDestinationSchema, { kind: "voicemail", ref: JSON.stringify({ mailbox_id: mailboxIds.ana }) });
    const vmLobby = create(FlowDestinationSchema, { kind: "voicemail", ref: JSON.stringify({ mailbox_id: mailboxIds.lobby }) });
    const vmMissing = create(FlowDestinationSchema, { kind: "voicemail", ref: JSON.stringify({ mailbox_id: "00000000-0000-4000-8000-00000000dead" }) });
    const vmBad = create(FlowDestinationSchema, { kind: "voicemail", ref: "not-json" });

    const created = (await c.createQueue({
      settings: settingsWith({
        name: "Voicemail overflow queue",
        overflowDestination: vmAna,
        noAgentsDestination: vmAna,
        fullDestination: vmAna,
      }),
    })).queue;
    expect(created?.settings?.overflowDestination?.kind).toBe("voicemail");

    const disabled = await fail(c.updateQueue({ queueId: queueIds.support, etag: "1", settings: settingsWith({ overflowDestination: vmLobby }) }));
    expect(codeOf(disabled)).toBe(Code.FailedPrecondition);

    const missing = await fail(c.createQueue({ settings: settingsWith({ name: "Q2", noAgentsDestination: vmMissing }) }));
    expect(codeOf(missing)).toBe(Code.FailedPrecondition);

    const bad = await fail(c.createQueue({ settings: settingsWith({ name: "Q3", fullDestination: vmBad }) }));
    expect(codeOf(bad)).toBe(Code.InvalidArgument);

    const emptyMb = create(FlowDestinationSchema, { kind: "voicemail", ref: "{}" });
    expect(codeOf(await fail(c.createQueue({ settings: settingsWith({ name: "Q4", overflowDestination: emptyMb }) })))).toBe(Code.InvalidArgument);
  });

  it("accepts voicemail and voicemail_main destinations on flows, and refuses disabled mailboxes or non-empty voicemail_main ref", async () => {
    server.use(...flowVoicemailHandlers);
    const c = pbx();

    const graphWith = (kind: string, ref: string) =>
      create(FlowGraphSchema, {
        entry: "leave",
        nodes: {
          leave: create(FlowNodeSchema, {
            kind: { case: "goto", value: { destination: { kind, ref } } },
          }),
          done: create(FlowNodeSchema, {
            kind: { case: "hangup", value: {} },
          }),
        },
      });

    const created = (await c.createFlow({
      name: "After hours",
      number: "+237222000100",
      graph: graphWith("voicemail", JSON.stringify({ mailbox_id: mailboxIds.ana })),
    })).flow;
    expect(created?.activeVersion).toBe(1);

    const noGraph = (await c.createFlow({ name: "Bare", number: "+237222000101" })).flow;
    expect(noGraph?.activeVersion).toBe(1);

    const published = (await c.publishFlow({
      flowId: flowIds.main,
      graph: graphWith("voicemail_main", ""),
    })).flow;
    expect(published?.activeVersion).toBe(2);

    const disabled = await fail(c.publishFlow({
      flowId: flowIds.main,
      graph: graphWith("voicemail", JSON.stringify({ mailbox_id: mailboxIds.lobby })),
    }));
    expect(codeOf(disabled)).toBe(Code.InvalidArgument);
    expect(messageOf(disabled)).toContain('node "leave"');

    const missing = await fail(c.publishFlow({
      flowId: flowIds.main,
      graph: graphWith("voicemail", JSON.stringify({ mailbox_id: "00000000-0000-4000-8000-00000000dead" })),
    }));
    expect(codeOf(missing)).toBe(Code.InvalidArgument);

    const badJson = await fail(c.publishFlow({
      flowId: flowIds.main,
      graph: graphWith("voicemail", "not-json"),
    }));
    expect(codeOf(badJson)).toBe(Code.InvalidArgument);

    const emptyId = await fail(c.publishFlow({
      flowId: flowIds.main,
      graph: graphWith("voicemail", "{}"),
    }));
    expect(codeOf(emptyId)).toBe(Code.InvalidArgument);

    const reserved = await fail(c.publishFlow({
      flowId: flowIds.main,
      graph: graphWith("ring_group", "rg-1"),
    }));
    expect(codeOf(reserved)).toBe(Code.InvalidArgument);

    const badMain = await fail(c.publishFlow({
      flowId: flowIds.main,
      graph: graphWith("voicemail_main", "unexpected"),
    }));
    expect(codeOf(badMain)).toBe(Code.InvalidArgument);
    expect(messageOf(badMain)).toContain('node "leave"');

    const okAllow = (await c.publishFlow({
      flowId: flowIds.main,
      graph: create(FlowGraphSchema, {
        entry: "main",
        nodes: {
          main: create(FlowNodeSchema, {
            kind: {
              case: "menu",
              value: { prompt: "sound:main", timeoutSeconds: 5, retries: 1, directDial: true, directDialAllow: ["100", "200-299"], options: {} },
            },
          }),
        },
      }),
    })).flow;
    expect(okAllow?.activeVersion).toBe(2);

    const badAllow = await fail(c.publishFlow({
      flowId: flowIds.main,
      graph: create(FlowGraphSchema, {
        entry: "main",
        nodes: {
          main: create(FlowNodeSchema, {
            kind: {
              case: "menu",
              value: { prompt: "sound:main", timeoutSeconds: 5, retries: 1, directDial: false, directDialAllow: ["300-200"], options: {} },
            },
          }),
        },
      }),
    }));
    expect(codeOf(badAllow)).toBe(Code.InvalidArgument);
    expect(messageOf(badAllow)).toContain('node "main"');
  });
});
