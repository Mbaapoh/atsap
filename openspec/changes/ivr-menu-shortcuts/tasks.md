# Tasks: `ivr-menu-shortcuts`

## Slice 1 · Contract & domain validation (F4)
- [ ] 1.1 Add `repeated string direct_dial_allow = 8;` to `FlowMenuNode` in `api/proto/atsapbx/v1/pbx.proto`, regenerate Go/TS/OpenAPI (`buf generate`, `npm run gen`), and verify `make proto`.
- [ ] 1.2 Add `DirectDialAllow []string` to `domain.MenuNode`, implement allow-list parsing/validation (`MaxDirectDialAllowEntries = 64`, single extension or ascending inclusive range) and `AllowsDirectDial(number string) bool` with unit tests.
- [ ] 1.3 Wire `direct_dial_allow` through the graph JSONB codec (`api/internal/pbx/postgres/flowdoc/`), proto mapper (`api/internal/pbx/rpc/`), and `ivrflow.GraphValidator` with unit + integration tests on `atsapbx_test_antigravity`.

## Slice 2 · Interpreter enforcement & no-input regression (F4, D-104)
- [ ] 2.1 Enforce `DirectDialAllow` in `domain.stepDirectDial`: disallowed numbers return invalid input identically to unknown extensions (no existence oracle); empty allow list keeps all tenant extensions reachable.
- [ ] 2.2 Add unit tests proving: allow-list exact match, range match, boundary exclusion, disallowed number treated as invalid input, and empty list backward compatibility.
- [ ] 2.3 Add explicit regression test confirming no-input timeout re-prompts silently (no announcement), while invalid key / failed dial still plays invalid-option behavior.

## Slice 3 · Console flow editor shortcuts & allow-list UI (F2, F4)
- [ ] 3.1 Add pure helper in `console/src/features/flows/graph.ts` to find parent menu(s) for "Back to previous menu" and compile "Repeat this menu" / "Back to previous menu" to existing `NodeID` edges, with unit tests.
- [ ] 3.2 Update `console/src/features/flows/FlowEditor.tsx` and `adapter.ts` to expose "Repeat this menu" and "Back to previous menu" option shortcuts, plus the optional direct-dial allow-list input (shown when `direct_dial` is enabled) with inline validation.
- [ ] 3.3 Add component tests (`editor.test.tsx`) covering repeat shortcut, back shortcut (single parent, disabled on entry menu, multi-parent), and direct-dial allow-list round-trip and validation errors.

## Slice 4 · Verification & archive
- [ ] 4.1 Run all applicable tiers (lint, unit + coverage floors, integration on `atsapbx_test_antigravity`, console lint/typecheck/coverage, `make docs`, `make check-collab --require-claim`).
- [ ] 4.2 Archive `ivr-menu-shortcuts`, validate `openspec validate --specs --strict`, rebase on `develop` (after PR #7 merges), regenerate protos if needed, and update PR for cross-agent review.
