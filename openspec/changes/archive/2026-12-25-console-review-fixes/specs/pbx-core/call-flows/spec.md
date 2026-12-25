## ADDED Requirements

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
