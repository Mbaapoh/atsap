---
name: agent-delegation
description: Decide which agent tier and model handle a piece of AtsaPBX work using openspec/routing.yaml (heavy, standard, audit), and how to delegate mechanical volume safely without losing verification rigor.
---

Use this skill when planning a change, splitting work across agents, or
deciding whether to keep a task in the current session or delegate it.

The authoritative routing table, allowed/denied models, swarm caps, and quota
weights live in [openspec/routing.yaml](../../../openspec/routing.yaml).
Choreography patterns and memory tiers live in
[docs/AGENT-ORCHESTRATION.md](../../../docs/AGENT-ORCHESTRATION.md).

## Core rule

**Right tier for the job; never delegate ambiguity; the reviewer is never the
author's model family.**

Sending judgement work to a cheap/standard model creates confident wrong
architecture. Sending mechanical work to a heavy reasoning model burns quota
for nothing.

## Tier assignment (aligned with `openspec/routing.yaml`)

| Tier | Keep for | Models / harnesses |
|---|---|---|
| `heavy` | `docs/DECISIONS.md` entries, HLD/LLD and bounded-context rules, OpenSpec `proposal.md`/`design.md`/delta `specs/`, security/auth/RLS/tenant isolation, empirical spikes, ARI/AMI state machines, dialer pacing, race fixes, multi-service refactors, ≥2 decoupled directories | AGY Orchestrator (Gemini Neon + Helium), Claude Opus, Codex `high`, Grok reasoning |
| `standard` | CRUD endpoints, REST/WebSocket wiring, single-component React/TS changes, dialplan config, repetitive edits with a fixed pattern, `buf generate`, scaffolding matching an existing example, unit-test scaffolding, docs | Claude Sonnet, Gemini Helium (standalone, `medium`/`low`), Codex `medium`, DeepSeek chat, Kimi K2 |
| `audit` | PR diff review against `proposal.md`, `tasks.md`, `coverage.md`, and `CONSTRAINTS.md` | DeepSeek reasoner, Claude Sonnet, Gemini Helium (**different model family from author**) |

Check live pool headroom before starting new work:

```sh
./scripts/openspec-quota.sh
./scripts/openspec-next.sh <heavy|standard>
./scripts/openspec-claim.sh <work> auto
```

## Never delegate

- A task with an ambiguous spec — resolve the ambiguity first.
- A task where "done" cannot be verified by a machine gate or by reading a diff.
- The first instance of a new pattern (delegate the second store, never the first).
- Anything touching credentials, grants, RLS, or auth bypass paths.
- Never use AGY Orchestrator or `/swarm` on a `standard` task.

## How to write a delegation brief

1. **Reference the spec, do not paraphrase:** point to `openspec/changes/<id>/proposal.md`, exact task IDs, and the matching LLD section (`StartLine`/`EndLine`).
2. **Name what must not change:** state bounded-context and directory boundaries explicitly (e.g. "do not edit `internal/telephony/`").
3. **Require quiet, verifiable proof:** run `./scripts/openspec-verify.sh <work>` (or exact pinned binary paths) and paste the verbatim pass/fail summary — never paraphrase test results.
4. **Verify independently before accepting:** inspect `git diff` and re-run affected gates before ticking `tasks.md` or merging.

## OpenCode / CLI harness gotchas

When delegating mechanical runs to `opencode run`:
- **Check the first echoed line** (`> agent · model`): `opencode run` returns exit code `0` even on silent fallback (missing agent, `mode: subagent`, or rejected permission).
- **Use absolute binary paths** for `mise`-managed tools (e.g. `/home/<user>/.local/share/mise/installs/go/<ver>/bin/go`), because sandboxed `mise exec` calls can auto-reject external directories while still exiting `0`.
- For long Docker rebuilds, e2e rigs, or UAT runs that hit timeouts/prompts, prefer writing a brief and handing a copy-paste command to the human terminal.

## Cost discipline

Delegating is cheaper per token and more expensive per mistake. If verifying
the output takes as much effort as doing the task, keep it in the current
session on the matching tier.
