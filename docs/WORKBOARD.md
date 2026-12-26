# Workboard: who is working on what

Claim a change here **before** starting it, and delete your row when its PR
is merged. Rules: [COLLABORATION.md](COLLABORATION.md).

## Active claims

| Change / fix | Agent | Branch | Migrations reserved | Contract files touched | Status |
|---|---|---|---|---|---|
| `pbx-queues` | Claude Code | `change/pbx-queues` | 0032 (agents), 0033 (queues), 0034 (queue entries), 0035 (queue events) | `api/proto/atsapbx/v1/pbx.proto` (agent, queue and queue-status RPCs) | Slices 1 (#6) merged; slice 2 PR #7 awaiting review; slice 3 E pending consent; slice 4 built, gate pending consent; slice 5 in progress (30/37) |
| `agent-collaboration-enforcement` | Antigravity | `fix/agent-collaboration-enforcement` | none | none (agent prompts, skills, collab check script) | PR #4 open — awaiting review |
| `collab-ci-workflow` | Antigravity | `fix/collab-ci-workflow` | none | none (`.github/workflows/collab-checks.yml`) | PR #5 open — awaiting review |

## Task locks

Lock a task here before starting it; delete the row when its commit is
pushed. Procedure: [COLLABORATION.md §2a](COLLABORATION.md#2a-task-locks-one-agent-per-task).
This file is the only one any agent may push straight to `develop`.

| Task | Agent | Branch | Locked at (UTC) | State |
|---|---|---|---|---|
| `pbx-queues` 3.7 (slice-3 gate) | Claude Code | `change/pbx-queues` | 2026-12-26T22:30Z | E pending owner consent |
| `pbx-queues` 4.4 (slice-4 gate) | Claude Code | `change/pbx-queues` | 2026-12-27T03:00Z | E written; E pending owner consent |
| `pbx-queues` 5.1–5.2 (GetQueueLive backend, console status panel) | Claude Code | `change/pbx-queues` | 2026-12-27T04:00Z | in progress |

## Next free numbers

- Next free migration number: **0036** (after the reservations above).
- Highest migration on `develop`: see `ls api/migrations | tail -1`.

## Open changes nobody has claimed

See [HANDOFF.md](HANDOFF.md) §1 for the ordered list. Unclaimed and ready:

- **Good first pick for another agent:** `ivr-menu-shortcuts` (D-104: "Repeat this menu" / "Back" editor
  shortcuts compiling to goto; optional direct-dial allow list). Small;
  touches `pbx.proto` (menu fields) and the console flow editor. Not yet
  proposed.
- The `reporting-cdr-ledger` refactor (D-92), before the R1.0 gate.
