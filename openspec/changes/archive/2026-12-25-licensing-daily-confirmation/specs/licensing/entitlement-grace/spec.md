## MODIFIED Requirements

### Requirement: Entitlement is confirmed on a schedule, never in the call path

The system SHALL attempt to confirm its entitlement on a recurring
schedule, and SHALL record when confirmation last succeeded.

The schedule SHALL attempt a confirmation when the installation starts
and thereafter whenever the last successful confirmation is more than one
day old, checking at least hourly.

The time of last successful confirmation SHALL advance only when the
configured confirmer confirms the entitlement. A failed confirmation
SHALL leave it unchanged, SHALL be logged as a warning, and SHALL NOT be
reported as an error to the scheduler.

An installation with no licence SHALL NOT attempt a confirmation.

No entitlement confirmation SHALL be performed during call setup or call
teardown. A call SHALL never wait on, or fail because of, an entitlement
confirmation attempt.

#### Scenario: Confirmation runs on its own schedule

- **WHEN** the scheduled entitlement confirmation runs and succeeds
- **THEN** the time of last successful confirmation is updated
- **AND** the licence state is valid

#### Scenario: A failed confirmation does not advance the last confirmed time

- **GIVEN** a licence whose last confirmation is two days old
- **WHEN** the scheduled confirmation runs and the confirmer refuses
- **THEN** the time of last successful confirmation is unchanged
- **AND** a warning is logged
- **AND** the licence state is the one its elapsed time gives

#### Scenario: An expired licence is not confirmed

- **GIVEN** a licence whose token has expired
- **WHEN** the scheduled confirmation runs with the local confirmer
- **THEN** the time of last successful confirmation is unchanged

#### Scenario: A tampered licence is not confirmed

- **GIVEN** a stored licence token whose signature no longer verifies
- **WHEN** the scheduled confirmation runs with the local confirmer
- **THEN** the time of last successful confirmation is unchanged

#### Scenario: No licence means no confirmation

- **GIVEN** the installation has no licence applied
- **WHEN** the scheduled confirmation runs
- **THEN** the confirmer is not called
- **AND** nothing is recorded

#### Scenario: Confirmation runs at start

- **GIVEN** a licence whose last confirmation is more than one day old
- **WHEN** the installation starts
- **THEN** a confirmation is attempted without waiting for the first scheduled interval

#### Scenario: A recent confirmation is not repeated

- **GIVEN** confirmation last succeeded less than one day ago
- **WHEN** the hourly check runs
- **THEN** no confirmation is attempted

#### Scenario: The schedule stops with the installation

- **WHEN** the installation shuts down
- **THEN** the scheduled confirmation stops without a further attempt

#### Scenario: An unreachable entitlement service does not affect calls

- **GIVEN** the entitlement service is unreachable
- **WHEN** calls are set up and torn down
- **THEN** every call behaves exactly as it would with the service
  reachable

#### Scenario: A slow entitlement service does not affect calls

- **GIVEN** the entitlement service is reachable but not responding
- **WHEN** a call is set up
- **THEN** the call setup does not wait on the confirmation attempt

## ADDED Requirements

### Requirement: The confirmer is selected by configuration and an unknown one refuses to start

The system SHALL select its entitlement confirmer from configuration,
defaulting to the local confirmer, which re-verifies the stored licence's
signature, expiry and instance. An unrecognised confirmer name SHALL stop
the installation from starting, naming the accepted values.

#### Scenario: The local confirmer is the default

- **GIVEN** no confirmer is configured
- **WHEN** the installation starts
- **THEN** the local confirmer is used

#### Scenario: An unknown confirmer fails startup

- **GIVEN** the configured confirmer name is not recognised
- **WHEN** the installation starts
- **THEN** startup fails with an error naming the accepted confirmers
