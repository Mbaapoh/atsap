## Purpose

A tenant created by self sign-up is a trial: bounded in time, extensions,
concurrent calls and outbound reach. It is suspended when it ends, and a
platform administrator approves, extends, ends or converts it (D-110).

## ADDED Requirements

### Requirement: A trial has a length, limits and a visible end

A tenant created by sign-up SHALL be a trial with these values, taken
from the installation's sign-up setting when it is created:

- an end time, by default 14 days after creation;
- an extension limit, by default 5;
- a concurrent-call limit, by default 2;
- outbound calling not approved.

A later change to the setting SHALL NOT alter existing trials. A trial's
limits SHALL apply only within the installation's licence and SHALL
never raise it. The trial's state and end SHALL be returned to the
tenant's members with their memberships.

#### Scenario: Defaults apply to a new trial
- **WHEN** a trial is created with the default setting
- **THEN** it ends 14 days later, allows 5 extensions and 2 concurrent calls, and outbound calling is not approved

#### Scenario: A licence below the trial's limit wins
- **WHEN** the installation's extension cap is 3 and a trial allows 5
- **THEN** the trial can create at most 3 extensions

#### Scenario: Members see the trial's end
- **WHEN** a member of a trial signs in
- **THEN** their membership reports the trial and its end, and the console shows "Trial: N days left"

#### Scenario: A setting change does not alter existing trials
- **WHEN** a platform administrator changes the default length to 7 days
- **THEN** trials created before keep their end, and the next trial ends 7 days after it is created

### Requirement: A trial is reminded before it ends and suspended when it ends

The system SHALL email the trial's tenant administrators 3 days before
the end and again when it ends. When the end passes, the system SHALL
suspend the tenant within 15 minutes. Suspension SHALL block new sign-in
and new calls, SHALL leave active calls running (AC-01.7), and SHALL keep
every record. A member who signs in to an ended trial SHALL be told
"Your trial has ended" with the operator's contact, and not refused as
unknown. Each expiry SHALL be audited as a system action.

#### Scenario: A reminder is sent once
- **WHEN** a trial is 3 days from its end
- **THEN** each tenant administrator receives one reminder email, and the sweep sends no second one

#### Scenario: The trial ends
- **WHEN** a trial's end passes
- **THEN** within 15 minutes the tenant is suspended, the trial reads as expired, and an audit entry records the expiry by the system

#### Scenario: A call in progress survives expiry
- **WHEN** a trial ends while one of its calls is active
- **THEN** the call continues to its end, and no new call starts

#### Scenario: Signing in to an ended trial explains itself
- **WHEN** the administrator of an expired trial signs in with Google
- **THEN** the console says "Your trial has ended" with the operator's contact, and no session reaches the tenant

### Requirement: An ended trial is kept for 30 days and then marked for purge

The system SHALL keep an expired trial's data unchanged for 30 days.
After that it SHALL mark the trial as purge due and list it for platform
administrators. Marking SHALL delete nothing. Deletion SHALL happen only
through tenant offboarding.

#### Scenario: Thirty days after expiry
- **WHEN** a trial has been expired for 30 days
- **THEN** it reads as purge due in the Trials list, and all its records are still present

#### Scenario: Reactivation clears the purge mark
- **WHEN** a platform administrator extends a purge-due trial
- **THEN** the tenant is active again and the trial is no longer purge due

### Requirement: A platform administrator manages trials

A principal with a system-scope binding SHALL be able to do each of the
following through the public API:

- list trials across tenants with their state, end, limits, extension
  count and whether outbound calling is approved;
- approve outbound calling;
- extend a trial by 1 to 30 days at a time, which reactivates a suspended
  trial;
- end a trial now, which suspends it;
- convert a trial into a normal tenant, which removes its time and limits
  and keeps everything else.

Each action SHALL be audited in the trial's tenant with before and after
values. Nobody else SHALL perform them, and a tenant administrator SHALL
see only their own trial.

#### Scenario: The Trials view lists every trial
- **WHEN** a platform administrator opens Trials
- **THEN** every trial tenant is listed with its company name, administrator email, state, days left, extensions used out of its limit, and outbound approval

#### Scenario: Approving outbound calling
- **WHEN** a platform administrator approves outbound calling for a trial
- **THEN** the trial's extensions may dial national and international destinations within their outbound class and the tenant's outbound policy, and the approval is audited naming the administrator

#### Scenario: Extending a trial
- **WHEN** a platform administrator extends an expired trial by 7 days
- **THEN** the trial ends 7 days from now, the tenant is active, and its members can sign in again

#### Scenario: An extension beyond the bound is refused
- **WHEN** an extension of 0 or of 31 days is requested
- **THEN** it is refused with "Extend by 1 to 30 days"

#### Scenario: Converting a trial
- **WHEN** a platform administrator converts a trial
- **THEN** the tenant has no end, no trial limits and outbound calling as for any tenant, and its data, members and extensions are unchanged

#### Scenario: A tenant administrator cannot approve their own trial
- **WHEN** a trial's tenant administrator calls an approve, extend or convert RPC
- **THEN** it is refused as permission denied and the trial is unchanged

#### Scenario: Trial operations are audited
- **WHEN** any trial operation succeeds
- **THEN** the trial's tenant audit log has one entry with the actor, the action and the before and after values
