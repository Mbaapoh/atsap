# Coverage: prod-readiness

The test plan written at propose time (D-93, `docs/TESTING.md` §8).
Every `#### Scenario` in this change's ten delta specs is mapped below to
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

**Scenario count: 83** (27 requirements).

| Spec | Requirements | Scenarios |
|---|---|---|
| operations/engine-configuration (new) | 4 | 12 |
| operations/edge-security (new) | 6 | 15 |
| operations/backup-restore (new) | 3 | 10 |
| operations/monitoring (new) | 4 | 8 |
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

## operations/engine-configuration

### Requirement: Engine credentials are unique per deployment and never committed

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A first deployment generates its own credentials | K | `scripts/server/test/render_test.sh` : `first_run_generates_secrets_0600` | 1.2 |
| | S | `checks/engine-secrets.sh` : files `0600`, owned root/deploy, non-empty, 32+ bytes | 1.7 |
| Two deployments never share a credential | S + P | `checks/engine-secrets.sh --fingerprint` on each host; 8.7 compares the SHA-256 fingerprints (never the values) | 8.7 |
| A development default is refused | K | `render_test.sh` : `refuses_devpassword`, `refuses_unrendered_placeholder` | 1.2 |
| | S | `audit.sh` : `no_dev_password` | 1.7 |
| Rotation replaces every engine credential | S | `checks/rotate.sh` : old ARI/AMI/engine-role passwords refused, `/readyz` ready | 1.6 |

### Requirement: Engine management interfaces are reachable only from inside

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| The manager interface is not reachable from outside | X | `security-scan.yml` : nmap 5038, 8088 not open | 1.7, 4.6 |
| The manager interface refuses another internal address | K | `scripts/server/test/engine_load_test.sh` : AMI login from a second Docker network refused | 1.2 |
| Only the WebSocket path is proxied | X | `security-scan.yml` : `GET https://<site>/ari/api-docs/resources.json` not 200 | 4.4 |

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
| | A | live ban from the owner's second address, then `cscli decisions delete` (owner step: never ban a CI runner, design D7) | 4.7 |
| The engine's version is not disclosed | X | `security-scan.yml` : SIPp OPTIONS to 5061, response headers carry no version | 4.6 |

## operations/edge-security

### Requirement: A host publishes only the documented ingress points

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| An external scan finds only documented ports | X | `security-scan.yml` : nmap result equals `deploy/expected-ports.<env>.txt` | 4.6 |
| A container port outside the list is not reachable | K | `scripts/server/test/firewall_test.sh` : generated DOCKER-USER rules drop by default | 4.1 |
| | X | 4.6's red test: a test container publishes 9999, scan fails, port removed | 4.6 |
| Plain SIP is refused from an address not on the allow-list | X | `security-scan.yml` : SIPp OPTIONS to 5060 from the runner gets no response | 2.6, 4.6 |

### Requirement: Every public protocol is encrypted

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Old TLS is refused | X | `security-scan.yml` : sslscan 443, 5061, 5349: no SSLv3/TLS1.0/1.1, no weak or anonymous cipher | 2.2, 3.3, 4.4 |
| Desk-phone media is encrypted | S + A | `checks/srtp.sh`: host `tcpdump` during a TLS phone call; RTP payload type check finds SRTP only (owner step: phone on the owner's network) | 2.6 |
| HTTP is redirected | X | `security-scan.yml` : `curl -I http://<site>/` → 301/308 to https; HSTS on the https response | 4.4 |

### Requirement: Abusive sources are banned at the host firewall

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Repeated failed console sign-ins ban the source | K | `deploy/crowdsec/tests/console-auth-bf` : 10 failures in 5 min → ban 4 h; 9 → none | 4.2 |
| | A | live: owner's second address, then delete the decision | 4.7 |
| A ban expires | K | hubtest asserts decision duration `4h` | 4.2 |
| The operator is never banned | K | `firewall_test.sh` : owner address written to CrowdSec's allowlist | 4.1 |
| | S | `audit.sh` : `operator_allowlisted` | 4.5 |

### Requirement: Sign-in and signalling are rate-limited per source

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A burst of sign-in requests is slowed | X | `security-scan.yml` : 30 sign-in requests in 1 s from the runner, ≥ 1 gets 429; a later single request is not 429 | 4.4 |
| A SIP flood from one address is dropped | K | `firewall_test.sh` : `hashlimit` rule present with 20/s burst 40 | 4.1 |
| | S | `checks/sip-flood.sh`: SIPp at 100 OPTIONS/s from the host's own second address via the public IP; iptables counters show drops (no ban: local source allowlisted) | 4.7 |

### Requirement: Hosts are hardened and the hardening is checked

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Password SSH is refused | X | `security-scan.yml` : nmap `ssh-auth-methods` lists `publickey` only | 4.6 |
| The audit reports a miss | K | `scripts/server/test/audit_test.sh` : each seeded miss fails with its rule name | 4.5 |
| | S | 7.4 fault injection: audit metric failing → HostAuditFailed mail | 7.6 |

### Requirement: Staging is defended exactly as production

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| The scan gates promotion | K | `production-deploy.yml` lint: `deploy` job `needs: security-scan` | 8.2 |
| | X | 8.2 dry run with a failing scan stops before approval | 8.2 |
| Both hosts pass the same audit | S + P | `audit.sh` run on both, same check list printed | 8.7 |

## operations/backup-restore

### Requirement: Backups are automatic, encrypted and kept off the host

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A nightly backup reaches the off-host store | S | `checks/backup.sh`: timer active; a run creates a snapshot listed off-host; metric updated | 6.1 |
| A deploy is preceded by a backup | K | `scripts/server/test/deploy_test.sh` : dry-run plan shows backup before pull; a failing backup stub aborts | 8.1 |
| The storage provider cannot read a backup | S | `checks/backup.sh --opaque`: raw repository files contain no `CREATE TABLE`, no secret fingerprint | 6.1 |
| Recordings are included once a recording store exists | S | `checks/backup.sh --media` (only when `pbx-voicemail` has merged; else follow-up row in that change, task 6.3) | 6.3 |

### Requirement: Backup retention is bounded

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Old snapshots are pruned | K | `scripts/server/test/backup_test.sh` : forget flags `--keep-daily 7 --keep-weekly 4`, a fixture repository with 40 days of snapshots keeps 11 | 6.1 |

### Requirement: Restores are verified automatically and drilled

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| The weekly restore check passes | S | `checks/restore-verify.sh` | 6.2 |
| A failed restore check alerts | K | `promtool test rules` : RestoreVerifyFailed | 7.4 |
| | S | corrupted snapshot → verify fails → mail | 6.2, 7.6 |
| The restore drill rebuilds the installation | A | 6.4 drill (owner step: needs the owner's offline secrets and a throwaway host) | 6.4 |
| A stale drill blocks a release | K | `scripts/release-checklist.sh` *(new)* fails when the runbook's drill date is > 90 days old | 8.6 |

## operations/monitoring

### Requirement: Metrics are exposed only on the internal network

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Metrics are refused from outside | W | `api/internal/server/metrics_test.go` *(new)* : `TestMetrics_RefusedFromPublicAddress`, `TestMetrics_ServedToInternal` | 7.1 |
| | X | `security-scan.yml` : `https://<site>/metrics` not 200 | 7.1 |
| Metrics carry no personal data | U | `metrics_test.go` : `TestMetrics_LabelAllowList` (every registered label in the allow-list) | 7.1 |

### Requirement: The operator is alerted on the defined conditions

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| The app stops being ready | K | `deploy/monitoring/tests/alerts_test.yml` *(new)* : AppNotReady | 7.4 |
| | S + A | stop the app on staging → mail received (owner's inbox) | 7.6 |
| A certificate nears expiry | K | `alerts_test.yml` : CertExpiring per port | 7.4 |
| A backup is missed | K | `alerts_test.yml` : BackupStale | 7.4 |
| | S | stale textfile metric → mail | 7.6 |
| The disk fills | K | `alerts_test.yml` : DiskFilling warn and page | 7.4 |
| | S | 91 % on a loop-mounted test filesystem → page | 7.6 |

### Requirement: A host that is entirely down is detected from outside

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| The host is unreachable | X | `prod-probe.yml` red and an `ops-alert` issue when staging's app is stopped | 7.5 |
| Alerting itself is down | X | `prod-probe.yml` red when staging's Alertmanager is stopped | 7.5 |

### Requirement: A failed deploy is recorded and notified

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A deploy fails its smoke test | X | a `workflow_dispatch` with `fail_smoke=true` (test input) opens an issue naming env, SHA and step | 7.5 |

## operations/release-promotion

### Requirement: Production runs only images staging has run

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A tagged release promotes the staging images | K | `scripts/server/test/tree_match_test.sh` : fixture repo, merge commit tag matches release head | 8.2 |
| | P | 8.7: production image digests equal staging's for the release | 8.7 |
| A release with no staging images is refused | K | `tree_match_test.sh` : no match → exit 1 with message | 8.2 |

### Requirement: A production deploy needs the owner's approval

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A deploy waits for approval | X | 8.2 dry run stops at the `production` environment gate | 8.2 |
| A branch cannot deploy to production | X | `workflow_dispatch` from a branch targeting `production` is refused by the environment's tag rule | 8.3 |

### Requirement: Production deploys respect the maintenance window and drain calls

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Outside the window the deploy aborts | K | `deploy_test.sh` : `outside_window_aborts`, `force_window_proceeds` | 8.1 |
| Live calls hold the deploy | K | `deploy_test.sh` : channel-count stub > 0 for 16 min aborts; drops to 0 proceeds | 8.1 |
| | S | a live staging call holds the deploy until hang-up | 8.1 |
| An app-only release does not restart the engine | S | `checks/deploy.sh`: Asterisk container start time unchanged after an app-only deploy | 8.1 |

### Requirement: A failed release can be rolled back within 30 minutes

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Rollback without a schema change | S | `checks/rollback.sh --same-schema` timed | 8.4 |
| Rollback across a schema change | I | spike 0.3 result (the older image refuses a newer schema) | 0.3 |
| | S | `checks/rollback.sh --schema` timed < 30 min | 8.4 |
| | P | once on production before any data | 8.7 |
| A release without notes is refused | K | `release-checklist.sh` fails without `docs/releases/<version>.md` holding "Upgrade notes" and "Rollback" | 8.6 |

### Requirement: No secret appears in a public log

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A workflow that dumps its environment is rejected | K | `scripts/check-workflow-hygiene.sh` : seeded `printenv`, `set -x`, `docker compose config`, `pull_request_target` each fail | 8.5 |
| A fork's pull request gets no secret | K | hygiene check: no deploy job triggers on `pull_request`; deploy jobs use environments | 8.5 |

## telephony-core/call-quality-telemetry

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A clean call scores high | U | `api/internal/telephony/domain/quality_test.go` *(new)* : `TestEstimateMOS_CleanG711AtLeast4` | 7.2 |
| A lossy call scores low | U | `TestEstimateMOS_SixPercentLossBelow3_5`, `TestEstimateMOS_Bounded` | 7.2 |
| Browser calls are measured too | E | `api/internal/telephony/e2e/quality_test.go` *(new)* : `TestQuality_PJSIPAndWebRTCObserved` | 7.2 |
| A report for an unknown channel is ignored | U | `api/internal/telephony/acl/rtcp_test.go` *(new)* : `TestRTCP_UnknownChannelIgnored` | 7.2 |
| Sustained bad quality alerts | K | `alerts_test.yml` : VoiceQualityDegraded | 7.4 |

## pbx-core/endpoint-projection

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A SIP extension uses TLS and SRTP when configured | I | `api/internal/pbx/acl/asterisk/projector_integration_test.go` : `TestProjector_SIPExtensionTLSAndSDES` | 2.3 |
| | S + A | 2.6 TLS phone call | 2.6 |
| A clear-media offer is refused when SRTP is required | S | `checks/srtp.sh --clear-offer`: SIPp INVITE over TLS with RTP/AVP SDP → 488 | 2.6 |
| Signalled SRTP keys over a clear transport are refused at startup | U | `api/internal/config/config_test.go` : `TestConfig_SDESRequiresTLSPhoneTransport` | 2.3 |
| A stale media encryption is repaired | I | `projector_integration_test.go` : `TestReconcile_SIPMediaEncryptionDriftRepaired` | 2.3 |
| The default installation is unchanged | I | `TestProjector_DefaultsUnchanged` (no new settings → rows identical to today's) | 2.3 |
| Trunks keep UDP while phones use TLS | I | `trunk_integration_test.go` : `TestTrunk_UsesTrunkTransport`; `inbound_projection_integration_test.go` : `TestIngress_UsesTrunkTransport` | 2.3 |
| A trunk on the wrong transport is repaired | I | `trunk_integration_test.go` : `TestReconcile_TrunkTransportDriftRepaired` | 2.3 |

## pbx-core/extension-management

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Configured TURN reaches the browser phone *(unchanged)* | W, C | existing `handler_test.go` and `PhonePage.test.tsx` rows stay green | — |
| Unconfigured TURN changes nothing *(unchanged)* | W | existing row stays green | — |
| A time-limited credential carries its expiry | U | `api/internal/pbx/domain/turn_credential_test.go` *(new; pure, so in `domain` per the F5 placement rule)* : `TestTURNCredential_MatchesCoturnVector`, `TestTURNCredential_Expiry` | 3.1 |
| | W | `handler_test.go` : `TestGetSipRegistrar_TimeLimitedTURN` | 3.1 |
| The TURN username reveals no personal data | U | `turn_credential_test.go` : `TestTURNCredential_UsernameOpaque` | 3.1 |
| An expired credential is refused by the relay | X | `checks/turn.sh` from outside: `turnutils_uclient` with an expired username → 401 | 3.3 |
| The browser phone refreshes a credential near expiry | C | `console/src/features/softphone/client.test.ts` : "re-reads the registrar when TURN expires within an hour" and "does not when it has longer" | 3.2 |
| | B | `console/e2e/softphone.spec.ts` : "a call after near-expiry uses the refreshed TURN credential" | 3.2 |
| The relay never reaches internal addresses | X | `checks/turn.sh` : peer `10.0.0.1`, `127.0.0.1`, `169.254.169.254` refused (403) | 3.3 |

## licensing/license-token

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| A placeholder key blocks the release | U | `api/internal/licensing/domain/release_key_test.go` *(new, `//go:build release`)* : `TestReleaseKeyIsNotPlaceholder` | 5.3 |
| | K | image job red on a throwaway branch with the placeholder | 5.3 |
| A development key blocks the release | K | image job step fails when `DEV_LICENCE_PUBKEY` is non-empty; existing `token_test.go` "trusts exactly one key" run with the image flags | 5.3 |
| A vendor-signed token activates a release | U | `token_test.go` : `TestVendorKeyVerifiesIssuedToken` | 5.2 |
| | S | staging Licensed by a vendor-issued token | 5.4 |
| The vendor tool works offline | U | `api/cmd/licence-issue/main_test.go` *(new)* : `TestSign_NoNetworkImports` (package import scan), `TestSign_PrintsOnlyToken` | 5.1 |

## identity/authentication

| Scenario | Tier | Test / check | Task |
|---|---|---|---|
| Failed login is logged without the credential *(unchanged)* | U | existing row stays green | — |
| Failed login names the client address | W | `api/internal/identity/rpc/auth_handler_test.go` : `TestSignInFailure_LogsClientIPBehindTrustedProxy` | 4.3 |
| An untrusted forwarding header is ignored | W | `TestSignInFailure_IgnoresUntrustedForwardedFor` | 4.3 |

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
- **Production rows (P)**: run once, after the owner's approval, before
  any data (OQ-3).
