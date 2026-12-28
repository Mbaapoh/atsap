## Purpose

How a deployed installation (staging and production alike) keeps its
secrets: in one secrets manager per environment that is not reachable
from outside, read by each consumer with the least privilege it needs,
rotated, audited, backed up, and holding the recording store's platform
key so that key never reaches the application host.

## ADDED Requirements

### Requirement: Secrets live only in the secrets manager

Every secret of a deployed installation (engine, database, signing,
mail, identity-provider, licence, relay and backup credentials, and the
recording store's platform key) SHALL be held in the environment's
secrets manager. No secret SHALL be stored in the repository, in an
image, in CI configuration or a CI log, or in a plain file on the host's
disk, except the alerting mail credential, which SHALL be send-only and
readable only by the operator account. Rendered secrets SHALL exist only
in memory-backed storage. The secrets manager SHALL NOT be reachable from
outside the host or from containers outside its own internal network.

#### Scenario: No secret in the repository, images or logs
- **WHEN** the repository, every release image and every workflow log are scanned for secrets
- **THEN** no secret value is found

#### Scenario: No plain secret on the host's disk
- **WHEN** the host audit runs after a deploy
- **THEN** no file outside the secrets manager's storage holds a secret, other than the send-only alerting credential, and the check fails naming the file otherwise

#### Scenario: The secrets manager is not reachable from outside
- **WHEN** a client outside the host, or a container outside the secrets network, connects to the secrets manager's port
- **THEN** the connection is refused or times out

#### Scenario: A host reboot leaves no rendered secret on disk
- **WHEN** the host restarts
- **THEN** no rendered engine, relay or application secret file remains until the secrets manager is unsealed and a deploy renders them again

### Requirement: Each consumer has least-privilege access

Each machine consumer (the application, the deploy, the rotation
command, the backup, the relay, alerting) SHALL authenticate with its own
role and SHALL read only the paths its policy names. A consumer's login
credential SHALL be delivered response-wrapped, SHALL expire, and SHALL
be usable only from the secrets network. No root token SHALL remain
valid after initial configuration; a later root token SHALL require the
owner's unseal shares and SHALL be revoked after use.

#### Scenario: A consumer cannot read another's secrets
- **WHEN** the application's identity requests the deploy-only database superuser credential
- **THEN** the request is denied and the denial is audited

#### Scenario: A login credential used from elsewhere is refused
- **WHEN** a valid application login credential is presented from an address outside the secrets network
- **THEN** the login is refused

#### Scenario: A wrapped login credential works once
- **WHEN** a response-wrapped login credential is unwrapped a second time, or after its wrapping expires
- **THEN** the unwrap is refused

#### Scenario: No root token after configuration
- **WHEN** the initial root token is looked up after the configuration step
- **THEN** it is invalid

### Requirement: The recording store's platform key never reaches the application host

The platform key-encryption key that wraps tenant data keys SHALL be a
non-exportable key inside the secrets manager. The application SHALL
wrap and unwrap tenant data keys only by asking the secrets manager, and
SHALL never hold the platform key. Rotating the platform key SHALL
re-wrap every tenant data key without decrypting it in the application,
and SHALL keep older key versions usable until no wrapped key and no
backup within retention needs them.

#### Scenario: The application host holds no platform key
- **WHEN** the application's environment, its rendered files and the host's disk are inspected
- **THEN** no platform key material is present

#### Scenario: A tenant data key is wrapped through the secrets manager
- **WHEN** a tenant stores its first recording
- **THEN** its data key is stored only wrapped by the secrets manager's key, bound to the tenant and key version, and another tenant's binding cannot unwrap it

#### Scenario: Platform key rotation re-wraps without exposing data keys
- **WHEN** the operator rotates the platform key and runs the re-wrap command
- **THEN** every tenant data key is wrapped by the new version, every recording still plays, and once the oldest version is retired a key wrapped by it is refused

#### Scenario: Migration from a locally held platform key
- **WHEN** an installation that used a locally configured platform key switches to the secrets manager and re-wraps
- **THEN** every recording still plays and the local key is no longer configured on the host

### Requirement: Database credentials are rotated automatically without interrupting service

The application's database roles SHALL have their passwords rotated by
the secrets manager on a schedule (at most every 7 days in production).
A rotation SHALL NOT fail any in-flight request or end any call; the
application SHALL use the new password for new connections, and the old
password SHALL stop authenticating.

#### Scenario: A scheduled rotation is invisible to users
- **WHEN** the secrets manager rotates the application role's password under load
- **THEN** no request fails, the application stays ready, and new connections use the new password

#### Scenario: The old database password stops working
- **WHEN** a client connects with the application role's previous password after a rotation
- **THEN** authentication fails

### Requirement: A sealed or unreachable secrets manager never cuts a call

When the secrets manager is sealed or unreachable, running calls SHALL
continue and a running application SHALL keep serving with the secrets
it already holds, reporting the dependency as degraded; operations that
need the secrets manager live SHALL fail as temporarily unavailable
without losing data. An application that starts while the secrets
manager is sealed SHALL NOT start serving with missing secrets. The
operator SHALL be alerted, and unsealing SHALL restore full service
without a redeploy of a running stack. Unsealing SHALL need a threshold
of the owner's key shares.

#### Scenario: Sealed while calls are up
- **WHEN** the secrets manager is sealed during an active call
- **THEN** the call continues, the console keeps working, and the operator is alerted

#### Scenario: A voicemail left while sealed is kept
- **WHEN** a caller leaves a voicemail for a tenant whose data key is not cached while the secrets manager is sealed
- **THEN** the message waits on the engine's spool and is stored once the secrets manager is unsealed

#### Scenario: The application does not start without its secrets
- **WHEN** the application starts while the secrets manager is sealed
- **THEN** it does not serve requests and reports not ready until its secrets are available

#### Scenario: Unsealing needs the threshold of shares
- **WHEN** fewer shares than the threshold are entered
- **THEN** the secrets manager stays sealed; with the threshold it unseals and the application becomes fully ready without a redeploy

### Requirement: Every access to a secret is audited

The secrets manager SHALL write an audit record for every request and
response to at least two audit devices, with secret values hashed, never
in clear. A failure to write audit records SHALL alert the operator.

#### Scenario: A read is audited without its value
- **WHEN** a consumer reads a secret
- **THEN** an audit record names the consumer's role and the path, and the secret's value appears only as a hash

#### Scenario: Audit failure alerts
- **WHEN** an audit device stops accepting records
- **THEN** the operator is alerted, and the secrets manager keeps serving through the other device

### Requirement: The secrets manager's state is backed up and restorable

The secrets manager's state SHALL be included, still encrypted by the
secrets manager, in every backup, and SHALL never be accompanied by an
unseal share. A restore onto a fresh host SHALL bring back the secrets
manager first, unsealed with the owner's shares, before the
installation that depends on it.

#### Scenario: Every backup carries the secrets manager's snapshot
- **WHEN** the nightly backup runs
- **THEN** it contains a snapshot of the secrets manager and no unseal share

#### Scenario: The restore drill recovers secrets and recordings
- **WHEN** the restore drill rebuilds a fresh host from a backup with the owner's shares
- **THEN** the secrets manager unseals with its previous contents, the installation becomes ready, and a recording stored before the backup plays
