import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";
import { server } from "../../test/msw";
import { createApiClients } from "../clients";
import { findErrorDetails } from "../errors";
import { AgentState, FlowDestinationSchema, PbxService, QueueInUseSchema, QueueStrategy } from "../gen/atsapbx/v1/pbx_pb";
import { createApiTransport } from "../transport";
import { agentFixtures, pbxHandler } from "./agent";
import { agentQueueFixtures, defaultQueueSettings, principalIds, queueIds, settingsWith } from "./queue";

// The queue mocks answer the generated client exactly as the 2.0c contract
// says, so the Queues screen can be built on them before task 2.5.
const pbx = () => createApiClients(createApiTransport({ baseUrl: "http://localhost:3000" })).pbx;

const fail = (p: Promise<unknown>) =>
  p.then(
    () => undefined,
    (e: unknown) => e,
  );
const codeOf = (err: unknown) => (err instanceof ConnectError ? err.code : undefined);
const messageOf = (err: unknown) => (err instanceof ConnectError ? err.rawMessage : undefined);

describe("queue contract mocks", () => {
  it("list queues and read one with its members by position", async () => {
    const c = pbx();
    expect((await c.listQueues({})).queues.map((q) => q.settings?.name)).toEqual(["Billing", "Sales", "Support"]);
    const got = await c.getQueue({ queueId: queueIds.support });
    expect(got.queue?.etag).toBe("1");
    expect(got.queue?.memberCount).toBe(2);
    expect(got.queue?.settings?.number).toBe("600");
    expect(got.members.map((x) => [x.displayName, x.position, x.penalty])).toEqual([
      ["Ana Ndip", 1, 0],
      ["Ben Tabi", 2, 1],
    ]);
    expect((await c.getQueue({ queueId: queueIds.sales })).members).toEqual([]);
    expect(codeOf(await fail(c.getQueue({ queueId: "00000000-0000-4000-8000-00000000dead" })))).toBe(Code.NotFound);
  });

  it("create a queue and refuse what the contract refuses", async () => {
    const c = pbx();
    const made = (await c.createQueue({ settings: settingsWith({ name: "Help desk" }) })).queue;
    expect(made).toMatchObject({ queueId: queueIds.created, etag: "1", memberCount: 0 });
    expect(made?.settings?.strategy).toBe(QueueStrategy.LONGEST_IDLE);

    const noOverflow = await fail(c.createQueue({ settings: settingsWith({ name: "X", overflowDestination: undefined }) }));
    expect(codeOf(noOverflow)).toBe(Code.InvalidArgument);
    expect(messageOf(noOverflow)).toBe("Choose where calls go after the maximum wait");

    const tooOften = await fail(c.createQueue({ settings: settingsWith({ name: "X", announceEverySeconds: 20 }) }));
    expect(messageOf(tooOften)).toBe("Announcements every 20 s are too frequent (30-600)");

    expect(codeOf(await fail(c.createQueue({ settings: settingsWith({ name: "X", strategy: QueueStrategy.UNSPECIFIED }) })))).toBe(Code.InvalidArgument);

    const dup = await fail(c.createQueue({ settings: defaultQueueSettings }));
    expect(codeOf(dup)).toBe(Code.AlreadyExists);
    expect(messageOf(dup)).toBe("A queue called Support exists");
    expect(codeOf(await fail(c.createQueue({})))).toBe(Code.InvalidArgument);
  });

  it("update with the current etag, and refuse a stale one or a self overflow", async () => {
    const c = pbx();
    const settings = settingsWith({ number: "600" });
    const saved = (await c.updateQueue({ queueId: queueIds.support, etag: "1", settings: settingsWith({ ringSeconds: 20 }) })).queue;
    expect(saved).toMatchObject({ etag: "2", memberCount: 2 });
    expect(saved?.settings?.ringSeconds).toBe(20);

    const stale = await fail(c.updateQueue({ queueId: queueIds.support, etag: "0", settings }));
    expect(codeOf(stale)).toBe(Code.Aborted);
    expect(messageOf(stale)).toBe("Someone else changed this queue; reload");
    expect(codeOf(await fail(c.updateQueue({ queueId: queueIds.support, settings })))).toBe(Code.InvalidArgument);
    expect(codeOf(await fail(c.updateQueue({ queueId: queueIds.created, etag: "1", settings })))).toBe(Code.NotFound);

    const toSelf = create(FlowDestinationSchema, { kind: "queue", ref: JSON.stringify({ queue_id: queueIds.support, priority: 0 }) });
    const self = await fail(c.updateQueue({ queueId: queueIds.support, etag: "1", settings: settingsWith({ overflowDestination: toSelf }) }));
    expect(codeOf(self)).toBe(Code.FailedPrecondition);
    expect(messageOf(self)).toBe("A queue can't overflow to itself");
    const badRef = create(FlowDestinationSchema, { kind: "queue", ref: "not json" });
    expect((await c.updateQueue({ queueId: queueIds.support, etag: "1", settings: settingsWith({ overflowDestination: badRef }) })).queue?.etag).toBe("2");
  });

  it("delete a queue, and refuse one a flow enters or callers wait in, with a QueueInUse detail", async () => {
    const c = pbx();
    await c.deleteQueue({ queueId: queueIds.support });

    const used = await fail(c.deleteQueue({ queueId: queueIds.sales }));
    expect(codeOf(used)).toBe(Code.FailedPrecondition);
    expect(findErrorDetails(used, QueueInUseSchema)[0]?.flowNames).toEqual(["Main menu"]);

    const waiting = await fail(c.deleteQueue({ queueId: queueIds.billing }));
    expect(messageOf(waiting)).toBe("3 callers are waiting");
    expect(findErrorDetails(waiting, QueueInUseSchema)[0]?.waitingCallers).toBe(3);

    const target = await fail(c.deleteQueue({ queueId: queueIds.overflowTarget }));
    expect(messageOf(target)).toBe("Other queues send callers here");
    expect(findErrorDetails(target, QueueInUseSchema)[0]?.queueNames).toEqual(["Sales overflow"]);
    expect(codeOf(await fail(c.deleteQueue({ queueId: queueIds.created })))).toBe(Code.NotFound);
  });

  it("add, update and remove members with the documented refusals", async () => {
    const c = pbx();
    const q = queueIds.support;
    const added = (await c.addQueueMember({ queueId: q, principalId: principalIds.dora, position: 3, penalty: 2, enabled: true })).member;
    expect(added).toMatchObject({ displayName: "Dora Ewane", position: 3, penalty: 2, enabled: true });

    const noExt = await fail(c.addQueueMember({ queueId: q, principalId: principalIds.chi, position: 3 }));
    expect(codeOf(noExt)).toBe(Code.FailedPrecondition);
    expect(messageOf(noExt)).toBe("Chi Fon has no extension");
    expect(codeOf(await fail(c.addQueueMember({ queueId: q, principalId: principalIds.ana, position: 3 })))).toBe(Code.AlreadyExists);
    expect(codeOf(await fail(c.addQueueMember({ queueId: q, principalId: "nobody", position: 3 })))).toBe(Code.NotFound);
    expect(codeOf(await fail(c.addQueueMember({ queueId: queueIds.created, principalId: principalIds.dora, position: 3 })))).toBe(Code.NotFound);
    expect(codeOf(await fail(c.addQueueMember({ queueId: q, principalId: principalIds.dora, position: 3, penalty: 10 })))).toBe(Code.InvalidArgument);
    expect(codeOf(await fail(c.addQueueMember({ queueId: q, principalId: principalIds.dora, position: 0 })))).toBe(Code.InvalidArgument);

    const moved = (await c.updateQueueMember({ queueId: q, principalId: principalIds.ben, position: 1, penalty: 0, enabled: false })).member;
    expect(moved).toMatchObject({ displayName: "Ben Tabi", position: 1, penalty: 0, enabled: false });
    expect(codeOf(await fail(c.updateQueueMember({ queueId: q, principalId: principalIds.dora })))).toBe(Code.NotFound);

    await c.removeQueueMember({ queueId: q, principalId: principalIds.ana });
    expect(codeOf(await fail(c.removeQueueMember({ queueId: queueIds.sales, principalId: principalIds.ana })))).toBe(Code.NotFound);
  });

  it("carry the agent's member queues with waiting counts on GetMyAgent", async () => {
    server.use(pbxHandler(PbxService.method.getMyAgent, () => ({ agent: agentFixtures.ready, queues: [...agentQueueFixtures] })));
    const res = await pbx().getMyAgent({});
    expect(res.agent?.state).toBe(AgentState.READY);
    expect(res.queues.map((q) => [q.name, q.waiting])).toEqual([
      ["Billing", 3],
      ["Support", 0],
    ]);
  });
});
