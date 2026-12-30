# Coverage: `ivr-menu-shortcuts`

Maps every `ivr-menu-shortcuts` (D-104) requirement and scenario to its
automated tests across Go unit (U), wire (W), Postgres/application
integration (I), console component (C), and browser mocked E2E (B).

## F2 · Menu editor shortcuts (Repeat / Back)

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Repeat compiles to `menu.options[key] = currentMenuID` (no `goto`) | U | `console/src/features/flows/draft.test.ts` : `repeatMenu` | 3.1 |
| | C | `console/src/features/flows/editor.test.tsx` : `"supports Repeat this menu and Back to previous menu shortcuts without goto nodes"` | 3.3 |
| | B | `console/e2e/flows.spec.ts` : `"flows: menu shortcuts and direct-dial allow list"` | 3.4 |
| Back disabled on entry menu (0 parents) with helper note | U | `console/src/features/flows/draft.test.ts` : `parentMenus` (entry menu) | 3.1 |
| | C | `console/src/features/flows/editor.test.tsx` : `"supports Repeat this menu and Back to previous menu shortcuts without goto nodes"` | 3.3 |
| Back resolves direct parent and parent through `play` / `schedule` (cycle-safe) | U | `console/src/features/flows/draft.test.ts` : `parentMenus` / `backToParentMenu` | 3.1 |
| | C | `console/src/features/flows/editor.test.tsx` : `"supports Repeat this menu and Back to previous menu shortcuts without goto nodes"` | 3.3 |
| | B | `console/e2e/flows.spec.ts` : `"flows: menu shortcuts and direct-dial allow list"` | 3.4 |
| Back offers deterministic sorted picker when 2+ enclosing parent menus exist | U | `console/src/features/flows/draft.test.ts` : `parentMenus` (multi-parent) | 3.1 |
| | C | `console/src/features/flows/editor.test.tsx` : `"offers a sorted parent picker when a submenu has multiple enclosing parent menus"` | 3.3 |

## F4 · Optional direct-dial allow list (`FlowMenuNode.direct_dial_allow = 8`)

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Allow-list syntax, 64-entry cap, whitespace rejection, leading-zero same-length ranges | U | `api/internal/pbx/domain/direct_dial_allow_test.go` : `TestValidateDirectDialAllow`, `TestValidateMenuLimits_DirectDialAllow`, `TestMenuNode_AllowsDirectDial` | 1.2 |
| Validated even when `direct_dial` is `false`, naming the node | U | `api/internal/pbx/ivrflow/graph_validator_test.go` : `TestGraphValidator_DirectDialAllowValidatedEvenWhenDisabled` | 1.3 |
| | I | `api/internal/pbx/application/flows_integration_test.go` : `TestPublishFlow_DirectDialAllowValidatedAndPersisted` | 1.3 |
| Wire & JSONB codec round-trip (empty list omitted for rollback compatibility) | U | `api/internal/pbx/postgres/flowdoc/direct_dial_allow_test.go` : `TestFlowdoc_DirectDialAllowRoundTripAndOmitEmpty` | 1.3 |
| | W | `api/internal/pbx/rpc/handler_test.go` : `TestFlows_GraphWire` | 1.1, 1.3 |
| | I | `api/internal/pbx/postgres/flow_store_integration_test.go` : `TestFlowStore_GraphRoundTripsDirectDialAllow` | 1.3 |
| Zero-oracle runtime enforcement in `stepDirectDial` (`dir.Filter`, shared prefix, `MaxExtensionLength`, `#`, inter-digit timeout, disabled `direct_dial`, empty default) | U | `api/internal/pbx/domain/interpreter_direct_dial_test.go` : direct-dial allow-list suite | 2.1, 2.2 |
| Console allow-list input, trimming, local & server refusal placement, round-trip | C | `console/src/features/flows/editor.test.tsx` : `"round-trips and validates direct_dial_allow locally and on server refusal"` | 3.3 |
| | C | `console/src/api/mocks/flow.test.ts` : valid & invalid `directDialAllow` on `FlowMenuNode` | 3.2 |
| | B | `console/e2e/flows.spec.ts` : `"flows: menu shortcuts and direct-dial allow list"` | 3.4 |

## Gate results

- `buf breaking --against '../.git#branch=origin/develop,subdir=api'` → clean
- `golangci-lint run --build-tags=integration,e2e ./internal/pbx/...` → `0 issues.`
- `go test -race -count=1 ./internal/pbx/domain/... ./internal/pbx/ivrflow/... ./internal/pbx/postgres/flowdoc/... ./internal/pbx/rpc/...` → PASS
- Scratch-DB integration (`atsapbx_test_antigravity`): `TestFlowStore_GraphRoundTripsDirectDialAllow`, `TestPublishFlow_DirectDialAllowValidatedAndPersisted`, `TestResolveDirectDial_*` → PASS
- Console: `npx tsc --noEmit` PASS, `npm run lint` (`0 warnings, 0 errors`), `vitest` (`6/6 files, 119/119 tests`), Playwright `e2e/flows.spec.ts` (`19/19 passed`)
- `./scripts/check-docs.sh` & `./scripts/check-collab.sh --require-claim` → PASS
