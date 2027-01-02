# Design: `uat-e2e-automation`

Builds on **D-108** (staging host `https://atsap.uat.mbaapoh.com`), **D-105**
(GitHub Actions CI only), **D-103** (Playwright axe scans), **D-109 / D-110**
(OpenBao secret layout, optional self-hosted mode), and **D-116** (automated
UAT gates replace human testers for MVP).

## D1. Architecture overview

```text
GitHub Actions (.github/workflows/uat-e2e.yml)
  ├─ schedule: nightly 03:00 UTC
  └─ workflow_dispatch (optional suite selector: all|voicemail|signup|call-control|console)
        │
        │  SSH forced-command (dedicated key, no shell, same pattern as staging-deploy.yml)
        ▼
UAT Host (staging only — ATSAPBX_ENV=staging enforced)
  ├─ Existing stack: app, asterisk, postgres, nats, mailpit, openbao, web (Traefik)
  └─ Compose overlay: deploy/docker-compose.e2e.yml (--profile e2e)
       ├─ uat-sip-sim-a     (software SIP phone A, internal voip net, mem_limit 64m)
       ├─ uat-sip-sim-b     (software SIP phone B, internal voip net, mem_limit 64m)
       ├─ uat-sip-sim-c     (software SIP phone C, 3-way/transfer, mem_limit 64m)
       ├─ uat-carrier-sim   (carrier SIP simulator, internal voip net, mem_limit 64m)
       └─ uat-e2e-runner    (one-shot job container running Go e2e + Playwright + axe)
             ├─ reads credentials rendered by one-shot OpenBao Agent (tmpfs, shredded on exit)
             ├─ targets https://atsap.uat.mbaapoh.com (public HTTPS/WSS path, realistic!)
             ├─ talks to uat-sip-sim-* and uat-carrier-sim over internal voip network
             ├─ reads Mailpit API over internal network (never exposed publicly)
             └─ writes redacted artifacts (SIP logs, screenshots, traces, JUnit) -> streamed back
```

**Why execute the runner on the UAT host (via SSH forced-command)?**
1. The SIP simulators, carrier simulator, and Mailpit stay strictly on the
   internal `voip` network — zero new public ports, zero firewall changes.
2. API/console traffic still traverses the **real public HTTPS origin**
   (`https://atsap.uat.mbaapoh.com`) through Traefik + Caddy, verifying TLS,
   headers, cookies, `/media/rec/`, and WebSockets end-to-end.
3. Same trust boundary and forced-command pattern already proven by D-108
   `staging-deploy.yml`.

## D2. Software SIP phones and carrier simulator (`cmd/uat-sip-sim`)

- **Implementation:** extract the headless SIP user-agent logic already used in
  `api/internal/pbx/e2e/` into a small standalone Go binary
  `api/cmd/uat-sip-sim` with its own Dockerfile (`api/Dockerfile.uat-sip-sim`).
  **Never compiled into or referenced by the production `atsap-api` image.**
- **Capabilities (driven over an internal-only HTTP/JSON control API):**
  - `POST /register` (registers an extension over UDP/TLS SIP against `asterisk`
    with RFC 5626 keep-alive for `rewrite_contact=yes`).
  - `POST /invite` (originates outbound/inbound calls with deterministic Call-ID
    and optional WAV playback fixture).
  - `POST /answer` / `POST /hangup` / `POST /reject` (e.g. `486 Busy`, `480`).
  - `POST /dtmf` (RFC 4733 DTMF digits for IVR, `*97`/`*98` voicemail menus,
    PIN entry, save/delete).
  - `GET /state` & `GET /dialog-log` (captured SIP requests/responses, redacted
    of `Authorization` / `Proxy-Authorization` headers and nonces).
  - Media assertion: RTP packet counter / simple tone-energy detector proving
    bidirectional audio without external binaries.
- **Safety:**
  - `mem_limit: 64m`, `read_only: true`, `cap_drop: [ALL]`,
    `security_opt: ["no-new-privileges:true"]`.
  - No host ports published (`ports: []`).
  - Compose profile `e2e` — never started by `deploy.sh` or normal `compose up`.

## D3. Dedicated `uat-e2e` test tenant & OpenBao secret layout

- **Single isolated tenant:** named `UAT E2E Automation`, reserved slug/ID
  recorded in staging `host.env` (never created on production).
- **OpenBao contract (staging server only; task `0.c` updates
  `deploy/openbao/layout.md`):**

| KV path | Fields | Reader | Writer |
|---|---|---|---|
| `atsapbx/data/uat_e2e/tenant` | `tenant_id`, `admin_email`, `admin_password`, `did_prefix` | `uat-e2e` AppRole | owner/bootstrap script |
| `atsapbx/data/uat_e2e/extensions` | `ext_a_secret`, `ext_b_secret`, `ext_c_secret` | `uat-e2e` AppRole | owner/bootstrap script |
| `atsapbx/data/uat_e2e/operator` | `email`, `password` (dedicated least-privilege test platform operator, if approved; else omitted and admin-only actions run in isolated CI) | `uat-e2e` AppRole | owner |

- **Policy (`deploy/openbao/policies/uat-e2e.hcl`):** `read` ONLY on
  `atsapbx/data/uat_e2e/*`. Zero access to `app/*`, `engine/*`, `database/*`,
  or `transit/*`.
- **Lifecycle:** one-shot Agent renders secrets onto tmpfs
  (`/run/atsapbx/uat-e2e/secrets`), runner reads via `*_FILE` / env, and a
  `trap` shreds the tmpfs directory on exit (success or failure).
- **OpenBao-off compatibility (D-110):** the overlay refuses to start if
  OpenBao is off unless an explicit local dev override file is provided.
- **No secret in CI:** GitHub Actions holds **only** the SSH forced-command
  key (`UAT_E2E_SSH_KEY`, `STAGING_HOST`, `STAGING_KNOWN_HOSTS`) — never any
  tenant password, JWT, or OpenBao token.

## D4. Making Go e2e & Playwright suites target UAT

- **Go e2e (`api/internal/pbx/e2e/`):**
  - Replace hardcoded `apiBase = "http://127.0.0.1:8080"` with `E2E_API_BASE`
    (defaulting to `http://127.0.0.1:8080` so the local rig stays unchanged).
  - Add `E2E_SIP_SIM_URL_A/B/C`, `E2E_CARRIER_SIM_URL`, `E2E_MAILPIT_URL`, and
    `E2E_MODE=remote|local`.
  - In `remote` mode, tests authenticate with the OpenBao-rendered `uat-e2e`
    credentials and control the simulator containers over HTTP instead of
    binding host UDP `5070`/`5071` or querying Postgres directly.
  - Tests that truly require DB clock manipulation (e.g. `setTrialEnd` for the
    -3 day reminder sweep) remain in `local`/ephemeral-stack mode; live-call
    survival on `EndTrial` runs directly against UAT in `remote` mode (OQ-4).
- **Playwright (`console/e2e/`):**
  - Already supports `BASE_URL` / `*.rig.spec.ts` with axe (D-103).
  - Add a thin `uat` project config targeting `https://atsap.uat.mbaapoh.com`,
    signing in with the `uat-e2e` test account, enabling `screenshot:
    'only-on-failure'`, `trace: 'retain-on-failure'`, `video: 'off'` (size).
  - Redact `storageState`, cookies, and `Authorization` headers before copying
    traces out of the runner.

## D5. Closing live-call gates without humans

| Gate | Automated proof on UAT |
|---|---|
| **`pbx-voicemail`** (slices 3–6) | Carrier sim calls `uat-e2e` DID → 20 s no-answer → deposits 5 s WAV fixture → Mailpit receives 1 notice email with console link (no attachment) → Playwright signs in, follows link, plays audio (`readyState >= 3`), checks admin Listen with reason → `phone-a` dials `*97`, sends DTMF to play/save/delete → asserts MWI counts via API. |
| **`self-signup-google` S12** | `phone-a` and `phone-b` establish a live call (RTP packets flowing both ways) → `EndTrial` suspends the trial tenant mid-call → assert the active call remains connected and RTP continues until explicit hang-up → assert a *new* inbound/outbound call is refused and sign-in shows `TRIAL_ENDED` → `ExtendTrial` restores normal calling. *(Reminder-email -3 day sweep stays proven by `trial_lifecycle_gate_test.go`.)* |
| **`call-control`** (slices 1–5) | `phone-a` ↔ `phone-b` live call → hold/resume (MOH observed / state `OnHold`) → blind transfer to `phone-c` → announced transfer with swap/cancel/complete → 3-way conference (`phone-a`, `phone-b`, `phone-c` all connected, RTP flowing). |

## D6. GitHub Actions workflow & artifact hygiene

- File: `.github/workflows/uat-e2e.yml`
- Triggers:
  - `schedule: [{ cron: "0 3 * * *" }]` (nightly UTC)
  - `workflow_dispatch` with input `suite` (`all` | `voicemail` | `signup-s12` | `call-control` | `console`)
- Concurrency: `group: uat-e2e`, `cancel-in-progress: false`.
- Failure diagnostics (uploaded via `actions/upload-artifact`, `retention-days: 7`):
  - Redacted SIP dialog logs from `uat-sip-sim-*` and `uat-carrier-sim`
  - Redacted tail (last 200 lines) of `app` and `asterisk` logs scoped to the run's UTC window
  - Playwright screenshots and scrubbed traces for failed specs
  - JUnit/summary JSON (`suite`, `passed`, `failed`, `duration_s`)
- **Mandatory redaction pass (`scripts/server/redact-uat-artifacts.sh`):** strips
  `Bearer ...`, `Cookie:`, `Set-Cookie:`, `Authorization:`, `Proxy-Authorization:`,
  JSON `"token"`/`"password"`/`"secret"` values, and OpenBao-rendered secret
  literals before artifacts leave the UAT host. Verified by a K test that injects
  canary secrets and asserts zero occurrences in output.

## D7. Security & safety guardrails

1. `deploy/docker-compose.e2e.yml` refuses `ATSAPBX_ENV=production` via a
   preflight check in `scripts/staging/run-uat-e2e.sh`.
2. `uat-sip-sim` is strictly omitted from production bundles and never exposed
   on public ports.
3. The forced-command SSH key on staging can invoke **only**
   `run-uat-e2e.sh` with an allow-listed suite name regex
   (`^(all|voicemail|signup-s12|call-control|console)$`).
4. Every test creates uniquely prefixed disposable objects (e.g. routes/queues/
   messages) and cleans them up in `t.Cleanup` / Playwright `afterEach`.
5. No change lowers any `CONSTRAINTS.md` bar.
