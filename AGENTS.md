# Agents — start here

You are continuing AtsaPBX, a multi-tenant PBX and contact-centre
platform built on Asterisk (Go API in `api/`, React console in
`console/`, engine config in `core/`).

0. Several agents (Claude Code, Antigravity, DeepSeek, Kimi, Codex, Grok,
   people) work on this repo. **Claim a change with the scripts below before
   you edit any file**: one OpenSpec change = one `feat/<change-id>` branch =
   one worktree = one PR into `develop`. The full rules are in
   **[docs/COLLABORATION.md](docs/COLLABORATION.md)**. Run `make install-hooks` once in a fresh checkout so
   git blocks accidental direct commits/pushes to `develop` or `main`.
1. Read **[docs/HANDOFF.md](docs/HANDOFF.md)**. It says what is next (in
   order), how the work is run, the commands for every test tier, and the
   traps on the dev rig.
2. Then read **[docs/PROGRESS.md](docs/PROGRESS.md)** (the tracker) and,
   before proposing an approach, **[docs/DECISIONS.md](docs/DECISIONS.md)**.
   Do not re-litigate a recorded decision.

## Claim, verify, ship

```sh
./scripts/openspec-next.sh <heavy|standard>       # what is free, and who should take it
./scripts/openspec-quota.sh                       # how much quota every agent has left
./scripts/openspec-claim.sh <work> auto           # the agent with the most quota left, or:
./scripts/openspec-claim.sh <work> <agent> <model> [solo|multi]
cd ../atsap-<work>                                # as printed by claim; start a FRESH session
./scripts/openspec-verify.sh <work>               # never the raw, verbose test suites
./scripts/openspec-ship.sh <work>                 # again after the merge, to clean up
```

`<work>` is a whole change nobody holds (`<change-id>`), or one task of a
change that is already claimed (`<change-id>/<task>`, e.g. `pbx-voicemail/2.7`).
`claim` and `ship` keep [docs/WORKBOARD.md](docs/WORKBOARD.md) up to date for
you. A task in another agent's change needs their agreement and `--arranged`.

- **Claim refused? Take another change.** Exit 3 is the wrong tier for your
  model, 4 is held by someone, 5 is a lost push race, 6 is out of quota or too many
  active locks. Never edit a lock file by hand, and use `--force` (tier and
  quota) only when the owner tells you to.
- **Keep the lock alive** on long work:
  `./scripts/openspec-claim.sh <work> <agent> --heartbeat`. After 4 hours
  without one, another agent may take the work over.
- **Running out of quota?** The heartbeat warns you. Commit, then
  `./scripts/openspec-handoff.sh <work> auto` gives the lock, branch and
  worktree to the next agent and prints how to start it.
- **`multi`** (default): `ship` opens the PR, and an agent of a *different
  model family* audits the diff against `proposal.md` and `tasks.md`, then
  merges.
- **`solo`**: `ship` audits its own diff, waits for green CI and merges. Only
  when nobody else is working; it refuses otherwise.
- `verify` covers vet, lint, race and console unit tests. Integration, e2e and
  rig tiers are still yours to run (COLLABORATION.md §4-§6).

## Which model does what

The tier is in each `proposal.md`'s frontmatter, and a task tagged `[heavy]`
or `[standard]` overrides it for that task. The lists are in
[openspec/routing.yaml](openspec/routing.yaml), and `claim` enforces them.

| Tier | Work | Who |
|---|---|---|
| `heavy` | ARI/AMI state machines, dialer pacing, races, multi-service refactors, two or more decoupled directories | agy Orchestrator (Gemini Neon + Helium), Claude Opus, Codex high, Grok reasoning |
| `standard` | CRUD, wiring, one-component UI, dialplan config, test scaffolding, docs | Claude Sonnet, Gemini Helium (standalone, medium or low), Codex medium, DeepSeek chat, Kimi K2 |
| `audit` | Reviewing a PR against its spec | DeepSeek reasoner, Claude Sonnet, Gemini Helium; never the author's family |

**agy token and swarm policy**
- Never use agy Orchestrator or `/swarm` on a `standard` task.
- Use `/swarm` only on a `heavy` task that spans two or more directories, with
  at most 2 workers + 1 verifier, on Gemini Helium (medium).
- Start a fresh session for every new worktree.

## Non-negotiables

- **One OpenSpec change per piece of work**, one commit per task, on its own
  `feat/<change-id>` branch (or `fix/<name>` for small non-OpenSpec fixes),
  merged into `develop` only through a PR. Never commit or push anything
  except locks (`openspec/locks/`, `docs/WORKBOARD.md`) straight to `develop`,
  and nothing to `main`.
- **[docs/WORKBOARD.md](docs/WORKBOARD.md) shows who holds what**, by script or
  by hand, and hand-written locks count. Reserve migration numbers and proto
  files there: `claim --migrations "NNNN" --proto "pbx.proto"`, or edit your row.
- **Cross-agent PRs & reviews.** Agents may open PRs into `develop` (or onto
  a peer agent's `change/<name>` branch by arrangement) and review each
  other's open PRs (`gh pr list`, `gh pr diff`, `gh pr review`). Every PR
  must be reviewed by a different agent or a person before merge, and
  is merged by that reviewer or the owner, never by its author (no
  self-merge, even with green CI). The one exception is `solo` mode above.
- **Every test tier green before a task is ticked.**
- **Go integration tests run only on a scratch database** (your own
  `atsapbx_test_<agent>`, see COLLABORATION.md §4), never the rig's live one.
- **Take the rig lock** (COLLABORATION.md §5) before deploying, `rig-restore`,
  Go e2e or console rig specs.
- **Ask the owner before stopping their phones**, adding a dependency, or
  taking a security trade-off.
