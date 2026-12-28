<!-- OpenSpec: TRD-TOOLSET-01 -->
# AtsaPBX — Approved Implementation Toolset, FOSS Policy & Architectural Trade-offs

This document defines the **authoritative, frozen toolset, dependency baseline, and architectural trade-off analysis** for AtsaPBX. 
All human engineers and AI coding agents MUST adhere to this baseline. Agents are strictly forbidden from introducing unapproved third-party dependencies, alternate frameworks, or redundant libraries without explicit human architectural authorization (DECISIONS D-28, D-30).

---

## 1. FOSS Policy & Security Governance Baseline

To safeguard AtsaPBX against supply-chain attacks, license liabilities, and runtime instability, all software components must comply with the following governance rules:

1. **Permissive Open-Source Licensing Only:**
   - **Allowed:** Apache 2.0, MIT, BSD-2-Clause, BSD-3-Clause, ISC; and, as clarified by D-71 (pending owner confirmation), PostgreSQL, MIT-0, BlueOak-1.0.0 and CC0-1.0. Enforced by `make sca` (OSV-Scanner); named build-only exceptions live in `quality/osv-scanner.toml`.
   - **Strictly Prohibited:** AGPL, GPL (v2/v3), LGPL, SSPL, or commercial/proprietary licenses. AtsaPBX is designed for flexible enterprise deployment (including self-hosted, on-premises, and white-label distributions); viral or copyleft licenses present severe legal liabilities for our partners.
2. **Latest Stable Releases & No Transitive Bloat:**
   - Always target the latest GA (Generally Available) stable release of any dependency. Experimental alphas, release candidates (RCs), or abandoned forks are forbidden.
   - Minimal dependency graph: Choose libraries with zero or minimal transitive dependencies to shrink the binary footprint and attack surface.
3. **Continuous Vulnerability Auditing:**
   - Automated `govulncheck` runs on every pull request and CI build to detect known CVEs in Go dependencies before code merges.
   - Container images are scanned via Trivy during CI packaging; builds with unmitigated High or Critical CVEs fail automatically, and each image's CycloneDX SBOM is archived.
   - OSV-Scanner checks both lockfiles for known vulnerabilities and licences, and gitleaks checks for committed secrets, on every build (D-71). `make quality` runs every hermetic gate locally.
4. **Standard Library First:**
   - If the Go standard library provides a capability (`net/http`, `log/slog`, `crypto/aes`, `crypto/ed25519`, `sync`, `context`), use it. Do not introduce third-party wrappers (e.g. no `logrus`, `zap`, `zerolog`).
5. **Strict Version Pinning:**
   - All Go modules must be pinned with exact semantic versions and cryptographic hashes in `go.mod` and `go.sum`.
   - All developer and CI CLI tooling must be pinned in `.mise.toml`.

---

## 2. Solution Architect Trade-off Analysis

A critical responsibility of the Solution Architect is making deliberate, documented technology choices that balance performance, developer ergonomics, operational simplicity, and long-term maintainability. 

Below is the formal architectural justification and trade-off evaluation for two fundamental platform decisions: **ConnectRPC vs. Standard REST Frameworks** and **Native `pgx/v5` vs. Heavy ORMs (GORM/Ent)**.

```
+---------------------------------------------------------------------------------------------------------+
|                                    ATSA PBX ARCHITECTURAL BOUNDARY                                      |
+---------------------------------------------------------------------------------------------------------+
|                                                                                                         |
|   WebRTC Portal / Third-Party PBX Admin                        High-Throughput Services / Workers       |
|              (HTTP/1.1 JSON)                                             (HTTP/2 gRPC)                  |
|                     │                                                          │                        |
|                     ▼                                                          ▼                        |
|   ┌─────────────────────────────────────────────────────────────────────────────────────────────────┐   |
|   │                       ConnectRPC Ingress Layer (connectrpc.com/connect)                         │   |
|   │     - Single unified Handler for gRPC, gRPC-Web, and JSON-over-HTTP                             │   |
|   │     - Single Source of Truth: Protocol Buffer Schemas (api/proto/)                              │   |
|   │     - Native HTTP/2 Streaming for Real-Time Telephony Ticks (RTCP / Presence)                   │   |
|   │     - Zero Reverse Proxies (No Envoy required for web browsers)                                 │   |
|   └────────────────────────────────────────────────┬────────────────────────────────────────────────┘   |
|                                                    │                                                    |
|                                        Hexagonal Ports & Domain                                         |
|                                                    │                                                    |
|                                                    ▼                                                    |
|   ┌─────────────────────────────────────────────────────────────────────────────────────────────────┐   |
|   │                    Database Persistence Layer (github.com/jackc/pgx/v5)                         │   |
|   │     - Explicit Connection Lifecycle Hooks for PostgreSQL 16 RLS (SET LOCAL app.tenant_id)       │   |
|   │     - Binary Stream Ingestion (pgx.CopyFrom) for 50,000+ usage ticks/sec                        │   |
|   │     - Native Support for SKIP LOCKED (Transactional Outbox / Dialer Queues)                     │   |
|   │     - Deterministic Sub-Millisecond Execution (Zero N+1 query surprises)                        │   |
|   └────────────────────────────────────────────────┬────────────────────────────────────────────────┘   |
|                                                    │                                                    |
|                                                    ▼                                                    |
|                                      PostgreSQL 16 Multi-Tenant DB                                      |
|                                                                                                         |
+---------------------------------------------------------------------------------------------------------+
```

---

### 2.1 Why ConnectRPC Instead of Standard REST Frameworks (Gin, Fiber, Echo, Chi)?

| Architectural Evaluation Criterion | Standard REST Frameworks (Gin, Fiber, Echo) | ConnectRPC (`connectrpc.com/connect`) | Solution Architect Verdict |
|---|---|---|---|
| **Contract Source of Truth & Drift** | **Manual / Fragile.** Schema defined via handwritten OpenAPI/Swagger YAML or struct annotations. Inevitably drifts from Go implementation, causing runtime parsing failures and customer integration bugs. | **Strictly Typed Protobuf.** Services, requests, responses, and field types are compiled from `.proto` files into Go code, TypeScript SDKs, and CLI tools. Breaking changes are caught at compile time by `buf lint` and `buf breaking`. | **ConnectRPC Wins.** Contact centers have dozens of complex entities (Calls, Participants, Trunks, Queues). Type safety across Go backend and TypeScript frontend eliminates an entire class of integration regressions. |
| **Ingress Protocol Flexibility & Zero Proxy** | **HTTP/1.1 JSON Only.** Serving gRPC to internal microservices or gRPC-Web to browsers requires running a separate gRPC server plus an external Envoy proxy or `grpc-gateway` process. | **Unified Dual-Protocol Engine.** A single Go HTTP handler serves: (1) standard JSON over HTTP/1.1 for browsers/cURL/webhooks, (2) gRPC-Web for frontend clients, and (3) standard binary gRPC over HTTP/2 for server-to-server calls. | **ConnectRPC Wins.** Eliminates the operational complexity, memory footprint, and latency penalty of deploying and maintaining Envoy sidecars in self-hosted enterprise deployments. |
| **Telephony Telemetry Streaming** | **Fragmented / Bolted-On.** REST lacks streaming semantics. Developers must bolt on ad-hoc WebSockets (e.g. Gorilla) or SSE libraries with separate authentication paths, different URL routes, and manual reconnection logic. | **First-Class HTTP/2 Streaming.** ConnectRPC provides built-in server-streaming and bidirectional streaming over HTTP/2 with native Go `context.Context` cancellation. Used directly for real-time RTCP-XR voice quality feeds, agent presence, and live channel events. | **ConnectRPC Wins.** Real-time telephony requires a unified streaming protocol with consistent interceptor chains (auth, rate-limiting, metrics) across unary and streaming calls. |
| **Serialization Performance & Throughput** | **JSON Overhead.** JSON reflection marshaling consumes heavy CPU and yields verbose payloads. High-throughput bursts (30+ CPS dialer launches) degrade under JSON serialization pressure. | **High-Efficiency Protobuf.** Protobuf binary serialization is 5–10x faster and produces 30–50% smaller payloads. ConnectRPC supports both Protobuf binary and JSON transparently on the wire. | **ConnectRPC Wins.** Minimizes CPU consumption during high-density concurrent calls and reduces network bandwidth on egress telemetry. |
| **Standard Library Compatibility** | **Framework Lock-In / Unsafe Hacks.** Gin and Echo require bespoke router contexts. Fiber uses `fasthttp`, which violates Go `net/http` standards, breaks standard middleware, and uses unsafe byte-string conversions that risk memory corruption. | **100% `net/http` Standard.** ConnectRPC handlers are plain standard `http.Handler` implementations. They integrate flawlessly with Go's standard library, standard middleware, OpenTelemetry, and Prometheus. | **ConnectRPC Wins.** Clean alignment with Go standard library avoids vendor lock-in and memory safety hazards. |

#### Architectural Trade-offs Accepted for ConnectRPC:
1. *Learning Curve:* Engineers familiar only with ad-hoc REST paths (e.g. `GET /api/v1/calls/:id`) must adopt Protobuf RPC style (`POST /atsap.v1.TelephonyService/GetCall`). 
   - *Mitigation:* ConnectRPC supports GET requests with query parameters for cacheable queries, and RPC method names are self-documenting.
2. *HTTP Verb Granularity:* ConnectRPC relies primarily on POST (and optional GET), departing from strict RESTful CRUD semantics (PUT/PATCH/DELETE).
   - *Mitigation:* RPC semantics represent domain intentions far better than REST verbs (e.g., `TransferCall`, `PauseRecording`, `MergeBridges` are clear RPC methods, whereas mapping them to REST `PATCH /calls/123/participants` requires ambiguous and complex payload flags).

---

### 2.2 Why Native `pgx/v5` Instead of Heavy ORMs (GORM, Ent, SQLBoiler)?

| Architectural Evaluation Criterion | Heavy ORMs (GORM, Ent) | Native `pgx/v5` with Parameterized SQL | Solution Architect Verdict |
|---|---|---|---|
| **Multi-Tenant Row-Level Security (RLS)** | **Severe Leak Risk.** PostgreSQL 16 multi-tenancy in AtsaPBX mandates `SET LOCAL app.tenant_id = '<uuid>'` scoped strictly to the current transaction. ORMs manage connection checkout and transactions opaquely; a hook misconfiguration or raw query fallback can return a "dirty" connection to the pool, leaking tenant data across organizations. | **Guaranteed Session Isolation.** `pgx/v5` provides explicit `pgxpool.Pool` lifecycle hooks (`BeforeAcquire`, `AfterRelease`) and clean `pgx.Tx` scoping. `SET LOCAL app.tenant_id` is executed deterministically at the start of every transaction, and connections are sanitized on release. | **`pgx/v5` Wins (Critical).** In multi-tenant telecommunications, cross-tenant data leakage is a catastrophic, company-ending compliance violation (GDPR, HIPAA, SOC 2). Opaque ORM connection layers cannot be trusted with RLS session state. |
| **High-Frequency Ingestion (`usage_seconds`)** | **Reflection & Query Bottlenecks.** ORMs generate individual or batched `INSERT INTO ... VALUES (...)` statements using runtime reflection over struct fields. Under 500 concurrent channels emitting 1-second usage ticks and RTCP telemetry, ORM reflection triggers massive garbage collector (GC) pauses and CPU spikes. | **Binary Stream Protocol (`pgx.CopyFrom`).** `pgx/v5` exposes PostgreSQL's native `COPY` protocol via `pgx.CopyFrom`. This streams binary rows directly into PostgreSQL tables, bypassing SQL parsing entirely and achieving **50,000+ inserts/second** at sub-millisecond latency and near-zero memory allocations. | **`pgx/v5` Wins.** Essential for meeting PRD/TRD performance targets (1-second billing tick aggregation, live call usage metering, and CDR recording). |
| **Advanced SQL Features (`SKIP LOCKED`, Partitions)** | **Awkward / Fallback to Raw.** Implementing the Transactional Outbox pattern and Dialer Queue requires `SELECT ... FOR UPDATE SKIP LOCKED` and dynamic monthly table partitioning. ORMs either lack native support or require awkward, semi-broken DSL escapes that negate the ORM's benefit. | **Native, First-Class Support.** Parameterized SQL gives the architect full access to the complete PostgreSQL 16 feature set: `FOR UPDATE SKIP LOCKED`, Common Table Expressions (CTEs), window functions, jsonb path operations, and partition routing. | **`pgx/v5` Wins.** Critical for dead-lock-free, zero-latency job dispatch in the transactional outbox worker and campaign dialer. |
| **Query Predictability & N+1 Prevention** | **Hidden N+1 Traps.** Eager loading (`Preload`) and lazy loading magic frequently hide sub-optimal query plans. A simple change to a domain model can silently trigger hundreds of database round-trips during a high-load call routing event. | **100% Deterministic Execution.** Every query executed in production is written explicitly in SQL. DBAs and architects can run `EXPLAIN (ANALYZE, BUFFERS)` directly on production SQL without guessing how an ORM might serialize relationships. | **`pgx/v5` Wins.** In telephony call setup, routing lookups must complete in under **2 milliseconds** to preserve low PDD (Post-Dial Delay). Sub-millisecond determinism cannot be compromised by ORM abstractions. |

#### Architectural Trade-offs Accepted for `pgx/v5`:
1. *Boilerplate Struct Scanning:* Developers must manually scan SQL result rows into Go structs (e.g., using `pgx.RowToStructByName` or explicit `rows.Scan`).
   - *Mitigation:* The slight increase in initial keystrokes is vastly outweighed by the elimination of runtime reflection overhead, absolute type safety, and zero hidden queries.
2. *Schema Migration Discipline:* Schema changes must be written in explicit, forward-compatible SQL migrations (`api/migrations/`) using `golang-migrate`, rather than auto-migrated by an ORM.
   - *Mitigation:* Auto-migration is dangerous in production multi-tenant systems. Explicit Expand/Contract migrations (HLD Chapter 06, T-12) are mandatory for zero-downtime upgrades.

---

## 3. Approved Go Libraries & Drivers (`api/go.mod`)

The following libraries represent the **complete, approved, and frozen dependency baseline** for AtsaPBX:

| Category | Approved Package | Permissive FOSS License | Purpose & Justification | Status |
|---|---|---|---|---|
| **Database Driver & Pool** | `github.com/jackc/pgx/v5` (`pgxpool`) | MIT | High-performance PostgreSQL 16 driver; binary wire protocol, native connection pool, connection lifecycle hooks for RLS (`app.tenant_id`), `pgx.CopyFrom`. | **Mandatory** |
| **Database Migrations** | `github.com/golang-migrate/migrate/v4` | Apache 2.0 | Deterministic schema migrations. Zero-downtime Expand/Contract forward compatibility. | **Mandatory** |
| **API & RPC Framework** | `connectrpc.com/connect` | Apache 2.0 | ConnectRPC implementation for Go. Direct browser HTTP/1.1 JSON, gRPC-Web, and HTTP/2 gRPC compatibility. | **Mandatory** |
| **Protobuf Runtime** | `google.golang.org/protobuf` | BSD-3-Clause | Protocol Buffer serialization, reflection, and code-generation runtime. | **Mandatory** |
| **Event Bus & Messaging** | `github.com/nats-io/nats.go` | Apache 2.0 | High-throughput NATS JetStream 2.10+ client for durable asynchronous domain event streaming. | **Mandatory** |
| **WebSocket Client** | `github.com/gorilla/websocket` | BSD-2-Clause | Low-latency WebSocket client for Asterisk REST Interface (ARI) Stasis event loop. | **Mandatory** |
| **Identifiers** | `github.com/google/uuid` | BSD-3-Clause | RFC 4122 UUID v4 generation for `tenant_id`, `call_id`, `participant_id`. | **Mandatory** |
| **Password Hashing** | `golang.org/x/crypto/argon2` | BSD-3-Clause | Argon2id password hashing for PBX extensions and user credentials (OWASP recommended). | **Mandatory** |
| **Metrics** | `github.com/prometheus/client_golang` | Apache 2.0 | Prometheus metrics instrumentation (`prometheus/promhttp`) for RTCP-XR and telephony counters. | **Mandatory** |
| **Distributed Tracing** | `go.opentelemetry.io/otel`<br>`go.opentelemetry.io/otel/trace` | Apache 2.0 | OpenTelemetry distributed tracing and W3C `traceparent` propagation across bounded contexts. | **Mandatory** |
| **Unit Testing Assertions** | `github.com/stretchr/testify` | MIT | Clean test assertions (`assert`, `require`) for unit and integration suites. | **Mandatory** |

---

## 3a. Console Dependencies (`console/package.json`)

The Phase A console's complete, exact baseline is **[D-68](DECISIONS.md)**:
React 19.2, React Router 8 (Data Mode), TanStack Query 5, Connect 2 with
`@bufbuild/protobuf` and `protoc-gen-es` 2, TypeScript 7, Vite 8, Vitest 4
with jsdom, Testing Library, MSW 3, and Playwright, and — dev-only, by the
D-68 amendment of 2026-10-14 — Oxlint with oxlint-tsgolint as the linter.
All MIT or Apache-2.0.
Pinned with `npm install --save-exact`, locked by the committed
`package-lock.json`, installed in CI with `npm ci`, and audited with
`npm audit --omit=dev --audit-level=high`. Node 24 and npm 11 are pinned by
`console/mise.toml`. Anything outside D-68 needs a new decision.

**Forbidden in the console:** Webpack, Create React App, Next.js, TanStack
Router, Redux, Zustand, Jest, Cypress, Axios, GraphQL clients, CSS-in-JS
runtimes, and component kits.

**Console test tiers.** These mirror the backend's tiers, and every one runs before a console task is
done (`make console-check` runs them in order):

| Tier | Command | What it proves |
|---|---|---|
| Lint | `make console-lint` | Oxlint, type-aware (`.oxlintrc.json`): hook rules, accessibility, promises, exhaustive switches; every finding fails, and a rule is turned off only with its reason in the config |
| Unit and component | `make console-test` | Typecheck, then Vitest with jsdom and MSW: adapters, components, routes, the adapter-boundary scan |
| e2e | `make console-e2e` | Playwright in Chromium with the API mocked (`e2e/*.spec.ts`): keyboard use, focus, layout at 1280 px and 390 px |
| Integration | `make console-integration` | Playwright against the real API on the Tilt rig (`e2e/*.rig.spec.ts`): sessions, cookies, server errors, Mailpit email |
| UAT | `make console-uat` | The HLD-18 user journeys end to end on the rig (`e2e/uat/*.uat.spec.ts`), as a person does them |

The integration and UAT tiers fail, never skip, when the rig is down
(`ATSAPBX_RIG_REQUIRED=1`). Run outside those targets, the same specs skip
with a reason. `make console-audit` and `make console-build` complete the gate.

---

### Engine interfaces: ARI, AMI, Stasis, sorcery

Their documented behaviour, their undocumented limits, and how each one
fails are in [`ASTERISK-INTEGRATION.md`](ASTERISK-INTEGRATION.md) — read
it before changing anything that talks to the engine. Every entry there
is something that cost debugging time once, and each fails in a way that
names something other than itself.

## 4. Explicitly Forbidden Dependencies & Anti-Patterns

Any pull request, commit, or agent-generated code containing the following will be **immediately rejected** by automated linters and CI review gates:

| Forbidden Dependency / Pattern | Why It Is Forbidden | Approved Alternative |
|---|---|---|
| **GORM / Ent / SQLBoiler** | Bypasses PostgreSQL RLS session variables, encourages untracked database mutations, causes N+1 query performance degradations. | Raw parameterized SQL with `github.com/jackc/pgx/v5` and `pgxpool`. |
| **Gin / Fiber / Echo / Chi** | Introduces dual-stack API drift, inconsistent error serialization, non-standard HTTP hacks (`fasthttp`), and bypasses ConnectRPC type-safety. | `connectrpc.com/connect` handlers with standard `net/http.Handler`. |
| **Logrus / Zap / Zerolog** | Redundant third-party logging packages that fragment log output and introduce unnecessary dependencies. | Go standard library `log/slog` with custom JSON formatting and PII scrubbing. |
| **Third-Party Asterisk Clients** (e.g. `cyolo/ari`, `nadir/ari`) | Heavy external abstractions that obscure correlation tokens, bridge control, and channel swapping during attended transfers. | Internal lean adapter under `api/internal/telephony/acl` using `gorilla/websocket` and `net/http`. |
| **Global Mutable State** | Package-level global variables (`var db *pgxpool.Pool`) prevent test isolation, race-condition safety, and multi-tenant isolation. | Dependency injection via constructor functions (`NewService(deps...)`). |
| **Arbitrary Unpinned Tools** | Running `go install ...@latest` in CI or Docker builds causes non-reproducible environments and supply-chain vulnerabilities. | Tooling pinned in `.mise.toml`. |
| **Copyleft / AGPL / Proprietary Libs** | Legal liability for self-hosted enterprise deployments and commercial partner distribution. | Permissive FOSS libraries (MIT, Apache 2.0, BSD-3-Clause) only. |

---

## 5. Developer & CI Toolchain (`.mise.toml`)

All developer environments and CI pipelines execute tools managed strictly by `mise`:

| Tool | Version | Config File | Purpose |
|---|---|---|---|
| **Go** | `1.26` (1.26.12; D-71) | `.mise.toml` | Application compilation, unit testing, benchmark execution |
| **golangci-lint** | `2.13.1` (pinned) | `.mise.toml`, `.golangci.yml` | Strict static analysis: correctness, security (gosec), error wrapping, contexts, HTTP bodies, SQL rows, style and complexity; dependency boundary linting (D-71) |
| **govulncheck** | `v1.7.0` (pinned in `mise run vuln` and the CI workflow) | CI Pipeline | Continuous scanning for known Go vulnerabilities and CVEs |
| **buf** | `1.40+` | `api/buf.yaml` | Protocol Buffer compilation, linting, and breaking change detection |
| **gotestsum** | `1.13.0` (pinned) | `.mise.toml` | JUnit-XML test reporting for CI test history and trends |
| **Tilt** | `0.37.8` (pinned) | `.mise.toml`, `Tiltfile` | Local orchestration and the dev loop: Go live update, console dev server, proto regeneration; compose owns topology (D-60) |
| **GNU Make** | host (recipe-only, unpinned by design) | `Makefile` | Workflow entrypoint; `mise run` tasks delegate to `make` targets. Make executes nothing itself — every tool a recipe invokes resolves via the mise pins above (D-60) |
| **docker** | `24+` | Host / CI | Local dev stack (`docker compose`) and production image builds |
| **trivy** | `0.75.0` (pinned) | `.mise.toml` | Container image scanning for OS-level and binary CVEs, and CycloneDX SBOMs (`make image-scan`, `make sbom`; D-71) |
| **osv-scanner** | `2.6.0` (pinned) | `.mise.toml`, `quality/osv-scanner.toml` | Dependency vulnerabilities and licence allowlist over `api/go.mod` and `console/package-lock.json` (`make sca`; D-71) |
| **gitleaks** | `8.30.1` (pinned) | `.mise.toml`, `quality/gitleaks.toml` | Committed-secret scanning, working tree and history (`make secrets`, `make secrets-history`; D-71) |
| **gocover-cobertura** | `v1.5.0` (pinned, `go run`) | `scripts/coverage-go.sh` | Converts the merged Go coverage profile to Cobertura for CI (MIT) |
| **SIPp** | `3.7+` | Test harness | SIP load testing, CPS burst benchmarks, and WebRTC simulation |
| **Mailpit** | `v1.21.8`, pinned by digest (MIT) | `deploy/docker-compose.yml` | **Dev rig only.** Captures the mail the app sends (password resets, invitations) so developers and the identity e2e suite can read it; production names a real SMTP server. Vetted under §6 for `identity-accounts-and-sessions` (design D10) |

### CI provider abstraction

The CI contract is provider-agnostic: `mise run ci` (`docs → lint → vuln → test`)
plus image build, Trivy scan, test-report publishing, and (on `main`) image
push + deploy. GitHub Actions (`.github/workflows/`) is the current
implementation of that contract (D-105; the `Jenkinsfile` is kept as a
reference but not run) — not the contract itself. Any CI provider (GitHub Actions, GitLab
CI, …) that implements the same stages in the same order satisfies it; no
document may require a specific provider, only the contract.

---

### Google OpenID Connect (D-67, D-83)

`github.com/coreos/go-oidc/v3` (Apache-2.0) and
`golang.org/x/oauth2` (BSD-3-Clause) implement the installation-wide
Google client. `github.com/go-jose/go-jose/v4` (Apache-2.0) is their
transitive JOSE dependency; it is pinned at the fixed release selected
by OSV-Scanner.

### Server and operations tools (D-109, `prod-readiness`)

Approved by the owner on 2026-12-28 for the staging and production
stacks on the shared Hetzner host. None is linked into the Go binary or
shipped in the console. Each is pinned (version and image digest, or
distribution package) and scanned with Trivy and OSV-Scanner by the
task that first adds it; a row says "vetting open" until that is done
and clean.

| Tool | Licence | Where | Version / pin | Vetting (§6) |
|---|---|---|---|---|
| **OpenBao server** (official `quay.io/openbao/openbao`; `ghcr.io/openbao/openbao` serves the same index digest; also the Agent, the staging unsealer and the CI dev-mode container) | MPL-2.0 (run as a separate process, never linked) | server compose, `secrets` network only (OQ-11) | **2.7.4** (released 2026-12-17; usable from 2026-12-31 under the two-week rule), index digest `sha256:6e7c059d654591ae0bc342e9d86d7f8e8c63ecc3353d1b7ea9087da302969908` (amd64 `sha256:e4041d79e8d97bb94101afcaf3aee114717f4173ca2c68576ef6c815aaa5475f`, arm64 `sha256:2ddfc649cc122f32af90dbed4c90c0881b869f06720d739b5cd7ac2e0bcd3eb5`). Recommended form: only `/usr/bin/bao` (static Go 1.27.5 binary) copied from that digest onto `gcr.io/distroless/static-debian12:nonroot`, the app image's base (design D14.9). 2.7.3 rejected: it also ships go-jose v4 4.1.4, affected by the same advisories (fixed in 4.1.5/4.1.6) | **Vetted 2026-12-28, one residual HIGH awaiting the owner's acceptance.** No newer release (2.7.4 is the latest tag); upstream `main` has dropped go-jose v3 (Okta SDK removed, `hashicorp/cap` 0.16), not yet released. `govulncheck` (binary mode, latest): GO-2026-6810/6812/6813 called and GO-2026-6811 present, all in `github.com/go-jose/go-jose/v3` 3.0.5, no fix; go-jose v4 4.1.9 and the Go 1.27.5 stdlib clean. OSV-Scanner 2.6.0 (arm64): the same go-jose v3 IDs, plus `busybox` 1.38.0-r9 (ALPINE-CVE-2025-60876, CVE-2026-124747 wget; CVE-2026-38753 awk; CVE-2026-38755 ash; fixed in 1.38.0-r11). Trivy 0.75.0 (amd64 and arm64, cached DB of 2026-11-05, fresh downloads failed on the network): 1 HIGH (go-jose v3 CVE-2026-116587 = GO-2026-6810), 0 CRITICAL, no HIGH in the Alpine packages. **Dispositions:** go-jose v3 is pulled in only by the Okta (`okta-sdk-golang/v2`), JWT/OIDC and Kubernetes (`hashicorp/cap` 0.14) auth methods; the stack mounts only AppRole and token, no machine policy may write `sys/auth`, the root token is revoked; so the code is not reachable in our use. **Residual HIGH accepted only with the owner's written waiver (security trade-off, task 2.2)**; re-vet and move on the first release without go-jose v3. busybox: removed by the distroless form; if the official image is used unchanged instead, not reachable (no untrusted input reaches wget, awk or the shell) but also needs the waiver |
| OpenBao Go client `github.com/openbao/openbao/api` | MPL-2.0 (used unmodified) | only if a task imports it; the design needs none (D14.5) | not imported | Vetted (`govulncheck`, OSV) only if a task imports it |
| **restic** | BSD-2-Clause | host package, installed by `bootstrap.sh` (OQ-4); repository on the same host under `/var/backups/atsapbx/<env>` | distribution package, version recorded by task 7.1 | Vetting open (task 7.1) |
| **Prometheus**, **Alertmanager**, **node_exporter**, **blackbox_exporter** | Apache-2.0 | server compose, one set per stack, internal only, `mem_limit` each (OQ-5) | images pinned by digest in task 8.3 | Vetting open (task 8.3) |
| **nmap** | NPSL | ephemeral CI job only (`security-scan.yml`), never shipped (OQ-7) | runner package, version logged by the job | CI-only; licence rule for shipped code does not apply |
| **sslscan** | GPL-3.0 | ephemeral CI job only, never shipped (OQ-7) | runner package, version logged by the job | CI-only; licence rule for shipped code does not apply |

## 6. Dependency Addition Protocol

If an engineer or AI agent identifies a genuine need for a new external Go package:

1. **Verify Standard Library:** Confirm that Go's standard library (`net`, `crypto`, `os`, `encoding`, `sync`) cannot fulfill the requirement cleanly.
2. **License Compatibility Check:** The library must possess a permissive open-source license (**MIT, Apache 2.0, BSD-2/3-Clause**). AGPL, GPL, or proprietary licenses are strictly forbidden.
3. **Maintenance & Security Review:** Must have active maintenance, zero open high/critical CVEs, and minimal transitive dependencies.
4. **Approval Gate:** Record the proposal in an OpenSpec change artifact (`openspec/changes/<change-name>/proposal.md`) citing the architectural justification and trade-off analysis before merging to `main`.
