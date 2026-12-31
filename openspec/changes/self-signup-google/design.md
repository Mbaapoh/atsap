# Design: self sign-up with Google and trial tenants

Context: LLD-02 §3.1, §4a.1, §5.4, §10.5 and §10.10; D-51, D-52, D-61,
D-64, D-67, D-82, D-83, D-85 and D-101; HLD-05 §2 (tenant offboarding);
D-108 and D-109 (Traefik, CrowdSec). Read those first. This file records
only what the change decides on top of them. A departure is marked
**Departure** with its reason. LLD-02 gains §13 "Self sign-up and trial
tenants" from this file in task 0.2. The LLD has no sign-up section
today, so this design is its source until then.

## Decisions taken (owner: recommended options) — D-111

The owner decided the path on 2026-12-28 and named the recommended
choices. The rest are taken under D-104. Task 0.2 records them as
**D-111**, which supersedes **only** the "No self-signup" bullet of D-67
and the "Sign-in never creates a person" bullet of D-83 for the sign-up
path. Every other rule of D-67 and D-83 stands: Google sign-in,
invitation and account linking are unchanged, and nothing is linked by
matching email.

| # | Decision | Alternative rejected, and why |
|---|---|---|
| DT-1 | **Owner:** a public "Sign up with Google" creates a new tenant with the person as `TENANT_ADMIN`. Invited Google sign-in stays as built. | Keep invitation-only (D-67): rejected by the owner for the pilot's onboarding. |
| DT-2 | **Owner:** only `email_verified = true`. A linked Google subject signs in. An existing, unlinked email is told to sign in and link. No duplicate person, and never a second trial per email. | Link by matching email: account takeover (D-63, D-67). |
| DT-3 | **Owner:** a trial lasts 14 days, with 5 extensions and 2 concurrent calls, inside the licence. | Unlimited trial inside the licence: one sign-up could take every channel of the installation. |
| DT-4 | **Owner:** paid and international outbound calls are blocked until a platform administrator approves (the D-82 and D-85 vocabulary). Trunk creation is also blocked until then (D5). | Trial spend cap only: a cap stops losses after they happen, and the classic fraud is minutes of premium calls. |
| DT-5 | **Expiry suspends the tenant and keeps the data. After 30 days the trial is marked purge due. The purge is tenant offboarding's** (D7). | Automatic purge here: cross-context deletion of the INSERT-only audit log and recordings, which conflicts with AC-01.4 and needs HLD-05's crypto-shredding (flagged OA-1). Read-only mode: every write RPC would need a new check, for a tenant whose trial has ended anyway. |
| DT-6 | **Owner:** rate limits per address and across the installation, in Postgres like D-64's `login_throttle`. | In-memory limits: lost on restart and per instance. Redis: D-56. |
| DT-7 | **Owner:** a CrowdSec scenario over Traefik's access log for the sign-up path. | App log only: the app may be down or overwhelmed, and Traefik sees every request. |
| DT-8 | **Owner:** an optional domain allow-list, and a block-list seeded with disposable-mail domains from an in-repo data file (no library). | A third-party list fetched at runtime: a network dependency and supply-chain risk. A Go module: a new dependency. |
| DT-9 | **Owner:** a platform-administrator Trials view (list, approve, extend, end, convert), every action audited. | A CLI only: AC-10.7 needs it in the API, and the console uses that API. |
| DT-10 | **Owner:** off by default per installation, as a row in `installation_signup_settings` changed by a platform administrator. | An environment variable: needs a restart and a deploy to flip, and the lists and limits belong in the API anyway. |
| DT-11 | **Tenant creation goes through one privileged, repeatable store path (`CreateTrialTenant`) in a single transaction, reachable only from `SignUpService` after every guard has passed** (D2). | Calling `ProvisionTenant` then `ProvisionPrincipal` with a system actor: separate transactions leave half-made tenants. A SECURITY DEFINER function: D-101 rejects it, and `tenants`, `users` and `federated_identities` carry no tenant RLS, so it is not needed. |
| DT-12 | **The trial is a lifecycle beside `tenants.status`, not a third status.** `tenants.status` stays `ACTIVE` or `SUSPENDED` and remains the only access gate. `tenant_trials.state` is `TRIAL`, `EXPIRED`, `PURGE_DUE` or `CONVERTED`. | **Departure** from the owner's wording "status TRIAL": a third status would have to be taught to every `Status != TenantActive` check (identity's `liveError`, RLS-side readers and telephony), and one missed check locks trials out or lets expired ones in. The API and console still show "Trial". |
| DT-13 | **The company name is collected before Google and stored in the single-use OAuth state.** Nothing is created until the callback. | A two-step "finish sign-up" form after Google: a pending-sign-up table and a second secret, for no extra protection. |
| DT-14 | **One trial per Google subject and per canonical mailbox, ever.** Both are digests kept in `tenant_trials`, and they survive conversion. | Per email only: `a.b+x@gmail.com` variants would give unlimited trials. |
| DT-15 | **The trial's concurrent-call limit is enforced in telephony Screening from the database, not in licensing's counter** (D6). | In licensing: its spec says licence state carries no tenant data and counts per installation. |
| DT-16 | **An existing person's email is answered explicitly ("already exists, sign in").** | A neutral answer: the oracle concern of D-83 does not apply, because only the owner of that verified Google mailbox can get this answer about it. |
| DT-17 | **No CAPTCHA.** | A CAPTCHA: a new dependency and a third party, while Google sign-in already blocks unattended account creation. |
| DT-18 | **Reminder emails at 3 days and at expiry go through the existing `Mailer` port** (the invitation path). | No reminder: a surprise suspension makes a support call. |

## D1. The sign-up flow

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

## D2. The privileged creation path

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

## D3. Schema (0048, 0049, 0050; renumbered from the provisional 0041-0043 by D-100)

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

## D4. Trial lifecycle and the sweeper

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

## D5. Limits enforcement outside identity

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

*Implementation note (2.1).* `FOR KEY SHARE` orders only writers that
lock the row `FOR UPDATE` first, as the lifecycle writers in D7 do; a
plain `UPDATE` of non-key columns does not wait for it. The port's
comment says so, and `TestTenantLimits_LifecycleWriterWaitsForReader`
pins it. The read also refuses a transaction whose `app.tenant_id` is
not the tenant asked for, because under RLS such a transaction sees no
row and would read "no limits" (fail open).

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
- **Fraud guard values at creation (D-85).** A trial's
  `tenant_outbound_policies` row gets:
  - a daily cap of 0 (no cap) — rated spend is irrelevant while paid
    routes are refused;
  - the anomaly threshold lowered to 5 calls in 10 minutes;
  - business hours left at the default.

  On approval, the platform administrator sees the policy in the Trials
  view and may tighten it. Approval does not loosen the policy by
  itself.

*Implementation note (2.4).* The trial is read in placement's resolution
transaction (`FOR KEY SHARE`, as for extensions) and applied by the pure
rule `domain.TrialOutboundCandidates`, after registration and before the
class check, the fraud guard and any reservation. "The matched route has
`cost_per_minute > 0`" is applied per candidate: a paid route is skipped
while a free route to the same number remains, and the call is refused
only when none is left. Either way the trial spends nothing; the free
route is the one it is allowed. An international number is refused even
over a free route. `CreateTrunk` reads the trial in its insert
transaction, so nothing is written or audited on refusal. An unreadable
trial refuses both (fail closed). The RPC texts are "Outbound calls need
approval during your trial" and "Carrier trunks need approval during
your trial" (`FailedPrecondition`). The fraud-guard row was already
written at creation by task 1.2 (`TestCreateTrialTenant_CreatesAllRecords`
asserts cap 0 and 5 calls in 600 s).

*Every path to a trunk (2.4 follow-up, PR #69 review).* The same rule
(`trialRouting`) also runs on a desk phone dialling out (refused
`RefusalForbidden`) and on a flow's external destination (refused
`ivr_external_refused`), each in its own resolution transaction and
before any reservation. `CreateTrunk`'s refusal is therefore not the only
control: a trunk a platform administrator puts into a trial, or an
approval withdrawn later, cannot open paid or international calling. The
two signals stay what they are elsewhere: a route's cost is set by the
tenant, and "international" means a leading `+` (D-82), so `00…` counts
as national; both are bounded by the trial having no trunk of its own.

*Desk phones screened like click-to-call (owner-approved, 2026-12-31).*
Before this, a desk phone dialling out applied neither its extension's
outbound class nor the tenant's fraud guard, and its carrier spend was
never recorded, so the spend caps did not see it. Now `resolveDeskPhoneCall`
runs, before any reservation, the trial rule, then `checkOutboundClass`,
then `checkFraudGuard` (blocked prefixes, suspension, spend caps,
anomaly counting), refusing `RefusalForbidden`; and it rates the trunk
leg from its own answer (`watchUsage`, as flows do). Emergency passes
all of them. Consequence for existing installations: a NATIONAL-class
extension's desk phone can no longer dial international form, exactly as
click-to-call already refused it; an administrator raises the class
where needed.

## D6. Concurrent calls in telephony Screening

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

*Implementation note (2.1).* telephony-core's application layer holds no
database transaction (only its postgres adapter does), so its
`TenantCallLimit` port carries none: the composition root reads the cap
in its own short tenant transaction. A conversion only removes the cap,
so the worst a race does is refuse one setup by a cap just lifted. The
advisory lock, the count and the insert above stay in one transaction,
in telephony's postgres adapter (2.3).

**Risk:** the call row must be inserted in the lock's transaction. Where
today's code inserts the call before screening, the count includes it
and the comparison becomes `count > limit`. Task 2.3 pins this with the
concurrent-setup integration test.

*Implementation note (2.3).* The call row is saved before Screening
(it must exist for the outbox and the correlation registry), so counting
live rows would count calls still in screening and calls about to be
refused. Instead a call is counted once it is **admitted**: telephony's
postgres store (`CallAdmissions.AdmitUnderLimit`) takes
`pg_advisory_xact_lock(hashtextextended('telephony.tenant_calls:' ||
tenant, 0))`, counts the tenant's calls with `limit_admitted_at` set and
not `Terminated` (index `calls_live_by_tenant`, migration 0049), and under
the limit stamps this call's `limit_admitted_at`, all in one
transaction. So the comparison stays `count >= limit`, a refused call
never holds a slot, and an ended call frees its slot when its state is
saved. Only calls of a tenant with a cap are ever stamped. The refusal
uses the reason `tenant_limit` on both paths: inbound is refused
`RefusalUnavailable`; placement returns `ErrCallRefused` with that
reason, mapped to console text in 2.5. An unreadable cap, or a cap with
no admissions store wired, refuses the setup (fail closed) with the
reason `tenant_limit_unchecked`: a refusal, not an error, so placement
does not count it against a trunk.

*Slots never leak (2.3 review).* A stamped call holds its slot until it
is saved `Terminated`, and the API does not close the rows of calls it was
running when it stopped (LLD-01 §22). So each stamp also carries the
process run that made it (`limit_admitted_boot`, a UUID drawn when the
store is built), and only the current run's stamps count: a restart or
deploy frees every slot the previous run left open, with no cross-tenant
write. This assumes one API process per installation, as the licence's
in-memory channel counter already does. Within a run, a setup that fails
after admission releases its stamp (`ReleaseAdmission`). The one residue
is a call whose final save fails as it ends: its slot is held until the
next restart. Every non-emergency setup now costs one short tenant
transaction to read the trial row, even for a tenant without a trial;
accepted, as it is the price of reading the cap at all.

## D7. Expiry, retention and purge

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

## D8. Audit and events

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

## D9. Domain lists

`identity/domain/disposable_domains.txt` is embedded with `//go:embed`.
It holds a curated list of about 200 of the most common disposable-mail
domains, maintained in-repo. Its header records where each entry came
from. The effective block-list is `(seeded ∪ blocked_domains) \
unblocked_domains`. Matching lowercases the email's domain, then tests
it and each parent domain (`a.b.c` tests `a.b.c`, `b.c` and `c`) against
the sets. `gmail.com` is never on the seeded list, and a test asserts
that. The allow-list is checked first: when it is not empty, a domain
that is not on it is refused, whatever the block-list says.

## D10. API and console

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

## Risks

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
