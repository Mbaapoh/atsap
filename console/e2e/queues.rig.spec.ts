import type { APIRequestContext } from "@playwright/test";
import { expect, test } from "./support/test";
import { startCarrier } from "./support/carrier";
import {
  FIXTURE_PASSWORD,
  forgetContact,
  forgetUser,
  rigAvailable,
  seedContact,
  seedUser,
  signIn,
  type RigUser,
} from "./support/rig";

// pbx-queues task 2.6 against the real API (coverage.md, "Queues and agent
// state are managed in the console by role"): an administrator creates a
// queue with two members through the Queues screen and then routes a menu
// option of a call flow to it. It runs once task 2.5 lands the queue RPCs
// (until then they answer Unimplemented and the spec skips with that
// reason). The queue and the published graph are checked against the API's
// own answers (GetQueue, ListFlows).

let rig = false;
test.beforeAll(async () => {
  rig = await rigAvailable();
});
test.beforeEach(() => {
  test.skip(!rig, "the dev rig is not running (make tilt-up)");
});

let user: RigUser | undefined;
const extraUsers: string[] = [];
test.afterEach(() => {
  user?.cleanup();
  user = undefined;
  for (const email of extraUsers.splice(0)) forgetUser(email);
});

async function apiToken(
  request: APIRequestContext,
  email: string,
  password = FIXTURE_PASSWORD,
) {
  const res = await request.post("/atsapbx.v1.AuthService/SignIn", {
    data: { email, password },
  });
  expect(res.status()).toBe(200);
  return (
    (await res.json()) as { access: { token: string; principalId: string } }
  ).access;
}

test("queues: an administrator creates a queue and publishes a flow option to it", async ({
  page,
  request,
}) => {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const admin = await apiToken(request, user.email);
  const auth = { Authorization: `Bearer ${admin.token}` };
  const call = (service: string, name: string, data: object) =>
    request.post(`/atsapbx.v1.${service}/${name}`, {
      data: { tenantId, ...data },
      headers: auth,
    });

  // The queue RPCs exist only from task 2.5: skip with the reason, rather
  // than fail, while they answer Unimplemented.
  const probe = await call("PbxService", "ListQueues", {});
  const unimplemented =
    probe.status() === 501 ||
    ((await probe.json().catch(() => ({}))) as { code?: string }).code ===
      "unimplemented";
  test.skip(unimplemented, "the queue RPCs are not implemented yet (task 2.5)");
  expect(probe.status()).toBe(200);

  // Two people who each own an extension, and a flow with a menu.
  const agentEmail = `console-e2e-queue-${Date.now()}@example.test`;
  const provisioned = await call("IdentityService", "ProvisionPrincipal", {
    email: agentEmail,
    displayName: "Rig Agent",
    role: "AGENT",
    password: "agent passphrase 1",
  });
  expect(provisioned.status()).toBe(200);
  extraUsers.push(agentEmail);
  const agentPrincipal = (
    (await provisioned.json()) as {
      principal: { principalId?: string; id?: string };
    }
  ).principal;
  const agentPrincipalId = (agentPrincipal.principalId ?? agentPrincipal.id)!;
  const stamp = String(Date.now()).slice(-4);
  const own = async (number: string, principalId: string) => {
    const created = await call("PbxService", "CreateExtension", {
      number,
      displayName: `Rig ${number}`,
      deviceType: "DEVICE_TYPE_SIP",
    });
    expect(created.status()).toBe(200);
    const extensionId = (
      (await created.json()) as { extension: { extensionId: string } }
    ).extension.extensionId;
    expect(
      (
        await call("PbxService", "AssignExtension", {
          extensionId,
          principalId,
        })
      ).status(),
    ).toBe(200);
    return extensionId;
  };
  const adminExt = await own(`75${stamp}`, admin.principalId);
  await own(`76${stamp}`, agentPrincipalId);
  const graph = {
    entry: "main",
    nodes: {
      main: {
        menu: {
          prompt: "sound:demo-congrats",
          timeoutSeconds: 7,
          retries: 2,
          options: { "1": "a" },
          noInput: "a",
          invalid: "a",
        },
      },
      a: { goto: { destination: { kind: "extension", ref: adminExt } } },
    },
  };
  const flow = await call("PbxService", "CreateFlow", {
    number: `44${stamp}`,
    name: "Queue menu",
    graph,
  });
  expect(flow.status()).toBe(200);

  await signIn(page, user.email);
  await page.goto("/queues");
  const add = page.getByRole("button", { name: "Add queue" });
  await expect(add).toBeEnabled();
  await add.click();
  const dialog = page.getByRole("dialog", { name: "Add a queue" });
  await dialog.getByLabel("Name", { exact: true }).fill(`Rig queue ${stamp}`);
  await dialog
    .getByRole("group", { name: "Overflow destination" })
    .getByLabel("Type")
    .selectOption("hangup");
  await dialog.getByRole("button", { name: "Create queue" }).click();
  await expect(dialog).toBeHidden();

  const row = page
    .getByRole("table", { name: "Queues of this tenant" })
    .getByRole("row", { name: new RegExp(`Rig queue ${stamp}`) });
  await row
    .getByRole("button", { name: `Members of Rig queue ${stamp}` })
    .click();
  const members = page.getByRole("dialog");
  const form = members.getByRole("form", { name: "Add or change a member" });
  await form.getByLabel("Person").selectOption({ label: "Rig Agent" });
  await form.getByRole("button", { name: "Add member" }).click();
  await expect(members.getByRole("row", { name: /Rig Agent/ })).toBeVisible();
  const owner = (
    (await (await call("PbxService", "ListQueues", {})).json()) as {
      queues: { queueId: string; settings: { name: string } }[];
    }
  ).queues.find((q) => q.settings.name === `Rig queue ${stamp}`)!;
  const adminOption = form
    .getByLabel("Person")
    .locator("option")
    .filter({ hasNotText: /Rig Agent|Choose/ })
    .first();
  await form
    .getByLabel("Person")
    .selectOption({ label: (await adminOption.textContent())! });
  await form.getByRole("button", { name: "Add member" }).click();
  await expect(members.getByRole("row")).toHaveCount(3);
  await members.getByRole("button", { name: "Close" }).click();
  const read = (await (
    await call("PbxService", "GetQueue", { queueId: owner.queueId })
  ).json()) as { members: { principalId: string }[] };
  expect(read.members.map((m) => m.principalId).toSorted()).toEqual(
    [admin.principalId, agentPrincipalId].toSorted(),
  );

  // The flow's option 1 now enters the queue with a priority.
  await page.goto("/flows");
  const publish = page
    .getByRole("table", { name: "Call flows of this tenant" })
    .getByRole("row", { name: /Queue menu/ })
    .getByRole("button", { name: "Publish…" });
  await expect(publish).toBeEnabled();
  await publish.click();
  const flowDialog = page.getByRole("dialog", { name: "Publish Queue menu" });
  const option = flowDialog.getByRole("group", {
    name: "Option 1",
    exact: true,
  });
  await option.getByLabel("Then").selectOption("queue");
  await option
    .getByLabel("Queue")
    .selectOption({ label: `Rig queue ${stamp}` });
  await option.getByLabel("Priority").fill("2");
  await flowDialog.getByRole("button", { name: "Publish version" }).click();
  await expect(flowDialog).toBeHidden();
  const flows = (await (await call("PbxService", "ListFlows", {})).json()) as {
    flows: {
      name: string;
      activeVersion: number;
      graph: {
        nodes: Record<
          string,
          { goto?: { destination: { kind: string; ref: string } } }
        >;
      };
    }[];
  };
  const published = flows.flows.find((f) => f.name === "Queue menu")!;
  expect(published.activeVersion).toBe(2);
  const to = Object.values(published.graph.nodes).find(
    (n) => n.goto?.destination.kind === "queue",
  );
  expect(JSON.parse(to!.goto!.destination.ref)).toEqual({
    queue_id: owner.queueId,
    priority: 2,
  });
});

// pbx-queues task 2.7, "An object used by a flow cannot be deleted
// silently": the real API refuses the delete, names the flow, and the
// dialog stays open.
test("queues: deleting a queue a flow uses is refused", async ({
  page,
  request,
}) => {
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const admin = await apiToken(request, user.email);
  const auth = { Authorization: `Bearer ${admin.token}` };
  const call = (service: string, name: string, data: object) =>
    request.post(`/atsapbx.v1.${service}/${name}`, {
      data: { tenantId, ...data },
      headers: auth,
    });
  const stamp = String(Date.now()).slice(-4);
  const name = `Used queue ${stamp}`;

  const created = await call("PbxService", "CreateQueue", {
    settings: {
      name,
      strategy: "QUEUE_STRATEGY_LONGEST_IDLE",
      ringSeconds: 15,
      retrySeconds: 5,
      autopauseAfterMissed: 2,
      wrapupSeconds: 15,
      maxWaitSeconds: 600,
      maxWaiting: 50,
      joinWhen: "QUEUE_JOIN_WHEN_STAFFED",
      leaveWhen: "QUEUE_LEAVE_WHEN_UNSTAFFED",
      leaveGraceSeconds: 30,
      overflowDestination: { kind: "hangup" },
      announceMode: "QUEUE_ANNOUNCE_MODE_BOTH",
      announceFirstSeconds: 15,
      announceEverySeconds: 60,
      slThresholdSeconds: 20,
      shortAbandonSeconds: 5,
      enabled: true,
    },
  });
  expect(created.status()).toBe(200);
  const queueId = ((await created.json()) as { queue: { queueId: string } })
    .queue.queueId;
  const graph = {
    entry: "main",
    nodes: {
      main: {
        goto: {
          destination: {
            kind: "queue",
            ref: JSON.stringify({ queue_id: queueId, priority: 1 }),
          },
        },
      },
    },
  };
  const flowName = `Uses queue ${stamp}`;
  expect(
    (
      await call("PbxService", "CreateFlow", {
        number: `45${stamp}`,
        name: flowName,
        graph,
      })
    ).status(),
  ).toBe(200);
  expect(
    (
      await call("PbxService", "PublishFlow", {
        flowId: await flowIdOf(call, flowName),
        graph,
      })
    ).status(),
  ).toBe(200);

  await signIn(page, user.email);
  await page.goto("/queues");
  const row = page
    .getByRole("table", { name: "Queues of this tenant" })
    .getByRole("row", { name: new RegExp(name) });
  await row.getByRole("button", { name: `Delete ${name}` }).click();
  const dialog = page.getByRole("dialog", { name: `Delete queue ${name}?` });
  await dialog.getByRole("button", { name: "Delete queue" }).click();
  await expect(dialog.getByRole("alert")).toContainText(`Used by: ${flowName}`);
  await expect(dialog).toBeVisible();
  const still = await call("PbxService", "GetQueue", { queueId });
  expect(still.status()).toBe(200);
});

async function flowIdOf(
  call: (
    s: string,
    n: string,
    d: object,
  ) => Promise<{ json(): Promise<unknown> }>,
  name: string,
): Promise<string> {
  const list = (await (await call("PbxService", "ListFlows", {})).json()) as {
    flows: { flowId: string; name: string }[];
  };
  return list.flows.find((f) => f.name === name)!.flowId;
}

// pbx-queues tasks 5.2 and 5.3 (coverage.md, "Queue status is readable by
// permitted roles"; slice-5 gate): the status panel against the real
// GetQueueLive. A fresh tenant's queue first shows no one waiting, in
// agreement with the API's own snapshot. Then a real carrier call (a
// throwaway container on the engine network, support/carrier.ts) goes
// through a published flow into the queue, whose only agent is logged in
// but Not ready, so the caller waits: the panel shows one waiting, the
// caller in the details, and the agent's state. Nothing binds the host's
// SIP ports; the call, the container and the fixtures are removed after.
test("queues: status panel shows a waiting caller on the rig", async ({
  page,
  request,
}) => {
  test.setTimeout(120_000);
  user = seedUser(["Acme"]);
  const tenantId = user.tenants[0]!.id;
  const admin = await apiToken(request, user.email);
  const auth = { Authorization: `Bearer ${admin.token}` };
  const call = (service: string, name: string, data: object) =>
    request.post(`/atsapbx.v1.${service}/${name}`, {
      data: { tenantId, ...data },
      headers: auth,
    });

  const probe = await call("PbxService", "GetQueueLive", {});
  const unimplemented =
    probe.status() === 501 ||
    ((await probe.json().catch(() => ({}))) as { code?: string }).code ===
      "unimplemented";
  test.skip(unimplemented, "GetQueueLive is not implemented yet (task 5.1)");
  expect(probe.status()).toBe(200);

  const stamp = String(Date.now()).slice(-4);
  const name = `Status queue ${stamp}`;
  const created = await call("PbxService", "CreateQueue", {
    settings: {
      name,
      strategy: "QUEUE_STRATEGY_LONGEST_IDLE",
      ringSeconds: 15,
      retrySeconds: 5,
      autopauseAfterMissed: 2,
      wrapupSeconds: 15,
      // ALWAYS/NEVER: the caller joins and stays although no agent is ready.
      maxWaitSeconds: 600,
      maxWaiting: 50,
      joinWhen: "QUEUE_JOIN_WHEN_ALWAYS",
      leaveWhen: "QUEUE_LEAVE_WHEN_NEVER",
      leaveGraceSeconds: 30,
      overflowDestination: { kind: "hangup" },
      announceMode: "QUEUE_ANNOUNCE_MODE_BOTH",
      announceFirstSeconds: 15,
      announceEverySeconds: 60,
      slThresholdSeconds: 20,
      shortAbandonSeconds: 5,
      enabled: true,
    },
  });
  expect(created.status()).toBe(200);
  const queueId = ((await created.json()) as { queue: { queueId: string } })
    .queue.queueId;

  // The administrator is the queue's agent: logged in at an extension the
  // engine sees as registered, then Not ready (Lunch), so no offer is made.
  const ext = await call("PbxService", "CreateExtension", {
    number: `77${stamp}`,
    displayName: `Rig 77${stamp}`,
    deviceType: "DEVICE_TYPE_SIP",
  });
  expect(ext.status()).toBe(200);
  const extensionId = (
    (await ext.json()) as { extension: { extensionId: string } }
  ).extension.extensionId;
  expect(
    (
      await call("PbxService", "AssignExtension", {
        extensionId,
        principalId: admin.principalId,
      })
    ).status(),
  ).toBe(200);
  seedContact(extensionId);
  expect(
    (
      await call("PbxService", "AddQueueMember", {
        queueId,
        principalId: admin.principalId,
        position: 1,
        enabled: true,
      })
    ).status(),
  ).toBe(200);
  expect(
    (
      await call("PbxService", "UpsertReasonCode", {
        code: "LUNCH",
        label: "Lunch",
      })
    ).status(),
  ).toBe(200);
  expect(
    (await call("PbxService", "LoginAgent", { extensionId })).status(),
  ).toBe(200);
  const paused = await call("PbxService", "SetAgentState", {
    state: "AGENT_STATE_NOT_READY",
    reasonCode: "LUNCH",
  });
  expect(paused.status()).toBe(200);
  expect(
    ((await paused.json()) as { agent: { state: string } }).agent.state,
  ).toBe("AGENT_STATE_NOT_READY");

  await signIn(page, user.email);
  await page.goto("/queues");
  const panel = page.getByRole("region", { name: "Queue status" });
  await expect(panel.getByText(/^Updated \d+ (s|min) ago$/)).toBeVisible();
  const row = panel
    .getByRole("table", { name: "Status by queue" })
    .getByRole("row", { name: new RegExp(name) });
  await expect(row).toBeVisible();

  type Snapshot = {
    name: string;
    waiting?: number;
    entries?: { position: number; callerNumber?: string }[];
  };
  const live = async () =>
    (
      (await (await call("PbxService", "GetQueueLive", {})).json()) as {
        snapshots: Snapshot[];
      }
    ).snapshots.find((s) => s.name === name);
  const before = await live();
  expect(before).toBeDefined();
  // The panel shows what the API returned: nobody yet.
  expect(before!.waiting ?? 0).toBe(0);
  await expect(row.getByRole("cell").nth(1)).toHaveText("0");

  // A carrier call to the flow's number enters the queue and waits.
  const carrierNumber = `+4420757${String(Date.now()).slice(-5)}`;
  const carrier = startCarrier();
  const undo: (() => Promise<unknown> | void)[] = [];
  try {
    const trunk = await call("PbxService", "CreateTrunk", {
      name: "Rig carrier",
      host: "sip.console-carrier.invalid",
      port: 5060,
      channelLimit: 4,
      inboundAddresses: [carrier.addr],
    });
    expect(trunk.status()).toBe(200);
    const trunkId = ((await trunk.json()) as { trunk: { trunkId: string } })
      .trunk.trunkId;
    // Undone last first: the flow before the queue it uses, the queue before
    // the trunk; the agent logs out before its extension goes.
    undo.push(
      () => call("PbxService", "DeleteExtension", { extensionId }),
      () => forgetContact(extensionId),
      () => call("PbxService", "LogoutAgent", {}),
    );
    undo.push(
      () => call("PbxService", "DeleteTrunk", { trunkId }),
      () => call("PbxService", "DeleteQueue", { queueId }),
    );
    const graph = {
      entry: "q",
      nodes: {
        q: {
          goto: {
            destination: {
              kind: "queue",
              ref: JSON.stringify({ queue_id: queueId, priority: 1 }),
            },
          },
        },
      },
    };
    const flowName = `To status queue ${stamp}`;
    expect(
      (
        await call("PbxService", "CreateFlow", {
          number: carrierNumber,
          name: flowName,
          graph,
        })
      ).status(),
    ).toBe(200);
    const flowId = await flowIdOf(call, flowName);
    undo.push(() => call("PbxService", "DeleteFlow", { flowId }));
    expect(
      (await call("PbxService", "PublishFlow", { flowId, graph })).status(),
    ).toBe(200);
    carrier.call(carrierNumber, 90);
    await expect
      .poll(async () => (await live())?.waiting ?? 0, {
        timeout: 20_000,
        message: "the caller waits in the queue",
      })
      .toBe(1);
    expect(carrier.log(), "the engine answered the carrier's call").toContain(
      "SIP/2.0 200 OK",
    );
    const snap = (await live())!;

    // The panel (re-read every 5 s) shows the one waiting caller and the agent.
    await expect(row.getByRole("cell").nth(1)).toHaveText("1", {
      timeout: 15_000,
    });
    await panel.getByLabel("Show details for").selectOption({ label: name });
    await expect(panel.getByRole("status")).toContainText(`${name}: 1 waiting`);
    await expect(panel.getByRole("status")).toContainText("1 not ready");
    const callers = panel.getByRole("table", {
      name: `Waiting callers in ${name}`,
    });
    await expect(callers.getByRole("row")).toHaveCount(
      (snap.entries ?? []).length + 1,
    );
    expect(snap.entries ?? []).toHaveLength(1);
    const agents = panel.getByRole("table", { name: `Agents in ${name}` });
    await expect(
      agents.getByRole("row", { name: /Not ready: Lunch/ }),
    ).toBeVisible();
    await expect(panel).not.toContainText(
      /PJSIP\/|e_[0-9a-f]{32}|t_[0-9a-f]{32}/,
    );

    // The hung-up caller leaves the queue.
    carrier.stop(carrierNumber);
    await expect
      .poll(async () => (await live())?.waiting ?? 0, {
        timeout: 20_000,
        message: "the hung-up caller leaves the queue",
      })
      .toBe(0);
  } finally {
    // End the call first, then clean up through the API, so each row's
    // engine projection goes too.
    carrier.stop(carrierNumber);
    for (const step of undo.toReversed()) {
      try {
        await step();
      } catch {
        // best effort; the tenant's cleanup removes what is left
      }
    }
  }
});
