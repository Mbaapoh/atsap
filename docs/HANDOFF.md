# Handoff — where AtsaPBX stands and how to continue

Evergreen operational reference for any agent or engineer picking up AtsaPBX.
When this file disagrees with `PROGRESS.md`, `DECISIONS.md`, or
`openspec/specs/`, **they** win; fix this file.

- **Who holds what right now:** [WORKBOARD.md](WORKBOARD.md) and
  `./scripts/openspec-next.sh <heavy|standard>`.
- **Multi-agent orchestration & token hygiene:**
  [AGENT-ORCHESTRATION.md](AGENT-ORCHESTRATION.md).
- **Historical weekly notes (L3 archive — do not read on cold start):**
  [handoff-archive.md](handoff-archive.md).

---

## 1. The next work, in order

Phase A is **done** and pilot-ready (see [PROGRESS.md](PROGRESS.md)); Phase B
is in progress. Live claims and task counts are in [WORKBOARD.md](WORKBOARD.md).

**Order (D-116: MVP first, finish before starting, one coding and one
design change at a time).**

| # | Track A: coding (one at a time) | Track B: design (parallel) |
|---|---|---|
| 1 | Finish `self-signup-google` (S12 e2e live call survives expiry; slice 4; slice 5) | Design `uat-e2e-automation` (test phones, carrier simulator, test tenant, scheduled e2e + Playwright on UAT) |
| 2 | Build `uat-e2e-automation` | Dialer design refresh: LLD-04 and LLD-06 renumbered and reconciled with shipped work; D-114; LLD-04 §12 owner decisions; OpenSpec proposals |
| 3 | Finish `pbx-voicemail` (console 4.5 and the slice gates, closed through UAT automation) | Supervisor tools, agent screen and blending design |
| 4 | Call control (PR #78, approved; D-112) | — |
| 5 | Dialer: compliance, then campaigns with preview and power, then AMD, then predictive (D-114; no VICIdial code, D-115) | — |
| 6 | Agent screen, blending, supervisor tools, wallboards | — |

Parked (D-116): `prod-readiness` slices 3-9 and `recording-store-s3`
(minio approved 2026-12-27; MVP uses the `local` store). Before R1.0:
`reporting-cdr-ledger` (D-92), the AI audio-tap spike, MFA and
company-domain SSO. Owner decisions still open: `docs/lld/OPEN-DECISIONS.md`.

**Open follow-ups (none proposed yet):**
- **F-A:** flow refusals name no field (map server field violation to DID/prompt/destination).
- **F-B:** browser phone outside `/phone` (in-call indicator; reload mid-call releases far end).
- **IVR flow graph findings:** prompt library (AC-10.6), invalid-option announcement, named repeat/back, e2e for re-prompt, tenant-level outbound class for flow `external` destination (owner decision).
- **`licensing-remote-confirmer`:** remote entitlement adapter behind D-102 port.
- **Pending owner UATs:** `docs/uat/ivr-menu.md` step 9, `docs/uat/queues.md`, `docs/uat/google-sign-in.md`, and carrier/handset check of `direct_dial_allow`.
- **Scope:** R1.0 additions in D-97; budget SIP phone matrix & dropped legacy Fax/Park/BLF in D-107. Earlier completed rows and closed notes live in [handoff-archive.md](handoff-archive.md).

---

## 2. Weekly history (archived)

Historical diary entries (2026-11-04 through 2026-12-27) and closed §1 notes
live in [handoff-archive.md](handoff-archive.md) so cold starts stay lean.

---

## 3. How the project is run

### 3.1 Workflow
- **Product docs:** BRD → PRD → HLD (`docs/hld/`) → LLD (`docs/lld/`) → OpenSpec specs (`openspec/specs/`). Scan [DECISIONS-INDEX.md](DECISIONS-INDEX.md) first and read only matching `D-xxx` ranges in [DECISIONS.md](DECISIONS.md); never re-litigate silently.
- **Every piece of work is an OpenSpec change** (claim with `./scripts/openspec-claim.sh`; `feat/<change-id>` or `change/<name>` branch, `fix/<name>` for small non-OpenSpec fixes, PR into `develop` with `--merge`, never squash — see [COLLABORATION.md](COLLABORATION.md)).
- **Per task:** follow the shift-left cadence in [TESTING.md §8](TESTING.md) (`qa-engineer` failing tests → `implementer` green + fast tiers → `code-reviewer` `VERDICT: approve` → main session re-runs gates, ticks `tasks.md` with proof, **one commit per task**).
- **Never batch tasks. Never skip tiers. Ratchet the coverage floors after green.**
- **Stop and ask the owner** for any new dependency, security trade-off, scope change, or stopping their phones.
- **New decisions** are recorded as the next D-number with alternatives, context, and traceability to the BRD and PRD; then run `./scripts/gen-decisions-index.sh`.
- **On archive:** update [PROGRESS.md](PROGRESS.md) (Done row, gaps, *Last updated*) and run `openspec validate --specs --strict`.
- **Commits:** end every commit message with the co-author line the tooling supplies.

### 3.2 Tests are proof (owner rule)
A task is done only when its **proof ran green**: unit, integration, e2e and UAT for the backend, and the same four tiers for the console (component, browser e2e, rig integration, UAT). **"Code merged" is not proof.** Real defects keep turning up in the live tiers, so never skip them.

---

## 4. Commands

Run from the repo root; `mise` pins the toolchain (`.mise.toml`, `console/mise.toml`). Use pinned binary paths directly if `mise exec` hangs.

| Tier | Command | Notes |
|---|---|---|
| Fast quiet gate | `./scripts/openspec-verify.sh <work>` | Vet, lint, race, console unit tests; 1 line/step (tail 40 on fail) |
| Lint | `mise exec -- make lint` | `golangci-lint`, must be **0 issues** (`gocognit ≤ 30`, `goimports`) |
| Go unit | `mise exec -- make test` | Plain `make test` may pick up a Go without `covdata` |
| Go integration | `cd api && DATABASE_URL=postgres://atsapbx_app:devpassword123@localhost:15432/atsapbx_test_<agent>?sslmode=disable ENGINE_DATABASE_URL=postgres://asterisk_engine:devpassword123@localhost:15432/atsapbx_test_<agent>?sslmode=disable go test -tags integration -timeout 30m -count=1 -p 1 ./...` | **Always on your own scratch DB.** Without these vars it targets the test default |
| Go e2e | `flock /tmp/atsapbx-rig.lock mise exec -- make rig-restore` then `cd api && E2E_DATABASE_URL=postgres://atsapbx_app:devpassword123@localhost:15432/atsapbx?sslmode=disable go test -tags e2e -count=1 -p 1 ./...` | Against the running rig app; requires rig lock and `E2E_DATABASE_URL` |
| Phone UATs | `make uat-auto`, `make uat-placement`, `make uat-inbound` (each after `make rig-restore`) | Real baresip phones, media both ways |
| Console, all | `mise exec -- make console-check` | Component (vitest), browser e2e (Playwright), rig integration, UAT, audit |
| Quality gate | `mise exec -- make quality` | Lint, unit coverage floors, console tests, SCA (OSV + govulncheck), gitleaks, npm audit |
| Docs | `mise exec -- make docs` | Link, marker, RPC, LLD, and `DECISIONS-INDEX.md` checks; **run before every docs commit** |
| Decisions index | `./scripts/gen-decisions-index.sh` | Regenerate [DECISIONS-INDEX.md](DECISIONS-INDEX.md) after adding a `D-xxx` entry |
| Floors | `mise exec -- make coverage-ratchet` | Raises `quality/coverage-floors.json`. **Never lower a floor; add real tests instead** |

---

## 5. Browser calling and the carrier alert (D-80, D-81, D-84)

- **Library:** SIP.js 0.21.2 (MIT; D-35/68 allowed).
- **Transport:** WS on the dev rig via Asterisk's HTTP server, WSS in production through the reverse proxy or a mounted `transport-wss` certificate; `SIP_WEBRTC_URL` selects it.
- **Who may use it:** an administrator chooses a WEBRTC extension and enters its one-time SIP password; ownership waits for Phase B (D-65).
- **NAT:** STUN/TURN is installation-configured (`pbx-turn-media`, D-84); the rig runs a dev coturn. **TURN credentials are static in Phase A (accepted gap).**
- **BR-08 alert (D-80):** email through the existing mailer to tenant administrators and `ATSAPBX_CARRIER_ALERT_EMAILS`; webhooks wait for LLD-05.

---

## 6. The dev rig and its traps

- **Stack:** Docker Compose in `deploy/` (`deploy-app-1`, `deploy-asterisk-1`, `deploy-postgres-1` on host port 15432, `deploy-sipua-1`, `deploy-mailpit-1`, `deploy-nats-1`). Owner normally develops under **Tilt** (`make tilt-up`).
  - Rebuild only the app: `docker compose --env-file .env -f deploy/docker-compose.yml build app && docker compose --env-file .env -f deploy/docker-compose.yml up -d --no-deps --no-build app`.
  - Do **not** use `make dev-app` without Tilt (recompiles Asterisk, >30 min) and **never** while Tilt runs.
- **App binary:** `/out/app` under Tilt, `/usr/local/bin/atsap-api` in the compose image. Read it dynamically; never hard-code either.
- **Reconcile:** `docker exec deploy-app-1 <binary> pbx reconcile [--fix]` should say `No divergence`. Engine projection keeps one platform row `carrier-ingress` (D-77).
- **Console & Mailpit:** http://localhost:5173 (`dev@example.test` / `e2e-fixture-operator-password`, tenant **Dev Acme**; `make dev-user` resets). Mailpit: http://localhost:8025.
- **Local Google OIDC stand-in (D-83):** `deploy-oidc-test-issuer-1` (`api/cmd/oidc-test-issuer`, its own dev-only image, **never in the production image**) on http://localhost:9099 (`test_sub`/`test_email` query params). Start it with `docker compose --env-file .env -f deploy/docker-compose.yml up -d --build oidc-test-issuer`, then recreate the app. Rig specs match the password button with `{ name: "Continue", exact: true }`.
- **Owner phones (UDP 5070/5071):** `baresip -f ~/atsap-phones/1001` and `.../1002` (extensions 1001/1002 in Dev Acme; `ctrl_tcp_listen 4444` is shared and harmless). **Ask the owner before stopping** (`pkill -x baresip`, never `pkill -f baresip`), and restart afterwards with `setsid nohup baresip -f /home/mbaapoh/atsap-phones/1001 >/dev/null 2>&1 &` (and `1002`), verifying `select endpoint from ps_contacts`.
- **Owner trunks & test residue:** Dev Acme has `test`, `trunk2test` (`localhost`, refused by design), and `testwithsteriskhost` (`asterisk`, Healthy). About 330 harmless throwaway e2e tenants remain in the rig DB.
- **Spare ports for queue/automated e2e:** `E2E_PHONE_PORT=5090 E2E_CARRIER_PORT=5091 E2E_AGENT_A_PORT=5092 E2E_AGENT_B_PORT=5093` (add `E2E_DISRUPTIVE=1` for restart/outage tests; `-timeout 60m`). Do not change the host firewall.
- **Console browser specs must import `test` and `expect` from `./support/test`** (D-103, axe scan enforced by `e2e/support/imports.test.ts`). Fix axe violations rather than adding exclusions.
- **Rig lock wraps each command:** shell state does not persist across tool calls, so run `flock /tmp/atsapbx-rig.lock <cmd>` on every rig step (COLLABORATION.md §5).
- **One integration run per scratch DB at a time:** parallel runs collide on migrations (`Dirty database version`). Always pass `ENGINE_DATABASE_URL` with the `asterisk_engine` role and `-timeout 30m`.
- **Parallel load instability:** prebuilt tools (`osv-scanner`, `govulncheck`, `golangci-lint`, Go compiler, Node/Chrome) can crash with segfault/`trap int3`. **A crash inside a tool is not a test failure: rerun before debugging** (solo or with `--maxWorkers=2` / `--workers=1`).
- **Docker wedge after interrupted restart:** `sudo systemctl restart docker`, `docker rm -f <ctr>`, bring back up with compose, then check `pbx reconcile`.
- **Host toolchain corruption (2026-11-02):** `/usr/lib/gcc/x86_64-pc-linux-gnu/16/libgcc.a` and `liblto_plugin.so` return `Input/output error`, so host `go test -race` fails. Run `-race` in Docker:
  `docker run --rm -v <worktree>:/src -v /home/mbaapoh/go/pkg/mod:/gomod:ro -e GOMODCACHE=/gomod -e GOCACHE=/tmp/gocache -e GOPATH=/tmp/gopath -e GOFLAGS=-mod=mod -e GOTOOLCHAIN=local -w /src/api golang:1.26.12-bookworm go test ./... -race -cover -count=1`
  **Ask the owner before running fsck on a mounted filesystem.**
- **Console Node version:** Node 24 (`console/mise.toml`); global mise default may differ. Kill `mise exec` if it hangs past 60 s and invoke the pinned binary directly.

---

## 7. Where things live

| Need | Look at |
|---|---|
| Live claims & locks | [WORKBOARD.md](WORKBOARD.md); `openspec/locks/` |
| Model routing & quota policy | [openspec/routing.yaml](../openspec/routing.yaml); [AGENT-ORCHESTRATION.md](AGENT-ORCHESTRATION.md) |
| Decisions lookup (fast) | [DECISIONS-INDEX.md](DECISIONS-INDEX.md) → slice of [DECISIONS.md](DECISIONS.md) |
| Built vs remaining / gaps | [PROGRESS.md](PROGRESS.md) (read matching section only) |
| Behaviour contracts | `openspec/specs/<context>/<capability>/spec.md` |
| Bounded-context designs | `docs/lld/README.md` → only the touched LLD section |
| Architecture & failure model | `docs/hld/` (start from `docs/hld/README.md`) |
| Tools & versions | [TOOLSET.md](TOOLSET.md); `.mise.toml`; `console/mise.toml` |
| Test conventions & UATs | [TESTING.md](TESTING.md); `docs/uat/` |
| Operations runbooks | `docs/runbooks/` |
| Historical handoff & archives | [handoff-archive.md](handoff-archive.md); `openspec/changes/archive/` |
