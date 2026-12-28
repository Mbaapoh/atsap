## Purpose

How a deployed installation's data survives the loss of its host:
automated, encrypted backups kept off the host with bounded retention,
verified automatically, and a restore drill that proves the procedure
before production holds data.

## ADDED Requirements

### Requirement: Backups are automatic, encrypted and kept off the host

A deployed installation SHALL back up its application database, its call
record database, its configuration and secrets, and its recording store
when one exists, at least daily and before every production deploy. Each
backup SHALL be encrypted before it leaves the host, with a key the
storage provider never holds, and SHALL be stored on a separate
provider location from the host.

#### Scenario: A nightly backup reaches the off-host store
- **WHEN** the nightly schedule runs
- **THEN** an encrypted snapshot of both databases, the configuration and the secrets is stored off the host, and the success time is recorded

#### Scenario: A deploy is preceded by a backup
- **WHEN** a production deploy starts
- **THEN** a backup completes before any service is changed, and the deploy stops if it fails

#### Scenario: The storage provider cannot read a backup
- **WHEN** the off-host store's contents are read without the backup key
- **THEN** no database row, secret or audio is readable

#### Scenario: Recordings are included once a recording store exists
- **WHEN** the installation keeps recordings or voicemail on local storage
- **THEN** the nightly backup includes them, and the platform key that wraps their data keys is recoverable from the backup's secrets-manager snapshot only with the owner's unseal shares

### Requirement: Backup retention is bounded

Backups SHALL be kept as seven daily and four weekly snapshots and SHALL
NOT be kept longer than 35 days, so that deleted data leaves backups
within the stated window.

#### Scenario: Old snapshots are pruned
- **WHEN** a snapshot is older than the retention allows
- **THEN** it is removed from the off-host store by the next backup run

### Requirement: Restores are verified automatically and drilled

The installation SHALL restore its latest backup into a scratch database
at least weekly and compare it with the source. A full restore onto a
fresh host, using only the runbook and the operator's offline secrets,
SHALL succeed before production holds data and at least every 90 days
after; a release SHALL be refused while the last drill is older.

#### Scenario: The weekly restore check passes
- **WHEN** the weekly restore check runs
- **THEN** the latest backup restores into a scratch database, its row counts match the backup's contents, and the scratch database is removed

#### Scenario: A failed restore check alerts
- **WHEN** the weekly restore check fails or has not run for eight days
- **THEN** an alert is raised

#### Scenario: The restore drill rebuilds the installation
- **WHEN** an operator restores the latest off-host backup onto a fresh host following the runbook
- **THEN** the stack becomes ready, a known user signs in, and extension, user and call record counts equal the source's at backup time

#### Scenario: A stale drill blocks a release
- **WHEN** a release is prepared and the last successful drill is older than 90 days
- **THEN** the release checklist fails
