# Design: production readiness

Context: D-108 (staging host and pipeline) and its two production
follow-ups; HLD-05 §4 (edge security), HLD-06 §1–2 and "Browser (WebRTC)
transport, TLS and TURN", HLD-07 §1–2 and §5, HLD-09 §6 (health); LLD-01
§22 (an app restart ends calls today); LLD-12 Part B (backup format and
retention, OD-7); D-54 (licence keys), D-69 (one HTTPS origin), D-73
(single instance), D-84 (TURN), D-101 (roles from the installer), D-105
(GitHub Actions, gitflow), D-106 (recording store, KEK), D-107 (phones).
Read those first. This file records what the change decides on top of
them, and where it departs. Owner questions OQ-1 to OQ-10 are in
`proposal.md`; a section that depends on one names it.

## Context

Staging (`fix/staging-deploy`) runs `deploy/docker-compose.staging.yml`:
Postgres, NATS, Asterisk (dev config baked into the image), Mailpit, the
app and a Caddy `web` image; GitHub Actions builds arm64 images to GHCR
and `scripts/staging/deploy.sh` pulls, restarts and smoke-tests. On
2026-12-28 the owner decided staging reuses the host's existing Traefik
instead of publishing Caddy on 80/443. `deploy/docker-compose.prod.yml`
is an older single-VPS file that publishes 8088, 5038 and 8080 and
expects a hand-filled `core/conf.prod`; it is replaced. There is no
`logger.conf` or `rtp.conf` in `core/conf/`, no `/metrics`, and the
licence key a release trusts is an all-zero placeholder.

## Goals / Non-Goals

**Goals:** the same images and compose on staging and production with
production configuration; no default credential anywhere (AC-08.4); only
documented ingress (AC-08.5); encrypted signalling and media for phones
and browsers; tested backups; alerts a person receives; a release path
with approval and a rollback inside 30 minutes (AC-09.4, AC-09.6).

**Non-Goals:** see the proposal's "Out of scope". In particular no
zero-downtime upgrade: deploys happen in a window and may end calls
(OQ-10).

## D1. One server stack for both hosts

`deploy/docker-compose.staging.yml` becomes `deploy/docker-compose.server.yml`,
used by both hosts. What differs is data, never structure:

| Per host (`/opt/atsapbx/host.env`, not secret, written by bootstrap) | Secret (`/opt/atsapbx/secrets/`, `0600`, host only) |
|---|---|
| `ATSAPBX_ENV` (`staging`/`production`), `SITE_ADDRESS`, `PUBLIC_IP`, `SIP_ALLOW` (5060 allow-list), RTP and TURN ranges, `ALERT_EMAIL`, maintenance window | ARI, AMI, engine-role, Postgres superuser, app role, JWT key, TURN shared secret, storage KEK, backup repository password, SMTP credential, licence token |

`scripts/staging/` moves to `scripts/server/` with a `--env` argument;
the staging workflow calls the same `deploy.sh staging <sha>`. Mailpit
runs only when `ATSAPBX_ENV=staging` (a compose profile), so production
has no dev-only service. **Reason:** "staging mimics production" holds
only if the files are the same. **Alternative:** a production overlay
file (rejected: drift by construction).

## D2. Topology: what goes through the proxy and what does not

```text
Internet ──443/tcp (+80 for ACME)──▶ Traefik ──▶ web (console files)
                                            ├─▶ app:8080   /atsapbx.v1.*, /healthz, /readyz
                                            └─▶ asterisk:8088  /ws  (WSS → WS, browser SIP)
Internet ──5061/tcp SIP-TLS ─────────▶ Asterisk (direct, published)
Allow-list ─5060/udp,tcp SIP ────────▶ Asterisk (carriers, allow-listed sites)
Internet ──10000-10999/udp RTP/SRTP ─▶ Asterisk (direct)
Internet ──3478/udp,tcp, 5349/tcp, 49152-49407/udp ─▶ coturn (host network)
Internal only: Postgres 5432, NATS 4222, ARI/AMI 8088/5038 (except /ws), app 8080 and /metrics, Prometheus, Alertmanager, exporters
```

SIP and RTP never pass an L7 proxy: SDP, Via and Contact carry
addresses, and a proxy would also hide the source address CrowdSec and
the carrier allow-list need. An L4 passthrough is rejected for the same
reason (Asterisk does not read the PROXY protocol). Traefik on production
is configured as on staging (DT-2): the same entrypoints, TLS options
(TLS 1.2+, `sniStrict`), middlewares (D-69 headers, a rate limit on
`/atsapbx.v1.AuthService/`, request-size limit), JSON access log to a
file CrowdSec reads, dashboard and API disabled. On staging Traefik is
the host's existing instance and our routers are a dynamic-config file
it loads; on production a pinned Traefik container from the server
compose runs with the same file. The `web` image becomes a plain file
server (Caddy with `auto_https off`, listening on :8080, unpublished).
The RTP range widens from 10000–10200 to 10000–10999 (500 concurrent
calls, HLD-06 §3.1 launch capacity, at two ports each).

## D3. Engine secrets: generated on the host, rendered into `conf.prod`

`core/conf.prod/` holds templates (`*.conf.tmpl`) for `ari.conf`,
`manager.conf`, `http.conf`, `pjsip.conf` (global, transports only),
`rtp.conf`, `logger.conf`, `res_pgsql.conf`, `cdr_pgsql.conf`,
`cel_pgsql.conf` and `extensions.conf` (copied unchanged). Templates use
`${VAR}` placeholders and contain no secret. `scripts/server/render-engine-conf.sh`:

1. On first deploy, creates each missing secret with `openssl rand
   -base64 32` (URL-safe, no quotes), `umask 077`.
2. Renders templates with `envsubst` limited to a named variable list
   (so a stray `$` in Asterisk syntax is untouched) into
   `/opt/atsapbx/engine-conf/`, mounted read-only over `/etc/asterisk`.
3. Refuses to finish if any rendered file contains `devpassword` or an
   unrendered `${` (the K-tier test asserts the same on a fixture).

The app reads ARI/AMI credentials from the same secret files through its
`.env` (rendered too). The `asterisk_engine` role's password is set by
the deploy's privileged stage (`ALTER ROLE … PASSWORD` as the Postgres
superuser, inside the Postgres container): D-101 keeps role credentials
out of migrations. **Rotation** (`rotate-engine-secrets.sh`): new value,
`ALTER ROLE`, re-render, `manager reload`/`module reload res_ari.so`,
then restart the app, which ends calls (LLD-01 §22), so it runs in the
maintenance window; quarterly, and at once on suspicion. AMI:
`bindaddr=0.0.0.0` inside the container but `deny=0.0.0.0/0`,
`permit=<voip network CIDR>`; the port is not published. ARI is served
by the HTTP server whose only proxied path is `/ws`. **Alternative:**
secrets in GitHub encrypted secrets, pushed on each deploy (rejected: a
workflow mistake in a public repo would print them; the host is the only
place that needs them).

**NAT.** `transport-udp`, `transport-tcp` and `transport-tls` carry
`external_signaling_address=${PUBLIC_IP}`,
`external_media_address=${PUBLIC_IP}` and `local_net` for
`172.16.0.0/12`, `10.0.0.0/8`, `192.168.0.0/16`. `rtp.conf`:
`rtpstart`/`rtpend` = the published range, `strictrtp=yes`,
`icesupport=yes`. The endpoint-side `rtp_symmetric`, `force_rport` and
`rewrite_contact` are already projected per endpoint.

**Security log.** `logger.conf`: `security => security` (file
`/var/log/asterisk/security` on the `asterisk-logs` volume, which
bootstrap binds to `/var/lib/atsapbx/asterisk-logs` on the host) and
`res_security_log` loaded. CrowdSec acquires that file with type
`asterisk` (`crowdsecurity/asterisk` collection). Logrotate on the host
keeps 14 days.

**Topology hiding (HLD-05 §4.1).** `user_agent = AtsaPBX` (no version)
in `pjsip.conf` `[global]`; `servername` in `http.conf` with no version.

## D4. The TLS certificate for SIP and TURN

Traefik obtains the Let's Encrypt certificate for `SITE_ADDRESS` (it
already does for HTTPS). A host systemd timer (`atsapbx-cert-sync`, every
6 hours) extracts that name's certificate and key from Traefik's ACME
store with `jq` into `/opt/atsapbx/tls/` (`0640`, group readable by the
Asterisk and coturn containers' users), and when the fingerprint changed
reloads Asterisk's TLS transport and sends coturn `SIGUSR2`. How Asterisk
22 reloads a TLS transport's certificate without dropping registered TLS
flows is measured by **spike 0.2**: the expected result is `pjsip reload`
with `allow_reload=yes` on `transport-tls`; the fallback is a restart of
Asterisk in the next maintenance window, with the certificate renewed 30
days before expiry so a window always comes first. Phones verify the
server certificate against their trust store; the ISRG roots are present
on current Yealink, Grandstream and Fanvil firmware, and the runbook
lists how to load the root on older firmware rather than turning
verification off. No client certificate is required (D-107).
**Alternatives:** a separate ACME client container for Asterisk (`lego`
or certbot; rejected: a second ACME account and an HTTP-01 route through
Traefik for one name it already holds); a self-signed certificate
(rejected: phones and browsers would need verification off).

## D5. SIP phones on TLS + SRTP; trunks on their own transport

Today `SIP_TRANSPORT` names the transport for both phones and trunks
(`pbx/acl/asterisk` projector, trunk and ingress projection). The change
adds:

- `SIP_TRUNK_TRANSPORT` (default: the value of `SIP_TRANSPORT`, so an
  existing installation is unchanged) used for trunk and carrier-ingress
  endpoints;
- `SIP_PHONE_MEDIA_ENCRYPTION` (`no` default, `sdes`) projected as
  `media_encryption` on SIP-device extensions, with
  `media_encryption_optimistic=no`, and checked by reconcile as drift
  like the WebRTC media timeout.

Production and staging set `SIP_TRANSPORT=transport-tls`,
`SIP_TRUNK_TRANSPORT=transport-udp`, `SIP_PHONE_MEDIA_ENCRYPTION=sdes`,
`SIP_PUBLIC_TRANSPORT=tls`, `SIP_PUBLIC_PORT=5061`. The dev rig keeps
UDP and no SRTP (the owner's baresip phones on 5070/5071 are untouched).
WEBRTC extensions keep DTLS-SRTP (unchanged). SDES keys travel in SDP,
so SDES is offered only over TLS; the projection refuses at startup a
configuration with `sdes` on a non-TLS phone transport. **Departure from
D-107's "optional TLS/SRTP" for generic phones:** none; that per-phone
choice is the generic onboarding helper's (`pbx-provisioning-packs`).
Until it ships, production phones must support TLS+SRTP (DT-6).

## D6. TURN: REST shared-secret credentials

coturn runs with `use-auth-secret`, `static-auth-secret` from the host
secret, `realm=${SITE_ADDRESS}`, TLS on 5349 with the D4 certificate,
relay ports 49152–49407, `no-multicast-peers`, `denied-peer-ip` for
`0.0.0.0/8`, `10.0.0.0/8`, `100.64.0.0/10`, `127.0.0.0/8`,
`169.254.0.0/16`, `172.16.0.0/12`, `192.168.0.0/16`, `::1`, `fc00::/7`,
`fe80::/10` (a relay must never reach the host's internal network),
`user-quota=12`, `total-quota=1200`, `no-cli`, and no TCP relay. The app
computes the credential per request: username
`<expiry unix seconds>:<opaque id>` where the opaque id is a keyed hash
of the principal (no email or tenant name reaches coturn's log), and
credential `base64(HMAC-SHA1(secret, username))` (coturn's scheme;
`gosec` G505 is suppressed with that reason). TTL `TURN_CREDENTIAL_TTL`,
default 12 h. `GetSipRegistrar` returns it with
`IceServer.credential_expires_at`. When `TURN_SHARED_SECRET` is unset the
static `TURN_USERNAME`/`TURN_CREDENTIAL` of D-84 are returned with no
expiry (dev rig unchanged). The browser phone re-reads the registrar
before placing or answering a call when the credential expires within
one hour. A call outlives its credential safely: coturn checks the
credential at allocation, and the browser refreshes allocations with
the credential it was given until the call ends, which the 12 h TTL
covers for any call under 11 h.

## D7. Host hardening and CrowdSec

`scripts/server/bootstrap.sh --env staging|production` (from D-108's
script) is idempotent and owns:

- packages: Docker CE, ufw, unattended-upgrades (security origin only,
  `Automatic-Reboot "false"`; `needrestart` lists pending restarts in the
  daily audit mail), CrowdSec and its iptables bouncer, `jq`,
  `restic` (OQ-4), `prometheus-node-exporter` only if OQ-5 chooses host
  packages (otherwise containers);
- users: `deploy` (docker group, restricted key, no sudo);
  `PasswordAuthentication no`, `PermitRootLogin prohibit-password`,
  `MaxAuthTries 3`;
- firewall (ufw and DOCKER-USER, the D-108 pattern): 22, 80, 443/tcp,
  443/udp; 5061/tcp (OQ-9); 5060 udp/tcp only from `SIP_ALLOW`; RTP
  range; TURN ports; everything else dropped; per-source `hashlimit` on
  new SIP packets (5060/5061) of 20/s, burst 40;
- CrowdSec: collections `linux`, `sshd`, `traefik`, `http-cve`,
  `asterisk`; acquisition of Traefik's access log, Asterisk's security
  log and the app container's JSON log; the AtsaPBX parser and scenario
  in `deploy/crowdsec/` (`atsapbx/console-auth-bf`: 10 failed sign-ins
  from one address in 5 minutes → 4 h ban); bouncer chains INPUT and
  DOCKER-USER; central API sharing on, console enrolment off (D-108).

**Ban tests never ban a CI runner live.** A live ban would report the
runner's address to the central API and pollute the community
blocklist. Parsers and scenarios are proven with `cscli hubtest` on
captured log lines (K tier); the live check is an owner step from the
owner's own address with a matching `cscli decisions delete` afterwards.

**Failed sign-in address.** `warnAuthFailure` adds `client_ip`, the
address resolved through `ATSAPBX_TRUSTED_PROXIES` (the same resolution
the rate limiter uses). Nothing else in the entry changes.

`scripts/server/audit.sh` checks the checklist on a host and exits
non-zero on any miss: sshd settings, ufw active, DOCKER-USER rules in
place, CrowdSec and bouncer running with both chains, unattended
upgrades enabled, no container port published outside the D2 list
(`docker ps` format), secrets `0600` and owned by root/deploy, no
`devpassword` in the rendered engine config or `.env`, certificate valid
for > 14 days. It runs daily (result as a metric, D9) and in every
slice gate on both hosts.

**External scan** (`.github/workflows/security-scan.yml`): weekly, on
`workflow_run` after a staging deploy, and as a required job of
production promotion. From a GitHub runner (outside both hosts): `nmap`
TCP full range and UDP for the documented ports plus the top 100 (OQ-7);
`sslscan` on 443, 5061 and 5349 (fail on TLS < 1.2, a weak or anonymous
cipher, or a certificate that expires within 14 days); SIPp probes
(OPTIONS, REGISTER without credentials, INVITE to a number) on 5061 that
must get 401/403 or no dialog, and on 5060 that must get no answer
(filtered for a non-allow-listed source). The expected port list lives
in `deploy/expected-ports.txt` per environment; any difference fails.

## D8. Backups

`scripts/server/backup.sh`, run by a systemd timer at 02:30 (host time
zone) and by the deploy script before every production deploy:

1. `pg_dump -Fc` of `atsapbx` and the CDR/CEL database from inside the
   Postgres container (no client tools on the host or in the API image).
2. A tarball of `/opt/atsapbx/secrets`, `.env` and `host.env`.
3. The recording store's local volume when it exists (`pbx-voicemail`'s
   `local` adapter; objects are already envelope-encrypted, D-106).
   **The storage KEK is in `secrets/`, so a restore of the tarball
   restores the KEK; the owner also keeps an offline copy**, because a
   backup set whose only KEK copy is inside itself is lost with its
   password.
4. `restic backup` to the off-host repository (OQ-4), then `restic
   forget --keep-daily 7 --keep-weekly 4 --prune` (LLD-12 OD-7, ≤ 35
   days, which also bounds deleted-recording residue, AC-07.3), then
   `restic check --read-data-subset=5%` weekly.
5. Writes `atsapbx_backup_last_success_timestamp_seconds` to the
   node_exporter textfile directory.

The repository password is a host secret; the owner holds an offline
copy (the restore drill proves the offline copy works). Weekly,
`restore-verify.sh` restores the latest snapshot's dump into a scratch
Postgres container on the host, compares table row counts with the
dump's TOC, drops it, and writes a success timestamp metric (LLD-12 B5
step 5, host-level). **The restore drill** (task 6.4) rebuilds a fresh
throwaway host from the off-host backup using only the runbook and the
owner's offline secrets, and must reach a ready stack with matching
counts; its date is recorded and a release is refused when the last
drill is older than 90 days (release checklist). This is operator
backup for the vendor's own host; LLD-12's in-app `atsapbx-ctl` backup
for partner installations stays with `lifecycle-backup-restore`.

## D9. Monitoring and alerting

**App metrics.** A `/metrics` handler (`prometheus/client_golang`, in
TOOLSET §3) on the app's listener, refused unless the request comes from
the internal network (not routed by Traefik either). Series: HTTP and
RPC request counts and durations by procedure and code; failed sign-ins
by reason; `atsapbx_active_calls{tenant_id,direction}`; readiness per
dependency; outbox oldest age; and the quality histograms below. Label
cardinality per HLD-07 §2; no phone numbers, no engine identifiers.

**Call quality (HLD-07 §1–2, aggregate).** Spike 0.4 (OPEN-DECISIONS
R-S1) confirms Asterisk 22 emits AMI `RTCPReceived`/`RTCPSent` for PJSIP
and WebRTC channels with loss, jitter and RTT. The telephony ACL
correlates the channel to the tenant and direction it already knows,
and a pure `domain.EstimateMOS(loss, jitter, rtt, codec)` (the HLD-07
§1.1 E-model) feeds `atsapbx_rtcp_packet_loss_ratio`,
`atsapbx_rtcp_jitter_seconds` and `atsapbx_rtcp_mos_score` histograms.
Fallback if AMI does not carry them for WebRTC: read
`CHANNEL(rtcp,all)` at hang-up through ARI and observe once per call.
No per-participant state, no storage (DT-10).

**Stack (OQ-5).** Prometheus (15 days retention, 2 GB cap), Alertmanager,
node_exporter (with the textfile directory) and blackbox_exporter, on the
internal network of each host. Scrapes: app, node, CrowdSec's metrics
endpoint, Traefik's metrics, blackbox probes (HTTPS `/readyz`, TLS
expiry on 443, 5061 and 5349). Alert rules (`deploy/monitoring/alerts.yml`):

| Alert | Condition | Severity |
|---|---|---|
| AppNotReady | `/readyz` failing 2 min | page |
| EngineDown | Asterisk container unhealthy or app's ARI check failing 2 min | page |
| DiskFilling | root or docker volume > 80 % (warn), > 90 % (page) | warn/page |
| CertExpiring | any probed certificate < 14 days | warn |
| BackupStale | last backup > 26 h | page |
| RestoreVerifyFailed | last weekly verify > 8 days or failed | page |
| HostAuditFailed | daily audit not passing | warn |
| BanSpike | CrowdSec active decisions jump > 50 in 10 min | warn |
| SignInFailures | failed sign-ins > 30/min for 5 min | warn |
| VoiceQualityDegraded | HLD-07 §5 rule | warn |
| OutboxPublisherLagging | HLD-07 §5 rule | page |

Alertmanager sends mail through the SMTP relay (OQ-6) to
`ALERT_EMAIL`, tagged with the environment; a `Watchdog` alert that
always fires is routed to nobody and exists so the external probe can
check Alertmanager is alive. **External probe**
(`.github/workflows/prod-probe.yml`, every 15 min): `/readyz` on both
hosts, the TLS expiry of 443 and 5061, and Alertmanager's Watchdog via
the probe path Traefik exposes only to the probe's bearer token. A
failure fails the workflow and opens (or comments on) a GitHub issue
labelled `ops-alert`; so does a failed staging or production deploy
(`if: failure()` step with `GITHUB_TOKEN` `issues: write`). No new
dependency for this part.

## D10. Release and promotion

| Step | What happens |
|---|---|
| 1 | `release/<version>` is cut from `develop` (COLLABORATION §1). The staging workflow also runs on `release/*`, so staging serves the release candidate; images are tagged by commit SHA |
| 2 | Release checklist (`docs/runbooks/release.md`): staging smoke and security scan green on the release head; upgrade notes and rollback path written (AC-09.6); restore drill ≤ 90 days old; change acceptance done |
| 3 | PR `release/<version>` → `main`, owner merges, tags `v<version>` on `main` |
| 4 | `production-deploy.yml` on tag `v*`: finds the release-branch commit whose tree equals the tag's tree (`git rev-parse <sha>^{tree}`); fails if none or if its images are missing in GHCR. Retags those images `v<version>` with `docker buildx imagetools create` (no rebuild). Runs the security-scan job against staging |
| 5 | The `production` GitHub environment pauses for the owner's approval (required reviewer: owner; deployment branches/tags: `v*` only) |
| 6 | Deploy over SSH as `deploy` on the production host: drain gate, backup, pull, render, up, smoke (`/readyz`, console, schema version), from the host and from outside |
| 7 | Back-merge `main` into `develop` (COLLABORATION §1) |

`hotfix/<name>` follows the same steps from `main`. **Drain gate
(OQ-10):** the deploy script reads the active channel count (`asterisk
-rx "core show channels count"` in the container) and waits up to 15 min
for zero, then aborts with a clear message; outside the configured
window it aborts at once unless the workflow input `force_window` is set
(the approval covers it). Services whose image did not change are not
recreated (`compose up -d` default), so an app-only release does not
restart Asterisk; an app restart still ends calls (LLD-01 §22).

**Secrets and log hygiene (public repository).** GitHub holds only
`PROD_SSH_KEY`, `PROD_HOST`, `PROD_KNOWN_HOSTS` (production environment)
and the staging equivalents; the licence token, engine secrets and SMTP
credential exist only on the host. Workflows never run `set -x`, `env`,
`printenv` or `docker compose config`; remote commands print only
status lines; values derived from secrets are masked with
`::add-mask::`. `scripts/check-workflow-hygiene.sh` (run by CI on every
PR) fails on those patterns in `.github/workflows/` and
`scripts/server/`, and on `pull_request_target`. GHCR packages stay
private. Workflows triggered by pull requests from forks get no secrets
(plain `pull_request`).

## D11. Rollback

`scripts/server/rollback.sh` redeploys the tag recorded in
`/opt/atsapbx/PREVIOUS` (the deploy writes `DEPLOYED` and `PREVIOUS`).
The app migrates on start with golang-migrate, which cannot start
against a schema newer than its own migrations; **spike 0.3** confirms
the error the previous image gives against a newer schema. Rollback
therefore compares the previous image's highest migration with the
database's version: equal → redeploy only; database newer → restore the
pre-deploy dump taken in D10 step 6 (the window bounds what is lost:
data written between deploy and rollback), then redeploy. The runbook
gives both paths; the drill (task 8.4) times the slower one on staging
against the 30-minute target (AC-09.4). Expand/contract and a canary
(HLD-06 §2) are what remove the restore path later.

## D12. Licensing

The owner generates the vendor Ed25519 key pair offline (OQ-8) with the
new `api/cmd/licence-issue keygen`, which writes the private key to a
file the owner moves to offline storage and prints the public key hex.
`productionPublicKeyHex` becomes that key. `licence-issue sign` signs a
token from a claims file (instance, capacity, expiry) with the key file;
it shares `licensing/domain`'s encoding with `cmd/dev-licence` and has
no network access. Release guard: a unit test fails when
`productionPublicKeyHex` is the placeholder, built under a `release`
build tag that the image workflow sets (`go test -tags release
./internal/licensing/...` in the image job), and `make images-push` and
the workflow already pass an empty `DEV_LICENCE_PUBKEY`; the image job
also runs the existing "a released artefact trusts exactly one key"
test against the built flags. Production's token is placed in the host
secrets by the owner; staging's per OQ-8.

## D13. Test tiers for this change

On top of the house tiers (U, I, W, E, C, B, R, A):

| Tier | What it is |
|---|---|
| K | Config and script checks, hermetic, in CI: `shellcheck`; `docker compose config -q` per env; template rendering on a fixture asserting no `devpassword` and no unrendered `${`; Asterisk loading the rendered config in a throwaway container (`asterisk -cx "core show settings"` exits 0, modules loaded); `promtool check rules`; `amtool check-config`; `cscli hubtest run`; the workflow hygiene check |
| S | On the staging host, deployed by the pipeline: a scripted check run over SSH (`audit.sh`, registration and call checks) |
| X | From outside: the security-scan workflow, the external probe, a SIP client registering over TLS from the owner's network |
| P | On the production host, after the owner's approval |

Rig work (E, R) needs the rig lock; staging work (S) needs a **staging
lock** row on the workboard, because a staging check and a deploy can
collide.

## Risks / Trade-offs

- [Asterisk TLS reload drops TLS flows] → spike 0.2; fallback restart in
  the window, renew 30 days early.
- [Let's Encrypt root missing on a phone] → runbook loads ISRG Root X1;
  never verification off.
- [An app restart ends calls on every deploy] → window and drain gate;
  canary later (out of scope).
- [Rollback across a schema change loses data since the deploy] →
  backup right before deploy, window bounds the loss, recorded in the
  release notes.
- [The KEK or backup password is lost] → owner's offline copies, proven
  by the drill.
- [Traefik on staging is shared with the owner's other services] → our
  routers live in their own dynamic file; the security scan covers only
  our ports; a staging Traefik upgrade is the owner's.
- [CrowdSec bans the owner] → owner's address in the CrowdSec allowlist
  file on both hosts (not in the firewall), so the owner can always SSH.
- [5061 open to the internet attracts scanners] → TLS, digest, anonymous
  refusal, hashlimit, CrowdSec asterisk scenarios, alert on ban spikes.
- [TURN relay abused as an open proxy] → time-limited credentials, peer
  deny-list, quotas.
- [GitHub-only external probe has no SLA] → acceptable for a pilot;
  Alertmanager mails from the host as well.

## Migration Plan

1. Merge `staging-deploy`; this change's slice 1 moves staging onto the
   server compose and `conf.prod`: staging's secrets are generated on
   the next deploy (the dev passwords disappear from staging).
2. Slices 2–7 land on staging one gate at a time.
3. Slice 8 creates the production host (OQ-1/2), runs bootstrap, then the
   first release goes through the promotion path; the restore drill and
   the security scan pass before any data is entered (OQ-3).

Rollback of this change itself: `staging-deploy.yml` can still deploy a
previous `develop` SHA; the compose rename is reversible.
