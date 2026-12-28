## Purpose

How the operator learns that a deployed installation is unhealthy:
health and metrics exposed only internally, a defined alert set that
reaches a person, an external probe for a host that is entirely down,
and a visible record of every failed deploy.

## ADDED Requirements

### Requirement: Metrics are exposed only on the internal network

The app SHALL expose its operational metrics only to the installation's
internal network. Metric labels SHALL NOT carry phone numbers, personal
data, credentials or engine identifiers.

#### Scenario: Metrics are refused from outside
- **WHEN** a client outside the internal network requests the metrics path, directly or through the public origin
- **THEN** no metric is returned

#### Scenario: Metrics carry no personal data
- **WHEN** the metrics are read after calls and sign-ins
- **THEN** no series label contains a phone number, an email, a credential or an engine channel identifier

### Requirement: The operator is alerted on the defined conditions

A deployed installation SHALL raise an alert to the operator's address,
naming the environment, when: the app is not ready for two minutes; the
engine is down; disk use passes 80 % (warning) or 90 % (page); a public
certificate expires within 14 days; the last backup is older than 26
hours; the weekly restore check failed or is overdue; the host audit
fails; bans or failed sign-ins spike; voice quality degrades; or the
event outbox lags.

#### Scenario: The app stops being ready
- **WHEN** the app's readiness check fails for two minutes
- **THEN** the operator receives an alert naming the environment and the failing dependency

#### Scenario: A certificate nears expiry
- **WHEN** the certificate presented on the HTTPS, SIP-TLS or TURN-TLS port expires within 14 days
- **THEN** the operator receives a warning naming the port

#### Scenario: A backup is missed
- **WHEN** no backup has succeeded for 26 hours
- **THEN** the operator receives an alert

#### Scenario: The disk fills
- **WHEN** a monitored filesystem passes 90 % used
- **THEN** the operator receives a page naming the filesystem

### Requirement: A host that is entirely down is detected from outside

An external probe, independent of the host, SHALL check each
installation's readiness and certificate expiry at least every 15
minutes and SHALL confirm that the host's alerting is alive; a failure
SHALL notify the operator.

#### Scenario: The host is unreachable
- **WHEN** the host stops answering
- **THEN** the external probe fails within 15 minutes and the operator is notified

#### Scenario: Alerting itself is down
- **WHEN** the host's alert manager stops running while the app is up
- **THEN** the external probe reports it

### Requirement: A failed deploy is recorded and notified

A staging or production deploy that fails SHALL notify the operator and
leave a record naming the environment, the version and the failing step.

#### Scenario: A deploy fails its smoke test
- **WHEN** a deploy's smoke test fails
- **THEN** the deploy is marked failed, the operator is notified, and a record names the environment, the version and the smoke step
