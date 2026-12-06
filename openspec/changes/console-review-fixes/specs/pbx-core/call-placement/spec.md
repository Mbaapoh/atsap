## ADDED Requirements

### Requirement: Outbound protection is entered in currency units and validated

The console SHALL take the daily and monthly spend caps in the same
currency units as route cost (up to six decimals), and convert them to
micros for the API. It SHALL show the stored caps in the same units. It
SHALL refuse, with a field error and without sending, a negative or
malformed cap, a blocked prefix that is not `+` or digits, a
non-positive call threshold or window, and an end time that is not after
the start time. 0 SHALL still mean unlimited.

#### Scenario: A cap in units is stored as micros
- **WHEN** an administrator enters a daily cap of `5.25` and saves
- **THEN** the policy is saved with a daily cap of 5,250,000 micros and the form shows `5.25`

#### Scenario: A malformed cap is refused in the form
- **WHEN** an administrator enters `-1` or `abc` as a cap
- **THEN** the field shows an error and no save request is sent
