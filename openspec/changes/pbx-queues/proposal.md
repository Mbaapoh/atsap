# Queues: ACD queues, agents and their state, and the `queue` destination


## Ownership

- Owner: Claude Code. Branch: `change/pbx-queues` (from `develop` at
  `5c2b458`), merged into `develop` by PR per slice gate or at the change
  end (docs/COLLABORATION.md).
- Migrations reserved: 0032 (agents, committed on `develop` before the
  branch rules), 0033 (queues), 0034 (queue entries, routing hops), 0035
  (queue events). Next free for others: 0036.
- Contract files: `api/proto/atsapbx/v1/pbx.proto` (agent, queue and
  queue-status RPCs).

## Why

PRD EPIC-03 puts "queues with basic distribution, position announcements
and callback" in R1.0 (§5.1; BRD FBR-R1-01, FBR-R1-06 department routing;
US-03.9, US-10.9, AC-10.5 "extensions, trunk, IVR, **queue**, recording
policy configured entirely through this console"). Today a call can
reach an extension, another flow, an external number or hang-up; there
are no queues and no agents. D-91 reserved `queue` as a flow destination
kind so this change adds a kind, not a flow migration. HANDOFF §1 makes
`pbx-queues` the next work. The design source is LLD-03 §3.1.1 (agents)
and §3.3–§3.3.2, §3.3.4–§3.3.5 (queues), with LLD-01 §23.1 for the
telephony media.

## What Changes

- **Agents (LLD-03 §3.1.1, IC-03).** A member of a queue has one agent
  profile with one global state: `LoggedOut`, `Ready`, `Reserved`,
  `Busy`, `WrapUp`, `NotReady(reason)`. Agents log in from the console at
  an extension they own (D-87) that has a registered device, go Ready or
  Not ready with a reason, and finish wrap-up early. Logout or Not ready
  during a call is stored as pending (INV-03). Two missed offers set the
  agent to `NotReady(missed)`. A device offline for 60 s sets
  `NotReady(offline)`. Reason codes are a tenant catalogue (five seeded,
  up to 30). Reservation is a conditional row update, so an agent is held
  by one offer at a time (the IC-10 contract the dialler reuses later).
- **Queues (LLD-03 §3.3, IC-01, IC-02).** Tenant-owned queues with
  members (penalty tier 0–9, position, enabled), six R1.0 strategies
  inside penalty tiers (`ring_all`, `longest_idle` (default),
  `round_robin`, `fewest_calls`, `linear`, `random`), ring time, retry,
  wrap-up, autopause, queue weight, caller priority, and an agent who is
  already on a call is not offered another (`ring_in_use` off by default).
- **The `queue` destination kind is enabled** in the flow destination
  registry. Its reference is `{queue_id, priority}`. Publish refuses a
  missing, disabled or other-tenant queue, and deleting a queue an active
  revision uses is refused (D-91 D7 extended). A DID reaches a queue
  through a flow, as it reaches every other destination today.
- **Waiting (LLD-03 §3.3.1, LLD-01 §23.1).** The caller is answered,
  hears the queue's join prompt (if set) and then music on hold (MOH) in a
  holding bridge. Position is announced 15 s after joining and then at the
  configured interval, with the expected wait when it can be estimated
  (five or more recent samples). The first agent to answer is bridged
  with the caller in the call's main bridge (D-99). The other legs stop
  without counting as missed.
- **No caller waits without a defined end (LLD-03 §3.3.2, IC-04).** Every
  queue requires an overflow destination. The rules are:
  - after the maximum wait, the caller goes to the overflow destination;
  - with no agent logged in at join, or after a grace period, the caller
    goes to the no-agents destination;
  - when the queue is full, the caller goes to the full destination, or
    hears busy (SIP 486 before answer).
  Destinations are the D-91 kinds already shipped, including another
  queue. A queue that overflows to itself, or a cycle of overflows, is
  refused at save.
- **Durable, single-owner dispatch.** Live entries are rows. One
  dispatcher per queue holds a Postgres session advisory lock and is woken
  by `LISTEN acd_wake`, with a 1 s safety tick. An expired reservation is
  swept back to `Ready`. On app restart the calls end as they do today
  (FL-04), and recovery closes their entries as `lost`.
- **Queue event log (LLD-03 §3.3.5).** `queue_events` is an append-only
  log (the `queue_log` equivalent, monthly partitions, INSERT-only grant)
  that later reporting reads.
- **Queue status.** `GetQueueLive` returns a unary snapshot of one queue:
  how many are waiting, the longest wait, agents by state, and the entries.
  The console polls it on the Queues screen.
- **API first, then console.** New `PbxService` RPCs for agents, reason
  codes, queues, members and the snapshot; proto, OpenAPI, TS clients and
  `docs/API.md`. In the console: an **Agent** page (state picker, pending
  badge, wrap-up countdown), a **Queues** screen (form, members, status)
  and **Queue** in the flow destination picker. Each is offered by role
  (AC-10.8).
- **Permissions** added to identity's `DefaultPermissions` (LLD-03 §3.3):
  - `pbx.agent.self` for AGENT and SUPERVISOR;
  - `pbx.queue.read` for SUPERVISOR;
  - `pbx.queue.write` and `pbx.agent.manage` for TENANT_ADMIN, through
    its wildcard.

## Owner questions (decided: D-104, 2026-12-26)

**All four are decided: option (a) of each, per
[D-104](../../../docs/DECISIONS.md) (owner instruction 2026-12-26). No task
is blocked.** The options are kept below as the record.

- **OQ-1 (DECIDED, option (a), D-104): change scope and order (HANDOFF §1 against LLD-03 §12).**
  HANDOFF says `pbx-queues` brings ACD queues, agents and hot-desk.
  LLD-03 §12 and §3.3.6 split the work into `pbx-agents` and then
  `pbx-queues`. Both come after `pbx-presence` and `pbx-hot-desk`, and
  hot-desk comes after `pbx-voicemail` (the shared phone PIN). None of
  these is built. Options:
  - **(a, recommended)** this change carries agents and queues together.
    Agents log in from the console only (`*45`/`*46` wait for the §3.13
    feature codes). Hot-desk stays a separate change (US-03.4). The
    "agent already on a call" check reads telephony's live calls instead
    of the presence hub.
  - (b) Two changes, `pbx-agents` then `pbx-queues`, with the same
    substitutions.
  - (c) Follow LLD-03 §12 strictly: presence, hot-desk and voicemail
    come first, and queues later.

  Blocks: every task from 1.1.
- **OQ-2 (DECIDED, option (a), D-104): telephony prerequisite (LLD-01 §24 handoff item 8).** LLD-01
  delivers queue media after `telephony-call-control` items 1–2, which
  bring the Participant `OnHold(queue)` state, the
  `hold_origin` column (LLD-01's provisional 0032), `InboundRouter.Continue` and the Program runner. HANDOFF
  §1 row 4 says the owner has not yet ordered call control. Options:
  - **(a, recommended)** this change builds only the queue media it needs,
    as design D4 describes. The caller's Participant keeps its current
    state, and overflow reuses the IVR session's resolution instead of
    `Continue`. `telephony-call-control` later moves queue media onto its
    model.
  - (b) Order and deliver `telephony-call-control` items 1–2 first.

  Blocks: tasks 3.3 onward.
- **OQ-3 (DECIDED, option (a), D-104): composite foreign keys to identity's `principals` (A24).**
  `agents` should reference `(tenant_id, principal_id)` (INV-10). That
  needs `UNIQUE (tenant_id, id)` on identity's table, which is a
  cross-context schema change. Options:
  - **(a)** accept A24: migration 0032 adds the key idempotently (the
    LLD-03 rule);
  - (b) identity ships the key in its own migration first, and this
    change's numbers move up by one;
  - (c) follow the 0022 `extension_assignments` precedent: no foreign key
    to `principals`. The application checks the membership through
    `PrincipalReader`, and the profile is removed when the membership is
    deleted (that hook is still undesigned, OPEN-DECISIONS §4).

  Blocks: task 1.2.
- **OQ-4 (DECIDED, option (a), D-104): PRD acceptance criterion for US-03.9 (A17 / LLD-03 OD-7).**
  US-03.9 has no AC. Options:
  - **(a, recommended)** add LLD-03 OD-7's text as AC-03.18;
  - (b) the owner words it differently;
  - (c) no AC; acceptance judges US-03.9 and AC-10.5 only.

  The inbound disposition half of A17 (US-03.18 / AC-03.19) is out of
  scope either way. Blocks: the acceptance verdict (task 6.2) and the PRD
  edit. Implementation does not depend on it.

Non-blocking, noted: tenant MOH classes (A22) are not needed. Queues use
the installation `default` class until `pbx-moh-classes`, which is the
LLD's own rule. SPIKE-Q2 and SPIKE-Q3 (OPEN-DECISIONS §3) have not run;
they are tasks 0.2 and 0.3, and design D4 states the fallback for each.

## Impact

- **Specs:**
  - a new capability, `pbx-core/queues`;
  - `pbx-core/call-flows` changes three requirements: the `queue` kind is
    enabled, publish validates a queue reference, and the delete guard
    covers queues.
- **Database:** migrations take the next free numbers (D-100) in task
  order:
  - 0032 `agents`, `agent_reason_codes`, `tenant_agent_settings`;
  - 0033 `queues`, `queue_members`;
  - 0034 `queue_entries`;
  - 0035 `queue_events`.

  All have RLS and composite foreign keys. LLD-03's provisional labels
  0045–0048 are updated in the same change. Under OQ-3 option (b), not taken, every
  number moves up by one.
- **Code:**
  - `pbx/domain` (pure): agent state machine, strategies, dispatch plan,
    entry state machine, wait estimate, announcements and join rules.
  - `pbx/application`: AgentService, QueueService, Dispatcher, sweeper and
    the QueueOutcome implementation.
  - `pbx/postgres`: stores and the reservation SQL.
  - `telephony`: the `QueueMedia` and `QueueOutcome` ports, a queue branch
    in `IVRResolution`, and MOH and explicit-id originate on
    `MediaGateway`. Telephony never imports pbx; pbx implements
    telephony's ports.
  - `identity`: four rows in `DefaultPermissions`.
  - Proto, OpenAPI and TS clients.
  - Console: the `features/agent` and `features/queues` screens.
- **Decisions:** implements LLD-03 §3.1.1 and §3.3 within D-91 (a kind,
  not a migration), D-87 (login at an owned extension), D-99 (main bridge
  never replaced), D-47 (no dialplan; ARI only), D-56 (no Redis), D-100
  (migration numbers) and D-103 (axe on B and R). It re-decides nothing.

## Out of scope (deferred, with where it goes)

- **Queue callback** (AC-03.17, IC-05): `pbx-queue-callback`, after this
  change and `pbx-number-inventory`. AC-03.17 stays open.
- **Hot-desking** (US-03.4, PB-20; no AC, A23): `pbx-hot-desk`. US-03.4
  stays unmet.
- **Phone feature codes** `*45`/`*46` and reason digits: they need the
  §3.13 feature-code table (`pbx-extension-routing`).
- **Live supervision and live streaming:** `StreamQueueLive`, the LiveHub,
  supervisor scoping (`queue_supervisors`), force-state by a SUPERVISOR,
  listen/whisper/barge (AC-16.1–16.2). These go to `pbx-supervision`.
  Wallboards and the one-screen workspace (US-16.1, AC-16.3–16.4) are R2.
- **Queue statistics** (service level %, abandon rate, AHT reports): PRD
  §12 lists abandonment rate as an R2 metric. The raw `queue_events` log
  ships now; the figures come with LLD-09 reporting.
- **Skills routing, penalty escalation, `weighted_random`, blended agents**
  (IC-02 skills, IC-10): R2.
- **Inbound disposition** (US-03.18 / AC-03.19, A17): not approved.
- **Tenant MOH classes, recording consent before bridging (BR-03):**
  `pbx-moh-classes` and the recording change. No queue records until then.
- **Ring groups as an overflow target** (AC-03.14 reachability): ring
  groups do not exist yet. `pbx-ring-groups` adds the kind, and queue
  overflow accepts it with no change here.
- **A DID routed straight to a queue without a flow:** not needed, because
  a one-node flow does it.
