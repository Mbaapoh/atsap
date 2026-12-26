## MODIFIED Requirements

### Requirement: Flow nodes route to typed destinations

The system SHALL route a `goto` node to a typed destination: an
extension, another flow (entering its active revision), a queue (entering
it with the caller priority 0–9 the destination names), an external
number, or hang-up. An external number SHALL be screened against the
tenant's outbound class and fraud guard both at publish and again at dial
time, through call placement. The reserved kinds `ring_group`,
`voicemail`, `voicemail_main`, `conference`, `park_lot` and `ai_agent`
SHALL be refused as not yet available until the change that provides each
ships, and any other kind SHALL be refused as unknown.

#### Scenario: A menu option enters a second-level flow
- **WHEN** a caller selects an option whose destination is another flow
- **THEN** the call enters that flow's active revision at its entry node

#### Scenario: A menu option enters a queue
- **WHEN** a caller selects an option whose destination is a queue with priority 3
- **THEN** the caller joins that queue as a waiting entry with priority 3 and hears the queue's treatment

#### Scenario: An external destination obeys the outbound policy
- **WHEN** a destination is an international number and the tenant may not dial it
- **THEN** the publish is refused

#### Scenario: An external destination refused at dial time ends the call with a stated reason
- **WHEN** a caller reaches a published `external` destination after the tenant's outbound policy, spend cap or suspension has changed so the number may no longer be dialled
- **THEN** the number is not dialled and the call ends with a stated reason

### Requirement: Menu revisions are validated before publish

The system SHALL refuse to publish or activate a revision that has a
missing entry, a menu without a prompt, an unreachable node, a dead end
(a node with no next step that is not a destination or a hang-up), a
reference to a missing node, a cycle that can be taken without caller
input, menu nesting deeper than five (counting flow hops), an unknown
destination kind or one reserved for a later change, a missing extension,
flow, schedule or queue, a disabled queue, a queue priority outside 0–9,
a reference to another tenant's object (refused as not found, revealing
nothing of it), or an external number the tenant's outbound policy
refuses. Each refusal SHALL name the node. A published revision SHALL be
immutable, a publish SHALL apply to the next call, and a call in progress
SHALL keep the revision it started on.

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

### Requirement: An object used by a flow cannot be deleted silently

The system SHALL refuse to delete an extension, a flow, a schedule or a
queue that an active flow revision of the same tenant routes to or uses,
naming the referring flows.

#### Scenario: Deleting an extension a flow uses
- **WHEN** an administrator deletes an extension that a published menu option rings
- **THEN** the deletion is refused and the response names the flow

#### Scenario: Deleting a flow another flow enters
- **WHEN** an administrator deletes a flow that another flow's active revision routes to with a `flow` destination
- **THEN** the deletion is refused, the response names the referring flow, and the flow remains

#### Scenario: Deleting a schedule a flow uses
- **WHEN** an administrator deletes a schedule that a schedule node of an active revision uses
- **THEN** the deletion is refused, the response names the referring flow, and the schedule remains

#### Scenario: Deleting a queue a flow uses
- **WHEN** an administrator deletes a queue that a `goto` node of an active revision enters
- **THEN** the deletion is refused, the response names the referring flow, and the queue remains
