# Call flows

## Purpose

Routes a call to a tenant's number through a versioned flow: business hours, holidays and an IVR menu, executed over ARI with no generated dialplan (D-89, D-90; refactor to a typed graph is D-91).

## Requirements

### Requirement: A DID can route through a time-based flow

The system SHALL let a tenant attach a DID to a flow whose revision
starts at an entry node. A `schedule` node SHALL choose its open, closed
or holiday branch from a named schedule evaluated in the schedule's IANA
time zone (the tenant default unless set): several ranges per weekday,
ranges that may cross midnight, and the tenant's holidays matched on the
local date. A DID SHALL NOT be both a flow and a direct inbound number, and a
refusal for that reason SHALL name the field and what holds the number
(a call flow or an inbound number) without naming another tenant's data.

#### Scenario: Open hours ring the open destination
- **WHEN** a call arrives inside one of the schedule's ranges for the local weekday and the local date is not a holiday
- **THEN** the call follows the open branch

#### Scenario: Weekends are closed unless a range covers them
- **WHEN** a schedule has Monday–Friday ranges only and a call arrives on a local Saturday
- **THEN** the call follows the closed branch

#### Scenario: The time zone decides the local time
- **WHEN** a schedule in `Africa/Douala` is open 08:00–17:00 and a call arrives at 07:30 UTC (08:30 local)
- **THEN** the call follows the open branch

#### Scenario: Closed hours and holidays use the closed destination
- **WHEN** the call arrives outside every range, or the local date is a tenant holiday
- **THEN** the call follows the closed branch, or the holiday branch for a holiday when one is set

#### Scenario: A closed flow with no destination refuses
- **WHEN** an administrator publishes a revision whose schedule node has no closed branch
- **THEN** the publish is refused as a dead end naming the node, and the previous revision remains active

#### Scenario: A branch that cannot be routed at call time ends the call with a reason
- **WHEN** a branch taken at call time cannot be routed (defence in depth, for example a target that disappeared after publish)
- **THEN** the call is ended with a stated reason rather than left silent

#### Scenario: A number already used is refused and named
- **WHEN** an administrator adds a flow on a number that is already a flow or an inbound number of the same tenant
- **THEN** the request is refused as already existing with a typed detail carrying the number and whether a flow or an inbound number holds it, and the console shows it on the Number field, focused, with the input kept

#### Scenario: Adding an inbound number on a flow's number is named
- **WHEN** an administrator adds an inbound number that is the number of one of the tenant's flows
- **THEN** the request is refused with the same detail naming a flow as the holder

#### Scenario: A number used by another tenant is not disclosed
- **WHEN** a number is used by a different tenant and an administrator adds it to their own tenant
- **THEN** the add is decided only on the administrator's own tenant, and no response mentions the other tenant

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

### Requirement: Malformed menu entries are refused, never dropped

The console SHALL refuse to send a revision in which a menu option has a
key outside 0–9, `*` and `#`, a key repeated within the same menu, no
destination, or an `extension` destination that is not one of the
tenant's extensions. It SHALL name the menu node and the offending key,
and send nothing.

#### Scenario: An unknown extension is named
- **WHEN** an administrator sets option 2 of a menu to extension 9999 and 9999 is not an extension
- **THEN** the editor shows an error naming that menu and key 2, and no publish request is sent

#### Scenario: A duplicate digit is refused
- **WHEN** an administrator gives key 1 two options in the same menu
- **THEN** the editor shows an error naming that menu and key 1, and no publish request is sent

#### Scenario: Star and hash are accepted keys
- **WHEN** an administrator sets options on `*` and `#`
- **THEN** the editor accepts them and the published revision routes those keys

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

### Requirement: Schedules can be overridden by hand

The system SHALL let an administrator force a schedule open or closed,
either until cleared or until the next scheduled transition, and SHALL
audit every change.

#### Scenario: Schedules are isolated per tenant
- **WHEN** a person of one tenant lists, reads, updates or deletes schedules
- **THEN** only that tenant's schedules are visible or changed, and another tenant's schedule id is answered as not found

#### Scenario: Closed until the next transition
- **WHEN** an administrator sets "closed until next" during open hours
- **THEN** calls follow the closed branch until the next scheduled opening, after which the schedule applies again

### Requirement: Revisions written before the graph keep routing identically

The system SHALL read a revision published before this change as the
equivalent graph, never rewriting it, so that it routes exactly as before
and rolling back to it is unchanged.

#### Scenario: Rolling back to an old revision
- **WHEN** an administrator activates a revision published with a single UTC window
- **THEN** calls route on that window on every day, exactly as before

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
