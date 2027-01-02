# Agent Orchestration & Cost-Effective Context Playbook

Operational guide for running **Antigravity (AGY)**, **Claude Code**,
**DeepSeek**, **Codex**, **Grok**, and **Kimi** together on AtsaPBX without
burning quota on redundant reads, idle polling, or over-sized models.

Authoritative tier rules and quota weights live in
[openspec/routing.yaml](../openspec/routing.yaml). This document explains
*how* to pick the right pattern, *where* memory lives, and *how* to keep
context small.

---

## 1. Progressive-disclosure memory model (L0 → L3)

Never cold-load whole multi-thousand-line docs into every session or worker.

| Tier | Always/When | Files | Target budget |
|---|---|---|---|
| **L0 — Hot** | Loaded automatically or first turn | `AGENTS.md` (symlinked as `CLAUDE.md` / `GEMINI.md`), `openspec-next.sh` output or `docs/WORKBOARD.md` | ~2–4k tokens |
| **L1 — Task scope** | Start of a claimed task | `openspec/changes/<id>/proposal.md`, active slice of `tasks.md`, relevant section of `design.md` | ~3–8k tokens |
| **L2 — On demand** | Only when checking a rule, command, or contract | `docs/DECISIONS-INDEX.md` → `D-xxx` line range in `docs/DECISIONS.md`; `docs/HANDOFF.md` (§4/§6); matching section of `docs/PROGRESS.md` or `docs/lld/LLD-*.md`; matching `openspec/specs/` file | Read only matching lines |
| **L3 — Archive** | Never read proactively; grep by date/ID only | `docs/handoff-archive.md`, `openspec/changes/archive/` | 0 tokens on normal tasks |

### Where durable memory lives (never rely on chat history)

| Kind of memory | Canonical home |
|---|---|
| Architectural/policy decision | `docs/DECISIONS.md` + run `./scripts/gen-decisions-index.sh` |
| Current claims, migrations, proto files | `docs/WORKBOARD.md` + `openspec/locks/*.lock.json` (via `openspec-claim.sh`) |
| Task status & proof | `openspec/changes/<id>/tasks.md` + `coverage.md` |
| Review findings & PR audit trail | GitHub PR reviews / comments |
| Verbose test/build logs | `/tmp/openspec-verify-*.log` (read only the failing tail) |
| Ephemeral context | Current conversation — **compact or start fresh per worktree/PR** |

---

## 2. Choreography decision tree (pick the cheapest pattern that works)

```text
Is this a single small/standard task (1 dir, clear spec, CRUD/docs/fix)?
  ├─ YES → Pattern A: Single-agent sequential (no /swarm, no subagents).
  └─ NO  → Does it need a broad read-only search across many files?
             ├─ YES → Pattern B: 1 cheap research subagent → main agent implements.
             └─ NO  → Does it touch ≥2 decoupled dirs AND qualify as `heavy`?
                        ├─ YES → Pattern C: Heavy orchestration (/swarm or planner+workers,
                        │        max 2 workers + 1 verifier, workers on Helium/Sonnet).
                        └─ NO  → Pattern E (same-shape batch over many files): run_workflow / script.
                                 Or Pattern D (quota low / different family review): handoff PR.
```

### Pattern A — Simple sequential task (`standard`, default)
- **Model:** Gemini Helium (`low`/`medium`), Claude Sonnet, Codex `medium`, DeepSeek chat, or Kimi K2.
- **Flow:** fresh session in claimed worktree → read L1 only → edit → `./scripts/openspec-verify.sh <work>` → commit (1 task = 1 commit) → `./scripts/openspec-ship.sh <work>`.
- **Never** use AGY Orchestrator or `/swarm` here. Coordination overhead exceeds the work.

### Pattern B — Research then implement
- **When:** locating call sites across 10+ files, summarizing an unfamiliar LLD or PR diff.
- **Flow:** spawn **one** read-only researcher (`research` / `flash` in AGY, `Explore` / `code-reviewer` in Claude Code) returning *only* `file:line` references and a short summary. Keep raw grep/file dumps out of the implementer's context.

### Pattern C — Heavy cross-directory slice (`heavy`, orchestrated)
- **When:** `proposal.md` or task tag is `heavy` **and** spans ≥2 decoupled directories (e.g. `api/internal/` + `console/`, or ARI/AMI state machines + DB store).
- **Flow:**
  1. Contract task first (proto + generated code + `docs/API.md`), committed before fanning out.
  2. Planner/coordinator (**AGY Orchestrator** or **Claude Opus**) writes explicit file ownership and done-criteria per worker.
  3. **Max 2 author workers** on cheaper execution models (**Gemini Helium `medium`** or **Claude Sonnet**), each in an isolated worktree (`workspace:"share"` in AGY `/swarm`).
  4. **1 verifier / reviewer** (`code-reviewer` or AGY verifier) runs quiet gates and checks the diff against `proposal.md` / `tasks.md`.
  5. Idle swarm workers sleep at zero token cost — kill them when the slice finishes.
- **Caution:** Never let all swarm workers inherit a heavy reasoning model (`Neon` / `Opus` at `High`).

### Pattern D — Quota-aware cross-agent choreography & peer review
- Check pool headroom with `./scripts/openspec-quota.sh` before starting a new change.
- Let `./scripts/openspec-claim.sh <work> auto` pick the healthiest pool.
- **Running low mid-task?** Commit clean progress, then run `./scripts/openspec-handoff.sh <work> auto` to transfer the lock, branch, and worktree to the next agent family.
- **Reviews (`audit` tier):** always a *different model family* from the author (`deepseek-reasoner`, `claude-sonnet-5.5`, or `gemini-helium`), reviewing `gh pr diff` against `proposal.md` / `tasks.md` / `coverage.md`.
- **Single-author fallback:** `solo` mode audits its own diff, **waits for green CI** and merges — permitted only when nobody else is active (`openspec-claim.sh` enforces it).

### Pattern E — Repetitive batch / fan-out
- **When:** identical audit or check across 10+ files/PRs/packages.
- **Flow:** prefer a deterministic bash/python script (zero LLM tokens) or AGY `run_workflow` (orchestration runs in Python, not coordinator turns).

---

## 3. Token & output hygiene rules

1. **Quiet verification first:** run `./scripts/openspec-verify.sh <work>` instead of raw `go test -v` or full `coverage-go.sh`. When running standalone commands, pipe with `| tail -n 30` or filter with `grep -E 'FAIL|Error|total:'`.
2. **Compact GitHub CLI queries:** always use `--json <fields> --jq '<expr>'` instead of raw `gh pr view` dumps, and **never poll CI in a loop**. Use `gh event listen` or check once after finishing real work.
3. **Background tasks:** launch slow commands (Docker, full integration, Playwright) asynchronously and **end the turn** so the harness wakes you on completion — never spin on `manage_task status`.
4. **Session length cap:** one PR / one worktree = one fresh session. If a session crosses a major slice or feels bloated, run `/compact` or open a new session pointing at the worktree and `tasks.md`.
5. **Parallel tool batching:** issue independent reads, searches, and edits in the same turn; every extra turn re-sends the active context.

---

## 4. Skills hygiene across harnesses

Every enabled skill adds its description to **every turn's system prompt**.

- **Project skills (`.agents/skills/`):** single source of truth for all 18 repo skills (`agent-delegation`, the 6 `openspec-*` workflow skills, and the 11 engineering/QA/spec skills). `.claude/skills/` symlinks every entry to `../../.agents/skills/<name>` so AGY, Claude Code, and other agents stay aligned with zero drift.
- **Global skills (`~/.gemini/config/skills/`, `~/.agents/skills/`):** AGY's project-level `.agents/skills.json` cannot suppress skills inherited from the user's global config. Keep unrelated OS/desktop skills (such as `omarchy*`) or duplicate installs out of global discovery during AtsaPBX-only sessions only if you don't need them globally.
- **Quality contract & precedence:** check [CONSTRAINTS.md](../CONSTRAINTS.md) before modifying lint suppressions, tests, or coverage floors, and note that repo rules always win over generic skills ([COLLABORATION.md §8](COLLABORATION.md)).
