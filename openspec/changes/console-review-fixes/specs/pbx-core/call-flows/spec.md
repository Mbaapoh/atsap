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

### Requirement: Holidays are edited by administrators only

The console SHALL show the holiday form and the Remove action only to a
person who may administer the tenant. Everyone who may view call flows
SHALL still see the holiday list.

#### Scenario: A non-administrator sees the list only
- **WHEN** a person without administration rights opens Call flows
- **THEN** the holidays are listed and no Add holiday form or Remove action is shown
