# Call flows

## Purpose

Routes a call to a tenant's number through a versioned flow: business hours, holidays and an IVR menu, executed over ARI with no generated dialplan (D-89, D-90; refactor to a typed graph is D-91).

## Requirements

### Requirement: A DID can route through a time-based flow

The system SHALL let a tenant attach a DID to a flow with an open and a
closed destination and a UTC business window. An inbound call SHALL ring
the open destination inside the window and the closed destination on a
holiday or outside it. A DID SHALL NOT be both a flow and a direct
inbound number.

#### Scenario: Open hours ring the open destination
- **WHEN** a DID enters a flow inside its business window and not on a holiday
- **THEN** the call rings the flow's open destination

#### Scenario: Closed hours and holidays use the closed destination
- **WHEN** the call arrives outside the window or on a holiday
- **THEN** the call rings the closed destination

#### Scenario: A closed flow with no destination refuses
- **WHEN** the closed branch has no destination
- **THEN** the call is refused rather than left silent

### Requirement: Flow revisions are published and rollbackable

The system SHALL keep published flow revisions immutable and SHALL let an
administrator publish a new revision or make an older one active. Every
publish and rollback SHALL be audited.

#### Scenario: Publishing a revision
- **WHEN** an administrator publishes a new configuration
- **THEN** a new immutable revision becomes active and the prior one remains available

#### Scenario: Rolling back
- **WHEN** an administrator activates an earlier revision
- **THEN** the same configuration routes new calls again

### Requirement: A flow can play a prompt and route on a digit

The system SHALL let a published flow revision define a prompt, up to ten
DTMF digit branches, a timeout and no-input/invalid destinations. On an
open, non-holiday call it SHALL answer the caller, play the prompt and
route to the branch for the first digit. It SHALL stop the prompt and
timeout when a valid digit arrives.

#### Scenario: A digit routes the caller
- **WHEN** a caller in an open flow presses a configured digit
- **THEN** the prompt stops and the call rings that branch's extension

#### Scenario: No input or invalid input uses its fallback
- **WHEN** the timeout expires without a digit, or the digit has no branch
- **THEN** the call routes to the configured no-input/invalid destination, or ends with a stable reason when none is set

#### Scenario: Closed/holiday never enters the menu
- **WHEN** the flow is closed or the day is a holiday
- **THEN** the call uses the closed destination and no prompt is played

### Requirement: Menu revisions are validated before publish

The system SHALL refuse a menu with a digit outside 0–9, a destination
that does not exist, or a prompt-less menu. A published revision SHALL be
immutable and a live call SHALL keep the revision it started on.

#### Scenario: A bad destination is refused
- **WHEN** an administrator publishes a menu branch to a missing extension
- **THEN** the publish is refused and the previous revision remains active

### Requirement: Editing a flow in the console starts from its whole active revision

The console SHALL open an existing flow's edit dialog with every field of
its active revision: destinations, business hours, prompt, menu branches,
menu timeout, and the no-input and invalid destinations. Publishing
without edits SHALL produce a revision whose configuration equals the
active one. A create or publish refusal SHALL be shown inside the open
dialog, and the dialog SHALL stay open with the administrator's input.

#### Scenario: Republishing without edits keeps the menu
- **WHEN** an administrator opens Publish on a flow whose active revision has a menu, and publishes without changing anything
- **THEN** the new revision has the same prompt, menu branches, timeout and fallback destinations as the previous one

#### Scenario: A refused publish is visible in the dialog
- **WHEN** the server refuses a publish (for example, a menu without a prompt)
- **THEN** the refusal is announced inside the open dialog and the entered values are kept

#### Scenario: A refused create is visible in the dialog
- **WHEN** the server refuses a new flow (for example, a DID already in use)
- **THEN** the refusal is announced inside the open Add dialog and the entered values are kept

### Requirement: Malformed menu entries are refused, never dropped

The console SHALL refuse to send a menu entry that is not `digit=extension`,
whose digit is outside 0–9, whose digit repeats, or whose extension is not
one of the tenant's extensions. It SHALL name the offending entry and send
nothing.

#### Scenario: An unknown extension is named
- **WHEN** an administrator enters `1=1001, 2=9999` and 9999 is not an extension
- **THEN** the dialog shows an error naming `2=9999` and no publish request is sent

#### Scenario: A duplicate digit is refused
- **WHEN** an administrator enters `1=1001, 1=1002`
- **THEN** the dialog shows an error naming digit 1 and no publish request is sent

### Requirement: Rolling back a flow is confirmed

The console SHALL ask for confirmation, naming the flow and the target
version, before it rolls a flow back. Declining SHALL send nothing.

#### Scenario: Declined rollback changes nothing
- **WHEN** an administrator clicks Roll back on v1 and declines the confirmation
- **THEN** no rollback request is sent and the active version is unchanged

#### Scenario: Accepted rollback names what it does
- **WHEN** an administrator clicks Roll back on v1 of flow "Main line"
- **THEN** the confirmation names "Main line" and v1, and accepting it makes v1 the active version

### Requirement: Call flows are offered to administrators only

The server lets only a person who may manage flows read or change flows
and holidays. The console SHALL therefore show Call flows in the
navigation only to a person who may administer the tenant. A person
without that right who opens the Call flows address SHALL see a plain
statement that managing call flows needs administrator rights, and the
console SHALL send no flow or holiday request for them.

#### Scenario: A non-administrator is not offered Call flows
- **WHEN** an agent or supervisor is signed in
- **THEN** the navigation has no Call flows entry

#### Scenario: A non-administrator opening the address is told why
- **WHEN** an agent opens /flows directly
- **THEN** the page says administrator rights are needed and no flow or holiday request is sent
