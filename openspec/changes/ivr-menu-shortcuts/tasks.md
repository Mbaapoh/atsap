# Tasks: `ivr-menu-shortcuts`

## Slice 1 · Contract, codec, and domain validation (F4)
- [ ] 1.1 Add `repeated string direct_dial_allow = 8;` to `FlowMenuNode` in `api/proto/atsapbx/v1/pbx.proto`, regenerate Go/TS/OpenAPI (`buf generate`, `npm run gen`), update `docs/API.md`, and verify `make proto`.
- [x] 1.2 Add `DirectDialAllow []string` to `domain.MenuNode`, implement allow-list parsing/validation (`MaxDirectDialAllowEntries = 64`, single `^[0-9]{1,16}$` or same-length ascending `start-end`, strict whitespace rejection — entries are not trimmed), and `AllowsDirectDial(number string) bool` with unit tests.
- [ ] 1.3 Wire `direct_dial_allow` (`json:"direct_dial_allow,omitempty"`) through `api/internal/pbx/postgres/flowdoc/`, proto mapper (`api/internal/pbx/rpc/`), and `ivrflow.GraphValidator` (validate even when `direct_dial` is `false`); add unit + integration tests on `atsapbx_test_antigravity`. (`flowdoc` codec + unit tests done; proto mapper waits on `1.1`.)
- [ ] 1.4 **Slice-1 gate:** `make lint`, Go unit + coverage floors, integration on `atsapbx_test_antigravity`, `make proto`, `make docs`.

## Slice 2 · Interpreter enforcement (F4)
- [x] 2.1 Enforce `DirectDialAllow` in `domain.stepDirectDial` by limiting `dir` via `dir.Filter(m.AllowsDirectDial)` for both `HasExtensionPrefix` and `MaxExtensionLength`, and checking `m.AllowsDirectDial(ev.Collected)` on `#` and `EventInterDigitTimeout` (zero existence oracle; ignored when `direct_dial` is `false`).
- [x] 2.2 Add unit tests proving: exact match, range match, leading-zero same-length range, boundary exclusion, disallowed existing extension indistinguishable from unknown extension (including shared prefix and `MaxExtensionLength`), disabled `direct_dial` ignores list, and empty list backward compatibility.
- [ ] 2.3 **Slice-2 gate:** `make lint`, Go unit + race + coverage floors, and integration tests on `atsapbx_test_antigravity`.

## Slice 3 · Console flow editor shortcuts & allow-list UI (F2, F4)
- [x] 3.1 Add cycle-safe pure helper in `console/src/features/flows/graph.ts` to find enclosing parent menu(s) (walking back through `menu.options`, `play.next`, `schedule.{open,closed,holiday}`) and compile "Repeat this menu" / "Back to previous menu" to `menu.options` edges (not `goto` nodes), with unit tests.
- [ ] 3.2 Update `console/src/features/flows/FlowEditor.tsx`, `adapter.ts`, and console MSW mocks (`console/src/api/mocks/`) to expose "Repeat this menu" and "Back to previous menu" shortcuts (single parent, sorted multi-parent picker, disabled on entry menu) and the optional `direct_dial_allow` input with inline validation.
- [ ] 3.3 Add component tests (`editor.test.tsx`, `flows.test.tsx`) covering repeat shortcut, back shortcut (direct parent, through `play` node, multi-parent picker, disabled on entry), and `direct_dial_allow` round-trip and validation errors (bad entry, descending/mismatched range, >64 entries).
- [ ] 3.4 **Slice-3 gate:** console lint, typecheck, coverage floors, and browser mocked E2E (`console-e2e`).

## Slice 4 · Docs, verification, and archive
- [ ] 4.1 Amend `docs/DECISIONS.md` D-104 (F2 compiles to option edges, not `goto` nodes), update `docs/lld/03-pbx-core.md` (allow-list format, directory-filtered no-oracle rule, `omitempty` rollback behavior) and `docs/API.md`; write `openspec/changes/ivr-menu-shortcuts/coverage.md` and `acceptance.md`.
- [ ] 4.2 Run all applicable tiers (lint, unit + coverage floors, integration on `atsapbx_test_antigravity`, race, console lint/typecheck/coverage/E2E, `make quality`, `make secrets`, `make docs`, `make check-collab --require-claim`).
- [ ] 4.3 Archive `ivr-menu-shortcuts`, validate `openspec validate --specs --strict`, rebase on `develop` (after PR #7 merges), regenerate protos if needed, and mark PR #9 ready for cross-agent review.
