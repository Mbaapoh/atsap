# Delta Spec: Operations — UAT End-to-End Automation

## ADDED Requirements

### Requirement: Isolated UAT SIP simulators run under a dedicated Compose profile

The UAT stack SHALL provide software SIP test phones and a carrier simulator
under an opt-in Docker Compose profile (`e2e`) attached only to the internal
`voip` network with no published host ports. The profile SHALL be refused on
production (`ATSAPBX_ENV=production`).

#### Scenario: Production refuses the e2e profile
- **WHEN** `run-uat-e2e.sh` is invoked with `ATSAPBX_ENV=production`
- **THEN** it exits non-zero before starting any container or reading credentials

#### Scenario: Simulators publish no public ports
- **WHEN** `docker compose -f deploy/docker-compose.server.yml -f deploy/docker-compose.e2e.yml --profile e2e config --format json` is inspected
- **THEN** every simulator service has `ports` empty, `read_only: true`, `cap_drop: ["ALL"]`, and joins only the internal `voip` network

### Requirement: UAT test-tenant credentials live in OpenBao with least privilege

Credentials for the `uat-e2e` test tenant SHALL be stored in staging's OpenBao
under `atsapbx/data/uat_e2e/*` and read via a dedicated `uat-e2e` AppRole whose
policy grants `read` only on that prefix. Rendered secret files SHALL live on
tmpfs and be shredded when the run exits.

#### Scenario: uat-e2e policy denies production/app secrets
- **WHEN** the `uat-e2e` policy is checked by `bao_policy_test.sh`
- **THEN** it allows `read` on `atsapbx/data/uat_e2e/*` and denies `app/*`, `engine/*`, `database/*`, `transit/*`, and `sys/*`

### Requirement: Scheduled and on-demand CI executes live-call and browser gates against UAT

A GitHub Actions workflow (`uat-e2e.yml`) SHALL run nightly and on manual
dispatch against `https://atsap.uat.mbaapoh.com`, executing the Go e2e
live-call tests and Playwright `*.rig.spec.ts` specs (with axe, D-103) and
uploading redacted failure diagnostics (screenshots, traces, SIP dialog logs,
and scoped container log tails).

#### Scenario: Redaction strips all secret material from failure artifacts
- **WHEN** `redact-uat-artifacts.sh` runs over logs containing bearer tokens, cookies, SIP `Authorization` headers, or canary passwords
- **THEN** none of those literal values remain in the output directory

#### Scenario: Active call survives trial expiry on UAT (S12)
- **WHEN** two `uat-e2e` test phones are in an active call and the trial is ended via `EndTrial`
- **THEN** the existing call stays connected with RTP flowing until hang-up, while a new call and founder sign-in are refused (`TRIAL_ENDED`)

#### Scenario: Voicemail live-call gate completes without human testers
- **WHEN** the carrier simulator calls the `uat-e2e` DID and the phone does not answer
- **THEN** a message is deposited, one notice email arrives in Mailpit, Playwright plays the message and verifies audio readiness, and `*97` DTMF retrieval saves/deletes it

#### Scenario: Call-control live-call gate completes without human testers
- **WHEN** `uat-e2e` phones exercise hold/resume, blind transfer, announced transfer, and 3-way conference
- **THEN** every scenario completes with expected participant states and bidirectional RTP verified
