import { useSession } from "./adapter";

// The Phase A role catalogue (console-admin-screens design D1). There is
// no role-listing RPC: these are the roles identity's DefaultPermissions
// defines. A role the console does not know is shown by its server name,
// never hidden or renamed.

export interface RoleInfo {
  role: string;
  label: string;
  // scope is where a grant of the role applies: "tenant", or "system"
  // for the installation-wide platform administrator.
  scope: "tenant" | "system";
  description: string;
}

export const PLATFORM_ADMIN = "PLATFORM_ADMIN";
export const TENANT_ADMIN = "TENANT_ADMIN";

export const ROLE_CATALOGUE: readonly RoleInfo[] = [
  { role: "AGENT", label: "Agent", scope: "tenant", description: "Reads this tenant's calls." },
  { role: "SUPERVISOR", label: "Supervisor", scope: "tenant", description: "Reads calls and people, and can end calls." },
  { role: TENANT_ADMIN, label: "Tenant administrator", scope: "tenant", description: "Administers everything in this tenant." },
  { role: PLATFORM_ADMIN, label: "Platform administrator", scope: "system", description: "Administers the whole installation, including its licence." },
];

// roleLabel names a role in words; an unknown role shows as given.
export function roleLabel(role: string): string {
  return ROLE_CATALOGUE.find((r) => r.role === role)?.label ?? role;
}

export interface Permissions {
  // roles are the current membership's roles, as the session holds them.
  roles: string[];
  // canAdminister: show the controls that change this tenant's
  // configuration and people.
  canAdminister: boolean;
  // isPlatformAdmin: show installation-wide controls (licence) and offer
  // the platform-administrator role.
  isPlatformAdmin: boolean;
  // seesTenantCalls mirrors identity's SeesTenantCalls (administrators
  // and supervisors). Words only: the server decides which calls return.
  seesTenantCalls: boolean;
  // readsQueues mirrors pbx.queue.read: administrators and supervisors.
  readsQueues: boolean;
  // readsPeople mirrors principal.read (the Users screen): administrators
  // and supervisors.
  readsPeople: boolean;
  // readsTelephonyConfig mirrors extension.read, trunk.read and route.read
  // (Extensions, Trunks & routes): only the administrator's wildcard holds
  // them.
  readsTelephonyConfig: boolean;
  // selfVoicemail mirrors pbx.self.voicemail (an owned extension's
  // mailbox): agents, supervisors and the administrator's wildcard.
  selfVoicemail: boolean;
  // administersVoicemail mirrors pbx.voicemail.read_any and write: every
  // mailbox, the PIN reset and the tenant's voicemail settings.
  administersVoicemail: boolean;
  // grantableRoles are the roles this person may be offered to grant.
  grantableRoles: readonly RoleInfo[];
}

// permissionsFor decides what to show for a set of roles. Showing is not
// allowing: the server checks every request (console brief §6 rule 6).
export function permissionsFor(roles: readonly string[]): Permissions {
  const isPlatformAdmin = roles.includes(PLATFORM_ADMIN);
  const canAdminister = isPlatformAdmin || roles.includes(TENANT_ADMIN);
  return {
    roles: [...roles],
    seesTenantCalls: canAdminister || roles.includes("SUPERVISOR"),
    readsQueues: canAdminister || roles.includes("SUPERVISOR"),
    readsPeople: canAdminister || roles.includes("SUPERVISOR"),
    readsTelephonyConfig: canAdminister,
    selfVoicemail: canAdminister || roles.includes("AGENT") || roles.includes("SUPERVISOR"),
    administersVoicemail: canAdminister,
    canAdminister,
    isPlatformAdmin,
    grantableRoles: canAdminister ? ROLE_CATALOGUE.filter((r) => r.scope === "tenant" || isPlatformAdmin) : [],
  };
}

// usePermissions reads the session's current membership; it makes no
// API call.
export function usePermissions(): Permissions {
  const session = useSession();
  const current = session.memberships.find((m) => m.tenantId === session.access?.tenantId);
  return permissionsFor(current?.roles ?? []);
}
