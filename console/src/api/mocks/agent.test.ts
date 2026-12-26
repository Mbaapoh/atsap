import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";
import { server } from "../../test/msw";
import { createApiClients } from "../clients";
import { AgentLoginState, AgentState, PbxService } from "../gen/atsapbx/v1/pbx_pb";
import { createApiTransport } from "../transport";
import { agentFixtures, pbxHandler, pbxUrl } from "./agent";

// The agent mocks answer the generated client exactly as the 1.2c contract
// says, so the Agent page can be built on them before task 1.5.
const pbx = () => createApiClients(createApiTransport({ baseUrl: "http://localhost:3000" })).pbx;

const codeOf = (err: unknown) => (err instanceof ConnectError ? err.code : undefined);

describe("agent contract mocks", () => {
  it("derive procedure URLs from the generated descriptor", () => {
    expect(pbxUrl("loginAgent")).toBe("http://localhost:3000/atsapbx.v1.PbxService/LoginAgent");
  });

  it("walk an agent through login, not ready, ready, wrap-up and logout", async () => {
    const c = pbx();
    expect((await c.getMyAgent({})).agent?.state).toBe(AgentState.LOGGED_OUT);
    const ready = (await c.loginAgent({})).agent;
    expect(ready?.state).toBe(AgentState.READY);
    expect(ready?.extensionNumber).toBe("1001");
    const lunch = (await c.setAgentState({ state: AgentState.NOT_READY, reasonCode: "LUNCH", expectedVersion: 2n })).agent;
    expect(lunch?.state).toBe(AgentState.NOT_READY);
    expect(lunch?.reasonLabel).toBe("Lunch");
    expect((await c.setAgentState({ state: AgentState.READY })).agent?.state).toBe(AgentState.READY);
    expect((await c.finishWrapUp({})).agent?.state).toBe(AgentState.READY);
    expect((await c.logoutAgent({})).agent?.state).toBe(AgentState.LOGGED_OUT);
  });

  it("refuse a reason that is not selectable and an unspecified state", async () => {
    const c = pbx();
    const sys = await c.setAgentState({ state: AgentState.NOT_READY, reasonCode: "missed" }).catch((e: unknown) => e);
    expect(codeOf(sys)).toBe(Code.InvalidArgument);
    expect((sys as ConnectError).rawMessage).toBe("Choose a reason from the list");
    expect(codeOf(await c.setAgentState({}).catch((e: unknown) => e))).toBe(Code.InvalidArgument);
  });

  it("list, upsert and disable reason codes", async () => {
    const c = pbx();
    expect((await c.listReasonCodes({})).reasonCodes.map((r) => r.code)).toEqual(["ADMIN", "BREAK", "LUNCH", "MEETING", "TRAINING"]);
    const all = (await c.listReasonCodes({ includeSystem: true })).reasonCodes;
    expect(all.filter((r) => r.system).map((r) => r.code)).toEqual(["login", "missed", "offline"]);
    const saved = (await c.upsertReasonCode({ code: "COACHING", label: "Coaching", phoneDigits: "6", alertAfterMinutes: 30 })).reasonCode;
    expect(saved).toMatchObject({ code: "COACHING", label: "Coaching", phoneDigits: "6", alertAfterMinutes: 30, enabled: true });
    expect((await c.disableReasonCode({ code: "LUNCH" })).reasonCode).toMatchObject({ code: "LUNCH", enabled: false });
    expect(codeOf(await c.disableReasonCode({ code: "NOPE" }).catch((e: unknown) => e))).toBe(Code.NotFound);
  });

  it("save agent settings and refuse an unspecified login state", async () => {
    const c = pbx();
    expect((await c.getAgentSettings({})).settings).toMatchObject({ loginState: AgentLoginState.READY, offlineGraceSeconds: 60 });
    const s = (await c.updateAgentSettings({ loginState: AgentLoginState.NOT_READY, offlineGraceSeconds: 90 })).settings;
    expect(s).toMatchObject({ loginState: AgentLoginState.NOT_READY, offlineGraceSeconds: 90 });
    expect(codeOf(await c.updateAgentSettings({ offlineGraceSeconds: 90 }).catch((e: unknown) => e))).toBe(Code.InvalidArgument);
  });

  it("let a test override one answer with a typed handler", async () => {
    server.use(pbxHandler(PbxService.method.getMyAgent, () => ({ agent: agentFixtures.busyPendingNotReady })));
    const a = (await pbx().getMyAgent({})).agent;
    expect(a?.state).toBe(AgentState.BUSY);
    expect(a?.pendingState).toBe(AgentState.NOT_READY);
    expect(a?.version).toBe(4n);
    server.use(pbxHandler(PbxService.method.getMyAgent, () => ({ agent: agentFixtures.wrapUp })));
    expect((await pbx().getMyAgent({})).agent?.wrapupUntil).toBeDefined();
  });
});
