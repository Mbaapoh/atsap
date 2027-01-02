# Agents — start here

You are continuing AtsaPBX, a multi-tenant PBX and contact-centre
platform built on Asterisk (Go API in `api/`, React console in
`console/`, engine config in `core/`).

## Cold-start context (progressive disclosure — do NOT load whole logs)

Read only what your current task needs:

- **Always (L0):** [docs/WORKBOARD.md](docs/WORKBOARD.md) (or `./scripts/openspec-next.sh <heavy|standard>`).
- **Task scope (L1):** the active change's `proposal.md` and current slice of `tasks.md` (read only the matching section of `design.md` / `coverage.md`).
- **On demand (L2):**
  - Decisions: scan [docs/DECISIONS-INDEX.md](docs/DECISIONS-INDEX.md) first, then read only the matching `D-xxx` line range in [docs/DECISIONS.md](docs/DECISIONS.md). Do not re-litigate a recorded decision.
  - Commands & rig traps: [docs/HANDOFF.md](docs/HANDOFF.md).
  - Status/gaps: grep only the relevant section of [docs/PROGRESS.md](docs/PROGRESS.md).
  - Bounded-context designs: [docs/lld/README.md](docs/lld/README.md) → only the touched LLD section.
  - Quality floors & hard rules: [CONSTRAINTS.md](CONSTRAINTS.md).
  - Collaboration rules: [docs/COLLABORATION.md](docs/COLLABORATION.md) (run `make install-hooks` once per fresh checkout).
- **Never read proactively (L3):** `docs/handoff-archive.md`, `openspec/changes/archive/`.

## Claim, verify, ship

```sh
./scripts/openspec-next.sh <heavy|standard>       # what is free, and who should take it
./scripts/openspec-quota.sh                       # how much quota every agent has left
./scripts/openspec-claim.sh <work> auto           # the agent with the most quota left, or:
./scripts/openspec-claim.sh <work> <agent> <model> [solo|multi]
cd ../atsap-<work>                                # as printed by claim; start a FRESH session
./scripts/openspec-verify.sh <work>               # quiet wrapper (never dump raw verbose suites)
./scripts/openspec-ship.sh <work>                 # again after the merge, to clean up
```

`<work>` is a whole change nobody holds (`<change-id>`), or one task of a
change that is already claimed (`<change-id>/<task>`, e.g. `pbx-voicemail/2.7`).
`claim` and `ship` keep [docs/WORKBOARD.md](docs/WORKBOARD.md) up to date for
you. A task in another agent's change needs their agreement and `--arranged`.

- **Claim refused? Take another change.** Exit 3 = wrong tier, 4 = held,
  5 = lost push race, 6 = out of quota or too many active locks. Never edit a
  lock file by hand; use `--force` only when the owner tells you to.
- **Heartbeat on long work:** `./scripts/openspec-claim.sh <work> <agent> --heartbeat`
  (stale after 4 hours).
- **Low on quota?** Commit, then `./scripts/openspec-handoff.sh <work> auto`.
- **`multi`** (default): `ship` opens the PR; a different model family audits
  against `proposal.md` and `tasks.md`, then merges. **`solo`**: only when
  nobody else is working (enforced by script).
- `verify` covers vet, lint, race and console unit tests. Integration, e2e and
  rig tiers remain yours to run (COLLABORATION.md §4-§6).

## Routing, orchestration & token hygiene

Full playbook: **[docs/AGENT-ORCHESTRATION.md](docs/AGENT-ORCHESTRATION.md)**.
Enforced tiers & quotas: **[openspec/routing.yaml](openspec/routing.yaml)**.

| Tier | Work | Who |
|---|---|---|
| `heavy` | ARI/AMI state machines, dialer pacing, races, multi-service refactors, ≥2 decoupled dirs | agy Orchestrator (Gemini Neon + Helium), Claude Opus, Codex high, Grok reasoning |
| `standard` | CRUD, wiring, one-component UI, dialplan config, test scaffolding, docs | Claude Sonnet, Gemini Helium (standalone, medium or low), Codex medium, DeepSeek chat, Kimi K2 |
| `audit` | Reviewing a PR against its spec | DeepSeek reasoner, Claude Sonnet, Gemini Helium; never the author's family |

**Execution pattern (pick the cheapest that fits):**
- **Simple sequential task (`standard`, 1 dir):** single agent, fresh session, no `/swarm`, no subagents.
- **Broad read-only lookup:** 1 cheap researcher (`research` / `flash` / `Explore`), return `file:line` summary only.
- **Heavy cross-directory slice (`heavy`, ≥2 dirs):** Orchestrator/Opus planner + at most **2 workers (Helium `medium` / Sonnet)** in isolated worktrees + **1 verifier**. Kill idle workers when done.
- **Batch same-shape checks:** script or `run_workflow` (never burn coordinator turns looping).
- **Output & polling:** prefer `openspec-verify.sh`, pipe noisy outputs (`| tail -n 30`), use `gh ... --jq`, end turn on background tasks instead of polling `manage_task`, and start a fresh session per worktree/PR.

## Non-negotiables

- **One OpenSpec change per piece of work**, one commit per task, on its own
  `feat/<change-id>` branch (or `fix/<name>` for small non-OpenSpec fixes),
  merged into `develop` only through a PR. Never commit or push anything
  except locks (`openspec/locks/`, `docs/WORKBOARD.md`) straight to `develop`,
  and nothing to `main`.
- **[docs/WORKBOARD.md](docs/WORKBOARD.md) shows who holds what**, by script or
  by hand, and hand-written locks count. Reserve migration numbers and proto
  files there: `claim --migrations "NNNN" --proto "pbx.proto"`, or edit your row.
- **Cross-agent PRs & reviews.** Every PR must be reviewed by a different agent
  or a person before merge, and is merged by that reviewer or the owner, never
  by its author (except `solo` mode above).
- **Every test tier green before a task is ticked.**
- **Go integration tests run only on a scratch database** (your own
  `atsapbx_test_<agent>`, COLLABORATION.md §4), never the rig's live one.
- **Take the rig lock** (COLLABORATION.md §5) before deploying, `rig-restore`,
  Go e2e or console rig specs.
- **Ask the owner before stopping their phones**, adding a dependency, or
  taking a security trade-off.
