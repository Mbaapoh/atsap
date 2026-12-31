---
tier: heavy
directories: [api, console]
---

# IVR menu shortcuts and direct-dial allow list

## Ownership

- Owner: Antigravity. Branch: `change/ivr-menu-shortcuts` (from `develop` at `0e85df8`), merged into `develop` by PR after cross-agent review (`docs/COLLABORATION.md`).
- Migrations reserved: none (flow graphs are stored as JSONB documents; `direct_dial_allow` uses `omitempty` and defaults to empty = all tenant extensions).
- Contract files: `api/proto/atsapbx/v1/pbx.proto` (`FlowMenuNode.direct_dial_allow = 8` only; additive, zero overlap with `pbx-queues`).

## Why

D-104 settled three open IVR acceptance items with industry-standard defaults:
1. **IVR F2 ("Repeat this menu" and "Back to previous menu"):** admins need one-click editor shortcuts to repeat the current menu or return to the parent menu without manually wiring node IDs or introducing a new destination kind.
2. **IVR F4 (optional direct-dial allow list per menu):** when direct-dial is enabled on a menu, tenants should be able to restrict reachable extensions via an allow list of extensions and numeric ranges (e.g. `200`, `200-299`). An empty allow list continues to allow all tenant extensions, so existing menus keep working unchanged.
3. **IVR no-input announcement:** none (already specified in `openspec/specs/pbx-core/call-flows/spec.md`). D-104 confirms this existing behavior; this change does not alter it.

## What Changes

- **Editor shortcuts (console, F2):**
  - The flow editor offers **"Repeat this menu"** and **"Back to previous menu"** actions when configuring a menu option.
  - Both compile directly to existing **option edges** (`menu.options[key] = currentNodeID` for Repeat, `menu.options[key] = parentMenuNodeID` for Back) — **not** `goto` nodes (`GotoNode` ends the flow).
  - No new `NodeKind` or `FlowDestination` kind is added; the graph schema remains backwards compatible.
  - "Back to previous menu" finds enclosing parent menu(s) walking backwards through menu options as well as intermediate `play` and `schedule` nodes (cycle-safe). When one parent exists, it selects it directly; when multiple parents exist, it offers a deterministic parent picker; when none exists (e.g. entry menu), the shortcut is disabled with a helper note.
- **Direct-dial allow list (`pbx-core` + proto + console, F4):**
  - Add `repeated string direct_dial_allow = 8;` to `FlowMenuNode` in `api/proto/atsapbx/v1/pbx.proto`.
  - Add `DirectDialAllow []string` (`json:"direct_dial_allow,omitempty"`) to `domain.MenuNode` and JSONB flow-graph codec (`api/internal/pbx/postgres/flowdoc/`).
  - Validate allow-list entries in `domain` and publish validation (even when `direct_dial` is `false`, so invalid config is never saved silently); enforce at runtime only when `direct_dial` is `true`.
  - Enforce the allow list in `domain.stepDirectDial` by limiting the `Directory` to allowed numbers (`dir.Filter(m.AllowsDirectDial)`) for both `HasExtensionPrefix` and `MaxExtensionLength`, and checking `m.AllowsDirectDial(ev.Collected)` on `#`/inter-digit timeout, so a disallowed existing extension and an unknown extension fail identically (zero existence oracle).
  - Add an optional allow-list field in the console flow editor when `direct_dial` is enabled, with inline format validation.

## Out of Scope

- No new destination kind or `NodeKind` (and no `goto` nodes for F2).
- No database migration (JSONB backward compatible via `omitempty`).
- No changes to the existing silent no-input timeout requirement (`call-flows/spec.md`).
- No changes to queue routing, agents, or `pbx-queues` RPCs.
- No change to the inter-digit timeout (`DirectDialInterDigitSeconds = 2`).

## Affected Contracts

- `api/proto/atsapbx/v1/pbx.proto`: `FlowMenuNode.direct_dial_allow = 8` (additive only; `buf breaking` clean).
- `docs/API.md` and `docs/lld/03-pbx-core.md` (updated alongside implementation).
- Regenerated files (in implementation commits): `api/internal/genproto/**`, `console/src/api/gen/**`, `docs/api/openapi.yaml`.
