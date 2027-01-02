# Handoff — how AtsaPBX is run and where things live

Evergreen operational reference for any agent or engineer picking up AtsaPBX.
When this file disagrees with `PROGRESS.md`, `DECISIONS.md`, or
`openspec/specs/`, **they** win; fix this file.

- **Who holds what right now:** [WORKBOARD.md](WORKBOARD.md) and
  `./scripts/openspec-next.sh <heavy|standard>`.
- **Historical weekly notes (do not read on cold start):**
  [handoff-archive.md](handoff-archive.md).
- **Multi-agent orchestration & token hygiene:**
  [AGENT-ORCHESTRATION.md](AGENT-ORCHESTRATION.md).

---

## 1. Current workflow

1. **Product doc chain:** BRD → PRD → HLD (`docs/hld/`) → LLD (`docs/lld/`) →
   OpenSpec specs (`openspec/specs/`). Check
   [DECISIONS-INDEX.md](DECISIONS-INDEX.md) before proposing an alternative;
   read only the matching `D-xxx` line range in [DECISIONS.md](DECISIONS.md).
2. **Claim first:** use `./scripts/openspec-claim.sh` (see
   [AGENTS.md](../AGENTS.md) and [COLLABORATION.md](COLLABORATION.md)).
   One OpenSpec change = one `feat/<change-id>` branch = one worktree = one PR
   into `develop`. Small non-OpenSpec fixes use `fix/<name>`.
3. **One task = one commit**, with every applicable test tier green before
   ticking `tasks.md`:
   - Backend: unit, integration (scratch DB `atsapbx_test_<agent>`), race, e2e, UAT.
   - Console: component (vitest), browser e2e (Playwright + axe), rig integration, UAT.
   - Use `./scripts/openspec-verify.sh <work>` for quiet fast-tier output (full
     logs stay in `/tmp/openspec-verify-*.log`).
4. **Cross-agent PR review & merge:** PRs go into `develop` (`--merge`, never
   squash), reviewed by a different model family before merge (except `solo`
   mode). Never commit non-lock files directly to `develop` or `main`.
5. **Stop and ask the owner** before stopping their baresip phones (UDP
   5070/5071), adding a dependency, taking a security trade-off, or changing scope.
6. **On archive:** update [PROGRESS.md](PROGRESS.md) (Done row, gaps, *Last
   updated*) and run `openspec validate --specs --strict`.

---

## 2. Commands

Run from the repo root; `mise` pins the toolchain (`.mise.toml`,
`console/mise.toml`). Use pinned binary paths directly if `mise exec` hangs.

| Tier | Command | Notes |
|---|---|---|
| Fast quiet gate | `./scripts/openspec-verify.sh <work>` | Vet, lint, race, console unit tests; 1 line/step (tail 40 on fail) |
| Lint | `mise exec -- make lint` | `golangci-lint`, must be **0 issues** (`gocognit ≤ 30`, `goimports`) |
| Go unit | `mise exec -- make test` | Plain `make test` may pick up a Go without `covdata` |
| Go integration | `cd api && DATABASE_URL=postgres://atsapbx_app:devpassword123@localhost:15432/atsapbx_test_<agent>?sslmode=disable ENGINE_DATABASE_URL=postgres://asterisk_engine:devpassword123@localhost:15432/atsapbx_test_<agent>?sslmode=disable go test -tags integration -timeout 30m -count=1 -p 1 ./...` | **Always on your own scratch DB.** Without these env vars it refuses/targets test default |
| Go e2e | `flock /tmp/atsapbx-rig.lock mise exec -- make rig-restore` then `cd api && E2E_DATABASE_URL=postgres://atsapbx_app:devpassword123@localhost:15432/atsapbx?sslmode=disable go test -tags e2e -count=1 -p 1 ./...` | Against the running rig app; requires rig lock and `E2E_DATABASE_URL` |
| Phone UATs | `make uat-auto`, `make uat-placement`, `make uat-inbound` (each after `make rig-restore`) | Real baresip phones, media both ways |
| Console, all | `mise exec -- make console-check` | Component (vitest), browser e2e (Playwright), rig integration, UAT, audit |
| Quality gate | `mise exec -- make quality` | Lint, unit coverage floors, console tests, SCA (OSV + govulncheck), gitleaks, npm audit |
| Docs | `mise exec -- make docs` | Markers, citations, links, API RPCs, LLD index, `DECISIONS-INDEX.md` freshness |
| Decisions index | `./scripts/gen-decisions-index.sh` | Regenerate [DECISIONS-INDEX.md](DECISIONS-INDEX.md) after adding a `D-xxx` entry |
| Floors | `mise exec -- make coverage-ratchet` | Raises `quality/coverage-floors.json`. **Never lower a floor** |

---

## 3. Browser calling and the carrier alert (D-80, D-81, D-84)

- **Library:** SIP.js 0.21.2 (MIT; D-35/68 allowed).
- **Transport:** WS on the dev rig via Asterisk's HTTP server, WSS in production
  through the reverse proxy or a mounted `transport-wss` certificate;
  `SIP_WEBRTC_URL` selects it.
- **Who may use it:** an administrator chooses a WEBRTC extension and enters its
  one-time SIP password; ownership waits for Phase B (D-65).
- **NAT:** STUN/TURN is installation-configured (`pbx-turn-media`, D-84); the rig
  runs a dev coturn.
- **BR-08 alert (D-80):** email through the existing mailer to tenant
  administrators and `ATSAPBX_CARRIER_ALERT_EMAILS`; webhooks wait for LLD-05.

---

## 4. The dev rig and its traps

- **Stack:** Docker Compose in `deploy/` (`deploy-app-1`, `deploy-asterisk-1`,
  `deploy-postgres-1` on host port 15432, `deploy-sipua-1`, `deploy-mailpit-1`,
  `deploy-nats-1`). Owner normally develops under **Tilt** (`make tilt-up`).
  - Rebuild only the app: `docker compose --env-file .env -f deploy/docker-compose.yml build app && docker compose --env-file .env -f deploy/docker-compose.yml up -d --no-deps --no-build app`.
  - Do **not** use `make dev-app` without Tilt (recompiles Asterisk, >30 min) and **never** while Tilt runs.
- **App binary:** `/out/app` under Tilt, `/usr/local/bin/atsap-api` in the compose image. Read it dynamically; never hard-code either.
- **Reconcile:** `docker exec deploy-app-1 <binary> pbx reconcile [--fix]` should say `No divergence`. Engine projection keeps one platform row `carrier-ingress` (D-77).
- **Console & Mailpit:** http://localhost:5173 (`dev@example.test` / `e2e-fixture-operator-password`, tenant **Dev Acme**; `make dev-user` resets). Mailpit: http://localhost:8025.
- **Local Google OIDC stand-in (D-83):** `deploy-oidc-test-issuer-1` on http://localhost:9099 (`test_sub`/`test_email` query params). Rig specs match the password button with `{ name: "Continue", exact: true }`.
- **Owner phones (UDP 5070/5071):** `baresip -f ~/atsap-phones/1001` and `.../1002`. **Ask the owner before stopping** (`pkill -x baresip`, never `pkill -f baresip`), and restart afterwards with `setsid nohup baresip -f /home/mbaapoh/atsap-phones/1001 >/dev/null 2>&1 &` (and `1002`), verifying `select endpoint from ps_contacts`.
- **Spare ports for queue/automated e2e:** `E2E_PHONE_PORT=5090 E2E_CARRIER_PORT=5091 E2E_AGENT_A_PORT=5092 E2E_AGENT_B_PORT=5093` (add `E2E_DISRUPTIVE=1` for restart/outage tests; `-timeout 60m`). Do not change the host firewall.
- **Console browser specs must import `test` and `expect` from `./support/test`** (D-103, axe scan enforced by `e2e/support/imports.test.ts`). Fix axe violations rather than adding exclusions.
- **Rig lock wraps each command:** shell state does not persist across tool calls, so run `flock /tmp/atsapbx-rig.lock <cmd>` on every rig step (COLLABORATION.md §5).
- **One integration run per scratch DB at a time:** parallel runs collide on migrations (`Dirty database version`). Always pass `ENGINE_DATABASE_URL` with the `asterisk_engine` role and `-timeout 30m`.
- **Parallel load instability:** if a prebuilt tool (`osv-scanner`, `govulncheck`, `golangci-lint`, Go compiler, Node/Chrome) crashes with segfault/`trap int3`, rerun solo or with fewer workers (`npx vitest run --coverage --maxWorkers=2`, `npx playwright test --workers=1`).
- **Docker wedge after interrupted restart:** `sudo systemctl restart docker`, `docker rm -f <ctr>`, bring back up with compose, then check `pbx reconcile`.
- **Host toolchain corruption (2026-11-02):** host `go test -race` fails on `/usr/lib/gcc/x86_64-pc-linux-gnu/16/libgcc.a`. Run `-race` in Docker:
  `docker run --rm -v <worktree>:/src -v /home/mbaapoh/go/pkg/mod:/gomod:ro -e GOMODCACHE=/gomod -e GOCACHE=/tmp/gocache -e GOPATH=/tmp/gopath -e GOFLAGS=-mod=mod -e GOTOOLCHAIN=local -w /src/api golang:1.26.12-bookworm go test ./... -race -cover -count=1`
- **Console Node version:** Node 24 (`console/mise.toml`); global mise default may differ. Kill `mise exec` if it hangs past 60 s and invoke the pinned binary directly.

---

## 5. Where things live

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
| Operations runbooks | `docs/runbooks/` (`rotate-secrets.md`, `openbao-migrate.md`, etc.) |
| Historical handoff & archives | [handoff-archive.md](handoff-archive.md); `openspec/changes/archive/` |
