# Design: `ivr-menu-shortcuts`

## D1 · Editor shortcuts compile to existing node references (F2)

- **Repeat this menu:** sets `menu.options[key] = currentMenuID`. At runtime the interpreter already handles jumping back to the menu node and replaying its prompt.
- **Back to previous menu:** sets `menu.options[key] = parentMenuID`, where `parentMenuID` is derived from the draft graph by finding the parent menu node with an option edge pointing to `currentMenuID`. If multiple parent menus point to the same submenu, the editor offers the deterministic parent list (or uses the single parent directly); if no parent menu exists (e.g. entry menu), the shortcut is disabled.
- **No new destination kind / no graph model change:** exported JSONB graphs look identical to manually wired options.

## D2 · Optional direct-dial allow list per menu (F4)

- **Proto contract:** add `repeated string direct_dial_allow = 8;` to `FlowMenuNode` (fields `1..7` already in use; `8` is free and untouched by `pbx-queues`).
- **Domain model:** add `DirectDialAllow []string` to `domain.MenuNode`.
  - Empty slice = **all tenant extensions allowed** (default, preserves existing behavior).
  - Non-empty slice = each entry must match either:
    - a single numeric extension (`^[0-9]{1,16}$`), or
    - an ascending inclusive numeric range (`^[0-9]{1,16}-[0-9]{1,16}$` with `start <= end`, and same digit length or numeric comparison documented clearly).
  - Cap at `MaxDirectDialAllowEntries = 64` per menu to prevent pathological configs.
- **Matching semantics (prefix + exact, no oracle):**
  - Numeric comparison for ranges (e.g. `200-299` matches `200`, `250`, `299`, and does **not** match `199` or `300`).
  - In `stepDirectDial`, when `len(m.DirectDialAllow) > 0`:
    - When checking whether a partial `number` can still become a valid extension, require both `dir.HasExtensionPrefix(number)` and `m.AllowsDirectDialPrefix(number)` (or filter at `dialNumber` time).
    - Wait: filtering **only** at `dialNumber` time avoids leaking which extensions exist via inter-digit timeout differences, OR checking `m.AllowsDirectDial(number)` right before `dialNumber` returns `EventRouteFailed` (invalid input) identically for missing and disallowed extensions — **zero existence oracle**.
    - Even better: check `m.AllowsDirectDial(number)` before `dialNumber(number)`, so disallowed extensions always fail as `EventRouteFailed` (invalid input) inside the menu.
    - When a tenant has `DirectDialAllow = ["200-299"]` and someone dials `300`, `stepDirectDial` treats it as invalid input (same path as an unknown extension).
- **Backward compatibility:** no migration required. Older stored JSONB graphs lack `direct_dial_allow`, unmarshal as `nil`, and allow all tenant extensions.

## D3 · No-input announcement remains silent

- Per D-104, a menu no-input timeout re-prompts silently (no announcement); invalid-option announcement remains for invalid keys and failed dials only.
- Existing interpreter behavior already matches this; add a dedicated regression test asserting it explicitly.

## Risks & Mitigations

- **Rebase with PR #7 (`pbx-queues`):** `pbx-queues` touches queue RPCs/messages (`lines 1118+` in `pbx.proto`) and does not touch `FlowMenuNode`. After PR #7 merges, rebase and regenerate `buf generate` / `npm run gen`.
- **Single-digit menu option vs direct-dial prefix:** existing `waitForOption` rule in `stepDirectDial` is preserved untouched.
- **Multi-parent submenu for "Back":** editor deterministically resolves single parent or lets the author pick which parent menu to target.
