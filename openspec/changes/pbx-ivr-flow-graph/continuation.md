# Continuation — pbx-ivr-flow-graph (read this first if you pick the change up)

Last updated: 2026-12-25 (main session). `tasks.md` is the source of truth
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

## In flight (uncommitted) — finish these before starting anything else

1. **Task 3.2 (routing to flow / external / hangup, PlaybackFinished)** —
   main tree `/home/mbaapoh/atsap`, uncommitted. Implemented and green on
   every tier, but review returned CHANGES REQUIRED:
   - blocking: a PlaybackFinished can be lost when a step runs on a timer
     goroutine (`telephony/application/ivr.go` ~:84 `runIVR` sets
     `playbackID` while the session is out of `s.ivr`; ~:159
     `claimIVRPlayback`). Register/buffer the playback before
     `StartPlayback`; add a deterministic `-race -count=20` test.
   - carrier spend for an IVR external leg must start at the external
     leg's answer, not the inbound call's (`pbx/application/ivr_destinations.go` ~:176).
   - record the external trunk leg as an outbound leg like placement; the
     call itself stays inbound.
   A fix agent was running these when this note was written; check
   `git diff` for them. Then: review again → tick 3.2 → commit
   (files: `api/internal/pbx/...`, `api/internal/telephony/...`, NOT
   `pbx/rpc/handler_test.go`, which belongs to 3.3) → push.
2. **Task 3.3 (graph over the wire)** — red W tests already written in
   `api/internal/pbx/rpc/handler_test.go` (uncommitted; `TestFlows_GraphWire`,
   `TestFlows_V1RequestTranslatedToGraph`, the `TestFlows_Wire` and
   `TestNotFound_*` additions). Proposed proto: `FlowDestination{kind, ref}`,
   `FlowScheduleNode`/`FlowMenuNode`/`FlowPlayNode`/`FlowGotoNode`/`FlowHangupNode`,
   `FlowNode{oneof}`, `FlowGraph{entry, map<string,FlowNode> nodes}`,
   `graph` on `PublishFlowRequest` and `Flow`, `config` deprecated. Start the
   implementer only after 3.2 is committed (both touch `pbx/application`).
   The 3.3 line in tasks.md lists every carry-over (NOT NULL v1 columns,
   switching interim fixtures to `PublishFlow`, the refusal text format).
3. **Tasks 5.1/5.2 (deletion guards)** — run in parallel in a separate git
   worktree: `/home/mbaapoh/atsap-wt-guards`, branch `ivr-deletion-guards`
   (from `0c00852`), integration on a **second scratch DB `atsapbx_test2`**
   (created on the rig's postgres, owner `atsapbx_app`). 5.1 was in progress
   (uncommitted in the worktree). Finish: review → commit on the branch
   (tick in the branch's tasks.md) → 5.2 the same way → rebase onto
   `develop` → merge → push → `git worktree remove ../atsap-wt-guards` →
   `DROP DATABASE atsapbx_test2` (as the `asterisk` superuser in
   `deploy-postgres-1`). Never point the worktree at `atsapbx_test` while the
   main tree runs integration, and never at `atsapbx`.
4. **`console-a11y-scan`** (a separate change, owner-approved 2026-12-25):
   axe scan in every console Playwright spec; dependency
   `@axe-core/playwright` approved; MPL-2.0 handled as a named test-only
   licence exception (lightningcss precedent); D-103 to be recorded at its
   task 1.1. Its proposal was being written in `openspec/changes/console-a11y-scan/`.

## Remaining after the in-flight work

3.4 (console tree editor; slice-3 gate — split the gate into its own task
as slices 1 and 2 did), 4.1, 4.2 (slice-4 gate, split likewise), 6.1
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
