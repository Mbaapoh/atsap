## ADDED Requirements

### Requirement: Outbound protection is entered in route-cost units and validated

The console SHALL take the daily and monthly spend caps in the same
units as route cost (up to six decimals), convert them to micros for the
API, and show stored caps in those units. It SHALL refuse, with a field
error and without sending, a cap that is negative, not a number or has
more than six decimals, a blocked prefix that is not an optional `+`
followed by digits, and a call threshold or window that is negative or
not a whole number. It SHALL accept what the server accepts: 0 for a cap
means unlimited, 0 for the threshold turns anomaly detection off, an end
time before the start time is an overnight window, and equal times mean
business all day.

#### Scenario: A cap in units is stored as micros
- **WHEN** an administrator enters a daily cap of `5.25` and saves
- **THEN** the policy is saved with a daily cap of 5,250,000 micros, and after a reload the form shows `5.25`

#### Scenario: A malformed cap is refused in the form
- **WHEN** an administrator enters `-1` or `abc` as a cap
- **THEN** the field shows an error and no save request is sent

#### Scenario: A malformed blocked prefix is refused
- **WHEN** an administrator enters `+44, 9a` as blocked prefixes
- **THEN** the field names `9a` and no save request is sent

#### Scenario: Server-valid settings are accepted
- **WHEN** an administrator sets the threshold to 0 and business hours from 22:00 to 06:00
- **THEN** the policy is saved as entered
