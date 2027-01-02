---
tier: heavy
---
# UAT End-to-End Automation (`uat-e2e-automation`)

## Ownership

- Owner: Antigravity (Track B design, D-116 step 1; build phase follows
  `self-signup-google` on Track A).
- Branch: `change/uat-e2e-automation` (proposal PR, draft for owner approval).
- Migrations reserved: **none** (uses existing tenant/extension/trunk APIs and
  OpenBao KV; no schema change required).
- Contract files touched (build phase only, frozen in task `0.c`):
  - `deploy/openbao/layout.md` + `deploy/openbao/policies/uat-e2e.hcl` (new
    read-only AppRole/policy, staging/UAT only) + `scripts/server/test/bao_policy_test.sh`.
  - No `api/proto/` changes expected.

## Why

Per **D-116** (item 4), automated testing on the cloud UAT stack
(`https://atsap.uat.mbaapoh.com`, D-108) replaces human testers for live-call
release gates. Today:

- The Go e2e suite (`api/internal/pbx/e2e/`) hardcodes `apiBase =
  "http://127.0.0.1:8080"` (`projection_test.go:59`), requires direct Postgres
  access (`E2E_DATABASE_URL`), and binds host UDP `5070`/`5071` (which collide
  with the owner's local baresip phones).
- Live-call gates in **`pbx-voicemail`** (deposit, busy/unavailable, MWI, `*97`/
  `*98` retrieval), **`self-signup-google` S12** (active call survives trial
  expiry), and **`call-control`** (hold, blind/announced transfer, 3-way
  conference) wait on humans with handsets.
- There is no scheduled or on-demand CI job exercising real SIP + WebRTC +
  Playwright flows against `https://atsap.uat.mbaapoh.com` with captured failure
  diagnostics.

## What Changes

1. **Compose profile `e2e` on the UAT stack (`deploy/docker-compose.e2e.yml`):**
   optional overlay enabled only with `--profile e2e` on staging/UAT (never on
   production). Runs headless **software SIP test phones** (e.g. `phone-a`,
   `phone-b`, `phone-c` for 3-way/transfer/queue scenarios) and a **carrier
   simulator** on the internal `voip` Docker network — reusing AtsaPBX's own Go
   SIP test-UA code (zero new external GPL/network dependencies) packaged as a
   tiny dev/UAT-only image.
2. **Dedicated UAT test tenant with credentials in OpenBao:** a single
   long-lived non-production tenant (`uat-e2e`) seeded idempotently via the
   public API (or bootstrap script), with its operator password, test user
   credentials, and SIP extension auth secrets stored in OpenBao under
   `atsapbx/data/uat_e2e/*` (staging OpenBao server only; never created on
   production).
3. **Targetable Go e2e & Playwright suites:** parameterise `apiBase`, media/SIP
   simulator control endpoints, and optional Mailpit URL through environment
   variables so the same suites run on the local dev rig **and** against
   `https://atsap.uat.mbaapoh.com` without direct Postgres access for standard
   API/call assertions.
4. **Scheduled & on-demand GitHub Actions workflow
   (`.github/workflows/uat-e2e.yml`):** runs nightly (`schedule`) and on demand
   (`workflow_dispatch`, plus optional post-`staging-deploy` trigger), executes
   the Go e2e live-call gates and Playwright `*.rig.spec.ts` specs against
   `https://atsap.uat.mbaapoh.com` (with axe, D-103), and uploads failure
   artifacts (Playwright screenshots/traces, SIP dialog logs, container log
   tails, redacted summary) with zero secrets printed to public CI logs.

## Non-goals

- Running on **production** (`docker-compose.e2e.yml` refuses
  `ATSAPBX_ENV=production`).
- Adding a third-party SaaS testing service or new paid tool (D-105, D-35).
- Replacing unit, integration (scratch DB), or PR CI checks.
- Using `uat-e2e-automation` to weaken or skip any `CONSTRAINTS.md` bar.
- Replacing the owner's one-time hardware handset audio-quality spot-checks
  before GA (for example Chinese SIP phone provisioning interoperability, D-107).

## Open questions (owner approval required before build)

| # | Question | Recommendation | Blocks |
|---|---|---|---|
| OQ-1 | Which SIP simulator implementation? | Reuse/extract AtsaPBX's existing Go SIP UA helper (MIT/internal, already in `api/internal/pbx/e2e/`) as a small control-API container (`cmd/uat-sip-sim`, **not** included in production images). Zero new dependencies. | Slice 1 |
| OQ-2 | Where does the GitHub Actions job talk to the SIP simulator / Mailpit on UAT? | Over SSH forced-command (same trust model as `staging-deploy.yml`, D-108) or a WireGuard/Tailscale/loopback runner on the UAT host — **do not** expose simulator control ports or Mailpit publicly. Recommend: SSH forced-command wrapper (`scripts/staging/run-uat-e2e.sh`) that runs the runner container on the UAT host's internal `voip` network and streams redacted logs/artifacts back. | Slice 4 |
| OQ-3 | Should `uat-e2e` also run automatically after every `staging-deploy` or only nightly + manual? | Nightly (`03:00 UTC`) + `workflow_dispatch` first (keeps staging deploys fast); promote to post-deploy once runtime is < 10 min and flake rate < 2%. | Slice 4 |
| OQ-4 | How are `self-signup-google` S12 and other clock-based tests triggered on UAT without weakening production APIs? | Use the platform admin `EndTrial` / `ExtendTrial` RPCs where sufficient; for the **reminder-email + sweeper-expiry-during-active-call** path, either run that sub-case against an ephemeral runner-local test stack on the UAT host or add a test-tenant-only helper **gated behind `ATSAPBX_ENV=staging`** (never enabled on production). **Recommend:** prefer `EndTrial` during an active call for UAT S12 (tests the real active-call survival rule on the live stack!) + keep the clock-shift sweeper check in the Go `trial_lifecycle_gate_test.go` job. | Slice 5 |
| OQ-5 | May we add a new OpenBao AppRole `uat-e2e` and KV prefix `atsapbx/data/uat_e2e/*` on staging? | Yes, staging OpenBao only (separate server per `deploy/openbao/layout.md`), strictly read-only for the runner, zero access to `app/*`, `engine/*`, `database/*`, or `transit/*`. | Task 0.c |
| OQ-6 | Artifact retention on the **public** repo? | GitHub Actions artifacts are downloadable by authenticated users (repo is public — treat artifacts as **public**!). Scrub all JWTs, cookies, Authorization headers, SIP digests, and passwords before upload; retain 7 days. | Slice 4 |

## Risks

- **Public CI log / artifact leakage:** Mbaapoh/atsap is public. Every script
  must redact tokens, cookies, SIP `Authorization` headers, and test-tenant
  passwords before echoing or uploading artifacts (enforced by a K test).
- **UAT state pollution / flake:** Fixed test-tenant extensions/DIDs collide
  across overlapping runs. Mitigation: workflow `concurrency: uat-e2e`,
  deterministic prefix cleanup before and after each run, never touching
  non-`uat-e2e` tenants.
- **Production safety:** Accidentally deploying the `e2e` profile or
  `uat-sip-sim` on production. Mitigation: `deploy.sh` refuses `e2e` when
  `ATSAPBX_ENV=production`, and `uat-sip-sim` is never referenced by
  `docker-compose.server.yml` or `docker-compose.prod.yml`.
- **Server resource budget (Hetzner CAX21 arm64):** Idle SIP simulators use
  minimal RAM (`mem_limit: 64m` each). Compose profile `e2e` starts only on
  demand during test runs (or stays parked under tight limits) and stops
  afterwards when triggered via `run-uat-e2e.sh`.
