## ADDED Requirements

### Requirement: A trial tenant's extension limit applies inside the installation's cap

The system SHALL refuse a new extension for a trial tenant once the
tenant holds as many extensions as the lower of its trial limit and the
installation's extension cap. The refusal SHALL be an entitlement
refusal, not a permission refusal. It SHALL name the limit, and it SHALL
never remove or hide existing extensions. A converted trial SHALL be
bound by the installation's cap alone.

#### Scenario: The sixth extension of a trial is refused
- **WHEN** a trial with a limit of 5 holds 5 extensions and its administrator creates another
- **THEN** the request is refused with "Your trial allows 5 extensions" as a failed precondition, and nothing is created

#### Scenario: Two concurrent creations cannot exceed the limit
- **WHEN** a trial holds 4 extensions and two creations run at the same time
- **THEN** exactly one succeeds

#### Scenario: Conversion lifts the trial limit
- **WHEN** a trial holding 5 extensions is converted and its administrator creates another
- **THEN** the extension is created, subject only to the installation's cap
