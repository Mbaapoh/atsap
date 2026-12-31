# console Specification

## Purpose

Defines operator-facing interaction rules for the AtsaPBX web console, starting with IVR menu editor shortcuts and optional direct-dial allow-list configuration.

## Requirements

### Requirement: IVR menu editor shortcuts compile to existing option edges

The console flow editor SHALL provide **"Repeat this menu"** and **"Back to previous menu"** shortcuts when editing a menu option. Both compile directly to existing `NodeID` references in `menu.options` (option edges, not `goto` nodes) without introducing a new destination kind or node kind.

#### Scenario: Repeat this menu targets the current menu node
- **WHEN** an admin selects "Repeat this menu" for key `*` on menu `main`
- **THEN** the draft graph sets `nodes.main.menu.options["*"] = "main"`

#### Scenario: Back to previous menu targets the single parent menu node
- **WHEN** menu `support` is reached directly from menu `main` and an admin selects "Back to previous menu" for key `0` on `support`
- **THEN** the draft graph sets `nodes.support.menu.options["0"] = "main"`

#### Scenario: Back to previous menu finds a parent through a play node
- **WHEN** menu `main` option `1` points to `play_intro`, whose `next` points to menu `support`
- **THEN** "Back to previous menu" on `support` resolves `main` as its parent menu and sets `nodes.support.menu.options["0"] = "main"`

#### Scenario: Multi-parent submenu presents a deterministic parent picker
- **WHEN** both menu `main` and menu `sales` reach menu `support`
- **THEN** "Back to previous menu" offers `main` and `sales` sorted by node ID and writes the selected menu's ID into `menu.options`

#### Scenario: Back shortcut is disabled when no parent menu exists
- **WHEN** an admin edits the entry menu with no incoming menu edges
- **THEN** the "Back to previous menu" shortcut is disabled

### Requirement: Console flow editor configures optional direct-dial allow list

When `direct_dial` is enabled on a menu node, the flow editor SHALL allow entering an optional list of allowed extensions and same-length numeric ranges (`direct_dial_allow`), showing inline validation errors for malformed entries, descending or mismatched-length ranges, or more than 64 entries.

#### Scenario: Allow list saves and reloads with the menu node
- **WHEN** an admin enables direct dial and enters `100, 200-299`
- **THEN** the draft graph stores `direct_dial_allow: ["100", "200-299"]`
