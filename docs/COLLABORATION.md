# Working together: several AI agents (and people) on one repo

This file is for every agent that works on AtsaPBX: Claude Code,
Antigravity, DeepSeek, or a person. Read [AGENTS.md](../AGENTS.md) and
[HANDOFF.md](HANDOFF.md) first; this file says how to share the repo,
the rig and the test databases without stepping on each other.

The short version: **one OpenSpec change = one feature branch = one pull
request into `develop`. Claim it with `scripts/openspec-claim.sh` (§2b), or
on the [workboard](WORKBOARD.md), before you start. Never commit straight to `develop` or `main`.**

## 1. Branches and pull requests

| Branch | Purpose | Base / PR target | Who writes to it |
|---|---|---|---|
| `main` | Release line (tagged `vX.Y.Z`) | — | Only the owner, by merging `release/*`, `hotfix/*`, or `develop` PRs |
| `develop` | Integration: every finished change lands here | `main` | Only through a merged PR (`--merge`, never squash) |
| `change/<openspec-change-name>` / `feature/<name>` | One OpenSpec change or feature, start to archive | From `develop` → PR into `develop` (helpers `change/<name>-<slice>` → `change/<name>`) | The agent that claimed the change |
| `feat/<openspec-change-id>` | One OpenSpec change claimed with `scripts/openspec-claim.sh` (§2b) | From `develop` → PR into `develop` | The agent in the change's lock file |
| `fix/<short-name>` / `bugfix/<short-name>` / `chore/<short-name>` | A small fix with no OpenSpec change (test, tooling, docs) | From `develop` → PR into `develop` | Whoever claimed it on the workboard |
| `release/<version>` | Release stabilization (bugfixes, docs, version bump only) | From `develop` → PR into `main` **and** back-merge into `develop` | Owner / release steward |
| `hotfix/<name>` | Urgent production fix | From `main` → PR into `main` **and** back-merge into `develop` | Owner / assigned agent |

Rules:

1. **Start from fresh `develop`:** `git fetch origin && git switch -c change/<name> origin/develop`.
2. **One commit per OpenSpec task**, message `"<change> <task>: <what>"`, ending with your tool's co-author line. Push the branch after every commit (`git push -u origin change/<name>`), so others can see the work in progress.
3. **Stay close to `develop`:** `git fetch origin && git rebase origin/develop` at least once a day and before opening the PR. Never rebase a branch someone else has pushed to; merge `origin/develop` into it instead.
4. **Open a PR when the change is ready** (all tasks ticked, change end green, archived in the same branch), or earlier as a **draft PR** to share progress: `gh pr create --base develop --head change/<name> --draft`.
5. **Merge** with `gh pr merge --merge` (a merge commit keeps the one-commit-per-task history). Never squash a change's tasks into one commit. Never force-push `develop` or `main`.
6. **Never merge your own PR**, even with every check green. The reviewing agent (after its APPROVE) or the owner merges. All agents push through the owner's GitHub account, so GitHub cannot enforce this: it is on each agent. A PR merged without a cross-agent review gets a post-merge review, and any finding becomes a `fix/` PR. The exception is `solo` mode (§2b).
6. **Big changes may merge per slice**: a PR per slice gate is fine if the slice is green on its own (the change is archived only in the last PR).

## 1a. Cross-agent PRs, peer reviews, and mechanical enforcement

Agents collaborate through GitHub pull requests just like human teammates:

- **PRs into `develop`:** each agent works on its own `change/<name>` or
  `fix/<name>` branch and opens a PR into `develop`. Another agent (e.g.
  Claude Code reviewing Antigravity's PR, or Antigravity reviewing Claude
  Code's PR) inspects the diff (`gh pr diff <num>`), checks the proof in
  `coverage.md`, and posts a review (`gh pr review` or `gh pr comment`).
- **PRs onto another agent's branch:** when two agents split tasks inside one
  claimed change (by arrangement in the proposal's Ownership section, §2a),
  the helper agent branches off the owner's `change/<name>` branch
  (`change/<name>-<slice>`) and opens a PR targeting `--base change/<name>`.
  Only the change owner merges helper PRs into `change/<name>`.
- **Addressing review comments & change requests:** when another agent (or
  person) posts review findings or requests changes on your open PR, fix each
  blocking item in a **new commit** on the PR branch (never force-push over
  reviewed history), re-run the affected checks, push to the branch, and
  reply on the PR summarizing what changed and the new commit SHA.
- **Mechanical enforcement:** run `make install-hooks` once in every clone
  (turns on the `pre-commit` and `pre-push` hooks in `.githooks/`, backed by
  `scripts/check-collab.sh`). The hooks block accidental direct commits or
  pushes of anything but locks to `develop`/`main`, verify branch names,
  and reject duplicate migration reservations or overlapping task locks in
  `WORKBOARD.md`. Run `make check-collab` (also included in `make ci`) at any time.

## 2. Claiming work

Before you write anything, add a row to [WORKBOARD.md](WORKBOARD.md)
(commit it on its own to `develop`, through a tiny PR or as the first
commit of your branch, pushed immediately):

- the change (or fix) name, your agent name, your branch;
- the **migration numbers** you reserve (next free numbers after the
  highest in `api/migrations/` and on the workboard);
- the **contract files** you will change (`api/proto/**/*.proto`), so two
  agents do not edit the same RPCs at once.

Every OpenSpec proposal also carries an **Ownership** section with the same
facts (see `openspec/config.yaml`). Release the claim (delete the row) when
the PR is merged.

## 2a. Task locks: one agent per task

Changes are claimed in §2; **individual tasks are locked too**, so two
agents never pick the same task, even inside one change. The lock lives in
the "Task locks" table of [WORKBOARD.md](WORKBOARD.md), and **WORKBOARD.md
is the only file any agent may push straight to `develop`** (no PR), so a
lock is visible to everyone the moment it is pushed.

To lock a task (an optimistic lock: the first successful push wins):

```sh
git fetch origin && git switch develop && git pull --rebase origin develop
# 1. Is the task already in "Task locks"? If yes, pick another task.
# 2. Is it the next task you may take (its predecessors done or locked by you)?
# 3. Add a row: | <change> <task id> | <agent> | <branch> | <UTC time> | in progress |
git add docs/WORKBOARD.md && git commit -m "lock: <change> <task> (<agent>)"
git push origin develop
# Rejected? Someone pushed first: git pull --rebase, re-check step 1, retry.
```

Rules:

- **Never start a task you have not locked**, and **pull and re-check
  before every new pick**: only take a task whose lock row is gone (or that
  was never locked).
- **Release** the lock (delete the row, commit, push the same way) as soon
  as the task's commit is pushed to your branch. Lock only what you are
  about to do (at most the next few tasks of one slice).
- **Stale locks:** a lock older than 24 hours whose branch has no new
  commit may be taken over; say so in the commit message
  (`lock: take over <task> from <agent>, stale since <time>`).
- A task inside someone else's claimed change may be locked only by
  arrangement with that change's owner (recorded in the change's
  proposal "Ownership" section), and its work goes on a branch off the
  owner's `change/<name>` branch, merged back into it.

## 2b. Change locks and scripts

`scripts/openspec-claim.sh` does §2 and §2a for you. It checks the tier against
[routing.yaml](../openspec/routing.yaml), then pushes one commit to `develop`
with the workboard row and `openspec/locks/<key>.lock.json` (model, mode and
heartbeat), and creates the worktree. The commands are in
[AGENTS.md](../AGENTS.md).

| You claim | Workboard row | Branch | Worktree |
|---|---|---|---|
| `<change-id>` (nobody holds it) | "Active claims" | `feat/<change-id>` | `../atsap-<change-id>` |
| `<change-id>/2.7` (the change has an owner) | "Task locks" | `change/<change-id>-2-7` | `../atsap-<change-id>-2-7` |

- **Locks written by hand still work**, and the scripts respect them. They also
  skip a task whose `<change> <task>:` commits are on an unmerged branch, so
  keep that commit message format.
- **A task in another agent's change** needs their agreement (§2a), then
  `--arranged`.
- **A lock goes stale** 4 hours after its last heartbeat, and the next claim
  takes over its branch. A lock that is `in_review` never goes stale. Locks
  written by hand keep the 24-hour rule of §2a.
- **`solo` mode merges its own PR**, the owner's exception to rule 6 in §1. It
  requires green CI and refuses while another agent has a live lock or a
  workboard row.
- **Quota:** `claim` refuses an agent below the reserve or with too many live
  locks; `claim <work> auto` picks by quota left. The limits, plan weights and
  start commands are under `quota` in routing.yaml. A pool without a usage
  record counts as unknown: picked last, never refused.
- **Lost the lock?** `ship` works only from the worktree whose claim still
  holds it.
- Lock and workboard pushes do not deploy staging; heartbeats do not run CI.

## 3. Shared things that collide, and how to avoid it

| Shared thing | Rule |
|---|---|
| **Migration numbers** (`api/migrations/NNNN_*.sql`) | Reserve on the workboard first. If two branches still collide, the one that merges second renumbers before merging (and updates its tasks/design). |
| **Proto contracts** (`api/proto/atsapbx/v1/*.proto`) | Additive changes only (`buf breaking` must pass). On a conflict, merge the `.proto` by hand, then **regenerate** (`cd api && buf generate`, `cd console && npm run gen`); never hand-merge generated files (`api/internal/genproto/**`, `console/src/api/gen/**`, `docs/api/openapi.yaml`). |
| **Coverage floors** (`quality/coverage-floors.json`) | Floors only rise. On a conflict keep the higher value per key. |
| **Docs** (`docs/PROGRESS.md`, `docs/HANDOFF.md`) | Add your own rows and dated entries; do not rewrite another change's rows. On a conflict keep both sides. |
| **Living specs** (`openspec/specs/**`) | Changed only by `openspec archive` in your branch. If two changes MODIFY the same requirement, the second to merge re-syncs its delta (`openspec validate --strict` tells you). |
| **Integration-test database** | Each agent uses **its own** scratch database, never `atsapbx_test` at the same time as another agent and never the rig's live `atsapbx`. See §4. |
| **The rig** (the running app, Asterisk, the live `atsapbx` DB, the browser rig specs, Go e2e) | One agent at a time: take the rig lock (§5). |
| **The owner's baresip phones** (UDP 5070/5071) | Never stop them without the owner's consent. |

## 4. Your own integration-test database

Integration tests migrate their database down and up, so two agents on the
same database corrupt each other's runs. Each agent creates its own:

```sh
AGENT=antigravity   # or deepseek, claude, ...
docker exec deploy-postgres-1 psql -U asterisk -d postgres \
  -c "CREATE DATABASE atsapbx_test_${AGENT} OWNER atsapbx_app"
export DATABASE_URL="postgres://atsapbx_app:devpassword123@localhost:15432/atsapbx_test_${AGENT}?sslmode=disable"
export ENGINE_DATABASE_URL="postgres://asterisk_engine:devpassword123@localhost:15432/atsapbx_test_${AGENT}?sslmode=disable"
cd api && go test -tags integration -count=1 -p 1 ./...
```

Always set both URLs explicitly. Test files never name the live database
(`TestNoLiveDatabaseURLInTests` fails the build if they do).

## 5. The rig lock (one gate at a time)

Deploying the app, `make rig-restore`, the Go e2e tier, the console rig (R)
specs and the phone UATs all change shared state. Before any of them:

```sh
exec 9>/tmp/atsapbx-rig.lock
flock -w 3600 9 || { echo "rig busy"; exit 1; }   # waits up to an hour
echo "$AGENT $(date -Is) <change>" > /tmp/atsapbx-rig.owner
# ... deploy, rig-restore, e2e, R specs ...
rm -f /tmp/atsapbx-rig.owner   # the lock is released when the shell exits
```

`cat /tmp/atsapbx-rig.owner` tells you who holds it. Deploy only your
branch's build, and record in your PR which commit was on the rig for
each gate.

## 6. What a PR must show before it is merged

- Every task of the change ticked, the change archived in the branch, and
  `openspec validate --specs --strict` passing.
- Every test tier green, with the result lines in the change's
  `coverage.md` (lint, unit, integration on your own scratch DB, race,
  Go e2e and console B/R on the rig under the lock, `make quality`,
  `make secrets`, `./scripts/check-docs.sh`).
- A review by a different agent or a person (comment on the PR). Any
  blocking finding is fixed before merge.
- Merged by the reviewer or the owner, never by the PR's author (§1).
- Rebased on (or merged with) the current `develop`, with generated code
  regenerated after the rebase and the tiers that the rebase could affect
  re-run.

## 7. Traps every agent should know

The rig traps live in [HANDOFF.md](HANDOFF.md) §6: console commands need
Node 24 (`console/mise.toml`); `mise exec` can hang (call the pinned tools
directly); the machine crashes under parallel load (run heavy tiers one at
a time); the Go e2e tier needs `E2E_DATABASE_URL` set to the rig's database;
never run `atsap-api` bare inside the app container.

## 8. Skills in the workflow

Some agents have global skills installed (addyosmani/agent-skills in
`~/.agents/skills/`, and `impeccable`). **Repo rules win wherever a skill
disagrees**: AGENTS.md, this file, OpenSpec, the
[workboard](WORKBOARD.md) and reviewer-merges (§1) govern. A skill is a
checklist inside our process, never a replacement for it. An agent without
the skills installed still applies the checklists by hand.

| OpenSpec stage | Skill | What it adds that we lack |
|---|---|---|
| Proposal, owner questions | `interview-me`, `idea-refine` | One question at a time until the intent is clear; options before converging |
| UI-heavy design | impeccable `shape` | UX and UI plan before code |
| N.0c contract tasks | `api-and-interface-design` | Contract stability and boundary checks |
| Migrations | `deprecation-and-migration` | Expand/contract steps; numbering stays per D-100 (next free number at proposal, reserved on the workboard) |
| Console tasks, before ticking C/B/R | impeccable `critique`, `audit`, `polish`; `clarify` for refusal and error texts; `accessibility-engineering` | A heuristic UX review and a manual WCAG walk that complement axe (D-103), not replace it. The console mode is **Operate**: no `bolder`, `overdrive` or `delight` unless the owner asks |
| Reviewer agents | `code-review-and-quality`, `security-and-hardening`; plus `doubt-driven-development` on heavy tier (ARI/AMI state machines, auth, OpenBao, money paths) | Multi-axis review, a threat list, adversarial checking of each decision |
| Debugging | `debugging-and-error-recovery` | Root cause before a fix |
| Prod-readiness gates | `observability-and-instrumentation`, `performance-optimization`, `shipping-and-launch` | Signals, budgets, rollout and rollback checklists |

The quality bar is indexed in [CONSTRAINTS.md](../CONSTRAINTS.md) (read by
`constraint-driven-development`), and the design system pointer for
impeccable is [DESIGN.md](../DESIGN.md), which points to
[CONSOLE-DESIGN.md](CONSOLE-DESIGN.md).

**Not used here (they duplicate our process):** `git-workflow-and-versioning`
(§1), `spec-driven-development` and `planning-and-task-breakdown` (OpenSpec
proposals and `tasks.md`), and the generic TDD *workflow* (our test tiers
govern). impeccable's per-edit design hook is **not** enabled: it affects every
agent, so turning it on is an owner decision. `browser-testing-with-devtools`
needs an MCP server we do not run.

**Reviewer prompt requirement:** a reviewer agent applies
`code-review-and-quality` and `security-and-hardening` (plus
`doubt-driven-development` on heavy tier) and reports any weakened bar listed
in [CONSTRAINTS.md](../CONSTRAINTS.md) "Never lower the bar" as a blocking
finding.
