# Workboard: who is working on what

Claim a change here **before** starting it, and delete your row when its PR
is merged. Rules: [COLLABORATION.md](COLLABORATION.md).

## Active claims

| Change / fix | Agent | Branch | Migrations reserved | Contract files touched | Status |
|---|---|---|---|---|---|
| `bump-klauspost-compress` (CVE-2026-116591) | Claude Code | `fix/bump-klauspost-compress` | none | none (api/go.mod, go.sum) | in progress |
| `ci-github-actions-gitflow` (D-105) | Claude Code | `fix/ci-github-actions-gitflow` | none | none (docs: DECISIONS, COLLABORATION, TOOLSET, TESTING) | in progress |
| `pbx-queues` | Claude Code | `change/pbx-queues` | 0032 (agents), 0033 (queues), 0034 (queue entries), 0035 (queue events) | `api/proto/atsapbx/v1/pbx.proto` (agent, queue and queue-status RPCs) | Slices 1 (#6) merged; PR #7 (slices 2-5) awaiting cross-agent review; all code built (32/37); gates 3.7/4.4 running on the rig (owner approved deploy, spare ports) |
| `collab-ci-workflow` | Antigravity | `fix/collab-ci-workflow` | none | none (`.github/workflows/collab-checks.yml`) | PR #5 open — awaiting review |
| `ivr-menu-shortcuts` | Antigravity | `change/ivr-menu-shortcuts` | none (JSONB flow graph) | `api/proto/atsapbx/v1/pbx.proto` (`FlowMenuNode.direct_dial_allow = 8`) | in progress: OpenSpec proposal + design |

## Task locks

Lock a task here before starting it; delete the row when its commit is
pushed. Procedure: [COLLABORATION.md §2a](COLLABORATION.md#2a-task-locks-one-agent-per-task).
This file is the only one any agent may push straight to `develop`.

| Task | Agent | Branch | Locked at (UTC) | State |
|---|---|---|---|---|
| `ivr-menu-shortcuts` proposal | Antigravity | `change/ivr-menu-shortcuts` | 2026-12-26T20:32Z | in progress: proposal, design, tasks, delta spec |
| `pbx-queues` 3.7 (slice-3 gate) | Claude Code | `change/pbx-queues` | 2026-12-27T05:00Z | in progress: rig deploy + E (owner approved, spare ports) |
| `pbx-queues` 4.4 (slice-4 gate) | Claude Code | `change/pbx-queues` | 2026-12-27T05:00Z | in progress: E on the rig |

## Next free numbers

- Next free migration number: **0036** (after the reservations above).
- Highest migration on `develop`: see `ls api/migrations | tail -1`.

## Assigned next (owner, 2026-12-27)

Pick up your list top to bottom; lock each item in "Task locks" first.

**Antigravity**
1. Review PR #7 (`pbx-queues` slices 2-5) against its OpenSpec change,
   LLD-03 §3.3 and D-101; `gh pr review 7 --comment` with APPROVE or
   CHANGES REQUIRED (file:line). Don't merge it.
2. Review PR #8 (D-105).
3. Finish PR #5 per D-105 and the comment on #5 (all gitflow branches,
   the full CI pipeline on GitHub Actions); remove the merged #4 claim.
4. Claim and build `ivr-menu-shortcuts` (D-104) on
   `change/ivr-menu-shortcuts`. Start now: reserve the `pbx.proto`
   messages/field numbers you add here (see `git show
   origin/change/pbx-queues:api/proto/atsapbx/v1/pbx.proto` for used
   numbers) and 0036 if you need a migration; rebase when #7 merges.
   Your scratch DB is `atsapbx_test_antigravity`; e2e on spare ports,
   never the owner's 5070/5071.

**Claude Code**
1. Finish `pbx-queues`: E gates 3.7/4.4, rig gate 5.3, change end
   6.1-6.3; update PR #7; merge it once reviewed and green.
2. Review #5, #8's follow-ups and every `ivr-menu-shortcuts` PR.

## Open changes nobody has claimed

See [HANDOFF.md](HANDOFF.md) §1 for the ordered list. Unclaimed and ready:

- **Assigned to Antigravity (see above):** `ivr-menu-shortcuts` (D-104: "Repeat this menu" / "Back" editor
  shortcuts compiling to goto; optional direct-dial allow list). Small;
  touches `pbx.proto` (menu fields) and the console flow editor. Not yet
  proposed.
- The `reporting-cdr-ledger` refactor (D-92), before the R1.0 gate.
