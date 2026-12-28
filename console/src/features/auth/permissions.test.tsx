import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it } from "vitest";
import { createApiClients } from "../../api/clients";
import { createApiTransport } from "../../api/transport";
import { signedIn, tenantA, tenantB, TEST_BASE } from "../../test/session";
import { SessionContext, SessionController } from "./adapter";
import { permissionsFor, roleLabel, ROLE_CATALOGUE, usePermissions } from "./permissions";
import { SessionStore, type SessionState } from "./session";

// console-admin-screens task 1.1: what each role is shown.

describe("permissionsFor", () => {
  it.each([
    [["AGENT"], false, false, []],
    [["SUPERVISOR"], false, false, []],
    [["TENANT_ADMIN"], true, false, ["AGENT", "SUPERVISOR", "TENANT_ADMIN"]],
    [["PLATFORM_ADMIN"], true, true, ["AGENT", "SUPERVISOR", "TENANT_ADMIN", "PLATFORM_ADMIN"]],
    [["AGENT", "TENANT_ADMIN"], true, false, ["AGENT", "SUPERVISOR", "TENANT_ADMIN"]],
    [[], false, false, []],
    [["SOMETHING_NEW"], false, false, []],
  ])("%j: administer %s, platform %s, may grant %j", (roles, administer, platform, grantable) => {
    const p = permissionsFor(roles);
    expect(p.canAdminister).toBe(administer);
    expect(p.isPlatformAdmin).toBe(platform);
    expect(p.grantableRoles.map((r) => r.role)).toEqual(grantable);
  });

  it.each([
    [["AGENT"], false],
    [[], false],
    [["SOMETHING_NEW"], false],
    [["SUPERVISOR"], true],
    [["TENANT_ADMIN"], true],
    [["PLATFORM_ADMIN"], true],
    [["AGENT", "SUPERVISOR"], true],
  ])("%j: sees the tenant's calls %s (words only)", (roles, sees) => {
    expect(permissionsFor(roles).seesTenantCalls).toBe(sees);
  });

  // pbx.queue.read: administrators and supervisors read queues (pbx-queues 2.6).
  it.each([
    [["AGENT"], false],
    [[], false],
    [["SUPERVISOR"], true],
    [["TENANT_ADMIN"], true],
    [["PLATFORM_ADMIN"], true],
  ])("%j: reads queues %s", (roles, reads) => {
    expect(permissionsFor(roles).readsQueues).toBe(reads);
  });

  // principal.read (Users): administrators and supervisors; extension.read,
  // trunk.read and route.read: administrators only (pbx-queues 6.2).
  it.each([
    [["AGENT"], false, false],
    [[], false, false],
    [["SUPERVISOR"], true, false],
    [["TENANT_ADMIN"], true, true],
    [["PLATFORM_ADMIN"], true, true],
  ])("%j: reads people %s, reads telephony configuration %s", (roles, people, config) => {
    expect(permissionsFor(roles).readsPeople).toBe(people);
    expect(permissionsFor(roles).readsTelephonyConfig).toBe(config);
  });

  // pbx.self.voicemail: agents and supervisors (and the administrator's
  // wildcard); pbx.voicemail.read_any and write: administrators only
  // (pbx-voicemail design D9).
  it.each([
    [["AGENT"], true, false],
    [[], false, false],
    [["SUPERVISOR"], true, false],
    [["TENANT_ADMIN"], true, true],
    [["PLATFORM_ADMIN"], true, true],
  ])("%j: own voicemail %s, administers voicemail %s", (roles, self, any) => {
    expect(permissionsFor(roles).selfVoicemail).toBe(self);
    expect(permissionsFor(roles).administersVoicemail).toBe(any);
  });

  it("offers the platform-administrator role only to a platform administrator", () => {
    expect(permissionsFor(["TENANT_ADMIN"]).grantableRoles.some((r) => r.scope === "system")).toBe(false);
    expect(permissionsFor(["PLATFORM_ADMIN"]).grantableRoles.find((r) => r.role === "PLATFORM_ADMIN")?.scope).toBe("system");
  });
});

describe("roleLabel", () => {
  it("names every catalogued role in words", () => {
    for (const r of ROLE_CATALOGUE) expect(roleLabel(r.role)).not.toBe(r.role);
  });

  it("shows an unknown role by its server name, never hides or renames it", () => {
    expect(roleLabel("BILLING_CLERK")).toBe("BILLING_CLERK");
  });
});

describe("usePermissions", () => {
  function wrapperFor(state: SessionState) {
    const store = new SessionStore(state);
    const controller = new SessionController(createApiClients(createApiTransport({ baseUrl: TEST_BASE })).auth, store);
    return ({ children }: { children: ReactNode }) => <SessionContext.Provider value={controller}>{children}</SessionContext.Provider>;
  }

  it("reads the current membership, not every membership", () => {
    const state = signedIn({ memberships: [{ ...tenantA, roles: ["AGENT"] }, { ...tenantB, roles: ["TENANT_ADMIN"] }] });
    const { result } = renderHook(() => usePermissions(), { wrapper: wrapperFor(state) });
    expect(result.current.canAdminister).toBe(false);
    expect(result.current.roles).toEqual(["AGENT"]);
  });

  it("an administrator of the current tenant administers it", () => {
    const { result } = renderHook(() => usePermissions(), { wrapper: wrapperFor(signedIn()) });
    expect(result.current.canAdminister).toBe(true);
  });
});

// console-admin-screens design risk "the hard-coded role catalogue drifts
// from identity's table": the console's catalogue must name exactly the
// roles the server's permission table defines, so adding or renaming one
// on either side fails here.
describe("role catalogue against the server's permission table", () => {
  it("names exactly the roles identity defines", () => {
    const source = readFileSync(resolve(process.cwd(), "../api/internal/identity/application/service.go"), "utf8");
    const table = /var DefaultPermissions = map\[string\]\[\]string\{([\s\S]*?)\n\}/.exec(source)?.[1];
    expect(table, "DefaultPermissions not found in identity's service.go").toBeDefined();
    const serverRoles = [...table!.matchAll(/^\s*"([A-Z_]+)":/gm)].map((m) => m[1] ?? "").toSorted();
    expect(serverRoles.length).toBeGreaterThan(0);
    expect(ROLE_CATALOGUE.map((r) => r.role).toSorted()).toEqual(serverRoles);
  });
});
