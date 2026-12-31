# LLD-02 — Identity

| | |
|---|---|
| **Bounded context** | `identity` (Tier 0 — see [`04-bounded-contexts.md` §10](../hld/04-bounded-contexts.md#10-bounded-context-build--dependency-graph)) |
| **Status** | **Implemented & archived through revision 3; revision 4 design (MFA, company SSO) is Draft** (user accounts, sessions, credential recovery, SSO readiness, Google OIDC, credential kinds, key rotation, off-network recovery: D-61–D-64, D-66, D-67, D-83; `identity-accounts-and-sessions` archived 2026-10-11, `identity-oidc-google` archived 2026-11-04). Living specs [`identity/authentication`](../../openspec/specs/identity/authentication/spec.md), [`identity/access-control`](../../openspec/specs/identity/access-control/spec.md), [`identity/tenant-provisioning`](../../openspec/specs/identity/tenant-provisioning/spec.md), [`identity/audit-log`](../../openspec/specs/identity/audit-log/spec.md), [`identity/public-api`](../../openspec/specs/identity/public-api/spec.md) |
| **Traces to** | BRD FBR-R1-04/§10; PRD EPIC-01 (US-01.1–01.7, AC-01.1–01.7), INV-01/INV-10/INV-11; TRD domain model; HLD [01-architecture.md](../hld/01-architecture.md), [03-domain-model.md](../hld/03-domain-model.md) §5, [04-bounded-contexts.md](../hld/04-bounded-contexts.md) §7, [05-security.md](../hld/05-security.md) §1; DECISIONS D-24 |
| **Why this is LLD-02** | LLD-01 proved the media path against stub adapters whose files say, verbatim, "until LLD-02 lands." Every Tier 1 context needs `identity`'s tenant context (§10.1), so D-26 (dependency-first within a release) puts it here. |

## Document history

| Date | Change |
|---|---|
| 2026-09-07 | Initial draft. |
| 2026-09-07 | Amendment: dev-token guardrails (§5.2); change table with propose order (§9); Security & Compliance Invariants (§10); critical-path sequence diagram (§11); DoD items 9–11. |
| 2026-09-07 | Review fixes: `AuditEntry` shape matched to HLD 03 §5 (§3); HLD 03 §5 gained `role_bindings`/`api_keys` DDL (§5.1); JWT implementation (stdlib-only, TTL, algorithm pinning) and Argon2id parameters specified (§5.3, §10.7); INV-10 reasoning for the tenant-mismatch check (§4); failed-authentication logging (§10.8); OWASP Top 10 (2021) traceability (§10.9); DoD item 12. |
| 2026-09-09 | **§4a.1 added: the `MaxTenants` provisioning cap (D-51).** `CreateTenant` refuses with `FAILED_PRECONDITION` at the cap; reads are never gated; RLS stays mandatory in every mode. The entitlement is passed in through a port `identity` owns, so `identity` still depends on nothing. |
| 2026-09-08 | **Licensing split out into [LLD-08](LLD-08-licensing.md).** This document was `LLD-02-identity-licensing.md` and covered two bounded contexts. `docs/lld/README.md` states an LLD covers "one bounded context at a time", and HLD 04 §10.1 lists `identity` and `licensing` as separate Tier-0 contexts depending on nothing. The merge had been justified as sharing "one cutover (auth + entitlement activate together)"; delivery disproved it — identity shipped in three archived changes while licensing shipped nothing. |
| 2026-09-08 | Status → implemented. `auth-cutover-connectrpc` landed, closing the unauthenticated-`GetCall` concession §1 deferred; `identity-bootstrap` closed as unnecessary (§5.2, §9). |
| 2026-11-04 | **Revision 4 draft: MFA and company-domain SSO.** TOTP is the first second factor (passkeys need a WebAuthn dependency decision), with recovery codes and administrator enforcement. Company SSO is generic OIDC on the existing per-tenant provider model, verified domains, no JIT; SAML later. §12. |
| 2026-11-04 | **Revision 3 (D-67, D-83): "Sign in with Google".** One installation-wide OIDC client (config, not a tenant provider), `federated_identities` by `(issuer, subject)`, one-time state with PKCE and nonce, invitation and account-screen linking, public mailbox domains unclaimable. Generic OIDC; Google is the shipped provider. §4/§8/§9 updated. |
| 2026-10-11 | **Revision 2 (D-61–D-64), ahead of the console.** A global `User` (one person, one email) with tenant memberships, and the principal reinterpreted as a membership with ids unchanged (§3, §5.4). Revocable rotating refresh sessions replace "no refresh flow" (§5.3, §10.2). Credential recovery: change, email reset link, administrator reset (§6). Login throttling ships in identity, superseding §10.5's edge-proxy stance, and the unknown-username timing difference is closed (§10.5, §10.10). SSO readiness: optional password, `(provider, subject)` external identities, per-tenant providers with verified domains, and two-step sign-in. No protocol is built (§4, §5.4). MFA is deferred (§8). Proposed as `identity-accounts-and-sessions`. |

## 1. Scope

**In scope:** tenant provisioning (replacing and **deleting** the
`0002_dev_tenant_seed` migration — LLD-01: "deleted, not left in place"),
principals with Argon2id password hashes, scoped RBAC
(`AuthorizeAction`), API keys stored as SHA-256 hashes, JWT issue and
validation, an append-only audit log (AC-01.3), and the tenant-context
middleware that feeds RLS.

**Revision 2 scope (D-61–D-64):**
- global user accounts with tenant memberships;
- console sessions (sign in, refresh, sign out, choose tenant);
- password change, email reset link and administrator reset;
- login throttling and authentication events;
- the data model and ports for SSO; revision 3 adds the Google OIDC flow
  in `identity-oidc-google`, while company-domain SSO remains future.

Also in scope, and now landed: the ConnectRPC auth cutover —
`Authorization: Bearer <JWT>` required on every RPC in every service,
with the request's `tenant_id` required to match the token's.

**Zero `telephony-core` changes.** Swapping the LLD-01 stub behind its
existing port was the whole integration; if this LLD had required editing
anything under `internal/telephony/`, the seam would have failed.

**Explicitly out of scope (owned elsewhere):**

| Deferred | Owner | Why not here |
|---|---|---|
| Everything licensing | [LLD-08](LLD-08-licensing.md) | A separate Tier-0 context that shares no code and no table with this one |
| Real DNC / hours / spend compliance | LLD-04 | `stub_compliance.go` stays permit-all; nothing consumes real verdicts yet |
| Inbound dial-in handling, emergency-number bypass | LLD-03 `pbx-core` | No inbound path existed when this was written; **delivered** by `pbx-inbound-and-emergency` |
| Recording, RTCP-XR, `Degraded` transitions | LLD-09 | Unchanged from LLD-01 §1 |
| Webhooks, AI pipeline, dialer | LLD-05, LLD-10, LLD-06 | Tier 1/2 in the dependency graph |

## 2. Go package layout

```
api/internal/
├── shared/
│   └── domain/          # ADD: PrincipalID, ApiKeyID (typed UUID wrappers)
└── identity/            # bounded context root
    ├── domain/          # Tenant, Principal, RoleBinding, ApiKey,
    │                    # AuditEntry; pure password-policy helpers
    ├── ports/           # IdentityService (exactly HLD 04 §7) +
    │                    # TenantContext carrier
    ├── application/     # orchestrator (provision/authenticate/authorize/
    │                    # audit), Argon2id hasher, JWT issuer/validator,
    │                    # the ConnectRPC auth interceptor
    ├── postgres/        # stores
    ├── rpc/             # IdentityService and AuthService handlers
    └── bootstrap/       # first-administrator creation, off the network

api/internal/mail/       # revision 2: SMTP adapter (shared infrastructure,
                         # like internal/nats). identity owns the Mailer
                         # port and never imports this; cmd/ adapts it.
```

## 3. Domain types

```go
// identity/domain
type Tenant struct {
    ID            shared.TenantID
    Name          string
    Status        TenantStatus // Active | Suspended
    ResidencyZone string       // immutable once provisioned
}
type Principal struct {
    ID           PrincipalID
    TenantID     shared.TenantID
    Username     string          // UNIQUE(tenant_id, username) — AC-01.2
    Email        string
    PasswordHash string          // Argon2id, never plaintext (INV-11)
    Role         string
    Status       PrincipalStatus // Active | Disabled
}
type RoleBinding struct {
    PrincipalID PrincipalID
    TenantID    shared.TenantID
    Role        string
    Scope       string          // "tenant", "system", or "department:<id>"
}
type ApiKey struct {
    ID          ApiKeyID
    TenantID    shared.TenantID
    PrincipalID PrincipalID
    KeyHash     string          // SHA-256; raw key shown once at creation
    ExpiresAt   *time.Time
    RevokedAt   *time.Time
}
type AuditEntry struct {
    ID           int64     // BIGSERIAL, append-only
    TenantID     shared.TenantID
    ActorID      uuid.UUID // system-initiated entries use a well-known
                           // sentinel rather than NULL; ActorType
                           // distinguishes "principal" from "system"
    ActorType    string
    Action       string
    ResourceType string    // HLD splits resource into type + id
    ResourceID   string
    IPAddress    net.IP    // nullable — absent for system-initiated entries
    BeforeJSON   []byte    // nullable
    AfterJSON    []byte    // nullable
    CreatedAt    time.Time
}
```

Password hashing uses `golang.org/x/crypto/argon2` (already in
`go.mod`/TOOLSET.md) — no new dependency. JWTs use stdlib
`crypto/ed25519` — no new dependency (§5.3).

### 3.1 Revision 2: users, memberships, sessions (D-61–D-64)

Revision 2 adds four aggregates and reinterprets one:

| Aggregate | What it is | Invariants it owns |
|---|---|---|
| **`User`** (new) | One person, installation-wide | The email is normalized and unique installation-wide. Only the user or platform scope may change the profile or status. It holds credentials and external identities |
| **`Principal`** (reinterpreted) | A user's **membership** of one tenant; the acting identity in that tenant | One per (user, tenant). Its status is the membership's status. Role bindings and API keys hang from it, unchanged |
| **`Session`** (new) | One signed-in browser | The refresh secret rotates on each use; reuse revokes the session; idle and absolute expiry |
| **`IdentityProvider`** (new, SSO-ready) | A tenant's external IdP | A verified domain is claimed by one provider at most; `Enforced` disables password sign-in for that domain |
| **`PasswordResetTicket`** (new) | One emailed reset | Single use, 30 minutes; only the digest is stored |

```go
// identity/domain — revision 2
type User struct {
    ID          UserID
    Email       Email      // normalized: trimmed, lower-cased; UNIQUE installation-wide
    DisplayName string
    Status      UserStatus // Active | Disabled — platform scope only (D-61)
    Password    *PasswordCredential // the `password` credential (D-66 kinds); nil = none (D-63)
    CreatedAt   time.Time
}
type PasswordCredential struct {
    Hash       string // Argon2id, §5.3
    MustChange bool   // set by an administrator reset (D-64)
    ChangedAt  time.Time
}
type Principal struct {       // a membership — ids unchanged from revision 1
    ID        PrincipalID
    TenantID  shared.TenantID
    UserID    UserID
    Role      string          // the role provisioned with; bindings authorize
    Status    PrincipalStatus // Active | Disabled — the membership, not the person
    CreatedAt time.Time
}
type ExternalIdentity struct { // SSO-ready; nothing creates one yet
    ProviderID IdentityProviderID
    Subject    string // the IdP's stable subject; never matched by email (D-63)
    UserID     UserID
}
type IdentityProvider struct {
    ID          IdentityProviderID
    TenantID    shared.TenantID
    Kind        ProviderKind   // OIDC | SAML
    DisplayName string
    Issuer      string
    Mode        ProviderMode   // Disabled | Optional | Enforced
    Domains     []VerifiedDomain
}
type Session struct {
    ID              SessionID
    UserID          UserID
    PrincipalID     *PrincipalID // the membership the current access token names
    RefreshDigest   string       // SHA-256 of the current secret
    PreviousDigest  string       // one generation back: a retry within 30 s, else reuse
    PreviousRotatedAt *time.Time // when PreviousDigest was rotated away: its grace window starts here
    IdleExpiresAt   time.Time    // last use + 30 min
    AbsoluteExpires time.Time    // creation + 12 h
    RevokedAt       *time.Time
    RevokeReason    string       // sign-out | reuse | password-changed | user-disabled | reset
}
```

`Username` is gone from `Principal`. People sign in with their email.
`principals.email` moves to `users`.

## 4. Ports

```go
// identity/ports — exactly HLD 04 §7
type IdentityService interface {
    AuthenticateUser(ctx context.Context, tenantID shared.TenantID, username, password string) (*AuthToken, error)
    ValidateToken(ctx context.Context, tokenString string) (*TenantContext, error)
    AuthorizeAction(ctx context.Context, principal PrincipalID, action, resource string) error
    RecordAudit(ctx context.Context, entry AuditEntry) error
}
```

**Revision 2 ports** (consumer-owned, declared in `identity/ports`):

| Port | Why it is a port |
|---|---|
| `UserStore`, `SessionStore`, `ResetTicketStore`, `IdentityProviderStore`, `AuthEventStore` | Storage, as for every existing store |
| `LoginThrottle` | `Check(ctx, keys) (retryAfter, error)` and `Record(ctx, keys, ok)`, keyed by account and by source. A Postgres adapter, since there is no cache (D-56) |
| `Mailer` | `SendPasswordReset(ctx, to Email, link string)` and `SendInvitation(...)`. identity owns the port; the SMTP adapter is in `internal/mail` and wired in `cmd/` |
| `FederatedAuthenticator` | `Begin(ctx, provider, returnTo)` and `Complete(ctx, provider, callback) (Assertion, error)`. **Declared, with no adapter** (D-63). OIDC is the first implementation, in a later change |

`TenantContext` gains `UserID` and `SessionID` (empty for API keys).
Nothing downstream reads them; they exist so identity can check the
session on every request (§10.2).

`TenantContext` carries tenant, principal, roles and scopes downstream
into RLS (`SET LOCAL app.tenant_id`), authorization and audit. It is
produced only by `ValidateToken` or API-key validation — never
hand-constructed, because a hand-built one is an authorization decision
made in the wrong place.

**Auth enforcement point:** a ConnectRPC unary+streaming interceptor in
`identity/application`, wired in `cmd/atsap-api`, calling `ValidateToken`,
rejecting a missing or invalid token (`Unauthenticated`) and a
body-tenant/JWT-tenant mismatch (`InvalidArgument`).

`InvalidArgument` on a mismatch does not violate INV-10's "no leak via
error messages": the caller already asserted that `tenant_id` in their
own request body, so the response confirms nothing they did not already
claim, and no oracle for tenant existence is created. That is distinct
from resource-level isolation — a request for a resource belonging to a
different tenant returns a generic `not_found` via RLS filtering, never a
code revealing it exists elsewhere.

## 4a. How this context interacts with the others

`identity` depends on **nothing** (HLD 04 §10.1). Every interaction is
someone else depending on it:

| Consumer | Through | What it gets |
|---|---|---|
| Every ConnectRPC service | The auth interceptor | Authentication, and the body-vs-token tenant rule |
| `pbx-core` (LLD-03) | `AuthorizeAction`, `AppendAuditTx` | Permission checks, and an audit row written **inside the caller's transaction** so a mutation and its record commit together |
| `telephony-core` | `TenantContext` (passive) | The tenant that scopes RLS |
| Every tenant-scoped table | `SET LOCAL app.tenant_id` | RLS enforcement |

`AppendAuditTx` was added by `pbx-extensions-projection`: `audit_logs`
belongs to identity, so another context writing it directly would be a
cross-context table write (HLD 04 §10.1). A transaction-aware method
keeps the table with its owner while still giving callers atomicity.

**`identity` and `licensing` never call each other.** They are Tier-0
peers sharing no code and no table — the reason they are two LLDs.

### 4a.1 The tenant cap is enforced here, but not decided here (D-51)

`MaxTenants` lives in the signed licence payload and is published by
`licensing` (LLD-08 §3). Provisioning a tenant is the only place that
knows how many tenants already exist, so the refusal happens here — but
`identity` may not call `licensing` to ask, and must not.

The entitlement is therefore supplied **to** `identity`, not fetched by
it: `CreateTenant` takes the tenant cap as an input, from a port
`identity` owns, satisfied at the composition root or by the Tier-1
`entitlement` context (D-50). The dependency direction is unchanged —
`identity` still depends on nothing.

| Rule | Behaviour |
|---|---|
| `MaxTenants = 1` and one tenant exists | `CreateTenant` refuses with **`FAILED_PRECONDITION`** and an entitlement reason |
| `MaxTenants = 0` | Unlimited; no check |
| `MaxTenants = n > 1` | Refuses once `n` tenants exist |
| **Reads** — `ListTenants`, `GetTenant` | **Never gated.** A single-tenant installation has one tenant and its console must show it |

**Not `PERMISSION_DENIED`.** The caller holds the permission; the
installation lacks the entitlement. Returning an authorization error for a
licensing condition would put licence denials into the RBAC audit trail,
so an access-control investigation would surface events that have nothing
to do with access control — and it would tell an administrator to check
their roles when they need to check their licence. AC-06.14 requires a
distinct entitlement reason.

**Row-level security is unaffected.** RLS stays enabled and forced on
every tenant-scoped table in every mode, single-tenant included. There is
no single-tenant schema and no single-tenant build (D-51): `MaxTenants`
constrains provisioning, never isolation.

**Nothing implemented today is wrong.** No cap is enforced now, so this is
an addition to `identity/tenant-provisioning`, not a correction of it —
and the only new refusal occurs on an installation that has no second
tenant to lose.

## 5. Data model

### 5.1 Migration scope (`api/migrations/0003_identity.up.sql`)

Exactly the [HLD 03 §5](../hld/03-domain-model.md#5-comprehensive-relational-schema-postgresql-16)
tables this LLD owns — not a new schema, the agreed one. `role_bindings`
and `api_keys` had no DDL there until this LLD amended §5 to add them.

- `principals` — `UNIQUE(tenant_id, username)`, so two tenants may each
  have an "admin" and they are unrelated principals (AC-01.2)
- `role_bindings` — `PRIMARY KEY (principal_id, role, scope)`
- `api_keys` — SHA-256 `key_hash`; the raw key is returned once, at issue
- `audit_logs` — BIGSERIAL, JSONB before/after, INET address, and **no
  UPDATE or DELETE path by construction**; immutability enforced by the
  absence of a method is stronger than by a check (AC-01.3/01.4)
- RLS `ENABLE` **and** `FORCE` plus a `tenant_isolation_*` policy on every
  table — the LLD-01 lesson, now the house rule

### 5.2 Deletions and the first administrator

- **Deleted** `0002_dev_tenant_seed.{up,down}.sql`, tombstoned rather than
  removed so a database at version 2 can still migrate forward.
- **The first administrator is created off the network** by
  `atsap-api bootstrap`, never by a seeded default credential. A
  first-run setup wizard on the network is a window in which an
  unauthenticated caller can create the platform administrator; shipping
  a default credential is worse.
- **Off-network recovery (D-66):** `atsap-api admin reset-password
  --email <e>` runs on the server, as `bootstrap` does. It prints a
  temporary password once, marks it must-change, revokes every session,
  and records an auth event plus a system-actor audit row in each of the
  person's tenants. It is the way back in when the last administrator is
  locked out and no mail is configured.
- **Dev-token minting was designed here and never built.** §5.2
  originally specified a three-layer guarded `ATSAPBX_DEV_TOKEN_*` path
  so the rig would keep working after the auth cutover. It proved
  unnecessary: the cutover's e2e obtains a **real** token by seeding a
  fixture operator and calling `AuthenticateUser`, which proves more than
  a minted token would — a dev token shows the rig can reach the API, not
  that a caller can. A second minting path would also be a second thing
  to keep secure, and a second thing that can be left enabled in
  production by accident. Closed by `auth-cutover-connectrpc` design D4.

### 5.4 Revision 2 migration (`0010_identity_accounts.up.sql`)

| Table | Tenant-scoped? | Notes |
|---|---|---|
| `users` | **No**: installation-wide, like `tenants` | `email` is UNIQUE on `lower(email)`; status |
| `user_credentials` | No | One row per credential, by `kind` (D-66): `password` (Argon2id, `must_change`) today; `totp` and `webauthn` later. At most one password per user. No password row means no password |
| `principals` | Yes (RLS unchanged) | Gains `user_id NOT NULL REFERENCES users`, `UNIQUE (tenant_id, user_id)`; **drops** `username`, `email` and `password_hash` once they are copied |
| `sessions` | No | Refresh and previous digests, expiries, revocation |
| `password_reset_tickets` | No | Digest, purpose (`reset` or `invite`), expiry, `used_at` |
| `identity_providers` | Yes (RLS) | kind, issuer, mode. No client secret column until a protocol is built: an unused secret column is a liability with no benefit |
| `identity_provider_domains` | No: a domain is claimed installation-wide | `domain` PK, provider, `verified_at` |
| `external_identities` | No | PK `(provider_id, subject)`, `user_id` |
| `login_throttle` | No | Key digest, failures, `blocked_until` |
| `auth_events` | No: append-only, keyed by user | kind, user (nullable for unknown emails), source address, time. **No UPDATE or DELETE path**, as for `audit_logs` |

**Why the installation-wide tables have no RLS.** RLS isolates tenants,
and these rows are not a tenant's. They are read before any tenant is
known (sign-in by email) or they describe a person across tenants. They
are reachable only through `identity/postgres`, and archtest asserts that
no other package names them. Tenant-visible facts about a user (email,
display name, membership status) are exposed only through a membership
that RLS does scope.

**Data migration.** Each principal's email is normalized, one user is
created per distinct email, and the hash is copied to `user_credentials` as a `password`.
If two principals share an email but have **different password hashes**,
the migration **fails and names them** (D-61). The operator resolves it,
and nothing is merged silently.

### 5.3 Cryptographic parameters

- **Argon2id**: memory 19 MiB (19456 KiB), 2 iterations, parallelism 1 —
  the OWASP Password Storage Cheat Sheet minimum. Password length 8–64,
  no forced composition rules (NIST SP 800-63B §5.1.1.2: length beats
  complexity rules, which push users toward predictable patterns).
- **JWT: hand-rolled on stdlib, no new dependency.** `crypto/ed25519` +
  `encoding/json` + `encoding/base64`. A JWT is header, claims and an
  Ed25519 signature — not a protocol needing a framework. If a future LLD
  needs JWKS rotation or OIDC federation, that is a separately proposed
  and TOOLSET §6-vetted dependency, not an extension of this code.
- **Algorithm pinning**: the validator accepts exactly one algorithm,
  `EdDSA`, from a fixed expectation — **never from the token's own `alg`
  header**. A token asserting `alg: none` is rejected before signature
  verification runs. There is no algorithm negotiation to attack because
  there is no algorithm choice at validation time.
- **Token lifetime**: 15 minutes. Machine clients re-authenticate
  cheaply or use API keys. **Revision 2 (D-62):** people get a
  **session**. The refresh secret is 256 random bits, stored only as a
  SHA-256 digest, the same reasoning as API keys. It is sent only in an
  `HttpOnly; Secure; SameSite=Strict` cookie scoped to `AuthService`, and
  rotates on every refresh. Sessions last 30 minutes idle and 12 hours
  absolute. **Grace (D-62 amendment):** the previous secret, presented
  within 30 seconds of its rotation, is a retry of a refresh whose
  response was lost. The session rotates again, an auth event is
  recorded, and the window does not move. After the window it is reuse
  and revokes. The access token adds `sid` (the session id) and `uid` (the
  user id) claims.
- **Key rotation (D-66):** every token header carries a `kid`, the
  first 8 bytes in hex of SHA-256(public key). Tokens are issued with
  `ATSAPBX_JWT_KEY` and validated against it or any of
  `ATSAPBX_JWT_PREVIOUS_KEYS` (comma-separated). An unknown `kid` is
  refused before signature work, like a wrong `alg`. A token without a
  `kid` (issued before revision 2) validates only against the current
  key, and lives at most 15 minutes after the upgrade.
- **Reset and invitation secrets**: 256 random bits, stored only as a
  SHA-256 digest, single use, valid for 30 minutes (reset) or 72 hours
  (invitation).
- **API keys stay SHA-256, not Argon2id.** Unlike a password, an API key
  is a high-entropy machine-generated token; slow hashing defends against
  brute-forcing a low-entropy secret, which does not apply.

## 6. ConnectRPC surface

**The rule (D-43):** a capability gets an RPC in the change that builds it
when it has a named R1.0 consumer; otherwise it stays a port and the
change records why.

| Capability | Wire? | Reason |
|---|---|---|
| `AuthenticateUser` | **RPC** | Console login, partner developers, and every test harness need a token, and nothing else can mint one in production |
| `ProvisionTenant`, `ProvisionPrincipal` | **RPC** | EPIC-01 admin stories; the console's first screens |
| `SetTenantStatus`, `SetPrincipalStatus` | **RPC** | AC-01.5/01.7 suspend and disable are console actions |
| `GrantRole`, `IssueApiKey`, `RevokeApiKey`, `ListAudit` | **RPC** | EPIC-01 RBAC, partner key self-service, audit review |
| `ValidateToken`, `AuthorizeAction`, `AuthenticateAPIKey` | Port only | Mechanism, not capability — what the interceptor does *for* a caller. Exposing `ValidateToken` hands out a token-validity oracle; a client asking "may I?" separately from doing the thing invites TOCTOU |
| `RecordAudit` | Port only | A write path used by provisioning. Partners *read* audit; they do not author it |
| **Revision 2: `AuthService`** (new service; the console's sign-in screens are the consumer) | | |
| `DiscoverSignIn(email)` | **RPC**, unauthenticated | The first step of sign-in (D-63). It answers "password" for every email today, and identically for unknown emails |
| `SignIn(email, password)` | **RPC**, unauthenticated, throttled | Creates a session, sets the refresh cookie, and returns an access token and the user's memberships. A `must_change` credential gets a token that can only `ChangePassword` |
| `RefreshSession(tenant_id?)` | **RPC**, cookie-authenticated | Rotates the secret and issues an access token for the chosen membership. Choosing a tenant is a refresh |
| `SignOut` | **RPC** | Revokes the session and clears the cookie |
| `ChangePassword(current, new)` | **RPC** | Needs the current password; revokes the user's other sessions |
| `RequestPasswordReset(email)`, `CompletePasswordReset(secret, new)` | **RPC**, unauthenticated, throttled | Always the same answer; completing a reset revokes every session |
| **Revision 2: `IdentityService` additions** | | |
| `ResetPrincipalPassword` | **RPC** | Administrator reset with a temporary must-change password (D-64 authority rule) |
| `ProvisionPrincipal` | **Changed** | `email` and `display_name` identify the person. An existing email gets a membership only. With no `password`, an invitation email is sent instead. `username` is deprecated and ignored |
| `AuthenticateUser` | **Deprecated, kept** | For harnesses and machines that already use it: `username` is read as the email, and no session is created. API keys are the machine path. It is throttled like `SignIn` |
| `FederatedAuthenticator` | Port only | No consumer until the OIDC change (D-43) |

**Corrected 2026-09-07.** This section previously argued API-first was
"satisfied either way" because every capability is *reachable*. That was
wrong, and reviewing it surfaced a concrete defect: reachable by
in-process Go code is not reachable by a console, a partner, or a test
harness — and §9's sequence ended with the auth cutover requiring a JWT
while the only way to obtain one was a Go method. **The cutover would
have locked the API with the key inside the building.** `identity-api`
was pulled ahead as a result.

## 7. Definition of Done

1. Tenant provision → principal → JWT → authenticated RPC succeeds; bad
   password, expired token and unknown tenant all fail closed with
   distinct codes (AC-01.1–01.3).
2. The same username in two tenants yields independent principals with
   independent sessions (AC-01.2).
3. Disabling a principal takes effect on its next request; suspending a
   tenant blocks new access and is fully reversible, and neither
   terminates a call already active (AC-01.5/01.7, INV-03).
4. Every admin mutation writes exactly one immutable `audit_logs` row; no
   role — including a second admin — can edit or delete it (AC-01.3/01.4).
5. `depguard` green with the new context present; the RLS isolation test
   covers every new tenant-scoped table; `tenant_id` absent from no new
   row, event or log.
6. **Security invariants verified**: `AuthorizeAction` is deny-by-default
   (no-match tuple test); no audit row contains `password_hash` or
   `key_hash` (constructor-redaction test); all SQL uses placeholders —
   review-enforced, and no gate claims otherwise (D-28 honesty).
7. **Session invalidation tested**: disabling a principal causes the next
   RPC to fail; per-RPC validation leaves no window beyond the already
   in-flight call.
8. **Rate-limiting readiness**: the interceptor documents where a limiter
   wraps it. Documentation only — no stub limiter ships.
9. **OWASP-driven checks**: a token with `alg: none` or any non-`EdDSA`
   value is rejected before signature verification (algorithm-pinning
   test); a failed authentication produces exactly one `WARN` log
   containing no password material; Argon2id is invoked with the §5.3
   parameters, asserted against the hasher call rather than inferred.

## 8. Known limitations

- ~~Rate limiting is deferred (§10.5).~~ Revision 2 builds login
  throttling (D-64). Rate limiting of *other* RPCs is still deferred.
- Data-residency enforcement is deferred (§10.6): the field exists, is
  immutable and is carried in `TenantContext`; storage routing is a
  deployment-layer concern for a later LLD.
- ~~No refresh-token flow (§5.3).~~ Revision 2 adds sessions (D-62).
- **Google sign-in is built** (D-67, D-83): one installation-wide OIDC
  client, linked to an existing person, never by email; invitation and
  account-screen linking. No self-signup.
- **Company-domain SSO is still modelled, not built** (D-63): no
  provider-administration RPC and no just-in-time provisioning. The
  generic OIDC adapter is the base for `identity-oidc`.
- **No MFA yet.** SSO and Google users get their provider's. Password
  users get TOTP and passkeys in `identity-mfa`, in **Phase B, before
  general availability**, with MFA enforceable for administrator roles
  (D-66 as amended). Credential kinds already
  exist for it.
- **Single node.** `ValidateToken` reads the database per request. At
  multi-node, validity may be cached per node only with NATS-broadcast
  revocation (D-66), never with a time-based cache.
- **Platform authority is still a binding on a membership** of the
  operator's tenant (D-61), not a property of the user.

## 9. OpenSpec handoff — delivered

| Change ID | Scope | Status |
|---|---|---|
| `identity-auth-rbac` | Tenant provisioning, Argon2id hashing, JWT issuer/validator, auth interceptor, RBAC | **Archived** 2026-09-07 |
| `identity-api` | `IdentityService` proto (9 RPCs), auth enforced on this service, first-administrator bootstrap, generated OpenAPI | **Archived** 2026-09-07 — pulled ahead, since nothing external could call anything until it landed |
| ~~`identity-bootstrap`~~ | ~~Dev-token minting for the rig~~ | **Closed as unnecessary** — see §5.2 |
| `auth-cutover-connectrpc` | JWT enforced on every RPC including `TelephonyService`; tenant-match rule | **Archived** 2026-09-08 |
| `console-apis-phase-a` | `ListPrincipals`, `RevokeRole` (with the licence and call-history RPCs of other contexts) | **Archived** 2026-10-11 |
| `identity-accounts-and-sessions` | Revision 2: users and memberships, sessions, credential recovery, throttling, auth events, SSO-ready model; D-66 credential kinds, key rotation, off-network recovery | **Archived** 2026-10-11 |
| `identity-refresh-grace` | D-62 amendment: a 30-second grace window for the previous refresh secret, so a lost refresh response does not end the session | **Implemented** 2026-10-12 |
| `identity-oidc-google` | "Sign in with Google" for Gmail and Workspace (D-67, D-83): one installation-wide provider, linked on invitation or from the account screen, never by email; public domains unclaimable | **Implemented and archived** 2026-11-04 |
| *(future)* `identity-oidc` | Company-domain SSO (Workspace, Entra ID) with provider administration, on the same OIDC code | Not proposed |
| *(future)* `identity-mfa` | TOTP and passkeys; required MFA for administrator roles. **Phase B, before GA** (D-66 as amended) | Not proposed |
| *(future)* `identity-scim` | SCIM 2.0 provisioning and deprovisioning from a tenant's IdP | Not proposed |

This LLD's Definition of Done is met. Further identity work is proposed
against the living specs, which are now the record of current behaviour —
not against this document.

## 10. Security & Compliance Invariants

### 10.1 Deny-by-default authorization
`AuthorizeAction` denies unless a role binding matches the
(principal, action, resource) tuple. Wildcards exist only for explicit
admin roles and only in scoped forms — no unscoped match-everything grant.

### 10.2 Session invalidation (two layers)
`ValidateToken` checks the JWT itself (Ed25519 signature, `exp`, `nbf`,
pinned `alg`) **and** live state: the principal and tenant rows must both
read `Active`. Disabling an account therefore takes effect on the next
request rather than at token expiry.

**Revision 2 adds two more checks to the same read:** the user must be
`Active`, and if the token carries a `sid`, that session must be neither
revoked nor expired. Signing out, a password change or reset, a
reused refresh secret, and a disabled user therefore all end access on
the next request, within AC-01.5's 10 seconds, at no extra round trip.

### 10.3 Audit-log secret redaction
`before_json`/`after_json` must not contain `password_hash`, `key_hash`
or key material. The `AuditEntry` constructor strips sensitive fields
before marshal — redaction at construction, not at read time, so no query
path can leak it and no call site can forget (D-39, INV-11).

### 10.4 Mandatory parameterized queries
All SQL in `identity/*` uses pgx placeholders. String-built SQL is
forbidden. Stated plainly: this is **review-enforced** — `depguard`
matches import paths, not string shapes, so no CI gate claims it.

### 10.5 Rate limiting (login throttling built in revision 2)
~~Brute-force protection belongs at the connection boundary — an edge
proxy.~~ **Superseded in part by D-64.** A self-hosted install may have no
proxy, so password sign-in, reset requests and the deprecated
`AuthenticateUser` are throttled by identity's `LoginThrottle`. It runs
before verification and is keyed separately by account and by source. It
uses exponential backoff after 5 consecutive failures, capped at 15
minutes, with no hard lockout; a failure more than 15 minutes after the
previous one starts a fresh count. It answers the same whether or not the account exists. It
sits beside the auth logic, not inside it, as this section originally
required. General per-RPC rate limiting is still deferred.

### 10.6 Data residency posture (deferred enforcement)
`Tenant.ResidencyZone` is set at provisioning and immutable thereafter.
Storage routing is enforced by a later LLD; this one guarantees the field
exists, is carried in `TenantContext`, and can never be blanked.

### 10.7 Authentication algorithm and credential parameters
JWT validation accepts only `EdDSA` from a fixed expectation, never from
the token's header (§5.3) — closing the "alg confusion"/downgrade class at
the design level rather than by convention. Argon2id parameters and
password bounds are specified rather than left to library defaults.

### 10.8 Failed-authentication visibility
Every `AuthenticateUser` and `ValidateToken` failure is logged at `WARN` —
principal and tenant identifiers only, never the attempted password — even
though it is not an `audit_logs` row (that table is for admin *mutations*;
a failed login mutates nothing). Without it, credential-stuffing patterns
are invisible until §10.5's limiter lands. This is the minimum visibility
before then, not a substitute for the limiter.

**Revision 2:** authentication outcomes are also written to the
append-only `auth_events` table (D-64). That covers sign-in success and
failure, throttling, password change, reset request and completion, and
session revocation. It is keyed by user, so a person's security history
is one query, whichever tenant they were acting in.

### 10.9 OWASP Top 10 (2021) traceability

| Category | How this LLD addresses it |
|---|---|
| A01 Broken Access Control | §10.1 deny-by-default; RLS tenant scoping makes cross-tenant access return `not_found`, never a partial response |
| A02 Cryptographic Failures | Argon2id for passwords, SHA-256 for high-entropy API keys, Ed25519 for JWTs, algorithm pinning (§10.7) |
| A03 Injection | §10.4 parameterized queries, review-enforced |
| A04 Insecure Design | The first administrator is created off the network, not by a seeded default credential (§5.2) |
| A07 Identification & Authentication Failures | §5.3 parameters; §10.2 invalidation (now including sessions); §10.5 login throttling; §10.8 failed-auth logging and auth events; §10.10 uniform timing; single-use reset secrets |
| A09 Security Logging & Monitoring Failures | §10.3 immutable redacted audit log; §10.8 failed-auth visibility |

### 10.10 No account-existence oracle (revision 2)
Revision 1 returned early on an unknown username, skipping Argon2id, so
response time revealed which accounts exist. From revision 2, every
password check runs Argon2id, against a fixed dummy hash when there is no
account. `DiscoverSignIn`, `RequestPasswordReset` and throttling also
answer identically for known and unknown emails. Adding an existing email
to a tenant looks the same to the administrator as creating one (D-61).

## 11. Critical path sequence diagram

### 11.1 Auth check — every authenticated RPC

```mermaid
sequenceDiagram
    participant Client as Client
    participant ConnectRPC as ConnectRPC ingress
    participant Auth as identity/application
    participant RLS as PostgreSQL (RLS)
    participant Ctx as owning context

    Client->>ConnectRPC: RPC (tenant_id, ...) + Bearer JWT
    ConnectRPC->>Auth: ValidateToken(token)
    Auth->>Auth: Verify Ed25519 signature, exp/nbf, alg == EdDSA
    Auth->>Auth: Check principal and tenant rows Active
    Auth-->>ConnectRPC: TenantContext (principal, tenant, roles, scopes)

    ConnectRPC->>ConnectRPC: Compare body tenant_id with context tenant_id
    alt Mismatch and not system-scoped
        ConnectRPC-->>Client: InvalidArgument (tenant mismatch)
        Note over ConnectRPC,Client: Safe per §4 — the caller asserted this tenant themselves
    end

    ConnectRPC->>RLS: SET LOCAL app.tenant_id
    ConnectRPC->>Ctx: Forward with tenant context
    Ctx-->>Client: Domain state only, never infrastructure identifiers
```

### 11.2 Console sign-in, tenant choice and refresh (revision 2)

```mermaid
sequenceDiagram
    participant UI as Console
    participant Auth as AuthService
    participant Thr as LoginThrottle
    participant DB as PostgreSQL

    UI->>Auth: DiscoverSignIn(email)
    Auth-->>UI: methods = [password] (same for unknown emails)
    UI->>Auth: SignIn(email, password)
    Auth->>Thr: Check(account, source)
    alt throttled
        Auth-->>UI: RESOURCE_EXHAUSTED + retry delay
    end
    Auth->>DB: user by email (Argon2id runs even when absent)
    Auth->>DB: INSERT session (refresh digest), auth_event
    Auth-->>UI: access JWT (sid, uid, sub=principal, tid) + memberships<br/>Set-Cookie: refresh (HttpOnly, Secure, SameSite=Strict)
    Note over UI: more than one membership → tenant picker
    UI->>Auth: RefreshSession(tenant_id) + cookie
    Auth->>DB: rotate digest; presenting the previous one revokes the session
    Auth-->>UI: access JWT for that membership + new cookie
    UI->>Auth: any RPC with Bearer JWT
    Note over Auth,DB: ValidateToken: principal, tenant, user Active and session live — one read (§10.2)
```


## 12. Revision 4 — MFA and company-domain SSO (design)

### 12.1 MFA: TOTP first, passkeys behind a dependency decision

D-66 requires TOTP and passkeys before GA. TOTP uses the standard library
(`crypto/hmac`, SHA-1, 30-second step, 6 digits, ±1 step) and adds **no
dependency**. Passkeys need a WebAuthn library; that is a D-28/D-35
decision, so the port and UI seam are designed but no library is added
here.

**Enrolment** requires re-entering the current password (a stolen session
must not enrol an attacker's factor). The secret is generated on the
server, shown once as an `otpauth://` URI/QR, and stored encrypted with
the identity keyring; confirmation proves one valid code before the factor
becomes active. Ten single-use recovery codes are generated, shown once and
stored as digests (never plaintext).

```sql
mfa_factors (
  id UUID PRIMARY KEY, user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind VARCHAR(10) NOT NULL,          -- TOTP | PASSKEY
  secret_ciphertext BYTEA NOT NULL,   -- TOTP; passkey credential id/public key
  label VARCHAR(100) NOT NULL DEFAULT '',
  confirmed_at TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL,
  last_used_at TIMESTAMPTZ
);
mfa_recovery_codes (
  user_id UUID NOT NULL, digest VARCHAR(64) NOT NULL,
  used_at TIMESTAMPTZ, PRIMARY KEY (user_id, digest)
);
mfa_challenges (
  id UUID PRIMARY KEY, user_id UUID NOT NULL, session_id UUID,
  expires_at TIMESTAMPTZ NOT NULL, attempts INT NOT NULL DEFAULT 0,
  consumed_at TIMESTAMPTZ
);
```

**Flow:** password (or federated) first factor → if the user has a
confirmed factor (or policy requires one) the session is
`PasswordChangeRequired`-like `MFARequired`: only `VerifyMfa`, `SignOut`
and recovery are allowed. A valid TOTP or unused recovery code marks the
session MFA-satisfied for its lifetime. A wrong code is throttled with the
same account/source keys as login. An administrator reset revokes factors
only with platform authority and is audited.

**Enforcement:** a tenant policy (`mfa_required_roles`) can require MFA
for administrator roles before they use the console; a platform policy can
require it for platform scope. Existing enrolled users are challenged at
next sign-in. There is no bypass parameter; recovery is a code or an
administrator reset.

**API:** `BeginMfaEnrollment`, `ConfirmMfaEnrollment`,
`ListMfaFactors`, `DeleteMfaFactor`, `RegenerateRecoveryCodes`,
`VerifyMfa`, `UseRecoveryCode`. Passkey endpoints are added only with the
dependency decision.

**Tests:** RFC 6238 vectors; clock skew ±1; replay of a used code refused;
recovery code single use; factor encryption; throttle; enforcement;
administrator reset; a disabled user cannot verify. A lost factor with no
recovery code is an administrator reset, never email-only.

### 12.2 Company SSO: generic OIDC on the per-tenant provider model

D-63's model stays: one provider per tenant (OIDC now, SAML later), a
verified domain routes discovery, and `Enforced` disables password
sign-in for that domain. Google (D-67) is the installation-wide special
case already shipped; company SSO is **per tenant** and uses the same
generic OIDC adapter.

**Provider administration (tenant admin):** `CreateIdentityProvider`
(kind OIDC, display name, issuer, client id, encrypted client secret,
redirect URI, mode), `List/Get/Update/Delete`, `ClaimDomain`, and
`VerifyDomain` via a DNS TXT challenge. A public mailbox domain is refused
(D-67); an unverified claim routes nothing. A domain claimed by another
tenant is refused.

**Sign-in:** `DiscoverSignIn` returns SSO when the domain has a verified
claim and an enabled provider. The browser starts the same one-time
state/PKCE/nonce flow used by Google; the callback verifies issuer,
audience, signature, nonce and `email_verified`, then finds the person by
`(issuer, subject)`. **No JIT account creation**; an unlinked subject is
refused like a wrong password. Linking is from an invitation (verified
email must equal the invited email, never by matching at sign-in) or from
the account screen after re-entering the password. This mirrors §12.1's
security posture and D-67's rules.

**SAML:** a later adapter on the same provider model; OIDC ships first
(D-63). One provider per domain; enforced mode is a tenant policy choice.

**Tests:** a local fake OIDC issuer; verified/unverified domain; enforced
vs optional; unlinked subject refused; invitation/link; state replay;
nonce mismatch; public domain refused; cross-tenant claim; no account
created by sign-in. Live IdP tests are release checks, not CI.

**Open owner decisions:** passkeys' WebAuthn dependency (D-28/D-35), which
roles must have MFA at GA, recovery policy for users who lose both factor
and codes, and whether company SSO is enabled for a pilot before GA.

**References:** D-63, D-66 (as amended), D-67, D-83; PRD EPIC-01;
[Google OIDC implementation](https://openid.net/specs/openid-connect-core-1_0.html).

## 13. Self sign-up and trial tenants (design)

From the OpenSpec change `self-signup-google` (D-111, proposal PR #22).
The decisions taken, DT-1 to DT-18, are recorded in D-111. Sign-in,
invitation and account linking (§4a, §10.10) are unchanged; this section
adds the separate sign-up path and the trial lifecycle.

### 13.1 The sign-up flow

New OAuth state purpose `ports.OAuthStateSignUp`. The flow reuses
`beginGoogle` and the `/auth/google` console callback. The state's
purpose decides what the callback does, so a sign-in state can never
complete as a sign-up (the modified authentication requirement).

```
BeginGoogleSignUp(company_name, terms_version, return_to)        [public, unauthenticated]
  1. settings.Enabled && GoogleEnabled          else ErrSignUpUnavailable
  2. validate company_name (trim, 1–100 runes), terms_version == settings.TermsVersion
  3. throttle.Begin(source)  (10/h per address)  else ErrSignUpThrottled{retry_after}
  4. tenantCap pre-check (count < MaxTenants, licence applied) else ErrSignUpClosed
  5. oauth_login_states row: purpose=signup, signup_company, signup_terms_version, PKCE, nonce
  → redirect_url
CompleteGoogleSignIn(code, state)    [existing RPC; the purpose dispatches]
  purpose=signup →
  6. consume state (single use, 10 min); exchange; require email_verified && sub
  7. federated (issuer, sub) linked?        → sign that person in; outcome EXISTING_ACCOUNT_SIGNED_IN
  8. users has email?                        → ErrSignUpEmailExists (no link, no create)
  9. domain lists (allow, then block)        → ErrSignUpDomainRefused{reason}
 10. trial digests (sub, canonical mailbox) seen? → ErrSignUpAlreadyTrialled (expired-trial text if that trial is EXPIRED/PURGE_DUE)
 11. throttle.Complete(source) (3/day per address) and global (20/h, 100/day)
 12. store.CreateTrialTenant(tx …)          (D2)  — one transaction
 13. auth event signup.completed; session for the new principal; outcome TENANT_CREATED
```

Steps 3 to 11 refuse with codes the console maps to the texts in the
spec. Every refusal writes an `auth_events` row (`signup.refused`, with
the reason code and no email) and is counted against the address.
Steps 7 and 8 come before the domain lists on purpose: a person who
already has an account is signed in or told to sign in, even when their
domain is blocked for new trials.

**Canonical mailbox** (`domain.CanonicalMailbox`): lowercase; strip
`+tag` from the local part; for `gmail.com` and `googlemail.com`, strip
dots and map to `gmail.com`. Store `sha256(canonical)`. The person's
`users.email` stays exactly what Google returned (D-61 normalisation
only).

**Terms.** `installation_signup_settings.terms_url` and `terms_version`.
The console shows the link and a required checkbox, and the begin request
carries the version. A version mismatch (the terms changed while the page
was open) is refused with "Accept the terms to continue". Sign-up cannot
be switched on with an empty `terms_url` (OA-2).

### 13.2 The privileged creation path

`postgres.Store.CreateTrialTenant(ctx, p TrialTenantParams) error` is
the only repeatable tenant creation outside `ProvisionTenant`. It is not
on any port that an RPC handler holds: only `SignUpService` receives it,
through a narrow `ports.TrialTenantCreator`. One transaction does the
following:

1. `pg_advisory_xact_lock(tenantCapLock)`, count the tenants, and refuse
   at `MaxTenants`. This is the same lock as `CreateTenant`, so sign-up
   and a platform administrator's provisioning cannot race past the cap.
2. Insert into `tenants` (`ACTIVE`, the settings' residency zone). The
   table has no RLS.
3. Insert into `users` (password-less) and `federated_identities`
   (`issuer`, `subject`). Both are installation-scoped, with no tenant
   RLS. A unique violation on the email or the subject means a
   concurrent sign-up won, and the transaction rolls back to
   `ErrSignUpEmailExists`.
4. `SET LOCAL app.tenant_id = <new tenant>`. Insert into `principals`
   and `role_bindings` (`TENANT_ADMIN`, tenant scope), `tenant_trials`,
   and `tenant_outbound_policies` (D5 values). All of these are under
   the new tenant's normal RLS.
5. Insert the `audit_logs` row `tenant.signup` (D8).
6. Commit.

No session flag, definer function or new role is involved, because every
write is either installation-scoped by design (`tenants`, `users`,
`federated_identities`) or tenant-scoped under the new tenant's own RLS.
This is why D-101 is not needed for creation. It is needed only for the
cross-tenant trial read (D4).

**Why it is safe to expose:** the RPC is unauthenticated, but creation
needs all of the following:

- sign-up switched on;
- a Google-verified, unknown account (Google enforces its own bot
  defences);
- a single-use state bound by PKCE and a nonce;
- the per-address, global and domain checks;
- room under the licence.

It can never grant a system-scope binding. `TrialTenantParams` has no
role field, and the role is the constant `TENANT_ADMIN`. An integration
test asserts this.

### 13.3 Schema (0048, 0049, 0050; renumbered from the provisional 0041-0043 by D-100)

```sql
-- 0048_self_signup
CREATE TABLE installation_signup_settings (           -- one row, id = TRUE
  id BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
  enabled BOOLEAN NOT NULL DEFAULT FALSE,
  residency_zone VARCHAR(50) NOT NULL DEFAULT 'EU',
  trial_days INT NOT NULL DEFAULT 14 CHECK (trial_days BETWEEN 1 AND 90),
  trial_max_extensions INT NOT NULL DEFAULT 5 CHECK (trial_max_extensions BETWEEN 1 AND 50),
  trial_max_concurrent_calls INT NOT NULL DEFAULT 2 CHECK (trial_max_concurrent_calls BETWEEN 1 AND 20),
  allowed_domains TEXT[] NOT NULL DEFAULT '{}',
  blocked_domains TEXT[] NOT NULL DEFAULT '{}',          -- the seeded list is code (D9); this is the operator's additions
  unblocked_domains TEXT[] NOT NULL DEFAULT '{}',        -- operator removals from the seeded list
  per_address_begins_per_hour INT NOT NULL DEFAULT 10,
  per_address_trials_per_day INT NOT NULL DEFAULT 3,
  global_trials_per_hour INT NOT NULL DEFAULT 20,
  global_trials_per_day INT NOT NULL DEFAULT 100,
  terms_url TEXT NOT NULL DEFAULT '', terms_version VARCHAR(40) NOT NULL DEFAULT '',
  operator_contact TEXT NOT NULL DEFAULT '',             -- shown on "trial has ended"
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(), updated_by UUID
);                                                       -- installation-scoped: no tenant RLS (as tenants)
CREATE TABLE signup_throttle (key_digest VARCHAR(64), bucket VARCHAR(16), window_start TIMESTAMPTZ,
  count INT NOT NULL, PRIMARY KEY (key_digest, bucket, window_start));  -- digests only (D-64)
ALTER TABLE oauth_login_states ADD COLUMN signup_company VARCHAR(100), ADD COLUMN signup_terms_version VARCHAR(40);
-- (purpose CHECK widened to include 'signup')
CREATE TABLE tenant_trials (
  tenant_id UUID PRIMARY KEY REFERENCES tenants(id),
  state VARCHAR(12) NOT NULL CHECK (state IN ('TRIAL','EXPIRED','PURGE_DUE','CONVERTED')),
  started_at, ends_at, expired_at, purge_due_at, converted_at TIMESTAMPTZ,
  max_extensions INT, max_concurrent_calls INT,            -- NULL after conversion
  outbound_approved_at TIMESTAMPTZ, outbound_approved_by UUID,
  reminded_at TIMESTAMPTZ, expiry_notified_at TIMESTAMPTZ,
  subject_digest VARCHAR(64) NOT NULL UNIQUE, mailbox_digest VARCHAR(64) NOT NULL UNIQUE,
  admin_user_id UUID NOT NULL REFERENCES users(id), email_domain VARCHAR(255) NOT NULL,
  source_digest VARCHAR(64) NOT NULL, version BIGINT NOT NULL DEFAULT 1);
-- ENABLE + FORCE RLS; tenant_isolation policy; GRANT SELECT, INSERT, UPDATE to atsapbx_app.

-- 0049_calls_live_by_tenant
CREATE INDEX calls_live_by_tenant ON calls (tenant_id) WHERE <state not terminated>;

-- 0050_trial_scan
CREATE POLICY tenant_trials_scan ON tenant_trials FOR SELECT
  USING (current_setting('app.trial_scan', true) = 'on');
CREATE FUNCTION trial_tenants_scan(due_before TIMESTAMPTZ) RETURNS TABLE(...)  -- sets flag, one SELECT, clears flag (0016 pattern)
REVOKE ALL ON FUNCTION trial_tenants_scan FROM PUBLIC; GRANT EXECUTE … TO atsapbx_app;
```

The uniqueness of the subject and mailbox digests is global, not per
tenant. That is how "one trial per mailbox, ever" holds across tenants,
and it is why those two digests, and nothing personal, are the unique
keys. The function returns ids, states, times and the counts the Trials
view needs. Each action then runs per tenant under normal RLS.

### 13.4 Trial lifecycle and the sweeper

`domain.NextTrialState(cur, event, now)` is pure.

| From | Event | To | Side effects |
|---|---|---|---|
| TRIAL | `Remind` (ends_at − 3 d ≤ now, reminded_at null) | TRIAL | email the administrators; set reminded_at |
| TRIAL | `Expire` (ends_at ≤ now) | EXPIRED | `SetTenantStatus(SUSPENDED)` as the system; email; audit `tenant.trial.expire` |
| EXPIRED | `MarkPurgeDue` (expired_at + 30 d ≤ now) | PURGE_DUE | audit only |
| TRIAL, EXPIRED, PURGE_DUE | `Extend(1–30 d)` | TRIAL | ends_at = max(now, ends_at) + d; tenant ACTIVE; clear reminded_at and purge_due_at |
| TRIAL | `EndNow` | EXPIRED | as `Expire` |
| TRIAL, EXPIRED, PURGE_DUE | `Convert` | CONVERTED | limits NULL; tenant ACTIVE; outbound approved |
| TRIAL, EXPIRED | `ApproveOutbound` | same | outbound_approved_at/by |
| CONVERTED | anything | refused | `ErrTrialConverted` |

**Sweeper** (`TrialService.Sweep`, every 5 minutes on every instance,
idempotent). It calls `trial_tenants_scan(now + 3 d)` for candidate ids
(D-101). For each tenant it runs one transaction under RLS with
`SELECT … FOR UPDATE` on the trial row and applies the event. Two
instances therefore cannot double-send a reminder: the second sees
`reminded_at` set. A suspended tenant's calls in progress continue
(AC-01.7, the existing `SetTenantStatus` behaviour). "Within 15
minutes" in the spec leaves room for a 5-minute sweep plus a missed
tick.

**Sign-in to an ended trial.** `activeMemberships` already skips
suspended tenants. When it returns none and one of the person's
memberships is in a tenant whose trial is `EXPIRED` or `PURGE_DUE`, the
sign-in (password or Google) answers `FailedPrecondition` with the reason
`TRIAL_ENDED` and the settings' `operator_contact`. That happens only
after the person has authenticated, so it reveals nothing to anyone else
(LLD-02 §10.10).

### 13.5 Limits enforcement outside identity

Identity owns a new read port, implemented by its postgres store and
wired at the composition root. Other contexts depend on the port, not on
identity's tables (D-20):

```go
// identity/ports (read by pbx and telephony through their own narrow interfaces)
type TenantLimits struct {
    Trial              bool
    MaxExtensions      int  // 0 = none from the trial
    MaxConcurrentCalls int  // 0 = none
    OutboundApproved   bool // true for every non-trial tenant
}
type TenantLimitsReader interface { TenantLimits(ctx, tx pgx.Tx, tenant TenantID) (TenantLimits, error) }
```

It reads `tenant_trials` inside the caller's tenant transaction (RLS)
with `FOR KEY SHARE`, so a concurrent conversion or approval is ordered.

- **Extensions (pbx `CreateExtension`).** Inside the existing creation
  transaction and count, `effective = min(installation MaxExtensions,
  trial MaxExtensions)`, where 0 means no cap on either side.
  `ErrEntitlementExceeded` carries the trial limit, and the text is
  "Your trial allows N extensions".
- **Outbound (pbx placement).** After emergency provenance and before
  the class check and channel reservation: if `Trial &&
  !OutboundApproved` and the destination is trunk-bound, refuse when it
  is international (`domain.ClassifyDestination` = INTERNATIONAL) or
  when the matched route has `cost_per_minute > 0`. The new refusal is
  `ErrTrialOutboundNotApproved`. Emergency calls are exempt
  (AC-08.3).
- **Trunks.** pbx `CreateTrunk` refuses with `ErrTrialTrunkNotApproved`
  under the same condition.
  *As built (2.4).* Paid routes are skipped per candidate while a free
  route to the same number remains; the call is refused only when none
  is left, and an international number is refused even over a free
  route. The classifier used is `domain.ClassifyDialledDestination`
  (leading `+`). Both refusals fail closed on an unreadable trial. The
  rule runs on every path to a trunk: placement, a desk phone dialling
  out, and a flow's external destination. See the change's design D5
  note 2.4.
- **Fraud guard values at creation (D-85).** A trial's
  `tenant_outbound_policies` row gets:
  - a daily cap of 0 (no cap) — rated spend is irrelevant while paid
    routes are refused;
  - the anomaly threshold lowered to 5 calls in 10 minutes;
  - business hours left at the default.

  On approval, the platform administrator sees the policy in the Trials
  view and may tighten it. Approval does not loosen the policy by
  itself.

### 13.6 Concurrent calls in telephony Screening

Telephony's `ScreeningPolicy` gains a `TenantCallLimit` port. It is
satisfied at the composition root by the identity reader, so telephony
never imports identity. In `screen()`, before
`licensing.ValidateCapacity`:

```
if limit := limits(tenant).MaxConcurrentCalls; limit > 0 && !emergency {
    tx: pg_advisory_xact_lock(hash('tenant-calls', tenant))
        count := SELECT count(*) FROM calls WHERE tenant_id=$1 AND <not terminated>   (index calls_live_by_tenant)
        if count >= limit (the new call is not yet counted)  → refuse, reason TENANT_LIMIT
    insert of the new call row happens in the same tx, so the next setup sees it
}
```

The refusal uses the existing capacity refusal path (`RefusalUnavailable`
inbound, `ResourceExhausted` on placement), with a new reason code
`tenant_limit`. No capacity is reserved, so licensing's counter is
untouched. Tenants with no limit skip the lock entirely, so nothing
changes for them (the scenario "A tenant without a limit is
unaffected").

**Risk:** the call row must be inserted in the lock's transaction. Where
today's code inserts the call before screening, the count includes it
and the comparison becomes `count > limit`. Task 2.3 pins this with the
concurrent-setup integration test.

*As built (2.3).* The row is saved before Screening, so a call counts once
it is **admitted**, not once its row exists: under the lock, telephony's
store counts the tenant's calls with `limit_admitted_at` set and not
terminated (index `calls_live_by_tenant`, migration 0049) and stamps the
new call when it is under the limit. The comparison stays
`count >= limit`, a refused call never holds a slot, and an ended call
frees its slot. Only stamps made by the current API process run
(`limit_admitted_boot`) count, so a restart frees the slots of calls it
could not close; a setup that fails after admission releases its stamp.
The lock key is `hashtextextended('telephony.tenant_calls:' || tenant, 0)`.
See the change's design D6 note 2.3.

### 13.7 Expiry, retention and purge

An expired trial is a suspended tenant with every record intact: calls,
recordings, voicemail, audit and extensions. Its SIP endpoints stop
registering, because a suspended tenant's endpoints are projected as
disabled by pbx's existing suspension handling. Task 3.3 verifies that
this holds and adds the projection if it does not.

After 30 days the trial is `PURGE_DUE`. That is a list for a person,
not a job. The purge itself is HLD-05 §2's offboarding (status
`DELETING`, crypto-shredding of the tenant key, multi-store purge, a
deletion certificate). It reconciles AC-01.4 (no role deletes audit
entries) with erasure as the owner decided (OA-1, 2026-12-28): the
trial's data is deleted and its audit entries are kept pseudonymised.
Building a partial purge here would leave recordings in S3 and audit rows
behind, while claiming the tenant was deleted.

### 13.8 Audit and events

| What | Where | Action | Actor |
|---|---|---|---|
| Tenant created by sign-up | new tenant's `audit_logs` | `tenant.signup` (company, email domain, trial end, limits, source digest) | the new principal |
| Trial reminder, expiry, purge-due | trial tenant | `tenant.trial.remind`, `.expire`, `.purge_due` | system |
| Approve, extend, end, convert | trial tenant | `tenant.trial.approve_outbound`, `.extend`, `.end`, `.convert` (before and after values) | platform administrator |
| Settings change | the platform administrator's home tenant | `signup.settings.update` (before and after values; lists as counts plus a diff) | platform administrator |
| Every refusal | `auth_events` | `signup.refused` with a reason code | — |
| Every completion | `auth_events` | `signup.completed` | new user |

New `IdentityActions`: `signup.settings.read`, `signup.settings.write`,
`tenant.trial.read`, `tenant.trial.manage`. All are authorised with
`AuthorizeSystem`, so the TENANT_ADMIN wildcard never matches them, as
with `tenant.create`.

### 13.9 Domain lists

`identity/domain/disposable_domains.txt` is embedded with `//go:embed`.
It holds a curated list of about 200 of the most common disposable-mail
domains, maintained in-repo. Its header records where each entry came
from. The effective block-list is `(seeded ∪ blocked_domains) \
unblocked_domains`. Matching lowercases the email's domain, then tests
it and each parent domain (`a.b.c` tests `a.b.c`, `b.c` and `c`) against
the sets. `gmail.com` is never on the seeded list, and a test asserts
that. The allow-list is checked first: when it is not empty, a domain
that is not on it is refused, whatever the block-list says.

### 13.10 API and console

`auth.proto` (public; additive only):

- `rpc BeginGoogleSignUp(BeginGoogleSignUpRequest{company_name, terms_version, return_to}) returns (BeginGoogleSignUpResponse{redirect_url})`;
- `GetSignInOptionsResponse.signup_enabled` (bool), `signup_terms_url`,
  `signup_terms_version`;
- `SignInResponse.signup_outcome` (enum `SIGNUP_OUTCOME_UNSPECIFIED`,
  `TENANT_CREATED`, `EXISTING_ACCOUNT_SIGNED_IN`);
- `Membership.trial` (bool), `Membership.trial_ends_at`,
  `Membership.trial_state`;
- refusals carry a machine reason in the Connect error detail
  (`signup_unavailable`, `signup_closed`, `signup_throttled`,
  `signup_email_exists`, `signup_domain_refused`,
  `signup_already_trialled`, `trial_ended`) for the console's texts.

`identity.proto` (platform administrator; additive only):

- `GetSignUpSettings` and `UpdateSignUpSettings` (etag);
- `ListTrials` (page, state filter);
- `ApproveTrialOutbound`, `ExtendTrial(days)`, `EndTrial` and
  `ConvertTrial`, each by `tenant_id` with an etag.

Console:

- **Sign-in page.** A secondary "Sign up with Google" when
  `signup_enabled`. It opens `/signup`, with the company name, a terms
  checkbox linking `signup_terms_url`, and the button. The callback page
  shows the outcome or the refusal text, keeping focus and the error in
  the form.
- **Trial banner.** Shown in the shell for trial memberships: "Trial: N
  days left", plus "Outbound calls need approval" while not approved.
- **Platform administrator only** (system-scope binding, shown by the
  existing `scopes` on the token):
  - **Settings → Sign-up**: the switch, lists, limits, terms and
    contact;
  - **Trials**: a table with row actions and confirm dialogs.

Axe runs on every page (D-103).

### 13.11 Risks

- **Cost abuse through many trials.** Bounded by the global limits,
  2 channels per trial, no paid outbound calls before approval, no
  trunks, and CrowdSec. The residual is internal calls and media between
  a trial's own phones, which cost CPU and bandwidth, not carrier money.
- **Google outage or changed claims.** Sign-up fails closed. Discovery
  failure already disables Google (D-83).
- **Tenant cap race** with a platform administrator's provisioning:
  prevented by the shared advisory lock (D2).
- **Throttle table growth.** Windows older than 2 days are deleted by the
  sweeper. Only digests are stored.
- **An expired trial keeps occupying `MaxTenants`** until it is purged.
  The Trials view shows a count of `PURGE_DUE` tenants, and the platform
  administrator can see that sign-up is closing because of them.
