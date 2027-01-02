# Tasks: `uat-e2e-automation`

*Design-only PR (Track B, D-116 step 1). Do not start implementation until
the owner approves `proposal.md` OQ-1 to OQ-6 and `self-signup-google` finishes
on Track A.*

## 0. Contract & owner approvals

- [ ] 0.1 Owner approves OQ-1 to OQ-6 in `proposal.md` (simulator choice, SSH
  forced-command execution, schedule, S12 `EndTrial` strategy, staging OpenBao
  `uat-e2e` AppRole/KV prefix, public artifact redaction & 7-day retention).
- [ ] 0.c **Contract:** add `atsapbx/data/uat_e2e/*` and AppRole `uat-e2e` to
  `deploy/openbao/layout.md`, create `deploy/openbao/policies/uat-e2e.hcl`, and
  extend `scripts/server/test/bao_policy_test.sh` to prove zero access to
  `app/*`, `engine/*`, `database/*`, `transit/*`, `sys/*`. Tier: K.

## 1. Software SIP phones & carrier simulator (`e2e` compose profile)

- [ ] 1.1 Extract `api/cmd/uat-sip-sim` (control HTTP API: `/register`,
  `/invite`, `/answer`, `/hangup`, `/reject`, `/dtmf`, `/state`, `/dialog-log`,
  RTP counter; zero new external dependencies) with unit tests. Tiers: U.
- [ ] 1.2 Add `api/Dockerfile.uat-sip-sim` (never referenced by prod images)
  and `deploy/docker-compose.e2e.yml` (`--profile e2e`: `uat-sip-sim-a/b/c`,
  `uat-carrier-sim`, `uat-e2e-runner`; no published ports, `read_only`,
  `cap_drop: [ALL]`, `mem_limit: 64m`). Add compose K assertions to
  `scripts/server/test/compose_test.sh`. Tier: K.

## 2. Test tenant, OpenBao seeding, and redaction

- [ ] 2.1 Add `scripts/server/uat-e2e-seed.sh` (idempotent API bootstrap for
  the `uat-e2e` tenant and extensions, reading/writing `atsapbx/data/uat_e2e/*`
  on staging OpenBao only; refuses `production`). Tier: K.
- [ ] 2.2 Add `scripts/server/redact-uat-artifacts.sh` and K test injecting
  canary JWT, cookie, SIP `Authorization`, and password literals and asserting
  zero survive. Tier: K.
- [ ] 2.3 Add `scripts/staging/run-uat-e2e.sh` (forced-command entrypoint:
  validates suite regex, refuses `production`, renders tmpfs secrets with
  `trap` shred, runs `e2e` profile, collects & redacts artifacts). Tier: K.

## 3. Targetable Go e2e & Playwright UAT suites

- [ ] 3.1 Parameterise `api/internal/pbx/e2e/` (`E2E_API_BASE`, `E2E_MODE`,
  `E2E_SIP_SIM_URL_*`, `E2E_CARRIER_SIM_URL`, `E2E_MAILPIT_URL`) keeping local
  rig defaults intact. Tier: E (local rig regression check).
- [ ] 3.2 Add Playwright `uat` project config targeting
  `https://atsap.uat.mbaapoh.com` (`screenshot: only-on-failure`,
  `trace: retain-on-failure`, axe via `./support/test`). Tier: B/R.

## 4. GitHub Actions workflow

- [ ] 4.1 Add `.github/workflows/uat-e2e.yml` (nightly `0 3 * * *` UTC +
  `workflow_dispatch` with `suite` input, `concurrency: uat-e2e`, SSH
  forced-command, 7-day artifact upload of redacted diagnostics). Tier: K +
  owner staging bootstrap (`UAT_E2E_SSH_KEY`, forced-command entry, seed run).

## 5. Close live-call MVP gates & archive

- [ ] 5.1 Run `pbx-voicemail` live-call gate on UAT (`uat-e2e` workflow green).
- [ ] 5.2 Run `self-signup-google` S12 active-call-survives-expiry on UAT.
- [ ] 5.3 Verify `call-control` live-call gate scenario stubs are wired cleanly
  for Track A step 4.
- [ ] 5.4 Run `make docs`, `check-collab.sh`, `openspec validate --specs --strict`,
  update `docs/PROGRESS.md` and `docs/HANDOFF.md`, and archive.
