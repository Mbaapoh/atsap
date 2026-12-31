---
tier: heavy
directories: [api, console, deploy]
---

# Self sign-up with Google: a public trial that creates a new tenant

## Ownership

- Owner: Claude Code. Branch: `change/self-signup-google` (from
  `origin/develop`), merged into `develop` by PR per slice gate or at the
  change end (docs/COLLABORATION.md).
- Migrations reserved:
  - **0048** (sign-up settings, sign-up throttle, the sign-up columns on
    `oauth_login_states`, `tenant_trials`);
  - **0049** (the index for counting a tenant's live calls);
  - **0050** (the flag-gated cross-tenant trial read of D-101).

  Next free for others: **0044**. The
  `docs/WORKBOARD.md` row is updated with these numbers by the lock commit
  of task 0.1.
- Contract files (additive only):
  - `api/proto/atsapbx/v1/auth.proto`: the public sign-up RPC, the
    sign-up flag in the sign-in options, the sign-up outcome on the
    callback response and the trial fields on `Membership`;
  - `api/proto/atsapbx/v1/identity.proto`: the platform-administrator
    RPCs (sign-up settings and trials), beside `ProvisionTenant` and
    `SetTenantStatus`, where installation authority already lives.
- Deployment files: `deploy/crowdsec/` (one scenario and its hub test).
  `prod-readiness` task 5.2 creates that directory and the Traefik
  acquisition; slice 4 here starts after it is merged, or adds only its own
  file if it lands first (coordinated on the WORKBOARD).

## Why

The owner decided on 2026-12-28 to open a public **"Sign up with Google"**
that creates a new company (a trial tenant) with the person as its
`TENANT_ADMIN`. Today a person exists only because an administrator added
them (D-67, D-83, AC-01.8), and a tenant exists only because the
bootstrap or a platform administrator provisioned it (US-01.1). That keeps
every installation partner-operated. A trial lets a prospect try the
console, a browser phone and a few extensions without talking to anyone.
That is the onboarding path the owner wants for the hosted pilot
(D-108, D-109).

Opening tenant creation to the internet is the most abusable thing the
platform can do. It hands out SIP credentials, media and potentially paid
carrier minutes. So the trial is bounded in time and capacity, cannot
reach paid destinations until a person approves it, and sits behind rate
limits, domain lists, CrowdSec and an audit trail. It is switched off on
every installation until a platform administrator turns it on.

## What Changes

- **New decision D-111** (task 0.2), superseding **only** the "no
  self-signup" rule of D-67 and the "sign-in never creates a person" rule
  of D-83 **for this path**. Google sign-in, invitations and linking stay
  exactly as built. Accounts are still never linked by matching email.
- **Sign-up path (identity).** A new purpose on the existing OIDC flow.
  The visitor gives a company name and accepts the terms, then goes to
  Google (state, PKCE and nonce as D-83). On the callback:
  - Google must report `email_verified = true`.
  - A Google subject that is already linked signs that person in, and no
    tenant is created.
  - An email that already belongs to a person who is not linked to this
    Google account gets "An account with this email already exists. Sign
    in, then link Google from Account". Nothing is created and nothing is
    linked.
  - Otherwise one transaction creates all of the following. Either all
    exist or none do:
    - the tenant;
    - a password-less person, linked to Google by `(issuer, subject)`;
    - a `TENANT_ADMIN` membership;
    - the trial record;
    - a fraud-guard policy (D-85) with trial values;
    - the audit row.

  One Google subject, and one canonical mailbox, gets one trial, ever.
- **Trial tenants.** 14 days by default. They are capped at 5 extensions
  and 2 concurrent calls, always within the installation's licence (each
  trial is a tenant under `MaxTenants`, and its calls count against the
  installation's channels). Until a platform administrator approves
  outbound calling, the trial cannot:
  - place international calls (D-82's `+` rule);
  - place calls on a route with a non-zero cost (D-85's rating);
  - create carrier trunks.

  Emergency calls are never refused (AC-08.3). Reminders go by email
  3 days before expiry and on expiry.
- **Expiry.** At the end of the trial the tenant is **suspended**: its
  calls and sign-in stop, and every record is kept. Thirty days later the
  trial is marked **purge due** and listed for the platform
  administrator. The destructive purge is **not** built here. It belongs
  to tenant offboarding (HLD-05 §2, crypto-shredding), and design D7 says
  why.
- **Abuse controls.**
  - Per-address and installation-wide rate limits on the sign-up RPC. They
    are stored like `login_throttle` (D-64) and are not an oracle.
  - An optional domain allow-list, and a block-list seeded with
    disposable-mail domains.
  - A CrowdSec scenario over Traefik's access log for the sign-up
    endpoint (D-108, D-109 DT-8).
  - An audit row and an authentication event for every sign-up, refused
    or not.
- **Installation setting, off by default.** A platform administrator
  turns sign-up on, sets the lists, the trial length, the caps and the
  residency zone of new tenants. The console shows "Sign up with Google"
  only when sign-up is on and Google is configured.
- **Platform-administrator Trials view.** A platform administrator can:
  - list trials with their state, days left and usage;
  - approve outbound calling;
  - extend the trial (also how a suspended trial is reactivated);
  - end it now;
  - convert it into a normal tenant, which removes the trial limits.

  Each action is audited.
- **API first, then console** (D-43, AC-10.7). Every action above is a
  ConnectRPC method. The proto is additive only, and OpenAPI, the TS
  clients and `docs/API.md` are regenerated.
- **No new dependency.** Google OIDC (`coreos/go-oidc/v3`,
  `golang.org/x/oauth2`) is already in place (D-83). The disposable-domain
  list is an in-repo data file, not a library.

## Owner questions

None are blocking. The owner's choices of 2026-12-28 are taken as stated,
and the rest are taken under D-104 (recommended options). The full list
is in design.md "Decisions taken (owner: recommended options)". Three
points are flagged for the owner's attention. They do not block the
proposal or any task before 5.1:

- **Owner answers (2026-12-28):** OA-1 — purge deletes the trial's data
  (extensions, calls, recordings, people) and **keeps its audit entries
  pseudonymised** (personal fields replaced by a keyed hash; the chain stays
  tamper-evident), satisfying erasure and AC-01.4; OA-2 — **placeholder**
  terms and privacy pages on UAT; production sign-up stays off until the
  owner supplies the real URLs; OA-3 — decided at production: the
  vendor-issued production licence must leave room under `MaxTenants`
  before sign-up is switched on there (UAT's staging licence has no tenant
  limit).
- **OA-1, purge.** Purging after 30 days touches every context's tables,
  the recording store and the INSERT-only audit log (AC-01.4). This change
  marks a trial "purge due" and stops there, and the purge comes with
  tenant offboarding (design D7). If the owner wants automatic deletion in
  this change, slice 3 grows by a cross-context purge and an AC-01.4
  exception.
- **OA-2, terms and privacy.** D-109 OQ-3 says no customer data until a
  privacy notice and data-processing terms exist. A public sign-up
  collects names and emails, so production sign-up stays off until the
  owner supplies the terms URL. Staging UAT may run with a placeholder.
- **OA-3, free licence.** The free entitlement allows one tenant (D-51,
  D-52), so sign-up works only on a licensed installation with room under
  `MaxTenants`. Staging and production need a token with
  `MaxTenants` = 0 (unlimited) or enough tenants.

## Capabilities

### New Capabilities

- `identity/self-signup`: the public "Sign up with Google" path, its
  installation setting, the rules for existing people, the abuse controls
  and the audit trail.
- `identity/trial-tenants`: the trial lifecycle (length, limits,
  reminders, expiry, purge due) and the platform administrator's trial
  operations.

### Modified Capabilities

- `identity/authentication`: "Google never creates a person" becomes
  "Google sign-in never creates a person". Only the separate sign-up path
  creates one, and only for a verified, unknown Google account.
- `pbx-core/extension-management`: a trial tenant's extension cap applies
  inside the installation's cap (ADDED requirement).
- `pbx-core/call-placement`: until approved, a trial tenant cannot dial
  international or paid destinations or create trunks (ADDED
  requirement).
- `telephony-core/call-lifecycle`: Screening refuses a call over a
  tenant's concurrent-call limit (ADDED requirement).

## Impact

- **Specs:** two new capabilities and four deltas, listed above.
- **Database:**
  - 0048 adds:
    - `installation_signup_settings` (one row, off by default);
    - `signup_throttle`;
    - `oauth_login_states.signup_company` and `signup_terms_version`;
    - `tenant_trials` (RLS per tenant; the Google-subject and mailbox
      digests are unique).
  - 0049 adds the index for counting a tenant's live calls;
  - 0050 adds the D-101 flag-gated SELECT policy on `tenant_trials`, with
    `trial_tenants_scan()` for the sweeper and the Trials view.
- **Code:**
  - `identity`:
    - the domain gains the sign-up policy, mailbox canonicalisation and the
      trial state machine;
    - the application gains `SignUpService`, the trial operations and the
      expiry sweeper;
    - postgres gains one atomic `CreateTrialTenant` path (the only
      repeatable tenant creation outside the platform administrator's
      `ProvisionTenant`) and the settings, throttle and trial stores;
    - a new `TenantLimits` port is read by pbx and telephony.
  - `pbx`: the extension cap becomes the minimum of the installation's
    cap and the trial's. Placement gains the trial outbound rule, and
    trunk creation is refused for an unapproved trial.
  - `telephony`: Screening counts a limited tenant's live calls under a
    per-tenant lock.
  - Proto, OpenAPI and TS clients.
  - Console:
    - "Sign up with Google" with company name and terms, and the callback
      outcomes;
    - a trial banner;
    - the platform administrator's Sign-up settings and Trials screens.
  - `deploy/crowdsec/`: the `atsapbx/signup-abuse` scenario and its hub
    test.
- **Docs:**
  - D-111;
  - the PRD:
    - non-goal "Self-service sign-up" reworded;
    - AC-01.8 amended;
    - US-01.9 and AC-01.9 to AC-01.12 added;
  - LLD-02 gains a §13 on sign-up and trials;
  - `docs/uat/self-signup.md` is new, and `docs/uat/google-sign-in.md`
    case 4 is reworded;
  - `docs/API.md`.
- **Decisions:** supersedes part of D-67 and D-83 (by D-111). It works
  within the following and re-decides none of them:
  - D-51 and D-52 (the tenant cap; no tenant in Setup);
  - D-61 (one person per email);
  - D-64 (the throttle pattern);
  - D-82 and D-85 (the outbound class and the fraud guard);
  - D-101 (cross-tenant reads by flag);
  - D-56 (no Redis);
  - D-108 and D-109 (CrowdSec, Traefik).

## Out of scope (deferred, with where it goes)

- **Destructive purge of expired trials:** tenant offboarding (HLD-05 §2),
  see OA-1.
- **Sign-up with a password or other providers** (Microsoft, email link):
  not decided. The sign-up purpose is provider-neutral OIDC, so Microsoft
  is mostly configuration later (D-67).
- **Billing, payment or self-service upgrade:** payment processing stays a
  PRD non-goal. A platform administrator converts a trial.
- **Automatic DID or number assignment to a trial:** a trial has no
  carrier number until a platform administrator gives it one. Browser and
  desk phones call each other internally.
- **CAPTCHA:** Google's own sign-in already defeats unattended account
  creation. The rate limits and CrowdSec cover replay, so a CAPTCHA would
  be a new dependency for little gain.
