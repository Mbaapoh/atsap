# Design — IVR flow graph

Context: D-91, LLD-03 §3.2.1, PRIOR-ART (IVR rows). Read those first.

## D1. A revision is a graph of five node kinds

```text
RevisionV2 { schema_version: 2, entry: NodeID, nodes: map[NodeID]Node }
schedule { schedule_id, open: NodeID, closed: NodeID, holiday?: NodeID }
menu     { prompt, timeout_s (1–60, default 5), retries (0–5, default 2),
           options: map[key]NodeID  key ∈ 0–9 * #,
           direct_dial: bool, no_input?: NodeID, invalid?: NodeID }
play     { prompt, next: NodeID }
goto     { destination: Destination }
hangup   { reason }
```

NodeIDs are short strings unique within a revision. The graph is stored
whole as `graph JSONB` on the immutable revision row, and nodes are never
shared between revisions. Five kinds cover FBR-R1-06; a new behaviour is a
new kind, never a generic scripting node.

**Rejected:** one table per module, linked by goto strings (the FreePBX
style), because the builder and the API would have to reassemble a graph.
**Rejected:** a general workflow engine, which is more than R1.0 needs.

## D2. Destination is a value type shared with future contexts

`Destination {kind, ref}`. This section is the single list of kinds.

- **In scope (this change):** `extension`, `flow`, `external` and `hangup`.
  `extension` is today's only kind and stays; the other three are new.
- **Reserved, out of scope:** `queue`, `ring_group`, `voicemail`,
  `voicemail_main`, `conference` and `park_lot` (LLD-03 §3.2.1), and
  `ai_agent` (R2, D-96). The domain knows these names so a revision that
  uses one is refused at publish as "not yet available" rather than as
  unknown. Each is enabled by the change that ships it.

A kind is enabled by a registry the application layer fills at start-up:
`pbx-queues` registers `queue` and its resolver, with no migration. A `flow` destination
enters another flow's **active** revision at that flow's entry node; it
counts toward the depth limit and must not form a cycle.

## D3. The interpreter is pure

`Step(rev, node, event, now, calendar) -> (next NodeID, []Command)`. The
events are Entered, Digit(k), Timeout and PlaybackFailed. The commands are
Answer, Play(prompt), StartTimer(s), StopPlayback, Route(Destination) and
Hangup(reason). The interpreter does no I/O. Telephony's IVR session holds
`(revision, node, attempts)` per channel and executes the commands over ARI,
as D-90 does today. The revision is loaded once when the call enters the
flow (and once per `flow` hop) and pinned for the call: a publish or
rollback during the call does not change it, and the next call reads the
newly active revision (AC-03.8). Unit tests cover the interpreter with no
Asterisk.

Defence in depth: if a step cannot be routed at call time (a target
removed after publish despite D7, or a v1 row with an empty branch), the
session ends the call with a stated reason (`ivr_unroutable`) rather than
leaving it silent. Publish validation (D6) makes this unreachable for a
valid v2 revision.

As built (task 1.2): two more events, PlaybackFinished (moves a play node
on) and RouteFailed (a failed goto lookup ends the call `ivr_unroutable`).
There is no stop-timer command: the session cancels its timer on every
step. Answer is emitted on entry before the first prompt only. A hangup
reason is kept only if it is a short snake_case code
(`^[a-z][a-z0-9_]{0,31}$`), otherwise `ivr_hangup`, so call records carry
stable codes, never author free text. An empty closed branch now hangs up
`ivr_unroutable` rather than being refused at routing (publish refuses it,
D6); entering a flow through a goto emits Answer again, which the session
(1.5) must skip on an answered channel.

As built (task 4.1): Step carries the attempts count, `Step(rev, node,
attempts, event, now, calendar) -> (node, attempts, commands)`, and so
does the telephony port (`IVRFlow.Step(node, attempts, event, now)`). The
session holds attempts, passes it to every step and stores what comes
back; a PlaybackFinished the menu ignores leaves it as it was. No-input
and invalid input share one count per menu visit: while attempts <
Retries the miss re-prompts with [StopPlayback, Play, StartTimer] and
returns attempts+1; the miss that exhausts the retries takes its own
branch (no-input or invalid), or ends the call `ivr_no_input` /
`ivr_invalid_input`. A matched key never counts. The count is 0 whenever
the call enters or leaves a node, including a flow hop. Retries 0 (every
converted v1 menu) is today's behaviour.

## D4. Schedules in a time zone

`ivr_schedules {id, tenant_id, name, time_zone, ranges JSONB
[{weekday 0–6, start_minute, end_minute}], override, override_until}`.
`tenants.time_zone` defaults to `UTC` and the console asks for it.
Evaluation converts `now` into the schedule's zone with Go's `time`
package; DST is handled by the zone database. A range with end < start
crosses midnight into the next weekday. A holiday matches the tenant's
holiday calendar on the **local** date. The override is one of `none`,
`open`, `closed`, `open_until_next` or `closed_until_next`; the "until
next" forms clear themselves at the next scheduled transition. Every
override change is audited.

## D5. Migration: convert on read, never rewrite

Migration 0026 adds `schema_version INT NOT NULL DEFAULT 1` and
`graph JSONB` to `ivr_flow_versions`. A v1 row is converted on load:
- a `schedule` node over a synthetic schedule built from the row's UTC
  window, applied to **all seven days**, which preserves today's behaviour
  exactly;
- then a `menu` node (if the row has a menu) or a `goto` to the open
  extension;
- then `goto` nodes for every extension the row names.

A published revision is immutable, so rollback to a v1 revision behaves
exactly as before. New publishes write v2 (`schema_version = 2` with the
graph). As built (task 1.4), they also write the v1 columns from the
converted request until tasks 1.5 and 3.3 land: telephony still routes on
the v1 config until 1.5, and the 0026 down migration relies on those
columns. When 3.3 admits graph-only publishes, the NOT NULL v1 columns
(`business_start_minute`, `business_end_minute`) need placeholders or a
migration relaxing them. The v1 request fields on
`PublishFlow` are accepted for one release and translated the same way;
OpenAPI marks them deprecated.

As built (task 3.3): `CreateFlow` and `PublishFlow` take a `graph` or the
deprecated `config` (exactly one); the API translates a `config` into its
graph (`domain.TranslateV1Request`) and passes the v1 config down beside
it, so the use case validates the graph only. Migration 0029 makes
`business_start_minute`/`business_end_minute` nullable, with a check that
a v1 row (`schema_version = 1`) keeps them; its down migration gives a
graph-only row the placeholder window 0-0. A revision published from a
`graph` is graph-only (no v1 columns). A revision published from a v1
`config` is stored with both, as task 1.4 did: schema_version 2, the
graph, and the v1 columns, so its `config` round-trips through Get, List
and ListFlowVersions; the current console reads and republishes `config`,
and without them a newly published flow would show empty and a republish
would drop its menu (console-review-fixes). Responses carry `graph`, and
`config` whenever the revision has v1 columns. The console moves to
`graph` in task 3.4, which should then stop sending `config`; the v1
columns are kept for v1-origin revisions until then.

## D6. Validation at publish

The publish is refused when:
- the entry is missing;
- a menu has no prompt (kept from D-90);
- a node is unreachable from the entry;
- a node is a dead end: it has no next step and is not a `goto` or
  `hangup` (a `schedule` without `open` or `closed`, a `play` without
  `next`, a menu option with no node). A schedule's `holiday` branch is
  optional because it falls back to `closed`; a menu's `no_input` and
  `invalid` are optional because they end with a stated reason (D8);
- an option points to a missing node;
- a cycle can be taken without caller input (a menu with a digit option
  back to itself or an ancestor is allowed, since it needs input);
- menu nesting is deeper than 5, counting `flow` hops;
- a destination kind is unknown or reserved (D2);
- an extension is missing;
- a `flow` reference is missing or has no active revision;
- an `external` number the tenant's outbound policy refuses;
- a schedule is missing;
- a `flow`, schedule or `extension` reference belongs to another tenant.

Every lookup runs inside the publishing tenant's RLS scope, so another
tenant's object is indistinguishable from a missing one and is refused as
"not found"; the refusal names the publishing tenant's node, never the
other tenant's object (INV-10). Each refusal names the node. The
structural rules are pure domain checks (task 1.1); the cross-aggregate
rules run in the application (task 3.1).

As built (task 3.1): one application `GraphValidator` runs at create,
publish and rollback (activation re-validates the target revision). It
applies the structural rules, menu limits (timeout 1–60 s, retries 0–5),
the destination registry and reference checks through each aggregate's
own store under RLS; a missing and a foreign reference read identically.
Flow-hop depth is memoized per flow within one validation and capped at a
fixed number of active-flow lookups (refused as too deep), so a tenant's
fan-out of flows cannot multiply the work. External numbers are screened
at publish against the fraud guard's blocked prefixes only.

**Open question (recorded, not decided):** the outbound class is a
per-extension setting (`Extension.Outbound`), and a flow has no caller
extension, so a tenant-wide "national only" rule for a flow's external
destination (acceptance S15) cannot be expressed today. Publish screens
blocked prefixes; dial time (D9) screens suspension and spend caps. A
tenant-level or per-flow outbound class needs an owner decision before it
is built.

## D7. Deletion guards: extensions, flows and schedules

`DeleteExtension` queries the **active** revisions of the tenant's flows
for a `goto extension` (or a menu default) naming the id. If any match, it
refuses with `FailedPrecondition` and lists the flow names. `DeleteFlow`
does the same for a `goto flow` naming the flow, and the schedule delete
does the same for a `schedule` node naming the schedule. A flow's own
active revision does not block its deletion. Inactive revisions do not
block; rolling back to one later is refused at activation, because
activation re-runs validation.

As built (tasks 5.1, 5.2): a delete locks its row `FOR UPDATE`, then
refuses while any flow's active revision references it (extension, flow
entered through a hop, schedule); a flow's own revision does not block its
deletion, and old revisions never block. Publish validation takes
`FOR KEY SHARE` on every extension, schedule and flow it references, so a
concurrent delete waits. KEY SHARE, not SHARE: SHARE also conflicts with
the plain `UPDATE ivr_flows` every publish makes to its own row, so two
publishes entering each other's flows deadlocked (found in review; test
`TestPublishFlow_MutualEntriesDoNotDeadlock`). A side effect is that
publish never blocks a plain edit of a schedule or extension, only its
deletion, which is what this rule protects. Refusals are
`FailedPrecondition` with fixed text and a Connect error detail
(`ExtensionInUse`, `FlowInUse`, `ScheduleInUse`) carrying the flow names.

## D8. Direct dial and re-prompt

With `direct_dial`, the session collects up to the tenant's extension
length (inter-digit timeout 2 s). A full extension number routes there; a
single key that matches an option routes immediately when no extension
starts with it. Otherwise it waits for the inter-digit timeout. Invalid
input or a timeout replays the prompt while `attempts < retries`, then
takes the fallback; a missing fallback hangs up with `ivr_no_input` or
`ivr_invalid_input`.

As built (task 4.2, API): `domain.Step` takes `Lookups` (the `Calendar`
plus a `Directory`: `MaxExtensionLength`, `HasExtensionPrefix`). pbx loads
the tenant's extension numbers under RLS when it pins a revision, and only
when a menu direct-dials (`ExtensionStore.ListNumbers`), so a flow without
one never reads them. The session holds the digits collected so far: the
interpreter's `Collect` command hands them out with a 2 s inter-digit
timer that replaces the menu's no-input timer (same generation guard), and
the next key or `InterDigitTimeout` hands them back in `Event.Collected`;
any other step clears them. Precedence: a digit 0-9 is collected while
some number starts with the digits so far, up to the longest number; a
single key that is also an option waits, and the option is taken if the
timer fires with only that key. `*` is always a key (option or invalid);
`#` is a key when first and ends the number otherwise. A collected number
no extension starts with is invalid input at once. A dialled number is
routed as the runtime-only `extension_number` kind (not in the registry,
so publish refuses it) with the call left at the menu and its attempts
unchanged; pbx resolves it by number under RLS at call time, so an absent
and a foreign number both fail as `ErrNotFound`, the session steps
`RouteFailed`, and the menu counts it as invalid input on the shared
attempts count.

## D9. External destinations are screened again at dial time

Publish screens an `external` number against the tenant's outbound class
and fraud guard (D6), but the policy, spend cap or tenant suspension can
change after publish. Telephony therefore places an `external` route
through the same placement path as any outbound call, which re-runs the
compliance and fraud checks on every dial (INV-09). A refusal there does
not dial; the call ends with a stated reason (`ivr_external_refused`).
Emergency calls (INV-01) are unaffected: they never pass through an
inbound flow.

## Corrected during apply: package layout (F5)

The pure, unit-tested pieces live in their own packages so the unit
coverage tier counts only what unit tests exercise (the F4 precedent):
`internal/pbx/ivrflow` holds the GraphValidator and the IVRFlow adapter
(imports pbx/domain, pbx/ports, telephony/ports only; covered by the
pbx-acl-boundary lint rule), and `internal/pbx/postgres/flowdoc` holds
the stored graph's JSON codec. `pbx/application` and `pbx/postgres` keep
only integration-tested code.

## Live proof

- **Interpreter and validator:** table-driven unit tests, including DST
  transitions, cross-midnight ranges and conversion of every v1 row shape.
- **Integration:** publish, rollback, the delete guards, schedule RLS,
  cross-tenant references refused as not found, and v1 rows read as v2.
- **E2e:** an inbound carrier call through a two-level flow on the rig.
- **UAT:** a real handset walks the two levels, direct-dials an extension
  and hits the re-prompt (`docs/uat/ivr-menu.md`, extended).
