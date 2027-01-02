import { expect, type Page } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { readFileSync } from "node:fs";

// The dev rig (make tilt-up): Postgres in deploy-postgres-1, the API on
// :8080 behind the console's dev proxy, Mailpit on :8025. Fixtures are
// written straight to the database as the UAT scripts do, then exercised
// only through the console and its public API.

// FIXTURE_PASSWORD and its Argon2id hash are the repository's synthetic
// operator credential (D-39), shared with the pbx e2e suite and the UAT
// scripts.
export const FIXTURE_PASSWORD = "e2e-fixture-operator-password";
const FIXTURE_HASH = "$argon2id$v=19$m=19456,t=2,p=1$S2sQSViP/Ztyosl6nREwLg$b1iihB2OK3aZuaArz3DaXKooCO/+VrnoaU2/XFzVhGc";

const MAILPIT = "http://localhost:8025";

function psql(sql: string): string {
  return execFileSync("docker", ["exec", "-i", "deploy-postgres-1", "psql", "-q", "-At", "-v", "ON_ERROR_STOP=1", "-U", "asterisk", "-d", "atsapbx"], {
    input: sql,
    encoding: "utf8",
  });
}

// rigAvailable reports whether the rig is up. A spec skips with a reason
// when it is not — unless ATSAPBX_RIG_REQUIRED=1 (set by the make targets
// that run these tiers), where a missing rig is a failure, never a pass.
export async function rigAvailable(): Promise<boolean> {
  let up = false;
  try {
    psql("SELECT 1;");
    up = (await fetch("http://localhost:8080/healthz")).ok;
  } catch {
    up = false;
  }
  if (!up && process.env.ATSAPBX_RIG_REQUIRED === "1") {
    throw new Error("the dev rig is not running (make tilt-up), and this tier requires it");
  }
  return up;
}

export interface RigUser {
  email: string;
  tenants: { id: string; name: string }[];
  cleanup: () => void;
}

export interface SeedOptions {
  // platformAdmin makes the membership in the first Tenant a platform
  // administrator with installation-wide (system) scope, as
  // `atsap-api bootstrap` creates one.
  platformAdmin?: boolean;
}

// seedUser creates one person with a password and an administrator
// membership in each of tenantNames' new Tenants.
export function seedUser(tenantNames: string[], options: SeedOptions = {}): RigUser {
  const tag = randomUUID().slice(0, 8);
  const email = `console-e2e-${tag}@example.test`;
  const tenants = tenantNames.map((n) => ({ id: randomUUID(), name: `${n} ${tag}` }));
  const memberships = tenants
    .map((t, i) => {
      const [role, scope] = options.platformAdmin && i === 0 ? ["PLATFORM_ADMIN", "system"] : ["TENANT_ADMIN", "tenant"];
      return `
BEGIN;
SELECT set_config('app.tenant_id', '${t.id}', true);
WITH p AS (
  INSERT INTO principals (id, tenant_id, user_id, role, status)
  VALUES (gen_random_uuid(), '${t.id}', (SELECT id FROM users WHERE email = '${email}'), '${role}', 'ACTIVE')
  RETURNING id
)
INSERT INTO role_bindings (principal_id, tenant_id, role, scope) SELECT id, '${t.id}', '${role}', '${scope}' FROM p;
COMMIT;`;
    })
    .join("\n");
  psql(`
${tenants.map((t) => `INSERT INTO tenants (id, name, status, residency_zone) VALUES ('${t.id}', '${t.name}', 'ACTIVE', 'EU');`).join("\n")}
WITH u AS (INSERT INTO users (email, display_name) VALUES ('${email}', 'Console e2e') RETURNING id)
INSERT INTO user_credentials (user_id, kind, secret) SELECT id, 'password', '${FIXTURE_HASH}' FROM u;
${memberships}
`);
  const ids = tenants.map((t) => `'${t.id}'`).join(",");
  // Throttle keys are digests (D-66), so a spec's own counters are found
  // by when they changed: deliberate failures (wrong password, used
  // link) must not lock out the next run from the same address.
  const startedAt = psql("SELECT now();").trim();
  return {
    email,
    tenants,
    cleanup: () =>
      psql(`
DELETE FROM audit_logs WHERE tenant_id IN (${ids});
DELETE FROM outbox WHERE tenant_id IN (${ids});
DELETE FROM auth_events WHERE user_id = (SELECT id FROM users WHERE email = '${email}');
DELETE FROM placed_call_legs WHERE tenant_id IN (${ids});
DELETE FROM calls WHERE tenant_id IN (${ids});
DELETE FROM extensions WHERE tenant_id IN (${ids});
DELETE FROM inbound_numbers WHERE tenant_id IN (${ids});
DELETE FROM emergency_numbers WHERE tenant_id IN (${ids});
DELETE FROM emergency_settings WHERE tenant_id IN (${ids});
DELETE FROM principals WHERE tenant_id IN (${ids});
DELETE FROM users WHERE email = '${email}';
DELETE FROM tenants WHERE id IN (${ids});
DELETE FROM login_throttle WHERE updated_at >= '${startedAt}';
`),
  };
}

// seedTrial makes tenant (seeded by seedUser) a self-signed-up trial
// administered by email's person: active, ending in endsInDays, 5
// extensions and 2 calls, outbound not approved (self-signup-google D4).
// Its cleanup must run before the owner's seedUser cleanup.
export function seedTrial(tenantId: string, email: string, endsInDays = 10): () => void {
  const digest = () => randomUUID().replaceAll("-", "").padEnd(64, "0");
  psql(`
BEGIN;
SELECT set_config('app.tenant_id', '${tenantId}', true);
INSERT INTO tenant_trials (tenant_id, state, started_at, ends_at, max_extensions, max_concurrent_calls,
  subject_digest, mailbox_digest, admin_user_id, email_domain, source_digest)
VALUES ('${tenantId}', 'TRIAL', now() - interval '4 days', now() + interval '${endsInDays} days', 5, 2,
  '${digest()}', '${digest()}', (SELECT id FROM users WHERE email = '${email}'), 'example.test', '${digest()}');
COMMIT;`);
  return () => psql(`DELETE FROM tenant_trials WHERE tenant_id = '${tenantId}';`);
}

// latestLink waits for the newest email to `to` and returns the console
// link in it (/reset#… or /invite#…).
export async function latestLink(to: string, timeoutMs = 15_000): Promise<string> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const search = await fetch(`${MAILPIT}/api/v1/search?query=${encodeURIComponent(`to:"${to}"`)}`);
    const { messages } = (await search.json()) as { messages: { ID: string }[] };
    const first = messages[0];
    if (first) {
      const msg = (await (await fetch(`${MAILPIT}/api/v1/message/${first.ID}`)).json()) as { Text: string };
      const link = /https?:\/\/\S+\/(?:reset|invite)#\S+/.exec(msg.Text)?.[0];
      if (link) return link;
    }
    await new Promise((r) => setTimeout(r, 500));
  }
  throw new Error(`no link emailed to ${to}`);
}

// appBinary is the app's executable in its container: /out/app under
// Tilt, /usr/local/bin/atsap-api in the compose image. It runs whatever
// the container runs, so the specs work on either rig.
function appBinary(): string {
  const command = execFileSync(
    "docker",
    ["inspect", "deploy-app-1", "--format", "{{range .Config.Entrypoint}}{{.}} {{end}}{{range .Config.Cmd}}{{.}} {{end}}"],
    { encoding: "utf8" },
  );
  const binary = command.trim().split(/\s+/)[0];
  if (!binary) throw new Error("deploy-app-1 has no command");
  return binary;
}

// adminResetPassword runs the operator recovery command inside the app
// container (D-66 §3) and returns the temporary, must-change password it
// prints once.
export function adminResetPassword(email: string): string {
  const out = execFileSync("docker", ["exec", "deploy-app-1", appBinary(), "admin", "reset-password", "-email", email], {
    encoding: "utf8",
    stdio: ["ignore", "pipe", "ignore"],
  });
  const temporary = out.trim().split("\n").pop()?.trim();
  if (!temporary) throw new Error("admin reset-password printed no password");
  return temporary;
}

// rigLicenceKey is the licence token the rig runs on (`make dev-licence`
// writes it to the repository's .env, which is never committed). Applying
// it again through the console leaves the rig licensed exactly as before.
export function rigLicenceKey(): string {
  const env = readFileSync(new URL("../../../.env", import.meta.url), "utf8");
  const key = /^ATSAPBX_LICENSE_TOKEN=(.+)$/m.exec(env)?.[1]?.trim();
  if (!key) throw new Error("no ATSAPBX_LICENSE_TOKEN in .env: run make dev-licence");
  return key;
}

// forgetUser removes a person a spec created through the console (their
// memberships must already be gone, e.g. with their tenant's cleanup).
export function forgetUser(email: string): void {
  psql(`
DELETE FROM principals WHERE user_id = (SELECT id FROM users WHERE email = '${email}');
DELETE FROM auth_events WHERE user_id = (SELECT id FROM users WHERE email = '${email}');
DELETE FROM users WHERE email = '${email}';
`);
}

// forgetSignedUp removes a trial tenant a sign-up spec created (by its
// company name), the person who signed up, and the sign-up throttle rows,
// so the next run on this host is not throttled (self-signup-google 1.6).
export function forgetSignedUp(company: string, email: string): void {
  const q = (v: string) => v.replaceAll("'", "''");
  psql(`
CREATE TEMP TABLE gone AS SELECT id FROM tenants WHERE name = '${q(company)}';
DELETE FROM tenant_trials WHERE tenant_id IN (SELECT id FROM gone);
DELETE FROM outbox WHERE tenant_id IN (SELECT id FROM gone);
DELETE FROM audit_logs WHERE tenant_id IN (SELECT id FROM gone);
DELETE FROM role_bindings WHERE tenant_id IN (SELECT id FROM gone);
DELETE FROM principals WHERE tenant_id IN (SELECT id FROM gone);
DELETE FROM tenants WHERE id IN (SELECT id FROM gone);
DELETE FROM users WHERE email = '${q(email)}';
DELETE FROM signup_throttle;
`);
}

// engineCredential reads the digest Asterisk holds for an endpoint id
// (ps_auths.md5_cred), so a spec can prove the engine's copy changed — or
// is gone — without ever reading a secret.
export function engineCredential(endpointId: string): string {
  return psql(`SELECT COALESCE(md5_cred, '') FROM ps_auths WHERE id = '${endpointId}';`).trim();
}

// engineContacts lists the contact URIs Asterisk holds for an endpoint id
// (ps_contacts), so a spec can prove a device registered, or that it
// unregistered and the engine forgot it. Read-only.
export function engineContacts(endpointId: string): string[] {
  return psql(`SELECT uri FROM ps_contacts WHERE endpoint = '${endpointId}' ORDER BY uri;`)
    .split("\n")
    .map((l) => l.trim())
    .filter((l) => l !== "");
}

// seedContact makes the platform observe an extension as registered: the
// engine's realtime contact row is what RegistrationStatus reads. The
// contact points nowhere, so a call to it rings until the test ends it.
export function seedContact(extensionId: string): void {
  const endpoint = `e_${extensionId.replace(/-/g, "")}`;
  psql(
    // The id is Asterisk's realtime contact key, "<aor>;@<hash>" encoded
    // as "<aor>^3B@<hash>"; without it the contact is not found for the
    // AOR and an outgoing call fails as an invalid URI.
    `INSERT INTO ps_contacts (id, endpoint, uri, expiration_time) VALUES ('${endpoint}^3B@console-e2e', '${endpoint}', 'sip:${endpoint}@127.0.0.1:5099', ${Math.floor(Date.now() / 1000) + 3600}) ON CONFLICT (id) DO UPDATE SET expiration_time = EXCLUDED.expiration_time;`,
  );
}

// seedAgentProfile creates a member's LoggedOut agent profile, as adding
// the member to a queue will from task 2.3 (EnsureAgent). Until then no
// API call makes a member an agent. Deleted with the tenant by cleanup.
export function seedAgentProfile(tenantId: string, principalId: string): void {
  psql(`INSERT INTO agents (tenant_id, principal_id) VALUES ('${tenantId}', '${principalId}') ON CONFLICT DO NOTHING;`);
}

// forgetContact removes the registration seedContact wrote.
export function forgetContact(extensionId: string): void {
  psql(`DELETE FROM ps_contacts WHERE endpoint = 'e_${extensionId.replace(/-/g, "")}';`);
}

// engineAuthFingerprint is a digest of whatever credential the engine
// holds for an endpoint (ps_auths password and md5_cred), so a spec can
// prove it unchanged, changed or gone without reading it.
export function engineAuthFingerprint(endpointId: string): string {
  return psql(`SELECT md5(COALESCE(password, '') || '|' || COALESCE(md5_cred, '')) FROM ps_auths WHERE id = '${endpointId}';`).trim();
}

// trunkEndpointId is the engine endpoint id of a trunk ("t_" + its UUID's
// hex), as pbx/domain/trunk.go derives it.
export function trunkEndpointId(trunkId: string): string {
  return `t_${trunkId.replace(/-/g, "")}`;
}

export interface SeedCall {
  direction: "INBOUND" | "OUTBOUND" | "INTERNAL";
  state: string;
  from: string;
  to: string;
  startedAt: string; // ISO instant
  answeredAt?: string;
  endedAt?: string;
  reason?: string;
}

// seedCalls writes call records for a tenant directly, as the telephony
// core would have stored them, so call history can be read through the
// real API without placing calls. seedUser's cleanup removes them.
export function seedCalls(tenantId: string, calls: SeedCall[]): void {
  const q = (v: string | undefined) => (v === undefined ? "NULL" : `'${v.replace(/'/g, "''")}'`);
  psql(`
BEGIN;
SELECT set_config('app.tenant_id', '${tenantId}', true);
${calls
  .map(
    (c) =>
      `INSERT INTO calls (tenant_id, direction, state, source_number, dest_number, started_at, answered_at, ended_at, termination_reason) VALUES ('${tenantId}', '${c.direction}', '${c.state}', ${q(c.from)}, ${q(c.to)}, '${c.startedAt}', ${q(c.answeredAt)}, ${q(c.endedAt)}, ${q(c.reason)});`,
  )
  .join("\n")}
COMMIT;`);
}

// seedParticipantCall writes a terminated call with one participant
// attributed to a principal (and the extension they own), as the telephony
// core records it at call creation. seedUser's cleanup removes it.
export function seedParticipantCall(tenantId: string, call: { from: string; to: string; principalId: string; extensionId: string; startedAt: string }): void {
  const callId = randomUUID();
  psql(`
BEGIN;
SELECT set_config('app.tenant_id', '${tenantId}', true);
INSERT INTO calls (id, tenant_id, direction, state, source_number, dest_number, started_at, ended_at, termination_reason) VALUES ('${callId}', '${tenantId}', 'INTERNAL', 'Terminated', '${call.from}', '${call.to}', '${call.startedAt}', '${call.startedAt}'::timestamptz + interval '30 seconds', 'normal clearing');
INSERT INTO call_participants (tenant_id, call_id, role, endpoint_uri, extension_id, principal_id, state, joined_at) VALUES ('${tenantId}', '${callId}', 'CALLER', 'PJSIP/e_x', '${call.extensionId}', '${call.principalId}', 'Disconnected', '${call.startedAt}');
COMMIT;`);
}

// signIn signs a seeded person in through the console and waits for the
// overview, so a test never navigates away mid-sign-in.
export async function signIn(page: Page, email: string, password = FIXTURE_PASSWORD) {
  await page.goto("/sign-in");
  await page.getByLabel("Email").fill(email);
  await page.getByRole("button", { name: "Continue", exact: true }).click();
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Overview" })).toBeVisible();
}
