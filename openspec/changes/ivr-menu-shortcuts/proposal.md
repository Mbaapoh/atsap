# IVR menu shortcuts and direct-dial allow list

## Ownership

- Owner: Antigravity. Branch: `change/ivr-menu-shortcuts` (from `develop` at `0e85df8`), merged into `develop` by PR after cross-agent review (`docs/COLLABORATION.md`).
- Migrations reserved: none (flow graphs are stored as JSONB documents; absent `direct_dial_allow` defaults to empty = all tenant extensions).
- Contract files: `api/proto/atsapbx/v1/pbx.proto` (`FlowMenuNode.direct_dial_allow = 8` only; additive, zero overlap with `pbx-queues`).

## Why

D-104 settled three open IVR acceptance items with industry-standard defaults:
1. **IVR F2 ("Repeat this menu" and "Back to previous menu"):** admins need one-click editor shortcuts to repeat the current menu or return to the parent menu without manually wiring node IDs or introducing a new destination kind.
2. **IVR F4 (optional direct-dial allow list per menu):** when direct-dial is enabled on a menu, tenants should be able to restrict reachable extensions via an allow list of extensions and numeric ranges (e.g. `200`, `200-299`). An empty allow list continues to allow all tenant extensions, so existing menus keep working unchanged.
3. **IVR no-input announcement:** none. A timeout re-prompts silently; the invalid-option announcement stays for invalid keys and failed dials only.

## What Changes

- **Editor shortcuts (console, F2):**
  - The flow editor offers **"Repeat this menu"** and **"Back to previous menu"** actions when configuring a menu option.
  - Both compile directly to existing graph node references (`options[key] = currentNodeID` for Repeat, `options[key] = parentMenuNodeID` for Back).
  - No new `NodeKind` or `FlowDestination` kind is added; the graph schema remains backwards compatible.
  - "Back to previous menu" is shown/enabled only when the menu has a deterministic parent menu reachable in the draft graph (otherwise disabled with a short helper note).
- **Direct-dial allow list (`pbx-core` + proto + console, F4):**
  - Add `repeated string direct_dial_allow = 8;` to `FlowMenuNode` in `api/proto/atsapbx/v1/pbx.proto`.
  - Add `DirectDialAllow []string` to `domain.MenuNode` and JSONB flow-graph codec (`api/internal/pbx/postgres/flowdoc/`).
  - Validate allow-list entries in `domain` (each entry is a numeric extension `^[0-9]+$` or an ascending inclusive range `^[0-9]+-[0-9]+$`; trimmed, no empty entries, bounded count). Reject `direct_dial_allow` entries if invalid; ignore at runtime when `DirectDial` is false.
  - Enforce the allow list in `domain.stepDirectDial`: when non-empty, only digits matching an allowed extension or range may be collected/dialled; disallowed numbers follow the existing invalid-input path (no existence oracle).
  - Add an optional allow-list field in the console flow editor when `direct_dial` is enabled, with inline format validation.
- **No-input silence (documented confirmation):**
  - Confirm in the delta spec and tests that menu no-input timeouts re-prompt silently (no announcement), while invalid-option announcements remain for invalid keys and failed dials only.

## Out of Scope

- No new destination kind or `NodeKind`.
- No database migration (JSONB backward compatible).
- No changes to queue routing, agents, or `pbx-queues` RPCs.
- No change to the inter-digit timeout (`DirectDialInterDigitSeconds = 2`).

## Affected Contracts

- `api/proto/atsapbx/v1/pbx.proto`: `FlowMenuNode.direct_dial_allow = 8` (additive only; `buf breaking` clean).
- Regenerated files (in implementation commits): `api/internal/genproto/**`, `console/src/api/gen/**`, `docs/api/openapi.yaml`.
