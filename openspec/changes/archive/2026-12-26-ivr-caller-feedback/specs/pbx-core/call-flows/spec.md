## MODIFIED Requirements

### Requirement: A flow can play a prompt and route on a digit

The system SHALL let a `menu` node define a prompt, options for the keys
0–9, `*` and `#`, a timeout, a retry count (default 2 for a new menu; a menu converted from a v1 revision keeps 0, its D-90 behaviour), optional direct
dial, and no-input/invalid branches. It SHALL answer the caller, play the
prompt, and follow the option for the key pressed, stopping the prompt
and timer. Invalid input or a timeout SHALL replay the prompt until the
retries are used, then follow the fallback branch. Before replaying the
prompt after invalid input (a key with no option, or a dialled number no
extension has) the system SHALL play a stock "not a valid option"
announcement; it SHALL NOT play it after a timeout, after a matched key,
or before the fallback.

#### Scenario: A digit routes the caller
- **WHEN** a caller presses a configured key
- **THEN** the prompt stops and the call follows that option's node

#### Scenario: The menu re-prompts before falling back
- **WHEN** a caller presses nothing for the timeout and retries remain
- **THEN** the prompt plays again, and only after the last retry does the call follow the no-input branch, or end with `ivr_no_input` when none is set

#### Scenario: A wrong key is announced before the re-prompt
- **WHEN** a caller presses a key with no option and retries remain
- **THEN** the caller hears the stock invalid-option announcement and then the prompt again

#### Scenario: A timeout re-prompts without the announcement
- **WHEN** a caller presses nothing for the timeout and retries remain
- **THEN** the prompt plays again with no invalid-option announcement

#### Scenario: The last miss falls back without the announcement
- **WHEN** a caller's key is invalid and the retries are used up
- **THEN** no announcement plays and the call follows the invalid branch, or ends with `ivr_invalid_input`

#### Scenario: A converted v1 menu is unchanged
- **WHEN** a caller presses a key with no option on a menu converted from a v1 revision (retries 0)
- **THEN** the call follows its invalid branch at once and no announcement plays

#### Scenario: No input or invalid input uses its fallback
- **WHEN** the retries are used up without a valid key
- **THEN** the call follows the no-input or invalid branch, or ends with `ivr_no_input`/`ivr_invalid_input` when none is set

#### Scenario: Direct dial reaches an extension
- **WHEN** direct dial is on and the caller keys a tenant extension number
- **THEN** the call rings that extension

#### Scenario: Closed/holiday never enters the menu
- **WHEN** the schedule branch taken is closed or holiday
- **THEN** no menu prompt on the open branch is played

### Requirement: Menu revisions are validated before publish

The system SHALL refuse to publish or activate a revision that has a
missing entry, a menu or play step without a prompt, an unreachable node, a dead end
(a node with no next step that is not a destination or a hang-up), a
reference to a missing node, a cycle that can be taken without caller
input, menu nesting deeper than five (counting flow hops), an unknown
destination kind or one reserved for a later change, a missing extension,
flow or schedule, a reference to another tenant's object (refused as not
found, revealing nothing of it), or an external number the tenant's
outbound policy refuses. Each refusal SHALL name the node. In the console
a refusal that names a node SHALL appear on that node's field, focused and
marked invalid, with the administrator's input kept. A published
revision SHALL be immutable, a publish SHALL apply to the next call, and
a call in progress SHALL keep the revision it started on.

#### Scenario: A bad destination is refused
- **WHEN** an administrator publishes an option to a missing extension
- **THEN** the publish is refused naming the node, and the previous revision remains active

#### Scenario: A play step without a prompt is refused
- **WHEN** an administrator publishes a `play` step with no prompt
- **THEN** the publish is refused naming the node, and the previous revision remains active

#### Scenario: A reserved destination kind is refused
- **WHEN** a revision routes to a `queue` before queues exist
- **THEN** the publish is refused

#### Scenario: Too deep a menu is refused
- **WHEN** menus nest six levels deep
- **THEN** the publish is refused

#### Scenario: A menu without a prompt is refused
- **WHEN** an administrator publishes a revision with a menu node that has no prompt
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
