# Coverage: prod-readiness

The test plan written at propose time (D-93, `docs/TESTING.md` §8).
Every `#### Scenario` in this change's eleven delta specs is mapped below to
the tiers that prove it and the named test or check each tier contains.
Tests and checks are written red before the task that makes them pass.
*(new)* marks a file that does not exist today. Tiers are defined in
`tasks.md` and `design.md` D13.

**Tiers**

| Tier | What runs, and how |
|---|---|
| U | Go unit, `mise exec -- make test` |
| I | Go integration, `//go:build integration`, **only on the agent's scratch database** (`atsapbx_test_<agent>`) |
| W | wire: the Connect handler over `httptest` |
| E | Go e2e on the rig after `mise exec -- make rig-restore` (rig lock; owner consent for 1001/1002) |
| C | console vitest with MSW |
| B | Playwright, mocked transport, axe (D-103) |
| K | hermetic config and script checks run by CI: `make ops-check` *(new target)* runs shellcheck, `docker compose config -q` per env, `scripts/server/test/*.sh` *(new)* fixture tests, the Asterisk config-load container check, `promtool`, `amtool`, `cscli hubtest`, the workflow hygiene check |
| S | `scripts/server/checks/<name>.sh` *(new)* run over SSH on staging after the pipeline deploys (staging lock) |
| X | from outside: `.github/workflows/security-scan.yml` and `prod-probe.yml` *(new)*, or a client on the owner's network |
| P | on the production host after approval |
| A | owner step (needs the owner's hands, address, inbox or phones) |

**Scenario count: 105** (36 requirements).

| Spec | Requirements | Scenarios |
|---|---|---|
| operations/secrets-management (new) | 7 | 22 |
| operations/engine-configuration (new) | 4 | 12 |
| operations/edge-security (new) | 6 | 15 |
| operations/backup-restore (new) | 3 | 9 |
| operations/monitoring (new) | 4 | 9 |
| operations/release-promotion (new) | 5 | 12 |
| telephony-core/call-quality-telemetry (new) | 2 | 5 |
| pbx-core/endpoint-projection (added) | 2 | 7 |
| pbx-core/extension-management (modified) | 1 | 7 (2 unchanged) |
| licensing/license-token (added) | 1 | 4 |
| identity/authentication (modified) | 1 | 3 (1 unchanged) |

The three unchanged scenarios inside modified requirements are regression
rows already proven by archived changes and must stay green. Every
scenario has at least one automated tier, except where a row says
**owner step** and gives the reason.

## operations/secrets-management

The policy harness is `scripts/server/test/bao_policy_test.sh` *(new)*
against a dev-mode OpenBao container in CI (K); the S checks are
`scripts/server/checks/openbao.sh` *(new)* on staging.

### Requirement: Secrets live only in the secrets manager

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| No secret in the repository, images or logs | K | gitleaks on the tree; Trivy secret scanner on every image in the image job; `check-workflow-hygiene.sh` `bao` and token patterns | 2.9, 9.5 |
| | S | `checks/openbao.sh --log-scan`: the fingerprints of known KV values absent from the last 20 workflow logs and the app's JSON log | 2.9 |
| No plain secret on the host's disk | K | `scripts/server/test/audit_test.sh` : `no_plain_secrets_on_disk` fails on a seeded file, allows the alerting credential | 2.4 |
| | S | `audit.sh` : `no_plain_secrets_on_disk` | 2.4, 5.5 |
| The secrets manager is not reachable from outside | X | `security-scan.yml` : 8200 not open | 2.9, 5.6 |
| | S | `checks/openbao.sh --network`: 8200 refused from a container on the default network | 2.2 |
| A host reboot leaves no rendered secret on disk | S | `checks/openbao.sh --after-reboot`: no file under `engine-conf`/`app-secrets` until unseal and deploy | 2.5 |

### Requirement: Each consumer has least-privilege access

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A consumer cannot read another's secrets | K | `bao_policy_test.sh` : every consumer × every path, allowed exactly as the layout says; a denied read appears in the audit log | 2.0c, 2.3 |
| A login credential used from elsewhere is refused | K | `bao_policy_test.sh` : `secret_id_from_outside_cidr_refused` | 2.3 |
| A wrapped login credential works once | K | `bao_policy_test.sh` : `wrapped_secret_id_second_unwrap_refused`, `expired_wrap_refused` | 2.3 |
| No root token after configuration | S | `checks/openbao.sh --root`: the init root token's accessor lookup fails | 2.3, 9.3 |

### Requirement: The recording store's platform key never reaches the application host

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| The application host holds no platform key | S | `checks/openbao.sh --no-kek`: `ATSAPBX_STORAGE_KEK` in neither the app container's environment, `app-secrets` nor the host's files; Transit key `exportable=false` | 2.7 |
| A tenant data key is wrapped through the secrets manager | U | `api/internal/recordingstore/keys/transit_test.go` *(new)* : `TestTransitWrapper_RoundTrip`, `TestTransitWrapper_OtherTenantAADRefused` (fake Transit server) | 2.7 |
| | I | `transit_integration_test.go` *(new)* : throwaway OpenBao + scratch database, first write stores a `transit:` wrapped key | 2.7 |
| Platform key rotation re-wraps without exposing data keys | I | `TestRewrap_TransitVersionRotation`: rotate, `rewrap` through `transit/rewrap`, recordings decrypt, `min_decryption_version` raised, an old wrapping refused | 2.7 |
| Migration from a locally held platform key | I | `TestRewrap_LocalToTransit` | 2.7 |
| | S | staging migration: a voicemail stored before plays after | 2.7 |

### Requirement: Database credentials are rotated automatically without interrupting service

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A scheduled rotation is invisible to users | U | `api/internal/postgres/password_file_test.go` *(new)* : `TestBeforeConnect_ReadsCurrentFile`, `TestConnect_RetriesOnceOn28P01` | 2.6 |
| | I | `password_rotation_integration_test.go` *(new)* : `ALTER ROLE` + file rewrite mid-load on the scratch database, no failed query | 2.6 |
| | S | `checks/openbao.sh --rotate-db`: forced `database/rotate-role` under SIPp and HTTP load; `/readyz` ready; no 5xx in Traefik's log | 2.6 |
| The old database password stops working | S | same check: `psql` with the previous password refused | 2.6 |

### Requirement: A sealed or unreachable secrets manager never cuts a call

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Sealed while calls are up | U | `api/internal/server/readiness_test.go` : `TestReadiness_OpenBaoDegradedStaysReady` | 2.8 |
| | S | `checks/openbao.sh --seal-during-call`: `bao operator seal` during a SIPp call; call lasts its full length; console request succeeds | 2.8 |
| | K | `alerts_test.yml` : OpenBaoSealed, OpenBaoDown | 8.4 |
| A voicemail left while sealed is kept | U | `transit_test.go` : `TestTransitWrapper_SealedIsUnavailable` | 2.7 |
| | S | deposit while sealed, unseal, the message lists and plays | 2.8 |
| The application does not start without its secrets | K | `docker compose config` : app `depends_on` the Agent (`service_started`) and gets `ATSAPBX_SECRETS_READY_PATH`; the Agent writes `.ready` last (2.8; was `service_healthy` in 2.4) | 2.4 |
| | U | `internal/secrets/ready/ready_test.go` : waits (`/readyz` 503) until `.ready`, then continues | 2.8 |
| | S | app restart while sealed stays not-ready | 2.8 |
| Unsealing needs the threshold of shares | A | **production only** (adjusted, OQ-12b: staging auto-unseals with 1 share, threshold 1): owner enters 1 share (still sealed), then 2 (unsealed); app ready without redeploy, timed (owner step: the shares are the owner's) | 9.7 |
| | S | staging (adjusted): restart of OpenBao and the unsealer sidecar unseals it unattended and the app becomes ready without a redeploy; `bao_policy_test.sh` : a dev container initialised 3/2 stays sealed after 1 share | 2.2, 2.9 |

### Requirement: Every access to a secret is audited

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A read is audited without its value | K | `bao_policy_test.sh` : after a KV read the file audit log holds the role and path, and neither the plaintext nor its base64 | 2.3 |
| | S | `checks/openbao.sh --audit` | 2.9 |
| Audit failure alerts | K | `alerts_test.yml` : OpenBaoAuditFailing; `bao_policy_test.sh` : file device made read-only, requests still served through stdout | 2.2, 8.4 |

### Requirement: The secrets manager's state is backed up and restorable

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Every backup carries the secrets manager's snapshot | K | `backup_test.sh` : plan includes `raft snapshot save`; no file matching the share format in the set | 7.1 |
| | S | `checks/backup.sh --openbao`: latest snapshot listed in the restic repository (**adjusted:** repository on the same host, outside the Docker volumes and the stack directories) | 7.1 |
| The restore drill recovers secrets and recordings | S + A | 2.9 snapshot restore into a throwaway container (S); 7.4 full drill on a fresh host with the owner's shares (owner step) | 2.9, 7.4 |

## operations/engine-configuration

### Requirement: Engine credentials are unique per deployment and never committed

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A first deployment generates its own credentials | K | `scripts/server/test/render_test.sh` : `first_run_generates_secrets_0600` | 1.2 |
| | S | `checks/engine-secrets.sh` : files `0600`, owned root/deploy, non-empty, 32+ bytes | 1.7 |
| Two deployments never share a credential | S + P | **adjusted (two stacks on one host):** `checks/engine-secrets.sh --fingerprint` run for the staging and the production stack; 9.7 compares the SHA-256 fingerprints (never the values); distinct compose project, secret directory and OpenBao instance per stack | 9.7 |
| A development default is refused | K | `render_test.sh` : `refuses_devpassword`, `refuses_unrendered_placeholder` | 1.2 |
| | S | `audit.sh` : `no_dev_password` | 1.7 |
| Rotation replaces every engine credential | S | `checks/rotate.sh` : old ARI/AMI/engine-role passwords refused, `/readyz` ready | 1.6 |

### Requirement: Engine management interfaces are reachable only from inside

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| The manager interface is not reachable from outside | X | `security-scan.yml` : nmap 5038, 8088 not open | 1.7, 5.6 |
| The manager interface refuses another internal address | K | `scripts/server/test/engine_load_test.sh` : AMI login from a second Docker network refused | 1.2 |
| Only the WebSocket path is proxied | X | `security-scan.yml` : `GET https://<site>/ari/api-docs/resources.json` not 200 | 5.4 |

### Requirement: The engine advertises its public address behind NAT

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A phone outside receives the public address | K | `render_test.sh` : `nat_addresses_rendered` | 1.4 |
| | S + A | `checks/nat.sh`: `sngrep` capture while a baresip client on the owner's network registers and calls; Contact, Via and SDP `c=` hold `PUBLIC_IP`; two-way audio by ear (owner step: needs an outside client) | 1.4 |
| Media ports match the published range | K | `render_test.sh` : `rtp_range_matches_compose` (rtp.conf range = compose ports = firewall rule) | 1.4 |

### Requirement: The engine writes a security log for intrusion prevention

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A failed registration is logged for the ban layer | S + A | `checks/security-log.sh`: a wrong-password REGISTER from the owner's address appears in `/var/lib/atsapbx/asterisk-logs/security` with the address | 1.5 |
| Repeated failures from one address are banned | K | `deploy/crowdsec/tests/asterisk-bf` *(new)* `cscli hubtest` replay yields a ban decision | 1.5 |
| | A | live ban from the owner's second address, then `cscli decisions delete` (owner step: never ban a CI runner, design D7) | 5.7 |
| The engine's version is not disclosed | X | `security-scan.yml` : SIPp OPTIONS to 5061, response headers carry no version | 5.6 |

## operations/edge-security

### Requirement: A host publishes only the documented ingress points

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| An external scan finds only documented ports | X | `security-scan.yml` : nmap result equals `deploy/expected-ports.<env>.txt` (**adjusted:** one host, two stacks: the scan runs against each hostname and the union equals the host's list) | 5.6 |
| A container port outside the list is not reachable | K | `scripts/server/test/firewall_test.sh` : generated DOCKER-USER rules drop by default | 5.1 |
| | X | 5.6's red test: a test container publishes 9999, scan fails, port removed | 5.6 |
| Plain SIP is refused from an address not on the allow-list | X | `security-scan.yml` : SIPp OPTIONS to 5060 from the runner gets no response | 3.6, 5.6 |

### Requirement: Every public protocol is encrypted

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Old TLS is refused | X | `security-scan.yml` : sslscan 443, 5061, 5349: no SSLv3/TLS1.0/1.1, no weak or anonymous cipher | 3.2, 4.3, 5.4 |
| Desk-phone media is encrypted | S + A | `checks/srtp.sh`: host `tcpdump` during a TLS phone call; RTP payload type check finds SRTP only (owner step: phone on the owner's network) | 3.6 |
| HTTP is redirected | X | `security-scan.yml` : `curl -I http://<site>/` → 301/308 to https; HSTS on the https response | 5.4 |

### Requirement: Abusive sources are banned at the host firewall

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Repeated failed console sign-ins ban the source | K | `deploy/crowdsec/tests/console-auth-bf` : 10 failures in 5 min → ban 4 h; 9 → none | 5.2 |
| | A | live: owner's second address, then delete the decision | 5.7 |
| A ban expires | K | hubtest asserts decision duration `4h` | 5.2 |
| The operator is never banned | K | `firewall_test.sh` : owner address written to CrowdSec's allowlist | 5.1 |
| | S | `audit.sh` : `operator_allowlisted` | 5.5 |

### Requirement: Sign-in and signalling are rate-limited per source

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A burst of sign-in requests is slowed | X | `security-scan.yml` : 30 sign-in requests in 1 s from the runner, ≥ 1 gets 429; a later single request is not 429 | 5.4 |
| A SIP flood from one address is dropped | K | `firewall_test.sh` : `hashlimit` rule present with 20/s burst 40 | 5.1 |
| | S | `checks/sip-flood.sh`: SIPp at 100 OPTIONS/s from the host's own second address via the public IP; iptables counters show drops (no ban: local source allowlisted) | 5.7 |

### Requirement: Hosts are hardened and the hardening is checked

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Password SSH is refused | X | `security-scan.yml` : nmap `ssh-auth-methods` lists `publickey` only | 5.6 |
| The audit reports a miss | K | `scripts/server/test/audit_test.sh` : each seeded miss fails with its rule name | 5.5 |
| | S | 8.4 fault injection: audit metric failing → HostAuditFailed mail | 8.6 |

### Requirement: Staging is defended exactly as production

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| The scan gates promotion | K | `production-deploy.yml` lint: `deploy` job `needs: security-scan` | 9.2 |
| | X | 9.2 dry run with a failing scan stops before approval | 9.2 |
| Both hosts pass the same audit | S + P | **adjusted:** `audit.sh --env staging` and `--env production` on the one host; host-wide checks (SSH, firewall, kernel) shared, per-stack checks (secrets, ports, OpenBao) per stack; same check list printed | 9.7 |

## operations/backup-restore

### Requirement: Backups are automatic, encrypted and kept off the host

**Adjusted (owner decision 2026-12-28):** the restic repository stays on the shared host, so "off-host" is proved as "outside the stack's volumes and directories, encrypted with a key held only by the owner". Protection against loss of the host itself is **not** claimed (see Gaps); the scenarios are kept and their evidence reworded.

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A nightly backup reaches the off-host store | S | **adjusted:** `checks/backup.sh`: timer active; a run creates a snapshot listed in the host-local restic repository (separate path and filesystem permissions from the stack); metric updated | 7.1 |
| A deploy is preceded by a backup | K | `scripts/server/test/deploy_test.sh` : dry-run plan shows backup before pull; a failing backup stub aborts | 9.1 |
| The storage provider cannot read a backup | S | **adjusted:** `checks/backup.sh --opaque`: raw repository files on the host contain no `CREATE TABLE`, no secret fingerprint (what a stolen disk image or a copied repository would reveal); the repository password is absent from the host | 7.1 |
| Recordings are included once a recording store exists | S | `checks/backup.sh --media` (only when `pbx-voicemail` has merged; else follow-up row in that change, task 7.3) | 7.3 |

### Requirement: Backup retention is bounded

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Old snapshots are pruned | K | `scripts/server/test/backup_test.sh` : forget flags `--keep-daily 7 --keep-weekly 4`, a fixture repository with 40 days of snapshots keeps 11 | 7.1 |

### Requirement: Restores are verified automatically and drilled

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| The weekly restore check passes | S | `checks/restore-verify.sh` | 7.2 |
| A failed restore check alerts | K | `promtool test rules` : RestoreVerifyFailed | 8.4 |
| | S | corrupted snapshot → verify fails → mail | 7.2, 8.6 |
| The restore drill rebuilds the installation | A | 7.4 drill (owner step: needs the owner's offline secrets and a throwaway host; **adjusted:** the repository is copied from the shared host to the throwaway host for the drill, since the live copy is host-local) | 7.4 |
| A stale drill blocks a release | K | `scripts/release-checklist.sh` *(new)* fails when the runbook's drill date is > 90 days old | 9.6 |

## operations/monitoring

### Requirement: Metrics are exposed only on the internal network

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Metrics are refused from outside | W | `api/internal/server/metrics_test.go` *(new)* : `TestMetrics_RefusedFromPublicAddress`, `TestMetrics_ServedToInternal` | 8.1 |
| | X | `security-scan.yml` : `https://<site>/metrics` not 200 | 8.1 |
| Metrics carry no personal data | U | `metrics_test.go` : `TestMetrics_LabelAllowList` (every registered label in the allow-list) | 8.1 |

### Requirement: The operator is alerted on the defined conditions

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| The app stops being ready | K | `deploy/monitoring/tests/alerts_test.yml` *(new)* : AppNotReady | 8.4 |
| | S + A | stop the app on staging → mail received (owner's inbox) | 8.6 |
| A certificate nears expiry | K | `alerts_test.yml` : CertExpiring per port | 8.4 |
| A backup is missed | K | `alerts_test.yml` : BackupStale | 8.4 |
| | S | stale textfile metric → mail | 8.6 |
| The disk fills | K | `alerts_test.yml` : DiskFilling warn and page | 8.4 |
| | S | 91 % on a loop-mounted test filesystem → page | 8.6 |

### Requirement: A host that is entirely down is detected from outside

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| The host is unreachable | X | `prod-probe.yml` red and an `ops-alert` issue when staging's app is stopped (**adjusted:** a whole-host outage takes both stacks down; the probe checks each hostname and the issue names the stack; the full-host case is by reasoning, not injected) | 8.5 |
| Alerting itself is down | X | `prod-probe.yml` red when staging's Alertmanager is stopped | 8.5 |

### Requirement: A failed deploy is recorded and notified

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A deploy fails its smoke test | X | a `workflow_dispatch` with `fail_smoke=true` (test input) opens an issue naming env, SHA and step | 8.5 |

## operations/release-promotion

### Requirement: Production runs only images staging has run

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A tagged release promotes the staging images | K | `scripts/server/test/tree_match_test.sh` : fixture repo, merge commit tag matches release head | 9.2 |
| | P | 9.7: production stack's image digests equal staging's for the release (**adjusted:** same host, so the image store is shared; the check compares the compose-resolved digests) | 9.7 |
| A release with no staging images is refused | K | `tree_match_test.sh` : no match → exit 1 with message | 9.2 |

### Requirement: A production deploy needs the owner's approval

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A deploy waits for approval | X | 9.2 dry run stops at the `production` environment gate | 9.2 |
| A branch cannot deploy to production | X | `workflow_dispatch` from a branch targeting `production` is refused by the environment's tag rule | 9.3 |

### Requirement: Production deploys respect the maintenance window and drain calls

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Outside the window the deploy aborts | K | `deploy_test.sh` : `outside_window_aborts`, `force_window_proceeds` | 9.1 |
| Live calls hold the deploy | K | `deploy_test.sh` : channel-count stub > 0 for 16 min aborts; drops to 0 proceeds | 9.1 |
| | S | a live staging call holds the deploy until hang-up | 9.1 |
| An app-only release does not restart the engine | S | `checks/deploy.sh`: Asterisk container start time unchanged after an app-only deploy | 9.1 |

### Requirement: A failed release can be rolled back within 30 minutes

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Rollback without a schema change | S | `checks/rollback.sh --same-schema` timed | 9.4 |
| Rollback across a schema change | I | spike 0.3 result (the older image refuses a newer schema) | 0.3 |
| | S | `checks/rollback.sh --schema` timed < 30 min | 9.4 |
| | P | once on production before any data | 9.7 |
| A release without notes is refused | K | `release-checklist.sh` fails without `docs/releases/<version>.md` holding "Upgrade notes" and "Rollback" | 9.6 |

### Requirement: No secret appears in a public log

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A workflow that dumps its environment is rejected | K | `scripts/check-workflow-hygiene.sh` : seeded `printenv`, `set -x`, `docker compose config`, `pull_request_target` each fail | 9.5 |
| A fork's pull request gets no secret | K | hygiene check: no deploy job triggers on `pull_request`; deploy jobs use environments | 9.5 |

## telephony-core/call-quality-telemetry

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A clean call scores high | U | `api/internal/telephony/domain/quality_test.go` *(new)* : `TestEstimateMOS_CleanG711AtLeast4` | 8.2 |
| A lossy call scores low | U | `TestEstimateMOS_SixPercentLossBelow3_5`, `TestEstimateMOS_Bounded` | 8.2 |
| Browser calls are measured too | E | `api/internal/telephony/e2e/quality_test.go` *(new)* : `TestQuality_PJSIPAndWebRTCObserved` | 8.2 |
| A report for an unknown channel is ignored | U | `api/internal/telephony/acl/rtcp_test.go` *(new)* : `TestRTCP_UnknownChannelIgnored` | 8.2 |
| Sustained bad quality alerts | K | `alerts_test.yml` : VoiceQualityDegraded | 8.4 |

## pbx-core/endpoint-projection

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A SIP extension uses TLS and SRTP when configured | I | `api/internal/pbx/acl/asterisk/projector_integration_test.go` : `TestProjector_SIPExtensionTLSAndSDES` | 3.3 |
| | S + A | 3.6 TLS phone call | 3.6 |
| A clear-media offer is refused when SRTP is required | S | `checks/srtp.sh --clear-offer`: SIPp INVITE over TLS with RTP/AVP SDP → 488 | 3.6 |
| Signalled SRTP keys over a clear transport are refused at startup | U | `api/internal/config/config_test.go` : `TestConfig_SDESRequiresTLSPhoneTransport` | 3.3 |
| A stale media encryption is repaired | I | `projector_integration_test.go` : `TestReconcile_SIPMediaEncryptionDriftRepaired` | 3.3 |
| The default installation is unchanged | I | `TestProjector_DefaultsUnchanged` (no new settings → rows identical to today's) | 3.3 |
| Trunks keep UDP while phones use TLS | I | `trunk_integration_test.go` : `TestTrunk_UsesTrunkTransport`; `inbound_projection_integration_test.go` : `TestIngress_UsesTrunkTransport` | 3.3 |
| A trunk on the wrong transport is repaired | I | `trunk_integration_test.go` : `TestReconcile_TrunkTransportDriftRepaired` | 3.3 |

## pbx-core/extension-management

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Configured TURN reaches the browser phone *(unchanged)* | W, C | existing `handler_test.go` and `PhonePage.test.tsx` rows stay green | — |
| Unconfigured TURN changes nothing *(unchanged)* | W | existing row stays green | — |
| A time-limited credential carries its expiry | U | `api/internal/pbx/domain/turn_credential_test.go` *(new; pure, so in `domain` per the F5 placement rule)* : `TestTURNCredential_MatchesCoturnVector`, `TestTURNCredential_Expiry` | 4.1 |
| | W | `handler_test.go` : `TestGetSipRegistrar_TimeLimitedTURN` | 4.1 |
| The TURN username reveals no personal data | U | `turn_credential_test.go` : `TestTURNCredential_UsernameOpaque` | 4.1 |
| An expired credential is refused by the relay | X | `checks/turn.sh` from outside: `turnutils_uclient` with an expired username → 401 | 4.3 |
| The browser phone refreshes a credential near expiry | C | `console/src/features/softphone/client.test.ts` : "re-reads the registrar when TURN expires within an hour" and "does not when it has longer" | 4.2 |
| | B | `console/e2e/softphone.spec.ts` : "a call after near-expiry uses the refreshed TURN credential" | 4.2 |
| The relay never reaches internal addresses | X | `checks/turn.sh` : peer `10.0.0.1`, `127.0.0.1`, `169.254.169.254` refused (403) | 4.3 |

## licensing/license-token

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A placeholder key blocks the release | U | `api/internal/licensing/domain/release_key_test.go` *(new, `//go:build release`)* : `TestReleaseKeyIsNotPlaceholder` | 6.3 |
| | K | image job red on a throwaway branch with the placeholder | 6.3 |
| A development key blocks the release | K | image job step fails when `DEV_LICENCE_PUBKEY` is non-empty; existing `token_test.go` "trusts exactly one key" run with the image flags | 6.3 |
| A vendor-signed token activates a release | U | `token_test.go` : `TestVendorKeyVerifiesIssuedToken` | 6.2 |
| | S | staging Licensed by a vendor-issued token | 6.4 |
| The vendor tool works offline | U | `api/cmd/licence-issue/main_test.go` *(new)* : `TestSign_NoNetworkImports` (package import scan), `TestSign_PrintsOnlyToken` | 6.1 |

## identity/authentication

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Failed login is logged without the credential *(unchanged)* | U | existing row stays green | — |
| Failed login names the client address | W | `api/internal/identity/rpc/auth_handler_test.go` : `TestSignInFailure_LogsClientIPBehindTrustedProxy` | 5.3 |
| An untrusted forwarding header is ignored | W | `TestSignInFailure_IgnoresUntrustedForwardedFor` | 5.3 |

## Gaps and owner steps (with reasons)

- **Live bans** (engine and console scenarios): the live check is an
  owner step from the owner's own second address, because a ban of a CI
  runner would report it to CrowdSec's central API (design D7). The K
  replay is the automated proof.
- **Audio by ear and desk-phone calls** (NAT, SRTP, TURN relay): need a
  client on a real outside network and the owner's handset; the
  packet-capture checks are the automated half.
- **Alert mail received**: the inbox is the owner's; Alertmanager's API
  showing the alert as sent is the automated half.
- **Restore drill**: needs the owner's offline secrets by design.
- **Unsealing OpenBao** (secrets-management, both hosts): needs the
  owner's shares by design (OQ-12); the snapshot restore into a
  throwaway container (S) is the automated half, unsealed by the owner
  in the same session.
- **Shared host (owner decision 2026-12-28)**: production is a second stack on staging's Hetzner host and the restic repository stays on it. Adjusted rows are marked **adjusted** above. Real gaps: (a) no scenario proves survival of a lost host, since the live backup and the live stack share it (the drill restores from a copy the owner takes off the host; an off-host copy is a recommended follow-up); (b) a whole-host outage cannot be injected without taking production down, and staging and production fail together; (c) staging is no longer an independent rehearsal of host-level changes (firewall, kernel, reboot), so those run in the window with the owner's approval; (d) the staging stack's auto-unseal (OQ-12b) means the threshold-of-shares scenario is proved on production only.
- **Production rows (P)**: run once, after the owner's approval, before
  any data (OQ-3).

## Slice-1 gate (1.7) — results

Repository tiers (2026-12-28, branch `change/prod-readiness`):

| Command | Result |
|---|---|
| `CORE_IMAGE=atsap-core:local make ops-check` | rc=0; suites 15, 16, 10, 8, 9, 7, 8, 9, 12 passed, 0 failed (incl. `deploy_test`, `audit_test`, engine load 12) |
| `make lint` | 0 issues |
| `go test -count=1 ./...` | 38 packages ok |
| Go integration, `-tags integration -p 1` on `atsapbx_test_claude` | rc=0, 48 packages ok |
| `make quality` | rc=0 (Go unit 86.0% ≥ 85.5%; console coverage pass; govulncheck: 0 affecting our code; gitleaks: no leaks; npm audit: 0) |
| `./scripts/check-docs.sh` | docs checks passed |

Two earlier `make quality` runs failed and were not counted: a one-off
`signal: illegal instruction` in `identity/acl/oidc` (unchanged package; 3×
green alone, green in the next full run) and `queues.test.tsx > sends every
setting group as edited` timing out at 20 s under coverage; the test's
userEvent now runs with `delay: null` (2.8 s, was ~20 s).

Staging (S/X), after deploying `2ad4017`, run by Claude Code:

| Check | Result |
|---|---|
| `rotate-engine-secrets.sh --env staging` | rotated 5 secrets (ARI, AMI, engine, app, worker); app ready |
| ARI with the old password / the new one | `HTTP/1.1 401 Unauthorized` / `HTTP/1.1 200 OK` |
| `/readyz` after rotation | ready |
| res_pgsql after rotation | `Connected to atsapbx@postgres, port 5432 with username asterisk_engine`; a realtime query runs |
| `devpassword` in deployed files (excl. scripts, init SQL) | 0 |
| External TCP scan of 65.21.108.94 | 5038, 8088, 5432, 4222, 8222 closed; 5160 open only to the allow-listed IP; 8080 open is the host's Keycloak, not AtsaPBX |
| `audit.sh --env staging` (after deploying `38fb668` and re-running bootstrap) | `audit: ok (staging): no dev password, secret modes, host.env owner, no internal port published` |
| `checks/engine-secrets.sh --env staging` | `engine-secrets: ok` (AMI refuses the dev value; asterisk_engine, atsapbx_app, atsap_outbox_worker accept their secrets and refuse the dev value) |
| `host.env` | moved to `/etc/atsapbx/staging/host.env` by bootstrap; stack-dir copy removed |
| S: a call with two-way audio via 5160 from the owner's IP | **PENDING THE OWNER** |
