# AtsaPBX — Decision Log

Decisions already taken, with the reasoning. **Read this before proposing an
alternative** — most obvious suggestions have already been considered and
rejected for reasons that are not visible in the documents themselves.

Append-only. Add new entries at the bottom with a date.

---

## Commercial

**D-01 · We are a software vendor, not an operator.**
Partners deploy on their own infrastructure, bring their own carriers and their
own AI provider keys, and bill their own customers. Keeps our costs fixed while
partner revenue is variable, removes us from carrier and AI billing entirely,
and lets a partner in a market we have never operated in adopt us without
waiting for us to sign anything local.

**D-02 · Pricing is per concurrent channel, with unlimited extensions.**
Per-seat pricing is what we position against. Unlimited extensions is a
deliberate difference from the closest comparable product, whose extension caps
are a recurring complaint. One-line sales message: you pay for how many calls
happen at once, never for how many people you employ.

**D-03 · Two pricing shapes, for two buyers.**
Capacity tiers for direct sales; a flat pooled-channel Operator licence for
partners. A partner running fifty tenants will not accept re-sizing their
licence every time one client hires.

**D-04 · Language Services is priced as a capacity licence, not revenue share.**
In a self-hosted model we cannot see the minutes, so any per-minute share
depends on partner self-reporting — unenforceable in practice, and it poisons
the relationship the day you audit it. Usage-based pricing belongs in our own
SaaS, where the meter is ours.

**D-05 · Partners supply their own AI credentials.**
Removes per-minute inference cost from our margin, satisfies data-residency
requirements, and proves the no-lock-in positioning. We sell the pipeline and
orchestration, not the model.

**D-06 · "Zero-cost open-source AI" is not a claim we make.**
Self-hosted models are free of licence cost, not free of cost — they need GPUs
and someone to run them. The accurate and still-strong claim: no per-minute fee
to us, and no obligation to use any particular provider.

---

## Requirements that were corrected

**D-07 · Availability is 99.95%, not 99.999%.**
Five nines is 26 seconds of downtime a month end to end, including carriers,
cloud and our own deploys. Nobody at this size achieves it, and the number
becomes a contractual liability the day a customer's lawyer reads it.

**D-08 · 50,000 concurrent channels is per region, not per node, and is a
year-three scale point.**
One media node handles hundreds to low thousands depending on workload. 50,000
concurrent is 150–250 nodes and a six-figure monthly infrastructure bill. The
architecture must not preclude it; nothing should be over-built for it now.

**D-09 · Answering-machine detection targets ≤3.5 seconds, not 1.2.**
Detection needs 2–4 seconds of audio to be reliable. Forcing a faster decision
drives false positives, which means hanging up on real people — a
customer-experience failure and a regulatory exposure. The metric that matters
is the false-machine rate, not speed.

**D-10 · Specialist dispatch contacts candidates simultaneously.**
One ring cycle is 15–20 seconds, so sequential contact with tier roll-over
cannot meet a 15-second target under any circumstances. Simultaneous contact
with first-accept-wins is the mechanism; roll-over is the escalation path only.

**D-11 · Capacity rejection uses a resource-exhaustion response, not a
busy-destination response.**
A busy signal tells the carrier the *destination* is busy, which corrupts the
partner's answer-seizure statistics and hides the real cause when they
investigate. Resource exhaustion also lets the carrier reroute.

**D-12 · Licence enforcement degrades, never disables.**
A phone system that stops working over a billing state is a liability no
revenue justifies. Emergency calls connect in every licence state — valid,
expired, degraded, over-capacity or tampered — and that path cannot be gated.

**D-13 · Hardware fingerprinting must be weighted and tolerant.**
A rebuilt cloud instance changes its network address; a migrated virtual
machine changes its host identifier. A strict fingerprint locks out a working
phone system for a reason the partner cannot diagnose. False lockouts are the
largest single support-cost driver in licensed software. Three of five
attributes matching, self-service reactivation, warn-and-recheck rather than
hard fail.

**D-14 · A short offline grace makes our entitlement service critical
infrastructure.**
If it is unreachable for longer than the grace period — our outage, a
certificate expiry, a DNS fault — every partner degrades simultaneously. That
is a self-inflicted mass outage and a worse business event than some licence
leakage. Requires high availability, a status page, warnings from day two, an
emergency extension procedure, and a manually issued long-term offline licence
for air-gapped deployments.

---

## Architecture

**D-15 · We do not build telephony from first principles.**
We orchestrate a mature open-source media engine through its programmable
interface. Removes protocol engineering risk, years of time to market, and
gives instant carrier compatibility. Our IP is the control plane, the AI media
pipeline, the dispatch engine, the API layer and the licensing system.

**D-16 · All call logic lives in application code; telephony configuration
holds entry points only.**
Logic in configuration files is untestable, unversionable and unreviewable.

**D-17 · A Participant is not a Channel.** *(historically named "Leg";
renamed by D-32.)*
A call is a meeting; a participant is one party's participation in it. One
participant may traverse several engine channels — a transfer replaces
channels while the participant's involvement and billable duration continue
unbroken. Billing by channel would split one 8-minute participation into two
shorter calls. The channel-swapping mess lives entirely in the
anti-corruption layer.

**D-18 · A Call is an aggregate of N participants, never "caller and
agent".** *(historically "N legs"; renamed by D-32.)*
Two participants today, three when a supervisor joins, three or more for
interpreting. Modelling it as two named parties means new columns for every
future case, and "how many minutes did we buy from this interpreter" has
nowhere to look.

**D-19 · Supply our own identifier when originating.**
The engine accepts a caller-supplied channel identifier. Using it makes
correlation exact instead of a guess under concurrency — matching on dialled
number and timestamp is a guess, and at 30 calls per second it is a wrong one.

**D-20 · Modular monolith, ports and adapters, not microservices.**
Roughly a third less infrastructure and integration work, with no scaling
penalty below the target concurrency. Modules extract later if justified.

**D-21 · Compliance is pure functions, not an aggregate.**
No state, no I/O, everything passed in, a verdict returned. Exhaustively
testable in milliseconds, independently auditable, impossible to bypass — which
is what lets us answer a regulator with evidence.

**D-22 · IVR and call flows are data the domain interprets.**
Not dialplan, not procedural code. A node graph; execution is a pure fold from
current node plus event to next node plus commands. This gives the visual
builder, the API, versioning and rollback later as near-free additions, and
makes the most logic-heavy part of the system testable with no telephony.

**D-23 · AI subscribes to copied audio and is never in the call path.**
An AI failure can degrade a feature. It can never degrade a call.

**D-24 · Twelve extensibility seams, four of which cost months to retrofit.**
`tenant_id` everywhere from commit one · Call as N participants · API-first
from the first commit · per-participant per-second usage records emitted
even though nothing consumes them yet. Historical usage data you never wrote
cannot be recreated.

---

## Process

**D-25 · The walking-skeleton spike comes before any specification.**
Specifications written before a real call has been through the system are
guesses, and an agent implements guesses faithfully. Ten days, local rig first
(no carrier needed), carrier when it arrives, then delete the code and keep
the findings.

Development SIP setup (local rig):
- Asterisk configured with local SIP peers (extensions 1001-1999)
- No SIP trunks configured
- WebRTC works locally via WSS
- Test SIP endpoint (pure Go, `sipgo`) simulates external caller

Carrier integration happens AFTER the core call path works. It uses the same
architecture — just add trunk configuration. No code changes required.

**D-26 · Dependency-first ordering within a release, risk-first across it.**
Tenancy is the correct first dependency and the wrong first build. Prove the
media path before building on assumptions about it.

**D-27 · Power dialling before predictive.**
Power dialling proves the whole loop. Predictive is a pacing algorithm on top of
a loop that already works. Doing both at once means debugging pacing mathematics
and telephony plumbing simultaneously, with no way to tell which is broken.

**D-28 · Machine gates over human review.**
The builder is also the reviewer and the author of the prompt that generated the
artefact — self-review catches little. Push everything checkable into CI and
reserve human judgement for "is this the right shape" and "does this match the
business intent". No change merges the day it was generated.

**D-29 · OpenSpec for per-change artefacts; TRD documents stay separate.**
Proposal, delta specs, design and tasks live in change folders and archive into
living specs. The domain model, HLD, data model, API contract and test strategy
are cross-cutting and stay in `docs/`. BRD and PRD are never converted into
OpenSpec specs — different audiences, different lifecycles.

**D-30 · No bulk-installed agent skills from marketplaces.**
Skills are instructions steering an agent that writes and commits code. Bulk
installation of unreviewed instruction files is a supply-chain risk that no
dependency scanner catches, because the payload is prose. Write our own few.

**D-31 · Scaled-down DDD.**
Keep: ubiquitous language, bounded contexts, aggregates with invariants, domain
events, ports and adapters, one anti-corruption layer for the media engine.
Drop: event sourcing, CQRS as an architecture, a repository per entity, value
objects for everything, factories, domain services by default.

**D-32 · Participant replaces Leg as the domain term (2026-09-05).**
Same concept D-17/D-18 defined — one party's participation in a Call,
distinct from an Asterisk Channel — renamed for clarity before any code or
OpenSpec spec shipped using the old name. `CallParticipant` is the explicit
entity name where precision matters (e.g. the Call aggregate's child
collection); `Participant` is the short form used elsewhere. No behavioural
change — terminology only.

**D-33 · ConnectRPC as the sole API ingress standard (2026-09-05).**
Protobuf schema-first contracts generate Go handlers, web TypeScript clients,
and CLI tools with compile-time backward-compatibility checks (`buf breaking`).
ConnectRPC serves standard JSON over HTTP/1.1 for browsers, webhooks, and cURL,
alongside high-throughput binary gRPC over HTTP/2, eliminating the operational
and memory overhead of an external Envoy reverse proxy in partner on-premise
deployments. First-class HTTP/2 server streaming supports real-time RTCP-XR
telemetry and presence feeds with unified authentication interceptors.
Secondary REST frameworks (Gin, Fiber, Echo) are prohibited to eliminate schema
drift and redundant router middleware.

**D-34 · Native pgx/v5 with parameterized SQL over heavy ORMs (2026-09-05).**
Multi-tenancy mandates PostgreSQL 16 Row-Level Security (`SET LOCAL app.tenant_id`)
scoped strictly per transaction. ORMs (GORM, Ent) obscure connection pooling and
transaction lifecycle, creating unacceptable cross-tenant data leak risks.
High-frequency call metering requires native binary stream ingestion
(`pgx.CopyFrom`) to sustain 50,000+ inserts/sec for 1-second usage ticks and RTCP
metrics without garbage collection spikes. Parameterized SQL provides native
support for `SELECT ... FOR UPDATE SKIP LOCKED` (transactional outbox and dialer
queues) and eliminates unpredictable N+1 query plans during sub-2ms call routing.

**D-35 · Permissive FOSS and continuous supply-chain scanning (2026-09-05).**
Only permissive open-source licenses (Apache 2.0, MIT, BSD 2/3-Clause, ISC) are
approved. Copyleft (GPL, AGPL) and proprietary licenses are strictly prohibited to
protect partner appliance distributions from legal liability. All dependencies
must be pinned in `go.mod` and `.mise.toml`. Pull requests and CI builds are
strictly gated on `govulncheck` and Trivy container vulnerability scanning.

**D-36 · React + TypeScript for Portal (2026-09-06).**

**Decision:** The AtsaPBX portal (Admin UI, Agent UI, Supervisor Dashboard,
Partner Portal) will be built with React + TypeScript.

**Context:** Need to decide frontend technology for the portal. The portal is a
consumer of the ConnectRPC API, just like partners.

**Alternatives:**
- HTMX: Simpler, server-rendered. Rejected because agent workspaces, supervisor
  dashboards, and wallboards require rich, stateful UI.
- Vue.js: Lighter than React. Rejected because ConnectRPC TypeScript support
  less mature.
- Svelte: Emerging. Rejected because smaller ecosystem and ConnectRPC support
  less mature.
- Vanilla JS: No build step. Rejected because no type safety and harder to
  maintain at scale.
- Angular: Full framework. Rejected because too heavy for solo engineer.

**Rationale:**
- ConnectRPC generates TypeScript clients from Protobuf (type safety end-to-end)
- Rich, stateful UI required (agent workspaces, live wallboards, real-time
  presence)
- Largest ecosystem, best AI agent support for React + TypeScript
- Solo engineer friendly - most documented stack
- Same stack partners will use for their own portals

**Consequences:**
- Portal consumes same ConnectRPC API as partners (no privileged path - D-24)
- Portal serves as reference implementation for partners
- Partners can build their own portals using the same patterns
- Portal deployment: static SPA served from CDN or nginx
- Frontend package management: npm/yarn

**Related Decisions:** D-33 (ConnectRPC sole API ingress), D-24 (API-first)
**Traceability:** BRD §2.4, PRD EPIC-10

**D-37 · Third-party agent skills allowed upon explicit owner approval (2026-09-06).**

Amends D-30. D-30's default stands: bulk installation of unreviewed
marketplace skills stays prohibited — prose that steers an agent with commit
access is a supply-chain risk no dependency scanner catches. What changes: a
third-party skill MAY be installed once the owner has explicitly approved that
specific skill, in a separate message, after its contents (SKILL.md plus any
scripts or commands it ships) have been reviewed. Approval is per skill, never
bundled — `--all`-style bulk installs remain prohibited even under this
amendment. Each approval and the skill's provenance (source repository and
commit) are recorded alongside the installed skill. This amendment satisfies
the "explicit human architectural authorization" clause of TOOLSET.md §5, so
no TOOLSET.md change is required.

**D-38 · Structured `slog` logging with mandatory redaction is the platform logging standard (2026-09-06).**

**Decision:** All application logs are emitted through Go's standard-library
`log/slog` as JSON, through a single shared handler in `internal/logging`. The
handler applies the mandatory field envelope (D-39) and a redaction layer that
masks telephone numbers and replaces any field whose name is `password`,
`secret`, `api_key`, `token`, or `credential` with `[REDACTED]`. Call audio and
transcript content are barred from log lines.

**Context:** The platform's observability design (HLD `07-observability.md`) and
its credential-isolation obligations (PRD INV-11, BRD BR-15) both require that
logs be machine-parseable, correlatable, and free of secrets and PII. Without a
single enforced standard, each bounded context invents its own format and its
own idea of what is safe to log — and a credential leaked once into logs,
diagnostics or error paths is unrecoverable exposure (BR-15).

**Alternatives:**
- Third-party logging packages (`logrus`, `zap`, `zerolog`): rejected — redundant
  given `log/slog`, and forbidden by TOOLSET.md §1.4 (standard library first).
- Unstructured text logs: rejected — PII/secret scrubbing is impractical, and
  collection/alerting tools lose the structured fields D-39 requires.
- Redaction left to each call site: rejected — a caller forgetting to redact is
  exactly how a credential reaches a log. Central redaction at the handler
  boundary is the only place every caller is covered by default.

**Consequences:**
- All services and the eventual portal backend log through `internal/logging`.
- A test gate asserts the D-39 field set and the redaction behaviour; a log line
  containing a known secret pattern fails CI.
- Scrubbers in diagnostic bundles and exports reuse the same redaction rules.

**Related Decisions:** D-39 (mandatory fields), D-35 (approved toolset)
**Traceability:** PRD INV-11; BRD BR-15; HLD `07-observability.md` §3.1

**D-39 · Mandatory structured log fields (2026-09-06).**

**Decision:** Every log record MUST carry the fields below; what MUST NOT be
logged is equally normative.

| Field | Description | Required |
|---|---|---|
| `timestamp` | ISO 8601 with timezone | ✅ |
| `level` | Log level (debug, info, warn, error, fatal) | ✅ |
| `call_id` | Correlation ID for call (if applicable) | ✅ |
| `tenant_id` | Tenant identifier | ✅ |
| `trace_id` | OpenTelemetry trace ID | ✅ |
| `msg` | Human-readable message | ✅ |
| `module` | Source module | ✅ |

**What MUST NOT be logged:** secrets, API keys, passwords, tokens, call
audio/transcripts (unless explicitly enabled for a supported feature), and PII
(unless required for debugging and logged with explicit consent).

**Context:** Named by HLD `07-observability.md` §3.2 and by the in-house agent
skills as "the D-39 fields" before this entry existed — this entry makes the
decision the citations point at.

**Alternatives:** A looser "log what is useful" policy: rejected — a support
engineer resolving a dispute in under 10 minutes (BRD §11) needs every record
correlatable by `call_id`/`tenant_id`/`trace_id`; an auditor needs to *prove*
secrets were never logged (INV-11).

**Consequences:** Implemented by the shared handler in `internal/logging`
(D-38); the field set is part of the CI log-inspection gate.

**Related Decisions:** D-38 (logging standard)
**Traceability:** HLD `07-observability.md` §3.2; PRD INV-11; BRD BR-15

**D-40 · Go Coding Standards Adoption (2026-09-06).**

**Decision:** All Go code — human-written or agent-generated — follows the
house Go coding standards in `docs/hld/13-coding-standards.md`, which are
normative and reference the [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments)
and the [Uber Go Style Guide](https://github.com/uber-go/guide/blob/master/style.md)
instead of copying them.

**Context:** AI agents write most of this project's Go code. Without
enforceable standards, agent output drifts in quality and reintroduces
classic Go failure modes (leaked goroutines, copied mutexes, swallowed
errors, untestable nesting). The audience includes Go beginners, so the
rules must be few, simple, and machine-checkable.

**Key Principles:**
1. Spec-Driven Development: specifications are law — implement only what
   OpenSpec delta specs, Protobuf contracts, and migration SQL describe.
2. Error handling: always handle, wrap (`%w`), and return; blank-identifier
   ignores follow the scoped rule in HLD 13 §2 (never on
   behavior-affecting I/O).
3. Context propagation: `context.Context` is the first argument of all I/O
   operations.
4. Concurrency safety: mutexes by pointer, every goroutine has a documented
   exit strategy, channel ownership is explicit.
5. Line of sight: happy path left-aligned, errors return early.

**Alternatives:**
- No standards: rejected — inconsistent agent-generated code quality.
- Full Uber guide adopted verbatim: rejected — too verbose for agents and
  drifts with upstream; we link it instead of copying it.
- Custom from-scratch standards: rejected — not industry proven.

**Consequences:**
- All new code must pass `gofmt`, `go vet`, and `golangci-lint` (including
  the `depguard` ACL rule and `goimports` grouping); CI fails otherwise.
- Agents are instructed via the role prompt in HLD 13, Appendix A.
- Existing code is refactored incrementally, not all at once.

**Related Decisions:** D-24 (API-first), D-28 (machine gates), D-33
(ConnectRPC), D-35 (toolset)
**Traceability:** TRD Tech stack; HLD `13-coding-standards.md`; TOOLSET.md

**D-41 · Media engine stance: Asterisk retained; portability via contract (2026-09-07).**

**Decision:** Keep Asterisk 22.x LTS as the sole media engine. Future
engines are made pluggable through the `MediaGateway` capability
contract plus the `mediatest` conformance suite — not through
multi-engine support, and never by reshaping the ports to fit a
candidate.

**Context:** Four candidates evaluated against the port surface.
FreeSWITCH fits the shape (ESL control, UUIDs + channel variables,
bridge mixers) but has no business driver — paying its adapter cost now
buys nothing. LiveKit is a different media architecture (rooms/tracks,
no PSTN originate or channel correlation). Diago-as-engine inverts D-15
(protocol risk moves into our process). VoiceBlender fails D-15 on
maturity (months old) and D-05/D-23 on provider-coupled, in-path AI.

**Alternatives:**
- Adopt FreeSWITCH now: rejected — real adapter + container + config +
  CDR work with zero product benefit today; the option stays open via
  the contract.
- Adopt LiveKit, Diago, or VoiceBlender as engine: rejected — role
  mismatch (LiveKit), locked-decision conflict (Diago vs D-15),
  maturity + AI-posture failure (VoiceBlender).
- Do nothing beyond the interfaces: rejected — portability would stay
  folk knowledge instead of an executable gate.

**Consequences:**
- A future engine proves fit by passing `mediatest`; unsuitable
  candidates die at design review, never mid-build.
- Exactly one engine stays wired (Asterisk) until a D-logged revisit
  with a business driver.
- Watch, don't adopt: VoiceBlender revisited in 18–24 months if it
  hardens; LiveKit only if video/meetings ever enters scope (out
  through R3).

**Related Decisions:** D-15 (orchestrate, don't build), D-20 (modular
monolith), D-24 (API-first)
**Traceability:** BRD FBR-R1-01/FBR-R1-03; PRD EPIC-02/EPIC-03; HLD
`01-architecture.md` §2, `04-bounded-contexts.md` §1

---

**D-42 · `identity` stays in-process; the port seam preserves the split
option (2026-09-07).**

**Decision:** `identity` is a bounded context inside the modular
monolith, not a separate service — now or at R1. The ports-and-adapters
seam keeps extraction possible later; nothing is built now to enable it.
If a context is ever extracted first, it will not be this one.

**Context:** Asked directly whether `identity` is "the user service" and
whether it could become a microservice. It is narrower than a user
service (tenants, principals, credentials, RBAC, audit — not extensions,
agents or queues; a principal signs into the portal, an extension
registers a phone, and conflating them is a modelling error the schema
already avoids) and the split question is worth answering once rather
than repeatedly.

The code is genuinely standalone today: `identity` imports zero other
bounded contexts, everything crosses a port interface, and `tenant_id`
plus tenant-partitioned NATS subjects mean distributed tenancy needs no
retrofit. The coupling that would actually bite is not in the code:

- **The shared database.** `identity` and `telephony-core` share
  `atsapbx` and both rely on `SET LOCAL app.tenant_id`. Splitting means
  splitting the schema, and the moment `calls.tenant_id` cannot be a
  foreign key to `tenants.id`, a database-enforced invariant becomes an
  eventually-consistent one. Port discipline does not avoid this.
- **`ValidateToken` reads the database per request** — deliberately, so
  disabling an account takes effect immediately rather than at token
  expiry. Across a network boundary that becomes an RPC on every call,
  and the caches that fix it reintroduce the window the design closed.

**Alternatives:**
- Extract `identity` as a service now: rejected — pays distributed-system
  cost (schema split, per-request RPC, an auth outage that takes down
  everything rather than one feature) against no current scale need
  (D-08: 50,000 concurrent is a year-three point).
- Merge identity into telephony-core to avoid the seam entirely:
  rejected — the seam is what makes the option cheap to keep, and
  Tier-1 contexts all need tenant context (HLD 04 §10.1).
- Design for eventual extraction now (dual-write, service registry,
  etc.): rejected — over-building for year-three scale, D-08.

**Consequences:**
- Identity is the *last* context to extract, not the first: everything
  depends on it, so making it a network hop converts a local failure into
  a platform-wide one. The likelier first candidates are `ai-pipeline`
  (different scaling profile, external providers, fails safe by INV-04)
  or `dialer` (bursty, CPU-bound pacing).
- Known ceilings, recorded rather than discovered later: Argon2id cost is
  bounded by login *rate*, not user count (that is the defence working);
  `ValidateToken` throughput is bounded by Postgres reads; and licensing's
  capacity counter is per-process today (LLD-08 §7 — split out of LLD-02 on 2026-09-08) — the first genuine
  multi-node blocker, and a licensing concern rather than an identity one.
- Revisit when a real driver appears: independent scaling need, a
  separate compliance boundary, or a second product sharing identity.

**Related Decisions:** D-08 (year-three scale, do not over-build), D-20
(modular monolith), D-24 (tenant_id everywhere, API-first), D-26
(dependency-first ordering), D-31 (scaled-down DDD)
**Traceability:** PRD EPIC-01, INV-10; HLD `01-architecture.md` §1.2,
`04-bounded-contexts.md` §§7/10.1; LLD-02 §§8/10

---

**D-43 · A capability gets an RPC when it has a named R1.0 consumer
(2026-09-07).**

**Decision:** A capability is exposed over the wire in the same change
that builds it if a named R1.0 consumer needs it — the partner portal
(EPIC-10), a partner developer (US-05.1), or a test harness. Otherwise
it stays a Go port and the change records why. "Reachable in principle"
is not API-first.

**Context:** After two implemented LLDs, 17 capabilities existed and
exactly one — `GetCall` — was reachable over the wire. LLD-02 §6 had
argued API-first was "satisfied either way" because every capability was
reachable; that reasoning treated in-process Go calls as an API, which
they are not for a portal, a partner, or a harness.

Reviewing it surfaced a concrete defect rather than a stylistic one:
LLD-02's sequence ended with `auth-cutover-connectrpc` requiring a JWT on
every RPC, while the only way to mint one (`AuthenticateUser`) was a Go
method, and the dev-token path is `//go:build dev` and refuses to run
outside `ATSAPBX_ENV=development`. The cutover would have locked the API
with the key inside the building. A rule stated once prevents that class
of error; per-change judgement did not.

**Alternatives:**
- Expose every capability as it is built: rejected — freezes contracts
  before their consumers exist. `InitiateCall` is the example: `pbx-core`
  (LLD-03) will reshape what origination means once routing and
  extensions are real, and D-25 warns against specifying unproven
  territory.
- Defer all wire surface to a portal slice: rejected — this is what
  produced the lockout above, and it back-loads US-05.1 ("every action
  available in the console through a documented API") into the release
  where it is least affordable.
- Expose read paths only: rejected — provisioning and suspension are
  console actions in EPIC-01; a read-only API cannot run a portal.

**Amended 2026-09-07 — the console is a named consumer.** BRD §16's R1.0
gate requires "every function demonstrated through the public API with
published documentation, and the administration console proven to use
only those same endpoints", and all configuration — administration, call
flows, IVR, contact-centre setup, SIP trunks — is performed through the
portal, which translates it into Asterisk state. The console therefore
*is* a named R1.0 consumer for essentially every capability in R1.0
scope. The consumer test still holds and still refuses speculative
surface, but the default for an R1.0 capability is now **on the wire**,
and a port-only decision is the exception that must argue for itself.
Cross-cutting shape (naming, errors, pagination, mutation semantics,
tenancy) is fixed once in `docs/API.md` §3a so that delivering the API
one LLD at a time still yields one coherent API.

**Consequences:**
- Mechanism stays internal by construction: `ValidateToken`,
  `AuthorizeAction`, and `AuthenticateAPIKey` are what the interceptor
  does *for* a caller, never something a caller invokes. Exposing
  `ValidateToken` would hand out a token-validity oracle.
- The console gets no privileged back door. If it needs an operation, the
  operation is public API with the same authorization as any partner's
  own client would face — which is what makes the R1.0 gate provable
  rather than asserted.
- Each LLD's ConnectRPC section states, per capability, wire or port and
  the consumer that justifies it. A capability with no named consumer is
  a port, and saying so is the record.
- The wire surface grows per context rather than in one late portal
  change, so `buf breaking` has something real to protect from the point
  each contract acquires a consumer.
- Applied immediately: LLD-02 §9 gains an `identity-api` change before
  `auth-cutover-connectrpc`.

**Related Decisions:** D-24 (API-first from commit one), D-25
(walking-skeleton before specification), D-33 (ConnectRPC), D-42
(identity stays in-process)
**Traceability:** PRD EPIC-05 (US-05.1), EPIC-10; HLD
`12-portal-architecture.md`; LLD-02 §§6/9

---

**D-44 · The platform is tenant-abstracted; the one SaaS blocker is
licensing's scope, and it is decidable now (2026-09-07).**

**Decision:** Keep building for the self-hosted per-partner model, which
is what BRD/PRD describe. The tenancy abstractions already in place carry
over to a hosted multi-tenant SaaS unchanged, with one exception —
licensing is installation-scoped — and that exception is settled *before*
licensing is implemented rather than after, because it is the only part
that would cost months to unpick.

**Context:** Asked whether the design extends to multi-tenant SaaS. An
audit of what is built says most of it already does:

| Already tenant-abstracted | Where |
|---|---|
| `tenant_id` on every row, RLS + FORCE, fails closed | migrations, HLD 03 §5 |
| Tenant as an aggregate with reversible suspension | `identity/domain` |
| `residency_zone` per tenant, immutable once set | AC, LLD-02 §10.6 |
| System scope vs tenant scope — platform operator vs customer admin | `domain.IsAuthorizedSystem` |
| Usernames unique **per tenant**, not globally | AC-01.2, `UNIQUE(tenant_id, username)` |
| API keys carry and resolve to their own tenant | `identity-auth-rbac` |
| Audit per tenant; NATS subjects tenant-partitioned | HLD 03 §5, LLD-01 |

What is not, in rough order of cost to retrofit:

1. **Licensing is installation-scoped.** `licensing_state` is keyed by
   `instance_id` with no `tenant_id` (T-1, D-42) — correct for a licence
   installed once per partner deployment, wrong for SaaS where
   entitlement is per tenant. This is the expensive one, and licensing
   is **not yet built**, so the moment to keep the option open is now.
2. **Login needs a tenant UUID.** `AuthenticateUser` takes `tenant_id`,
   but a SaaS user signs in with an email or a subdomain. Needs a
   slug/domain → tenant lookup. Additive; a unique `slug` column on a
   populated table is a migration, not a redesign.
3. **No self-service signup.** Tenant creation requires system scope
   today. A public signup path is purely additive.
4. **Shared connection pool.** Per-tenant quotas and noisy-neighbour
   controls are infrastructure concerns for whoever operates the hosted
   plane, not domain ones.

**Alternatives:**
- Build for SaaS now: rejected — no hosted product is planned, and D-08
  rules out constructing for a scale point that does not exist. The
  seams above already make it reachable.
- Ignore the licensing scope until a SaaS need appears: rejected — that
  is exactly the retrofit that costs months, and it is avoidable for free
  while the code is unwritten.

**Consequences:**
- **Actionable now:** LLD-02's licensing work must not assume
  installation scope any deeper than the `licensing_state` row. The port
  seam already helps: `ValidateCapacity(ctx, tenantID, requestedChannels)`
  carries a tenant, kept during the LLD-02 review for an unrelated reason
  (avoiding a telephony-core edit) and now the thing that lets capacity
  become per-tenant without reshaping callers. Keep `tenantID` in that
  signature even while the implementation ignores it.
- A hosted plane would add rows to `licensing_state` keyed by tenant, a
  tenant slug for login, and a signup path — none of which reshape
  `identity`, `telephony-core`, or the RLS model.
- Revisit when a hosted offering is actually proposed; this decision
  records that it is not blocked, not that it is planned.

**Related Decisions:** D-08 (do not over-build for year-three scale),
D-24 (tenant_id everywhere from commit one), D-42 (identity stays
in-process), D-43 (API-first consumer test)
**Traceability:** PRD INV-10, EPIC-01; HLD `03-domain-model.md` §5,
`11-decisions.md` T-1; LLD-02 §§8/10.6

---

**D-45 · Outbound dialling joins R1.0; predictive stays in R2
(2026-09-07).**

**Decision:** R1.0 now includes outbound dialling in preview and power
modes (EPIC-14) together with outbound compliance enforcement (EPIC-15).
Predictive pacing remains R2. D-27 is unchanged and is the reason for the
split, not a casualty of it.

**Context:** The MVP was stated as VoIP core *and* contact centre with
dialling. The PRD had the dialler and its compliance surface deferred
wholesale to R2 as "a distinct product line", which no longer matches
what the product is for.

Compliance moves with it and is not optional: a dialler without enforced
do-not-call, calling hours and opt-out is not a smaller product, it is
one that places unlawful calls. Principle 6 — compliance is enforced,
never advised — makes EPIC-15 a release gate the moment any campaign can
dial.

**Alternatives:**
- Take predictive into R1.0 as well: rejected — this is exactly what
  D-27 forbids, and nothing about the MVP framing changes the reasoning.
  Power dialling proves the whole loop; predictive is a pacing algorithm
  on top of a loop that already works. Shipping both at once means
  debugging pacing mathematics and telephony plumbing simultaneously with
  no way to tell which is broken.
- Leave the dialler in R2 and sell R1.0 as inbound-only: rejected — it
  does not match the intended product, and BPO and contact-centre
  operators are a named target partner (BRD §3.1).
- Ship the dialler without EPIC-15: rejected outright. Not a scope
  option; a regulatory one.

**Consequences, stated plainly:**
- **R1.0 is now nearly the whole platform.** The dialler sits in Tier 2
  of the dependency graph (HLD 04 §10) and needs `telephony-core`
  (originate), `compliance` (clearance), `pbx-core` (queues, routing) and
  `reporting` (usage). Pulling it in pulls LLD-03, LLD-04 and LLD-06 into
  R1.0 with it, alongside the console (LLD-07) which must now also carry
  campaign management. What remains outside R1.0 is mobile, emergency
  location, fax, migration tooling, supervisor tooling, packaged CRM
  connectors, and the R3 specialist vertical.
- **The release date moves substantially.** This was accepted knowingly
  when the scope was set; it is recorded here so nobody later reads the
  R1.0 date as evidence the plan was optimistic rather than deliberately
  widened.
- Build order is unchanged — the graph already sequences the dialler
  last among Tier 2, and D-26's dependency-first rule still applies.
  Nothing may be started earlier to compensate for the wider scope.
- Predictive arriving in R2 lands on a power loop that has run in
  production, which is the whole point of D-27.

**Related Decisions:** D-26 (dependency-first ordering), D-27 (power
before predictive), D-43 (API-first consumer test)
**Traceability:** BRD FBR-R2-01/02/03, §3.1; PRD §4 release plan, §5.2,
EPIC-14, EPIC-15; HLD `04-bounded-contexts.md` §10

---

**D-46 · R1.0 is delivered in three phases, each demonstrable, each
ending with console work (2026-09-07).**

**Decision:** Keep R1.0's scope as D-45 set it, and deliver it in three
phases that each end in something a partner can be shown. Every phase
includes its own console slice; the console is **not** one large
frontend built at the end. Phases continue from what is already
implemented — nothing is restarted.

**Context:** D-45 widened R1.0 to nearly the whole platform, which is
correct for what the product is but leaves a long stretch with nothing
demonstrable. Separately, the console had been planned as a single
LLD-07 *after* every backend LLD, on the reasoning that it can only
consume APIs that exist. That reasoning is sound per API and wrong per
delivery: it means no user-visible product until the end, no feedback on
whether the API is usable by the interface that must use it, and a large
frontend integration risk concentrated at the worst moment.

**Phases:**

| Phase | Ends with a partner able to… | Work |
|---|---|---|
| **A** | install it, licence it, and make and receive real calls — configured entirely in the UI | finish LLD-02's licensing half (already designed); LLD-03 `pbx-core` minimal — extensions, a SIP trunk, basic routing; console slice A — login, users and roles, extensions, trunk, licence status |
| **B** | run it as a business phone system | LLD-03 completion — IVR, auto-attendant, business hours, queues; LLD-04 `reporting` — call detail, history, quality; recording governance; console slice B — visual IVR builder, queues, call history, recording policy |
| **C** | run an outbound operation on it | LLD-04 `compliance` **first** — DNC, calling hours, opt-out; LLD-06 `dialer` — preview and power; console slice C — campaigns, contact lists, compliance configuration |

Predictive pacing remains R2 (D-27, D-45), landing on a power loop that
has run in production.

**Alternatives:**
- Backend-complete, then one console: rejected — the reasoning above.
  Nothing demonstrable until the end, and the first real test of "can the
  interface actually be built on these endpoints" arrives too late to act
  on.
- Console-first against mocks: rejected — it would freeze contracts
  before the domain that serves them exists, and AC-05.1 requires the
  console to use the same endpoints a partner would, not mocks that later
  diverge.
- Shrink R1.0 instead of phasing it: rejected — D-45 set that scope
  deliberately and for product reasons; phasing addresses the delivery
  concern without reopening it.

**Consequences:**
- **API-first still holds, per phase.** A phase's endpoints land before
  its console slice, and the slice uses only public endpoints — the
  console gets no back door (D-43, AC-10.7). Each phase is a small
  version of the same discipline, not an exception to it.
- Each phase's console slice is the first honest test of that phase's
  API. If a screen cannot be built without a private endpoint, the API
  is wrong and is fixed in that phase rather than worked around.
- The `pbx-core` Asterisk-translation decision (docs/lld/README.md) is
  settled in Phase A, where the surface is smallest and being wrong is
  cheapest to correct.
- Phase A is independently sellable as a PBX. B and C add contact centre
  and outbound. Compliance precedes the first dial in C, always — it is
  a gate, not a phase-ordering preference (D-45).
- LLD-07 is retired as a single unit; console work is tracked as a slice
  per phase.

**Related Decisions:** D-25 (walking skeleton before specification), D-26
(dependency-first ordering), D-27 (power before predictive), D-43
(API-first consumer test), D-45 (outbound in R1.0)
**Traceability:** PRD §4 release plan, EPIC-03, EPIC-10, EPIC-14,
EPIC-15; HLD `04-bounded-contexts.md` §10; `docs/lld/README.md`

---

**D-47 · Configuration reaches Asterisk through PJSIP Realtime, into
ACL-owned projection tables (2026-09-07).**

**Decision:** Console configuration becomes live Asterisk state through
**PJSIP Realtime**. Asterisk reads its own `ps_*` tables directly from
Postgres; there is no file generation, no reload, and no "Apply Config"
step. Those `ps_*` tables are **projection tables owned by the ACL** —
they are not the domain model. `extensions` and `carrier_trunks` (HLD 03
§5) remain the tenant-scoped source of truth, and the ACL projects into
`ps_*` inside the same transaction that writes the domain row.

**Only static registration objects are projected** — endpoints, auths,
aors and trunk configuration. **No dialplan is ever generated.** Call
routing, IVR, auto-attendant and queue behaviour stay in our Go
application, interpreted live in Stasis over ARI, exactly as proven in
LLD-01.

**Context:** `docs/lld/README.md` carried three candidates and no
decision, and D-46 put settling it in Phase A. This was tested against
our own Asterisk 22.8.2 on 2026-09-07 rather than reasoned about, with
`res_config_pgsql` and `res_sorcery_realtime` (both already in our
image) mapped to a minimal `ps_endpoints`/`ps_auths`/`ps_aors` schema:

| Test | Result |
|---|---|
| `INSERT` an endpoint row, issue no reload | `pjsip show endpoint 9001` resolves it, transport/auth/aor/codecs all bound |
| Real SIP `REGISTER` from a UA, digest auth | `401` challenge, then **`200 OK`** — the contact appears under the aor |
| Same `REGISTER` with a wrong password | `401 Unauthorized` — credentials are genuinely enforced from the row |
| `DELETE` the rows, issue no reload | `Unable to find object 9001` — deprovisioning is immediate |
| Existing `pjsip.conf` fixtures 1000/1001 alongside realtime | both keep working and stay registered |

A phone registered to an extension that existed only as a database row.
The spike was torn down afterwards; the dev environment is unchanged.

**Alternatives:**
- **Generated config + reload** (FreePBX's approach: its MySQL tables are
  the truth, `fwconsole reload` regenerates `pjsip.*.conf` and
  `extensions_additional.conf`, then reloads). Rejected. It buys nothing
  we need and costs three things: an activation window the API must then
  model (FreePBX's red "Apply Config" bar is that window made visible);
  file generation as a failure surface on a path that must not fail; and
  a reload whose blast radius is the whole node — in a multi-tenant
  platform (D-08), tenant A editing an extension must not reload tenant
  B's engine. FreePBX needs the reload because it *compiles IVRs into
  dialplan*. We do not: our call flow is interpreted in Stasis, so the
  only thing left to project is a handful of static objects that change
  rarely and have a stable shape. Removing the reload removes the
  activation window entirely.
- **ARI dynamic config.** Rejected on evidence:
  `PUT /ari/asterisk/config/dynamic/res_pjsip/endpoint/...` returns
  **`403 "Cannot create sorcery objects of type 'endpoint'"`** (tested
  2026-09-07), because `res_pjsip`'s default sorcery backend is the
  config file. Making it work means configuring a writable backend —
  which is this decision underneath anyway — and objects created that way
  still need our database to survive a restart. ARI's `/endpoints`
  resource is read-only besides (`GET`, messaging, refer; no create).

**Consequences:**
- **Nothing about this is visible above the ACL.** The console calls our
  API, our API writes our database. Which mechanism the ACL uses is
  invisible to the console, the API, and any partner — PRD principle 4
  and the §1.2 package rule both hold unchanged. `docs/API.md` §3a's
  contract stands: the API models an `Extension`, never a `ps_endpoint`.
- **The mapping question API.md raised is answered:** the ACL owns it.
  Domain tables keep their own columns; `ps_*` is a read model for
  Asterisk, written by the ACL, never read by the domain.
- **Endpoint IDs must be globally unique, not the extension number.**
  `ps_*` is a single flat namespace shared by every tenant, so extension
  1000 in two tenants cannot both be `ps_endpoints.id = '1000'`. The
  projected id is derived from the extension's UUID; the tenant-local
  number the user sees stays tenant-local. LLD-03 fixes the exact form.
- **`ps_*` cannot use tenant RLS.** Asterisk connects as its own database
  role and cannot set a tenant context, so isolation on these tables is
  by construction (globally unique ids) rather than by policy. That role
  gets `SELECT` on `ps_*` only, and no access whatsoever to the domain
  tables — least privilege is the control here, and it is a Phase A task,
  not an afterthought.
- **Driver risk, stated and cheap to reverse.** `res_config_pgsql` is
  Asterisk *extended* support, not core; `res_config_odbc` is core. If
  the native driver disappoints, switching to ODBC needs one Debian
  package in `core/Dockerfile` and a DSN — no schema change, no code
  change, no decision reopened. Phase A uses the native driver.
- ~~**Deferred to the multi-node work (D-08):** registration contacts
  currently land in `astdb`, which is node-local.~~ **Superseded
  2026-09-08 while implementing `pbx-extensions-projection`.** The
  deferral was wrong, for a reason this entry did not anticipate: with
  contacts in `astdb` there is nothing for the platform to read, so the
  registered/not-registered state the console must show is unobtainable.
  Worse, a *partially* specified `ps_contacts` corrupts registration
  silently — Asterisk's INSERT names sixteen columns, a missing one fails
  the write, and the device still receives `200 OK` while no contact
  binds. `ps_contacts` is therefore mapped in Phase A with its full
  column set, which also delivers the multi-node visibility this bullet
  wanted, earlier.

  Two consequences follow, both real. **Registrations become database
  state**: a restore or failover leaves every device unreachable until it
  re-registers, where previously node-local `astdb` was unaffected by
  anything happening to Postgres. And it is the one projection table
  Asterisk *writes*, so the engine role holds
  `SELECT, INSERT, UPDATE, DELETE` there and read-only on the other
  three — the grant is no longer uniform. See
  `openspec/changes/archive/*-pbx-extensions-projection/design.md` D8.

- **Deprovisioning deliberately leaves the contact row** (decided
  2026-09-08, closing finding G3 from `pbx-e2e-projection`). Removing an
  extension deletes its endpoint, auth and aor; the `ps_contacts` row a
  device registered survives until Asterisk prunes it at expiry.

  It is inert: a contact is only ever reached through its aor, which is
  deleted with the endpoint, so an orphaned row cannot route a call or
  authenticate anything. Volume is bounded by registration expiry and
  self-heals.

  *Alternative — delete contacts in `RemoveExtension`.* Rejected. It
  looks tidier and is worse: contacts are the engine's own lifecycle,
  written on registration and pruned on expiry, and Asterisk holds its
  own view of them. Deleting rows underneath a running engine makes the
  platform race the engine's cache to remove something already inert.
  Completeness of a `DELETE` is not worth introducing a race.

  **The known cost:** `atsap-api pbx reconcile` inventories
  `ps_endpoints` only, so orphaned contacts are invisible to the one tool
  whose job is finding engine state that disagrees with the platform.
  That is accepted rather than fixed — reporting every recently deleted
  extension until its expiry would fill a signal tool with predictable
  noise. If contacts ever stop being inert, this is the decision to
  revisit.

  The e2e deletion test asserts the contact **remains**, so a change to
  this behaviour fails a test and reopens this decision rather than
  silently invalidating it.
- HLD `03-domain-model.md` §5 gains the projection tables, and
  `core/conf/` gains `sorcery.conf`, `extconfig.conf` and `res_pgsql.conf`,
  when LLD-03 is written. **`sorcery.conf` must restate the config-file
  wizard alongside the realtime one** — adding a realtime wizard alone
  replaces the default and the file fixtures vanish (observed in the
  spike).

**Related Decisions:** D-08 (scale to a regional cluster), D-24
(multi-tenant seams from the start), D-41 (one engine, behind the ACL),
D-43 (API-first consumer test), D-46 (settle this in Phase A)
**Traceability:** PRD principle 4, EPIC-03, EPIC-10; HLD
`01-architecture.md` §1.2, `03-domain-model.md` §5; `docs/API.md` §3a;
`docs/lld/README.md`

---

**D-48 · One LLD per bounded context; LLD numbers are stable identifiers
(2026-09-08).**

**Decision:** Every bounded context in HLD 04 §10.1 gets exactly one LLD,
and every LLD covers exactly one bounded context. The number is an
identifier, never a build order and never a grouping — once issued it is
never reused, never renumbered, and never retired onto a different
context. Build order is read from the §10.1 dependency graph and the D-46
phase table, nowhere else.

**This is the authoritative context → LLD map.** Where an older entry in
this log or an archived change cites a different number, that citation
was accurate when written and this table supersedes it:

| Bounded context (HLD 04 §10.1) | LLD | Tier |
|---|---|---|
| `telephony-core` | 01 | 0 |
| `identity` | 02 | 0 |
| `pbx-core` | 03 | 1 |
| `compliance` | 04 | 0 |
| `webhook-delivery` | 05 | 1 |
| `dialer` | 06 | 2 |
| `licensing` | 08 | 0 |
| `reporting` | 09 | 1 |
| `ai-pipeline` | 10 | 1 |
| `entitlement` | 11 | 1 |

**07 is permanently vacant.** It was the console, retired as a single
unit by D-46; the console is not a bounded context, so under this
decision it cannot hold an LLD number at all. It is tracked as a slice
per phase.

**Context:** `docs/lld/README.md` has stated "one LLD covers one bounded
context" since it was written, while its own index broke that rule in
three rows: LLD-02 held `identity` + `licensing`, LLD-04 held
`compliance` + `reporting`, LLD-05 held `webhook-delivery` +
`ai-pipeline`, and LLD-07 held a frontend that is not a context.

LLD-02 was split on 2026-09-08 and the split is what exposed the rest.
Its stated justification — the two contexts "share one cutover" — had
already been disproved by delivery: `identity` shipped three archived
changes while `licensing` shipped nothing, hidden behind a single "Draft"
status on one document. That is the failure mode the rule exists to
prevent, and LLD-04 and LLD-05 were positioned to repeat it.

**Why append rather than renumber.** Splitting `reporting` out of LLD-04
could have renumbered everything below it into a tidy sequence. Rejected:
numbers appear in archived, immutable OpenSpec changes and in this log,
and a renumber silently changes what an old citation means. `reporting`
therefore takes 09 and `ai-pipeline` takes 10, leaving 04, 05 and 06
pointing exactly where they always did. The index reads out of order, and
says so.

**Alternatives:**
- *Keep the pairs and rely on section headings inside one document.*
  Rejected — that is what LLD-02 did. Two contexts in one document hide
  divergent progress and produce a status line that is true of neither.
- *Renumber into a clean sequence.* Rejected — see above. Stable
  identifiers are worth more than a tidy column, the same reasoning that
  keeps decision numbers in this log fixed.
- *Give the console LLD-07 as a documented exception.* Rejected. The rule
  is one LLD per bounded context, and the console consumes every context
  and owns none; D-46 already retired it. An exception written into the
  rule's own index is how the rule stops being believed.

**Consequences:**
- LLD-09 and LLD-10 are index entries with no document yet, exactly as
  LLD-04, 05 and 06 are. Nothing is written before its turn in the graph.
- Citations that meant the split-off half were repointed in the same
  commit: `reporting` references from LLD-04 to LLD-09, `ai-pipeline`
  references from LLD-05 to LLD-10, in `docs/` and in the five Go
  comments that named them. Earlier entries in this log were left as
  written — this table is where a stale number is resolved.
- `docs/lld/LLD-02-identity-licensing.md` was deleted rather than kept as
  a redirect. Two archived changes link that path and now link nothing;
  the map above is where that path resolves. An unused file in the spec
  repo is worse than a dead link in an immutable record.
- A tenth context added later takes 11, whatever its tier. *(It did: `entitlement`, D-50, on 2026-09-09.)*

**Related Decisions:** D-29 (LLDs live in `docs/`, not OpenSpec), D-45
(outbound in R1.0), D-46 (three phases; console retired as one LLD)
**Traceability:** HLD `04-bounded-contexts.md` §10.1/§10.2;
`docs/lld/README.md`; `docs/API.md` §3

---

**D-49 · Hybrid licensing: a permanent free floor from 3CX, module
gating from VitalPBX, and neither one's unbundling (2026-09-09).**

**Decision:** The commercial model takes the useful half of each market
benchmark and refuses the rest.

- **From 3CX — a capacity floor.** An installation with no licence runs
  permanently as the **Unregistered tier**: 4 simultaneous calls, 10
  extensions, 1 tenant, ~~no key, no activation, no seeding~~
  (**superseded by D-52, 2026-09-09**: every entitlement including the
  free one is an activated signed token, and a never-activated
  installation is Setup with no call path). It is also the
  floor that expiry, elapsed grace and tampering degrade to, so the
  product has one degraded behaviour rather than one per cause.
- **From VitalPBX — module gating by edition.** Advanced modules check
  entitlement against the edition in the signed payload. Gating is by
  edition; there is no separate module-key mechanism.
- **From neither — unbundling the engine.** Multi-tenancy and SIP
  intrusion protection are native and never sold separately.

Recorded in BRD §10.4 (BR-LIC-01 to BR-LIC-03), §12.2's entitlement
matrix and §12.4's module catalogue; PRD §11.2 gains an `Unregistered`
state and EPIC-06 gains AC-06.11 to AC-06.14.

**Context:** the BRD had no free tier at all — editions started at 16
channels and nothing described an unlicensed install. That was not a
deliberate omission so much as an unasked question, and it surfaced while
proposing `licensing-capacity-grace`: deleting the always-permit stub
makes "what happens with no licence" a behaviour that must exist, and
nothing in BRD, PRD or the decision log answered it.

**Why these two are not arbitrary security exceptions:**

- **Multi-tenancy** is enforced by PostgreSQL row-level security, in the
  database, on every table. A tenant-isolation guarantee that is absent
  unless purchased is not a guarantee. It is also the product's identity
  (BRD §1) and the basis of the Operator pooled-channel licence, which is
  where tenancy *is* monetised.
- **SIP intrusion protection** is the same argument: a platform that can
  be brute-forced unless the customer buys the protection module is not
  secure, it is negotiable.

**Alternatives:**
- *No free tier (the BRD as written).* Rejected — it forces a
  conversation with us before an engineer can prove an install works
  (AC-09.1), and it leaves the degraded floor undefined, which is what
  started this.
- *Free tier with unlimited extensions.* Rejected — many small
  deployments never exceed 4 concurrent calls, so with no extension cap
  the free tier becomes a product rather than an evaluation.
- *Free tier that is multi-tenant.* Rejected. Every licensed edition is
  multi-tenant with no tenant limit, but an unlicensed multi-tenant
  install is a small operator business run for nothing, and it undercuts
  the one licence that monetises tenancy.
- *Standard / Enterprise tiers replacing the four editions.* Rejected —
  it would invalidate §12.2's price table, the Operator licence and the
  Language Services line to gain a naming convention.
- *Fax as a paid add-on.* Rejected — FBR-R1-16 already promises it in
  R1.1. Charging later for a promised feature is the repackaging partners
  remember.

**Consequences:**
- **VP-2's "unlimited extensions" is now qualified** as "on every
  licensed edition", in §4, §6's competitive table and §12.2. The claim
  competes against paid per-user pricing, which is where it is made; the
  free tier is capped precisely so it reads as an evaluation.
- **AI translation augments the R3 specialist business, it does not
  replace it** (BRD §12.4.2). AI bridges the wait before an interpreter
  joins and covers language pairs with no available specialist; the human
  remains the product where accuracy carries liability. The per-second
  margin ledger and availability tiers are unchanged.
- **Degrading never removes a provisioned tenant or extension** — only
  new call capacity is capped (AC-06.13). An Operator with fifty tenants
  that degrades must not lose forty-nine of them.
- The extension and tenant caps are **entitlement data owned by
  `licensing` but enforced at provisioning time** by the contexts that
  create extensions and tenants. `licensing-capacity-grace` lands the
  channel floor and exposes the caps; enforcing them is a separate change
  against `pbx-core` and `identity`.
- New revenue line 5 in §12.1 (sellable modules) and a module catalogue
  in §12.4. Nothing in that catalogue is core telephony, tenancy, or
  security.

**Related Decisions:** D-11 to D-14 (licensing mechanism), D-24
(multi-tenant seams from the start), D-27 (power before predictive), D-45
(outbound in R1.0), D-46 (three delivery phases)
**Traceability:** BRD §4 VP-2, §6, §8 FBR-R1-12/FBR-R1-16, §9, §10.4,
§12.1, §12.2, §12.4; PRD §11.2, EPIC-06 (US-06.0, AC-06.11–06.14);
`docs/lld/LLD-08-licensing.md`

---

**D-50 · Per-tenant module enablement lives in a Tier-1 `entitlement`
context, not in `identity` or `licensing` (2026-09-09).**

**Decision:** "May tenant T use module M?" is answered by one new Tier-1
bounded context, `entitlement`, which depends on `licensing` (what the
installation is entitled to) and `identity` (which tenants have it
switched on) and is the only place the two are combined.

Consumers — `pbx-core`, `ai-pipeline`, `dialer`, `reporting` — ask
`entitlement` a single question. None of them combines the two sources
itself.

**The invariant it exists to hold: enablement can never exceed
entitlement.** Switching a module on for a tenant when the installation
is not entitled to it fails, and it fails in one place rather than in
four.

**Context:** BR-17 has always required per-tenant AI enablement ("one
tenant may use AI while another on the same deployment does not"), and
BRD §12.2 says partners may enable AI for some tenants, all, or none.
D-49's module catalogue generalises that from AI to every module. But the
two facts live in two contexts that **may not call each other**: HLD 04
§10.1 gives both `identity` and `licensing` "may depend on: nothing". So
the question cannot be answered by either of them alone, and there was
nowhere for it to be answered at all — no table, no port, no context.

**Alternatives:**
- *`identity` stores the flags; every consumer ANDs them with
  `licensing`'s entitlement.* Rejected — the "enablement ≤ entitlement"
  rule would be re-implemented in four contexts, and the first one to get
  it wrong grants a module nobody paid for, silently.
- *`licensing` owns both.* Rejected — it would give `licensing` a
  tenant-scoped, RLS-protected table beside `licensing_state`, whose
  defining property is that it is installation-scoped with no `tenant_id`
  and no RLS, asserted by test (LLD-08 DoD 6). One context holding two
  opposite scoping rules is how that assertion eventually gets reworded
  away.
- *Answer it in the composition root.* Rejected — it is domain logic with
  an invariant, not wiring, and the composition root is not testable as a
  unit.

**Consequences:**
- A tenth bounded context, and **LLD-11** (next free number under D-48;
  `entitlement` is Tier 1). HLD 04 §10.1 gains a row: `entitlement` may
  depend on `licensing` and `identity`, and nothing else may depend on
  those two for this purpose.
- HLD 03 §5 gains a **tenant-scoped enablement table with RLS enabled and
  forced**, unlike `licensing_state`. The two scoping rules now sit in two
  contexts, which is the point.
- **Gating is enforced in the service that performs the operation, never
  in the console** (BRD R-12). An entitlement check reachable only through
  the UI is bypassed by calling the endpoint.
- It is Phase A work only to the extent Phase A sells a module. The
  channel floor in `licensing-capacity-grace` does not depend on it.

**Related Decisions:** D-24 (multi-tenant seams), D-43 (API-first
consumer test), D-48 (one LLD per context), D-49 (hybrid licensing),
D-51 (tenant count as an entitlement field)
**Traceability:** BRD §9 BR-17, §12.2, §12.4, §16 R-12; HLD
`04-bounded-contexts.md` §10.1, `03-domain-model.md` §5

---

**D-51 · Tenant count is an entitlement field (`MaxTenants`), not a
purchasable module (2026-09-09).**

**Decision:** The signed licence payload carries **`MaxTenants`**
alongside edition, channel capacity, expiry and instance identity.

| `MaxTenants` | Meaning |
|---|---|
| `1` | Single-tenant installation. Additional-tenant provisioning is refused; the default tenant context is implied |
| `0` | Unlimited — the Operator licence |
| `> 1` | That many tenants |

An unlicensed installation is `MaxTenants = 1` (D-49, BR-LIC-01). Every
licensed edition is unlimited.

**Row-level security is mandatory in every mode, including
single-tenant.** There is one schema, one code path, and no
single-tenant build. `MaxTenants` constrains *provisioning*; it never
changes how isolation works, and it is never a reason to skip a
`tenant_id` or a policy.

**Refusal is `FAILED_PRECONDITION`, not `PERMISSION_DENIED`.** The caller
has the permission; the installation lacks the entitlement. Returning a
permission error for a licensing condition makes the RBAC audit trail
lie — an access-control investigation would find denials that had nothing
to do with access control — and it tells the administrator to check
their roles when they need to check their licence. AC-06.14 requires a
distinct entitlement reason for exactly this reason.

**Only creation is gated.** `CreateTenant` is refused at the cap;
**reads are not.** A single-tenant installation still has one tenant, and
its console must be able to list it. Gating the read would break a
legitimate state to enforce a limit the write already enforces.

**Context:** D-49 settled that the Unregistered tier is single-tenant and
that tenancy is never sold as a module or differentiated between licensed
editions. It did not say how the cap is carried or enforced. Naming a
token field closes that, and it keeps tenancy out of the module
catalogue: what a partner buys is a tenant *count*, in the same payload
as their channel count — not a feature that might be absent.

**Alternatives:**
- *Multi-tenancy as a purchasable module.* Rejected, and this is the
  distinction worth preserving: tenant isolation is enforced by RLS on
  every table. A security property that is absent unless purchased is not
  a property. BRD §10.4 keeps tenancy off the module list; `MaxTenants`
  is a quantity on the licence, which is a different thing.
- *A separate single-tenant build or schema.* Rejected outright — two
  code paths, one of them under-tested, and the under-tested one is the
  one handling isolation.
- *`PERMISSION_DENIED` at the cap.* Rejected — see above.

**Consequences:**
- LLD-08 §3's `LicenseToken` gains `MaxTenants int`, and the entitlement
  it publishes carries the tenant cap alongside the extension cap
  (D-49) — both published by `licensing`, both enforced where the thing
  is created.
- LLD-02's tenant provisioning gains an entitlement precondition. Nothing
  implemented today is wrong: no cap is enforced now, so this is additive.
- The degraded and expired states report `CAPACITY_DEGRADED_EXPIRED` as
  their reason code, distinct from the unlicensed reason (D-49) and from
  an over-capacity refusal on a valid licence.
- BRD §12.2's entitlement matrix states `MaxTenants` per edition.

**Related Decisions:** D-02 (per-channel pricing, unlimited extensions),
D-12/D-14 (degrade, never disable), D-24 (multi-tenant seams from the
start), D-49 (hybrid licensing), D-50 (where enablement is answered)
**Traceability:** BRD §10.4 BR-LIC-01/BR-LIC-03, §12.2; PRD §11.2,
EPIC-06 AC-06.14; `docs/lld/LLD-08-licensing.md` §3,
`docs/lld/LLD-02-identity.md`

---

**D-52 · Every entitlement is an activated signed token; a
never-activated installation is in Setup, which is not a licence state
(2026-09-09). Supersedes D-49's "no key, no activation step".**

**Decision:** There is no unsigned entitlement. Obtaining a token —
**including the free one** — requires registering on the central portal,
which is where lead capture happens.

| State | Reached by | Can place ordinary calls? |
|---|---|---|
| **Setup** | First boot, no token ever applied | **No.** Admin console only: instance ID, fingerprint, and how to register |
| **Free Community** | Applying the free perpetual token | Yes — 4 SC, 10 extensions, `MaxTenants: 1` |
| Licensed edition | Applying a purchased token | Yes — purchased capacity, unlimited extensions and tenants |
| **Degraded** | Expiry, elapsed grace, or tampering on a previously valid licence | Yes — **4 SC**, the Free Community floor as a constant |

**Setup and Degraded are not the same state and must never be merged.**
A never-activated box has no phone system to protect. A degraded box has
one, in production, with calls in progress — and D-12, BR-09 and INV-03
forbid disabling it. Degradation therefore falls back to the 4 SC
constant, **never to Setup**. Collapsing the two would mean an expired
licence silently disabling a working installation, which is the single
outcome this product promises never to produce.

**Context:** D-49 described the free tier as zero-configuration — "no
key, no activation step, and no database seeding" — on the stated
premise that this matched the 3CX benchmark. **That premise was wrong:**
3CX issues its free tier as a key obtained after registration. Correcting
it changes the model rather than a detail, so it is recorded here rather
than edited into D-49.

**What this buys, beyond accuracy:**
- **Every entitlement is signed.** There is no "no row means 4 channels"
  branch, so there is no unsigned path into the capacity decision. The
  domain gets simpler, not more complex.
- **Every deployment is a known contact**, including free ones, which is
  the commercial point of requiring registration at all.
- **The upgrade path is already wired** — the portal holds the instance
  ID, so Free → paid is a new token, not a reinstall.

**Alternatives:**
- *Keep zero-config 4 SC (D-49 as written).* Rejected — it forgoes lead
  capture on every free deployment, and it keeps an unsigned entitlement
  path alive purely for first-run convenience.
- *Time-boxed evaluation, then require a key.* Rejected — it needs a
  first-boot date that survives restarts and cannot be reset by
  reinstalling, which is a tamper-resistance problem bought for a
  convenience.

**Consequences, including the ones that cost us:**
- **AC-06.11 and US-06.0 are rewritten.** "Places calls with no key" is
  no longer true; what must stay true is that obtaining and applying the
  free key is self-service, immediate, and needs no conversation with us.
- **The dev stack and both e2e suites need a signed fixture token**,
  since they place real calls. The fixture is signed by a test key that
  is never the production key (D-39). This is a real cost, and it buys a
  test path that exercises activation rather than bypassing it.
- `licensing-capacity-grace` changes before it is applied: the
  missing-row case becomes Setup (no call path), not a 4-channel floor.
- **Air-gapped deployments are unaffected** — §10.3's manually issued
  offline licence already covers them.
- **R1.0 ships OCI images** (`atsapbx/*`, compose and Helm); the turnkey
  ISO/AMI/OVA appliance is **R1.1**, because an appliance build pipeline,
  an OS patching path and appliance QA are not in §12.3's effort
  estimate. The fingerprint tolerance (3-of-5, D-13) is load-bearing for
  the AMI case, where a rebuild changes MAC and host UUID.

**Related Decisions:** D-12/D-14 (degrade, never disable), D-13 (weighted
fingerprint), D-39 (no secrets in fixtures), D-49 (hybrid licensing —
superseded on this point), D-51 (`MaxTenants`), D-53 (tamper-resistant
storage)
**Traceability:** BRD §10.4 BR-LIC-01, §10.5, §12.2; PRD §11.2, EPIC-06
(US-06.0, AC-06.11); `docs/lld/LLD-08-licensing.md`

---

**D-53 · The stored entitlement is the signed payload, re-verified on
load — not a row of parsed columns (2026-09-09).**

**Decision:** `licensing_state` stores the **signed licence payload and
its signature** as the source of truth. The entitlement in force is
derived by verifying that payload on load and caching the result in
memory. The parsed columns — edition, capacity, `max_tenants`,
`max_extensions`, expiry — are a denormalised convenience for display and
support, and are **never read to make an entitlement decision**.

**Context:** the schema as designed (HLD 03 §5) stored only the parsed
claims. Ed25519 verification happened once, at apply time, and the proof
was then discarded. On a self-hosted product the customer owns the
database, so:

```sql
UPDATE licensing_state SET capacity = 1000, max_tenants = 0;
```

defeated licensing completely — without forging a signature, touching a
binary, or defeating the fingerprint. The cryptography protected the
*transport* of a licence and nothing about its *storage*, which is the
half that matters when the licence lives on someone else's hardware.

**This is proportionate, not an arms race.** BRD §10.3 is explicit that
enforcement should stop casual over-use rather than defeat a determined
attacker. Re-verification stops the partner who edits a row to get twenty
channels — the actual threat. It does not stop someone patching the
binary, and nothing reasonable would.

**Alternatives:**
- *Re-verify on every entitlement read.* Rejected — capacity is consulted
  on every call setup, and AC-06.3 forbids putting licence work in the
  call path. Verify on load and on change; cache in memory.
- *A checksum or HMAC over the parsed columns.* Rejected — the key would
  have to live on the same machine as the data it protects.
- *Accept the exposure and rely on the daily entitlement check.* Rejected
  — the check is unreachable for 7 days by design (D-14), which is
  exactly the window an edited row would be used in.

**Consequences:**
- HLD 03 §5 `licensing_state` gains `signed_payload BYTEA NOT NULL` and
  `signature BYTEA NOT NULL`; the claim columns remain, explicitly as a
  cache.
- **A tampered row fails verification and degrades** to the 4 SC floor
  with the tamper reason (BRD §10.2) — it never disables, and never
  silently grants what the row claimed.
- LLD-08 DoD gains an assertion that editing a claim column changes no
  entitlement decision, which is the test that would have caught this.
- Verification cost is paid on load and on `ApplyLicenseKey`, never
  during call setup.

**Related Decisions:** D-11 (signed licence payloads), D-14 (offline
grace), D-49, D-51, D-52
**Traceability:** BRD §10.2, §10.3; HLD `03-domain-model.md` §5;
`docs/lld/LLD-08-licensing.md` §5, §8

---

**D-54 · Development and test entitlement comes from a separately signed
token, never a bypass flag (2026-09-09).**

**Decision:** Signature verification **always runs**. There is no
environment variable, build tag, or configuration value that skips it,
and no code path in which an entitlement is accepted unverified.

What varies between builds is the **set of trusted public keys**:

| Build | Trusts |
|---|---|
| Production (default) | The production public key, only |
| Development / CI | The production key **and** a development key |

The development public key is injected at build time
(`-ldflags -X`), and is **empty by default**. A build that forgets the
flag is the strict build, so the failure mode is fail-safe rather than
fail-open.

`ATSAP_LICENSE_TOKEN` carries a **signed token**, never a mode. It exists
so a compose stack, a Helm chart, or a CI job can supply an entitlement
without a portal round trip, and it is the same variable in every
environment. A development-signed token pasted into a production binary
fails verification exactly as a forgery does, because that binary has
never heard of the key that signed it.

The development token grants unlimited capacity, unlimited tenants and
extensions, and a far-future expiry — it is committed to the repository,
because against a production binary it is worthless.

**Context:** the requirement was an environment variable giving
development an unlimited licence. Implemented as a mode flag
(`LICENSE_MODE=dev`) that skips verification, it would be a single string
that disables every layer of D-11, D-13, D-14 and D-53 at once — no
forgery, no SQL edit, no patched binary required. It would become the
tampering method, and the mechanism it bypassed would be exercised only
in production, where it is least safe to be first tested.

Separating keys instead of separating code paths keeps development
convenient and keeps exactly one verification path under test.

**Alternatives:**
- *`LICENSE_MODE=dev` skipping verification.* Rejected — see above.
- *A production-trusted "developer" key with unlimited entitlement.*
  Rejected — it is the same bypass with a signature on it. Once the key
  is trusted in production, possessing it is possessing a free unlimited
  licence, and it cannot be revoked without shipping a new binary.
- *Committing a development private key so tests can mint tokens.*
  Rejected (D-39). Unit tests generate an ephemeral Ed25519 keypair
  in-process and inject the public key, so no private key material exists
  in the repository at all. Only the dev stack's pre-signed token is
  committed, and its private key is held offline.

**Consequences:**
- `licensing/domain` verifies against a **key set**, not a single key, so
  adding or rotating a key is data rather than a code change.
- A test asserts that a binary built with no `-ldflags` trusts **exactly
  one** key, and that a development-signed token is rejected by it. That
  test is what stops the dev key drifting into a release.
- The dev stack and both e2e suites gain the committed development token
  through `ATSAP_LICENSE_TOKEN` (D-52's stated cost), rather than a
  fixture that bypasses activation. The suites therefore exercise the
  real activation and verification path.
- The token is also how an air-gapped or automated deployment applies a
  licence without the console (§10.5), so this is not development-only
  machinery.

**Related Decisions:** D-11 (signed payloads), D-13 (fingerprint
tolerance), D-14 (offline grace), D-39 (no secrets in fixtures), D-52
(every entitlement is activated), D-53 (tamper-resistant storage)
**Traceability:** BRD §10.5, §10.6; `docs/lld/LLD-08-licensing.md` §5,
§10; `docs/TESTING.md`

---

**D-55 · PostgreSQL is not a swappable backing service, and that is a
deliberate exception to twelve-factor IV (2026-09-09).**

**Decision:** The platform requires PostgreSQL. It is not abstracted
behind a database-neutral layer, no other engine is supported, and
"support MySQL" is not a configuration change but a redesign of the
tenant-isolation model.

**Why, measured rather than asserted.** The migrations currently declare
**13 tables with `ENABLE` *and* `FORCE ROW LEVEL SECURITY`, 12
`CREATE POLICY` statements**, and policies written against
`current_setting('app.tenant_id')::uuid`. Alongside that: `pgx/v5` (not
`database/sql`), `JSONB`, `gen_random_uuid()`, `SKIP LOCKED` in the
outbox, and Asterisk's `res_config_pgsql` for the PJSIP Realtime
projection (D-47).

**MySQL has no row-level security of any kind.** Porting therefore means
moving tenant isolation out of the database and into application `WHERE`
clauses — exchanging an invariant the database enforces for one that code
review enforces, in a product whose central promise is that one tenant
cannot see another's data (D-24). One forgotten clause is a cross-tenant
leak, and it would be found by a customer rather than by a test. That is
not a swap.

**This is the twelve-factor deviation, stated plainly.** Factor IV treats
backing services as attached resources. We honour it for NATS (D-57) and
for the media engine (D-41), and we break it here on purpose. A factor is
a default, not a law; the cost of following it is the security model.

**Alternatives:**
- *An abstraction layer or ORM for portability.* Rejected twice over —
  TOOLSET §2.2 already rejects ORMs, and a portability layer must target
  the intersection of engines, which excludes RLS. It would deliver the
  weaker model on both engines rather than one.
- *Application-enforced isolation on any SQL engine.* Rejected — see
  above.
- *Keep it undocumented.* Rejected — an undocumented lock-in is
  discovered by whoever proposes MySQL in a partner conversation, and by
  then it sounds like an oversight rather than a decision.

**Consequences:**
- Any partner requirement for a different SQL engine is a **commercial
  no**, answered from this entry rather than re-derived.
- Should it ever become necessary, the entry point is not a driver: it is
  a decision to re-express tenant isolation, and it needs its own
  decision superseding D-24.
- Postgres major-version upgrades stay ordinary work; nothing here
  pins a version.

**Related Decisions:** D-24 (multi-tenant seams enforced by the
database), D-41 (engine portability by contract — the contrasting case),
D-47 (PJSIP Realtime via `res_config_pgsql`), D-57 (NATS *is* swappable)
**Traceability:** `docs/TOOLSET.md` §2.2, §3; HLD `03-domain-model.md`
§5; `api/migrations/`

---

**D-56 · No distributed cache in R1.0; authorization state is never
cached, verified state always is (2026-09-09).**

**Decision:** No Redis, Memcached, or equivalent. R1.0 ships with
PostgreSQL and NATS as its only stateful dependencies.

Where caching does happen, one rule decides it:

| Kind of state | Cached? | Example |
|---|---|---|
| **Authorization** — may this caller do this, right now | **Never** | Token validation reads the database per request (D-42), so disabling an account takes effect immediately |
| **Verified, self-proving** — expensive to derive, cheap to re-check | **Always, in process** | The entitlement is verified once on load and held in memory (D-53), because verifying per call setup would put cryptography in the call path (AC-06.3) |

**Context:** the two existing decisions on this each covered one case and
neither stated the principle, so "why is there no cache?" had no answer
to point at. D-42 rejected caching `ValidateToken` because "the caches
that fix it reintroduce the window the design closed". D-53 requires
caching the verified entitlement for the opposite reason. Both are right,
and the rule that reconciles them is above.

**Why no cache service in R1.0:**
- Deployment is single-node (D-08); an in-process map is faster than a
  network round trip and has no coherence problem to get wrong.
- Every cache adds a staleness window, and the two places pressure would
  push us to add one — authentication and licensing — are exactly where a
  staleness window is a security defect rather than a latency win.
- It is **another service the partner must run, back up, secure and
  patch** on their own hardware. For self-hosted software that cost is
  theirs, not ours, which makes it easy to underestimate.
- Nothing has measured PostgreSQL as the bottleneck. Adding a cache
  before a measurement is guessing with someone else's operational
  budget.

**Where a cache legitimately belongs later**, none of it R1.0: reporting
aggregates, IVR flow definitions, and PJSIP realtime lookups on the
Asterisk side. All read-mostly, none security-critical.

**Alternatives:**
- *Add Redis now for sessions and rate limiting.* Rejected — sessions are
  stateless JWTs validated against the database by design, and rate
  limiting is deferred (LLD-02 §10.5). Neither has a cache-shaped problem
  yet.
- *Cache authorization with a short TTL.* Rejected — "revoked but works
  for another thirty seconds" is the exact behaviour D-42 refused, and a
  TTL only sets the size of the hole.

**Consequences:**
- Adding any cache service is a decision that supersedes this one, and it
  must name what was measured.
- In-process caches remain fine and are used; they die with the process,
  which for verified state is correct rather than a limitation.
- Multi-node work (D-08) revisits this, because an in-process cache of
  verified state is per-node — correct, but no longer shared.

**Related Decisions:** D-08 (nothing built for year-three scale), D-42
(identity in-process; no auth caching), D-53 (verified entitlement is
cached in memory), D-55 (PostgreSQL is the datastore)
**Traceability:** `docs/TOOLSET.md` §4; `docs/hld/08-performance.md`;
`docs/lld/LLD-02-identity.md` §10.5

---

**D-57 · Event publishing goes through a port; the broker is confined to
one package and one wire (2026-09-09).**

**Decision:** Application code publishes domain events through a
`ports.EventPublisher` interface and the transactional outbox. It never
imports a broker package. NATS remains the implementation, behind
`internal/nats`, wired only in `cmd/atsap-api`, and a depguard rule
enforces that.

**Context:** the broker is *already* confined — `internal/nats` is
imported by exactly one file, `cmd/atsap-api/main.go`, and application
code writes to the `outbox` table rather than to NATS. That is the right
architecture and it happened for a good reason: the outbox is the seam.

> **Correction, 2026-09-09.** This entry as first written said "there is
> no interface". That was wrong: `postgres.OutboxPublisher` exists
> (`api/internal/postgres/outbox.go:28`) and `internal/nats.Publisher`
> asserts conformance to it. The accurate statement is narrower — the
> port exists but is **owned by the persistence package rather than a
> `ports` package**, and no gate enforces the boundary. The decision
> below is unchanged; only its premise was overstated.

What is unenforced is the boundary, not the abstraction: nothing fails if
someone imports `internal/nats` from an application package tomorrow, and
the port sits in `internal/postgres`, which is a persistence concern
owning a messaging contract. A property that is true, valuable, and
unenforced is a property with a short life (the same reasoning as D-48's
gate work and the `pbx-acl-boundary` rule).

**Consequences:**
- `OutboxPublisher` moves out of `internal/postgres` into a ports
  package, and a `broker-stays-behind-the-outbox` depguard rule denies
  `atsap-api/internal/nats` from every `internal/*/application`,
  `domain` and `rpc` package. Fault-injected once to prove it rejects.
  **Applied 2026-09-09:** the port and `OutboxEvent` now live in
  `api/internal/shared/ports`, and the rule additionally covers
  `internal/*/ports` and `internal/shared`. `internal/postgres` is
  deliberately excluded — it owns `OutboxWorker`, whose whole job is
  handing rows to a publisher, and it depends on the port rather than on
  the adapter.
- **Replacing NATS is then a bounded change**: `internal/nats` plus one
  line in the composition root. Kafka, RabbitMQ or Redis Streams all sit
  behind the same outbox drain, because the durability decision was made
  by the outbox, not by the broker.
- This is deliberately the opposite of D-55. Where PostgreSQL's
  substitution cost is the security model, the broker's is a package —
  so twelve-factor IV is honoured here and knowingly broken there.
- No behaviour changes. This is a boundary made explicit, not a
  redesign.

**Related Decisions:** D-41 (engine portability by contract — the same
pattern for Asterisk), D-48 (gates over stated intentions), D-55
(PostgreSQL, the contrasting case)
**Traceability:** `api/internal/nats/`, `api/cmd/atsap-api/main.go`,
`.golangci.yml`; `docs/TOOLSET.md` §3

---

**D-58 · Idempotency and immutability are named invariants, not
properties that happen to hold (2026-09-09).**

**Decision:** Two properties the design already depends on are stated
here, with where each applies and how each is enforced, because until now
they held in several places for several unrelated reasons and in one
place did not hold at all.

**Idempotency — required wherever an operation can be retried or
redelivered:**

| Site | Mechanism |
|---|---|
| Outbox → NATS | **At-least-once by construction.** The worker publishes and only then marks the row published; a crash between the two republishes it. The outbox row id is sent as the JetStream message id, so a repeat inside the dedupe window is discarded server-side |
| Every event consumer | **Must be idempotent.** Dedupe narrows the window, it does not close it — a republish after the window still arrives |
| `ProjectExtension` (D-47) | Upsert-based; already idempotent |
| ARI redelivery | Guarded by the `CallTerminated` state check |
| `ReleaseCapacity` | **Keyed by call id**, so a repeat release is a no-op rather than a decrement |
| `ApplyLicenseKey` | Applying the same token twice succeeds, changes nothing, and does not refresh `last_confirmed_at` |
| Public creates | Not idempotent by default; a caller-supplied idempotency key is decided per endpoint (`docs/API.md` §3a) |

**Immutability — required wherever a record is evidence:**

| Site | Why |
|---|---|
| `audit_logs` | BR-07. Append-and-read-only, asserted by a tripwire test |
| Usage ticks and call detail | BR-07 — partners bill from this data, so corrections are separate attributable adjustments, never edits |
| Outbox rows | Written once; only `published_at` is set afterwards |
| Residency zone | Fixed at provisioning, asserted (LLD-02) |
| The signed licence payload | D-53 — the mutable copy exists but is never authoritative |

**Context:** the question "does this design need idempotency and
immutability" had no single answer to point at. Both were relied upon in
four or five places each, enforced variously by a database constraint, a
test, an upsert, or nothing. That is how a property survives until the
day someone adds a code path that does not know about it.

**The one place it did not hold.** `ReleaseCapacity` as first designed
was at-most-once by *guard* — correct only while `finalizeTermination`
remains the single termination funnel. The failure direction is what
makes it worth fixing rather than documenting: a double release
under-counts, so the installation permits calls it should refuse. That is
licence leakage which no test notices, because everything continues to
work. Keying release by call id makes the invariant independent of the
guard.

**Alternatives:**
- *Exactly-once delivery.* Not available, and pursuing it is the classic
  distributed-systems error. At-least-once plus idempotent consumers is
  the reachable design; dedupe by message id makes the common case
  cheap.
- *Reverse the outbox ordering — mark published, then publish.* Rejected:
  it trades duplicates for lost events, and a lost usage event is
  unbillable revenue that nothing can reconstruct.
- *Leave both properties implicit.* Rejected — that is the state that
  produced the `ReleaseCapacity` gap.

**Consequences:**
- The JetStream stream carries a five-minute dedupe window, and a test
  fault-injected against it (publishing the same row twice delivers one
  message; removing the message id delivers two).
- `ReleaseCapacity` takes a call id rather than a channel count.
- New event consumers state how they are idempotent, in the change that
  adds them. "The broker handles it" is not an answer past the window.
- Nothing here changes an existing behaviour; it names what was already
  required and closes the one case that was not met.

**Related Decisions:** D-24 (multi-tenant seams), D-47 (upsert-based
projection), D-53 (the signed payload is authoritative), D-57 (the broker
sits behind the outbox)
**Traceability:** BRD §9 BR-07; `docs/API.md` §3a;
`api/internal/nats/publisher.go`, `api/internal/postgres/outbox.go`

---

**D-59 · Context-list drift is a gate, not a discipline (2026-09-09).**

**Decision:** `scripts/check-docs.sh` check 5 asserts that every bounded
context in HLD 04 §10.1's matrix has both a section in that document and
a row in `docs/lld/README.md`'s index table. A context added to the
matrix and nowhere else fails CI.

**Context:** ten documents enumerate the bounded contexts — HLD 04's
ASCII graph, its §10.1 matrix, its per-context sections, its §10.2 build
sequence, HLD 01's package tree, HLD 03's schema, the TRD's list and
mermaid view, `docs/lld/README.md`'s index, and D-48's map. Adding
`entitlement` (D-50) meant touching all ten.

The audit that accompanied it found the predictable result of having no
gate:

| Drift | Fixed |
|---|---|
| `hld/README.md` claimed "all 9 bounded contexts" | → 10 |
| BRD FBR-R1-12 said an unlicensed install "shall run permanently at a capped free floor rather than refusing service" — **contradicting D-52** | Rewritten |
| BRD used "Unregistered tier" in five places after §10.4 renamed the states to Setup / Free Community | Aligned |
| LLD-08 §3 declared `VerifyToken(..., pubKey ed25519.PublicKey)` after D-54 replaced it with a key set | Corrected |
| LLD-08 §3 declared `ReleaseCapacity(ctx, channels int)` after D-58 keyed it by call | Corrected |
| LLD-08 §9's handoff table predated the `licensing-capacity-grace` re-slice | Rewritten |
| LLD-08 §1's "zero `telephony-core` changes" tripwire, after it had already fired | Narrowed and recorded |
| D-49's "no key, no activation" bullet, superseded by D-52 but unmarked | Struck through, with the pointer |

Every one of those was written by someone who had the correct decision in
front of them, days or hours earlier. That is what makes it a gate
problem rather than a care problem.

**What the gate does not claim.** It checks two relationships, not ten.
Prose counts ("all 9 bounded contexts"), narrative descriptions, and the
ASCII and mermaid graphs are not machine-checkable, and check 5 does not
pretend to cover them — a gate believed to cover more than it does is
worse than no gate (D-28). It covers the two an agent actually reads
before proposing a change: is there a section describing this context,
and is there exactly one LLD for it.

**Found by fault injection, and worth recording.** The first version of
check 5 grepped the whole of `docs/lld/README.md`. Deleting a context's
index row still passed, because the delivery-phase prose mentions the
same context. The check now scopes to the index table. A gate's first
test is whether it can fail, and this one could not — for one of its two
branches — until it was injected against.

**Alternatives:**
- *A single generated source of contexts that all ten documents render
  from.* Rejected for now — the documents are prose for different
  audiences, and generating them would flatten the reason each mentions a
  context. Revisit if the count of enumerating documents grows again.
- *Rely on review.* Rejected — that is what produced the table above.

**Related Decisions:** D-28 (machine gates over review for anything
checkable), D-48 (one LLD per context; stable identifiers), D-50 (the
context whose addition prompted this)
**Traceability:** `scripts/check-docs.sh` check 5;
`docs/hld/04-bounded-contexts.md` §10.1; `docs/lld/README.md`

---

**D-60 · Tilt orchestrates local dev; Make owns workflows; mise owns pins
(2026-10-07).**

**Decision:** Local orchestration is specified in a `Tiltfile` over the
existing `deploy/docker-compose.yml`; every human-typed workflow is a
`make` target; every `mise run` task is a thin wrapper delegating to the
same-named target (`:` → `-`); mise remains the sole pinner and provider
of tool versions. Concretely: compose owns topology, Tilt owns
orchestration (live reload, manual rebuild of the minutes-long Asterisk
source build, and startup order *under Tilt*), the Makefile owns
workflows, `.mise.toml` owns pins. Startup order is the one deliberate
duplicate: compose keeps its `depends_on` so `mise run dev` still starts
in order without Tilt, and the Tiltfile's `resource_deps` mirror it —
change one, change the other. Proven end to end the night it landed: `tilt ci`
brought all six resources healthy (postgres, nats, asterisk, app, sipua,
env-guard), with `/healthz` returning 200, ARI endpoints 1000/1001
online, and both PJSIP contacts registered.

**Context:** `mise run dev` (`compose up --build`) rebuilt the world on
every change and knew nothing of startup order; the Asterisk source build
costs minutes, so each Go iteration paid for an engine rebuild it did not
need. Two `docker_build` overrides with `live_update` (toolchain-rich
`api/Dockerfile.dev`; production stays distroless) recompile the Go
binaries in-container in seconds. The one fault found while proving it:
Tilt's `only` paths are relative to the build context, not the Tiltfile —
root-relative patterns silently emptied the Docker context (`COPY conf/`
failed with `"/conf": not found`); the Tiltfile records this next to the
stanzas so the next author does not rediscover it.

**Alternatives:**
- *Compose only, no Tilt.* Rejected — no live reload, no startup
  ordering, no manual-trigger guard for the heavy image; every Go save
  rebuilt the engine.
- *Makefile calling tools directly, dropping mise.* Rejected — loses
  pinned, CI-identical tool versions (TOOLSET §1.5); bare `make` is
  supported only when the right tools are already on PATH.
- *Tiltfile replacing compose.* Rejected — compose stays the topology
  source of truth (the `.env` contract already states compose owns it);
  Tilt references it, never duplicates it.

**Related Decisions:** D-28 (machine gates over review — `tilt ci`
extends the pattern to the dev stack itself), D-59 (gates as code)
**Traceability:** `Tiltfile`; `api/Dockerfile.dev`; `Makefile`;
`.mise.toml`; `docs/TOOLSET.md` §5

**Amendment (2026-10-12) — Tilt is the dev loop; the console and code
generation join it.** In practice the stack kept being refreshed with
`make dev-app`, which rebuilds the distroless production image (minutes)
and replaces Tilt's container behind its back, so the live update this
decision exists for went unused. Now:
- Development runs under `tilt up`. A Go save syncs, recompiles in the
  container and restarts the app in seconds; no image is built.
- The console's Vite dev server is a Tilt resource (`console`, :5173,
  hot module reload, `/atsapbx.v1.*` proxied to the app per D-69), with
  `console-deps` running `npm ci` only when the lockfile changes (D-68).
  `tilt up -- --no-console` leaves it out.
- A `.proto` edit triggers `proto-gen`, which regenerates the Go stubs
  and the console's TypeScript from the same source; live update and
  HMR then pick both up. It does not run at startup (generated code is
  committed; buf's remote Go plugins need the network).
- `make dev` and `make dev-app` refuse while Tilt is running
  (`not-under-tilt`); they remain for when Tilt is not in use. An image
  rebuild under Tilt happens only when a Dockerfile or dependency set
  changes, or for Asterisk by manual trigger.

---

**D-61 · A user is one person across the installation; a principal is
that user's membership of one tenant (2026-10-11).**

**Decision:** `identity` gains a global **User** aggregate: one row per
person, keyed by a normalized email that is unique across the
installation. What was the principal becomes that user's **membership of
one tenant**. The table keeps its name and its ids, every role binding
and API key still hangs from it, and every `PrincipalID` already written
stays valid: in audit rows, in `TenantContext`, and in any other context
that recorded an actor. Credentials move off the principal onto the
user. The per-tenant username is retired; people sign in with their
email.

**Context:** A partner's engineer manages many customer tenants. Under
the one-tenant principal model (identity-auth-rbac), that engineer has one
account per customer, each with its own password, each needing its own
SSO link, and each needing to be disabled separately when they leave. SSO
makes the defect sharper. An identity provider asserts a person, not a
tenant, so a federated identity has to link to something that is one
person. The model was right for machines and wrong for people, and the
console is the first thing built for people.

**Rules that follow from it:**
- **A tenant administrator governs the membership, never the person.**
  They can add an existing user to their tenant, disable the membership,
  and grant or revoke its roles. They cannot rename the user, change the
  email, or disable the user, because each of those would reach into
  tenants they do not administer (AC-01.1).
- **Adding a member never reveals another tenant.** Adding an email that
  already has an account looks the same to the administrator as creating
  one. Which other tenants the person belongs to is visible only to the
  person and to platform scope.
- **Access tokens stay tenant-scoped.** A token names one membership
  (`sub` = principal id, `tid` = tenant), so RLS, the tenant match and
  every downstream context are unchanged. Switching tenant means asking
  for a new access token, not widening the old one.
- **Platform authority stays a system-scope binding on a membership** of
  the operator's tenant, as today. Moving it onto the user is a separate
  decision with no current driver.

**Alternatives:**
- *Keep tenant-scoped principals, and add credentials and external
  identities beside them.* Rejected: it keeps one account per tenant per
  person, which is the defect.
- *Rename `principals` to `tenant_memberships`.* Rejected for now. It
  churns every query, fixture and document for a name, and "principal"
  is still accurate: it is who is acting, in a tenant.
- *Merge duplicate emails silently during migration.* Rejected. Two
  principals with one email and different password hashes are two
  credentials, and choosing one locks a person out. The migration stops
  and names them, and the operator decides.

**Related Decisions:** D-24 (tenant_id everywhere), D-42 (identity stays
in-process), D-62 (sessions), D-63 (SSO readiness)
**Traceability:** PRD EPIC-01, AC-01.1, AC-01.5; LLD-02 §3, §5;
`openspec/changes/identity-accounts-and-sessions`

---

**D-62 · Console sessions are revocable, rotating refresh sessions;
access tokens stay 15-minute JWTs (2026-10-11).**

**Decision:** Signing in creates a **session**: a server-side row holding
the SHA-256 digest of a random 256-bit refresh secret. The secret
travels only in an `HttpOnly; Secure; SameSite=Strict` cookie scoped to
the session RPCs. Each refresh rotates it. A refresh secret presented a
second time revokes the whole session, because reuse means it was
copied. Access tokens remain 15-minute EdDSA JWTs held in memory by the
console, now carrying a session id. `ValidateToken` already reads the
database on every request (D-42, D-56), and it now also refuses a token
whose session is revoked, so signing out, a password change or a
disabled user takes effect on the next request. Lifetimes: 30 minutes
idle, 12 hours absolute. Machine clients keep API keys and are
unaffected.

**Context:** LLD-02 §5.3 deferred refresh "until a human-facing session
needs one". The console is that session. Without one, a person is logged
out every 15 minutes. Lengthening the JWT instead would leave a token
that cannot be withdrawn for its whole life.

**Alternatives:**
- *Long-lived JWTs.* Rejected: they cannot be revoked short of
  per-request checks, and then they are sessions anyway.
- *Refresh token in browser storage.* Rejected: any script injection
  reads it. An HttpOnly cookie is unreadable to scripts.
- *Redis-backed sessions.* Rejected by D-56. PostgreSQL holds the row,
  and the per-request read already exists.
- *CSRF tokens.* Not needed. ConnectRPC requests are JSON or protobuf
  POSTs with a protocol header, which a cross-site form cannot send
  without a CORS preflight, and the cookie is `SameSite=Strict`.

**Related Decisions:** D-42 (per-request validation), D-56 (no cache;
authorization is never cached), D-61
**Traceability:** PRD AC-01.5; HLD 12 §4; LLD-02 §5.3, §10.2

**Amendment (2026-10-12) — a 30-second grace window for the previous
secret (change `identity-refresh-grace`).** "A refresh secret presented a
second time revokes the whole session" signed people out by mistake. If a
refresh's response is lost — a reload, a closed tab or a dropped
connection while it is in flight — the server has already rotated the
secret, but the browser still holds the previous one. The console's rig
e2e reproduced this on every run.

Now, the immediately previous secret presented within **30 seconds** of
being rotated away is a **retry**: the session rotates again, the secret
from the lost response stops working, and the retry is recorded as a
`session.refresh_retried` auth event, logged at INFO. The window:
- is measured from the rotation (`sessions.previous_rotated_at`);
- is never extended by a retry;
- does not exist for sessions rotated before the change.

A secret presented after the window still revokes the session, as before.
An older secret is refused without revoking.

*Trade-off accepted:* a thief holding the previous secret who uses it
inside the window takes over the session, and the person is signed out,
without a replay being flagged. That requires an already-stolen HttpOnly,
SameSite=Strict, path-scoped cookie. Each use is an auth event, and the
person can end every session by changing their password.

*Alternatives:*
- *A per-issue reuse interval (secrets not rotated for N seconds).*
  Rejected: it alters every refresh, not only the failure case.
- *A client-side fix.* Impossible: the HttpOnly cookie arrives only in
  the lost response.

30 seconds matches Okta's default refresh grace period.

---

**D-63 · Ready for SSO, not built: federation links an issuer and
subject to a user, and sign-in starts by asking which method applies
(2026-10-11).**

**Decision:** The model and the sign-in flow are shaped now, so that
adding OIDC (first) and SAML (later) is an adapter behind a port, not a
schema or API redesign.
- **A user may have no password.** The password is one optional
  credential, and an account without one cannot sign in with a
  password.
- **An external identity is `(provider, subject)`**, unique, and linked
  to a user. It is never matched by email: email at an IdP is mutable and
  sometimes unverified, and matching on it is the classic account
  takeover.
- **An identity provider belongs to a tenant.** It is that customer's
  Entra ID, Google Workspace or Keycloak, configured with the email
  domains it is authoritative for. A domain is claimed by at most one
  provider in the installation, and only after it is verified.
- **Sign-in is two steps.** First "which methods for this email?", then
  the method. Today the answer is always "password". When a provider is
  enforced for a domain, the answer becomes "SSO" and password sign-in is
  refused for that domain's members. The answer for an unknown email
  looks exactly like the answer for a known one, so the first step is
  not an account-existence oracle.
- **No IdP is shipped or required.** Federation is with the customer's
  existing provider. The platform never makes partners run Keycloak.
- **MFA is deferred.** SSO users get their IdP's MFA. A TOTP second factor
  for password users is a recorded future change, slotted as a second
  credential kind on the user.

**Context:** The owner asked that SSO be ready, not built, before the
console. The expensive parts to retrofit are the data model (a mandatory
password, per-tenant accounts) and the shape of the sign-in screen. The
protocol work is not expensive to retrofit. It needs a vetted OIDC
library (TOOLSET §6), as LLD-02 §5.3 already anticipated.

**Alternatives:**
- *Build OIDC now.* Deferred by the owner: it delays console slice A and
  needs an IdP in the test rig.
- *Delegate all authentication to a bundled Keycloak.* Rejected: it is
  another stateful service the partner must run, back up and patch
  (D-56's reasoning), and it moves the per-request revocation guarantee
  out of our hands.
- *Link IdP logins by email.* Rejected: it enables account takeover.

**Related Decisions:** D-61, D-62, D-56, TOOLSET §6
**Traceability:** LLD-02 §3, §5, §6, §8; HLD 05; HLD 12 §4

---

**D-64 · Password sign-in is throttled in identity, and credentials are
recoverable by email link or administrator reset (2026-10-11).**

**Decision:**
- **Throttling** is done by `identity` itself, before password
  verification. It is keyed separately by account (the normalized email,
  whether or not it exists) and by source address. It uses exponential
  backoff after five consecutive failures, capped at 15 minutes, and
  never locks an account outright, since a hard lock is a
  denial-of-service on a known victim. A failure more than 15 minutes
  after the previous one starts a fresh count, so an office behind one
  address never accumulates a day of typos into a block. State lives in PostgreSQL (D-56). A throttled attempt is
  refused with `RESOURCE_EXHAUSTED` and a retry delay. It answers the same
  for unknown and known emails.
- **An unknown email costs the same as a wrong password.** The current
  code returns early on an unknown username, skipping Argon2id, so
  response time reveals which accounts exist. Verification now always
  runs, against a fixed dummy hash when there is no account.
- **Self-service password change** needs the current password. It
  revokes every other session of the user.
- **Email reset link:** a request always answers the same, whatever the
  email. If an account with a password exists, a single-use secret valid
  for 30 minutes is sent; only its digest is stored. Completing the reset
  sets the password and revokes every session. Users whose domain
  enforces SSO get no link, because their IdP owns their password. Mail is
  sent through a port `identity` owns. An SMTP adapter is wired at the
  root, and the dev rig captures mail in Mailpit.
- **Administrator reset:** sets a temporary password the user must change
  at next sign-in. Until it is changed, that sign-in can do nothing but
  change it. A tenant administrator may reset only a user who belongs to
  no tenant they do not administer. Otherwise only platform scope can,
  because resetting a shared person's password from one tenant would
  take over their access to the others (D-61).
- **Authentication events** (sign-in success and failure, throttling,
  password change and reset, session revocation) are recorded in an
  append-only `auth_events` table keyed by user, not tenant. `audit_logs`
  stays the record of administrative mutations. An administrator's reset
  is both an audit row in their tenant and an auth event.

**Context:** LLD-02 §10.5 put brute-force protection "at the connection
boundary — an edge proxy". The platform is self-hosted (D-08), and many
partners will run it with no proxy in front, so "the proxy will do it"
means nothing does. The limiter has to ship with the product. This
decision supersedes §10.5 on that point. It still sits beside the auth
logic rather than inside it.

**Alternatives:**
- *Hard lockout after N failures.* Rejected: anyone who knows an email
  can lock that person out.
- *Rate limiting in an edge proxy only.* Rejected: it is not
  guaranteed to exist on a self-hosted install.
- *Security questions.* Rejected (NIST SP 800-63B §5.1.1.2).

**Related Decisions:** D-56 (state in PostgreSQL), D-61, D-62, D-63
**Traceability:** PRD AC-01.5; LLD-02 §10.5 (superseded in part), §10.8;
HLD 05

---

**D-65 · Users and extensions stay separate; `pbx-core` owns the link
between them, and the link is Phase B. Phase A's console works without it
(2026-10-11).**

**Decision:**
- **Separate concepts.** A **user** signs in: identity, D-61. An
  **extension** is a line a device registers to: `pbx-core`. Neither
  requires the other.
  - A lobby phone, a fax line or a conference room is an extension with
    no person.
  - An administrator or supervisor who never takes calls is a user with
    no extension.
- **The link lives in `pbx-core`, as two aggregates keyed by
  `PrincipalID`** (the membership, so it is tenant-scoped by
  construction):

| Aggregate | What it says | Cardinality |
|---|---|---|
| **`ExtensionAssignment`** | "This extension belongs to this person": their desk phone, their softphone | An extension has at most one owner; a person may own several |
| **`Agent`** | "This person takes queue calls": queues and skills, state (`LoggedOut`, `Available`, `OnCall`, `WrapUp`, `Paused`), and the device they are logged in at for this shift | One per membership that is an agent |

- **Hot-desking (US-03.4) is an agent session, not an ownership
  change.** An agent logs in at a device for a shift, calls for them ring
  there, and logging out returns the device to its own routing.
  Ownership is configuration; hot-desking is state.
- **Calls point at people through the extension.** A call participant
  records the extension id, and the owner or logged-in agent at that
  moment, alongside the engine endpoint. Per-person history, "my calls",
  agent reports and role-scoped visibility (agents see their own calls)
  read those columns. They also replace the engine-identifier field that
  `GetCall` exposes today (`console-apis-phase-a` G3).
- **Identity is untouched.** It does not know extensions exist, and
  `pbx-core` reads only `PrincipalID` (HLD 04 §10.1).
- **All of the above is Phase B.** It is built in `pbx-extension-assignment`
  (ownership, plus the participant's extension and owner), then
  `pbx-ivr-flows`, `pbx-queues` (`Agent` and state) and LLD-09 reporting
  (immutable CDR and per-person views).

**What Phase A's console does without it.** It is a working
administration console:

| Screen | Works in Phase A because |
|---|---|
| Users | Users have roles and status; no extension field is shown |
| Extensions | Number, name, registration status; no "assigned to" column yet |
| Call history | Calls already record the extension **number** as the source of a placed or desk-phone call and the dialled number of an inbound one. The console joins numbers to extension names from the extension list it already loads, client-side |

Nothing in Phase A needs to know who is behind an extension: no
voicemail, no queues, no per-person history. The Phase A screens are
designed so the Phase B columns ("assigned to", "agent") slot in without
a redesign.

**Context:** In 3CX, a user *is* an extension. That works for one office
per server and breaks down for shared phones, hot-desking and people
without phones. Contact-centre systems (Vicidial's user login plus phone
login, and queue-agent models generally) separate the person from the
device for exactly those reasons. Our multi-tenant, partner-run,
contact-centre roadmap needs the separation. Merging them now would have
to be undone in Phase B.

**Alternatives:**
- *User = extension (the 3CX model).* Rejected for the reasons above.
- *Put the link in identity.* Rejected: identity would learn about
  phones, and agent state changes many times a minute, which is
  telephony state, not identity state.
- *Build the link in Phase A.* Rejected: no Phase A screen or flow needs
  it (D-46). The console stays useful without it.

**Related Decisions:** D-42 (a principal signs in, an extension
registers a phone), D-46 (phases and console slices), D-61 (users and
memberships), D-43 (RPCs only for named consumers)
**Traceability:** PRD US-03.4, US-03.5, EPIC-03, EPIC-07; LLD-03 §1,
§3.1, §12; HLD 04 §2; HLD 18 §7; `console-apis-phase-a` G3

---

**D-66 · Identity hardening: credential kinds, rotatable signing keys,
off-network recovery, admin MFA before GA, and revocation by broadcast at
multi-node (2026-10-11).**

**Decision:** Six refinements to D-61 to D-64, from an architecture
review against industry practice (NIST SP 800-63B, OWASP ASVS L2,
RFC 9700, SCIM RFC 7644). The first three are built in
`identity-accounts-and-sessions`; the rest are decided now and built
later.

1. **Credentials have kinds.** One `user_credentials (user_id, kind,
   secret, must_change, …)` table with `kind = password` today, so TOTP
   and passkeys (WebAuthn) are new kinds rather than new schema. At most
   one password per user. *(Built now.)*
2. **Token signing keys rotate without signing anyone out.** Each token
   carries a `kid`: the first 8 bytes, in hex, of the SHA-256 of the
   public key. The validator accepts the current key
   (`ATSAPBX_JWT_KEY`) and any previous keys
   (`ATSAPBX_JWT_PREVIOUS_KEYS`), issues only with the current one, and
   refuses an unknown `kid`. It does this before any signature work,
   alongside the algorithm pin. The same pattern as licensing's key set
   (D-54). *(Built now.)*
3. **An operator can recover an account off the network.**
   `atsap-api admin reset-password --email …` runs on the server, like
   `bootstrap`, sets a temporary password that must be changed, revokes
   every session, and records an auth event and a system audit entry.
   Without it, an installation whose last administrator forgot their
   password and has no mail configured has no way back in. *(Built now.)*
4. **MFA for administrator roles before general availability.** A PBX
   administrator account is a toll-fraud target. Order after this
   change: `identity-oidc`, then `identity-mfa` (TOTP and passkeys, with
   required MFA enforceable for `TENANT_ADMIN` and `PLATFORM_ADMIN`),
   then SCIM 2.0 provisioning. MFA stops being "someday". *(Decided.
   **Amended 2026-10-11 by the owner:** `identity-mfa` is Phase B work,
   still before GA. Phase A pilots rely on Google's 2-step verification
   for Google sign-ins (D-67).)*
5. **Revocation at multi-node is a broadcast, not a cache window.** On
   one node, `ValidateToken` reads the database per request (D-42, D-56).
   When the platform goes multi-node (D-08), each node may cache
   validity in-process **only** if revocations are published on NATS
   (already present) and drop the cached entry everywhere on receipt. A
   time-based cache stays rejected. This supersedes D-56 only for that
   deployment shape, and only with the broadcast. *(Decided; built at
   multi-node.)*
6. **The partner hierarchy is installation → tenants.** Partner
   engineers hold platform scope. A least-privilege technician is a
   person with memberships in exactly the customers they serve (D-61). A
   `tenant-group` scope is added only if partners ask. *(Documented.)*

**Alternatives:**
- *A separate table per credential kind.* Rejected: every kind shares
  ownership, lifecycle and audit, and a new kind would mean a new
  migration and store.
- *Rotating the key by redeploying with a new one.* Rejected: it signs
  everyone out, so in practice nobody rotates.
- *Recovery only by email.* Rejected: mail is optional on a self-hosted
  install.

**Related Decisions:** D-08, D-42, D-54 (key sets), D-56, D-61–D-64
**Traceability:** LLD-02 §3.1, §5.3, §5.4, §8, §9; HLD 03 §5; HLD 05 §1.2

---

**D-67 · "Sign in with Google" for personal Gmail accounts: one
installation-wide provider, linked to an existing person, never by
matching email (2026-10-11).**

**Decision:** The first external sign-in method is Google, for personal
Gmail accounts as well as Google Workspace. It differs from the company
SSO of D-63 because a Gmail address has no company domain behind it.
- **One provider for the installation, not per tenant.** The partner
  registers one Google OAuth client (scopes `openid email profile`,
  redirect on their own HTTPS domain), configured once; the client secret
  is stored encrypted.
- **No self-signup.** "Sign in with Google" never creates a person or a
  membership. An administrator adds the person by email, as today.
  *(Superseded for the sign-up path only by D-111: an installation may
  open Google trial sign-up. Sign-in itself still never creates a
  person or a membership.)*
- **Linking happens one of two ways, never by matching email at sign-in.**
  1. *On invitation:* the invitee opens the emailed link and chooses
     Google. The link is made only if Google's verified email equals the
     invited email. The ticket proves the inbox; Google proves the account.
  2. *From the account screen:* a signed-in person links Google after
     re-entering their password, so a stolen session cannot attach an
     attacker's Google account.

  Afterwards the person is found by Google's `sub` (the external identity
  of D-63). An unlinked Google account is refused like a wrong password.
- **Public email domains can never be claimed.** `gmail.com`,
  `googlemail.com`, `outlook.com`, `hotmail.com`, `yahoo.com` and the like
  are refused by `ClaimDomain`. Otherwise one tenant could route every
  Gmail user to itself. Company-domain enforcement (D-63) stays as
  designed, for Workspace and Entra ID later.
- **Discovery shows the Google button to everyone** when Google is
  configured. Shown regardless of the email, it reveals nothing.
- **Built to the OIDC standard, shipped and supported for Google only.**
  The code is generic OpenID Connect (`coreos/go-oidc`,
  `golang.org/x/oauth2`, vetted under TOOLSET §6), so Microsoft accounts
  and Entra ID later are mostly configuration.

**Context:** Many of our target businesses, especially in Cameroon and
wider Africa, run on Gmail rather than a company identity provider.
Google's own 2-step verification then protects their sign-in, a useful
stopgap while our MFA waits for Phase B (D-66 amended).

**Alternatives:**
- *Workspace only (domain-routed SSO).* Deferred: it excludes the Gmail
  users who are the immediate market.
- *Just-in-time accounts from any Google sign-in.* Rejected: on a B2B
  platform, people are added by administrators.
- *Link by matching email at sign-in.* Rejected: account takeover (D-63).

**Consequences:** Account recovery for a linked Google sign-in is
Google's, not the company's. When someone leaves, the administrator must
remove the membership, because a company cannot disable a personal Gmail.
A per-tenant "allow Google sign-in" switch is a later addition.

**Related Decisions:** D-61, D-62, D-63, D-66
**Traceability:** LLD-02 §4, §8, §9; planned change `identity-oidc-google`

---

**D-68 · The console's dependency baseline is fixed and exact; anything
else needs a recorded decision (2026-10-12).**

**Decision:** The Phase A console (`console/`, change `console-foundation`)
uses exactly these packages, pinned with `npm install --save-exact` and
locked by a committed `package-lock.json`. Versions were verified against
the npm registry on 2026-10-12. Every one is MIT or Apache-2.0
(`@bufbuild/protobuf` also includes BSD-3-Clause code).

| Package | Version | Purpose |
|---|---|---|
| react, react-dom | 19.2.8 | UI runtime (latest 19.2 patch; 19.3.0 exists and is not adopted) |
| react-router | 8.4.0 | Data Mode SPA routing |
| @tanstack/react-query | 5.104.2 | Server-state caching and invalidation |
| @connectrpc/connect, @connectrpc/connect-web | 2.2.0 | Typed Connect client runtime and browser transport |
| @bufbuild/protobuf | 2.16.0 | Protobuf runtime required by Connect 2 and the generated code |
| @bufbuild/protoc-gen-es | 2.16.0 | TypeScript generation, including service descriptors |
| typescript | 7.0.2 | Type checking (`tsc --noEmit`); bundling never depends on it |
| vite | 8.3.4 | Build and dev server |
| @vitejs/plugin-react | 6.1.2 | React transform (requires Vite 8) |
| vitest | 4.1.11 | Unit and component tests (4.x as specified; 5.x exists and is not adopted) |
| jsdom | 29.1.1 | DOM environment for Vitest in Node (30.x exists and is not adopted) |
| @testing-library/react | 16.3.3 | Component rendering |
| @testing-library/dom | 10.4.2 | Required peer of Testing Library React 16 and jest-dom |
| @testing-library/user-event | 14.6.7 | User interaction |
| @testing-library/jest-dom | 7.0.1 | DOM matchers |
| @types/react, @types/react-dom | 19.2.18, 19.2.7 | React declarations |
| msw | 3.0.3 | HTTP mocking in component tests (Node interception) |
| @playwright/test | 1.64.0 | Browser E2E |

The owner approved the table on 2026-10-12. The three rows the original
table omitted (`@bufbuild/protobuf`, `@testing-library/dom`, `jsdom`) were
approved separately the same day, because the stack cannot run without
them.

**Rules:**
- Runtime: `console/mise.toml` pins Node 24 and npm 11. mise installs
  runtimes only, never project libraries.
- CI installs with `npm ci` and runs `npm audit --omit=dev
  --audit-level=high`. Nobody runs `npm audit fix` automatically.
- Explicitly rejected: Webpack, Create React App, Next.js, TanStack
  Router, Redux, Zustand, Jest, Cypress, Axios, GraphQL clients, CSS-in-JS
  runtimes, and component kits. The console uses plain CSS with semantic
  tokens and hand-built accessible primitives.
- React Compiler is not configured. Memoize only after a measurement shows
  a need.
- Adding, substituting or upgrading a package past its pinned major or
  minor is a new decision that supersedes this row. A patch update within
  a pinned minor is a reviewed lockfile change.

**Amendment (2026-10-13, D-71):** `@vitest/coverage-v8` 4.1.11 (MIT,
dev-only, the coverage provider matching Vitest 4.1.11) is added, approved
by the owner. The approved ESLint packages (eslint, typescript-eslint,
eslint-plugin-react-hooks, eslint-plugin-jsx-a11y) are **not** installed:
typescript-eslint supports TypeScript below 6.1 only, and TypeScript 7
exposes no JavaScript compiler API. A substitute linter needs a further
approval (D-71, Open).

**Amendment (2026-10-14, D-71):** the console linter is **Oxlint 1.86.0**
with **oxlint-tsgolint 7.0.2003**, both MIT and dev-only, approved by the
owner. Oxlint carries the rules the ESLint set was chosen for — its
typescript, react (including the hook rules) and jsx-a11y plugins — and
oxlint-tsgolint runs its type-aware rules on TypeScript 7's own compiler,
which is why it works where typescript-eslint cannot. Exact versions, the
newest at least two weeks old; `npm audit --omit=dev` is unaffected
because neither ships in the bundle.

**Amendment (2026-12-25, D-103):** `@axe-core/playwright` 4.14.1 (with
`axe-core` 4.14.1, both MPL-2.0, dev-only) is added for the axe
accessibility scan in the browser tiers, approved by the owner. D-103
records the test-only licence exception.

**Related Decisions:** D-35 (permissive FOSS, supply-chain scanning), D-36
(React + TypeScript), D-43 (public APIs only), D-60 (mise owns pins)
**Traceability:** `console/package.json`, `console/package-lock.json`,
`console/mise.toml`; `docs/TOOLSET.md` §3a; HLD-19;
`openspec/changes/console-foundation`

---

**D-69 · Production serves the console and the API from one HTTPS origin,
through a reverse proxy (2026-10-12).**

**Decision:** On a partner's server, a reverse proxy (Caddy or nginx)
terminates HTTPS on one origin, for example `https://pbx.example.com`:
- it serves the built console (`console/dist`), falling back to
  `index.html` for any route that is not a file (SPA history fallback);
- it forwards `/atsapbx.v1.*` to the API (`app:8080`);
- it sets the security headers (HSTS, Content-Security-Policy,
  X-Content-Type-Options, Referrer-Policy, frame-ancestors).

The console calls the API with relative URLs, so no API base URL is baked
into the build. In development, the Vite dev server proxies
`/atsapbx.v1.*` to `http://localhost:8080` the same way.

**Context:** The refresh secret is an `HttpOnly; SameSite=Strict` cookie
scoped to `/atsapbx.v1.AuthService/` (D-62). It is sent only when the
console and the API are on the same site. One origin also removes CORS
from the design entirely.

**Alternatives:**
- *The Go server serves the console's files.* Rejected for now: it adds a
  backend handler that `console-foundation` lists as a non-goal, and ties
  console releases to API releases (HLD-12 §5 deploys them independently).
- *Separate origins with CORS and `SameSite=None`.* Rejected: it weakens the
  cookie's protection for no gain on a self-hosted install.

**Related Decisions:** D-62 (sessions), D-36, HLD-12 §5
**Traceability:** `console/DEPLOYMENT.md`, `console/vite.config.ts`

---

**D-70 · The server reports every licence and capacity state; the console
never derives one (2026-10-12).**

**Decision:** The console renders the PRD §11.2 states exactly as the API
reports them. Today `GetLicenseStatus` reports four: Setup, Valid,
Entitlement Unverified and Degraded. Before the licence screen is built, a
small licensing change extends it so the server itself reports **Free
Community**, **Capacity Warning** (80% of entitlement) and **Capacity
Reached** (100%), with the thresholds applied server-side. **Suspended**
is a tenant's status, not a licence state; the console shows it from the
tenant. The browser never computes a state from channel counts.

**Context:** The console brief requires all eight PRD states and forbids
guessing them in the browser. Thresholds computed in two places drift, and
a console that says "Valid" while the server refuses calls is the failure
PRD AC-10.9 exists to prevent.

**Related Decisions:** D-11, D-14, D-52 (licensing), D-43
**Traceability:** PRD §11.2; LLD-08; HLD-19 §6; a licensing change to be
proposed before `console-foundation` task 2.3

---

**D-71 · Quality and supply-chain gates run headless, from one command,
for both stacks (2026-10-13).**

**Decision:** Code quality and supply-chain safety are machine-checked by
command-line tools pinned in `.mise.toml`, run by `make quality` locally
and by the same targets in Jenkins. No dashboard server is part of any
gate.

| Need | Tool | Gate |
|---|---|---|
| Go static analysis | golangci-lint, expanded (gosec, errorlint, bodyclose, noctx, contextcheck, nilerr, rowserrcheck, sqlclosecheck, gocritic, revive, misspell, gocognit 30, nolintlint) | 0 issues. A suppression names its linter and its reason. |
| Coverage | Go `-cover` across unit, integration and e2e (the Tilt dev app is instrumented), merged with `go tool covdata`; `@vitest/coverage-v8` for the console | Floors in `quality/coverage-floors.json`, raised only by `make coverage-ratchet`, never lowered |
| Dependency vulnerabilities and licences | OSV-Scanner 2.6.0 over `api/go.mod` and `console/package-lock.json`, plus govulncheck and `npm audit` | Any known vulnerability, or any licence outside the allowlist, fails |
| Committed secrets | gitleaks 8.30.1 | Any finding fails; the allowlist names exact synthetic fixture values only |
| Images and SBOM | Trivy 0.75.0 (was a 2024 image pin) | HIGH/CRITICAL fail; a CycloneDX SBOM per image is archived |

Reports are JUnit, Cobertura/LCOV, SARIF and CycloneDX, which Jenkins
renders. Every gate fails by its exit code alone.

**Context:** Before this, golangci-lint ran 5 linters, coverage was recorded
but never gated, the console was not in CI at all, D-35's licence rule was
enforced by nothing, and nothing scanned for secrets. Applying the gates
found real defects:
- misattached doc comments;
- `os.Exit` skipping deferred cleanup in three programs;
- int-to-int32 conversions that could wrap;
- 10 HIGH CVEs in `golang.org/x/crypto` inside the shipped binary,
  invisible to govulncheck because unreachable;
- 9 Go 1.25 standard-library advisories, fixed by moving to Go 1.26.9
  (owner approval, 2026-10-13).

**Alternatives:**
- *SonarQube.* Rejected as the gate: it needs a server and database, and
  the free Community Build analyses one branch, not pull requests. It can
  later read the same reports as a dashboard without changing any gate.
- *OWASP Dependency-Check.* Rejected: it matches by CPE, noisy and slow for
  Go and npm, and needs an NVD API key. OSV-Scanner matches exact lockfile
  versions against the Go, GitHub and npm advisory databases.
- *Trivy alone for source SCA.* Kept for images; OSV-Scanner is preferred
  for lockfiles for its licence policy.

**Licences (clarifies D-35; pending owner confirmation):** the allowlist is
D-35's list plus four other OSI/FSF permissive licences found in the tree:
PostgreSQL (`pgerrcode`, in the Go binary), MIT-0, BlueOak-1.0.0
(`lru-cache`) and CC0-1.0 (`mdn-data`). MPL-2.0 `lightningcss` (Vite's CSS
tool) is a named, reasoned exception in `quality/osv-scanner.toml`: it is
build-time only and none of it is in the console bundle; D-35 governs what
ships.

**Console linter (resolved 2026-10-14):** the approved ESLint set cannot
run because typescript-eslint needs TypeScript's JavaScript compiler API,
which TypeScript 7 does not have. The owner approved Oxlint with
oxlint-tsgolint instead (D-68 amendment of the same date); `make
console-lint` runs it in `console-check` and `make quality`.

**Related Decisions:** D-28, D-59 (gates as code), D-35 (licences, scanning),
D-40 (Go standards), D-60 (mise owns pins), D-68 (console dependencies)
**Traceability:** `.golangci.yml`, `Makefile` (Quality and supply chain),
`Jenkinsfile`, `quality/`, `scripts/coverage-go.sh`, `api/cmd/covergate`;
`openspec/changes/quality-and-supply-chain-gates`

---

**D-72 · Nothing is provisioned before a licence is applied (2026-10-13).**

**Decision:** While no licence has been applied (the Setup state),
creating an extension or provisioning a tenant through the public API is
refused with `FAILED_PRECONDITION` and a reason saying no licence is
applied. The signal travels through the cap ports pbx-core and identity
already own, as a "not licensed" error rather than a number, so neither
context depends on licensing. The operator's command-line bootstrap of the
first tenant and its platform administrator is exempt: a licence can only
be applied once that administrator exists. A degraded installation keeps
its caps and is unaffected (AC-06.13).

**Context:** Unlimited is spelled 0 (D-49, D-51), and the Setup
entitlement also carries 0, so before activation both caps read as
unlimited and provisioning was unbounded. D-52 already says absence of an
entitlement is never unlimited; this applies it to provisioning.

**Related Decisions:** D-49, D-51, D-52
**Traceability:** `openspec/changes/phase-a-hardening` (design D4, task
3.1); specs `pbx-core/extension-management`, `identity/tenant-provisioning`

---

**D-73 · A taken-over Stasis application fails readiness and is not taken
back (2026-10-13).**

**Decision:** The app reports itself not ready while it is not receiving
call events: while its ARI event connection is down, and after Asterisk
reports `ApplicationReplaced` because another process registered the same
Stasis application. A takeover is logged at ERROR. The app does not
re-register the application by itself. An operator or orchestrator
restarts it.

**Context:** On 2026-10-13 a second app process on the dev rig took the
application over. Asterisk keeps the old connection open but sends it
nothing, so the running app kept reporting ready while calls stuck at
Presenting. If the app re-registered automatically, two live instances
would take the application from each other in turn and lose calls on
both, each still reporting ready. One instance that says it is not ready
is the safer failure.

**Related Decisions:** D-19 (correlation), D-12 (degradation never
disables a running system)
**Traceability:** `openspec/changes/phase-a-hardening` (design D5, tasks
4.1–4.2); spec `telephony-core/call-lifecycle`

---

**D-74 · The platform checks carriers itself, with SIP OPTIONS (2026-10-14).**

**Decision:** Trunk health comes from a check the platform makes: a SIP
OPTIONS request over UDP to each trunk's host and port, every 30 seconds
(`ATSAPBX_TRUNK_PROBE_INTERVAL`) and at once when a trunk is created or
its address changes. Any final response is the carrier answering (a 403
to an unauthenticated OPTIONS included); a server error, silence, or a
host that does not resolve is not. A new trunk is `Unknown` until checked,
and every health carries its reason and the time it was observed. The
check is written in the platform (`internal/pbx/acl/sipprobe`); no SIP
library is added.

**Context:** A trunk whose host did not exist was shown Healthy: health
defaulted to Healthy and changed only on answered calls. Asterisk 22 does
not qualify realtime AORs — with `qualify_frequency` set, their static
contacts stay `NonQual` and `pjsip qualify` sends nothing (measured on the
dev rig, 2026-10-14). Making it do so needs a sorcery memory cache in
front of every AOR, extensions' included, which risks a new extension not
registering until the cache refreshes.

**Trade-off accepted:** the OPTIONS leaves from the app's network, not
Asterisk's. On the single-host deployment both reach a carrier from the
host's address; a host name can still mean different machines to each (on
the dev rig, `localhost`). A trunk Asterisk can reach but the app cannot
reads Unhealthy — visible and explainable, unlike a silent Healthy.

**Related Decisions:** D-47 (engine projection), D-73 (readiness)
**Traceability:** `openspec/changes/pbx-trunk-health-probing` (design
D1); spec `pbx-core/trunk-routing`

---

**D-75 · The platform resolves carrier names; Asterisk identifies by address only (2026-11-01).**

**Decision:** The engine's identify rows (`ps_endpoint_id_ips.match`) hold
only IP addresses, never a host name. A trunk configured by IP is
projected as given. A trunk configured by name is resolved by the
platform, in the trunk check of D-74 (at once on create or a host change,
then every interval). Every address found (A and AAAA) is recorded on the
trunk and projected in the same transaction. When a name that resolved
before fails to resolve, the last addresses are kept; a different set
replaces them; a host change clears them. An unresolvable host is
accepted, flagged `Unhealthy · Host not found`, and recognises no inbound
call (owner, 2026-11-01). The outbound contact and `from_domain` stay
names: carriers expect their domain, and the lookup there is per call.

**Context:** Asterisk loads the realtime identify rows for every request
that reaches identification by address, and resolves each name among
them. Carrier requests from every tenant reach it (phones are identified
by username first). One tenant's typo, `locslhodt`, cost about 5 seconds
per request on 2026-10-13. On 2026-11-01 the rig counted twelve lookups
for three carrier INVITEs (`pbx-trunk-host-resolution` task 1.1).

**Alternatives rejected:**
- A caching resolver beside Asterisk (dnsmasq, unbound): the first miss
  and a timing-out name still block. Docker's resolver answers a
  single-label typo with a temporary failure, which is not negatively
  cached. It would add a moving part to the engine image.
- Refusing an unresolvable host at creation: a host that later stops
  resolving stalls everyone again. The owner chose accept-and-flag.
- Static `pjsip.conf` identify: trunks are realtime by design (D-47).
- A separate resolver loop: the D-74 check already resolves at the
  wanted cadence, under the compare-and-set that guards a stale check.

**Trade-off accepted:** names are resolved on the app's network, as the
D-74 probe is. A carrier that moves to a new address is refused for up to
one check interval.

**Related Decisions:** D-47 (engine projection), D-74 (carrier checks)
**Traceability:** BRD FBR-R1-03 (any carrier, a failing one detected),
FBR-R1-04 and BR-08; PRD INV-10 (one tenant cannot affect another),
US-10.10; `openspec/changes/pbx-trunk-host-resolution` (design D1–D5);
specs `pbx-core/trunk-routing`, `pbx-core/endpoint-projection`

---

**D-76 · A carrier is recognised from its published signalling ranges; addresses that cannot be a carrier are refused (2026-11-01).**

**Decision:** A trunk carries an optional list of up to 20 inbound
signalling addresses: IPv4 or IPv6 addresses or CIDR ranges, no broader
than /16 (IPv4) or /32 (IPv6). The carrier's calls are recognised from the
host's addresses (D-75) **and** from these. The list is configuration,
written with the trunk and projected at once.

One domain rule, `CarrierAddress`, says what can be a carrier. Loopback,
link-local, unspecified, "this network" (`0.0.0.0/8`), multicast and
IPv4-mapped ranges cannot; private and CGNAT ranges can. The rule is
applied:
- to the host at create and update, which also refuses `localhost` and
  `*.localhost` (RFC 6761);
- to every inbound address;
- to what a name resolves to, where such addresses are never checked or
  recognised and the trunk reads `Unhealthy · Address not allowed`;
- to the identify match itself.

**Context:** Carriers such as Twilio, Telnyx and Vonage send calls from
published ranges that differ from the host a trunk sends to, so with only
a host their calls were refused. That contradicts FBR-R1-03 ("connect to
any standards-compliant carrier") and VP-3 (BYOT). The owner's `localhost`
trunks (2026-11-01) showed the other half: inside the platform, that name
is the platform itself. The trunk could never work, the console said only
"No response", and the carrier check was aimed at the platform's own
services (OWASP A10, server-side request forgery).

**Alternatives rejected:**
- Replacing the host's addresses with the list: a carrier that also
  signals from its host would silently stop being recognised.
- Asterisk `permit`/`deny` ACLs: they filter but do not attribute a call
  to a trunk and tenant.
- Any range allowed: `0.0.0.0/0` would capture every unidentified request
  for one tenant.
- Refusing private ranges as hosted platforms do: AtsaPBX runs on the
  partner's network (BRD: deployed on their infrastructure).
- Resolving at creation to refuse loopback targets: names change, and D-75
  keeps lookups off the request path; the check-time filter covers every
  case.
- Reusing "Host not found" or "No response" for a forbidden target: both
  are false, and the second misled the owner.

**Trade-off accepted:** overlapping ranges across trunks or tenants are
not detected. Refusing one would reveal another tenant's carrier (INV-10).
The shared-carrier-address change that follows owns the problem.

**Related Decisions:** D-47 (engine projection), D-74 (carrier checks),
D-75 (names resolved by the platform)
**Traceability:** BRD FBR-R1-03, VP-3; PRD US-10.10, INV-10; OWASP A10;
`openspec/changes/pbx-carrier-addresses` (design D1–D5); spec
`pbx-core/trunk-routing`

---

**D-77 · Carrier traffic enters through one ingress and is attributed by the platform (2026-11-01).**

**Decision:** The engine has one platform-owned endpoint for all carrier
traffic, `carrier-ingress`. It carries no tenant, and its identify row is
the union of every trunk's carrier addresses and inbound ranges, across
tenants. Per-trunk identify rows are removed; trunk endpoints still send
calls out.

The platform attributes each carrier call from the transport source
address (`CHANNEL(pjsip,remote_addr)`) and the dialled number:
- **exactly one** trunk whose addresses contain the source, and whose
  tenant owns the number, routes the call as that tenant's trunk;
- **none or several** are refused `404`, with an operator-only log entry,
  and the carrier learns of no tenant.

The only cross-tenant read is one `SECURITY DEFINER` function returning
(tenant, trunk) for an (address, number) pair. This amends D-75 and D-76:
their addresses are recognised by the ingress, not per trunk.

**Context:** Tenants that buy from the same carrier receive its calls from
the same addresses, and with per-trunk rows the engine attributed them to
whichever row it found first, so one tenant's calls could reach another's
plan (INV-10). Asterisk 22's identify matches address, header or
Request-URI, but OR-ed: "this address **and** this number" cannot be
configured (verified on the rig, 2026-11-01). A spike proved that one
ingress takes a carrier's calls, that ARI reads the transport source
address, and that 500 ranges add no measurable time
(`pbx-carrier-ingress` task 1.1).

**Alternatives rejected:**
- Per-trunk rows with `match_request_uri`: the criteria are OR-ed.
- A carrier-specific header per tenant: only some carriers send one.
- Refusing a second trunk on a shared address: it blocks real
  multi-tenant setups, and the refusal reveals another tenant (INV-10).
- An SBC (Kamailio or OpenSIPS) in front now: a new moving part. The
  attribution rule is the same, and can move into one later.
- Making numbers unique across tenants at configuration time: it reveals
  another tenant's number. Ambiguity is refused at call time instead.

**Trade-off accepted:** a number configured in two tenants that share a
carrier rings in neither until the operator resolves it. Behind NAT, the
platform must see carriers' real addresses, as identify already requires.

**Related Decisions:** D-47, D-73, D-75, D-76
**Traceability:** BRD FBR-R1-04, BR-15; PRD INV-10, AC-01.1;
`openspec/changes/pbx-carrier-ingress` (design D1–D4); specs
`pbx-core/inbound-routing`, `pbx-core/trunk-routing`

---

**D-78 · Click-to-call rings the caller first (2026-11-02).**

**Decision:** A call placed through the public API rings the caller's
extension first. The destination is originated only when that extension
answers, and bridged when the destination answers. A placement that the
caller does not answer within `ATSAPBX_PLACEMENT_CALLER_TIMEOUT` (default
30 s) ends with `caller_no_answer`, releases the licence channel, and never
rings the destination. The caller leg's engine alerting window is set
longer than the placement timer (caller timeout + 5 s), so the platform's
timer owns the outcome and the recorded reason.

The console offers **Place a call** and **Hang up** on Call history to
roles holding `call.place`/`call.hangup` — tenant and platform
administrators in Phase A. An administrator chooses the extension to ring;
an extension the platform does not observe as registered cannot be chosen.

**Context:** `PlaceCall` existed but only the API used it, and it
originated both legs at once (call-placement G6), so the far end could
answer before the person who clicked had picked up their own phone. Every
comparable PBX rings the clicker first. The ordered mode is in
`telephony-core`, which keeps call control in the platform (D-47) and
per-leg participant tracking intact; the console is a thin client of the
same dialling surface.

**Alternatives rejected:**
- A Local channel or dialplan `Dial()` sequencing the legs in Asterisk:
  moves call control out of the platform and loses per-leg participants.
- Ringing both legs in parallel: the defect this closes; it also makes
  "answer your phone first" meaningless.
- Ringing the destination first: the far end would hear silence while the
  clicker's phone rings, and could answer before anyone is on the line.
- A separate click-to-call RPC: `PlaceCall` is already the public dialling
  surface; a second one would fork routing and permissions.

**Trade-off accepted:** the far end waits for the caller to answer. A
registered device nobody answers holds a licence channel until the timeout
— short, configurable, and released on every end.

**Related Decisions:** D-47, D-58, D-65, D-77
**Traceability:** BRD FBR-R1-01, §16; PRD EPIC-03; `docs/CONSOLE-DESIGN.md`
("Call history"); `openspec/changes/console-click-to-call` (design D1–D2);
spec `pbx-core/call-placement`

---

**D-79 · A call placed from the console is a live session with an always-visible hang-up (2026-11-02).**

**Decision:** Click-to-call is presented as a *session*, not a dialog and a
toast.
- A shell-level **call session bar** is visible on every signed-in route:
  *ringing your extension*, *calling the destination*, *connected with a
  running duration*, *ended with the reason*, or *failed*. The caller's
  extension must answer before the destination is dialled (D-78).
- **Cancel call** before the caller answers; **Hang up** after. Both are
  immediate, with no confirmation, and the bar is the primary control. The
  row action in Call history calls the same handler.
- The console polls `GetCall` every **1 s** while a call is in flight and
  the tab is visible, stops at `Terminated`, and refetches Call history on
  each transition. Push events are deferred until the browser softphone
  (#8) needs them; 1 s meets PRD §14's 2 s bound.
- `GetCall` gains `started_at`, `answered_at`, `ended_at` and
  `termination_reason` so the bar can explain an ended call without
  reading the history. This is additive; no new RPC.
- A global **New call** action (top bar and Call-history header) opens a
  dialer: a searchable extension picker with observed registration, a
  dial pad, recent numbers, and one primary Call action.
- **One active click-to-call session** in Phase A. A second placement is
  refused in the UI while one is live; multiple calls wait for the
  softphone and call waiting.
- The active call id is kept in `sessionStorage` (never a token or secret)
  so a reload can re-attach; the bar clears it when the call ends.
- **Phase A scope:** call **status and hang-up** are Phase A (they are
  needed for click-to-call). **Hold, mute, transfer, park and conference**
  remain Phase B. This narrows HLD-19 §2's earlier blanket exclusion of
  "live call controls".

**Context:** The first click-to-call shipped the API but not the session.
The dialog vanished, a six-second toast was the only feedback, Call
history never refreshed (so an ended call could still read `Presenting`),
and hang-up lived in a row menu. The owner's three test calls on
2026-11-02 all ended `caller_no_answer` after 30 s while the console never
said the caller's phone was still ringing or offered a cancel. 3CX and
VitalPBX both treat a call as a persistent panel with a live state and a
one-click hang-up; that is the expected VoIP interaction.

**Alternatives rejected:**
- Keep the dialog open until the call ends: blocks the console and cannot
  satisfy PRD AC-03.10 (a call survives navigation).
- A toast with an action: transient and not a reliable primary control.
- Server-sent events/WebSocket now: a second transport, auth and
  reconnect surface; polling at 1 s already meets the latency requirement.
  Revisit with the softphone.
- Poll `ListCalls` to find the call: wrong shape, heavier, needs filters;
  the call id from `PlaceCall` is the resource.
- A stack of simultaneous sessions: needs hold/switch semantics Phase A
  does not have.
- A confirmation before hang-up: every VoIP client hangs up immediately;
  a delayed hang-up is worse.
- Store the session only in memory: a reload would lose the only hang-up
  control; a call id is not a credential.

**Trade-off accepted:** one active click-to-call and 1 s polling while the
tab is visible. A registered device nobody answers holds a licence channel
until the placement timeout (D-78), which the bar now makes visible.

**Related Decisions:** D-36, D-43, D-46, D-65, D-78
**Traceability:** BRD FBR-R1-01, §16; PRD EPIC-03 (AC-03.9, AC-03.10, §14);
HLD-18 A5; HLD-19 §§2, 5–7; `docs/CONSOLE-DESIGN.md` ("Call history");
`openspec/changes/console-call-session` (design D1–D11)

---

**D-80 · Trunk health follows HLD T-6, and a failing carrier alerts the operator (2026-11-02).**

**Decision:** Trunk health is the HLD T-6 measurement window, implemented
as written:
- the carrier is checked every **10 s** (`ATSAPBX_TRUNK_PROBE_INTERVAL` may
  tune it; the default changes from 30 s);
- a trunk becomes **Degraded** after **3 consecutive failed checks**, or
  when its **call-setup failure rate exceeds 20 % over a rolling 60 s
  window with at least 5 attempts**;
- it returns to **Healthy** only after **5 continuous minutes of healthy
  checks**; a failed check or a call-setup failure resets the window;
- a host that does not resolve, or resolves only to addresses that cannot
  be a carrier, is **Unhealthy at once**; a slow answer is **Degraded at
  once**; a server error or no response is a failed check under the
  three-check rule.

Every observation is stored in `trunk_health_samples` (`PROBE` or `CALL`),
with `carrier_trunks.healthy_since` for the recovery window, so the
rolling window is exact across restarts. A call-driven degradation has
the new reason `CALL_SETUP_FAILURES`.

For **BR-08**, on the transition from Healthy/Unknown to Degraded or
Unhealthy the platform emails the tenant's active tenant administrators
and the installation addresses in `ATSAPBX_CARRIER_ALERT_EMAILS`. It sends
once per failure, no alert on recovery, asynchronously through the
existing mailer; a mail failure is logged and never affects health or a
call.

**Context:** D-74 checked every 30 s and let one observation decide, so a
single transient failure could remove a working carrier and a diagreement
with T-6 was recorded as a gap. The owner chose to implement T-6 exactly
rather than amend it. BR-08 was satisfied only by the console showing
health; an operator who was not watching was not told.

**Alternatives rejected:**
- Keep the 30 s single-observation health: reacts to one transient and
  disagrees with the HLD the partner reads.
- In-memory counters: a restart forgets the window and two instances
  disagree; the samples table is the honest record.
- A webhook (LLD-05, not built) or console-only banner for BR-08: the
  operator may not be watching, and a webhook does not exist in Phase A.
- Email only platform operators, or only tenant administrators: the tenant
  administrator can fix the carrier; the platform operator needs the
  installation view. Both are addressed.

**Trade-off accepted:** more OPTIONS traffic (one per trunk per 10 s) and a
five-minute recovery even once the carrier answers again. A Degraded trunk
is still selected after every healthy one. The alert is email-only in
Phase A; webhooks remain LLD-05.

**Related Decisions:** D-47, D-74, D-75, D-76, D-77
**Traceability:** BRD BR-08; PRD AC-02.2, AC-02.5, US-10.10; HLD T-6
(`docs/hld/11-decisions.md`); `openspec/changes/pbx-trunk-health-thresholds`
(design D1–D5); spec `pbx-core/trunk-routing`

---

**D-81 · Browser calling uses SIP.js over WebSocket, with a WEBRTC extension the administrator connects (2026-11-02).**

**Decision:** The console has a browser phone. It uses **SIP.js 0.21.2**
(MIT, allowed by D-35) behind a small `Softphone` interface. A WEBRTC
extension is projected with a WebRTC transport, DTLS media, ICE, AVPF and
RTCP multiplexing; a SIP extension is unchanged. The dev rig serves PJSIP
WebSocket at `ws://localhost:8088/ws` through Asterisk's HTTP server; a
production deployment terminates TLS at its reverse proxy and sets
`SIP_WEBRTC_URL` to `wss://…`, or uses the documented `transport-wss`
with mounted certificates. An extension's `from_domain` is projected from
the installation's domain, so a browser never sees the engine's container
hostname in a SIP URI.

Because Phase A has no user↔extension ownership (D-65), the administrator
chooses a **WEBRTC extension** and enters its one-time SIP password. The
password lives in the form and then in SIP.js for that page only — never
in storage, a URL, a log, or a toast. The browser phone offers
connect/disconnect, dial, incoming answer/reject, mute and hang up. It is
the same extension call path as a desk phone, so routing, call history and
the API call session see it unchanged. Hold, transfer, park and conference
are Phase B.

**Context:** FBR-R1-01/EPIC-03 require browser calling. The engine
projection already knew `WEBRTC` as a device type but `core/conf` had no
WebSocket transport and `ps_endpoints` lacked the browser-media columns;
the projector's own comment warned that a WEBRTC extension pointed at a
transport that did not exist. The console had no SIP stack.

**Alternatives rejected:**
- JsSIP: also MIT, but SIP.js's TypeScript API and browser media handling
  fit the console better.
- A hand-written SIP stack: unsafe and out of scope.
- A committed self-signed certificate: fails in a real browser and is a
  bad example. Dev uses WS on localhost; production requires WSS.
- Opus-only media: the engine image has no `codec_opus`; browsers support
  PCMU/PCMA, so WEBRTC endpoints negotiate ulaw/alaw. A deployment that
  installs codec_opus may add it.
- User↔extension ownership now: it is Phase B (D-65); the administrator
  chooses the extension until then.
- TURN in this change: Phase A is host candidates only. A symmetric-NAT
  browser needs a relay; production must add TURN, recorded as a gap.

**Trade-off accepted:** a password prompt per browser session (the secret
is not recoverable), no TURN, and no hold/transfer in Phase A.

**Related Decisions:** D-35, D-36, D-43, D-65, D-68, D-79
**Traceability:** BRD FBR-R1-01, §16; PRD EPIC-03, AC-03.1; HLD-12, HLD-19;
`openspec/changes/console-browser-phone` (design D1–D8); specs
`pbx-core/endpoint-projection`, `pbx-core/extension-management`

---

**D-82 · Toll fraud is confined by a per-extension outbound class, with
NATIONAL as the default and "+" as the international signal
(2026-11-03).**

**Decision:** Every extension holds one of INTERNAL, NATIONAL or
INTERNATIONAL. Placement refuses a trunk-bound destination the class
does not cover before reserving a channel or touching the engine.
- A new extension, and every existing extension at migration, is
  NATIONAL.
- A leading `+` classifies a dialled destination INTERNATIONAL;
  otherwise it is NATIONAL. Internal destinations are always allowed.
- Emergency is exempt from the class rule (AC-08.3); the dial plan has
  already established emergency provenance.
- The console shows the class and lets an administrator choose it; the
  change is audited like any other extension edit.
- The engine does not enforce the class. Placement is the only path to a
  trunk, so a second enforcement point would only create drift.

**Context:** LLD-03 §10.2 calls toll fraud a configuration control, not
a detection one. A compromised extension dialling premium international
numbers is the classic PBX loss; the safe default must be the narrowest
one that still lets a normal phone work.

**Alternatives:**
- *A country table to decide national.* Deferred: it needs a trusted
  home-country source per tenant, and the dialled form already gives a
  deterministic signal.
- *Enforce in Asterisk.* Rejected: it duplicates the rule in engine
  vocabulary and creates a second place to get it wrong.
- *Default INTERNATIONAL to avoid support calls.* Rejected: it removes
  the control exactly when it matters.

**Consequences:** An extension must be widened deliberately before it
can dial international form. Anomaly detection (AC-08.2) and spend caps
remain `compliance` work; this decision does not claim them.

**Traceability:** LLD-03 §10.2; change `pbx-outbound-classes`

---

**D-83 · "Sign in with Google" ships as generic OIDC with an
installation-wide client, one-time state, PKCE and explicit linking
(2026-11-04).**

**Decision:** Implement D-67 with `coreos/go-oidc/v3` and
`golang.org/x/oauth2` (the dependencies D-67 named), one installation-
wide Google client configured by `GOOGLE_OIDC_CLIENT_ID`,
`GOOGLE_OIDC_CLIENT_SECRET`, `GOOGLE_OIDC_REDIRECT_URL` and
`GOOGLE_OIDC_ISSUER`.
- **The client secret lives in the deployment's encrypted secret store**,
  not in a database column and never in git or a log. It is installation
  configuration, not tenant data.
- Each authorization request carries a 256-bit state, a PKCE verifier and
  a nonce. Only the state digest is indexed; state is single-use and
  expires in ten minutes. The ID token is verified for signature,
  issuer, audience, expiry, nonce and verified email.
- Links are stored in `federated_identities` by `(issuer, subject)` and
  found only that way. Sign-in never creates a person. *(The separate
  sign-up path of D-111 may; sign-in still never does.)*
- An invitation links only when Google's verified email equals the
  invited email, and the invitation is not consumed on a mismatch. A
  signed-in person links from the account screen after re-entering the
  current password.
- Consumer mailbox domains remain unclaimable.
- Discovery failure at startup disables Google with a logged error; it
  never takes password sign-in down.

**Context:** D-67 chose Google and named the protocol libraries. The
implementation must be testable without Google credentials, and must not
turn a normal sign-in into an account-existence oracle.

**Alternatives:**
- *Store the client secret in Postgres.* Rejected: it is one
  installation-wide deployment secret, already handled by the secret
  store; a database copy adds another place to leak it.
- *Verify only the ID token signature.* Rejected: nonce and PKCE bind
  the response to this browser's request.
- *Consume the invitation before comparing email.* Rejected: one wrong
  Google account would burn the invite.

**Consequences:** Live Google cannot be exercised in CI; the adapter is
proven against a local OIDC issuer and a real Google smoke test stays on
the release checklist. A password-less Google user's recovery is the
administrator reset, and an owner who leaves must be removed by the
administrator (D-67).

**Related Decisions:** D-61, D-62, D-63, D-66, D-67, D-68
**Traceability:** LLD-02 §4, §8, §9; change `identity-oidc-google`

---

**D-84 · Browser media uses installation-configured STUN/TURN, exposed
only to signed-in tenants (2026-11-04).**

**Decision:** Add STUN/TURN configuration (`TURN_URLS`,
`TURN_USERNAME`, `TURN_CREDENTIAL`) and return it from
`GetSipRegistrar` with the signalling URL. The browser phone passes the
servers to SIP.js's `RTCPeerConnection`; no public STUN server is
invented.
- The credential is installation-wide, stored in the deployment secret
  store, and readable by signed-in tenant users because a browser cannot
  allocate a relay without it. Rotating it is a deployment change.
- Empty URLs keep host candidates and change nothing.
- The dev compose runs coturn with host networking; production runs a
  public TURN service (TLS where required) and the console is given its
  URLs.

**Context:** D-81 shipped host ICE only and recorded symmetric NAT as a
High production gap. TURN is the standard remedy and is not a platform
protocol dependency.

**Alternatives:**
- *Bundle coturn into the app image.* Rejected: the app is stateless;
  media relaying is a separate, independently scalable service.
- *Issue short-lived TURN credentials.* Deferred: static credentials are
  enough for Phase A; the API shape allows a future credential service.
- *Use a public STUN server.* Rejected: a default installation must not
  depend on a third party and must not imply TURN where there is none.

**Consequences:** A tenant can read the installation's TURN credential;
it is not a tenant or platform secret. A production deployment without
TURN still fails behind symmetric NAT, and the UAT/release checklist
covers it.

**Traceability:** HLD 06 §2; LLD-03 §7.1; change `pbx-turn-media`

---

**D-85 · Outbound fraud is guarded by a per-tenant policy: rated spend
caps, blocked prefixes, and anomaly suspension with explicit resume
(2026-11-04).**

**Decision:** A tenant outbound policy (`tenant_outbound_policies`) holds
daily and monthly spend caps, blocked destination prefixes, an anomaly
threshold and window, and business hours (UTC). Every trunk-bound,
non-emergency attempt is checked under a per-tenant lock; an attempt over
the anomaly threshold outside business hours suspends outbound and alerts
the administrators. Answered calls are rated from
`carrier_routes.cost_per_minute` and their answered duration into a daily
ledger; reaching a cap blocks the next call and alerts at most hourly.
- New calls are refused; calls in progress are never cut off (AC-08.1).
- Emergency calls bypass every guard (AC-08.3).
- Suspension is state with a reason and timestamp; an administrator
  resumes explicitly, the one-click reactivation HLD 05 §4.2 asks for.
- Defaults: no cap, no blocked prefix, anomaly at 20 international calls
  in 10 minutes outside 08:00–18:00 UTC.

**Context:** D-82 confines one extension; AC-08.1/08.2 need a tenant
control and a detection rule before a pilot. A full `compliance` context
(DNC, calling hours, dialer abandonment) is LLD-04 work and not needed
for manual Phase A calls.

**Alternatives:**
- *Prepay/balance rating.* Rejected for Phase A: there is no billing
  currency or rated CDR yet; route cost and answered duration are the
  facts the platform actually has.
- *A timer that auto-resumes.* Rejected: HLD 05 requires an operator to
  review the destination analysis before reactivation.
- *Detect with call history only.* Rejected: concurrent attempts would
  all read an under-threshold count; the attempt log is locked and
  transactional.

**Consequences:** Caps are enforced on the next call after usage is
recorded, not mid-call. The anomaly rule is deliberately blunt (volume,
international form, outside hours) and a false positive needs a manual
resume. Company SSO, MFA and the compliance dialer remain separate.

**Traceability:** HLD 05 §4.2, LLD-03 §10.2; change `pbx-fraud-guard`

---

**D-86 · The Asterisk runtime is a minimal multi-stage image; the image
gate fails on fixable HIGH/CRITICAL and ignores unfixed base-OS CVEs,
with the full report retained (2026-11-04).**

**Decision:** Build Asterisk in a builder stage and copy only the
installed tree and the shared libraries its binary and modules link into
a clean `debian:bookworm-slim` runtime. The compiler, Python and the
`-dev` packages no longer ship, and the image is ~0.8 GB instead of
~3.3 GB.
- Trivy fails a production image on **fixable** HIGH/CRITICAL
  vulnerabilities. The API image is scanned strictly. The Asterisk
  runtime is scanned with `--ignore-unfixed`, because its remaining
  findings are Debian base-OS CVEs with no fixed version; the unfiltered
  SARIF report is written to `quality-reports/trivy-core.sarif` for
  review and the SBOM remains attached.
- `TRIVY_JAVA_DB_REPOSITORY` prefers GHCR; a cached Java DB is used when
  an update is unreachable, so the scan does not depend on a mirror that
  can 404.

**Context:** The previous single-stage image shipped its whole build
toolchain, and its scan could not pass: 20 fixable HIGH Python 3.11
findings plus unfixed base CVEs. The discrepancy was recorded as the
last open item in `quality-and-supply-chain-gates`.

**Alternatives:**
- *Ignore every unfixed finding on both images.* Rejected: the API image
  is clean and should stay strict.
- *Use a non-Debian runtime.* Rejected for now: the Asterisk build and
  its modules expect the Debian glibc and library layout; a distroless
  runtime would need a full module audit.
- *Keep the single stage and purge packages.* Rejected: `install_prereq`
  and `make install` leave too many paths to prove; a fresh runtime
  stage is the smaller, inspectable artifact.

**Consequences:** Fixable CVEs still fail CI. Unfixed base CVEs are
visible in the retained report but do not block a release; re-check them
on each Debian base bump. The runtime image must be rebuilt when a
module gains a new shared library (the gather step is automatic).

**Traceability:** `quality-and-supply-chain-gates` task 5.3; LLD-01 §9;
change `quality-and-supply-chain-gates`

---

**D-87 · Phase B opens with extension ownership; per-person call
attribution follows with reporting (2026-11-04).**

**Decision:** Ship `pbx-extension-ownership` first: the audited
`ExtensionAssignment` link, "assigned to" in the console, and the API to
assign/unassign. The call-participant attribution (`extension_id` and
`principal_id` on `call_participants`) and person-scoped history land
with LLD-09 `reporting`, where the immutable CDR and the per-second
usage ledger already read those columns.
- An extension has 0..1 owner; a membership may own several.
- Assignment is a tenant-scoped pbx-core aggregate keyed by principal;
  identity is untouched and its store is read only for the member's
  display name/email.
- Deleting an extension removes its assignment (FK cascade); assigning a
  disabled membership is refused.
- An unassigned line keeps working exactly as in Phase A.

**Context:** D-65 put both ownership and participant attribution in one
change. Ownership is small, unblocks voicemail/IVR/queues, and can ship
without touching telephony; participant attribution needs the telephony
participant columns and belongs with the reporting slice that consumes
them. Splitting avoids a large cross-context change for no Phase B
blocker.

**Alternatives:**
- *One large assignment change including telephony participant columns.*
  Deferred: it would touch every call path and its tests without a
  Phase B consumer yet.
- *Keep ownership in identity.* Rejected by D-65: identity does not know
  extensions exist.

**Consequences:** "Assigned to" is available now. "My calls" and
person-scoped history wait for LLD-09. The D-65 invariant remains: the
link lives in pbx-core and is keyed by the membership.

**Traceability:** D-65; LLD-03 §3.1/§12; change `pbx-extension-ownership`

---

**D-88 · Reporting ships as a read-only service over terminated calls,
with participant attribution and audited CSV export (2026-11-04).**

**Decision:** Add `ReportingService` (LLD-09's first slice):
- It reads **terminated calls only**, so every record is final; the
  caller, participants, duration, outcome and per-participant usage
  seconds come from `calls`, `call_participants` and `usage_seconds`.
- `call_participants.extension_id`/`principal_id` are filled at call
  creation from the extension's owner at that moment. A carrier caller
  and an external destination have no attribution; a desk phone and an
  internal destination do.
- An agent (a membership without an administrator or supervisor role)
  sees only records where they are a participant; administrators and
  supervisors see the tenant. The filter cannot widen an agent's scope.
- CSV export is bounded, same filters, and writes one audit entry naming
  the person and the range (AC-07.5). Nothing is mutated.
- Quality scores, retention and recording links remain the rest of
  LLD-09 / recording governance; this change does not fake them.

**Context:** The existing call history is operational state; reporting
needs final CDRs, attribution and an export that compliance can use. The
data already exists (D-65/D-87); this is the read model and its audit.

**Alternatives:**
- *Export from the calls table directly in the console.* Rejected: role
  scoping and the export audit belong on the server.
- *Include in-flight calls.* Rejected: a record that changes after it is
  read is not a CDR.
- *Build the full quality/retention slice now.* Deferred: those need
  recording storage and RTCP-XR data that do not exist yet.

**Consequences:** Reports show terminated calls only. Per-person history
and agent scoping are now available; recording/quality and immutable
retention remain in the reporting/recording roadmap.

**Traceability:** HLD 04 §5; PRD EPIC-07/AC-07.5; LLD-09; changes
`pbx-reporting`, `pbx-extension-ownership` (D-87)

---

**D-89 · IVR ships in two slices: time-based flow routing first, the
DTMF menu next (2026-11-04).**

**Decision:** `pbx-ivr-routing` ships the routing half of an
auto-attendant: a DID-owned flow with immutable revisions, an open and a
closed destination, UTC business hours and a holiday calendar. Publish
and rollback move the active pointer. The DTMF menu/prompt execution is
`pbx-ivr-menu`, built on ARI answer/play/DTMF.
- The prompt field is reserved and stored but not played in this slice.
- A DID cannot be both a flow and a direct inbound number.
- Closed with no destination refuses rather than leaving the caller in
  silence.
- Revisions are immutable; only the active pointer changes.

**Context:** D-65/LLD-03 put flow execution with a menu in one change.
The routing model is independently useful (after-hours routing), small
enough to prove end-to-end, and does not need ARI event-state changes. A
menu needs playback/DTMF state and is a separate risk surface.

**Alternatives:**
- *One change with the menu.* Deferred: it would mix routing with ARI
  media state and delay after-hours routing for every tenant.
- *Use the dialplan for IVR.* Rejected: the platform controls calls over
  ARI, and generated dialplan would split call control across two planes.

**Consequences:** Customers can route by hours/holiday today. A caller
hears no prompt yet; the menu follows. Prompt storage is forward-
compatible.

**Traceability:** PRD US-03, D-65; LLD-03 §12; change `pbx-ivr-routing`

---

**D-90 · The IVR menu executes over ARI with a prompt, one DTMF digit
and explicit no-input/invalid fallbacks (2026-11-05).**

**Decision:** Extend the D-89 flow revision with a prompt, up to ten
digit branches (0–9), a timeout and no-input/invalid destinations.
Telephony answers the caller, starts an ARI `Playback`, stores the
playback id and a timer, and routes on `ChannelDtmfReceived`. It stops the
prompt and timer on a digit. No dialplan is generated.
- The prompt is a built-in `sound:` reference in this slice; uploaded
  prompts wait for the media/object-store decision.
- A closed/holiday flow never enters the menu.
- Missing destinations are refused at publish; a playback failure ends
  the call with `ivr_prompt_failed` rather than routing blindly.
- The chosen destination is attributed exactly like a direct route.
- A live call keeps the revision it entered; publish/rollback does not
  affect it.

**Context:** 3CX documents a 10-option IVR with prompt upload, office-hour
inheritance and no/invalid fallbacks; Vodia and FusionPBX document
auto-attendants and DTMF menus. ARI is the platform's existing call-control
surface (LLD-01/D-47), so this is a telephony state machine, not generated
dialplan.

**Alternatives:**
- *Generate dialplan for the menu.* Rejected: two call-control planes and
  reload semantics (D-47).
- *Play a prompt and route after a fixed delay.* Rejected: no caller
  choice and no invalid handling.
- *Ship prompt upload now.* Deferred: it needs the recording storage
  decision; built-in sound proves the menu loop first.

**Consequences:** A caller hears a built-in prompt and can press a digit;
uploaded greetings and recording-linked prompts follow with LLD-09.
Live DTMF is a handset UAT until the rig can drive RTP DTMF.

**Traceability:** PRD US-03.7/03.8, AC-03.6–03.8; LLD-03 §3.2; change
`pbx-ivr-menu`

---

**D-91 · The IVR keeps its versioning and ARI execution, and is
refactored to typed destinations, a small node graph and tenant
schedules before queues (architecture review, 2026-11-07).**

**Context:** An architecture review of `develop` compared what D-89 and
D-90 shipped against D-22 ("IVR and call flows are data the domain
interprets … a node graph"), BRD FBR-R1-06 (multi-level menus, business
hours, holidays, department routing, versioning and rollback, AI
generation of a starting flow) and current vendor practice: 3CX
(10 options, no-input/invalid fallbacks, office/out-of-office/holiday
destinations, department time zones, manual open/close override),
VitalPBX and FreePBX (time groups with several ranges per weekday, time
conditions with temporary/permanent overrides, IVR options to any
destination), FusionPBX (IVR menus, time conditions, call flows), and
Amazon Connect (publishing creates immutable, monotonically increasing
flow versions). Sources are listed in `docs/lld/PRIOR-ART.md`.

**Kept: these match the industry and are the right base.**
- Immutable numbered revisions, an active pointer, publish and rollback,
  both audited (as Amazon Connect versions).
- A live call keeps the revision it entered.
- Execution over ARI (answer, `Playback`, `ChannelDtmfReceived`), with no
  generated dialplan (D-47).
- Up to ten digit options with separate no-input and invalid fallbacks
  (as 3CX).
- A tenant holiday calendar; a closed flow with no destination refuses
  instead of leaving the caller in silence; publish validation refuses a
  missing destination or a prompt-less menu.

**Flagged for refactor: below the industry standard.**
1. **Destinations are extensions only.** Every vendor routes an IVR
   option to an extension, ring group, queue, another IVR, voicemail, an
   announcement, an external number or hang-up. The revision gains a
   typed `Destination {kind, ref}`; kinds that do not exist yet (queue,
   ring group, voicemail) are refused at publish until their context
   ships, so `pbx-queues` adds a kind, not a migration. An external
   number obeys the outbound class and fraud guard (D-82, D-85).
2. **One fixed-shape revision, so one menu level.** This contradicts D-22
   and FBR-R1-06. A revision becomes a small typed graph stored as JSONB:
   `schedule` (time condition), `menu`, `play`, `goto` (a destination)
   and `hangup` nodes. The interpreter stays a pure function from (node,
   event) to (next node, commands). Publish refuses dead ends,
   unreachable nodes and menu nesting deeper than five. This graph is
   also the format the visual builder and AI flow generation (FBR-R1-06)
   write.
3. **Business hours are one UTC window applied to every day.** Weekends
   therefore read as open, and a tenant outside UTC must convert by hand.
   A named schedule replaces it: an IANA time zone (the tenant default,
   overridable per schedule), several ranges per weekday, and holidays
   evaluated in that zone. A manual override (open or closed until the
   next transition, or until cleared) matches 3CX and VitalPBX.
4. **Menu behaviour gaps.** Add a bounded re-prompt (default 2) before the
   no-input/invalid fallback, which LLD-03 §3.2 already specifies; direct
   dial of an extension number from a menu (3CX's direct-dial toggle);
   and `*`/`#` keys.
5. **Referential integrity.** Revisions hold extension ids without a
   foreign key, and deleting an extension does not check the active
   revisions that name it. Deletion must refuse, or name the flows it
   breaks, before the extension goes.

**Migration:** revisions are immutable, so v1 rows are never rewritten.
The column set becomes `schema_version` plus `graph JSONB`; a v1 row is
converted on read into the equivalent graph (schedule → menu →
destinations); new publishes write v2 only; rollback to a v1 revision
keeps working.

**Alternatives:**
- *Keep the flat config and add a column per feature.* Rejected: each
  new destination is a migration, there is never a second menu level, and
  it contradicts D-22.
- *A FreePBX-style table per module (IVR, time condition, announcement)
  linked by goto strings.* Rejected: the console's visual builder and the
  API would have to reassemble a graph that the store never held.
- *A general workflow engine (BPMN, Twilio-Studio-sized widget set).*
  Rejected: five node kinds cover the R1.0 requirement; more can be added
  as kinds.

**Consequences:** `pbx-ivr-flow-graph` is next, before `pbx-queues`.
D-89 and D-90 remain the record of what shipped; their "UTC business
window" and "extension destination" are superseded by this entry.

**Related Decisions:** D-22, D-47, D-82, D-85, D-89, D-90
**Traceability:** BRD FBR-R1-06; PRD US-03.6–03.8, AC-03.6–03.8; LLD-03
§3.2; `openspec/changes/pbx-ivr-flow-graph`

---

**D-92 · Reporting's direct read of telephony tables is a recorded,
temporary deviation; an event-fed, append-only CDR replaces it before the
R1.0 gate (architecture review, 2026-11-07).**

**Context:** D-88 built `ReportingService` as a read model over
terminated calls. Its store reads `calls`, `call_participants` and
`usage_seconds`, which are owned by `telephony-core`. HLD 04 (dependency
table) says `reporting` depends only on telephony events (NATS), and
D-20/D-31 forbid one context reading another's tables. BR-07 and
FBR-R1-10 also require records that are immutable, append-only and
tamper-evident. A view over operational rows is none of those. D-88 did
not record the deviation.

**Decision:**
- **Kept, because it is right:** terminated calls only, participant
  attribution at call creation, agent-scoped reads that a filter cannot
  widen, a bounded and audited CSV export, and a Reports page separate
  from the operational Call history.
- **Accepted temporarily:** the read of telephony's tables, read-only,
  until `reporting-cdr-ledger`.
- **Flagged for refactor:** `reporting-cdr-ledger` makes reporting
  consume the call-terminated event (through the outbox, D-57), write its
  own `cdr_records` with INSERT-only grants and a per-tenant hash chain,
  and make corrections separate adjustment rows. An `archtest` rule then
  forbids `reporting` from naming telephony tables.

**Alternatives:**
- *Leave it and amend the HLD.* Rejected: it gives up BR-07, the
  commercial promise partners bill from.
- *Refactor now.* Deferred: IVR (D-91) blocks queues; the ledger blocks
  only the R1.0 gate.

**Related Decisions:** D-20, D-24, D-31, D-57, D-88
**Traceability:** BRD BR-07, FBR-R1-10; HLD 04 §5; LLD-09

---

**D-93 · Shift-left testing with QA, implementer, reviewer and
docs subagents; one task is one commit (2026-11-07).**

**Context:** From 2026-11-02 to 2026-11-05, eleven changes landed as
single squashed commits. Each change ended in one "unit, integration,
e2e, race, console-check and UAT; docs" task, so every slow tier ran once
at the end. Defects found there were found late, the UI was reviewed by
nobody, and two main specs were left unparseable. The owner asked for
industry shift-left practice with QA agents and proper subagents.

**Decision:**
- **The cadence is `docs/TESTING.md` §8:**
  - a test plan at propose (`coverage.md` before code);
  - failing tests at task start;
  - fast tiers and a read-only review at every task commit;
  - integration, e2e and browser specs at the end of each vertical
    slice;
  - full e2e, console-check, UAT, quality, docs and spec validation at
    change end.
- **Four project subagents** in `.claude/agents/`: `qa-engineer`,
  `implementer`, `code-reviewer` and `docs-steward`, with the roles in
  `docs/WORKFLOW.md` §5. The main session orchestrates and alone commits,
  pushes, ticks tasks, asks the owner and records decisions.
- **Tasks are vertical slices sized for one commit**, with their tests;
  a trailing "tests" task is not allowed.

**Alternatives:**
- *Keep tiers at change end.* Rejected: it is how late defects and drift
  happened.
- *Run every tier on every commit.* Rejected: e2e and UAT need the rig
  and the owner's phones; per-slice is the cheapest point where a
  scenario is complete end to end.
- *One general agent doing everything.* Rejected: test authorship
  separated from implementation is what makes the tests independent
  evidence.

**Consequences:** More commits, and a review per commit. Subagent runs
cost context, so independent read-only work runs in parallel and
mechanical tasks may still go to a cheaper model under the same gates.

**Related Decisions:** D-28, D-29, D-71
**Traceability:** HANDOFF §3; WORKFLOW §2, §5; TESTING §8

---

**D-94 · A product-owner agent accepts changes against the BRD/PRD,
and a call-flow catalogue is the single inventory of flows (2026-11-07).**

**Context:** D-93 added QA, implementer, reviewer and docs subagents.
Tests prove that code meets its spec; nothing checked that the spec meets
the PRD, or that UAT judged the product the way its users would. The
review also found that the only end-to-end flow design is Phase A
administration (HLD-18). Many industry-standard PBX, contact-centre and
outbound flows are only mentioned, or are absent: attended transfer,
pickup, ring groups, forwarding, follow-me, DND, queue callback, blended
agents, caller-ID presentation, and the abandonment message and minimum
ring time required by FCC 47 CFR 64.1200(a)(6)–(7).

**Decision:**
- **A `product-owner` subagent** (`.claude/agents/product-owner.md`):
  - at propose, it maps scenarios to PRD stories, ACs and invariants
    and writes `acceptance.md`;
  - at change end, after QA is green, it writes and walks the UAT
    procedure as the PRD persona and gives a verdict per AC;
  - `REJECT` blocks the archive;
  - steps that need real handsets are `OWNER STEP`s for the main session
    to arrange with the owner.
- **`docs/hld/20-call-flow-catalogue.md`** lists every flow with its
  audience, release, design location and status. A flow marked
  *Missing* or *Mentioned* gets an LLD section before it is proposed.
  The catalogue's §10 is the design backlog.

**Alternatives:**
- *The QA agent also judges acceptance.* Rejected: the person who wrote
  the tests then decides whether the tests were the right ones.
- *Flows stay spread across the PRD, HLD and LLDs.* Rejected: that is how
  attended transfer and abandonment handling went undesigned.

**Related Decisions:** D-27, D-45, D-91, D-93
**Traceability:** PRD §3, §12, §13; BRD §7–§9; HLD-20; WORKFLOW §5;
TESTING §8

---

**D-95 · The owner's ten-flow research is adopted in substance and
adapted to the monolith, without Redis or an edge proxy (2026-11-07).**

**Context:** The owner supplied research describing ten enterprise flows
in the style of VICIdial, 3CX, VitalPBX, Amazon Connect and Cisco:
- predictive and AI-assisted outbound;
- inbound smart routing with a co-pilot;
- the IVR state machine;
- transfers;
- supervisor monitoring;
- parking;
- skill-based ACD with a hopper;
- WebRTC provisioning;
- omnichannel blending with compliance recording;
- plug-and-play CRM/AI integration.

It proposed microservices, Redis, OpenSIPS and RTPEngine.

**Decision:** HLD-21 holds the adapted flows; its §0 is the item-by-item
verdict.
- **Adopted:**
  - bounded contexts with an integration ACL and plugin ports;
  - snoop-based monitoring;
  - attended transfer through holding and consult bridges;
  - skill-based ACD with wrap-up;
  - a dialler hopper;
  - event-driven screen-pop.
- **Adapted:**
  - state in Postgres with advisory-lock single ownership, not Redis
    (D-56);
  - blind transfer by originate-and-swap, not ARI `redirect`;
  - parking slots per tenant, with a timeout;
  - AI on `externalMedia` fed from snoop copies (D-23);
  - AMD with a baseline that needs no AI;
  - recording into the tenant's object store;
  - compliance re-checked at the moment of dial.
- **Rejected or deferred:**
  - microservices (D-20);
  - an edge proxy or SBC now (D-77);
  - omnichannel, which stays beyond R3 per PRD §5 unless the owner
    decides otherwise.
- **New design rules:**
  - the abandonment rules are jurisdiction-profile parameters (FCC
    64.1200(a)(6)–(7) values for US tenants), and they apply to power
    dialling in R1.0;
  - power and predictive agents use a nailed-up leg, so the 2-second
    connect can be met.

**Alternatives:**
- *Adopt the research as written.* Rejected: it contradicts D-20, D-23,
  D-56 and D-77, and omits tenancy for parking slots and compliance at
  dial time.
- *Ignore it.* Rejected: it correctly names several flows the design had
  not covered.

**Related Decisions:** D-20, D-23, D-56, D-77, D-91, D-94
**Traceability:** HLD-20, HLD-21; LLD-01 §11, LLD-03 §3.3.1, LLD-04 §7,
LLD-06 §5, LLD-09, LLD-10 §4.1

---

**D-96 · The AI voice agent is a call destination on the live leg;
every other AI stays on copied audio (2026-11-07).**

**Context:** D-23 says AI subscribes to copied audio and is never in the
call path. The BRD's AI voice agent / virtual receptionist (§12.4.2)
must speak to the caller, so it cannot work on a copy.

**Decision:**
- The voice agent is a D-91 destination kind, `ai_agent`, that holds the
  live leg through `externalMedia`. It always has a configured fallback
  destination.
- A provider error, a missed latency deadline or the caller pressing 0
  moves the call to the fallback at once.
- It is never reachable on the emergency path (BR-09), it counts as an AI
  channel for licensing, and it is optional per tenant like all AI.
- Transcription, assist, quality scoring, AMD classification and every
  other AI feature remain on snoop copies under D-23.

**Consequence:** D-23's guarantee becomes "an AI failure can degrade a
feature, never a call". For the voice agent, the degraded feature is the
self-service step, and the caller still reaches a destination.

**Alternatives:**
- *No voice agent.* Rejected: it is a BRD add-on.
- *A voice agent on a copy with TTS injected.* Rejected: it reimplements
  bridging badly and still affects what the caller hears.

**Related Decisions:** D-05, D-06, D-23, D-91, D-95
**Traceability:** BRD §12.4.2, BR-09; PRD EPIC-04; HLD-21 §6; LLD-10 §4.1

---

**D-97 · R1.0 scope gains standard call features, live supervision
and jurisdiction abandonment rules; the voice agent is R2; omnichannel
stays beyond R3 (owner, 2026-11-07).**

**Context:** The flow catalogue (HLD-20) and the research assessment
(D-95) found standard flows with no PRD story, and found that supervisor
monitoring sat in R2 although power dialling is R1.0 (D-45). The BRD had
also never been updated for D-45. The owner chose the recommended option
on four questions.

**Decision:**
- **Added to R1.0 (BRD FBR-R1-01, PRD US/AC-03.13–03.17):**
  - call pickup;
  - ring groups;
  - forwarding, follow-me and DND;
  - caller-ID presentation of owned numbers (BR-06);
  - queue callback.
- **Jurisdiction abandonment rules for power dialling in R1.0** (BRD
  FBR-R1-19, PRD US-15.6/AC-15.6). The US defaults are 2 s connect,
  15 s / 4-ring minimum, and 3 % per campaign per 30 days.
- **Live listen, whisper and barge move to R1.0** (BRD FBR-R1-18; PRD
  EPIC-16, US-16.2–16.4, AC-16.1–16.2). Wallboards and drag-to-transfer
  stay R2.
- **The AI voice agent is an R2 consumption add-on** (BRD §12.4.2; PRD
  US-04.8–04.9, AC-04.9–04.10), after the R1.0 AI media path is proven.
- **Omnichannel messaging stays beyond R3** (PRD §5.3 unchanged).
- **BRD v1.1** reflects D-45 (preview and power dialling and compliance
  in R1.0); **PRD v1.2** corrects its traceability table.

**Consequences:** R1.0 grows by the call-feature set, supervision
monitoring and the abandonment profile. Each needs its LLD refinement
(HLD-21, LLD-01 §11, LLD-03 §3.3.1, LLD-04 §7) and OpenSpec changes. The
release order in HANDOFF follows from it.

**Related Decisions:** D-27, D-45, D-91, D-94, D-95, D-96
**Traceability:** BRD v1.1 §7, §8, §12.4.2; PRD v1.2 §5, EPIC-03, 04, 14,
15, 16, §18; HLD-20, HLD-21

---

**D-98 · A flow is ready for coding only when its LLD meets the
twelve-item Flow Definition of Ready (2026-11-07).**

**Context:** HLD-21 gives sequence-level flows, and several LLD
refinements are outlines. A sequence diagram is not enough for a coding
agent, which otherwise invents states, schemas, errors and timeouts, as
the 2026-11-02..05 batch did.

**Decision:** `docs/lld/README.md` defines twelve required items:
1. trigger and actors;
2. preconditions;
3. the ARI-level sequence;
4. state machines;
5. data model;
6. ports;
7. the API contract with error codes;
8. configuration and timeouts;
9. failure and recovery;
10. invariants and events;
11. tiered test scenarios;
12. industry parity.

No OpenSpec change is proposed for a flow until its LLD section passes
all twelve. The `product-owner` checks items 1, 11 and 12; the
`code-reviewer` checks the code against all twelve.

**Alternatives:** *Let the OpenSpec design.md carry the detail.*
Rejected: design.md is per change and is archived. A flow's states,
schema and parity belong in the context's LLD, where the next change
finds them.

**Related Decisions:** D-29, D-93, D-94, D-95
**Traceability:** LLD README; HLD-20, HLD-21

---

**D-99 · On transfer the transferred party keeps its Participant; each
handling party is its own Participant; the call's main bridge is never
replaced (2026-11-07).**

**Context:** HLD-03 §3 illustrated D-17 with Agent A's Participant
becoming Agent B after an attended transfer. That conflicts with D-87/D-88:
a Participant is attributed to an extension owner when it is created, so
reusing it would credit Agent B's minutes to Agent A. The call-control LLD
(LLD-01 §11–§14) needed a single rule.

**Decision:**
- **The transferred party** (usually the caller) keeps its Participant;
  its duration and channel history continue unbroken. This is D-17's
  guarantee.
- **The transferor** becomes `Disconnected` with reason `transferred`.
  **The new party** is a new Participant with its own attribution.
- "Consulting" is the state of a transfer operation (`call_operations`),
  not of a person.
- **The call's main bridge is never replaced.** Hold uses music on hold
  on the channel; attended transfer moves the new party into the main
  bridge. Recording therefore continues through hold, transfer, park and
  pickup.
- **Canonical Participant states:** Invited, Ringing, Connected, OnHold,
  Parked, Transferring, Disconnected. "Alerting" and "Left" were
  document-only names and are retired.

**Alternatives:** *Reuse the transferor's Participant for the new party*
(the old HLD-03 example). Rejected: it misattributes per-agent minutes
and contradicts D-88.

**Related Decisions:** D-17, D-18, D-32, D-87, D-88
**Traceability:** HLD-03 §3, HLD-16 §4, HLD-21 §1; LLD-01 §11–§14; PRD T-5

---

**D-100 · Migration numbers in an LLD are provisional; an OpenSpec
change takes the next free number when it is proposed (2026-11-09).**

**Context:** The D-98 LLD pass gave each writer a reserved range
(0030–0074). Re-verification found that the planned delivery order
crosses those ranges. golang-migrate's `Up` (`api/internal/postgres`)
never applies a version lower than the current one, so a change that
ships a lower number after a higher one would be silently skipped.

**Decision:**
- Migration numbers written in an LLD are **provisional labels** that
  show grouping and dependency only.
- When an OpenSpec change is proposed, its migrations take the next free
  numbers in `api/migrations`, in the order its tasks apply them. The
  LLD is updated in the same change.
- Two changes never share a migration.

**Alternatives:** *Renumber every LLD to one global delivery order now.*
Rejected: the order will change again as the owner reorders work, and
every reorder would rewrite four documents.

**Related Decisions:** D-29, D-98
**Traceability:** LLD README; LLD-01, 03, 04, 05, 06, 09, 10, 12

---

**D-101 · Cross-tenant reads use flag-gated policies (the 0016
pattern); new database roles come from the installer and upgrade steps,
never from app migrations (2026-11-09).**

**Context:** Several LLDs (05, 09, 12) gave background workers
cross-tenant reads through `SECURITY DEFINER` functions and created new
roles in migrations. The tables are owned by `atsapbx_app`, which has
no BYPASSRLS, and they are FORCE RLS
(`deploy/postgres/init/02-atsapbx.sql`). A definer function owned by
that role therefore still sees zero rows. `atsapbx_app` also has no
CREATEROLE, so `CREATE ROLE` in a migration fails.

**Decision:**
- **A cross-tenant read** follows migration 0016 (`carrier_ingress_match`):
  - a `FOR SELECT` policy on each table read, applying only while a
    named session flag (`app.<purpose>`) is `on`;
  - one function that sets the flag for its single query and clears it
    before returning, within the caller's transaction;
  - `REVOKE ALL … FROM PUBLIC` on the function, with EXECUTE granted
    only to the role that needs it;
  - SELECT only: writes stay per tenant under normal RLS.
- **A new database role** (`atsap_webhook_worker`, `atsap_retention`,
  `atsap_backup`, `atsap_device_worker`, …) is created by the installer's
  bootstrap and, on existing installations, by the upgrade step's
  privileged role-provisioning stage (LLD-12 Part B). That stage is the
  only place a superuser credential is used. Migrations may grant to a
  role only after checking that it exists, and must fail with a clear
  message naming the upgrade step when it does not.

**Alternatives:**
- *BYPASSRLS worker roles.* Rejected except for the existing outbox
  worker: the right is broader than any single purpose.
- *Definer functions owned by a superuser.* Rejected: migrations do not
  run as a superuser, and a superuser-owned function is a privilege
  escalation surface.

**Related Decisions:** D-55, D-56, D-77, D-98, D-100
**Traceability:** migration 0016; LLD-05, LLD-09, LLD-12

---

**D-102 · Daily licence confirmation goes through an
`EntitlementConfirmer` port; the `local` confirmer is the default
(2026-12-25).**

**Context:** Nothing called `VerifyDailyEntitlement`, so
`last_confirmed_at` never advanced after a key was applied and every
installation went Degraded seven days after activation. The method also
touched `last_confirmed_at` without confirming anything, so scheduling it
as-is would have "confirmed" an expired or tampered key every day.

**Decision:**
- **A port**, `EntitlementConfirmer` (`licensing/ports`):
  `Confirm(ctx, instanceID, fingerprint) error`.
  `VerifyDailyEntitlement` advances `last_confirmed_at` only when
  `Confirm` succeeds. A failure logs a warning and the grace period
  continues.
- **The `local` confirmer is the default** (chosen by the owner
  2026-12-25). It re-verifies the stored token's Ed25519 signature,
  its expiry and its instance. `LICENSING_CONFIRMER` selects it; an
  unknown value fails startup.
- **A `remote` confirmer** (the vendor entitlement service, D-14) joins
  behind the same port in a later change.
- **The worker** (`ConfirmationWorker`) runs once at boot, after licence
  intake, then hourly. It confirms only when `last_confirmed_at` is at
  least 24 hours old. It is never on the call setup path.
- **No confirmer configured fails safe:** the service never touches
  `last_confirmed_at`.
- **Interim limits:**
  - the stored licence's `instance_id` stands in for installation
    identity;
  - the fingerprint is not checked until hardware fingerprinting ships.

**Trade-off (owner-approved):** until `remote` exists, the grace period
ends only on expiry or tamper, never on loss of contact with the vendor.
An offline installation with a valid, unexpired key stays Valid.

**Alternatives:** *A scheduler calling the old method unchanged.*
Rejected: it would confirm an expired or tampered key every day and make
the grace period meaningless.

**Related Decisions:** D-12, D-14, D-52, D-58
**Traceability:** LLD-08 §6, §11.2; PRD AC-06.3–06.5; OpenSpec
`licensing-daily-confirmation`

---

**D-103 · Every console browser spec runs an axe WCAG 2.2 A/AA scan;
violations are fixed, not suppressed (2026-12-25).**

**Context:** PRD §14 and HLD-19 §7 require keyboard operation,
screen-reader labels, no meaning carried by colour alone and WCAG 2.2 AA.
Nothing checked this automatically: no JSX accessibility linter runs
(D-71), and jsdom cannot compute contrast, so component tests cannot
either.

**Decision:**
- **The dependency:** `@axe-core/playwright` 4.14.1, which resolves
  `axe-core` 4.14.1. Exact pin, dev-only, released 2026-11-24 (more than
  two weeks old). Approved by the owner on 2026-12-25. It amends the D-68
  package table.
- **The scan:** one shared Playwright fixture (`console/e2e/support/`)
  scans the page at the end of every test in the browser (`e2e`) and rig
  (`integration`) projects, with the tags `wcag2a`, `wcag2aa`, `wcag21a`,
  `wcag21aa` and `wcag22aa` (PRD §14). A violation fails the test. A
  Vitest guard fails any spec that imports `test` straight from
  `@playwright/test`.
- **Violations are fixed, not suppressed.** An exclusion lives in one
  file, names its rule (and selector, if any), a reason, an owner and an
  expiry. An expired entry fails the run. First-run findings are
  temporary entries removed screen by screen within the change.
- **Licence:** `@axe-core/playwright` and `axe-core` are MPL-2.0, outside
  the D-35 allowlist (as clarified by D-71). They are a named, test-only
  exception in `quality/osv-scanner.toml`, on the `lightningcss`
  precedent: they run only inside the Playwright test browser, `src/`
  never imports them, and the `npm run build` output contains none of
  their code. MPL-2.0 is file-level copyleft that applies only when we
  distribute their files, which we never do. D-35 governs what ships.
  `make sca` still fails any other non-allowlisted licence.

**As built (2026-12-25, tasks 1.2–1.4, verified against the code):** the
tag set is as above (WCAG 2.2 A/AA). Three details the decision leaves
open: exclusions are applied **after** the scan by filtering the
violations (axe still runs every rule), and an entry may also be scoped
to one spec file (`spec`) as well as a rule and selector; the scan runs
only on tests that passed so far and skips `about:blank`, and the `uat`
project is not scanned. The guard is stricter than stated: it names any
top-level `e2e/*.spec.ts` that takes `test` from anywhere but
`./support/test` (aliased, default or namespace imports, or a helper).
The exclusion list was empty at change end; the first run found nothing.

**Alternatives:**
- *Inject axe from a CDN at test time.* Rejected: a network dependency in
  a hermetic tier, and the same licence position.
- *A global `afterEach` per spec.* Rejected: it can be forgotten and is
  not checked.
- *Component-level axe in Vitest.* Rejected: jsdom cannot compute
  contrast.

**Related Decisions:** D-35, D-36, D-68, D-71, D-93
**Traceability:** PRD §14; HLD-19 §7; `console/package.json`,
`console/package-lock.json`, `quality/osv-scanner.toml`; OpenSpec
`console-a11y-scan`

---

**D-104 · Open questions settled with the recommended options (owner instruction 2026-12-26).**

**Context:** `pbx-queues`, `calls-role-scoping` and the IVR acceptance left
product questions open, each with a recommended option. On 2026-12-26 the
owner instructed: pick the industry and recommended approaches for a
modern PBX.

**Decision:**
- **pbx-queues OQ-1 (a):** agents and queues in one change. Agents log in
  from the console only until the feature codes (`*45`/`*46`) exist.
  Hot-desk is a separate change. "Already on a call" reads telephony's
  live calls. Reason: the smallest slice a call centre can use.
- **pbx-queues OQ-2 (a):** build only the queue media needed (design D4);
  `telephony-call-control` later moves it onto its model. Reason: no
  dependency on an unordered change.
- **pbx-queues OQ-3 (a):** composite FK `(tenant_id, principal_id)` per
  LLD-03 and A24. The migration adds `UNIQUE (tenant_id, id)` on
  `principals` idempotently (next free migration number at
  implementation, currently 0032). Reason: INV-10, tenant integrity in
  the schema.
- **pbx-queues OQ-4 (a):** LLD-03 OD-7's text becomes AC-03.18 in the PRD.
  Reason: US-03.9 needs a testable criterion.
- **calls-role-scoping Q1:** an agent sees their own in-flight calls in
  call history; Reports stays terminated-only. Reason: agents expect to
  see a live call, and Reports is a record of finished calls (D-88).
- **IVR F2:** editor shortcuts "Repeat this menu" and "Back to previous
  menu" that compile to `goto` nodes; no new destination kind. Reason:
  3CX and FreePBX practice, and no change to the graph model.
- **IVR F4:** an optional direct-dial allow list per menu (extensions
  and ranges); the default is all tenant extensions. Reason: restricts
  without breaking existing menus.
- **IVR no-input announcement:** none. A timeout re-prompts silently; the
  invalid-option announcement stays for an invalid key or failed dial
  only. Reason: industry norm.
- **Confirms the unattended choices already built:** `rtp_timeout` 30 s
  and hold 300 s; `pagehide` ends browser calls (including bfcache); no
  keypad key tones; ringtone on by default with a mute, ringing while the
  tab is hidden.

**Amended 2026-12-30 (`ivr-menu-shortcuts`) — shipped F2 and F4 rules.**
- **IVR F2:** "Repeat this menu" and "Back to previous menu" compile
  directly to `menu.options` edges pointing at the current or enclosing
  parent menu (not `goto` nodes, because `GotoNode` ends the flow; no new
  destination kind). Parent discovery walks back through `menu.options`,
  `play.next`, and `schedule.{open,closed,holiday}` branches (cycle-safe,
  nearest enclosing menu, ignoring `no_input`/`invalid`); a submenu with
  multiple parents presents a deterministic picker sorted by node ID, and
  the entry menu disables Back with a helper note.
- **IVR F4:** `FlowMenuNode.direct_dial_allow = 8` (`json:"direct_dial_allow,omitempty"`
  so empty/omitted lists stay wire- and rollback-compatible): at most 64
  entries; single numbers of 1–16 digits (`^[0-9]{1,16}$`) with leading
  zeros preserved, or same-length ascending inclusive ranges `start-end`;
  entries are not trimmed at the API/domain boundary; validated on publish
  even when `direct_dial` is `false` and ignored at runtime; runtime
  filters the tenant directory via `dir.Filter(m.AllowsDirectDial)` so a
  disallowed existing extension is indistinguishable from an unknown one
  (zero existence oracle).

**Alternatives:** the other options in each proposal, rejected by the
owner's instruction to take the recommended ones.

**Related Decisions:** D-88, D-91, D-92
**Traceability:** OpenSpec `pbx-queues`, `calls-role-scoping`; LLD-03
OD-7, A17, A24; PRD AC-03.18; planned change `ivr-menu-shortcuts`

---

**D-105 · CI runs on GitHub Actions only, with the gitflow branch model;
no Jenkins for now (owner instruction 2026-12-27).**

**Decision:** GitHub Actions is the only CI provider. It implements the
provider-agnostic CI contract (TOOLSET.md "CI provider abstraction":
`mise run ci` = docs, lint, vuln, unit test; then `make quality`'s gates
of D-71; image build and Trivy scan) plus the collaboration checks
(branch names, claims and task locks, docs wiring). The `Jenkinsfile`
stays in the repo as a reference but is not run, and no document may
require Jenkins. Branches follow gitflow as COLLABORATION.md §1 states:
`main` (releases, tagged), `develop` (integration), `change/<name>` or
`feature/<name>` for features, `fix/<name>` for small fixes,
`release/<version>` from `develop` into `main` and back, and
`hotfix/<name>` from `main` into `main` and back. CI accepts all of
them; the claim check applies to `change/`, `feature/` and `fix/`
branches, not to `release/` or `hotfix/`.

**Reason:** one CI system, free for this repository, with a check on
every PR from any agent; gitflow gives releases and hotfixes a defined
path while feature work keeps the claim-and-lock discipline.

**Consequences:** PR #5's workflow is extended to the full pipeline
(lint, unit with coverage floors, console typecheck/lint/coverage,
vuln, OSV, gitleaks, image build and Trivy; Go integration against a
Postgres service container). The rig-bound Go e2e, console R specs and
UATs stay local under the rig lock (COLLABORATION.md §5). D-71's
"Jenkins" now reads as "the CI provider".

**Alternatives:** keep Jenkins alongside Actions (rejected by the owner
for now); Jenkins only (no per-PR checks without hosting it).

**Related Decisions:** D-71, D-103
**Traceability:** PR #5 (`fix/collab-ci-workflow`); docs/COLLABORATION.md
§1; docs/TOOLSET.md "CI provider abstraction"

---

**D-106 · Voicemail and the recording store: VQ-1 to VQ-16 settled
(owner instruction D-104, owner's answers 2026-12-27, architecture and
product reviews).**

**Context:** `pbx-voicemail` (LLD-03 §3.4) left sixteen questions, each
with a recommended option. D-104 told agents to take the industry and
recommended option. On 2026-12-27 the owner answered the two that needed
him: **who may listen** (answer A: the owner of the extension always, and
a tenant administrator only by entering a reason, which is audited) and
**where audio is kept** (answer B: both local disk and any S3-compatible
service, the installation choosing the default, with a tenant's own
bucket, bring your own bucket, and encryption at rest on every backend).
The architecture review then put platform key rotation (`rewrap`) in
scope and split the S3 adapter and bring your own bucket into the
follow-up change `recording-store-s3`. The product review made the
phone menu follow Asterisk's default keys and reworded AC-03.20.

**Decision:**
- **VQ-1, order and scope:** voicemail is built now, before
  number-inventory, extension-routing, presence and ring groups, with
  three substitutions: a fixed 20 s no-answer, busy and unreachable
  fallback to the extension's own mailbox (configurable when
  `pbx-extension-routing` ships); `*97`/`*98` as fixed codes until the
  §3.13 table exists; message lamps need no presence hub. Reason:
  HANDOFF orders voicemail next, and US-03.5 is usable without the other
  features.
- **VQ-2, where audio is kept (owner answer B):** one `RecordingStore`
  port in shared infrastructure, `api/internal/recordingstore` (LLD-09
  §2's place for the object store, renamed from `internal/objectstore`),
  used by voicemail now and by call recording later. A `local` adapter
  (the default, this change) and an `s3` adapter for any S3-compatible
  service (`recording-store-s3`); the installation chooses the default,
  and every row records the backend it was written to. Reason: one store
  for every recording, on-premises with no setup or any S3 provider, and
  no recordings stranded when a backend changes.
- **VQ-3, the email:** a database-polled notifier over
  `voicemail_messages` (`notified_at`, `notify_attempts`,
  `next_notify_at`), not a NATS durable consumer; the outbox event is
  still published. Reason: the message row is already the durable,
  idempotent record, and no consumer infrastructure exists for one
  sender.
- **VQ-4, greetings:** recorded by phone only; the console shows and
  deletes them. Upload comes with the prompt library. Reason: phone
  recording is universal (3CX, FreePBX) and needs no upload path or
  audio-tool dependency.
- **VQ-5, audio in the email (OD-3):** a link only; `attach_audio` is
  not built. Reason: email is not a controlled channel (BR-04), and a
  column with no behaviour is not shipped.
- **VQ-6, shared mailboxes:** deferred to `pbx-shared-mailboxes`.
  Reason: not in US-03.5 or AC-03.20; `*98` still reaches any
  extension's mailbox with its PIN.
- **VQ-7, who may listen (owner answer A, 2026-12-27):** the
  extension's owner (`pbx.self.voicemail`) always; a tenant
  administrator (`pbx.voicemail.read_any`) only by entering a reason,
  written to the audit log; supervisors may not. Reason: LLD-03 §3.4
  and the privacy norm (BR-04).
- **VQ-8, the acceptance criterion (A23, LLD-03 OD-11):** OD-11's text
  becomes PRD **AC-03.20** with three wording changes: "a message of up
  to the mailbox's maximum length (3 minutes by default)"; "plays it
  from their phone with a PIN, unless the tenant lets the owner's own
  phone skip it"; "the phone's message lamp shows unread messages within
  10 seconds and turns off within 10 seconds once none is unread". The
  hot-desk half of A23 (AC-03.21) stays with `pbx-hot-desk`. Reason:
  US-03.5 needs a testable criterion that matches what is built.
- **VQ-9, browser playback:** `RecordingStore.SignedURL` returns an
  API-served `/media/rec/<token>` URL, HMAC-signed with a new
  installation secret, opaque, valid 5 minutes, for one recording; the
  API decrypts while streaming. Reason: a bucket's own presigned URL
  cannot serve client-side-encrypted objects.
- **VQ-10, message lamps:** the engine is built with
  `res_mwi_external` and without `app_voicemail`/`app_minivm` (they
  conflict, LLD-03 §3.4 item 12). Reason: ARI-only control (D-47).
- **VQ-11, encryption at rest (owner answer B):** envelope encryption on
  every backend: a per-tenant data key wrapped by the installation
  platform key (`ATSAPBX_STORAGE_KEK`), AES-256-GCM in a chunked
  streaming format with per-object derived keys, standard library only;
  optional server-side encryption on S3 on top (`recording-store-s3`);
  recordings are never stored in clear (journaled spool hand-off,
  orphan sweeps). Reason: local disk gets the same protection as the
  cloud, the provider never sees a key, and deleting a tenant's key
  shreds its recordings everywhere.
- **VQ-12, bring your own bucket (owner answer B), implemented by
  `recording-store-s3`:** a tenant administrator, or the partner acting
  for the tenant, connects the tenant's own S3-compatible bucket; it is
  saved only after a test write, read and delete; the secret is
  encrypted and never returned; earlier recordings stay readable after a
  switch; a down bucket never sends recordings elsewhere. Endpoints are
  public HTTPS only; `ATSAPBX_STORAGE_ALLOW_PRIVATE_ENDPOINTS=true`
  opens only RFC 1918, IPv6 ULA (`fc00::/7`) and CGNAT
  (`100.64.0.0/10`), never loopback, link-local (including
  `169.254.169.254`), unspecified or multicast; every resolved address
  is checked at connect time; the S3 transport ignores proxy variables
  and refuses redirects. Reason: data residency as a selling point (D-01,
  D-05) without opening an SSRF path.
- **VQ-13, the S3 client library, implemented by `recording-store-s3`:
  `github.com/minio/minio-go/v7`, approved by the owner on 2026-12-27**
  (with the MinIO server image for the integration contract tests and
  as an optional self-hosted service). Reason: built for every
  S3-compatible service, one module with few transitive dependencies, no
  AWS-first defaults to switch off. S3 stays optional (local disk is the
  default) and stays off the call path: the engine records to and plays
  from local storage, and the app moves recordings to and from the store
  in the background, so an S3 outage cannot cut a call or lose a message.
  `recording-store-s3`'s vetting task records the version and licence
  check in `docs/TOOLSET.md`.
- **VQ-14, platform key rotation, in scope:** `atsap-api storage rewrap`
  re-wraps every tenant data key under a new platform key by `kek_id`;
  idempotent, resumable, audited once per tenant; the old key stays
  configured as previous until rewrap completes, and start-up refuses to
  drop it early. Reason: a key that cannot be rotated turns a suspected
  leak into an outage; re-wrapping keys, not objects, keeps rotation
  cheap.
- **VQ-15, the split:** the `s3` adapter, bring your own bucket, the
  client library and its approval, the endpoint rules and migration
  0039 move to `recording-store-s3`. `pbx-voicemail` keeps the port, the
  encryption, the `local` adapter, `rewrap` and voicemail (migrations
  0036–0038). Reason: one reviewable change each, and nothing in
  voicemail waits for a dependency approval.
- **VQ-16, the phone menu:** every offered function uses Asterisk
  `VoiceMailMain`'s default key (4 temporary greeting, 5 change PIN,
  2 change folder, `*`/`#` rewind and skip while playing), and a
  temporary greeting is added that overrides the others while set.
  Reason: desk-phone users and partners moving from Asterisk-based PBXs
  expect both (3CX, VitalPBX).

**Alternatives:**
- *Build voicemail after the routing features LLD-03 §3.16 lists first.*
  Rejected (VQ-1): none is built, and voicemail stands alone.
- *Local disk only, or S3 only.* Rejected by the owner (answer B).
- *Server-side encryption by the provider only.* Rejected (VQ-11): it
  leaves local disk in clear and gives the provider the key.
- *Administrators and supervisors listen freely.* Rejected by the owner
  (answer A).
- *`aws-sdk-go-v2` (`service/s3`).* Compared in `recording-store-s3`'s
  design; not recommended (VQ-13).
- *One change for voicemail and S3.* Rejected (VQ-15) by the
  architecture review.
- The other options in the proposal, rejected by the instruction to take
  the recommended ones (D-104).

**Related Decisions:** D-01, D-05, D-47, D-87, D-91, D-100, D-101, D-104
**Traceability:** OpenSpec `pbx-voicemail` (proposal "Decisions taken",
design D1–D15), planned change `recording-store-s3`; LLD-03 §3.4, OD-3,
OD-11; LLD-09 §2, §4.5; HLD-04 §10; `docs/lld/OPEN-DECISIONS.md` A1,
A23; PRD AC-03.20

---

**D-107 · Budget Chinese SIP IP phone matrix, HTTPS claim window, and
dropping legacy Fax, Call Park, and hardware BLF lamps (owner decision,
2026-12-27).**

**Context:** AtsaPBX targets marketable, compliance-first modern PBX and
contact-centre deployments. Cloud and remote seats use the built-in
WebRTC browser phone (D-81), while office and regional contact-centre
buyers source low-cost PoE SIP IP phones from China (Yealink T3x/T4U,
Grandstream GRP260x/26xx, Fanvil X/V, and unbranded RFC 3261 SIP
phones). Conversely, legacy PSTN and key-system features (T.38 fax,
call-park orbits, and hardware BLF lamp choreography) add carrier and
Asterisk complexity that modern compliance-driven buyers do not use.
Following owner review of `OPEN-DECISIONS.md` (`A5`, `A16`, `A18`) and
the remaining legacy scope items, the owner locked in these choices on
2026-12-27. *(Note: D-106 is reserved for the in-flight `pbx-voicemail`
and `recording-store-s3` decisions.)*

**Decision:**
- **R1.0 desk-phone provisioning matrix (`A16`, LLD-12 `OD-1`):** Target
  high-volume budget SIP families: **Yealink T3x/T4U** (and T5x where
  config-compatible), **Grandstream GRP260x/GRP26xx**, and **Fanvil X/V
  series**, alongside a **first-class generic RFC 3261 SIP onboarding
  path** (guided SIP credentials plus optional TLS/SRTP) so any low-cost
  OEM Chinese SIP phone works without vendor lock-in. Remove Poly
  VVX/Edge E from R1.0 (backlog / on partner demand).
- **HTTPS CIDR-locked claim window approved (`A5`, LLD-12 `OD-3`):**
  Approve the security trade-off of an optional trust-on-first-use HTTPS
  claim window (**off by default, armed per tenant, accepted once per
  registered MAC**, mandatory allowed CIDR, bounded duration defaulting
  to 30 min, HTTPS-only, **and audited**) so cheap SIP handsets lacking
  factory X.509 client certificates can still auto-provision over
  encrypted HTTPS without ever enabling TFTP, FTP, plain HTTP, or
  unauthenticated LAN multicast PnP.
- **Drop Fax (`FBR-R1-16`, `EPIC-13` fax stories, `PB-23`):** Remove
  T.38/G.711 fax-to-email from R1.1 and move it to product non-goals.
  Partners with vertical fax requirements can integrate external fax
  providers over webhooks/API; AtsaPBX will not build or maintain T.38
  carrier interop. (Migration tooling `FBR-R1-17` stays in R1.1.)
- **Drop Call Park (`PB-11`, park orbits in `FBR-R1-01`/`US-03.2`/`AC-03.2`)
  and hardware BLF lamp sync (`SPIKE-P1`, desk-phone BLF half of
  `PB-18`):** Move Call Park orbits and Asterisk desk-phone hardware BLF
  lamp subscriptions (`SPIKE-P1`) and park-slot device states
  (`atsa-park-*`) to non-goals / deferred unless specifically funded by
  a partner. Modern call handling uses **Hold, Blind/Announced Transfer,
  Ad-hoc Conference, ACD Queues, and real-time Console Presence**
  (`WatchPresence` / `extension_presence`, which remains R1.0, **keeps
  `Stasis:` extension device state** via `DeviceStatePublisher` /
  `LLD-01 §21`, and requires no `SPIKE-P1`). **Voicemail MWI lamps
  (`PB-19`, `LLD-03 §3.4`, `res_mwi_external`) are unaffected.**
  Reaffirms `A18` (paging/intercom out of R1.0) and `PRD §5.3` (no
  analogue/FXO/FXS/PRI/ISDN).

**Rationale:** Hybrid seats (WebRTC browser phone plus any budget
Chinese SIP IP phone mixed on the same tenant and queue) maximise
marketability without vendor lock-in; HTTPS-only provisioning with an
opt-in CIDR claim window preserves `AC-03.5` security and `INV-10`
tenant isolation for cert-less handsets; cutting Fax, Call Park, and
hardware BLF eliminates carrier-fragile T.38 testing, park-orbit
recovery edge cases, and Asterisk hint/BLF quirks across cheap
firmwares, keeping R1.0 focused on modern contact-centre and compliance
features.

**Alternatives:**
- *Keep Poly VVX/Edge E in R1.0 and defer Fanvil to R1.1 (`OD-1`
  original default).* Rejected: Poly targets expensive enterprise buyers
  rather than the budget Chinese SIP handset market.
- *Reject `A5` and require factory mTLS client certificates on all
  auto-provisioned phones.* Rejected: locks out low-cost Chinese SIP
  models without factory certs and pushes deployments toward manual
  entry or insecure TFTP.
- *Enable TFTP or plain HTTP provisioning for cheap handsets.* Rejected:
  violates `AC-03.5` and exposes SIP credentials on the LAN.
- *Keep Fax (R1.1), Call Park, and hardware BLF lamps.* Rejected:
  legacy telephony complexity not required by modern compliance-first
  contact centres.

**Consequences:** Supersedes the call-parking portions of D-95 and D-99
(past entries remain untouched per append-only rule). Closes
`OPEN-DECISIONS.md` `A5` and `A16`, reaffirms `A18`, retires `SPIKE-P1`
and the park portion of `SPIKE-CC-1`. Updates PRD, BRD, LLD-12, LLD-03,
HLD-20, HANDOFF, and PROGRESS.

**Related Decisions:** D-46, D-81, D-95 (superseded for parking), D-97,
D-99 (superseded for parking), D-104
**Traceability:** `docs/lld/OPEN-DECISIONS.md` (`A5`, `A16`, `A18`,
`SPIKE-P1`); `docs/PRD.md` §5, EPIC-03, EPIC-13, §18; `docs/BRD.md` §7,
§8 (`FBR-R1-01`, `FBR-R1-02`, `FBR-R1-16`), §12.4;
`docs/lld/LLD-12-provisioning-and-lifecycle.md` (`OD-1`, `OD-3`, `OD-4`,
§E); `docs/lld/LLD-03-pbx-core.md` (§3.8, §3.10);
`docs/hld/20-call-flow-catalogue.md` (`PB-11`, `PB-18`, `PB-21`,
`PB-23`); `docs/HANDOFF.md`; `docs/PROGRESS.md`

---

**D-108 · A staging host deployed on every merge to develop (owner
instruction 2026-12-28).**

**Decision:** Every merge to `develop` is built and deployed by GitHub
Actions (D-105) to the staging host `atsap.uat.mbaapoh.com`, a Hetzner
Cloud CAX21 (arm64, 4 vCPU, 8 GB). Images are built for `linux/arm64` on
GitHub's native arm64 runners and pushed to GHCR (private); the job logs
in as a `deploy` user with a dedicated, restricted key, the host pulls,
restarts (the app migrates on start) and a smoke test checks `/readyz`,
the console and the schema version. Caddy serves the console and
terminates TLS (Let's Encrypt), proxying the API and the browser phone's
`/ws`. **The host is shared** (owner decision 2026-12-28: it already
runs Traefik and other services), so the web container sits behind the
host's Traefik (network `traefik_public`, resolver `le`) and publishes no
port; only Asterisk's SIP/RTP are published, limited to the owner's
allow-list in ufw and a dedicated chain jumped to from DOCKER-USER, so
other services' traffic is untouched. The deploy key is locked to a
forced command (unpack the stack, log in to GHCR, run `deploy.sh <sha>`),
because the docker group is root-equivalent on a shared host; containers
carry memory limits and cleanup removes only this stack's images. The
bootstrap never resets the firewall, restarts Docker or changes SSH.
Unattended upgrades and CrowdSec (security
engine plus the iptables firewall bouncer on INPUT and DOCKER-USER;
sshd and Traefik's access log parsed (covering every site behind it),
with the http-cve scenarios;
attacking IPs shared with, and the community blocklist received from,
CrowdSec's central API; no console enrolment), replacing fail2ban
(`scripts/staging/bootstrap.sh`, run once by the owner). Staging's
security is meant to mimic production's, so security issues surface
there first.

**Follow-ups before production (owner, 2026-12-28):** CrowdSec's Asterisk
collection needs Asterisk's security log (no `logger.conf` security
channel in the image yet); and `core/conf.prod` with per-deployment
random ARI/AMI/Postgres secrets, so staging stops running the dev
passwords.

**Staging is not production:** its own `.env` (random JWT key), test data
only, never customer data. Its Asterisk runs the dev configuration baked
into the image, whose internal ARI/AMI/Postgres passwords are the dev
values; acceptable only because none of those ports is published.
Production needs `core/conf.prod` with real secrets first.

**Reason:** test every merged change on real hardware and a public
address as the work progresses, without tying up the owner's dev rig.

**Alternatives:** a manual deploy button (rejected: the owner chose every
merge); x86 images under emulation (rejected: slow; the host is arm64).

**Related Decisions:** D-71, D-105, D-107
**Traceability:** `.github/workflows/staging-deploy.yml`,
`deploy/docker-compose.staging.yml`, `deploy/web/`, `scripts/staging/`

---

**D-109 · Production readiness: the owner's answers OQ-1 to OQ-12, the
approved dependencies and the decisions taken DT-1 to DT-20 (owner's
answers 2026-12-28, owner instruction D-104).**

**Context:** `prod-readiness` (OpenSpec) turns D-108's staging stack into
one that can serve production: real engine secrets, OpenBao, SIP over
TLS, TURN, edge security, backups, monitoring and a promotion path. Its
proposal left twelve owner questions, each with a recommended option,
and twenty design decisions taken under D-104. On 2026-12-28 the owner
answered: take the recommended options except OQ-1 and OQ-4, which
change ("do all only on this Hetzner server").

**Decision (the owner's answers):**
- **OQ-1, changed: no new server.** Production runs on the **same
  shared Hetzner host as staging (65.21.108.94)** as a **separate
  stack**: its own compose project name, volumes, host directory,
  secrets, OpenBao instance, deploy user and key, and hostname, behind
  the host's existing Traefik; staging stays as it is. Reason: the
  owner's choice of cost and simplicity for a pilot. **Trade-off,
  accepted by the owner:** shared fate. Production competes with
  staging and the host's other services for CPU, memory and disk; one
  host outage, Hetzner maintenance or host compromise takes down or
  exposes both environments; a mistake on the host (firewall, Docker,
  Traefik) hits production too; staging's weaker unseal posture (OQ-12b)
  no longer isolates production from a host compromise, because both
  OpenBao instances run on the same machine (production's Shamir seal
  still protects its data at rest and after a reboot). Mitigations:
  **a memory limit on every container** of both stacks, a resource
  check of free memory and disk before and after the production stack
  starts (task 9.0), separate deploy users with forced commands so
  staging's key cannot deploy production, and alerts on disk and
  memory. **Revisit with a dedicated production host before real
  customers** (before OQ-3's pilot takes customer data).
- **OQ-2, accepted:** production hostname `atsap.mbaapoh.com` (console,
  WSS and SIP on one name; its certificate from the host's Traefik).
- **OQ-3, accepted:** production is a pilot, partner-style installation
  operated by the owner's company (D-01: we are a vendor, not an
  operator); no customer data until `prod-readiness` is accepted and a
  privacy notice and data-processing terms exist.
- **OQ-4, changed: `restic` approved, repository on this host.** A
  restic repository per environment under `/var/backups/atsapbx/`
  (root-only `0700`, outside `/opt` and every Docker volume, encrypted
  by restic, its password in KV with the owner's offline copy); no
  Storage Box. **Risk, recorded explicitly:** a same-host backup does
  not survive the loss of the host, its disk or the Hetzner account;
  it protects against data mistakes, bad deploys and a failed upgrade
  only. An off-host target (a `restic` repository URL, e.g. an SFTP
  Storage Box) is one setting away and **is recommended before customer
  data**. The restore drill reads the repository from this host over
  SFTP onto a throwaway host.
- **OQ-5, accepted:** Prometheus, Alertmanager, node_exporter and
  blackbox_exporter (Apache-2.0), internal only, per stack on the same
  host, each with a memory limit.
- **OQ-6, accepted:** the owner's existing mail provider for
  `mbaapoh.com` as the SMTP relay for production mail and for alerts
  (staging app mail stays on Mailpit; staging alerts go through the
  relay tagged `[staging]`).
- **OQ-7, accepted:** `nmap` (NPSL) and `sslscan` (GPL-3.0) only in an
  ephemeral CI job, never shipped or linked; SIP probes use SIPp.
- **OQ-8, accepted:** the owner generates the vendor Ed25519 key
  offline; the private key lives only in the owner's password manager
  and an offline backup. Staging keeps its own staging key and token,
  already in place as a D-108 follow-up.
- **OQ-9, accepted:** 5061/TLS open to the internet (CrowdSec, digest
  auth, anonymous refusal, rate limits); 5060 UDP/TCP only from the
  carrier and site allow-list; RTP open with strict RTP. Staging
  mirrors it.
- **OQ-10, accepted:** production deploys in a weekly window (default
  Sunday 03:00–05:00, the owner's time zone) behind a drain gate that
  waits up to 15 minutes for zero calls, then aborts; a hotfix may force
  the window with the owner's approval.
- **OQ-11, approved (restated):** the OpenBao server image
  (`quay.io/openbao/openbao`, MPL-2.0, pinned by digest; also the Agent
  and the CI dev-mode container) and, only if a task imports it, the Go
  client `github.com/openbao/openbao/api` (MPL-2.0). MPL-2.0 is
  file-level copyleft; the image is run, not linked, and the Go client
  would be used unmodified, so TOOLSET's licence rule is met. The
  §6 scan of the 2.7.4 image on 2026-12-28 was not clean (go-jose v3
  and busybox findings, TOOLSET "Server and operations tools"), so no
  digest is pinned yet.
- **OQ-12 (restated):** production's OpenBao uses Shamir, 3 shares,
  threshold 2, held by the owner apart; no share on a server, in a
  backup or in GitHub. After an unplanned restart production stays down
  until the owner unseals.
- **OQ-12b (restated):** staging's OpenBao auto-unseals with one key in
  a root-only file on the host and an `openbao-unsealer` sidecar.

**Decision (taken under D-104, detail and alternatives in the change's
`design.md`):**
- **DT-1** One server compose file, bootstrap and deploy script for both
  environments; per-environment values in a non-secret `host.env`. Alt:
  a production overlay (drift by construction).
- **DT-2** Traefik is the reverse proxy for production too; with OQ-1
  it is the **same host Traefik**, our routers in a per-environment
  dynamic file; the web image only serves files. Alt: Caddy publishing
  80/443 (conflicts with the host's Traefik).
- **DT-3** SIP and RTP straight from Asterisk, HTTPS and WSS through
  Traefik, TURN straight from coturn. Alt: an L7 or L4 proxy for SIP
  (rewrites addresses or hides the source; Asterisk reads no PROXY
  protocol).
- **DT-4** Engine secrets generated on the host, `0600`, rotated
  quarterly and on suspicion in the window; in OpenBao KV from slice 2.
  Alt: GitHub secrets pushed per deploy (a public repo's logs).
- **DT-5** Asterisk's TLS certificate is Traefik's Let's Encrypt
  certificate for the same name, extracted with `jq`. Alt: a second
  ACME client (duplicate issuance).
- **DT-6** Desk phones on TLS + SDES-SRTP installation-wide; trunks on
  `SIP_TRUNK_TRANSPORT`. Alt: per-phone plaintext now (arrives with
  `pbx-provisioning-packs`, D-107).
- **DT-7** TURN REST shared-secret credentials, 12 h, expiry in the API;
  coturn denies private, loopback and link-local peers (D-84's deferred
  option). Alt: D-84's static credential (never expires).
- **DT-8** CrowdSec `asterisk` and `traefik` collections and an AtsaPBX
  failed-sign-in scenario; ban tests replay logs, never ban a CI runner
  live. Alt: live ban tests (report runner addresses centrally).
- **DT-9** Backups 02:30 daily, 7 daily + 4 weekly (LLD-12 B5); host
  level until `lifecycle-backup-restore`.
- **DT-10** Call-quality telemetry aggregate only; per-participant
  state stays with T-11.
- **DT-11** Production promotes the staging-built images whose tree
  equals the tag's; no rebuild. Alt: rebuild on tag (untested bytes).
- **DT-12** Rollback is the previous tag, plus the pre-deploy backup
  across a schema change; expand/contract and a canary remove the
  restore path later (HLD-06 §2).
- **DT-13** Unattended security upgrades on, automatic reboot off.
- **DT-14** One OpenBao server per environment, single node, Raft, TLS
  from an internal CA, internal network only, file plus stdout audit.
  Alt: Infisical, SOPS, Swarm secrets, D3's files (no audit, rotation
  or Transit).
- **DT-15** AppRole per consumer, response-wrapped CIDR-bound
  `secret_id`s minted by a host issuer token; no OpenBao credential in
  GitHub; root token revoked after init.
- **DT-16** Static database roles rotate `atsapbx_app` and
  `atsap_outbox_worker` (7 days production, 24 h staging); the pool
  reads the password file per connection and retries once on 28P01.
  Alt: dynamic roles (migrations and ownership run as `atsapbx_app`).
- **DT-17** An OpenBao Agent sidecar renders files on tmpfs read through
  `<NAME>_FILE` and proxies Transit; no OpenBao library in the app.
- **DT-18** The recording store's platform KEK is the non-exportable
  Transit key `atsapbx-storage-kek`; rotation by Transit plus `rewrap`.
- **DT-19** Sealed or down: running calls and app continue degraded and
  page; a start waits; Alertmanager's send-only SMTP credential is the
  one secret kept on disk.
- **DT-20** Staging migrates to OpenBao without downtime: copy
  unchanged, switch readers, shred, then rotate.

**Consequences of OQ-1 (one host, one public IPv4):** both stacks
cannot publish the same SIP, RTP or TURN ports. Production takes the
standard ports (5060 allow-listed, 5061, RTP 10000–10999, TURN 3478 and
5349, relay 49152–49407), because phones and carriers are configured
once; staging moves to an offset set in its `host.env` (design D2 of
the change). Alternative: an additional public IPv4 for production
(a cost the owner has not approved). Host-level parts (ufw and
DOCKER-USER, CrowdSec and its bouncer, sshd, unattended upgrades) exist
once and are shared; `bootstrap.sh --env production` adds only
production's directory, user, firewall rules and timers.

**Reason:** the owner's answers; for DT-1 to DT-20, the recommended
industry options (D-104), with the alternatives above rejected for the
reasons given.

**Alternatives:** OQ-1's recommended separate CAX21 in its own project
(declined by the owner for now; the upgrade path before customers);
OQ-4's off-host Storage Box (declined for now; one setting away).

**Related Decisions:** D-01, D-54, D-69, D-73, D-84, D-101, D-104,
D-105, D-106, D-107, D-108
**Traceability:** OpenSpec `prod-readiness` (`proposal.md` OQ table and
DT list, `design.md`, task 0.5); docs/TOOLSET.md (OpenBao, restic,
monitoring stack, CI scanners)


**Ports on the one public IPv4 (owner, 2026-12-28):** production takes the standard ports (SIP 5060/5061, RTP 10000-10999, TURN 3478); staging moves to offset ports (SIP 5160/5161, RTP 20000-20199, TURN 3479/5350 with relay 49408-49535; design D2) in slice 1, before production starts, so no renumbering later. UAT softphones set the custom port. A second IPv4 (about €0.60/month) was offered and declined for now.

**OpenBao image, accepted residual risk (owner, 2026-12-28):** OpenBao
2.7.4 (newest release; pinned by digest, run as the static `bao` binary on
the app's distroless base, which removes busybox) still carries
`go-jose/v3` 3.0.5 with one HIGH finding, CVE-2026-116587
(GO-2026-6810), with no fixed release. It is reachable only through the
Okta, JWT/OIDC and Kubernetes auth methods; AtsaPBX mounts only AppRole and
token. The owner accepts it with compensating controls: no policy grants
`sys/auth/*` (no auth method can be enabled), OpenBao is internal-only
(no published port), CI's image scan allow-lists exactly that CVE ID with
an expiry date and the finding is re-checked monthly, and OpenBao is
upgraded as soon as a release fixes it.

**OpenBao on the shared host (owner, 2026-12-28):** OpenBao 2.x cannot
lock its memory, so with swap on its secrets could be paged to disk; the
owner keeps swap on for the host's other services and accepts that risk
(reading swap needs root, which already exposes the secrets; staging holds
test data), to revisit on a dedicated production host. Root-token
regeneration from the unseal shares stays enabled
(`disable_unauthed_generate_root_endpoints = false`), so OpenBao can be
reconfigured after the root token is revoked; it still needs the unseal
threshold (2 of 3 shares in production). The owner also freed the host
for AtsaPBX: SonarQube deleted with its data; Keycloak, the
residencecallens WordPress site and fintech-showcase's Keycloak Postgres
stopped with restart disabled (data kept).
---

**D-110 · OpenBao is optional for a self-hosted install: on by default
for AtsaPBX's own staging and production, off by choice for a partner's
infrastructure (owner, 2026-12-29).**

**Context:** D-109 brought OpenBao into the server stack (prod-readiness
slice 2). Partners deploy AtsaPBX on their own infrastructure (Commercial,
above), and some will not want to run, unseal and keep the shares of a
secrets server. The app already reads every secret from an environment
variable or a `*_FILE`, and the server deploy uses OpenBao only once a
stack is migrated; but `docker-compose.server.yml` still starts the
OpenBao server on every stack and `bootstrap.sh` always prepares it.

**Decision:** OpenBao is a per-stack choice. AtsaPBX's own staging and
production keep it on (D-109 unchanged). A self-hosted install may set
`OPENBAO=off` in its host configuration: the OpenBao containers do not
start (deploy.sh leaves out the `docker-compose.openbao.yml` overlay; a
compose profile cannot, since compose interpolates the required variables
of inactive services too), `bootstrap.sh` skips the OpenBao host setup,
the OpenBao scripts and the migration refuse to run, and the secrets stay
in files on the host readable only by the stack's deploy user and root
(slice 1's layout). The audit names such a stack "plain secrets"
instead of failing it.

**Trade-off:** without OpenBao a stolen disk, snapshot or backup exposes
the secrets, rotation is the scripts' only (no static database roles, no
Transit-wrapped storage keys: the recording store keeps its key on the
host), and there is no secret audit log. Simpler to run, nothing to
unseal after a reboot. The choice is the partner's and is documented in
the runbook.

**Owner's words:** "is this openbao optional, can someone choose to use
atsap in his infra without it, it should be if they chose to" and "yes,
add the openbao opt-out task after #31 and your recommendation".
---

**D-111 · Self sign-up with Google creates a trial company (owner,
2026-12-28; recorded 2026-12-30, self-signup-google task 0.2).**

**Context:** D-67 and D-83 made Google sign-in invitation-only: "No
self-signup" and "Sign-in never creates a person". For the pilot's
onboarding the owner wants a prospect to try AtsaPBX without an
invitation. The OpenSpec change `self-signup-google` (proposal merged in
PR #22) designs it; the owner took the recommended options on
2026-12-28, and the rest were taken under D-104.

**Decision:** an installation may open a public "Sign up with Google".
It is off by default and turned on by a platform administrator. A person
with a verified Google account that belongs to no one creates a trial
company and becomes its `TENANT_ADMIN` in one step. A trial lasts 14 days
with 5 extensions and 2 concurrent calls inside the licence, cannot
reach paid or international destinations or add trunks until a platform
administrator approves, and is suspended (data kept) when it ends.

**What it supersedes:** only the "No self-signup" bullet of D-67 and the
"Sign-in never creates a person" bullet of D-83, and only for the
sign-up path. Every other rule of D-67 and D-83 stands: Google
**sign-in**, invitation and account linking are unchanged, and nothing
is ever linked by matching email.

**The decisions taken (from the change's design):**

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

**Owner answers (2026-12-28, proposal.md):** OA-1: the purge of an
expired trial deletes its data (extensions, calls, recordings, people)
and keeps its audit entries pseudonymised (personal fields replaced by a
keyed hash, so the chain stays tamper-evident); the purge itself is
tenant offboarding's. OA-2: placeholder terms and privacy pages on UAT;
production sign-up stays off until the owner supplies the real URLs.
OA-3: decided at production; the production licence must leave room
under `MaxTenants` before sign-up is switched on there (UAT's licence has
no tenant limit).
---

**D-112 · Call control: the owner's answers to OQ-1 to OQ-7 (owner,
2026-12-31; call-control proposal).**

The owner asked for the industry-standard choice of a 2026 PBX or UC
system (Teams Phone, Zoom Phone, RingCentral, Webex Calling, 3CX,
Genesys) on each open question:

1. A consult leg or an added conference party takes one licence channel
   while it is live (AtsaPBX licenses channels, as 3CX does). It does not
   count against a trial's concurrent-call limit, which counts calls.
   Emergency targets are exempt from both.
2. An unanswered blind transfer follows the target's own no-answer rule;
   with none, it rings the transferor back for 20 s, then announces and
   ends.
3. An ad-hoc conference holds 3 parties by default
   (`ATSAPBX_CONFERENCE_ADHOC_MAX`, 3–5). Larger groups are conference
   rooms.
4. Two external parties may stay bridged (transfer to my mobile), under
   the transferor's outbound class (D-82), the fraud guard (D-85) and the
   trial block (D-111).
5. No forced maximum hold; a reminder tone every 120 s
   (`ATSAPBX_HOLD_REMINDER`, 0 turns it off).
6. No in-call DTMF transfer codes in R1.0.
7. **Changed from the recommendation:** in R1.0 only a call's own parties
   may control it, a supervisor or tenant administrator included; there
   is no `call.control.any`. Supervisor take-over comes with
   `pbx-supervision`, scoped to the supervisor's queues and audited
   (least privilege, as Genesys, Five9 and Teams call queues do).

**D-113 · CrowdSec never bans Cameroonian addresses for web scenarios
(owner, 2027-01-02).**

The owner, testers and first customers are in Cameroon. A Playwright run
that hit failed sign-ins tripped `LePresidente/http-generic-403-bf` and
banned the owner's home address for 4 hours, cutting off the console,
SSH and ping. A postoverflow allowlist now drops any ban on a CM address
for a non-SSH scenario (`bootstrap.sh`; host-wide, as CrowdSec is). SSH
brute force stays banned everywhere. *Trade-off:* an attacker on a
Cameroonian address can keep guessing console passwords without a
firewall ban; the app's own sign-in throttle and generic refusal still
apply.

**D-114 · Predictive pacing and answering-machine detection join the
MVP, switched on per campaign once power dialling has data (owner,
2027-01-02).** *Amends D-27 and D-45.*

The owner wants the dialer features that sell call-centre platforms
(VICIdial, Five9, Amazon Connect) in the MVP, not R2. Predictive pacing
(LLD-06 §6.5: the binomial expected-abandon model with feedback, its
floors and ceilings, and the in-repo discrete-event simulator) and
automatic answering-machine detection (LLD-06 §6.8) are built and
fully tested in the MVP. D-27's reasoning still holds as a *run-time*
rule: a campaign may use PREDICTIVE only after the power loop has
produced `abandon_min_sample` answers, and the pacer already falls back
to power-1.0 below that sample. The order of work stays compliance, then
campaigns with preview and power, then AMD, then predictive.
*Trade-off:* more work before R1.0; accepted for the MVP.

**D-115 · No VICIdial code; its behaviour only (owner, 2027-01-02).**

VICIdial is published under a copyleft licence. Copying or porting its
code into AtsaPBX, a product sold with licence keys, could oblige
publishing AtsaPBX's source. It is also Perl/PHP/MySQL with logic in
dialplan scripts and cron jobs, which does not fit the Go/Postgres/ARI
architecture. AtsaPBX adopts VICIdial's proven *behaviour and concepts*
(hopper, dial level, adaptive pacing, list mix, recycling, drop seconds
and the safe-harbour message, pause codes), as LLD-06 §2 already does,
and implements them cleanly. The same rule applies to other
copyleft call-centre code.

**D-116 · MVP first: production readiness parked, finish before
starting, two tracks, automated UAT testing (owner, 2027-01-02).**

1. **MVP first.** The goal is a working, demonstrable MVP on the cloud
   UAT. `prod-readiness` slices 3-9 are parked, and a slice is reopened
   only when the MVP truly needs it. Every design keeps the production
   patterns (OpenBao secrets, re-appliable migrations, settings in
   configuration), so converting to production is configuration work,
   not a rewrite.
2. **Finish before starting.** At most one coding change and one design
   change are in progress at a time. A new change starts only when the
   current one is 100% done and merged.
3. **Two tracks.** Track A (coding; Claude and Antigravity take turns,
   each reviewing the other) and Track B (design: docs and OpenSpec
   proposals only) run in parallel. The order is in WORKBOARD.md and
   HANDOFF.md §1.
4. **Automated testing on UAT replaces human testers.** A
   `uat-e2e-automation` change adds software test phones and a carrier
   simulator to the UAT stack (their own compose profile and test
   tenant, credentials in OpenBao) and a scheduled job running the Go
   e2e and Playwright suites against UAT. Gates that need a live call
   close through it.
5. **`recording-store-s3` moves to production readiness.** The owner's
   approval of minio-go and the MinIO image (2026-12-27) stands, but the
   change is not started (0 of 17 tasks), so it is parked with
   `prod-readiness`. The MVP keeps the `local` encrypted recording
   store.
6. **Call control is approved** as proposed in PR #78 with the answers
   in D-112; it is built at step 4 of the order.

## Known and accepted limitations

- A call already in progress on a failed carrier route cannot be moved. External
  limitation, stated openly in service commitments, never presented as something
  the platform can do.
- Active calls on a lost media node end, unless call preservation is separately
  funded.
- The platform terminates media encryption when translating between browser and
  telephone network — that is what makes recording, compliance and quality
  measurement possible. **We are not end-to-end encrypted from browser to phone
  number and must never be sold as such.**
- Managed cloud competitors genuinely win on ease of operation. That is the
  trade a partner makes in exchange for owning the platform and the margin.
