## ADDED Requirements

### Requirement: Optional direct-dial allow list per IVR menu
An IVR menu node MAY specify an optional `direct_dial_allow` list of single extension numbers (`^[0-9]{1,16}$`) or ascending inclusive numeric ranges (`^[0-9]{1,16}-[0-9]{1,16}$`). When empty or omitted, all tenant extensions remain reachable by direct dial. When non-empty, only matching extension numbers are dialled; non-matching numbers are rejected as invalid input identically to unknown extensions.

#### Scenario: Empty allow list allows all tenant extensions
- **WHEN** a menu has `direct_dial = true` and `direct_dial_allow` empty or omitted
- **THEN** any valid tenant extension number can be direct-dialled

#### Scenario: Allow list restricts direct dial to listed extensions and ranges
- **WHEN** a menu has `direct_dial = true` and `direct_dial_allow = ["100", "200-299"]`
- **THEN** dialling `100` or `250` routes to the extension
- **AND** dialling `300` is rejected as invalid input with the same behavior as an unknown extension

#### Scenario: Invalid allow-list entry is refused on validation
- **WHEN** a flow graph contains a menu with a non-numeric, empty, or descending range entry (e.g. `"300-200"` or `"abc"`) in `direct_dial_allow`
- **THEN** validation refuses the graph naming the menu node

### Requirement: Silent menu no-input timeout re-prompt
A menu no-input timeout SHALL re-prompt silently without playing a separate no-input announcement. The invalid-option behavior applies only to invalid keys and failed dials.

#### Scenario: Timeout re-prompts without announcement
- **WHEN** a caller waits past a menu's `timeout_seconds` with retries remaining
- **THEN** the menu re-plays its prompt without emitting a no-input announcement command
