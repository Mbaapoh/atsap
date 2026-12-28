## Purpose

How a release reaches production: through staging first, as the very
images staging tested, only with the owner's approval, inside a
maintenance window with calls drained, with a backup and a rollback, and
without any secret appearing in a public log.

## ADDED Requirements

### Requirement: Production runs only images staging has run

A production deploy SHALL use images built once for the release
candidate and deployed to staging from the same source tree. The
production path SHALL NOT rebuild images.

#### Scenario: A tagged release promotes the staging images
- **WHEN** a release tag is pushed on the release line
- **THEN** the images built for the release candidate whose source tree equals the tag's are promoted under the release version, unchanged

#### Scenario: A release with no staging images is refused
- **WHEN** a release tag's source tree matches no release candidate deployed to staging
- **THEN** the promotion fails before any production change

### Requirement: A production deploy needs the owner's approval

A production deploy SHALL wait for approval by the owner in the
production environment, and SHALL be allowed only from release tags.

#### Scenario: A deploy waits for approval
- **WHEN** a release promotion reaches the production deploy
- **THEN** nothing changes on the production host until the owner approves

#### Scenario: A branch cannot deploy to production
- **WHEN** a workflow run from a branch other than a release tag targets the production environment
- **THEN** it is refused

### Requirement: Production deploys respect the maintenance window and drain calls

A production deploy SHALL run only inside the configured maintenance
window unless the approval explicitly overrides it, SHALL wait for
active calls to reach zero for a bounded time and abort if they do not,
and SHALL leave unchanged services running.

#### Scenario: Outside the window the deploy aborts
- **WHEN** an approved deploy starts outside the maintenance window without the override
- **THEN** it aborts before changing anything and says when the window opens

#### Scenario: Live calls hold the deploy
- **WHEN** calls are active as a deploy starts
- **THEN** the deploy waits for them to end, and aborts after the drain limit if they have not

#### Scenario: An app-only release does not restart the engine
- **WHEN** a release changes only the app image
- **THEN** the engine container is not recreated

### Requirement: A failed release can be rolled back within 30 minutes

The operator SHALL be able to return production to the previous release
with one command and a runbook, within 30 minutes, including when the
release changed the database schema. Every release SHALL ship with
upgrade notes and its rollback path.

#### Scenario: Rollback without a schema change
- **WHEN** the operator rolls back a release that did not change the schema
- **THEN** the previous images run and the installation is ready, with no data lost

#### Scenario: Rollback across a schema change
- **WHEN** the operator rolls back a release that changed the schema
- **THEN** the pre-deploy backup is restored, the previous images run, and the installation is ready within 30 minutes

#### Scenario: A release without notes is refused
- **WHEN** a release has no upgrade notes or rollback path
- **THEN** the release checklist fails and the release is not tagged

### Requirement: No secret appears in a public log

Deploy workflows of the public repository SHALL never print a secret or
a value derived from one, and SHALL NOT expose secrets to runs triggered
by pull requests from forks. The repository's checks SHALL reject
workflow and deploy-script patterns that print environments or
configurations.

#### Scenario: A workflow that dumps its environment is rejected
- **WHEN** a pull request adds a command that prints the environment or the rendered compose configuration to a deploy path
- **THEN** the repository check fails naming the line

#### Scenario: A fork's pull request gets no secret
- **WHEN** a pull request from a fork runs the repository's workflows
- **THEN** no deploy secret is available to it and no deploy runs
