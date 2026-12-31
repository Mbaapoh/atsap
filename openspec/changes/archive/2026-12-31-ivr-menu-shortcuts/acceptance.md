# Acceptance: `ivr-menu-shortcuts`

Product-owner acceptance review for `ivr-menu-shortcuts` (D-104).

| ID | Persona | Requirement | Verdict | Evidence |
|---|---|---|---|---|
| AC-F2-1 | Tenant admin | Add a "Repeat this menu" option in one click without manually picking step IDs or creating `goto` nodes | **PASS** | `FlowEditor.tsx` Repeat button (`draft.test.ts`, `editor.test.tsx`, `e2e/flows.spec.ts`), compiles to `menu.options[key] = currentMenuID` |
| AC-F2-2 | Tenant admin | Add a "Back to previous menu" option in one click from a submenu (including submenus reached through `play` or `schedule`), disabled on the entry menu with a clear note, and showing a deterministic sorted picker when reached from 2+ parent menus | **PASS** | `parentMenus` + `backToParentMenu` (`draft.test.ts`, `editor.test.tsx`, `e2e/flows.spec.ts`) |
| AC-F4-1 | Tenant admin | Optionally restrict direct dialling on a menu to specific extensions and same-length ascending ranges (up to 64 entries), with clear inline validation and empty default allowing all tenant extensions | **PASS** | `FlowMenuNode.direct_dial_allow = 8`, `ValidateDirectDialAllow`, `FlowEditor.tsx`, `TestFlowStore_GraphRoundTripsDirectDialAllow`, `TestPublishFlow_DirectDialAllowValidatedAndPersisted`, `editor.test.tsx`, `e2e/flows.spec.ts` |
| AC-F4-2 | Caller / security | A caller dialling a disallowed existing extension hears the exact same behaviour as an unknown extension (no prefix or length existence oracle) | **PASS** | `stepDirectDial` uses `dir.Filter(m.AllowsDirectDial)` (`api/internal/pbx/domain/direct_dial_allow_test.go` : `TestStep_DirectDialAllowList`) |
| AC-F4-3 | Operator | Existing revisions without `direct_dial_allow` continue to work unchanged and rollback impact for non-empty lists is documented | **PASS** | `json:"direct_dial_allow,omitempty"` (`flowdoc/direct_dial_allow_test.go`), documented in `docs/lld/LLD-03-pbx-core.md` |

## Recorded spec deviations

- **`Allowed extensions (optional)` input visibility (`FlowEditor.tsx`):** The `specs/console/spec.md` requirement states "When `direct_dial` is enabled on a menu node, the flow editor SHALL allow entering an optional list…". The shipped editor renders the `Allowed extensions (optional)` field on every menu node even while `direct_dial` is unchecked, so administrators can view, preserve, or fix an allow list that the server still validates on publish when `direct_dial` is `false` (and ignores at runtime). Accepted because it prevents hidden publish refusals without weakening validation.
