## ADDED Requirements

### Requirement: Screening refuses a call over the tenant's concurrent-call limit

When a tenant has a concurrent-call limit (a trial), Screening SHALL
count that tenant's calls that are not yet terminated, under a per-tenant
lock. When the count has reached the limit, Screening SHALL refuse the
new call before any capacity is reserved and before any external
contact. The installation's licensed capacity SHALL still apply to every
call. A tenant without a limit SHALL be screened exactly as before. An
emergency call SHALL never be refused by this limit, and a call in
progress SHALL never be ended by it.

#### Scenario: The third concurrent call of a trial is refused
- **WHEN** a trial with a limit of 2 has two calls in progress and a third call is set up
- **THEN** the third call is refused with a capacity reason naming the tenant limit, the installation's channel count is unchanged, and the two calls continue

#### Scenario: Concurrent setups cannot exceed the limit
- **WHEN** a trial with a limit of 2 has one call in progress and two calls are set up at the same moment
- **THEN** exactly one of them proceeds

#### Scenario: An emergency call ignores the tenant limit
- **WHEN** a trial at its concurrent-call limit dials an emergency number
- **THEN** the call is placed

#### Scenario: A tenant without a limit is unaffected
- **WHEN** a normal tenant sets up calls
- **THEN** Screening applies only the installation's capacity and compliance, as before
