## MODIFIED Requirements

### Requirement: Flow nodes route to typed destinations

The system SHALL route a `goto` node to a typed destination: an
extension, another flow (entering its active revision), a queue (entering
it with the caller priority 0–9 the destination names), a mailbox
(`voicemail`, where the caller leaves a message after its unavailable
greeting), the voicemail menu (`voicemail_main`, which asks for a mailbox
number and its PIN), an external number, or hang-up. A `voicemail`
destination SHALL be refused at publish, naming the node, when its
mailbox is missing, disabled or belongs to another tenant (another
tenant's as not found). An external number SHALL be screened against the
tenant's outbound class and fraud guard both at publish and again at dial
time, through call placement. The reserved kinds `ring_group`,
`conference`, `park_lot` and `ai_agent` SHALL be refused as not yet
available until the change that provides each ships, and any other kind
SHALL be refused as unknown.

#### Scenario: A menu option enters a second-level flow
- **WHEN** a caller selects an option whose destination is another flow
- **THEN** the call enters that flow's active revision at its entry node

#### Scenario: A menu option enters a queue
- **WHEN** a caller selects an option whose destination is a queue with priority 3
- **THEN** the caller joins that queue as a waiting entry with priority 3 and hears the queue's treatment

#### Scenario: A menu option goes to a mailbox
- **WHEN** a caller selects an option whose destination is mailbox 1001
- **THEN** the caller hears 1001's unavailable greeting and can leave a message

#### Scenario: A menu option opens the voicemail menu
- **WHEN** a caller selects an option whose destination is the voicemail menu
- **THEN** the caller is asked for a mailbox number and its PIN

#### Scenario: A missing or disabled mailbox is refused
- **WHEN** an administrator publishes a revision whose `goto` names a mailbox that does not exist, is disabled, or belongs to another tenant
- **THEN** the publish is refused naming the node (another tenant's mailbox as not found), and the previous revision remains active

#### Scenario: An external destination obeys the outbound policy
- **WHEN** a destination is an international number and the tenant may not dial it
- **THEN** the publish is refused

#### Scenario: An external destination refused at dial time ends the call with a stated reason
- **WHEN** a caller reaches a published `external` destination after the tenant's outbound policy, spend cap or suspension has changed so the number may no longer be dialled
- **THEN** the number is not dialled and the call ends with a stated reason

#### Scenario: A mailbox disabled after publish ends the call with a stated reason
- **WHEN** a caller reaches a published `voicemail` destination whose mailbox was disabled after the publish
- **THEN** no greeting is played and the call is refused as unavailable with the reason `voicemail_unavailable`, never left silent

### Requirement: An object used by a flow cannot be deleted silently

The system SHALL refuse to delete an extension, a flow, a schedule or a
queue that an active flow revision of the same tenant routes to or uses,
naming the referring flows. An extension SHALL also count as used while
an active revision routes to its mailbox.

#### Scenario: Deleting an extension a flow uses
- **WHEN** an administrator deletes an extension that a published menu option rings
- **THEN** the deletion is refused and the response names the flow

#### Scenario: Deleting an extension whose mailbox a flow uses
- **WHEN** an administrator deletes an extension whose mailbox a `goto` node of an active revision names
- **THEN** the deletion is refused, the response names the referring flow, and the extension and its mailbox remain

#### Scenario: Deleting a flow another flow enters
- **WHEN** an administrator deletes a flow that another flow's active revision routes to with a `flow` destination
- **THEN** the deletion is refused, the response names the referring flow, and the flow remains

#### Scenario: Deleting a schedule a flow uses
- **WHEN** an administrator deletes a schedule that a schedule node of an active revision uses
- **THEN** the deletion is refused, the response names the referring flow, and the schedule remains

#### Scenario: Deleting a queue a flow uses
- **WHEN** an administrator deletes a queue that a `goto` node of an active revision enters
- **THEN** the deletion is refused, the response names the referring flow, and the queue remains
