---
tier: heavy
directories: [api, console, core, deploy, scripts, .github]
---

# Production readiness: real engine secrets, OpenBao secrets management, SIP over TLS, TURN, edge security, backups, monitoring and a production promotion path

## Ownership

- Owner: Claude Code. Branch: `change/prod-readiness` (from `develop` at
  `b82de2d`), merged into `develop` by PR per slice gate or at the change
  end (docs/COLLABORATION.md). Helpers may take a slice on
  `change/prod-readiness-<slice>` by arrangement on the workboard.
- **Starts after `staging-deploy` (D-108, `fix/staging-deploy`) is merged.**
  This change generalises that branch's compose file, bootstrap and
  deploy scripts; it does not fork them.
- Migrations reserved: **none**. No table changes. (Next free stays 0040.)
- Contract files: `api/proto/atsapbx/v1/pbx.proto` (one additive field,
  `IceServer.credential_expires_at = 4`). Also, not contracts but shared
  files other changes touch: `.github/workflows/staging-deploy.yml`,
  `deploy/docker-compose.staging.yml` (renamed, see design D1),
  `scripts/staging/` (moved to `scripts/server/`), `core/conf.prod/`.
- Internal contracts (slice 2, task 2.0c): the OpenBao path layout and
  policies (`deploy/openbao/`), the `<NAME>_FILE` configuration
  convention and `DATABASE_PASSWORD_FILE`/`DATABASE_WORKER_PASSWORD_FILE`
  in `api/internal/config`.
- **Coordination with `pbx-voicemail` (Transit KEK).** `pbx-voicemail`
  implements the recording store's `KeyWrapper` port, its local keyring
  (`ATSAPBX_STORAGE_KEK`) and `storage rewrap` (its tasks 2.1 and 2.6);
  it is asked to make the port network-capable (context and error on
  every call, opaque `kek_id`, an optional `Rewrapper`) before its 2.1
  lands. **This change implements the OpenBao Transit adapter, the
  local-to-Transit migration and the Transit rotation runbook (task
  2.7), after `pbx-voicemail` merges into `develop`**; the rest of
  slice 2 does not wait. `recording-store-s3` reuses the adapter for the
  bucket secrets it wraps.

## Why

D-108 puts every merge on a public staging host, but D-108 itself lists
what stops the same stack from being production: Asterisk runs the dev
configuration baked into the image, so ARI, AMI and the engine's Postgres
role use the committed dev passwords (`devpassword123`); there is no
security log for CrowdSec's Asterisk collection; SIP is plain UDP/TCP on
5060 with clear RTP; TURN uses one static, installation-wide credential
(D-84 deferred short-lived ones); nothing backs up the database; nothing
alerts; and there is no production host, no release path from `main`, no
rollback procedure. PRD AC-08.4 ("no default credentials exist anywhere
in a shipped deployment"), AC-08.5 ("an external scan shows only the
documented ingress points"), AC-09.4 (rollback within 30 minutes) and
AC-09.6 (every release has upgrade notes and a rollback path) are unmet.
The licence key a release trusts is still the all-zero placeholder in
`licensing/domain/token.go`, so no real token can activate a release
build. HLD-05 §4, HLD-06 §1–2 and HLD-07 describe the target; this change
delivers the subset a single-host production needs, on top of the
staging pipeline, with staging mirroring production's security. On 2026-12-28 the owner added
secrets management: secrets held in files on the host and in GitHub
have no audit trail, no automatic rotation, and D-106's platform key
would sit in the app's environment; OpenBao fixes all three in both
environments (BR-15).

## What Changes

- **Engine production configuration (`core/conf.prod`).** Templates for
  every engine file with a credential or an address, rendered on the host
  at deploy time. ARI, AMI and the `asterisk_engine` Postgres role get
  per-deployment random secrets, generated on the host, never in git or
  in CI, stored `0600`, and rotatable by one script. AMI and ARI accept
  only the internal network. NAT: `external_signaling_address` and
  `external_media_address` are the host's public IP, `local_net` the
  container and private ranges, and the RTP range matches the published
  one. `logger.conf` gains a `security` channel to a file CrowdSec reads.
  Topology hiding (HLD-05 §4.1): no version in `User-Agent`/`Server`.
- **Secrets management with OpenBao (owner decision 2026-12-28), on
  staging and production.** One OpenBao server per environment, a
  container on an internal network only (never published), integrated
  Raft storage on its own volume, TLS on its listener, a file audit
  device (plus stdout), and Raft snapshots in the nightly backup and the
  restore drill. Unsealed by the owner's Shamir shares (OQ-12). Machine
  consumers authenticate with AppRole (response-wrapped, CIDR-bound
  `secret_id`s minted on the host; no root token after init; one
  least-privilege policy each). KV v2 holds static values (ARI/AMI,
  SMTP, Google OIDC client secret, licence token, TURN shared secret,
  JWT and media signing keys); the database secrets engine rotates the
  app's two Postgres roles as static roles; **Transit holds the
  recording store's platform key-encryption key**, so the KEK never
  sits on the app host, and `rewrap` uses Transit rotation. The app
  reads Agent-rendered files (an OpenBao Agent sidecar) and calls
  Transit through the Agent's proxy, with no new Go module; Asterisk
  and coturn configuration is rendered from KV at deploy. A sealed or
  unreachable OpenBao never cuts a running call: a running app
  continues degraded, a starting app waits, and the owner is paged.
  Staging migrates from its files and D-108's `.env` without downtime.
- **SIP over TLS and SRTP.** A `transport-tls` on 5061 with a public-CA
  certificate (Let's Encrypt, obtained by the reverse proxy and handed to
  Asterisk); desk-phone endpoints are projected on the TLS transport with
  SDES-SRTP; carrier trunks get their own transport setting so they stay
  on UDP from the carrier allow-list. The registrar reports TLS/5061.
  Browser WSS stays behind the reverse proxy on 443. **Topology rule:**
  HTTPS and WSS go through the L7 reverse proxy (Traefik, owner decision
  2026-12-28 for staging, mirrored in production); SIP and RTP are
  published directly by Asterisk and never pass an L7 proxy, because SDP,
  Via and Contact carry addresses. Phones need no client certificate
  (D-107: factory certificates are a provisioning concern, LLD-12, not
  built here).
- **TURN with time-limited credentials.** coturn runs in both stacks with
  the TURN REST shared-secret scheme; the registrar returns a credential
  valid for 12 hours with its expiry, the browser phone refreshes it
  before a call when it is near expiry, and coturn refuses relays to
  private and loopback ranges.
- **Edge security, identical on staging and production.** One bootstrap
  for both environments on the shared host: ufw plus the DOCKER-USER chain, SSH keys only, a
  restricted deploy user, unattended security upgrades (no automatic
  reboot), per-source SIP rate limits, and CrowdSec with the `linux`,
  `sshd`, `traefik`, `http-cve` and `asterisk` collections plus an
  AtsaPBX scenario that bans repeated failed console sign-ins (the failed
  sign-in log gains the client address). The firewall bouncer guards
  INPUT and DOCKER-USER. No management port (ARI, AMI, Postgres, NATS,
  the app's 8080, metrics, Traefik's dashboard) is published. Traefik
  sets the D-69 headers, TLS 1.2+, and rate-limits the sign-in RPCs.
- **Security gate.** A scan job from outside (port scan, TLS scan, SIP
  probes with SIPp) runs weekly, after every staging deploy and before a
  production promotion; anything not in the documented ingress list, a
  TLS below 1.2, a weak cipher or an answered anonymous INVITE fails it.
  A host audit script checks the hardening checklist for both environments.
- **Licensing.** The vendor's real Ed25519 public key replaces the
  placeholder; the release pipeline refuses to publish an image whose
  production key is the placeholder or that trusts a development key.
  An offline `licence-issue` command signs tokens with a key file the
  owner keeps off every server. Production runs a vendor-issued token;
  staging runs what the owner chooses (OQ-8).
- **Backups.** A nightly encrypted dump of the application and CDR
  databases plus an OpenBao Raft snapshot (never an unseal share) and
  `host.env`, into an encrypted restic repository on the host outside
  the stack's directories (OQ-4: off-host is one setting away), with
  7 daily + 4 weekly retention (LLD-12 OD-7), a backup before every
  production deploy, an automatic weekly restore into a scratch database,
  and the recording store's volume once voicemail ships. A full restore
  drill on a fresh throwaway host (OpenBao restored and unsealed first) is a gate
  before production takes data.
- **Monitoring and alerting.** The app exposes `/metrics` on the
  internal network only (HLD-07 §2 subset, `client_golang`, already in
  TOOLSET); call-quality telemetry aggregates RTCP reports into loss,
  jitter and MOS histograms (HLD-07 §1, aggregate only). Alerts for
  readiness, engine down, OpenBao sealed, down or failing to audit or
  rotate, disk, certificate expiry (443, 5061, 5349, OpenBao's 8200),
  backup age and restore-verify failure, ban and failed-sign-in spikes,
  voice quality, and deploy failure; an external probe from GitHub
  Actions catches a host that is down entirely.
- **Production stack and promotion.** A second, separate stack on the
  same shared host as staging (OQ-1, D-109): its own compose project,
  volumes, directory, secrets, OpenBao and hostname, behind the host's
  Traefik, on its own published ports. gitflow
  `release/<version>` deploys to staging; merging it into `main` and
  tagging `vX.Y.Z` promotes **the images staging tested** (no rebuild) to
  production after the owner approves in the GitHub `production`
  environment. Every production deploy runs in a maintenance window
  behind a drain gate (an app or engine restart ends live calls today,
  LLD-01 §22), takes a backup first, smoke-tests from outside, and keeps
  the previous tag for a one-command rollback. GitHub encrypted secrets
  hold only the SSH deploy credentials; every other secret lives in the
  host's OpenBao; workflow logs of this public repository never print
  one.

## Capabilities

### New Capabilities

- `operations/secrets-management`: where secrets live (OpenBao), who
  may read which, rotation, audit, the platform KEK in Transit, and
  behaviour when OpenBao is sealed or down.
- `operations/engine-configuration`: production engine configuration:
  per-deployment secrets, internal-only management interfaces, NAT and
  the security log.
- `operations/edge-security`: what a host publishes and how it is
  defended: TLS everywhere, firewall, bans, rate limits, the external
  scan gate, and staging mirroring production.
- `operations/backup-restore`: automated, encrypted, off-host backups
  with retention, automatic restore verification and the restore drill.
- `operations/monitoring`: health, internal metrics, the alert set, the
  external probe and deploy-failure notice.
- `operations/release-promotion`: release to staging, promotion of the
  same images to production with approval, maintenance window and drain,
  rollback, and log hygiene.
- `telephony-core/call-quality-telemetry`: aggregate RTCP loss, jitter
  and MOS per tenant and direction (HLD-07 §1–2 subset).

### Modified Capabilities

- `pbx-core/extension-management`: the registrar's ICE servers carry a
  time-limited TURN credential with its expiry.
- `pbx-core/endpoint-projection`: SIP desk-phone endpoints follow the
  installation's phone transport and media encryption; trunks follow a
  separate trunk transport.
- `licensing/license-token`: a release carries the vendor's real
  verifying key and its pipeline refuses the placeholder.
- `identity/authentication`: a failed sign-in log entry carries the
  client address the platform resolved.

## Decisions needed from the owner

Each had a recommended option. **All were answered by the owner on
2026-12-28** (OQ-1 and OQ-4 changed from the recommendation); the
answers are recorded in D-109.
(OQ-11 was answered on 2026-12-28; see "Dependencies approved by the
owner".)

| # | Question | Recommended | Reason | Blocks |
|---|---|---|---|---|
| OQ-1 | **Hosting and cost:** the production host | **DECIDED 2026-12-28 (changed): no new server.** Production runs on the same shared Hetzner host as staging (65.21.108.94) as a separate stack (own compose project, volumes, host directory, secrets, OpenBao, deploy user, hostname) behind the host's Traefik; staging stays as is. Recommended was a CAX21 in its own project | Owner: "do all only on this Hetzner server". **Trade-off:** shared fate with staging and the host's other services (CPU, memory and disk contention; one outage or compromise hits both); a memory limit on every container, a resource check before and after (9.0); revisit with a dedicated host before real customers (D-109) | 9.0, 9.3 |
| OQ-2 | Production hostname | **DECIDED 2026-12-28: `atsap.mbaapoh.com`** (SIP, WSS and console on one name), as recommended | Mirrors `atsap.uat.mbaapoh.com`; one certificate covers 443, 5061 and 5349 | 9.3 |
| OQ-3 | **Legal / D-01:** what production serves and who operates it | **DECIDED 2026-12-28, as recommended:** a pilot, partner-style installation operated by the owner's company; no customer data until this change is accepted and a privacy notice and data-processing terms exist | D-01 says we are a vendor, not an operator; a vendor-run host must not silently become a SaaS | 9.7 |
| OQ-4 | **New dependency + cost:** backup tool and off-host target | **DECIDED 2026-12-28 (changed): `restic` approved, repository on this host**, one per environment under `/var/backups/atsapbx/` (root-only, encrypted by restic); no Storage Box. Recommended was a Hetzner Storage Box BX11 | **Risk, accepted:** same-host backups do not survive host, disk or account loss; they protect against data mistakes and bad deploys. An off-host target is one repository setting away and is recommended before customer data (D-109) | 7.1–7.4 |
| OQ-5 | **New dependencies:** monitoring stack | **DECIDED 2026-12-28, approved:** Prometheus, Alertmanager, node_exporter and blackbox_exporter (all Apache-2.0), per stack on the shared host, internal only, each with a memory limit | HLD-06 §3 and HLD-07 §5 already design for them; disk, certificate and alert routing need no code of ours | 8.3–8.6 |
| OQ-6 | **Cost / provider:** SMTP relay for production mail and alerts | **DECIDED 2026-12-28, as recommended:** the owner's existing mail provider for `mbaapoh.com` (SMTP submission, TLS); staging app mail stays on Mailpit, staging alerts use the relay tagged `[staging]` | Production password resets and alerts need real delivery; Mailpit is dev-only (TOOLSET §5) | 8.3, 9.3 |
| OQ-7 | **New tools with non-permissive licences:** external scanners | **DECIDED 2026-12-28, approved:** `nmap` (NPSL) and `sslscan` (GPL-3.0) installed only in an ephemeral CI job, never shipped or linked; SIP probes use SIPp (already in TOOLSET) | TOOLSET's licence rule governs what ships; these never ship | 5.6 |
| OQ-8 | **Security / commercial:** vendor key custody, and staging's licence | **DECIDED 2026-12-28, as recommended:** the owner generates the vendor key offline; the private key lives only in the owner's password manager and an offline backup, never on a server or in GitHub. Staging keeps its own staging key and token (already in place, a D-108 follow-up) | One verification path everywhere (D-54); staging tests the exact production artefact | 6.2–6.4 |
| OQ-9 | **Security trade-off:** SIP exposure in production | **DECIDED 2026-12-28, as recommended:** 5061/TLS open to the internet (CrowdSec, digest auth, anonymous refusal, rate limits); 5060 UDP/TCP only from the carrier and site allow-list; RTP range open (strict RTP). Staging mirrors this on its own ports (design D2) | Desk phones register from many sites and roam; per-site allow-lists for TLS do not scale; plaintext stays closed to the internet | 3.2, 5.1 |
| OQ-10 | **Service-level trade-off:** deploys end live calls until FL-04/canary exists | **DECIDED 2026-12-28, as recommended:** production deploys only in a weekly window (default Sunday 03:00–05:00, owner's time zone); a drain gate waits up to 15 min for zero calls, then aborts; a hotfix may force with the owner's approval | LLD-01 §22: an app or engine restart ends calls; HLD-06 §2's canary needs `lifecycle-upgrade-rollback` and a second instance (D-73) | 9.1, 9.6 |
| OQ-12 | **Security / availability trade-off:** how OpenBao unseals after a restart (production) | **DECIDED by the owner 2026-12-28: Shamir, 3 shares, threshold 2, held by the owner** in separate places (password manager, offline copy, a third custodian or safe); never on a server, in a backup or in GitHub | A single Hetzner host has no KMS: cloud-KMS auto-unseal adds a provider and puts its credential on the host (a host compromise unseals anyway); Transit auto-unseal needs a second always-on server elsewhere; a static key file sits next to the data. **Trade-off:** after an unplanned reboot the stack stays down until the owner unseals (paged by OpenBaoSealed and the external probe); Transit auto-unseal from a second server stays the upgrade path (design D14.2) | 2.2, 2.9, 9.3 |
| OQ-12b | OpenBao unsealing **on staging (UAT)** | **DECIDED by the owner 2026-12-28: automatic, no owner step.** Initialised with one unseal key (1 share, threshold 1) kept on the staging host in a root-only file (0600, outside the repo and backups); an `openbao-unsealer` sidecar unseals on every start | Staging exists to test continuously, so it must come back after reboots and deploys unattended. Accepted weaker posture on staging only: production keeps Shamir (OQ-12). Since OQ-1 puts both stacks on one host, a host compromise exposes a running production OpenBao too; the staging key file never unseals production's (D-109). The unseal *drill* in the slice-2 gate runs on production's procedure |

## Dependencies approved by the owner (2026-12-28)

- **OQ-11, answered: approved.** The **OpenBao server image**
  (MPL-2.0, `quay.io/openbao/openbao`, pinned by digest; also used for
  the Agent and the CI dev-mode test container) and, if a task needs it,
  the **official Go client `github.com/openbao/openbao/api`** (MPL-2.0).
  The design needs no Go client (D14.5: `net/http` to the Agent's
  proxy); if a task later imports it, it uses the approval. Task 0.5
  still vets each in `docs/TOOLSET.md` (exact version and digest,
  licence, Trivy/`govulncheck`/OSV clean). Recorded in D-109.

## Decisions taken (recommended, D-104)

Recorded together with the owner's answers as **D-109** (next free:
D-106 is reserved by `pbx-voicemail`, D-107 is on `develop`, D-108 is on
`fix/staging-deploy`). Detail and alternatives in `design.md`.

- **DT-1** One server compose file, one bootstrap and one deploy script
  for both environments; per-environment values in a non-secret env file. Staging
  mimics production (design D1).
- **DT-2** Traefik is the reverse proxy on production too: the host's
  own Traefik, shared with staging (OQ-1); the web image only serves the
  console's files (D2).
- **DT-3** SIP and RTP straight from Asterisk; HTTPS and WSS through
  Traefik; TURN straight from coturn (D2).
- **DT-4** Engine secrets generated on the host at first deploy, `0600`,
  rotated quarterly and on suspicion in the maintenance window (D3);
  from slice 2 they live in OpenBao KV (DT-14).
- **DT-5** Asterisk's TLS certificate is the reverse proxy's Let's
  Encrypt certificate for the same name, extracted with `jq` (Debian
  package; no new library) and reloaded on renewal (D4, spike 0.2).
- **DT-6** Desk phones use TLS + SDES-SRTP installation-wide; trunks use
  `SIP_TRUNK_TRANSPORT` (UDP from the allow-list). Per-phone plaintext,
  D-107's "optional TLS/SRTP", arrives with `pbx-provisioning-packs`'
  generic onboarding; until then a production phone needs TLS+SRTP (all
  three D-107 families support it) (D5).
- **DT-7** TURN REST shared-secret credentials, 12 h, with expiry in the
  API; coturn denies private, loopback and link-local peers. D-84
  deferred this; it is now taken (D6).
- **DT-8** CrowdSec adds `asterisk` and `traefik` collections and an
  AtsaPBX failed-sign-in scenario; ban tests replay logs (`cscli
  hubtest`), never ban CI runners live, so no runner address is reported
  to CrowdSec's central API (D7).
- **DT-9** Backup schedule and retention follow LLD-12 B5 (02:30 daily,
  7 daily + 4 weekly, ≤ 35 days); host-level until
  `lifecycle-backup-restore` ships the in-app feature (D8).
- **DT-10** Call-quality telemetry is aggregate only here; the
  per-participant quality state machine and `usage_seconds` stay in the
  T-11 change (D9).
- **DT-11** Production promotes the staging-built images of the release
  branch whose tree equals the tag's tree; no rebuild on the production
  path (D10).
- **DT-12** Rollback is the previous tag; across a schema change it also
  restores the pre-deploy backup (spike 0.3) (D11).
- **DT-13** Unattended security upgrades on, automatic reboot off;
  reboots happen in the window (D7).
- **DT-14** One OpenBao server per environment, single node, Raft on a
  dedicated volume, TLS from an internal CA, internal network only, file
  plus stdout audit devices; the source of truth for every secret in
  both environments (D14.1).
- **DT-15** AppRole per consumer with response-wrapped, CIDR-bound
  `secret_id`s minted by a host issuer token; no OpenBao credential in
  GitHub; root token revoked after init, regenerated only by ceremony
  (D14.2–D14.3).
- **DT-16** Database credentials: **static roles** rotating the
  existing `atsapbx_app` and `atsap_outbox_worker` passwords (7 days
  production, 24 h staging), not dynamic roles, because migrations run
  as and objects are owned by `atsapbx_app`, the worker needs BYPASSRLS,
  D-101 keeps roles in the installer, and open `pgxpool` connections
  survive a password change; the pool reads the password file per new
  connection and retries once on 28P01. `asterisk_engine` stays in KV,
  rotated in the window (D14.4).
- **DT-17** An OpenBao Agent sidecar renders files on tmpfs read through
  a `<NAME>_FILE` convention, and proxies Transit calls; the app gets no
  OpenBao library (D14.5).
- **DT-18** The recording store's platform KEK is the non-exportable
  Transit key `atsapbx-storage-kek`; rotation is Transit rotation plus
  `rewrap` through `transit/rewrap`; versions trimmed only after 35
  days (D14.6).
- **DT-19** Sealed or down: running calls and a running app continue
  (degraded, paged); an app start waits; Alertmanager's send-only SMTP
  credential is the one secret kept on disk so the alert can leave a
  sealed host (D14.8).
- **DT-20** Staging migrates without downtime: copy values unchanged,
  switch readers, shred files, then rotate (D14.5).

## Impact

- **Specs:** seven new capabilities (six under a new `operations`
  domain, one in `telephony-core`) and four modified ones, listed above.
- **Database:** no migration. The `asterisk_engine` role's password is
  set by the deploy's privileged stage (D-101: roles and their
  credentials come from the installer/upgrade step, not migrations).
- **Code:**
  - `pbx/acl/asterisk` and `config`: `SIP_TRUNK_TRANSPORT`,
    `SIP_PHONE_MEDIA_ENCRYPTION`, projection and reconcile.
  - `pbx` registrar: TURN REST credentials; proto field
    `IceServer.credential_expires_at`; OpenAPI, TS clients, `docs/API.md`.
  - Console browser phone: refresh near expiry.
  - `identity`: client address on failed sign-in entries.
  - `licensing/domain`: the real vendor key; `cmd/licence-issue`.
  - `config`: the `<NAME>_FILE` convention; `internal/postgres`: the
    password file in `BeforeConnect` and migrate, one retry on 28P01;
    `internal/secrets/openbao` (Transit client over the Agent socket,
    `net/http`); `recordingstore/keys` Transit `KeyWrapper` (after
    `pbx-voicemail`); readiness reports OpenBao.
  - A `/metrics` handler on the internal listener; `telephony` RTCP
    aggregation from AMI.
- **Engine and deploy:** `core/conf.prod/*.tmpl`, `deploy/` server
  compose with OpenBao, its Agent, coturn, monitoring and Traefik
  config, `deploy/openbao/` (config, policies, Agent templates), `deploy/crowdsec/`,
  `scripts/server/` (bootstrap, bao-init, bao-configure,
  bao-migrate-secrets, deploy, render, rotate, backup, restore,
  rollback, audit), three workflows (`production-deploy`,
  `security-scan`, `prod-probe`) and the staging workflow extended to
  `release/*`.
- **Docs:** HLD-05 §4, HLD-06 §1–2 and "Browser transport", HLD-07 §5 as
  built; TOOLSET (new tools once approved); runbooks for deploy,
  rollback, restore, rotation, OpenBao (unseal, root ceremony, KEK
  rotation) and the security checklist; D-109.
- **Decisions:** implements D-54, D-69, D-84 (its deferred alternative),
  D-101, D-105, D-107 and D-108's production follow-ups; extends D-106's
  `KeyWrapper` with a Transit backend (the local keyring stays for the
  dev rig and partner installations without OpenBao); re-decides
  nothing.

## Out of scope (deferred, with where it goes)

- Zero-downtime canary upgrades, drain through a `MaintenanceGate`, and
  the in-app installer, upgrade, backup and diagnostic bundle (HLD-06 §2,
  §4; LLD-12 Part B): `lifecycle-*` changes.
- Per-participant quality states, `usage_seconds`, dispute
  reconstruction (HLD-07 §1.2, AC-07.8): the T-11 quality change.
- Per-phone plaintext SIP and the provisioning server (D-107, LLD-12
  Part A): `pbx-provisioning-server`, `pbx-provisioning-packs`.
- The S3 recording backend and BYO bucket: `recording-store-s3`.
- Multi-node, HA Postgres, a second app instance (D-73), Ansible roles
  (HLD-06 §3): later, with their own decisions.
- A remote entitlement confirmer (D-102): its own change.
- Tracing backends (HLD-07 §4) and log shipping off-host.
