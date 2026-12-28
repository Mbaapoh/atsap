# Design: `ivr-menu-shortcuts`

## D1 · Editor shortcuts compile to option edges (F2)

- **Repeat this menu:** sets `menu.options[key] = currentMenuID`. At runtime the interpreter already handles following an option edge back to the menu node and replaying its prompt.
- **Back to previous menu:** sets `menu.options[key] = parentMenuID`. It does **not** create a `goto` node (`GotoNode` ends the flow).
- **Parent discovery (cycle-safe backward walk):** starting at `currentMenuID`, walk incoming edges across `menu.options`, `play.next`, and `schedule.{open,closed,holiday}` (stopping on visited nodes) to collect the nearest enclosing menu node(s) — so a submenu reached through an intermediate `play` or `schedule` node still finds its parent menu.
  - **0 parents** (e.g. the entry menu): shortcut is disabled with a short helper note.
  - **1 parent:** shortcut immediately writes `menu.options[key] = parentMenuID`.
  - **2+ parents:** shortcut presents a deterministic picker (sorted by node ID) so the author chooses which parent menu to target.
- **No new destination kind / no graph model change:** exported JSONB graphs are identical to manually wired menu options.

## D2 · Optional direct-dial allow list per menu (F4)

- **Proto contract:** add `repeated string direct_dial_allow = 8;` to `FlowMenuNode` (fields `1..7` already in use; `8` is free and untouched by `pbx-queues`).
- **Domain model:** add `DirectDialAllow []string` to `domain.MenuNode`.
  - Empty slice = **all tenant extensions allowed** (default, preserves existing behavior).
  - Non-empty slice = capped at `MaxDirectDialAllowEntries = 64` entries per menu. Entries are **not** trimmed at the API/domain boundary (surrounding whitespace is refused; the console editor trims comma-separated tokens before submitting). Each entry must be either:
    - a single numeric extension matching `^[0-9]{1,16}$` (leading zeros preserved exactly, e.g. `"0200"`), or
    - an ascending inclusive same-length numeric range matching `^[0-9]{1,16}-[0-9]{1,16}$` with `len(start) == len(end)` and `start <= end` (so leading zeros like `"0200-0299"` are unambiguous; `"200-299"` matches `"200"`..`"299"`, while `"90-110"` and `"300-200"` are rejected).
  - Validation always runs on publish even when `direct_dial` is `false`, so invalid entries are never stored silently. At runtime the allow list is ignored when `direct_dial` is `false`.
- **No-oracle enforcement in `stepDirectDial`:**
  - When `len(m.DirectDialAllow) > 0`, `stepDirectDial` limits the `Directory` to allowed numbers via `dir = dir.Filter(m.AllowsDirectDial)` before calling `dir.HasExtensionPrefix(number)` and `dir.MaxExtensionLength()`.
  - Because both prefix matching and maximum length see only allowed tenant extensions, a disallowed extension — including one sharing a prefix with an allowed entry (e.g. `2001` when only `200` is allowed) or a longer extension affecting `MaxExtensionLength` — behaves identically to an unknown extension (**zero existence oracle**).
  - On `#` termination and `EventInterDigitTimeout` (after the single-key option check), `stepDirectDial` checks `m.AllowsDirectDial(ev.Collected)` and returns `EventRouteFailed` when disallowed, so a disallowed shorter extension can never be dialled.
- **JSONB codec (`flowdoc`) & rollback impact:**
  - `flowdoc` decodes with `DisallowUnknownFields()`. The new field uses `json:"direct_dial_allow,omitempty"`.
  - Existing stored JSONB graphs lack `direct_dial_allow`, decode as `nil`, and allow all tenant extensions (no migration needed).
  - **Rollback impact:** rolling back to an older `atsap-api` binary that predates `ivr-menu-shortcuts` will still decode any revision whose `direct_dial_allow` is empty (because `omitempty` omits the key), but it **will refuse to decode** a newly saved revision with a non-empty `direct_dial_allow` until the field is cleared or the binary is upgraded again. Document this in `docs/lld/03-pbx-core.md`.

## D3 · No-input timeout behavior (D-104 confirmation)

- D-104 confirms the existing `openspec/specs/pbx-core/call-flows/spec.md` requirement: a timeout re-prompts silently without the invalid-option announcement. No delta requirement is added; existing tests already cover this.

## Risks & Mitigations

- **Rebase with PR #7 (`pbx-queues`):** `pbx-queues` touches queue RPCs/messages (`lines 1118+` in `pbx.proto`) and does not touch `FlowMenuNode`. After PR #7 merges, rebase and regenerate `buf generate` / `npm run gen`.
- **Single-digit menu option vs direct-dial prefix:** existing `waitForOption` rule in `stepDirectDial` is preserved untouched.
- **Multi-parent submenu for "Back":** deterministic sorted picker lets the author choose explicitly.
- **Binary rollback with non-empty `direct_dial_allow`:** mitigated by `omitempty` for unaffected flows; documented explicitly for flows that opt into the allow list.
