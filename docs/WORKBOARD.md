# Workboard: who is working on what

Claim a change here **before** starting it, and delete your row when its PR
is merged. Rules: [COLLABORATION.md](COLLABORATION.md).

## Active claims

| Change / fix | Agent | Branch | Migrations reserved | Contract files touched | Status |
|---|---|---|---|---|---|
| `pbx-queues` | Claude Code | `change/pbx-queues` | 0032 (agents), 0033 (queues), 0034 (queue entries), 0035 (queue events) | `api/proto/atsapbx/v1/pbx.proto` (agent, queue and queue-status RPCs) | In progress (5/37) |

## Next free numbers

- Next free migration number: **0036** (after the reservations above).
- Highest migration on `develop`: see `ls api/migrations | tail -1`.

## Open changes nobody has claimed

See [HANDOFF.md](HANDOFF.md) §1 for the ordered list. Unclaimed and ready:

- `ivr-menu-shortcuts` (D-104: "Repeat this menu" / "Back" editor
  shortcuts compiling to goto; optional direct-dial allow list). Small;
  touches `pbx.proto` (menu fields) and the console flow editor. Not yet
  proposed.
- The `reporting-cdr-ledger` refactor (D-92), before the R1.0 gate.
