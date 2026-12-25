# Continuation — pbx-ivr-flow-graph (read this first if you pick the change up)

Last updated: 2026-12-25 (docs-steward). **Complete, archive pending:** all tasks done, 6.2 docs written; only the tick, commit and `/opsx:archive` remain. The sections below are history. `tasks.md` is the source of truth
for what is ticked; this file says what is **in flight**, where it lives and
how to finish it. Update it whenever the in-flight state changes; delete the
"In flight" section once it is empty.

## Where the change stands

- Ticked and pushed to `origin/develop`: 0.1, 1.1–1.7 (slice 1 gated),
  2.1–2.5 (slice 2 gated), 3.1. See the `Slice-1 gate` and `Slice-2 gate`
  sections of `coverage.md` for verbatim results.
- Defect G7 (carrier calls never reached flows) was found and fixed in
  task 1.6 (migration 0027). Migrations added by this change: 0026, 0027,
  0028. The next free number is **0029**.
- Open design question (recorded, not decided): a tenant-level outbound
  class for a flow's external destination — see design.md D6 "Open
  question". Do not invent one; it needs an owner decision.

## In flight

Nothing uncommitted as of `a4bd1f8`. Done since the first version of this
note: 3.2 (`0c601ff`), 3.3 (`8a73a59`, migration 0029; v1-origin revisions
keep their v1 columns until the console moves to graphs), 5.1 and 5.2
(built in a parallel worktree on a scratch DB, merged in `a4bd1f8`; the
worktree, branch and `atsapbx_test2` were removed). `console-a11y-scan`
is archived: every console browser spec now runs an axe WCAG 2.2 A/AA
scan and must import `test` from `console/e2e/support/test.ts`.
Next free migration number: **0030**.

## Remaining

3.4 (console tree editor; its line carries the 3.3 review follow-ups;
slice-3 gate — split the gate into its own task as slices 1 and 2 did),
4.1, 4.2 (slice-4 gate, split likewise), 6.1
(change-end tiers; phone UATs only with the owner's consent or when baresip
is not running), 6.2 (docs), then archive.

## How each task is run (what worked)

- One task = failing tests first (qa-engineer, or implementer under strict
  TDD), implementation, code-reviewer, then the main session ticks,
  commits (one commit per task, attribution line) and pushes.
- Every review so far found something real; do not skip it.
- Gates: deploy HEAD to the rig, then full integration on `atsapbx_test`,
  `make rig-restore`, full Go e2e, console C/B/R, race (HANDOFF §6 container
  recipe with `-e GOTOOLCHAIN=local`), `make uat-inbound` if baresip is not
  running.

## Rig traps met in this change (also in docs/HANDOFF.md)

- **App image build hangs** at `go mod download` (BuildKit). Deploy by
  building `atsap-api` on the host with the Dockerfile's ldflags (including
  `ATSAPBX_DEV_LICENCE_PUBKEY` from `.env` → `developmentPublicKeyHex`),
  packaging it on `gcr.io/distroless/static-debian12:nonroot` with a
  throwaway Dockerfile, tagging `atsap-api:dev`, then
  `docker compose --env-file .env -f deploy/docker-compose.yml up -d --no-build --no-deps app`.
  Never `make dev-app` (rebuilds Asterisk).
- **Node 24** for console commands:
  `export PATH=$HOME/.local/share/mise/installs/node/24.21.0/bin:$PATH`
  (the global default 26 breaks jsdom `localStorage`).
- **`mise exec` can hang** silently; call pinned tools directly
  (go `~/.local/share/mise/installs/go/1.26.12/bin`, golangci-lint under
  `~/.local/share/mise/installs/golangci-lint/2.13.1`). `unset GOROOT`.
- Integration always with
  `DATABASE_URL=postgres://atsapbx_app:devpassword123@localhost:15432/atsapbx_test?sslmode=disable`
  and the `asterisk_engine` equivalent for `ENGINE_DATABASE_URL`.
- The machine crashes under parallel load: one heavy test run at a time.
- Never stop the owner's baresip phones without consent.
