## ADDED Requirements

### Requirement: Optional direct-dial allow list per IVR menu

An IVR menu node SHALL accept an optional `direct_dial_allow` list (at most 64 entries) of single numeric extension numbers (`^[0-9]{1,16}$`, leading zeros preserved) or ascending inclusive same-length numeric ranges (`^[0-9]{1,16}-[0-9]{1,16}$` with `len(start) == len(end)` and `start <= end`). When empty or omitted, all tenant extensions SHALL remain reachable by direct dial. When non-empty and `direct_dial` is enabled, only matching extension numbers SHALL be collected or dialled; a disallowed existing extension SHALL fail with the same behavior and timing as an unknown extension (no existence oracle). When `direct_dial` is disabled, the allow list SHALL still be validated on publish and ignored at runtime.

#### Scenario: Empty allow list allows all tenant extensions
- **WHEN** a menu has `direct_dial = true` and `direct_dial_allow` empty or omitted
- **THEN** any valid tenant extension number can be direct-dialled

#### Scenario: Allow list restricts direct dial to listed extensions and ranges
- **WHEN** a menu has `direct_dial = true` and `direct_dial_allow = ["100", "200-299"]`
- **THEN** dialling `100` or `250` routes to the extension
- **AND** dialling `300` fails at the same prefix/invalid-input step as an unknown extension

#### Scenario: Leading-zero same-length range matches unambiguously
- **WHEN** a menu has `direct_dial = true` and `direct_dial_allow = ["0200-0299"]`
- **THEN** dialling `0250` routes to `0250`
- **AND** dialling `250` fails as invalid input

#### Scenario: Disallowed existing extension is indistinguishable from an unknown extension
- **WHEN** tenant extension `300` exists and a menu has `direct_dial = true` and `direct_dial_allow = ["200-299"]`
- **THEN** pressing `3` does not collect further digits and takes the same invalid-input path as a number no extension starts with

#### Scenario: Allow list configured with direct dial disabled is validated and ignored at runtime
- **WHEN** a menu has `direct_dial = false` and `direct_dial_allow = ["200-299"]`
- **THEN** publish validation accepts the valid list and runtime ignores it
- **AND** a menu with `direct_dial = false` and `direct_dial_allow = ["bad"]` is refused on publish

#### Scenario: More than 64 allow-list entries is refused on publish
- **WHEN** a menu specifies 65 entries in `direct_dial_allow`
- **THEN** publish validation refuses the graph naming the menu node

## MODIFIED Requirements

### Requirement: Menu revisions are validated before publish

The system SHALL refuse to publish or activate a revision that has a
missing entry, a menu without a prompt, an unreachable node, a dead end
(a node with no next step that is not a destination or a hang-up), a
reference to a missing node, a cycle that can be taken without caller
input, menu nesting deeper than five (counting flow hops), an unknown
destination kind or one reserved for a later change, an invalid
`direct_dial_allow` entry or more than 64 entries on a menu node, a
missing extension, flow, schedule or queue, a disabled queue, a queue
priority outside 0–9, a reference to another tenant's object (refused as
not found, revealing nothing of it), or an external number the tenant's
outbound policy refuses. Each refusal SHALL name the node. A published
revision SHALL be immutable, a publish SHALL apply to the next call, and
a call in progress SHALL keep the revision it started on.

#### Scenario: Invalid direct-dial allow-list entry is refused
- **WHEN** an administrator publishes a menu with `"300-200"`, `"90-110"`, `"abc"`, or an empty entry in `direct_dial_allow`
- **THEN** the publish is refused naming the menu node, and the previous revision remains active

#### Scenario: A bad destination is refused
- **WHEN** an administrator publishes an option to a missing extension
- **THEN** the publish is refused naming the node, and the previous revision remains active

#### Scenario: A reserved destination kind is refused
- **WHEN** a revision routes to a `ring_group` before ring groups exist
- **THEN** the publish is refused as not yet available

#### Scenario: A missing or disabled queue is refused
- **WHEN** an administrator publishes a revision whose `goto` names a queue that does not exist, is disabled, or belongs to another tenant
- **THEN** the publish is refused naming the node (another tenant's queue as not found), and the previous revision remains active

#### Scenario: Too deep a menu is refused
- **WHEN** menus nest six levels deep
- **THEN** the publish is refused

#### Scenario: A menu without a prompt is refused
- **WHEN** an administrator publishes a revision with a menu node that has no prompt
- **THEN** the publish is refused naming the node, and the previous revision remains active

#### Scenario: A play step without a prompt is refused
- **WHEN** an administrator publishes a `play` step with no prompt
- **THEN** the publish is refused naming the node, and the previous revision remains active

#### Scenario: A refused prompt is shown on the node's field
- **WHEN** the console publishes a menu with no prompt and the server refuses it naming that node
- **THEN** the step's Prompt field is focused, marked invalid and described by the refusal, the dialog stays open and the input is kept

#### Scenario: An unreachable node is refused
- **WHEN** an administrator publishes a revision with a node that no path from the entry reaches
- **THEN** the publish is refused naming the unreachable node, and the previous revision remains active

#### Scenario: A dead end is refused
- **WHEN** an administrator publishes a revision in which a node has no next step and is not a destination or a hang-up (for example a play node with no next, or a menu option with no node)
- **THEN** the publish is refused naming the node, and the previous revision remains active

#### Scenario: A cycle without caller input is refused
- **WHEN** an administrator publishes a revision in which a play or goto path returns to an earlier node without passing a menu that waits for a key
- **THEN** the publish is refused naming a node on the cycle, and the previous revision remains active

#### Scenario: A reference to another tenant's object is refused as not found
- **WHEN** a revision's `flow`, schedule or `extension` reference names an object that belongs to another tenant
- **THEN** the publish is refused as "not found" naming the node, and the refusal does not reveal the other tenant's object

#### Scenario: A call in progress keeps the revision it started on
- **WHEN** a revision is published or rolled back while a call is inside the flow
- **THEN** that call continues on the revision it started on, and the next call uses the newly active revision

### Requirement: Editing a flow in the console starts from its whole active revision

The console SHALL open an existing flow's editor with the whole graph of
its active revision: the entry, every schedule, menu, play, goto and
hangup node, and for each menu its prompt, options for every key
(0–9, `*`, `#`), timeout, retries, direct dial, `direct_dial_allow` and
the no-input and invalid branches, at every menu level. Publishing
without edits SHALL produce a revision whose graph equals the active one,
including a revision written before the graph and read as one. A create
or publish refusal SHALL be shown inside the open editor, and the editor
SHALL stay open with the administrator's input.

#### Scenario: Republishing without edits keeps the menu
- **WHEN** an administrator opens Publish on a flow whose active revision has a menu, and publishes without changing anything
- **THEN** the new revision has the same graph as the previous one: every menu's prompt, options, timeout, retries, direct dial and fallback branches

#### Scenario: Republishing without edits keeps the direct-dial allow list
- **WHEN** an administrator opens Publish on a flow whose active revision has a menu with `direct_dial_allow`, and publishes without changing anything
- **THEN** the new revision keeps the same `direct_dial_allow` entries on that menu

#### Scenario: Republishing a multi-level flow keeps every level
- **WHEN** an administrator republishes unchanged a flow whose menu option leads to a second menu with `*` and `#` options
- **THEN** both menus, their `*` and `#` options and every destination are unchanged in the new revision

#### Scenario: A refused publish is visible in the dialog
- **WHEN** the server refuses a publish (for example, a menu without a prompt)
- **THEN** the refusal is announced inside the open editor, naming the node, and the entered values are kept

#### Scenario: A refused create is visible in the dialog
- **WHEN** the server refuses a new flow (for example, a DID already in use)
- **THEN** the refusal is announced inside the open Add dialog and the entered values are kept
