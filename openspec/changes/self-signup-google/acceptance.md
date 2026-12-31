# Acceptance map: self-signup-google

Written at propose time for the product owner (D-94, `docs/TESTING.md`
§8). Authority:

- `docs/PRD.md`: EPIC-01, as amended by task 0.2:
  - US-01.9 (new): "As a prospect, I sign up with Google and get a trial
    company I administer";
  - AC-01.8 (amended);
  - AC-01.9 to AC-01.12 (new);
  - AC-01.7 (suspension);
- AC-08.3 (emergency never blocked), AC-10.7 (every console action is in
  the API), AC-10.8 (permissions server-side), AC-10.9 (never report
  success that is not live);
- `docs/DECISIONS.md`: D-111 (new), D-51, D-52, D-61, D-67, D-82, D-83,
  D-85 and D-101.

**Proposed PRD acceptance criteria (written by task 0.2):**

- **AC-01.8 (amended):** When Google is configured, a linked person signs
  in with it. An unlinked Google account is refused like a wrong
  password, and no account or membership is ever created by a Google
  **sign-in**.
- **AC-01.9:** When an installation has sign-up switched on, a person
  with a verified Google account that belongs to no one creates a trial
  company and is its administrator in one step. A person or email that
  already exists never gets a second account or a second trial.
- **AC-01.10:** A trial has a visible end (14 days by default) and limits
  (5 extensions and 2 concurrent calls by default, within the licence).
  It cannot reach paid or international destinations or add trunks until
  a platform administrator approves. Emergency calls always connect.
- **AC-01.11:** When a trial ends, the company is suspended without
  losing data or cutting calls in progress. Its administrator is told
  why when signing in, and is reminded 3 days before.
- **AC-01.12:** Sign-up is off until a platform administrator turns it
  on. It is rate limited, honours domain lists, and every sign-up and
  trial action is audited.

The UAT `docs/uat/self-signup.md` is written and run at task 5.1 on
staging with live Google. The owner turns sign-up on there and supplies
the terms URL (OA-2) and a licence with room under `MaxTenants` (OA-3).
Steps with real calls use browser phones only, so the owner's baresip
phones are not needed.

Every Verdict starts as `pending`. At task 5.2 the values are
`accepted`, `rejected (reason)` or `blocked (OWNER STEP)`.

**Personas**

| Persona | What they do here |
|---|---|
| Prospect | A visitor with a Google account who wants to try the product |
| Tenant administrator (trial) | The prospect after sign-up: adds extensions, calls, sees the trial's end |
| Platform administrator | Turns sign-up on, sets the lists and limits, approves, extends, ends and converts trials |
| Partner developer | Repeats every console action with `curl` or the generated clients |

## 1. Scenario groups

| # | Scenarios | PRD | Rules | Persona | How it is judged | Verdict |
|---|---|---|---|---|---|---|
| S1 | A new installation does not offer sign-up; Turning sign-up on offers it; Sign-up needs Google; A tenant administrator cannot change the setting | AC-01.12, AC-10.8 | D-111 DT-10 | Platform administrator | UAT step 1: the sign-in page has no sign-up; the platform administrator turns it on in Settings → Sign-up and it appears. A tenant administrator sees no Sign-up settings, and `curl` gives `PermissionDenied`. | pending |
| S2 | A new person signs up; An unverified Google email is refused; The company name is required and bounded; The terms must be accepted; Creation is all or nothing; A replayed sign-up callback creates nothing | US-01.9, AC-01.9 | D-111 DT-1, DT-2, DT-11, DT-13 | Prospect | UAT step 2: "Acme Dental" with a fresh Google account lands in the console with "Trial: 14 days left" and Users showing the person as administrator with Google linked. A replayed callback URL is refused. Atomicity is judged from I tests. | pending |
| S3 | A linked person signs in; An unlinked Google account is refused; A linked person who signs up is signed in; An existing email is told to sign in; One trial per mailbox; An expired trial cannot be restarted by signing up again; Sign-in does not turn into sign-up | AC-01.8 (amended), AC-01.9 | D-61, D-67, D-111 DT-2, DT-14, DT-16 | Prospect | UAT step 3: the same Google account signs up again and is signed in with the notice. An invited-but-unlinked email is told to sign in and link. A Workspace alias of a trialled mailbox is refused. | pending |
| S4 | The tenant cap closes sign-up; No sign-up before a licence | AC-01.9 | D-51, D-52, D-72 | Prospect, Platform administrator | Judged from U and I tests. On staging, optional: lower the token's `MaxTenants` and see "Sign-up is closed right now" (OWNER STEP: a token change). | pending |
| S5 | One address is throttled; The installation-wide limit holds; Throttle state holds no personal data; A burst of sign-up requests is banned; Normal use is not banned | AC-01.12 | D-64, D-56, D-109 DT-8, D-111 DT-6, DT-7 | Platform administrator | Throttling is judged from U, I and W tests and a `curl` loop on staging (11 begins in an hour). CrowdSec is judged from K and the staging `cscli explain` replay. | pending |
| S6 | A disposable domain is refused; An allow-list restricts sign-up; A subdomain matches its parent | AC-01.12 | D-111 DT-8 | Prospect, Platform administrator | UAT step 4: a disposable-domain Google Workspace account (where available; otherwise the allow-list case with `gmail.com` excluded) is refused with the spec text. | pending |
| S7 | A successful sign-up is audited in the new tenant; A refused sign-up leaves an event; Trial operations are audited | AC-01.3, AC-01.12 | D-111 D8 | Platform administrator | The trial tenant's audit log shows `tenant.signup` and each trial action with before and after values. No token, state or email appears in an event. | pending |
| S8 | Defaults apply to a new trial; A licence below the trial's limit wins; Members see the trial's end; A setting change does not alter existing trials | AC-01.10 | D-111 DT-3 | Tenant administrator (trial) | UAT step 2 banner. Defaults are judged from I tests. | pending |
| S9 | The sixth extension of a trial is refused; Two concurrent creations cannot exceed the limit; Conversion lifts the trial limit | AC-01.10 | D-51 spirit | Tenant administrator (trial) | UAT step 5: create 5 extensions; the 6th shows "Your trial allows 5 extensions". | pending |
| S10 | The third concurrent call of a trial is refused; Concurrent setups cannot exceed the limit; An emergency call ignores the tenant limit; A tenant without a limit is unaffected | AC-01.10, AC-08.3 | D-111 DT-15 | Tenant administrator (trial) | UAT step 6: two browser-phone calls between trial extensions connect, and a third is refused. Emergency is judged from E on the rig. | pending |
| S11 | An international call from an unapproved trial is refused; A paid national route is refused; Internal and emergency calls still work; A trial cannot add a carrier trunk; Approval opens the outbound policy | AC-01.10, AC-08.3 | D-82, D-85, D-111 DT-4 | Tenant administrator (trial), Platform administrator | UAT step 7: click-to-call `+44…` is refused with the spec text, and Trunks shows no Add with the reason. After approval, the call reaches the staging carrier (or is refused by the class, which shows the trial rule is gone). | pending |
| S12 | A reminder is sent once; The trial ends; A call in progress survives expiry; Signing in to an ended trial explains itself | AC-01.11, AC-01.7 | D-111 DT-5, DT-18 | Tenant administrator (trial) | UAT step 8: the platform administrator ends the trial; sign-in shows "Your trial has ended" with the contact. The reminder mail is judged from E (Mailpit), and the call surviving expiry from E. | pending |
| S13 | Thirty days after expiry; Reactivation clears the purge mark | AC-01.11 | D-111 DT-5 (OA-1) | Platform administrator | Judged from U and I tests. The Trials view shows a purge-due count. | pending |
| S14 | The Trials view lists every trial; Approving outbound calling; Extending a trial; An extension beyond the bound is refused; Converting a trial; A tenant administrator cannot approve their own trial | AC-01.12, AC-10.7, AC-10.8 | D-101, D-111 DT-9 | Platform administrator, Partner developer | UAT step 9: list, approve, extend by 7 days (the ended trial signs in again), convert (a 6th extension now works). Each is repeated with `curl`. The trial's own administrator gets `PermissionDenied`. | pending |

## 2. PRD criteria in scope without their own scenario (judged at UAT)

| AC / rule | Persona | How it is accepted | Verdict |
|---|---|---|---|
| AC-10.6 nothing reveals Asterisk | Tenant administrator (trial) | No engine identifier appears in any sign-up, trial or refusal text or response | pending |
| AC-10.9 never report success that is not live | All | Every save in Sign-up settings and Trials shows what the server returned; a refused sign-up never shows a half-made company | pending |
| AC-01.1 no inference of other tenants | Prospect | A sign-up refusal never names another tenant. "Email exists" is said only to the verified owner of that mailbox (D-111 DT-16) | pending |
| D-103 accessibility | All | Axe on `/signup`, the banner, Settings → Sign-up and Trials. Keyboard-only sign-up with a screen reader announcing errors (manual spot-check) | pending |
