## MODIFIED Requirements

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

