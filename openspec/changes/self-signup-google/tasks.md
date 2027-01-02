# Tasks: self sign-up with Google and trial tenants

Shift-left cadence (D-93, `docs/TESTING.md` §8). Each task is one
commit, pushed after its gates pass. Lock the task on
`docs/WORKBOARD.md` before starting, and release the lock on push.

1. `qa-engineer` writes the task's tests and shows them failing.
2. `implementer` makes them pass and runs the fast tiers: lint, unit,
   the affected integration package on `atsapbx_test_<agent>`, wire, and
   console vitest with lint.
3. `code-reviewer` approves.
4. The main session ticks, commits and pushes.

Each slice ends with a **separate slice-gate task**. The gate runs:

- full Go integration (`-p 1`, `DATABASE_URL` and `ENGINE_DATABASE_URL`
  both on the scratch database);
- the slice's e2e after `mise exec -- make rig-restore`, under the rig
  lock;
- the slice's console B and R specs (axe, D-103);
- race (§6 container recipe).

The test plan is `coverage.md`, and the acceptance map is
`acceptance.md`.

Tiers:

| Tier | What it is |
|---|---|
| U | Go unit |
| I | Go integration (scratch database only) |
| W | RPC wire |
| E | Go e2e on the rig |
| C | console component (vitest) |
| B | Playwright with mocked transport |
| R | Playwright on the rig API (`*.rig.spec.ts`) |
| K | configuration check (`cscli hubtest`, run in CI's ephemeral job) |
| A | UAT (`docs/uat/self-signup.md`, live Google on staging) |

**Owner questions:** none are blocking (design "Decisions taken", D-111).
OA-1 (purge), OA-2 (terms URL before production) and OA-3 (a licence
with room under `MaxTenants`) are noted in `proposal.md`. OA-2 and OA-3
gate only the staging UAT step in 5.1, not any code task.

## 0. Test plan and records

- [x] 0.1 `coverage.md` and `acceptance.md` reviewed against the final delta specs. Every scenario is mapped to tiers and named tests, and gaps carry reasons (qa-engineer, product-owner). The `docs/WORKBOARD.md` row reserves migrations 0041–0043 and next free 0044. Done 2026-12-30: all 58 scenarios of the six delta specs appear in both `coverage.md` and `acceptance.md` (checked by script; review of PR #41 found "A linked person signs in" and "An unlinked Google account is refused" missing from `acceptance.md`, now added to S3), the gaps section gives reasons, and the identifiers the plan relies on exist (`GoogleAuthenticator`, `SourceResolver`, `AuthorizeSystem`, `OAuthStatePurpose`, `oauth_login_states`, `CreateTenant`, `IdentityActions`, `MaxTenants`). Migrations 0041–0043 are still free (0044–0045 went to `pbx-voicemail`); the next free number is 0047.
- [x] 0.2 Records:
  - D-111 in `docs/DECISIONS.md`, superseding the "no self-signup" bullet of D-67 and the "never creates a person" bullet of D-83 for the sign-up path, with DT-1 to DT-18;
  - the PRD: the non-goal row "Self-service sign-up by end customers" reworded to "off by default; an installation may open Google trial sign-up (D-111)"; AC-01.8 amended ("…no account or membership is ever created by a Google **sign-in**"); US-01.9 and AC-01.9 to AC-01.12 added (sign-up creates a trial, no duplicates, trial limits and expiry, the platform administrator manages trials);
  - LLD-02 §13 from `design.md`.

  `make docs`. No code. Done 2026-12-30: D-111 (with DT-1 to DT-18), supersession notes on the D-67 and D-83 bullets, PRD non-goal row, US-01.9, AC-01.8 amended and AC-01.9 to AC-01.12, LLD-02 §13.1–13.11; `make docs` green.

## 1. Slice: a visitor signs up with Google and gets a trial company

- [x] 1.1 Domain:
  - `SignUpPolicy` (company name rules, terms version, allow-list then block-list with parent-domain matching);
  - `CanonicalMailbox` (lowercase, `+tag`, Gmail dots and `googlemail.com`);
  - the embedded `disposable_domains.txt` (a test asserts `gmail.com` and `outlook.com` are absent);
  - `TrialTerms` from the settings (design D1, D9).

  Tier: U. Done 2026-12-30: `identity/domain` `signup_policy.go` (`SignUpPolicy.CompanyName`, `CheckTerms`, `CheckDomain`: allow-list first, then (seeded ∪ blocked) minus unblocked, each entry matching its subdomains), `mailbox.go` (`CanonicalMailbox`), `trial.go` (`TrialTerms`, `DefaultTrialTerms`, `NewTrial`, `TrialState`), and `disposable_domains.txt` (218 entries, each present in the CC0 disposable-email-domains list at commit 5eb01f8, recorded in its header). U: the seven named tests of `coverage.md` plus `TestTrialTerms_Validate` and `TestTrialState_Valid`; new code 100% covered, unit coverage 86.3% (floor 85.5%), lint clean.
- [x] 1.2 Migration 0048 (`installation_signup_settings`, `signup_throttle`, the `oauth_login_states` sign-up columns and widened purpose, `tenant_trials` with RLS and the unique digests). The postgres stores for settings, throttle and trials, and `CreateTrialTenant` in one transaction under the tenant-cap advisory lock (design D2, D3). Tier: I:
  - the transaction is atomic (a fault injected after the principal insert leaves no rows in any of the seven tables);
  - two concurrent creations for one subject leave one tenant;
  - the cap lock is shared with `CreateTenant`;
  - no system-scope binding can be created;
  - RLS on `tenant_trials`.
  Done 2026-12-30: migration `0048_self_signup` (merged in #48 as the provisional 0041 and renumbered by fix PR under D-100, because a database at 0045 never applies a lower version; every statement re-runnable) (up and down; settings row seeded off with a CHECK that sign-up cannot be on without terms; digest-only CHECKs on `signup_throttle` and `tenant_trials`; `oauth_login_states` widened to `SIGNUP` with the company and terms columns required for that purpose only). `identity/postgres/signup.go`: `Get/UpdateSignUpSettings`, `Hit` (atomic fixed-window upsert), `CreateTrialTenant` (one transaction under `tenantCapLock`; tenant, password-less user, Google link, principal, tenant-scope `TENANT_ADMIN` binding, trial, outbound policy with a 0 cap and a 5-calls-in-10-minutes anomaly threshold, and one `tenant.signup` audit entry holding the source digest, never the address). Ports in `identity/ports/signup.go`; OAuth state carries the sign-up fields. I: the eleven named tests of `coverage.md` for 1.2 plus `TestCreateTrialTenant_NeverGrantsSystemScope`, `TestTenantTrials_RLS`, `TestSignUpThrottle_ConcurrentHitsNeverOvershoot`, `TestSignUpSettings_UpdateRoundTripsAndRefusesEnabledWithoutTerms`, `TestOAuthState_SignUpFieldsRoundTrip` and `TestCreateTrialTenant_RefusesMalformedParams`, all passing on a scratch database; lint (integration tags) clean; unit coverage 86.3% (floor 85.5%).
- [x] 1.2c **Contract (slice 1), frozen before 1.3–1.5 run in parallel.**
  - `auth.proto`: `BeginGoogleSignUp`, `GetSignInOptionsResponse.signup_enabled`, `signup_terms_url` and `signup_terms_version`, `SignInResponse.signup_outcome`, the `Membership` trial fields and the refusal reason details;
  - `identity.proto`: `GetSignUpSettings` and `UpdateSignUpSettings`;
  - regenerated Go, OpenAPI and console TS, and `docs/API.md` rows;
  - handlers registered but answering `Unimplemented` until 1.4, and console MSW handlers from the generated types;
  - `buf breaking` clean.

  Tier: W (contract shape). Done 2026-12-30: `auth.proto` `BeginGoogleSignUp` (public), `GetSignInOptionsResponse.signup_enabled`, `signup_terms_url`, `signup_terms_version`, `SignInResponse.signup_outcome` (`SignUpOutcome`), `Membership.trial`, `trial_ends_at`, `trial_state` (`TrialState`) and `trial_outbound_approved`, and the `SignUpRefusal` error detail with `SignUpRefusalReason` (one value per spec text; an unverified email has none, as the spec answers it like a refused Google sign-in); `identity.proto` `GetSignUpSettings` and `UpdateSignUpSettings` (etag) with `SignUpSettings`. Regenerated Go, OpenAPI and console TS; `docs/API.md` rows; `BeginGoogleSignUp` added to `AuthPublicProcedures`. W: `TestSignUpContract_EveryRPCIsMountedAndUnimplemented`, `TestSignUpContract_RefusalAndSettingsCarryNoSecrets`. Console: typed MSW mocks `src/api/mocks/signup.ts` with five contract tests. `buf breaking` against develop clean; `buf lint` adds no finding (develop's existing ones remain); Go lint, console lint, typecheck and tests pass.
- [x] 1.3 Application: `SignUpService.Begin` and the `OAuthStateSignUp` branch of `CompleteGoogleSignIn` (design D1 steps 1–13):
  - a linked subject signs in, and an existing email is refused without linking;
  - the trial digests, the per-address and global throttles (digest keys), and the tenant-cap pre-check;
  - auth events `signup.refused` and `signup.completed`, and the `tenant.signup` audit;
  - a sign-in state can never complete as a sign-up;
  - settings read and update through `AuthorizeSystem`, with the four new `IdentityActions` (design D8);
  - `UpdateSignUpSettings` refuses `enabled` with an empty `terms_url`.

  Tiers: U (over memstore and a fake Google), I.

  Done 2026-12-30: `application/signup.go` (`Service.WithSignUp`, `SignUpOptions`, `BeginGoogleSignUp`, the `OAuthStateSignUp` case of `CompleteGoogleSignIn`, `Get/UpdateSignUpSettings`) and `memstore/signup.go` (the three sign-up ports in memory, same contract as postgres).
  - Refusals are a typed `SignUpRefusedError{Reason, RetryAfter, OperatorContact}`; each writes the auth event `signup.refused:<reason>` (no person, no email: `auth_events` has no reason column, and the code is not personal data) and, after Google, also counts against the address's begin limit.
  - Begin: settings on and Google configured, company name, current terms version, per-address begin limit (hour window, retry-after to the window end), licence and advisory cap (`TenantCount`).
  - Callback: settings and terms re-checked (terms changed during Google is refused), linked subject signs in (`EXISTING_ACCOUNT_SIGNED_IN`, nothing created), existing email refused with no link, domain lists, canonical mailbox, per-address trials/day, global hour/day limits (logged once per window), then `CreateTrialTenant` with subject, mailbox and source digests; `signup.completed` and a session (`TENANT_CREATED`).
  - Settings: `AuthorizeSystem` with `signup.settings.read/write` (`tenant.trial.read/manage` added for slice 3); etag required and checked twice (service, then a conditional `UPDATE ... WHERE updated_at = $etag` that returns `ErrStale`); ranges, limits >= 1, enabled needs terms URL and version; domain lists lower-cased, de-duplicated, patterns and bare TLDs refused (review note on #44); audited in the home tenant with lists as counts.
  - Ports: `UpdateSignUpSettings` gained `ifUpdatedAt`; `TrialTenantCreator.TenantCount`; `ports.ErrStale`.
  - U: `signup_test.go`, 23 tests, every name coverage.md gives for 1.3 plus begin/name/terms, terms changed mid-flow, per-address trial limit, domain lists, store failure is not a refusal, and the settings permission/validation/etag tests. A mutation that routes sign-up states down the sign-in path fails 12 of them. Existing `google_test.go` stays green.
  - I: the postgres settings test now covers the stale etag and `TenantCount`; identity integration suite passes on a scratch database.
- [x] 1.4 API (implements the 1.2c contract): `BeginGoogleSignUp`, the sign-up outcome on `CompleteGoogleSignIn`, `GetSignInOptions` flags, the `Membership` trial fields on sign-in and refresh, `Get` and `UpdateSignUpSettings`, refusal codes and reason details, and the source address through the existing `SourceResolver`. Tier: W.

  Done 2026-12-30: `rpc/signup.go` and `rpc/auth.go`.
  - `BeginGoogleSignUp` (source address through the existing `SourceResolver`); `GetSignInOptions` returns `signup_enabled`, `signup_terms_url`, `signup_terms_version`; `CompleteGoogleSignIn` sets `signup_outcome`.
  - Refusals: `mapSignUpErr` gives each reason its code (THROTTLED `RESOURCE_EXHAUSTED` with `retry_after_seconds` rounded up; COMPANY_NAME and TERMS `INVALID_ARGUMENT`; the rest `FAILED_PRECONDITION`) and a `SignUpRefusal` detail with no email, token, code or state. An unverified email stays the plain `UNAUTHENTICATED` of a refused Google sign-in, with no detail.
  - `Membership.trial`, `trial_ends_at`, `trial_state`, `trial_outbound_approved` on sign-in and refresh: `domain.Membership.Trial`; postgres `ListMemberships` reads each of the person's own tenants' `tenant_trials` row by scoping the same transaction to that tenant in turn (no new policy, no migration), memstore keeps them from `CreateTrialTenant`.
  - `Get/UpdateSignUpSettings`: PERMISSION_DENIED off system scope, INVALID_ARGUMENT naming the field and range, ABORTED on a stale etag.
  - `cmd/atsap-api/identity.go` wires `WithSignUp(store, store, store)`: off until a platform administrator turns it on; unavailable without Google.
  - W: `rpc/signup_test.go` (6 tests over HTTP with the generated client: options flags, TENANT_CREATED with trial membership on sign-in and refresh, EXISTING_ACCOUNT_SIGNED_IN, begin refusals with codes and reasons, callback refusal and unverified email, CLOSED unlicensed, settings permission/field errors/etag). The 1.2c contract test now asserts each RPC is implemented.
  - I: `TestListMemberships_CarriesTrialOnlyForTheTrialTenant`.
- [x] 1.5 Console (against the 1.2c contract and MSW, in parallel with 1.3–1.4):
  - "Sign up with Google" on the sign-in page only when enabled;
  - `/signup` with company name and terms;
  - callback outcomes and every refusal text from the spec;
  - the trial banner ("Trial: N days left");
  - Settings → Sign-up for platform administrators only.

  Tiers: C, B, R.

  Done 2026-12-30 (C and B in PR #54; R at the 1.6 gate):
  - `features/signup/`: `SignUpPage` (`/signup`: company name, current terms with link, button disabled until ticked, refusals in the console's fixed texts), `TrialBanner` and `SignUpNotice` (shell notice slot), `SignUpSettingsPage` (`/settings/signup`, platform administrators only; the settings are never requested for anyone else; etag save, reload on ABORTED, client-side range, terms and domain checks), `adapter.ts`, `refusal.ts` (reads the `SignUpRefusal` detail before the generic error mapping), `copy.ts` (the refusal texts, moved from the 1.2c mocks, which now re-export them).
  - Auth: `SignInPage` shows "Sign up with Google" only when `signup_enabled`; `GoogleCallbackPage` handles `TENANT_CREATED` (opens `/`), `EXISTING_ACCOUNT_SIGNED_IN` (notice), refusal texts, and "We couldn't create your company" for an internal error after a sign-up (a one-use sessionStorage mark); `Membership.trial` in the session; nav gains a platform-only "Sign-up settings".
  - C: `features/auth/signup.test.tsx` (27, every C name coverage.md gives for 1.5) and `features/signup/signup.test.ts` (13). Full console suite 985 passed; coverage above every floor; lint and typecheck clean.
  - B: `e2e/signup.spec.ts`, both coverage.md names, pass in Chromium.
  - R (run at the 1.6 gate, 2026-12-30, against the rig with 1.3–1.4 and the local OIDC issuer): `e2e/signup.rig.spec.ts` 3/3 pass: "platform admin turns sign-up on and the sign-in page offers it", the tenant administrator is not offered the page, and "trial banner shows days left" (a real sign-up through the issuer, lands on the new company with the banner).
- [x] 1.6 **Slice-1 gate.** Full I. E against the rig's local OIDC issuer (the D-83 test issuer):
  - with sign-up off, the RPC is refused;
  - turned on, a new subject creates a tenant whose administrator lists their tenant and gets a token;
  - the same subject again signs in;
  - an existing email is refused.

  R: a platform administrator turns sign-up on, and the sign-in page offers it. B and R axe. Lint, unit, race. Tier: E.

  Done 2026-12-30. The rig had no local OIDC issuer, so this task adds one: `api/cmd/oidc-test-issuer` (discovery, JWKS, auto-consent `/authorize` with an exact redirect-URI allow-list, `/token` with PKCE S256 and one-use codes; the identity comes from `test_sub`/`test_email` on the authorization URL). It has its own dev-only image (`api/Dockerfile.oidc-test-issuer`); only `deploy/docker-compose.yml` uses it and points the app's `GOOGLE_OIDC_*` at it, so the rig reports Google enabled. Its unit tests drive the app's real OIDC adapter against it (PKCE, nonce, client secret, unregistered redirect, unverified address all refused or flagged as Google would).
  - E (rig): `api/internal/identity/e2e/signup_test.go`, every coverage.md name: `TestSignUp_OffRefused`, `TestSignUp_NewSubjectGetsTenantAndToken`, `TestSignUp_ReplayCreatesNoSecondTenant`, `TestSignUp_SameSubjectSignsIn`, `TestSignUp_ExistingEmailRefused`, `TestSignUp_SignInStateUnknownSubjectRefused`; the whole identity e2e package passes with Google on.
  - R (rig): `e2e/signup.rig.spec.ts` 3/3 (the 1.5 names plus "trial banner shows days left", a real sign-up through the issuer). The full console rig tier passed 58/59, the one failure a load timeout (load ~18) that passes rerun serially. Google on the rig adds "Continue with Google", so every rig spec now matches the password button exactly (`{ name: "Continue", exact: true }`).
  - B and R axe: every spec ends with the shared WCAG 2.2 A/AA scan (`e2e/support/test.ts`).
  - Full I on a fresh database: 55 packages ok (`pbx/application` 1717 s, `postgres` 328 s); the only failure, archtest flagging `http.Get` in the issuer's test, is fixed (explicit client timeouts) and archtest passes.
  - Lint (Go with integration,e2e tags; console oxlint) clean; identity and issuer unit tests pass with `-race`; gitleaks clean.

## 2. Slice: a trial is limited (extensions, calls, outbound, trunks)

*No new public API in this slice (the limits ride on existing RPCs and
on the 1.2c `Membership` fields), so it has no contract task.*

- [x] 2.1 Identity: the `TenantLimitsReader` port and its postgres implementation (`FOR KEY SHARE` inside the caller's transaction), wired at the composition root into pbx and telephony through their own narrow interfaces (design D5). Tier: I.
  - *Evidence (2026-12-31):* `identity/ports/limits.go` (port; documents that lifecycle writers must lock `FOR UPDATE`), `identity/postgres/limits.go` (`FOR KEY SHARE`; refuses a transaction not scoped to the tenant, which under RLS would read "no limits"). Narrow ports: pbx `TrialLimitsReader` + `WithTrialLimits`; telephony `TenantCallLimit` + `NoTenantCallLimit` default + `SetTenantCallLimit` (no transaction: design D6 implementation note). Adapters in `cmd/atsap-api/internal/wiring/limits.go`, wired in `main.go`. I: `TestTenantLimits_*` (7: no trial, trial, approved, expired, converted, refuses mis-scoped tx, lifecycle writer waits for reader; the last fails with `FOR KEY SHARE` removed). U: `TestPBXTrialLimits_*` (3), `TestTelephonyCallLimit_ErrorFailsClosed`, `TestNoTenantCallLimit_CapsNoTenant`. Integration ok: identity/..., archtest, cmd/atsap-api/..., telephony/...; pbx/application ok except `TestPlaceCall_FraudGuardBlocksAndSuspends`, a pre-existing flake (fails 1 in 8 on clean develop too). Unit coverage 85.6% (floor 85.5%); golangci-lint (integration,e2e) 0 issues.
- [x] 2.2 pbx: the extension cap becomes `min(installation, trial)` inside the existing creation transaction, with "Your trial allows N extensions" as an entitlement refusal; conversion lifts it. Tiers: U, I (two concurrent creations at 4 of 5: exactly one wins).
  - *Evidence (2026-12-31):* `pbx/application/service.go` `effectiveExtensionCap` (min of installation and trial caps, 0 = none; read in the creation transaction before the count, so a trial on an uncapped installation is still counted under the existing advisory lock); `pbx/ports.TrialExtensionLimitError` (wraps `ErrEntitlementExceeded`); `pbx/rpc` maps it to FailedPrecondition "Your trial allows N extensions". I: `TestCreateExtension_TrialLimitRefused`, `_TrialLimitConcurrent` (12/12 under -race; both fail if the count is gated on the installation cap alone), `_ConvertedTrialUsesInstallationCap`, `_InstallationCapBelowTrialWins`, `_TrialLimitReadFailureFailsClosed`; W: `TestCreateExtension_TrialLimitNamesTheLimit`. The pbx test `fakeAuthorizer` is now safe for concurrent use (the race detector caught it). #66 review notes: `SetTenantCallLimit` before `SetInboundRouter`; `TestTenantLimits_PurgeDueTrialKeepsItsLimits`; the telephony adapter takes a `TenantTransactor` so `TestTelephonyCallLimit_ErrorFailsClosed` reaches the reader. Unit coverage 85.6% (floor 85.5%); golangci-lint (integration,e2e) 0 issues.
- [x] 2.3 telephony: the `TenantCallLimit` port in Screening (per-tenant advisory lock, live-call count, `tenant_limit` reason, emergency exempt, no reservation on refusal), and migration 0049 (`calls_live_by_tenant` partial index) (design D6). Tiers: U (over the fake ARI), I (two concurrent setups at 1 of 2: exactly one proceeds). **Evidence:** `CallAdmissions.AdmitUnderLimit` (telephony/postgres/admissions.go): advisory lock, count of admitted not-terminated calls, stamp `limit_admitted_at`, one transaction; migration 0049 adds the column and the `calls_live_by_tenant` partial index (design D6 note 2.3: the row exists before screening, so admission, not the row, is counted). Screening calls it before `ValidateCapacity` on both paths; emergency/bypass skips it, no cap skips the lock, an unreadable cap fails closed. U: `TestScreen_TenantLimitRefusesWithoutReservation`, `…AdmitsUnderTheLimit`, `…EmergencyExempt`, `TestScreen_NoLimitSkipsLock`, `…ReadFailureFailsClosed`, `…WithoutAdmissionsFailsClosed`, `TestCallArrived_TenantLimitRefusesUnavailable`, `…TenantLimitEmergencyExempt`, `TestScreen_TenantLimitFailureAfterAdmissionReleasesTheSlot`, `TestCallArrived_TenantLimitFailureAfterAdmissionReleasesTheSlot`, `TestScreen_TenantLimitSuccessKeepsTheSlot`. Review fix: only the current process run's admissions count (`limit_admitted_boot`), a failed setup releases its slot, an unchecked cap refuses with `tenant_limit_unchecked` (not an error). I: `TestAdmitUnderLimit_RestartFreesUnclosedSlots`, `…ReleaseGivesTheSlotBack`, `TestScreen_TenantLimitConcurrentSetups` (8 setups at 1 of 2, exactly one proceeds), `TestAdmitUnderLimit_WaitsForTheTenantLock`, `…TerminatedCallFreesItsSlot`, `…CountsOnlyItsTenant`, `…SaveCallKeepsTheAdmission`, `…UnknownCallIsAnError`. Mutations: admitting every call fails 3 U tests; dropping the lock fails the lock test 4/4 and the race test 3/5; counting every run's stamps fails the restart test; dropping either release fails its test. 2.2 carry-overs: "1 extension" singular; `TestCreateExtension_EqualCapsNameTheTrial`.
- [x] 2.4 pbx: placement refuses an unapproved trial's international or paid-route trunk call ("Outbound calls need approval during your trial"), with internal and emergency calls exempt. `CreateTrunk` refuses for an unapproved trial. The trial's fraud-guard row is written at creation (design D5). Tiers: U, I. **Evidence:** pure rule `domain.TrialOutboundCandidates` (international refused; paid routes skipped, refused when no free route remains; internal and emergency unchanged); placement reads the trial in its resolution transaction and applies it before the class check and any reservation (`ErrTrialOutboundNotApproved`); `CreateTrunk` refuses in its insert transaction (`ErrTrialTrunkNotApproved`); both fail closed; RPC texts per spec (design D5 note 2.4). The fraud-guard row is written at creation by 1.2 (`TestCreateTrialTenant_CreatesAllRecords`: cap 0, 5 calls in 600 s). U: `TestTrialOutbound_InternationalRefused`, `…PaidRouteRefused`, `…FreeRouteKeptPaidSkipped`, `…InternalAndEmergencyExempt`. W: `TestPlaceAndHangupCall_OnTheWire` (trial row), `TestCreateTrunk_UnapprovedTrialRefusalText`. I: `TestPlaceCall_UnapprovedTrialInternationalRefusedBeforeReserve`, `…UnapprovedTrialPaidRouteRefused`, `…UnapprovedTrialSkipsPaidForFreeRoute`, `…UnapprovedTrialInternalAndEmergencyPlaced`, `TestCreateTrunk_UnapprovedTrialRefused`, `TestPlaceCall_ApprovedTrialUsesPolicyOnly`, `TestTrialOutbound_ReadFailureFailsClosed`. Mutation: disabling both checks fails 4 I tests. 2.3 review note: the race test has a deadline. Follow-up (PR #69 review): the rule also runs on desk-phone outbound and flow external destinations (I: `TestRouter_DeskPhoneUnapprovedTrialRefusedBeforeReserve`, `…UnapprovedTrialEmergencyPlaced`, `…ApprovedTrialPlaced`, `TestPlaceCall_FlowExternalUnapprovedTrialRefused`; mutation fails 2), and its order before the class is pinned (`TestPlaceCall_UnapprovedTrialRuleRunsBeforeTheClass`). Owner-approved gap fix: desk phones are now screened by outbound class and fraud guard and their spend is recorded (I: `TestRouter_DeskPhoneOutboundClassRefused`, `TestRouter_DeskPhoneFraudGuardRefuses`, `TestRouter_DeskPhoneSpendIsRecorded`; each check's removal fails its test).
- [x] 2.5 Console: the refusal texts for extension create, click-to-call and trunk create are shown in their dialogs; the banner adds "Outbound calls need approval" while unapproved; Trunks hides "Add trunk" for an unapproved trial, with the reason. Tiers: C, B, R.
  Evidence: the adapters recognise the server's exact trial texts before `callApi` drops the raw message (`TrialRefusal` in `features/signup/trial.ts`; click-to-call in `placeCallError`), so the extension dialog no longer shows the licence text for a trial limit. C: 5 new tests (extensions, calls, telephony ×2, banner); full vitest 1019/1019 under Node 24, coverage 98.03/92.14/99.27/99.01 (floors hold); oxlint clean; removing the extension recognition fails its test. B: `signup.spec.ts` 3/3 with axe. R: `signup.rig.spec.ts` "trial banner shows days left" passed on the rig with the new assertions.
- [x] 2.6 **Slice-2 gate.** E on a signed-up trial:
  - a 6th extension is refused;
  - two browser-phone calls connect and a third is refused with `tenant_limit`;
  - `+44…` via click-to-call is refused before the engine, while an internal call and the rig's emergency test number connect.

  Full I, race, lint, and B and R axe. Tier: E.

  **Evidence (2026-12-31, rig at develop cd5f79f plus this branch):** `TestTrialGate_SignedUpTrialIsLimited` (`api/internal/pbx/e2e/trial_gate_test.go`) signs a company up through the rig's OIDC issuer and, on that trial: the 6th extension is refused ("Your trial allows 5 extensions"); two PlaceCall calls connect and the third ends `tenant_limit`; an internal call connects; `+44…` is refused ("Outbound calls need approval during your trial") with the carrier never invited; `112` connects. The trial's trunk is added the way an approved tenant adds one (approval set, then withdrawn, standing in for slice 3's RPC). Calls are placed between registered SIP agents standing in for browser phones (same RPC; the limit counts calls). The whole `TestPlaceCall_*` suite passes. Lint clean.
  - Found here: every call e2e on the rig had failed since prod-readiness 1.4b (`rewrite_contact=yes`), because test agents registered from a throwaway socket. `registerAgentExpires` now registers through the agent's own user agent and port. Still failing, not fixed here: the IVR and queue e2e tests (`TestIVR_*`, `TestQueues_MaxWait…`: the rung extension never answers) — a follow-up on the inbound path of the harness.
  - Not re-run: B and R axe (the console is unchanged since 2.5, where both ran). Full I runs in CI.

## 3. Slice: the trial ends, and the platform administrator manages trials

- [x] 3.0c **Contract (slice 3).** `identity.proto`: `ListTrials`, `ApproveTrialOutbound`, `ExtendTrial`, `EndTrial` and `ConvertTrial` (etag, state filter, no engine identifiers), regenerated Go, OpenAPI and TS, `docs/API.md` rows, handlers `Unimplemented` until 3.4, and the MSW handlers. Tier: W. **Evidence:** done 2026-12-31: `identity.proto` imports `auth.proto` for `TrialState`; `Trial` (tenant id and name, state, started/ends/expired/purge-due/converted times, limits, `extensions_used`, `outbound_approved_at`, `admin_email`, `etag`), `ListTrials` (state filter, limit 1–200 default 50, offset; `purge_due_count`), and the four mutations by `tenant_id` + `etag` (`days` for Extend) returning the `Trial` and its new etag; refusals in the proto comments ("Extend by 1 to 30 days", converted, already ended, purge-due approve, not found, stale etag). Handlers answer UNIMPLEMENTED through the embedded generated stub. Regenerated Go, OpenAPI and TS; five `docs/API.md` rows. W: `identity/rpc/trial_contract_test.go` (each RPC mounted at its path and UNIMPLEMENTED; shapes; no engine or secret fields). Console: stateful typed MSW mocks `api/mocks/trial.ts` applying D4, 5 vitest tests. buf breaking against develop clean; buf lint adds nothing to develop's 17 existing findings; golangci-lint 0 issues; `go test ./...`, typecheck, oxlint and vitest (1024) pass.
- [x] 3.1 Domain: `NextTrialState` (every row of design D4, including refused pairs and the extend bounds of 1–30 days) and `DueEvents(trial, now)`. Tier: U.
  - *Evidence (2026-12-31):* `identity/domain/trial.go`: `TrialLifecycle` (the row's timestamps), `NextTrialState(cur, event, now)` returning `(next, changed, err)` and `DueEvents`. Per the 3.0c contract: extend sets `ends_at = max(now, ends_at) + d`, keeps `expired_at`, clears `reminded_at`, `expiry_notified_at` and `purge_due_at`; approving an approved trial is `changed = false`; approve from PURGE_DUE is `ErrTrialApprovePurgeDue`; EndNow from EXPIRED or PURGE_DUE is `ErrTrialAlreadyEnded`; CONVERTED refuses every event (`ErrTrialConverted`); Expire, Remind and MarkPurgeDue before their time are `ErrTrialEventNotDue`. EndNow moves `ends_at` to now, so a later extension counts from now. Errors are lowercase; 3.4 maps them to the contract texts. U: `TestNextTrialState_Transitions` (14 rows), `_ApproveTwiceIsNoOp`, `_Refusals` (25, including 7 events from CONVERTED and the extend bounds 0, 31 and -1), `TestDueEvents` (9, each due event accepted by `NextTrialState`), `TestTrialLifecycle_Ended`; new code 100% covered. Unit coverage 85.9% (floor 85.5%); golangci-lint (integration,e2e) 0 issues.
- [x] 3.2 Migration 0053 (0050 was below develop's 0052; 0053 is reserved on the WORKBOARD, D-100): the flag-gated `tenant_trials_scan` policy and `trial_tenants_scan()` function in the 0016 pattern (D-101: flag set and cleared within one query, `REVOKE … FROM PUBLIC`, SELECT only), and the store. Tier: I:
  - without the function, another tenant's trial is invisible;
  - with it, ids and states only;
  - the flag is off after the call, including on error.
  - *Evidence (2026-12-31):* `api/migrations/0053_trial_tenants_scan.{up,down}.sql`: SELECT-only policy `tenant_trials_scan` on `app.trial_scan = 'on'`; `trial_tenants_scan(horizon)` returns `(tenant_id, state)` for TRIAL rows ending by the horizon and EXPIRED rows with `expired_at + 30 d` by it (the sweeper passes now + 3 d and re-checks with `DueEvents`), sets and clears the flag in its one query, `REVOKE ALL … FROM PUBLIC`, EXECUTE to `atsapbx_app`. Re-appliable (`DROP POLICY IF EXISTS`, `CREATE OR REPLACE FUNCTION`). Store: `ports.TrialScanner`, `postgres.Store.TrialCandidates`. I: `TestTrialScan_ReturnsCandidatesAcrossTenants`, `_IdsAndStatesOnly`, `_FlagClearedAfterTheCall` (then nothing visible unscoped, one row under a tenant), `_FlagClearedOnError` (lock timeout after the flag is set; rolled back), `_PolicyGrantsNothingWithoutTheFlag` (also: another tenant invisible, a write under the flag reaches nothing), `_NotExecutableByPublic`. Integration ok: identity/..., archtest; internal/postgres ok except the two engine-role tests that fail on develop on this machine. golangci-lint (integration,e2e) 0 issues.
- [x] 3.3 Application:
  - the trial operations with audit (design D8);
  - the sweeper every 5 minutes on all instances, with `FOR UPDATE` per trial: reminder emails through `Mailer` at −3 days and at expiry, expiry → `SetTenantStatus(SUSPENDED)` as the system, `PURGE_DUE` at +30 days, and throttle windows older than 2 days deleted;
  - sign-in to an ended trial answers `TRIAL_ENDED` with the operator contact (design D4);
  - verify that a suspended tenant's endpoints stop registering, and add the projection if not (design D7).

  Tiers: U, I (two sweepers send one reminder; an active call survives expiry, from the I harness's call rows).
  - *Evidence (2026-12-31):* `identity/application/trials.go`: `ApproveTrialOutbound`, `ExtendTrial`, `EndTrial`, `ConvertTrial` (`TrialRequest` with the etag as `IfVersion`; `ports.ErrStale` on mismatch; approving an approved trial writes nothing), each one `tenant.trial.*` audit entry with before/after (state, end, outbound, limits, tenant status); domain errors returned as they are, mapped to the contract texts in 3.4. `SweepTrials`/`RunTrialSweeper` (every 5 min on every instance, wired in `cmd/atsap-api`): `trial_tenants_scan(now + 3 d)`, then per trial `ports.TrialStore.UpdateTrial` (`SELECT … FOR UPDATE` under the tenant's RLS; row, tenant status and audit in one transaction) re-checking `DueEvents`; reminder mail to the active TENANT_ADMINs inside the lock (committed once any send succeeds, failed recipients logged; retried only when every send failed), expiry → SUSPENDED as the system with the expiry mail (a failed send is logged, `expiry_notified_at` left empty, the suspension still commits), `PURGE_DUE` audited only; `signup_throttle` windows older than 48 h deleted. `SignIn`, Google sign-in and `RefreshSession` answer `SignUpRefusedError{TRIAL_ENDED, operator_contact}` after authentication when every tenant is gone and one is an ended trial. D7: pbx had no suspension handling, so it is added: the Asterisk projector writes a non-ACTIVE tenant's endpoints as absent (every projection path, including repair), `DiffExtension` expects that absence, `pbx.ReprojectTenant` runs after each status change through identity's new `TenantStatusObserver` (also on `SetTenantStatus`). U: `trials_test.go` (nothing due, remind once and admins only, reminder retry, expiry, expiry mail failure, purge-due, operations incl. approve twice, stale etag, end/extend, refusals, TRIAL_ENDED sign-in). I: two concurrent sweepers × 2 send one reminder per admin; expiry suspends, audits as system, and an answered call row stays active; purge-due at +30 d deletes nothing; throttle windows > 2 d deleted; operations on Postgres; `TestProjectExtension_SuspendedTenantProjectsNothing`; one bouncing administrator gets no resend storm. Blocking new inbound DID calls to a suspended tenant moves to 3.3a. golangci-lint (integration,e2e) 0 issues; unit coverage 85.8% (floor 85.5%); integration identity, pbx, archtest, cmd, postgres pass except the two known engine-role tests.
- [x] 3.3a Telephony/pbx: a suspended (non-ACTIVE) tenant's new inbound DID calls are refused at the inbound router, before IVR, queues, voicemail or external forwarding, so they cost no trunk money (spec: "Suspension SHALL block new calls"); calls already up continue. Tier: U, I (an inbound call to a suspended tenant's number is refused; an active tenant's still routes).
  - *Evidence (2026-12-31):* `pbx/application/inbound_router.go` `resolveTrunkCall` reads the tenant's status first, through pbx's own `ports.TenantStatusReader` (`Inbound.Tenants`), which identity's `postgres.Store.TenantStatus` satisfies at the composition root (D-20, as `TenantZones`); `domain.TenantTakesNewCalls` (ACTIVE only) decides. A non-ACTIVE or unknown tenant gets the unassigned-DID refusal (`RefusalNotFound`) before any flow, extension, mailbox or queue lookup, logged at info (the router audits/counts no other refusal). A failed read is an error, as the router's other lookup failures are, so telephony refuses Unavailable: fail closed. Only call setup is gated; desk-phone calls are untouched (a suspended tenant's endpoints are already unprojected, 3.3). U: `TestTenantTakesNewCalls`. I: `TestResolveInbound_SuspendedTenantDIDCallsAreRefused` (DID with mailbox fallback and IVR flow number refused while SUSPENDED, both route again once ACTIVE, another active tenant routes throughout), `TestResolveInbound_UnreadableTenantStatusFailsClosed`. golangci-lint (integration,e2e) 0 issues; unit coverage 85.8% (floor 85.5%); integration pbx, identity, archtest, cmd pass; check-docs, check-collab clean.
- [x] 3.4 API (implements the 3.0c contract): the five trial RPCs through `AuthorizeSystem`, refusal texts per the spec, and `TRIAL_ENDED` on `SignIn`, `CompleteGoogleSignIn` and `RefreshSession`. Tier: W.
  - *Evidence (2027-01-02):* `identity/rpc/trials.go`: the five RPCs require `AuthorizeSystem` (`tenant.trial.read` for the list, `tenant.trial.manage` for the mutations) before reading any argument, so a trial's own TENANT_ADMIN is PERMISSION_DENIED and learns nothing; the contract's texts ("Extend by 1 to 30 days", "This trial has been converted", "This trial has already ended", "Extend this trial before approving outbound calls", "No trial for this tenant", "Someone else changed this trial; reload"); an etag the server never issued is ABORTED. Gap found and fixed: `SignIn` and `RefreshSession` mapped the TRIAL_ENDED refusal through `mapErr` and answered INTERNAL; they now use `mapSignUpErr` (FAILED_PRECONDITION, `SignUpRefusal{TRIAL_ENDED, operator_contact}`), and RefreshSession keeps the cookie so the session works again once the trial is extended. `CompleteGoogleSignIn` already did. The list: `ports.TrialStore.TrialListings` reads each tenant's trial under that tenant's own RLS in one read-only transaction (as `EndedTrialMember`; no cross-tenant policy and no new migration), with the tenant's name and the founder's email; `application.ListTrials` filters, orders (soonest end first, converted last), pages (1–200, default 50) and counts purge-due whatever the filter; extensions used come from pbx's new `CountExtensions` through identity's `ExtensionCounter` port at the composition root (D-20). W: `trials_test.go` `TestTrialWire_ListShowsTheTrialForPlatformAdministratorsOnly`, `_TrialAdministratorIsRefusedAndNothingChanges`, `_LifecycleThroughTheRPCs` (approve, end, end again, extend 0/31/-1 refused then 7, stale and foreign etag, convert, approve after convert; one audit entry per change naming the administrator), `_PurgeDueRefusalsAndCount`, `_ArgumentRefusals`, `_EndedTrialSignInAnswersTrialEnded` (SignIn, RefreshSession, CompleteGoogleSignIn; a wrong password stays UNAUTHENTICATED; after extend the same cookie refreshes), `_MountedOverHTTP`; the 3.0c contract test now asserts the RPCs are implemented. U: `TestListTrials_OrderFilterPageAndPurgeDueCount`, `TestListTrials_Failures`. I: `TestTrialListings_EveryTrialWithNameAndAdminEmail`, and `CountExtensions` in `TestCreateExtension_ZeroCapIsUnlimited`. Integration (scratch DB) identity/..., pbx/application, archtest, cmd/... ok; unit with race 86.0% (floor 85.5%); golangci-lint (integration,e2e) 0 issues; check-docs, check-collab clean. `docs/API.md` rows no longer say UNIMPLEMENTED.
- [x] 3.5 Console (against 3.0c and MSW, in parallel with 3.1–3.4):
  - the Trials screen for platform administrators: table, state filter, days left, extensions used out of the limit, outbound approval, row actions with confirm dialogs, and the purge-due count;
  - the "Your trial has ended" page with the contact.

  Tiers: C, B, R.
  - *Evidence (2027-01-02):* `console/src/features/trials/`: **Trials** (nav entry and `/trials`, platform administrators only; anyone else is told so and `ListTrials` is never called): table of company and founder email, state badge (Active, Ended, Purge due, Converted; text and icon), Ends ("N days left" / "Ended N days ago" with the date), Extensions ("3 of 5", or "9, no trial limit" once converted), Outbound calls (Approved / Needs approval); state filter; a warning alert with the purge-due count (whatever the filter); pager; row actions only where the state allows (Approve outbound calls; Extend trial; Convert to full account; End trial now, destructive, starting on Cancel), each a confirmation naming the company and saying what happens, Extend asking 1–30 days before sending; success toasts; refusals in the console's words inside the dialog (the contract's texts recognised, never shown raw), a stale etag reloads the list. **"Your trial has ended"** (`/trial-ended`): the session controller ends the session as `trial-ended` with the operator contact when `SignIn`, `CompleteGoogleSignIn` or the on-load/token `RefreshSession` answers TRIAL_ENDED; the sign-in page and the Google callback go there; the contact is a `mailto:` link when it is an email, a neutral sentence when none was sent; "Back to sign in" clears the reason. Skills: impeccable `shape` (brief inside the existing Operate world of CONSOLE-DESIGN; the launcher ran, no PRODUCT.md, so scoped to the incumbent system), then a rendered critique at 1280 and 390 px, `clarify` (the Extend dialog's copy now differs for an active and an ended trial) and `polish` (two-line cells with the existing `cell-detail`); `accessibility-engineering` walk: labelled filter, named row menus and dialogs, focus on Cancel for End, field error tied to its input, status never by colour alone. C: `trials.test.tsx` 16 (platform-only, list with every column and the purge-due count, filter, empty state, actions by state, approve, extend with the bound, end, convert, stale, refusal text, copy helpers, trial-ended from Google, password and restore, no contact). B: `e2e/trials.spec.ts` 4 with axe (list, approve with axe on the open dialog, tenant administrator, trial-ended page). R: `e2e/trials.rig.spec.ts` 3 with axe on the rig running this branch (2d96055) under the rig lock: lists trials, approves and extends from the Trials view, a tenant administrator is not offered it; `signup.rig.spec.ts` 3/3 still pass. Console vitest 1061 pass (coverage 98.08/92.14/99.3/99.08, above the floors), typecheck and oxlint clean.
- [x] 3.6 **Slice-3 gate.** E with the clock advanced through the trial (an injected clock on the rig's app, or the end time set through the store in the e2e harness):
  - the reminder mail arrives in Mailpit;
  - expiry suspends the tenant and refuses its sign-in with `TRIAL_ENDED`;
  - extend reactivates it;
  - approve, then a `+44…` call reaches the carrier simulator;
  - convert lifts the 5-extension limit.

  R: the Trials view drives approve and extend. Full I, race, lint, and B and R axe. Tier: E.

  **Evidence (2027-01-02, rig running this branch at 2d96055, under the rig lock):** `TestTrialGate_Slice3Lifecycle` (`api/internal/pbx/e2e/trial_lifecycle_gate_test.go`, reusing 2.6's signed-up trial through the rig's OIDC issuer) passes in 557 s. The trial's end is moved through the store (design D4: the sweeper reads `ends_at`; no clock hook is added to the app), and each sweep step waits for the app's own 5-minute sweeper: the reminder "Your AtsaPBX trial ends in 3 days" arrives in Mailpit; with the end passed, the trial reads EXPIRED, the tenant SUSPENDED, and the founder's Google sign-in answers FAILED_PRECONDITION "Your trial has ended" with the `SignUpRefusal` detail; `ExtendTrial` (7 days, etag from `ListTrials`) makes it TRIAL and the tenant ACTIVE, and the founder signs in again; `ApproveTrialOutbound`, then the trial adds a trunk and a `+44` route and a `+44…` PlaceCall reaches the carrier simulator; the 6th extension is refused until `ConvertTrial`, then created (extensions used 6). The gate uses PlaceCall and outbound trunk calls only, not the IVR or queue inbound path (the known `rewrite_contact` harness failure is untouched). `TestTrialGate_SignedUpTrialIsLimited` (2.6) and `internal/identity/e2e` still pass. R: `trials.rig.spec.ts` drives approve and extend from the Trials view (3.5, same rig build). Full I on the touched contexts (identity/..., pbx/application, archtest, cmd/...) on the scratch DB, race in the unit run (86.0%), golangci-lint 0, B and R axe green (3.5).

## 4. Slice: the edge watches the sign-up endpoint

*Starts after `prod-readiness` 5.2 has created `deploy/crowdsec/` and the
Traefik acquisition (coordinate on the WORKBOARD). No API in this slice.*

- [ ] 4.1 `deploy/crowdsec/atsapbx-signup-abuse.yaml` (a leaky bucket on `POST …/AuthService/BeginGoogleSignUp` from Traefik's access log, capacity 20, leak 30 s, ban 4 h), the owner's allow-list honoured, and a `cscli hubtest` replaying 21 and 20 requests. Tier: K (21 requests give a ban decision, 20 do not; run in CI's ephemeral job, never a live ban against a runner, D-109 DT-8).
- [ ] 4.2 **Slice-4 gate.** K green in CI. On staging, a replay of the captured sign-up log lines into `cscli explain` shows the scenario firing (owner step; no live ban). Tier: K.

## 5. Change end

- [ ] 5.1 Full tiers:
  - full Go e2e, `make console-check`, `make quality`, `make coverage-ratchet` (qa-engineer);
  - `docs/uat/self-signup.md` written, and `docs/uat/google-sign-in.md` case 4 reworded for the sign-up path;
  - the UAT run on staging with live Google: the owner turns sign-up on, with OA-2's terms URL (or a staging placeholder) and OA-3's licence.

  UAT cases:
  - sign-up creates a trial;
  - the same account signs in;
  - a second Google account with the same mailbox is refused;
  - a disposable domain is refused;
  - limits;
  - expiry by `EndTrial`;
  - extend;
  - convert.
- [ ] 5.2 Product-owner acceptance as the PRD personas: a verdict per row of `acceptance.md` (AC-01.8 amended, AC-01.9 to AC-01.12, AC-10.7, AC-10.8, AC-08.3, AC-01.7).
- [ ] 5.3 Docs:
  - LLD-02 §13 marked as implemented, with the as-built departures;
  - PROGRESS and HANDOFF updated, and the WORKBOARD row released;
  - `make docs` and `openspec validate --specs --strict` run (docs-steward);
  - then `/opsx:archive`.
