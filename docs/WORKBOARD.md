# Workboard: who is working on what

Claim a change here **before** starting it, and delete your row when its PR
is merged. Rules: [COLLABORATION.md](COLLABORATION.md).

## Active claims

| Change / fix | Agent | Branch | Migrations reserved | Contract files touched | Status |
|---|---|---|---|---|---|
| `pbx-voicemail` | Claude Code | `change/pbx-voicemail` | 0036 (mailboxes), 0037 (tenant keys, hand-off journal), 0038 (messages) | `api/proto/atsapbx/v1/pbx.proto` (new Voicemail* messages and RPCs only; not FlowMenuNode) | draft PR #11 (proposal approved); 6/46 ticked; D-106/D-107 merged (`c6d3712`); 1.2–1.5 pushed (`ebd2598`), awaiting CI; next slice 2 (`2.0c`–`2.6`) |
| `recording-store-s3` | Claude Code | `change/recording-store-s3` | 0039 (tenant buckets, reserved) | none yet (BYO-bucket RPCs added by its own contract task) | draft PR #12 (proposal approved); minio-go v7 + MinIO image approved by the owner 2026-12-27; starts after pbx-voicemail slice 2 |
| `ivr-menu-shortcuts` | Antigravity | `change/ivr-menu-shortcuts` | none (JSONB flow graph) | `api/proto/atsapbx/v1/pbx.proto` (`FlowMenuNode.direct_dial_allow = 8`) | proposal approved (PR #9); implementing Slice 1 |

## Task locks

Lock a task here before starting it; delete the row when its commit is
pushed. Procedure: [COLLABORATION.md §2a](COLLABORATION.md#2a-task-locks-one-agent-per-task).
This file is the only one any agent may push straight to `develop`.

| Task | Agent | Branch | Locked at (UTC) | State |
|---|---|---|---|---|
| `pbx-voicemail` 2.0c (recordingstore ports, contract suite, archtest, depguard) | Antigravity | `change/pbx-voicemail` | 2026-12-27T20:11Z | in progress |

## Next free numbers

- Next free migration number: **0040** (0036-0038 `pbx-voicemail`, 0039 `recording-store-s3`) (after the reservations above).
- Highest migration on `develop`: see `ls api/migrations | tail -1`.

## Assigned next (owner, 2026-12-27)

Pick up your list top to bottom; lock each item in "Task locks" first.

**Antigravity**
00. ~~CI flake fix (`fix/` branch, claim it here first): the image job builds
    Asterisk with `--with-pjproject-bundled`, which downloads pjproject at
    configure time and failed once on PR #11 (run 52081382784). Pre-fetch
    the pjproject tarball in its own cached Docker layer (pin version and
    sha256) or point Asterisk's `--with-download-cache` at a cached dir, so
    a network blip cannot fail the image build.~~ Done: merged in PR #14
    (`1821f54`); D-107 cleanup merged in PR #13 (`5d95bff`).
0. Review the proposals in draft PR #11 (`pbx-voicemail`) and #12
   (`recording-store-s3`); `gh pr review --comment` APPROVE or CHANGES
   REQUIRED. Then keep building `ivr-menu-shortcuts` (#9 approved at
   f597d33), one commit per task.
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

**Claude Code** (near its weekly limit: light tasks only — reviews of
Antigravity's PRs, merges, workboard)
0. `pbx-voicemail` slice 1 is paused; resume from `change/pbx-voicemail-slice1`
   when capacity returns (or hand it over by arrangement).
1. ~~Finish `pbx-queues`~~ done: archived 2026-12-27, merged in #7
   (378c4d1). Open: the owner's handset UAT (`docs/uat/queues.md`).
2. Review #5 and every `ivr-menu-shortcuts` PR; then pick the next
   change from HANDOFF.md §1.

## Open changes nobody has claimed

See [HANDOFF.md](HANDOFF.md) §1 for the ordered list. Unclaimed and ready:

- **Assigned to Antigravity (see above):** `ivr-menu-shortcuts` (D-104: "Repeat this menu" / "Back" editor
  shortcuts compiling to goto; optional direct-dial allow list). Small;
  touches `pbx.proto` (menu fields) and the console flow editor. Not yet
  proposed.
- The `reporting-cdr-ledger` refactor (D-92), before the R1.0 gate.
