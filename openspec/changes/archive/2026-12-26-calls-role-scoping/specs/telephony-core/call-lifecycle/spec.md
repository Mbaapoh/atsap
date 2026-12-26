## MODIFIED Requirements

### Requirement: A tenant's calls are listable through the API

The system SHALL let an authorized caller list the calls of their own tenant, newest first, page by page, optionally filtered by state, direction and a time range. Each entry SHALL carry only platform-defined fields — identifier, direction, state, source and destination numbers, start, answer and end times, duration and termination reason — and SHALL never carry a channel, bridge or other engine identifier. The listing SHALL apply the call-record role rule (reporting/call-records, D-88): a caller without an administrator or supervisor role SHALL receive only calls in which their membership is a participant, no request field or filter SHALL widen that scope, and administrators and supervisors SHALL receive the tenant's calls.

#### Scenario: A placed call appears in the list

- **WHEN** a call has been placed in the tenant and the caller lists calls
- **THEN** that call appears first, with its direction, numbers, state and timestamps

#### Scenario: Another tenant's calls never appear

- **WHEN** a caller lists calls
- **THEN** no call of any other tenant is returned, and naming another tenant in the request is refused

#### Scenario: Filters narrow the list

- **WHEN** a caller lists calls filtered by state, direction or time range
- **THEN** only calls matching every filter are returned

#### Scenario: No engine identifier is listed

- **WHEN** calls are listed, including calls that failed during setup
- **THEN** no field contains a channel, bridge or engine endpoint identifier

#### Scenario: An agent lists only the calls they took part in

- **WHEN** an agent lists calls in a tenant holding their own call and a colleague's call
- **THEN** only their own call is returned, including while it is still in flight, and filters apply within that scope

#### Scenario: A supervisor or administrator lists the tenant's calls

- **WHEN** a supervisor or a tenant administrator lists calls
- **THEN** every call of the tenant matching the filters is returned, whoever took part in it

## ADDED Requirements

### Requirement: A call's detail is visible only to those who may list it

The public call query SHALL apply the same role rule as the call listing. A caller without an administrator or supervisor role who asks for a call in which their membership is not a participant SHALL receive the same not-found outcome, with the same message, as for a call that does not exist or belongs to another tenant. The not-found message SHALL NOT carry storage error text.

#### Scenario: An agent reads a call they took part in

- **WHEN** an agent queries a call in which they are a participant
- **THEN** the call is returned with its state, timestamps and participants

#### Scenario: An agent's query for a colleague's call looks like a miss

- **WHEN** an agent queries a call of their tenant in which they are not a participant
- **THEN** the response is not-found, identical in code and message to the response for an identifier that exists nowhere

#### Scenario: A supervisor reads any call of the tenant

- **WHEN** a supervisor or a tenant administrator queries any call of their tenant
- **THEN** the call is returned

#### Scenario: The console's call history shows an agent only their calls

- **WHEN** an agent opens Call history or the Overview in the console
- **THEN** only the calls they took part in are listed, because the server returns only those, and the page says in words that it shows the calls they took part in
