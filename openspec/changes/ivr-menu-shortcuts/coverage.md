# Coverage: `ivr-menu-shortcuts`

Maps every `#### Scenario` in both `ivr-menu-shortcuts` (D-104) delta specs —
`specs/console/spec.md` (6 scenarios) and `specs/pbx-core/call-flows/spec.md`
(8 new scenarios + 16 unchanged regression scenarios across the two modified
requirements) — to its automated tests across Go unit (U), wire (W),
Postgres/application integration (I), console component (C), and browser
mocked E2E (B).

> **Traceability notes:**
> - `docs/API.md:67` was updated in PR #61 (`0eb22da`, merged to `develop` at `7e65587`), documenting `FlowMenuNode.direct_dial_allow = 8`.
> - Console UI & tests from PR #62 (`360b7d7`) landed on `develop` via PR #65 (`080f144`) and are merged into this branch at `ef9aaca`.
> - Recorded spec deviation (`FlowEditor.tsx` renders `Allowed extensions (optional)` even while `direct_dial` is unchecked so admins can inspect/fix server-validated lists): see `acceptance.md`.

## `specs/console/spec.md` — Requirement: IVR menu editor shortcuts compile to existing option edges

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Repeat this menu targets the current menu node | U | `console/src/features/flows/draft.test.ts` : `"compiles repeatMenu to a menu option edge without creating a goto node"` | 3.1 |
| | C | `console/src/features/flows/editor.test.tsx` : `"supports Repeat this menu and Back to previous menu shortcuts without goto nodes"` | 3.3 |
| | B | `console/e2e/flows.spec.ts` : `"flows: menu shortcuts and direct-dial allow list"` | 3.4 |
| Back to previous menu targets the single parent menu node | U | `console/src/features/flows/draft.test.ts` : `"finds a direct parent and parents reached through play or schedule branches"`, `"compiles backToParentMenu to a menu option edge without creating a goto node"` | 3.1 |
| | C | `console/src/features/flows/editor.test.tsx` : `"supports Repeat this menu and Back to previous menu shortcuts without goto nodes"` | 3.3 |
| | B | `console/e2e/flows.spec.ts` : `"flows: menu shortcuts and direct-dial allow list"` | 3.4 |
| Back to previous menu finds a parent through a play node | U | `console/src/features/flows/draft.test.ts` : `"finds a direct parent and parents reached through play or schedule branches"`, `"returns only the nearest enclosing menu in a 3-level chain with back-edges"`, `"terminates safely on cycles among intermediate non-menu nodes"` | 3.1 |
| | C | `console/src/features/flows/editor.test.tsx` : `"supports Repeat this menu and Back to previous menu shortcuts without goto nodes"` | 3.3 |
| | B | `console/e2e/flows.spec.ts` : `"flows: menu shortcuts and direct-dial allow list"` | 3.4 |
| Multi-parent submenu presents a deterministic parent picker | U | `console/src/features/flows/draft.test.ts` : `"returns multiple parent menus sorted deterministically by node ID"`, `"compiles backToParentMenu to a menu option edge without creating a goto node"` | 3.1 |
| | C | `console/src/features/flows/editor.test.tsx` : `"offers a sorted parent picker when a submenu has multiple enclosing parent menus"` | 3.3 |
| Back shortcut is disabled when no parent menu exists | U | `console/src/features/flows/draft.test.ts` : `"returns no parent menus for the entry menu, missing nodes, or non-menu nodes"`, `"ignores menu noInput and invalid branches when discovering parent menus"` | 3.1 |
| | C | `console/src/features/flows/editor.test.tsx` : `"supports Repeat this menu and Back to previous menu shortcuts without goto nodes"` | 3.3 |

## `specs/console/spec.md` — Requirement: Console flow editor configures optional direct-dial allow list

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Allow list saves and reloads with the menu node | U | `console/src/features/flows/draft.test.ts` : `"keeps direct_dial_allow when reading a graph and sending it back unchanged"` | 3.3 |
| | C | `console/src/features/flows/editor.test.tsx` : `"round-trips and validates direct_dial_allow locally and on server refusal"` | 3.3 |
| | C | `console/src/api/mocks/flow.test.ts` : `"accepts voicemail and voicemail_main destinations on flows, and refuses disabled mailboxes or non-empty voicemail_main ref"` *(valid & invalid `directDialAllow` on `FlowMenuNode`)* | 3.2 |
| | B | `console/e2e/flows.spec.ts` : `"flows: menu shortcuts and direct-dial allow list"` | 3.4 |

## `specs/pbx-core/call-flows/spec.md` — Requirement: Optional direct-dial allow list per IVR menu

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Empty allow list allows all tenant extensions | U | `api/internal/pbx/domain/direct_dial_allow_test.go` : `TestValidateDirectDialAllow/accepts_empty_list`, `TestMenuNode_AllowsDirectDial`, `TestStep_DirectDialAllowList/empty_allow_list_keeps_all_tenant_extensions_reachable` | 1.2, 2.2 |
| | U | `api/internal/pbx/postgres/flowdoc/direct_dial_allow_test.go` : `TestFlowdoc_DirectDialAllowRoundTripAndOmitEmpty` | 1.3 |
| | W | `api/internal/pbx/rpc/handler_test.go` : `TestFlows_GraphWire` | 1.1, 1.3 |
| | I | `api/internal/pbx/postgres/flow_store_integration_test.go` : `TestFlowStore_GraphRoundTripsDirectDialAllow` | 1.3 |
| Allow list restricts direct dial to listed extensions and ranges | U | `api/internal/pbx/domain/direct_dial_allow_test.go` : `TestValidateDirectDialAllow/accepts_single_extensions,_leading_zeros,_and_same-length_ascending_ranges`, `TestMenuNode_AllowsDirectDial`, `TestExtensionNumbers_Filter`, `TestStep_DirectDialAllowList/allowed_extension_collects_and_dials_normally`, `TestStep_DirectDialAllowList/disallowed_shorter_extension_fails_on_#_and_inter-digit_timeout` | 1.2, 2.2 |
| | U | `api/internal/pbx/postgres/flowdoc/direct_dial_allow_test.go` : `TestFlowdoc_DirectDialAllowRoundTripAndOmitEmpty` | 1.3 |
| | W | `api/internal/pbx/rpc/handler_test.go` : `TestFlows_GraphWire` | 1.1, 1.3 |
| | I | `api/internal/pbx/postgres/flow_store_integration_test.go` : `TestFlowStore_GraphRoundTripsDirectDialAllow` | 1.3 |
| | I | `api/internal/pbx/application/flows_integration_test.go` : `TestPublishFlow_DirectDialAllowValidatedAndPersisted` | 1.3 |
| Leading-zero same-length range matches unambiguously | U | `api/internal/pbx/domain/direct_dial_allow_test.go` : `TestValidateDirectDialAllow/accepts_single_extensions,_leading_zeros,_and_same-length_ascending_ranges`, `TestValidateDirectDialAllow/refuses_leading_zero_mismatch`, `TestMenuNode_AllowsDirectDial` | 1.2 |
| | I | `api/internal/pbx/postgres/flow_store_integration_test.go` : `TestFlowStore_GraphRoundTripsDirectDialAllow` | 1.3 |
| Disallowed existing extension is indistinguishable from an unknown extension | U | `api/internal/pbx/domain/direct_dial_allow_test.go` : `TestExtensionNumbers_Filter`, `TestStep_DirectDialAllowList/disallowed_existing_extension_fails_at_prefix_identically_to_unknown_extension`, `TestStep_DirectDialAllowList/disallowed_extension_sharing_prefix_with_allowed_entry_does_not_collect`, `TestStep_DirectDialAllowList/max_extension_length_ignores_disallowed_longer_extensions`, `TestStep_DirectDialAllowList/single-key_option_with_only_disallowed_prefix_routes_immediately` | 2.1, 2.2 |
| Allow list configured with direct dial disabled is validated and ignored at runtime | U | `api/internal/pbx/domain/direct_dial_allow_test.go` : `TestValidateMenuLimits_DirectDialAllow/validates_allow_list_even_when_direct_dial_is_false`, `TestStep_DirectDialAllowList/direct_dial_false_ignores_the_allow_list` | 1.2, 2.2 |
| | U | `api/internal/pbx/ivrflow/graph_validator_test.go` : `TestGraphValidator_DirectDialAllowValidatedEvenWhenDisabled` | 1.3 |
| | I | `api/internal/pbx/application/flows_integration_test.go` : `TestPublishFlow_DirectDialAllowValidatedAndPersisted` | 1.3 |
| More than 64 allow-list entries is refused on publish | U | `api/internal/pbx/domain/direct_dial_allow_test.go` : `TestValidateDirectDialAllow/accepts_exactly_64_entries_and_refuses_65` | 1.2 |
| | C | `console/src/features/flows/editor.test.tsx` : `"round-trips and validates direct_dial_allow locally and on server refusal"` | 3.3 |

## `specs/pbx-core/call-flows/spec.md` — Requirement (modified): Menu revisions are validated before publish

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Invalid direct-dial allow-list entry is refused **(new)** | U | `api/internal/pbx/domain/direct_dial_allow_test.go` : `TestValidateDirectDialAllow` (`refuses_empty_entry`, `refuses_whitespace`, `refuses_non-numeric`, `refuses_descending_range`, `refuses_mismatched_digit_length`, `refuses_leading_zero_mismatch`, `refuses_trailing_dash`, `refuses_leading_dash`, `refuses_double_dash`, `refuses_too_long`) | 1.2 |
| | U | `api/internal/pbx/ivrflow/graph_validator_test.go` : `TestGraphValidator_DirectDialAllowValidatedEvenWhenDisabled` | 1.3 |
| | I | `api/internal/pbx/application/flows_integration_test.go` : `TestPublishFlow_DirectDialAllowValidatedAndPersisted` | 1.3 |
| | C | `console/src/features/flows/editor.test.tsx` : `"round-trips and validates direct_dial_allow locally and on server refusal"` | 3.3 |
| | B | `console/e2e/flows.spec.ts` : `"flows: menu shortcuts and direct-dial allow list"` | 3.4 |
| A bad destination is refused | — | regression: `pbx-ivr-flow-graph` tests stay green (`ivrflow/graph_validator_test.go`, `postgres/flow_store_integration_test.go`) | — |
| A reserved destination kind is refused | — | regression: `pbx-ivr-flow-graph` tests stay green (`TestGraphValidator_ReservedKindRefused`) | — |
| A missing or disabled queue is refused | — | regression: `pbx-queues` tests stay green (`TestGraphValidator_QueueMissingOrDisabledRefused`) | — |
| Too deep a menu is refused | — | regression: `pbx-ivr-flow-graph` tests stay green (`TestGraphValidator_DepthCountsFlowHops`) | — |
| A menu without a prompt is refused | — | regression: `pbx-ivr-flow-graph` tests stay green (`TestGraphValidator_StructuralRefusalsNameTheNode/menu_without_prompt`) | — |
| A play step without a prompt is refused | — | regression: `pbx-ivr-flow-graph` tests stay green (`flows.spec.ts` play prompt test) | — |
| A refused prompt is shown on the node's field | — | regression: `pbx-ivr-flow-graph` tests stay green (`flows.spec.ts` prompt refusal tests) | — |
| An unreachable node is refused | — | regression: `pbx-ivr-flow-graph` tests stay green (`TestGraphValidator_StructuralRefusalsNameTheNode/unreachable`) | — |
| A dead end is refused | — | regression: `pbx-ivr-flow-graph` tests stay green (`TestGraphValidator_StructuralRefusalsNameTheNode/dead_end`) | — |
| A cycle without caller input is refused | — | regression: `pbx-ivr-flow-graph` tests stay green (`TestGraphValidator_StructuralRefusalsNameTheNode/input-free_cycle`) | — |
| A reference to another tenant's object is refused as not found | — | regression: `pbx-ivr-flow-graph` tests stay green (`TestGraphValidator_MissingReferencesAreNotFoundWithoutEchoingTheRef`) | — |
| A call in progress keeps the revision it started on | — | regression: `pbx-ivr-flow-graph` tests stay green (`postgres/flow_store_integration_test.go`) | — |

## `specs/pbx-core/call-flows/spec.md` — Requirement (modified): Editing a flow in the console starts from its whole active revision

| Scenario | Tier | Test (file : name) | Task |
|---|---|---|---|
| Republishing without edits keeps the direct-dial allow list **(new)** | U | `console/src/features/flows/draft.test.ts` : `"keeps direct_dial_allow when reading a graph and sending it back unchanged"` | 3.3 |
| | C | `console/src/features/flows/editor.test.tsx` : `"republishes a menu with direct_dial_allow unchanged without editing the field"` | 3.3 |
| Republishing without edits keeps the menu | — | regression: `console/src/features/flows/flows.test.tsx` : `"republishes a flow with a menu unchanged"`, `console/e2e/flows.spec.ts` : `"call flows: create a flow, then publish it unchanged and keep its menu"` | — |
| Republishing a multi-level flow keeps every level | — | regression: `console/src/features/flows/flows.test.tsx` : `"republishes a two-level flow with star and hash options unchanged"`, `console/e2e/flows.spec.ts` : `"call flows: a two-level flow republished unchanged sends the same graph"` | — |
| A refused publish is visible in the dialog | — | regression: `console/src/features/flows/flows.test.tsx` : `"shows a refused publish inside the open dialog and keeps the input"`, `console/e2e/flows.spec.ts` : `"call flows: a refused publish is announced inside the dialog"` | — |
| A refused create is visible in the dialog | — | regression: `console/src/features/flows/flows.test.tsx` : `"shows a refused create inside the open dialog and keeps the input"`, `console/e2e/flows.spec.ts` : `"call flows: a refused create is announced inside the Add dialog"` | — |

## Gate results

Run on the merged tree (`change/ivr-menu-shortcuts-docs-41` with `origin/develop` merged at `ef9aaca`, including PR #61 proto/API/domain and PR #65 console UI):

- **Proto breaking (`buf breaking`):** `cd api && buf breaking --against '../.git#branch=origin/develop,subdir=api'` → `buf breaking: clean`
- **Proto lint (`buf lint`):** `cd api && buf lint` → `buf lint exit=100` (pre-existing on `develop`: `SignInResponse` in `proto/atsapbx/v1/auth.proto:31,67`, `FlowResponse` in `proto/atsapbx/v1/pbx.proto:56,57,59,60`, `HolidaysResponse` in `proto/atsapbx/v1/pbx.proto:63-65`; zero findings on `FlowMenuNode.direct_dial_allow`)
- **Go lint:** `cd api && golangci-lint run --allow-parallel-runners --build-tags=integration,e2e ./internal/pbx/...` → `0 issues.`
- **Go unit & coverage floor (`./scripts/coverage-go.sh`):** `DONE 2285 tests, 1 skipped in 29.745s` / `unit 46 packages` / `Go coverage (unit): 85.6% of 11313 statements (floor 85.5%)`
- **Go race (`go test -race -count=1 ./internal/pbx/...`):** PASS (`acl/asterisk` 1.035s, `acl/sipprobe` 2.643s, `domain` 10.505s, `ingress` 1.026s, `ivrflow` 1.040s, `ports` 1.023s, `postgres/flowdoc` 1.030s, `rpc` 1.341s)
- **Go integration (scratch DB `atsapbx_test_antigravity`):**
  - `go test -tags=integration -p 1 -count=1 ./internal/pbx/ivrflow/... ./internal/pbx/rpc/... ./internal/pbx/domain/... ./internal/pbx/postgres/...` → `ok atsap-api/internal/pbx/ivrflow 0.006s`, `ok atsap-api/internal/pbx/rpc 0.114s`, `ok atsap-api/internal/pbx/domain 1.681s`, `ok atsap-api/internal/pbx/postgres 397.157s`, `ok atsap-api/internal/pbx/postgres/flowdoc 0.004s`
  - `go test -tags=integration -p 1 -count=1 -v -run "TestPublishFlow_DirectDialAllowValidatedAndPersisted|TestResolveDirectDial_" ./internal/pbx/application` → `PASS: TestPublishFlow_DirectDialAllowValidatedAndPersisted (6.10s)`, `PASS: TestResolveDirectDial_DialledNumberResolvesUnderTenantScope (5.98s)` (`ok atsap-api/internal/pbx/application 12.093s`)
- **Secrets (`make secrets` / `gitleaks`):** `scanned ~21924932 bytes (21.92 MB) in 976ms`, `no leaks found` (`gitleaks: OK`)
- **SCA (`osv-scanner`, `Makefile` `LICENCE_ALLOWLIST`):** `Total 0 packages affected by 0 known vulnerabilities (0 Critical, 0 High, 0 Medium, 0 Low, 0 Unknown) from 1 ecosystem.` / `0 license violations` (`osv-scanner: OK`)
- **Go vulnerability check (`govulncheck`):** `No vulnerabilities found.` / `Your code is affected by 0 vulnerabilities.` (`govulncheck: OK`)
- **Console audit (`npm audit`):** `found 0 vulnerabilities` (`npm audit: OK`)
- **Console typecheck, lint, unit/component coverage, and Playwright E2E:**
  - `npx tsc --noEmit` → PASS
  - `npm run lint` (`oxlint --type-aware --deny-warnings src e2e`) → `Found 0 warnings and 0 errors. Finished in 1.3s on 261 files with 245 rules using 8 threads.`
  - `npx vitest run --coverage` → `Test Files 62 passed (62)`, `Tests 994 passed (994)`, `Statements : 98.02% ( 5604/5717 )`, `Branches : 92.09% ( 3590/3898 )`, `Functions : 99.23% ( 1816/1830 )`, `Lines : 98.95% ( 4823/4874 )`
  - Playwright `e2e/flows.spec.ts` → `19 passed (55.0s)`
- **Docs & collaboration checks:**
  - `./scripts/check-docs.sh` → `== docs checks passed ==`
  - `./scripts/check-collab.sh --require-claim` → `== collaboration checks passed ==`
