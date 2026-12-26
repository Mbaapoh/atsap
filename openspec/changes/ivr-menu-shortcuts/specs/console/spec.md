## ADDED Requirements

### Requirement: IVR menu editor shortcuts compile to existing node edges
The console flow editor SHALL provide **"Repeat this menu"** and **"Back to previous menu"** shortcuts when editing a menu option. Both compile to existing `NodeID` references in `menu.options` without introducing a new destination kind or node kind.

#### Scenario: Repeat this menu targets the current menu node
- **WHEN** an admin selects "Repeat this menu" for key `*` on menu `main`
- **THEN** the draft graph sets `nodes.main.menu.options["*"] = "main"`

#### Scenario: Back to previous menu targets the parent menu node
- **WHEN** menu `support` is reached from menu `main` and an admin selects "Back to previous menu" for key `0` on `support`
- **THEN** the draft graph sets `nodes.support.menu.options["0"] = "main"`

#### Scenario: Back shortcut is disabled when no parent menu exists
- **WHEN** an admin edits the entry menu with no incoming menu option edges
- **THEN** the "Back to previous menu" shortcut is disabled

### Requirement: Console flow editor configures optional direct-dial allow list
When `direct_dial` is enabled on a menu node, the flow editor SHALL allow entering an optional list of allowed extensions and numeric ranges (`direct_dial_allow`), showing inline validation errors for malformed entries.

#### Scenario: Allow list saves and reloads with the menu node
- **WHEN** an admin enables direct dial and enters `100, 200-299`
- **THEN** the draft graph stores `direct_dial_allow: ["100", "200-299"]`
