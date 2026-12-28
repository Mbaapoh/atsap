## Purpose

Aggregate voice-quality telemetry from the media engine's RTCP reports,
so the operator can see and be alerted on packet loss, jitter and
estimated MOS per tenant and direction, without per-call storage.

## ADDED Requirements

### Requirement: RTCP reports become per-tenant quality metrics

The system SHALL turn the media engine's RTCP reports for each bridged
participant into packet-loss, jitter and estimated MOS observations,
labelled only with the tenant and the call direction. The estimated MOS
SHALL follow the E-model of HLD-07 §1.1 and SHALL be bounded to 1.0–4.5.
No observation SHALL carry a phone number or an engine identifier.

#### Scenario: A clean call scores high
- **WHEN** a participant's reports show no loss, low jitter and low round-trip time on G.711
- **THEN** the observed MOS is at least 4.0 and the loss observation is zero

#### Scenario: A lossy call scores low
- **WHEN** a participant's reports show 6 % loss and 160 ms jitter
- **THEN** the observed MOS is below 3.5

#### Scenario: Browser calls are measured too
- **WHEN** a browser phone call is bridged
- **THEN** its RTCP reports produce observations as a desk-phone call does

#### Scenario: A report for an unknown channel is ignored
- **WHEN** an RTCP report names a channel the platform does not correlate to a call
- **THEN** no observation is made and nothing is logged at warning level

### Requirement: Degraded voice quality raises an alert

The operator SHALL be alerted when more than 5 % of observed MOS values
over three minutes are below 3.5.

#### Scenario: Sustained bad quality alerts
- **WHEN** more than 5 % of MOS observations are below 3.5 for three minutes
- **THEN** a voice-quality warning is raised to the operator
