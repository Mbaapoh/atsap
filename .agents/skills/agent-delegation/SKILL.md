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

**This is project policy** and outranks the generic routing default in the
`dispatcher` skill (§0 precedence, aligned with `docs/COLLABORATION.md` §8).

Sending judgement work to a cheap/standard model creates confident wrong
architecture. Sending mechanical work to a heavy reasoning model burns quota
for nothing.

## Tier assignment

Authoritative model lists, swarm caps, and quota rules live in
[openspec/routing.yaml](../../../openspec/routing.yaml) (do not copy them
elsewhere where they can drift). Summary of judgement scope:

- **`heavy`:** `docs/DECISIONS.md` entries, HLD/LLD and bounded-context calls,
  OpenSpec `proposal.md`/`design.md`/delta `specs/`, security/auth/RLS/tenant
  isolation, empirical spikes, ARI/AMI state machines, races, ≥2 decoupled dirs.
- **`standard`:** CRUD, wiring, single-component UI, dialplan config,
  repetitive edits with a fixed pattern, `buf generate`, scaffolding matching an
  existing example, unit-test scaffolding, docs.
- **`audit`:** PR review against `proposal.md`, `tasks.md`, `coverage.md`, and
  `CONSTRAINTS.md` (**different model family from the author**).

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

1. **Reference the spec, do not paraphrase:** point to `openspec/changes/<id>/proposal.md`, exact task IDs, the matching LLD section, and any relevant `Lines` range from `docs/DECISIONS-INDEX.md`.
2. **Name what must not change:** state bounded-context and directory boundaries explicitly (e.g. "do not edit `internal/telephony/`").
3. **Require quiet, verifiable proof:** run `./scripts/openspec-verify.sh <work>` (or exact pinned binary paths) and paste the verbatim pass/fail summary — never paraphrase test results.
4. **Verify independently before accepting:** inspect `git diff` and re-run affected gates before ticking `tasks.md` or merging.
5. **Record what was delegated** in the task's completion note (audit trail).

## OpenCode / CLI harness gotchas

When delegating mechanical runs to `opencode run`:
- **Check the first echoed line** (`> agent · model`): `opencode run` returns exit code `0` even on silent fallback (missing agent, `mode: subagent`, or rejected permission).
- **Use absolute binary paths** for `mise`-managed tools (e.g. `/home/<user>/.local/share/mise/installs/go/<ver>/bin/go`), because sandboxed `mise exec` calls can auto-reject external directories while still exiting `0`.
- For long Docker rebuilds, e2e rigs, or UAT runs that hit timeouts/prompts, prefer writing a brief and handing a copy-paste command to the human terminal.

## Cost discipline

Budget pressure is a reason to delegate more mechanical work. **It is never a
reason to delegate judgement, skip the verification step, or accept an unread
diff.**
