# Design: production readiness

Context: D-108 (staging host and pipeline) and its two production
follow-ups; HLD-05 §4 (edge security), HLD-06 §1–2 and "Browser (WebRTC)
transport, TLS and TURN", HLD-07 §1–2 and §5, HLD-09 §6 (health); LLD-01
§22 (an app restart ends calls today); LLD-12 Part B (backup format and
retention, OD-7); D-54 (licence keys), D-69 (one HTTPS origin), D-73
(single instance), D-84 (TURN), D-101 (roles from the installer), D-105
(GitHub Actions, gitflow), D-106 (recording store, KEK; `pbx-voicemail`
design D13), D-107 (phones).
Read those first. This file records what the change decides on top of
them, and where it departs. Owner questions OQ-1 to OQ-12 are in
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

**One host for both environments (OQ-1, D-109).** The owner decided on
2026-12-28 that production runs on the **same shared Hetzner host as
staging** (65.21.108.94), as a second, separate stack; no new server.
Wherever this design says "host" it means that machine; "both
environments" are two stacks on it. Separate per stack: compose project
name (`atsapbx` for staging, unchanged; `atsapbx-prod` for production),
volumes, host directory (`/opt/atsapbx` for staging, `/opt/atsapbx-prod`
for production, and `/var/lib/atsapbx[-prod]` for bound logs), secrets,
OpenBao instance, deploy user and forced-command key (`deploy` and
`deploy-prod`), hostname (`atsap.uat.mbaapoh.com`,
`atsap.mbaapoh.com`), and published ports (D2). Shared, once per host:
Traefik (the host's existing instance, D2), ufw and DOCKER-USER,
CrowdSec and its bouncer, sshd, unattended upgrades, Docker itself and
the restic repository directory (D8). Every container of both stacks
carries a memory limit; task 9.0 checks free memory and disk before and
after the production stack starts. Trade-off: shared fate (D-109;
Risks below).

## Goals / Non-Goals

**Goals:** the same images and compose on staging and production with
production configuration; no default credential anywhere (AC-08.4); only
documented ingress (AC-08.5); encrypted signalling and media for phones
and browsers; tested backups; alerts a person receives; a release path
with approval and a rollback inside 30 minutes (AC-09.4, AC-09.6).

**Non-Goals:** see the proposal's "Out of scope". In particular no
zero-downtime upgrade: deploys happen in a window and may end calls
(OQ-10).

## D1. One server stack for both environments

`deploy/docker-compose.staging.yml` becomes `deploy/docker-compose.server.yml`,
used by both stacks on the shared host. What differs is data, never
structure:

| Per environment (`<stack dir>/host.env`, not secret, written by bootstrap; `/opt/atsapbx` or `/opt/atsapbx-prod`) | Secret (slice 1: `/opt/atsapbx/secrets/`, `0600`; from slice 2: the environment's OpenBao, D14) |
|---|---|
| `ATSAPBX_ENV` (`staging`/`production`), `COMPOSE_PROJECT_NAME`, `SITE_ADDRESS`, `PUBLIC_IP` (the same for both), published SIP/TLS/TURN ports, `SIP_ALLOW` (5060 allow-list), RTP and TURN ranges, `ALERT_EMAIL`, maintenance window | ARI, AMI, engine-role, Postgres superuser, app roles (static database roles from slice 2), JWT key, media signing key, Google OIDC client secret, TURN shared secret, storage KEK (a Transit key from slice 2, never on the host), backup repository password, SMTP credential, licence token |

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
Internal only: Postgres 5432, NATS 4222, ARI/AMI 8088/5038 (except /ws), app 8080 and /metrics, Prometheus, Alertmanager, exporters, OpenBao 8200 (the `secrets` network only, D14)
```

SIP and RTP never pass an L7 proxy: SDP, Via and Contact carry
addresses, and a proxy would also hide the source address CrowdSec and
the carrier allow-list need. An L4 passthrough is rejected for the same
reason (Asterisk does not read the PROXY protocol). Traefik on production
is configured as on staging (DT-2): the same entrypoints, TLS options
(TLS 1.2+, `sniStrict`), middlewares (D-69 headers, a rate limit on
`/atsapbx.v1.AuthService/`, request-size limit), JSON access log to a
file CrowdSec reads, dashboard and API disabled. Traefik is
the host's existing instance and our routers are a dynamic-config file
it loads. **Production shares that same Traefik** (OQ-1, D-109): its
routers for `atsap.mbaapoh.com` are a second dynamic-config file
(`atsapbx-prod.yml`), its `web`, `app` and Asterisk `/ws` reach Traefik
over `traefik_public`, and its certificate comes from the same resolver.
No second Traefik is started (it could not bind 80/443). A Traefik
upgrade or misconfiguration is therefore a production event; changes to
the host's Traefik happen in production's window. The `web` image becomes a plain file
server (Caddy with `auto_https off`, listening on :8080, unpublished).
The RTP range widens from 10000–10200 to 10000–10999 (500 concurrent
calls, HLD-06 §3.1 launch capacity, at two ports each).

**Port plan on one public IPv4 (OQ-1).** Both stacks publish on the
host's single address, so their SIP, RTP and TURN ports must not
overlap. Production takes the standard ports, because phones and
carriers are configured once; staging, which serves only test clients,
moves to an offset set in its `host.env` when slice 1 lands (task 1.4):

| | Production | Staging |
|---|---|---|
| SIP UDP/TCP (allow-list) | 5060 | 5160 |
| SIP TLS | 5061 | 5161 |
| RTP | 10000–10999 | 20000–20199 |
| TURN UDP/TCP, TLS | 3478, 5349 | 3479, 5350 |
| TURN relay | 49152–49407 | 49408–49535 |
| HTTPS, WSS | 443 via the shared Traefik, by hostname | 443 via the shared Traefik, by hostname |

`deploy/expected-ports.<env>.txt` lists each set; since both share an
address, the external scan of the host expects the union of both lists
plus the host's own documented ports (SSH, 80 and 443). Alternative: an additional
public IPv4 for production (standard ports for both; a cost the owner
has not approved).

## D3. Engine secrets: generated on the host, rendered into `conf.prod`

*Slice 1 as written below; slice 2 (D14) moves every value into
OpenBao: generation and rotation write KV, the deploy's one-shot Agent
feeds `render-engine-conf.sh`, and the rendered set lives on tmpfs. The
templates, the named-variable rendering and the refusal rules stay.*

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

**As built (1.1, 1.2), 2026-12-28.** Departures and details:

- *Files.* `deploy/docker-compose.server.yml`; `scripts/server/`
  `bootstrap.sh --env`, `deploy.sh [--env] <sha>`, `render-engine-conf.sh`;
  K checks `scripts/server/test/{compose,render,engine_load}_test.sh`, run
  by `make ops-check` and a CI job (the engine load test needs an
  `atsap-core` image, so it runs only with `CORE_IMAGE` set).
- *host.env* is printed by `bootstrap.sh --env <e> --print-host-env` (the
  K test's single source): `ATSAPBX_ENV`, `COMPOSE_PROJECT_NAME`
  (`atsapbx`, unchanged, so staging keeps its `atsapbx_*` volumes;
  `atsapbx-prod`), `COMPOSE_PROFILES` (`staging` starts Mailpit),
  `STACK_DIR`, `SITE_ADDRESS`, `TRAEFIK_ROUTER`, `PUBLIC_IP`,
  `VOIP_SUBNET`, `ENGINE_CONF_GID`, the D2 port plan, `SIP_ALLOW`,
  `SMTP_ADDR`/`SMTP_INSECURE`.
- *Ports.* Staging moves to D2's offsets in 1.1 (not 1.4). Only SIP
  udp/tcp and RTP are published now (5061/5161 with 3.2, TURN with 4.3).
  Asterisk binds SIP on the published number (no port mapping); the app's
  `SIP_PUBLIC_PORT` follows. NAT lines and `rtp.conf` (range, strictrtp,
  icesupport) are already in the templates; 1.4 keeps its checks.
- *Internal subnet pinned* per stack (`10.201.1.0/24`, `10.201.2.0/24`),
  because AMI's `permit` needs a CIDR. `deploy.sh` recreates the stack once
  (`down` without `-v`) when the D-108 network has another subnet.
  `ATSAPBX_TRUSTED_PROXIES` = that subnet plus `172.16.0.0/12` (Traefik).
- *How the rendered set reaches Asterisk:* nine single-file read-only bind
  mounts over `/etc/asterisk/<name>.conf`, not a directory over
  `/etc/asterisk`. A directory would hide `sorcery`, `extconfig`,
  `extensions`, `cel` and the samples. A re-render writes in place (same
  inode). Files are `0640`, owned by the deploy user; the container reads
  them through `group_add: ENGINE_CONF_GID`.
- *Secrets* (`ari_password`, `ami_password`, `engine_db_password`,
  `postgres_password`; 32 random bytes, URL-safe) are created by
  `deploy.sh`, which runs as the deploy user. So `secrets/` (`0700`) and
  its files (`0600`) belong to that user, not root (coverage's
  "root/deploy"). They are never read from an env file. Rendering is awk
  over a named list, so the host needs no `envsubst`. Non-secret values are
  format-checked.
- *Sequencing.* Until 1.3 sets the role passwords and the app's `.env`,
  the rendered credentials match neither Postgres nor the app, so 1.1–1.3
  reach `develop` together. CDR/CEL still connect as the Postgres
  superuser (`POSTGRES_USER`) with `postgres_password`, so 1.3 must also
  `ALTER` the superuser.
- *Gate.* CI's command strings are unchanged, and the installed D-108 gate
  keeps working: `deploy.sh` takes the environment from `host.env` when
  `--env` is absent. The bootstrap installs a gate per environment
  (`atsapbx-deploy-gate`, `atsapbx-prod-deploy-gate` for `deploy-prod`,
  whose `DEPLOY_PUBKEY` is required). It adds `--env` and keeps `host.env`,
  `secrets/` and `engine-conf/` out of the unpacked bundle.
- *Firewall.* One chain per stack (`ATSAPBX-SIP` kept for staging,
  `ATSAPBX-PROD-SIP`). A re-run first drops every jump to the stack's own
  chain. While the running stack still publishes its old ports, they stay
  filtered until a re-run after the next deploy. The production bootstrap
  refuses while another chain still filters its ports.
- *Not done here:* `deploy/docker-compose.prod.yml` and `make deploy`
  remain (D1 replaces them; no task removes them). `deploy.sh`'s image
  cleanup does not know the other stack's rollback tag. The pre-existing
  `SIP_WEBRTC_TRANSPORT` default (`transport-wss`) names no transport on
  staging (the WS transport is `transport-ws`).

**As built (1.3), 2026-12-28.** Departures and details:

- *Two more secrets.* `render-engine-conf.sh` also generates
  `app_db_password` (`atsapbx_app`) and `worker_db_password`
  (`atsap_outbox_worker`, the other role 02-atsapbx.sql creates with the
  development password). No template uses them.
- *The privileged stage* is `scripts/server/set-db-roles.sh`. `deploy.sh`
  starts Postgres alone (`up -d --wait postgres`), runs the stage, then
  starts the rest. It covers four roles: `asterisk_engine`, `atsapbx_app`,
  `atsap_outbox_worker` and the superuser (`POSTGRES_USER`, which CDR/CEL
  use). `ALTER ROLE` goes in over the container's local socket, which the
  image trusts, so changing the superuser's password cannot lock the stage
  out. A role is changed only if its secret does not already log in over
  the container's own network address (pg_hba's scram line; loopback is
  trusted, so a login there proves nothing). Re-runs therefore leave the
  hashes alone. Afterwards each role must accept its secret and refuse
  `devpassword123`; if not, the deploy stops before the app restarts. The
  stage waits for Postgres to accept TCP, because the image's init
  scripts run on a temporary socket-only server that passes `pg_isready`
  before the roles exist. Passwords go in on stdin, and the session sets
  `log_min_error_statement = panic`, so they never appear on a command
  line or in the server log.
- *`.env`* is rewritten by `scripts/server/render-app-env.sh`, which
  replaces only `ARI_USERNAME`/`ARI_PASSWORD`, `AMI_USERNAME`/`AMI_PASSWORD`,
  `DATABASE_URL`, `DATABASE_WORKER_URL` and `POSTGRES_PASSWORD`; every
  other line, the JWT key and the licence token included, stays as it is.
  The file is replaced atomically with mode `0600`, and a re-run leaves it
  byte-identical. It refuses, leaving `.env` untouched, if `devpassword`
  would remain. `POSTGRES_PASSWORD` stays in `.env` because compose
  interpolates it for the postgres service, so the app container still
  receives it through `env_file`, as before 1.3.
- *No dev password on the host.* After the `.env` is written, `deploy.sh`
  deletes the bundled `env.example`. It also rewrites the bundled
  `postgres/init` to `PASSWORD NULL`, so a first start never has a
  dev-password window, and the dev compose's copy in git is unchanged.
  Then it refuses to continue if `devpassword` is in any non-`*.sh` file
  in the stack directory. The scripts themselves name the string, because
  they refuse it. The `atsap-core` image still bakes `core/conf/` (with dev
  values) under the bind mounts, so 1.7's `audit.sh` must scope "on the
  host" to files outside Docker's image store, or 1.7 must stop baking
  those files.
- *Existing staging host (first deploy after 1.3):* `render-engine-conf.sh`
  generates the six secrets. `.env`'s dev credentials are replaced in
  place. Postgres is recreated because its environment changed; the volume
  and its data are kept. The stage then `ALTER`s all four roles, and the
  app and Asterisk are recreated with the new credentials, so new
  connections fail for a few seconds in between. No host step is needed
  beyond 1.1's (`bootstrap.sh --env staging`, for `host.env`). The CI
  bundle adds the two scripts; the gate's command strings are unchanged.
- *Tests.* `scripts/server/test/app_env_test.sh` (hermetic) and
  `db_roles_test.sh` (throwaway `postgres:16-alpine` containers from the
  real init scripts, no published port) cover: a legacy volume migrated
  in place with data kept; a re-run leaving the hashes untouched; rotation;
  a first start racing init; missing roles; a malformed secret; no secret
  in the server log. Both run in `make ops-check`; the Docker one is
  skipped when there is no Docker.

**As built (1.4, 1.5), 2026-12-28.** Departures and details:

- *RTP ranges per environment.* Task 1.4's line names 10000–10999. That
  is production's range; staging keeps D2's 20000–20199 (moved in 1.1).
  Both come from `host.env`. The compose file publishes the range one to
  one, `rtp.conf` uses it, and the bootstrap's DOCKER-USER rules filter
  it. One set of numbers, checked per environment by `compose_test.sh`
  (`--print-firewall` prints the rules without root).
- *NAT.* The host's public IPv4 is on its own interface, and Asterisk is
  on a Docker bridge network behind the one-to-one published ports.
  `transport-udp` and `transport-tcp` carry `external_signaling_address`
  and `external_media_address` = `PUBLIC_IP` (host.env, already there
  since 1.1). They also carry `local_net` for the three RFC 1918 ranges.
  These cover the stack network (`VOIP_SUBNET`, inside 10/8) and Docker's
  172.16/12 pools, so no per-stack line is needed. `transport-ws` has no
  NAT lines: browser signalling arrives through Traefik by hostname.
  `rtp.conf`: `strictrtp = yes`, `icesupport = yes`.
- *Corrected: endpoint-side NAT is not projected.* D3's "NAT" paragraph
  says `rtp_symmetric`, `force_rport` and `rewrite_contact` "are already
  projected per endpoint". They are not: the projector
  (`pbx/acl/asterisk/projector.go`) writes none of them. Only
  `force_rport` defaults to on. For a desk phone behind its own NAT,
  Asterisk therefore sends INVITEs to the private Contact and RTP to the
  private SDP address (one-way audio or no audio), unless the phone
  rewrites its own addresses (STUN). This is a pbx-core projection change
  (both device types: `rtp_symmetric = yes`, `rewrite_contact = yes`,
  `force_rport = yes`) with its own tests. It is not in 1.4's files and
  must land before 1.4's S check at the gate, or that check will fail
  for a NATed client.
- *ICE for WebRTC.* Asterisk's host candidate is the container address.
  A browser reaches the engine through peer-reflexive candidates learnt
  from Asterisk's own connectivity checks, which leave through the
  one-to-one published range. A public candidate (`stunaddr`, or TURN
  through the stack's coturn) belongs with slice 4 (4.3). This is
  verified only at the gate.
- *Security log.* `modules.conf` is now a template too: the image's
  sample load list plus `require = res_security_log.so`, so the engine
  refuses to start without the module instead of running with brute-force
  detection silently off. `logger.conf` keeps `security => security`
  (date format `%F %T`).
- *Host path.* `/var/log/asterisk` is the host directory
  `ASTERISK_LOG_DIR` = `/var/log/atsapbx/<env>/asterisk` (new in host.env;
  D3 said `/var/lib/atsapbx/asterisk-logs`). The bootstrap creates it as
  `2770 root:<deploy user>`. The container (uid 999) writes through its
  `group_add` (`ENGINE_CONF_GID`), and setgid keeps files in that group
  (`0644`). `deploy.sh` refuses, before anything restarts, when the
  directory is missing or not writable. The named volume `asterisk-logs`
  is gone; staging's old `atsapbx_asterisk-logs` volume is left in place.
- *Logrotate.* The bootstrap writes `/etc/logrotate.d/atsapbx-<env>-asterisk`:
  `messages` and `security`, daily, `rotate 14`, `maxage 14`, compressed,
  `copytruncate` (Asterisk keeps the files open in append mode, and
  CrowdSec follows a truncated file), and `su root <deploy user>` (the
  directory is group-writable). It also installs `logrotate`.
- *CrowdSec.* The bootstrap installs the `crowdsecurity/asterisk`
  collection (parser `asterisk-logs`; scenarios `asterisk_bf`, 6 failures
  in 10 s, and `asterisk_user_enum`, 6 distinct users) and writes
  `/etc/crowdsec/acquis.d/atsapbx-<env>-asterisk.yaml` (that file, `type:
  asterisk`). The parser counts `InvalidAccountID`,
  `ChallengeResponseFailed` and `InvalidPassword`. Docker's DNAT keeps
  the client's source address, so `RemoteAddress` is the attacker's.
- *Tests (K).* `render_test.sh`: per-environment NAT, `local_net`, RTP
  range, `strictrtp`, `icesupport`, and `modules.conf`.
  `compose_test.sh`: the RTP range matches the firewall rules, and the
  log bind mount. New `security_log_test.sh` (hermetic, in
  `make ops-check`) covers the acquisition and logrotate files per
  environment, the collection in the bootstrap, the templates, and
  `fixtures/asterisk-security.txt`. That fixture holds failed-REGISTER
  lines in the format captured from atsap-core 22.11.0 on the rendered
  set. It is checked against the hub parser's grok, as an ERE, for the
  source address and the per-source counts (`.23` brute force, `.77`
  enumeration, `.50` one typo). `engine_load_test.sh` (`CORE_IMAGE`)
  checks that the NAT values and `strictrtp`/`icesupport` are applied,
  that `res_security_log` is running, and that an unknown-user REGISTER
  gets a 401 and writes an `InvalidAccountID` line, in the parser's
  format, to a `2770` host directory as `0644` in that group. A
  `cscli hubtest` replay is not in the default tiers, because it would
  add a CrowdSec image and a hub download to `make ops-check`.
- *S at the gate.* 1.4: from an allow-listed address (`SIP_ALLOW`; RTP
  is filtered to it too), baresip registers and calls; `sngrep -d any
  port <SIP_PORT>` on the host shows `PUBLIC_IP` in Contact and in the SDP
  `c=` line, and audio flows both ways (needs the endpoint NAT fix
  above). 1.5: run `cscli simulation enable crowdsecurity/asterisk_bf`
  first. The bouncer bans on INPUT too, so a live ban of the owner's
  address also cuts their SSH. Then send 6+ wrong-password REGISTERs
  within 10 s. `tail` of `ASTERISK_LOG_DIR/security` shows
  `ChallengeResponseFailed` with the owner's public address, and `cscli
  alerts list` shows the (simulated) `asterisk_bf` alert. Finally run
  `cscli simulation disable crowdsecurity/asterisk_bf`. For a live ban,
  run it from the Hetzner console and follow with `cscli decisions delete
  --ip <addr>`.
- *Host step (once per environment, before the first deploy that
  carries 1.5).* Re-run `bootstrap.sh --env <env>` (log directory,
  `ASTERISK_LOG_DIR` in host.env, logrotate, the collection and
  acquisition, a CrowdSec restart). Without it, `deploy.sh` refuses.
- *Not done here.* Production publishes 1000 UDP ports. With Docker's
  userland proxy on, that is 1000 `docker-proxy` processes. Check this at
  production's bootstrap: turning the proxy off restarts Docker, which
  the shared host's other services feel, so it needs the owner. LLD-01 has
  no NAT notes (D3 is the reference).

**As built (1.4b), 2026-12-28.** Departures and details:

- *Projected.* `pbx/acl/asterisk/projector.go` writes `rtp_symmetric =
  yes`, `rewrite_contact = yes`, `force_rport = yes` and `direct_media =
  no` on every extension endpoint, desk phone and WebRTC alike
  (`natSettings()`). `webrtc = yes` implies none of the first three, so
  the browser needs them as well. `direct_media = no` was already written
  as a literal; it is now drift-checked too. `endpointDrift` reports all
  four by name. Trunks and `carrier-ingress` are unchanged; they keep
  Asterisk's defaults.
- *Migration 0040 (`0040_endpoint_nat`).* `ps_endpoints` had no
  `rtp_symmetric`, `rewrite_contact` or `force_rport` column (0004 created
  the subset then written). 0040 adds them as nullable `VARCHAR(5)`. It
  needs no grant change, because `asterisk_engine`'s table-wide SELECT
  (0004) covers the new columns. It does not backfill: NULL means the engine
  defaults.
- *Existing extensions.* After the deploy that carries 0040, rows that
  were projected earlier show drift on these columns. As with the media
  timeout and DTMF changes, `atsap-api pbx reconcile --fix` re-projects
  them. Until it runs, those phones keep the old behaviour. An extension
  saved in the console is re-projected at once. *Found, not fixed
  here:* `cmd/atsap-api/pbx.go` builds the reconcile command's projector
  without `Domain` (the server uses `SIP_PUBLIC_HOST`, or `localhost`). So
  `pbx reconcile` reports `from_domain` drift on every extension, and
  `--fix` clears `from_domain`. Fix that before running `--fix` on UAT.
- *Dev rig.* `core/conf/pjsip.conf` has static dev endpoints 1000/1001 with
  `direct_media = no` and no NAT options. That does not contradict this:
  they are file endpoints on the dev rig's own network, not projected rows.

**As built (1.6), 2026-12-28.** Departures and details:

- *Files.* `scripts/server/rotate-engine-secrets.sh --env <e> [--dry-run]`,
  in the deploy bundle (the staging workflow copies it) next to `deploy.sh`.
  The runbook is `docs/runbooks/rotate-secrets.md`, linked from HANDOFF §7.
  It runs on the host as the stack's deploy user (`sudo -u deploy` or
  `deploy-prod`), because those users' SSH keys only run the deploy gate.
  It refuses root, a `--env` that differs from `host.env`, and a
  `secrets/` that user does not own.
- *Scope.* Rotates five values: `ari_password`, `ami_password`,
  `engine_db_password`, `app_db_password` and `worker_db_password`. *Not
  rotated:* `postgres_password` (the superuser, which CDR/CEL use). Compose
  interpolates it into the postgres service, so changing it recreates the
  database container. It is left to slice 2 (D14).
- *Order.* (1) New values, with the old ones kept for the refusal checks,
  are written to `secrets/.rotation/` through a scratch directory renamed
  whole. (2) `set-db-roles.sh` runs on an overlay set: the new role values
  plus the current superuser value. That is the deploy's own mechanism, so
  no second `ALTER ROLE` path exists. (3) Each secret file is replaced by a
  rename in the same directory. (4) `render-engine-conf.sh` rewrites in
  place, as the bind mounts need. `render-app-env.sh` replaces atomically,
  0600. (5) Asterisk runs `module reload res_pgsql.so`, `manager reload` and
  `module reload res_ari.so`. No `pjsip reload`: `pjsip.conf` carries no
  rotated value. If ARI or AMI still refuses the new value, the engine is
  restarted once. (6) ARI, AMI and the three roles must accept the new
  values and refuse the old ones. (7) The app is recreated (`up -d
  --no-deps --pull never --force-recreate --wait app`) on the tag it runs
  now, read from the running container, and `/readyz` must answer. (8)
  `.rotation/` is shredded.
- *Idempotence.* Rotating means new values on every completed run. An
  interrupted run leaves `.rotation/` behind, and the next run finishes it
  with the same values. Every step converges: `set-db-roles.sh` alters
  only a role that does not already log in.
- *ARI/AMI checks* use busybox `nc` in the postgres container. That
  container is on the stack network, which `manager.conf` permits, and
  ARI/AMI are not published. The `atsap-core` image has no `curl`. The
  credential goes in on stdin and stays in shell builtins, so it is on no
  command line.
- *Stack lock (new in `deploy.sh`).* Both scripts take `flock` on
  `<stack>/.stack.lock`. Without it, a deploy between a rotation's `ALTER
  ROLE` and its re-render would set the roles back. A rotation refuses at
  once, and a deploy waits up to 15 minutes. A deploy that finds a pending
  rotation warns and deploys on the current files, which stay consistent.
- *Tests (K).* `scripts/server/test/rotate_test.sh` runs in `make
  ops-check` when Docker is there. It uses both environments' stack
  layouts, from the bundle's files and the bootstrap's `host.env`. It runs
  against a throwaway `postgres:16-alpine` built from the real init scripts
  and a busybox stand-in engine that serves ARI/AMI from the files it last
  "loaded". A `docker` shim answers the compose-label lookups and the app
  restart. It records every argument list, and the test asserts that no
  value appears in any of them or in the output. The test covers: old
  values refused and new accepted, for the roles, ARI and AMI; files 0600
  and `.env`'s other lines kept; a re-run rotating again; a dry run
  changing nothing; an interrupted run resuming with its values; a reload
  that does not take, followed by an engine restart; a wrong `--env`; a
  held lock. `engine_load_test.sh` (`CORE_IMAGE`) adds the real engine: a
  re-render in place plus `manager reload` / `module reload res_ari.so`
  makes ARI and AMI take the new values and refuse the old ones, through
  the same `nc` login.
- *S at the gate.* These are the runbook's "S tier" commands. Keep the old
  `ari_password` in a root-only file, rotate, then check: ARI answers `401`
  to the old value and `200` to the new one, from the postgres container,
  and `https://atsap.uat.mbaapoh.com/readyz` answers. Needs the staging
  lock row.
- *Not done here.* There is no production workflow yet, so production gets
  the script with its first bundle (D10).

**As built (1.7, review follow-ups), 2026-12-28.** Departures and details:

- *host.env moved* to `/etc/atsapbx/<env>/host.env` (root:root `0644`,
  directories root `0755`). Before, it was root-owned but sat in the
  deploy-owned stack directory, so the deploy user could replace it.
  `bootstrap.sh` writes it there and removes the old copy in the stack
  directory. `bootstrap.sh --print-host-env-path` prints the path.
  `deploy.sh` reads `/etc/atsapbx/<--env>/host.env`, or, without `--env`,
  the file whose `STACK_DIR` is its own directory. `rotate-engine-secrets.sh`
  reads `/etc/atsapbx/<--env>/host.env`. Until the bootstrap is re-run, both
  fall back to the stack directory's copy with a WARNING, so CI deploys keep
  working. `ATSAPBX_ETC_DIR` overrides `/etc/atsapbx` for the K tests.
  *Host step:* re-run `bootstrap.sh --env staging` as root **only after
  the first deploy carrying this layout** (it deletes the stack directory's
  copy, which the previously deployed `deploy.sh` and
  `rotate-engine-secrets.sh` still read). After that, rolling back by
  redeploying an older SHA needs `host.env` back in the stack directory
  first: `install -m 0644 /etc/atsapbx/<env>/host.env <stack dir>/`
  (as root); the runbook says so.
- *app.env.* `render-app-env.sh` also writes `app.env` (0600, atomic,
  idempotent): `.env` without its `POSTGRES_` lines. It is the app
  service's only `env_file`. So the superuser password reaches the postgres
  service only, through compose's interpolation from `.env`. This corrects
  1.3's note that the app still receives it.
- *Step order K test.* `scripts/server/test/deploy_test.sh` (in `make
  ops-check`) stubs `docker` and `curl`. It runs the real render scripts
  and a stand-in `set-db-roles.sh`, and asserts this order: render
  (secrets, engine conf, `.env`/`app.env`), pull, postgres alone,
  `set-db-roles`, full `up`, reconcile, smoke. Nothing but postgres starts
  before the role stage. Rendering comes first because the stage needs the
  secrets the render creates.
- *CDR/CEL* templates set `encoding = UTF8`. Without it Asterisk warned
  "Encoding not specified. Assuming LATIN9" (`engine_load_test`:
  `pgsql_encoding_specified`).
- *set-db-roles.sh* also sets `log_statement = 'none'` for its session.
  The K tests' Postgres now runs with `log_statement=all`, which leaked
  the secret before this fix.

## D4. The TLS certificate for SIP and TURN

Traefik obtains the Let's Encrypt certificate for `SITE_ADDRESS` (it
already does for HTTPS). A host systemd timer (`atsapbx-cert-sync`, every
6 hours) extracts that name's certificate and key from Traefik's ACME
store with `jq` into the stack directory's `tls/` (`/opt/atsapbx/tls/`
or `/opt/atsapbx-prod/tls/`, one timer per environment; `0640`, group readable by the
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
script) is idempotent. On the shared host (OQ-1) the host-level parts
below are installed once and left unchanged by a second run;
`--env production` adds only production's directory, `deploy-prod` user
and forced-command key, `host.env`, firewall rules for production's
ports (D2 port plan), its timers and its restic repository. It owns:

- packages: Docker CE, ufw, unattended-upgrades (security origin only,
  `Automatic-Reboot "false"`; `needrestart` lists pending restarts in the
  daily audit mail), CrowdSec and its iptables bouncer, `jq`,
  `restic` (OQ-4), `prometheus-node-exporter` only if OQ-5 chooses host
  packages (otherwise containers);
- users: `deploy` and `deploy-prod` (docker group, each with its own
  forced-command key into its own stack directory, no sudo; the docker
  group is root-equivalent, so the forced command is the boundary);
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
(`docker ps` format), secrets `0600` and owned by root/deploy (from
slice 2: OpenBao unsealed, the init root token revoked, both audit
devices enabled, no plain secret file on disk outside `openbao-data`
except Alertmanager's send credential), no
`devpassword` in the rendered engine config or `.env`, certificate valid
for > 14 days. It runs daily (result as a metric, D9) and in every
slice gate for both environments.

**External scan** (`.github/workflows/security-scan.yml`): weekly, on
`workflow_run` after a staging deploy, and as a required job of
production promotion. From a GitHub runner (outside the host): `nmap`
TCP full range and UDP for the documented ports plus the top 100 (OQ-7);
`sslscan` on 443, 5061 and 5349 (fail on TLS < 1.2, a weak or anonymous
cipher, or a certificate that expires within 14 days); SIPp probes
(OPTIONS, REGISTER without credentials, INVITE to a number) on 5061 that
must get 401/403 or no dialog, and on 5060 that must get no answer
(filtered for a non-allow-listed source). The expected port list lives
in `deploy/expected-ports.<env>.txt` per environment (D2 port plan);
any difference fails.

## D8. Backups

`scripts/server/backup.sh`, run by a systemd timer at 02:30 (host time
zone) and by the deploy script before every production deploy:

1. `pg_dump -Fc` of `atsapbx` and the CDR/CEL database from inside the
   Postgres container (no client tools on the host or in the API image).
2. An OpenBao Raft snapshot (`bao operator raft snapshot save` with the
   `backup` AppRole, D14): KV, the database engine's state and the
   Transit KEK, still encrypted by OpenBao's barrier; plus `host.env`,
   the internal CA and OpenBao's audit log. (Until slice 2 lands: a
   tarball of `/opt/atsapbx/secrets` and `.env`.) **No unseal share is
   ever in a backup:** a snapshot is useless without 2 of the owner's 3
   shares, so a stolen backup with its repository password still yields
   no secret and no recording.
3. The recording store's local volume when it exists (`pbx-voicemail`'s
   `local` adapter; objects are already envelope-encrypted, D-106). The
   data keys in the database dump are wrapped by the Transit KEK, which
   comes back with the snapshot; for 35 days after the local-to-Transit
   migration (D14.6) the owner also keeps the retired local KEK offline
   for older snapshots.
4. `restic backup` to the environment's repository (OQ-4, D-109):
   `/var/backups/atsapbx/<env>` on this host, root-only (`0700`),
   outside both stack directories and every Docker volume, encrypted by
   restic. **Same-host risk, accepted by the owner:** it does not
   survive the loss of the host, its disk or the Hetzner account; it
   covers data mistakes, bad deploys and failed upgrades. An off-host
   target is a change of `RESTIC_REPOSITORY` (e.g. an SFTP Storage
   Box) and is recommended before customer data. Then `restic
   forget --keep-daily 7 --keep-weekly 4 --prune` (LLD-12 OD-7, ≤ 35
   days, which also bounds deleted-recording residue, AC-07.3), then
   `restic check --read-data-subset=5%` weekly.
5. Writes `atsapbx_backup_last_success_timestamp_seconds` to the
   node_exporter textfile directory.

The repository password is in KV (`backup/`); the owner holds an
offline copy, which a restore needs first because OpenBao is restored
from the backup (the restore drill proves the offline copy works). A
restore runs in this order: OpenBao from the snapshot, unsealed with
the owner's shares, `secret_id`s reissued; then the databases; then the
stack, which reads its secrets from the restored OpenBao. Weekly,
`restore-verify.sh` restores the latest snapshot's dump into a scratch
Postgres container on the host, compares table row counts with the
dump's TOC, drops it, and writes a success timestamp metric (LLD-12 B5
step 5, host-level). **The restore drill** (task 7.4) rebuilds a fresh
throwaway host from the backup (read from this host's repository over
SFTP with a temporary, read-only key) using only the runbook, the
owner's offline repository password and unseal shares, and must reach a
ready stack with matching counts and a stored voicemail that plays; its date is recorded and a release is refused when the last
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
internal network of each stack, each container with a memory limit
(OQ-5); node_exporter runs in each stack, so neither depends on the
other (host metrics are the same in both). Scrapes: app, node, CrowdSec's metrics
endpoint, Traefik's metrics, OpenBao's `/v1/sys/metrics` on its
internal listener (D14), blackbox probes (HTTPS `/readyz`, TLS expiry
on 443, 5061, 5349 and OpenBao's internal 8200). Alert rules (`deploy/monitoring/alerts.yml`):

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
| OpenBaoSealed | `vault_core_unsealed` (OpenBao keeps the `vault_` prefix) = 0 for 1 min | page |
| OpenBaoDown | OpenBao scrape failing 2 min | page |
| OpenBaoAuditFailing | audit log request failures > 0 in 5 min | page |
| SecretRotationFailed | a static role's password older than 1.5 × its rotation period, or a failed `secret_id` renewal timer | warn |
| BaoSnapshotStale | last Raft snapshot in a backup > 26 h | page |

Alertmanager sends mail through the SMTP relay (OQ-6) to
`ALERT_EMAIL`, tagged with the environment; a `Watchdog` alert that
always fires is routed to nobody and exists so the external probe can
check Alertmanager is alive. **External probe**
(`.github/workflows/prod-probe.yml`, every 15 min): `/readyz` of both
environments, the TLS expiry of 443 and 5061, and Alertmanager's Watchdog via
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
| 6 | Deploy over SSH as `deploy-prod` into the production stack on the shared host: drain gate, backup, pull, render, up, smoke (`/readyz`, console, schema version), from the host and from outside |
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
and the staging equivalents; the licence token, engine secrets, SMTP
credential and every OpenBao credential exist only in the host's
OpenBao (D14); `secret_id`s are minted on the host, never by a
workflow. Workflows never run `set -x`, `env`,
`printenv` or `docker compose config`, and never read a value with
`bao read`/`bao kv get` into a variable or echo a token; remote commands print only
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
gives both paths; the drill (task 9.4) times the slower one on staging
against the 30-minute target (AC-09.4). Expand/contract and a canary
(HLD-06 §2) are what remove the restore path later.

**SPIKE-PR2 result (2026-12-28, scratch `atsapbx_test_claude`).** Current
develop's binary migrated the database to 36. The previous develop binary
(e769961, highest migration 35) then started against it: it opened the pool,
ran `MigrateUp` and exited with code 1 before NATS, ARI or HTTP, logging
`failed to run migrations: migrate up: no migration found for version 36:
read down for version 36 .: file does not exist`. `schema_migrations` stayed
`36|false`: it did not migrate down and left no dirty flag. The rule holds
unchanged: a newer database makes the old image exit non-zero with that
error, so rollback must compare versions and restore the dump. The error
text is a golang-migrate message, not a stable contract; the script must
decide from the version comparison, not by matching it.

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
| K | Config and script checks, hermetic, in CI: `shellcheck`; `docker compose config -q` per env; template rendering on a fixture asserting no `devpassword` and no unrendered `${`; Asterisk loading the rendered config in a throwaway container (`asterisk -cx "core show settings"` exits 0, modules loaded); `promtool check rules`; `amtool check-config`; `cscli hubtest run`; the workflow hygiene check; the OpenBao policy harness and Agent template rendering against a dev-mode OpenBao container (D14.3) |
| S | On the staging host, deployed by the pipeline: a scripted check run over SSH (`audit.sh`, registration and call checks) |
| X | From outside: the security-scan workflow, the external probe, a SIP client registering over TLS from the owner's network |
| P | On the production stack (shared host), after the owner's approval |

Rig work (E, R) needs the rig lock; staging work (S) needs a **staging
lock** row on the workboard, because a staging check and a deploy can
collide.

## D14. Secrets management with OpenBao (slice 2)

Owner decision 2026-12-28: OpenBao (the MPL-2.0 fork of HashiCorp
Vault) manages secrets in **both** environments, one OpenBao per stack
on the shared host; staging mirrors production.
The server image (and the official Go client, should a task need it)
was approved the same day (OQ-11). It supersedes D3's "generated into
files on the host": slice 1 still lands first, as the stepping stone,
and slice 2 moves its values into OpenBao unchanged before rotating
anything.

### D14.1 Topology

```text
                 ┌──────── one stack (staging or production) on the shared host ──────┐
 Owner (SSH) ──▶ │ bao-init / unseal / generate-root (owner's 2 of 3 shares)          │
                 │                                                                     │
                 │  network "secrets" (internal, not published, no egress needed)      │
                 │  ┌──────────────┐  TLS 8200  ┌──────────────────────────────────┐   │
                 │  │ openbao      │◀───────────│ openbao-agent (app sidecar)      │   │
                 │  │ Raft: vol    │            │  AppRole "app" → templates to    │   │
                 │  │ openbao-data │            │  tmpfs app-secrets (0400)        │   │
                 │  │ audit: file  │            │  API proxy on a Unix socket      │   │
                 │  │ + stdout     │            └───────────────┬──────────────────┘   │
                 │  │ engines: KV, │                            │ files + socket        │
                 │  │ database,    │                    ┌───────▼───────┐               │
                 │  │ Transit(KEK) │                    │ app (*_FILE,   │──▶ Postgres  │
                 │  └──────┬───────┘                    │ Transit calls) │  (static     │
                 │         │ ALTER ROLE … PASSWORD      └────────────────┘   roles)     │
                 │         └──────────────▶ Postgres (atsap_bao_rotator)                │
                 │  deploy.sh ─ issuer token ─▶ wrapped secret_id ─▶ one-shot Agent     │
                 │     (deploy/rotate/backup)  ─▶ engine-conf, coturn conf (tmpfs)     │
                 │  Prometheus ──▶ /v1/sys/metrics (internal listener)                 │
                 └─────────────────────────────────────────────────────────────────────┘
```

- **One server per environment**, a container in the server compose,
  image pinned by digest. Integrated **Raft** storage on the dedicated
  `openbao-data` volume (single node; Raft is the supported storage and
  gives `raft snapshot` for backups). `disable_mlock = true` with host
  swap off, as recommended for Raft.
- **Not exposed.** Only the `secrets` Docker network reaches 8200; it is
  never published, Traefik has no router for it, and the external scan
  (D7) and `audit.sh` check that. Members of `secrets`: the server, the
  app's Agent, the deploy's one-shot Agent, Prometheus. The app itself
  is not on `secrets`: it talks to its Agent through a Unix socket.
- **TLS on the listener** with a certificate for `openbao.internal`
  issued by an internal CA that `bootstrap.sh` creates (`openssl`, CA
  key `0600` on the host, in the backup); renewed by the bootstrap
  before 30 days; its expiry is probed (D9 `CertExpiring`). OpenBao's
  own PKI engine is not used for its own listener (it would need itself
  to start).
- **Audit:** a file audit device on `openbao-audit`
  (`/var/lib/atsapbx/openbao-audit`, logrotate 90 days with `SIGHUP`,
  in the nightly backup, kept with the other host logs and shipped
  off-host when log shipping arrives) and a second device to stdout
  (Docker's JSON log), because OpenBao refuses every request when no
  audit device can write; values are HMAC'd (the default), never in
  clear.

### D14.2 Unseal (OQ-12)

| Option | After a restart | Fits a single Hetzner host? |
|---|---|---|
| **Shamir, 3 shares, threshold 2, held by the owner (recommended)** | Sealed until the owner enters 2 shares over SSH (`bao operator unseal`) | Yes. No other provider; nothing on the host can unseal it |
| Auto-unseal via Transit on another OpenBao | Unseals itself if the other server is up | Needs a second always-on server outside this host (cost, a new root of trust); using staging's for production couples the environments |
| Auto-unseal via a cloud KMS (AWS, GCP, Azure) | Unseals itself | Hetzner has no KMS: a new provider and account, and the KMS credential sits on the host, so a host compromise can unseal anyway |
| Static key seal (key file on the host) | Unseals itself | The key lies next to the data: protects nothing on a stolen disk or snapshot |

**Recommendation: Shamir.** The shares live apart: the owner's password
manager, an offline copy (paper or encrypted USB) in a separate place,
and a third custodian or safe the owner chooses; no share is ever on a
server, in a backup or in GitHub. **Trade-off:** after any unplanned
restart (host reboot, Hetzner maintenance, OOM of the container)
OpenBao stays sealed, the app cannot (re)start, and service resumes only
when the owner unseals (D14.8). Planned reboots happen in the window
with the owner present. If the owner later wants unattended recovery,
Transit auto-unseal from a small second server in another location is
the upgrade path (a migration with `-migrate`, not a rebuild).

**Init and root token.** `bao-init.sh` is an owner step over SSH:
`operator init -key-shares=3 -key-threshold=2`, printed only to the
owner's terminal. The root token runs `bao-configure.sh` once and is
revoked at its end. Later configuration changes use `operator
generate-root` with the shares (a ceremony in the runbook) and revoke
the new root token when done. No root token is in use after init.

### D14.3 Auth and policies

- **AppRole for every machine consumer**: `app` (the app's Agent),
  `deploy` (the deploy's one-shot Agent: read the engine, coturn and
  alerting values), `rotate` (write the rotatable KV values; used only by
  `rotate-engine-secrets.sh`), `backup` (`sys/storage/raft/snapshot`
  read and the backup repository password), `coturn`, `alerting`. Each
  role: `secret_id_bound_cidrs` and `token_bound_cidrs` = the `secrets`
  network, token TTL 1 h renewable to 24 h.
- **`secret_id` delivery.** GitHub never holds an OpenBao credential
  (the deploy job reaches the host by SSH only, D10). On the host, an
  **issuer** periodic token (policy: create `secret_id`s for those
  roles, **response-wrapped**, wrap TTL 120 s; nothing else) in
  `/opt/atsapbx/openbao/issuer.token` (`0600`, renewed daily by a timer)
  mints a wrapped `secret_id` per run: the deploy's is one-use with a
  15-minute TTL; the app Agent's has a 7-day TTL (so the Agent can log
  in again after its own restart) and is replaced on every deploy and by
  a daily timer, which destroys the previous accessor. The Agent unwraps
  it (`secret_id_response_wrapping_path`), so a wrapping token seen
  twice or late is refused and noticed. The role ids are not secret.
- **Least privilege:** one policy per consumer in
  `deploy/openbao/policies/`; the app reads `atsapbx/data/app/*`, its two
  `database/static-creds/*`, and only `encrypt`, `decrypt`, `rewrap` and
  key metadata read on `transit/*/atsapbx-storage-kek`; no consumer can
  read another's paths, list the mount root, rotate the Transit key or
  touch `sys/`. A policy harness (K) proves each allow and deny against a
  dev-mode server in CI.

### D14.4 Secrets engines

**KV v2 at `atsapbx/`** for static values, versioned:
`app/` (JWT signing key, media signing key, ARI and AMI passwords for
the app's clients, SMTP credential, Google OIDC client secret, licence
token, TURN shared secret), `engine/` (ARI, AMI, `asterisk_engine`
password), `coturn/` (the TURN shared secret), `alerting/` (the SMTP
send credential), `backup/` (the backup repository password; the owner
also keeps it offline, D8), `deploy/` (the Postgres superuser password,
used only by the privileged stage).

**Database secrets engine: static roles, not dynamic credentials.**
How the app connects: `cmd/atsap-api/main.go` opens `appPool`
(`postgres.Open(cfg.DatabaseURL)`, role `atsapbx_app`), runs
`MigrateUp(cfg.DatabaseURL)` with the same role, and opens the outbox
`workerPGPool` (`pgxpool.New(cfg.DatabaseWorkerURL)`, role
`atsap_outbox_worker`, the only BYPASSRLS role). Dynamic credentials do
not fit:

- migrations run as `atsapbx_app` and the tables are **owned** by it
  (D-101); objects created by a per-lease role would be owned by a role
  that is later dropped, and every RLS policy, grant and the 0016
  pattern name the fixed roles;
- the worker role needs BYPASSRLS, which a creation statement could
  grant only if OpenBao's connection were a superuser;
- D-101 says roles come from the installer, never from the app or a
  plugin at runtime;
- a lease ending under a live `pgxpool` would force a pool swap with
  in-flight transactions, where a password change does not: Postgres
  checks the password only when a connection opens, so open connections
  survive a rotation.

So **static roles** rotate the password of the two existing roles
(`rotation_period` 168 h on production, 24 h on staging so the path runs
daily). OpenBao connects as `atsap_bao_rotator` (CREATEROLE with ADMIN
OPTION on those two roles only, created by the privileged stage), whose
own password is rotated by `database/rotate-root` right after setup, so
no person knows it. The Agent renders each current password to a file
and re-renders when the static credential's TTL says a rotation
happened. The app gets `DATABASE_PASSWORD_FILE` and
`DATABASE_WORKER_PASSWORD_FILE` (URLs without passwords);
`internal/postgres` sets the password in `pgxpool`'s `BeforeConnect`
from the file for each new connection (and builds the migrate URL from
it), and on SQLSTATE 28P01 waits up to 60 s for the file to change and
retries once, which closes the gap between OpenBao's `ALTER ROLE` and
the Agent's re-render (measured by spike 2.1). **`asterisk_engine` stays
in KV**, rotated in the window by `rotate-engine-secrets.sh`, because
the engine reads its password from `res_pgsql.conf` and an automatic
rotation at an arbitrary time would break its next reconnect.

**Transit** holds the recording store's platform key-encryption key
(D14.6).

### D14.5 How consumers get their secrets

**Recommended: an OpenBao Agent sidecar** (the same approved image, `bao
agent`) rather than the app's own client at start:

- the app image is distroless with no shell, and the app already reads
  its configuration from the environment; a generic `<NAME>_FILE`
  convention in `internal/config` (file wins; both set refuses start)
  lets it read Agent-rendered files on the `app-secrets` tmpfs volume
  (`0400`, never on disk) with no OpenBao code in the app;
- auth, token renewal and re-rendering stay in the Agent; the app never
  holds a `secret_id`;
- the few live calls the app does make (Transit, D14.6) go to the
  Agent's **API proxy** on a Unix socket in the same volume with
  `use_auto_auth_token`, through a small `net/http` JSON client in
  `api/internal/secrets/openbao`. So **no new Go module is needed**; the
  approved `github.com/openbao/openbao/api` stays unused unless a task
  shows a need, and is then vetted in TOOLSET (task 0.5).

**Asterisk and coturn** read configuration files, so the deploy runs a
one-shot Agent (`deploy` role, `exit_after_auth`) that renders their
values into a root-only tmpfs file; `render-engine-conf.sh` (D3, the
same templates and refusal rules) renders `conf.prod` onto the
`engine-conf` tmpfs mount, and coturn's `static-auth-secret` likewise;
the input file is shredded. ARI and AMI therefore come from KV at every
deploy and rotation, and no rendered engine file survives a reboot.

**Migration from the slice-1 files and D-108's GitHub secrets and host
`.env`, without downtime:** (1) OpenBao is deployed and configured
beside the running stack (nothing reads it yet); (2)
`bao-migrate-secrets.sh` copies every current value into KV
**unchanged**; (3) the next deploy starts the Agent and recreates the
app reading `*_FILE`: the same values, so sessions (same JWT key),
engine and database connections are unaffected, and the only
interruption is an ordinary deploy's app restart; (4) once `/readyz` is
ready the host files and the secret lines of `.env` are shredded and
`audit.sh` starts enforcing `no_plain_secrets_on_disk`; (5) only then
are values rotated, one by one (database static roles first, then the
window rotation of the engine values). GitHub keeps only the SSH deploy
credentials. Rollback during migration: the files are shredded only
after step 4, so until then a redeploy of the previous release reads
them.

### D14.6 The recording store's KEK in Transit

`pbx-voicemail` (D-106, its design D13) wraps each tenant's data key with
a platform KEK held by a `KeyWrapper` keyring of
`ATSAPBX_STORAGE_KEK`(`_PREVIOUS`) in the app's environment. With
OpenBao, the KEK becomes the Transit key `atsapbx-storage-kek`
(`aes256-gcm96`, `exportable=false`, `allow_plaintext_backup=false`,
`deletion_allowed=false`), so **the KEK never exists on the app host or
in the app's memory**: the app sends a data key to Transit to wrap (on a
tenant's first write) and the wrapped blob to unwrap (cache misses,
10 minutes, as today). The AAD `"atsapbx-dek-v1" | tenant_id | version`
goes as Transit's `associated_data` (spike 2.1; fallback a derived key
with that `context`). `kek_id` is `transit:atsapbx-storage-kek:v<n>`.

- **Rotation replaces `rewrap`'s key handling:** an operator with the
  runbook's ceremony token runs `transit/keys/atsapbx-storage-kek/rotate`;
  `atsap-api storage rewrap` then pages the rows under older versions
  and calls `transit/rewrap`, so the data key is never in clear even in
  the app; when none remain, the operator raises `min_decryption_version`
  (the equivalent of dropping the previous KEK). Versions are trimmed
  only after 35 days, so every snapshot within retention (D8) still
  decrypts. The start-up check refuses a `kek_id` below
  `min_decryption_version`, naming the id and count.
- **Migration from the local KEK:** `ATSAPBX_STORAGE_KEK_BACKEND=transit`
  with the old local KEK as the keyring's previous key; `rewrap` unwraps
  locally and wraps through Transit (the one moment a data key is in the
  app's memory, as today); then the local KEK is removed from the host.
  The owner keeps it offline for 35 days, because older backups hold
  data keys wrapped by it, then destroys it.
- **Transit unavailable** (sealed, down): `KeyWrapper` returns
  `ErrUnavailable`; the hand-off (pbx-voicemail D12) keeps the recording
  in the spool and retries; playback of a tenant whose key is not cached
  fails with the ordinary "could not be played" message. Calls are
  unaffected.
- **Losing OpenBao's data loses every recording** (as losing the KEK
  did): the Raft snapshot is in every backup (D8) and the unseal shares
  are offline; the drill (task 7.4) proves a voicemail plays after a
  restore.

**Who builds what:** `pbx-voicemail` implements the `KeyWrapper` port
and the local keyring (its 2.1) and `rewrap` (its 2.6). It is asked to
declare the port network-capable (context and error on every call,
`kek_id` opaque, an optional `Rewrapper` capability that `rewrap` uses
when the current and previous ids share a backend) before its 2.1
lands; this change's task 2.0c records the agreed shape. **This change
implements the Transit adapter, the migration and the rotation
runbook** (task 2.7), after `pbx-voicemail` merges into `develop`.
`recording-store-s3` extends `rewrap` to the bucket secrets it wraps;
with Transit it uses the same adapter.

### D14.7 What uses which secret, after slice 2

| Consumer | Reads (path) | How |
|---|---|---|
| app | `app/*`, `database/static-creds/{app,worker}`, Transit KEK ops | Agent files + API proxy socket |
| Asterisk | `engine/*` | deploy's one-shot Agent → `render-engine-conf.sh` → tmpfs |
| coturn | `coturn/*` | deploy's one-shot Agent → tmpfs |
| Alertmanager | `alerting/*` | rendered at deploy to a root-only file **on disk** (deliberate exception, D14.8) |
| backup timer | `backup/*`, Raft snapshot | its own wrapped `secret_id` per run |
| privileged stage | `deploy/*` (superuser) | deploy's one-shot Agent, in memory only |

### D14.8 Failure modes

| Situation | Running calls | App | Engine | Alert |
|---|---|---|---|---|
| OpenBao sealed or down while the stack runs | continue | keeps serving with the values and connections it holds; `/readyz` stays ready; readiness detail and `atsapbx_dependency_up{dependency="openbao"}` show it degraded; Transit operations for uncached tenants fail as `ErrUnavailable` (voicemail waits in the spool); database rotation pauses (the password does not change while sealed, so new connections still work) | unaffected | **OpenBaoSealed** / **OpenBaoDown** (page) |
| Agent token reaches its 24 h maximum while sealed | continue | as above; files keep the last values | unaffected | same |
| App (re)start while sealed | — (an app restart ends calls anyway, LLD-01 §22) | not-ready: the app starts, answers `/readyz` 503 (`"secrets":"waiting"`) and reads no configuration until the Agent has written `.ready`; it continues by itself after the unseal (as built, 2.8: compose starts it once the Agent is started, not healthy). No partial start with missing secrets | unaffected | AppNotReady and OpenBaoSealed |
| Host reboot | ended by the reboot | not-ready until the owner unseals, then back by itself (as built, 2.8); the engine needs a deploy (it re-renders tmpfs) | blocked (no rendered config) | OpenBaoSealed from the host (Alertmanager's SMTP credential is on disk for exactly this) and the external probe's `ops-alert` issue (D9) |
| Audit device cannot write | continue | OpenBao refuses requests if **both** devices fail | unaffected | OpenBaoAuditFailing; DiskFilling first |
| Static-role rotation fails | continue | old password still valid | unaffected | SecretRotationFailed |
| Raft snapshot missing | — | — | — | BaoSnapshotStale (with BackupStale) |

Unseal resumes service without a redeploy when the stack was already
running; after a reboot, `deploy.sh <env> <current tag>` re-renders.

**Alternatives:** HashiCorp Vault (BSL since 1.15: not open source;
rejected); Infisical or SOPS with age (SOPS keeps encrypted files in git
and has no dynamic database credentials, Transit or audit; Infisical
needs its own Postgres and Redis); Docker secrets in Swarm mode (no
rotation, Transit or audit; Swarm not used); keep D3's files (no audit,
no automatic rotation, KEK on the host).

### D14.9 OpenBao vetting (0.5)

Vetted 2026-12-28 (task 0.5; row in `docs/TOOLSET.md`).

- **Version:** **2.7.4**, the latest release (2026-12-17), from the
  official `quay.io/openbao/openbao` (`ghcr.io/openbao/openbao` serves the
  same index digest `sha256:6e7c059d…969908`). It passes the two-week rule
  on 2026-12-31, before slice 2 needs it. 2.7.3 is older but worse (go-jose
  v4 4.1.4, affected).
- **Findings:** `govulncheck` (binary mode) and OSV-Scanner report
  `github.com/go-jose/go-jose/v3` 3.0.5 (GO-2026-6810 RSA-JWK CPU DoS,
  HIGH 7.5; 6811 CBC-HMAC panic; 6812/6813 nested-JSON stack exhaustion),
  **no fix exists for v3**. OSV also reports busybox 1.38.0-r9 (wget,
  awk, ash; fixed in r11). go-jose v4 4.1.9 and the Go 1.27.5 stdlib
  are clean. Trivy 0.75.0 (amd64 and arm64 per-platform digests, cached
  DB of 2026-11-05: two fresh DB downloads failed on the network)
  reports exactly one HIGH, go-jose v3 CVE-2026-116587 (= GO-2026-6810),
  no CRITICAL, no HIGH in the Alpine packages.
- **Reachability:** go-jose v3 enters the binary only through the Okta
  auth method (`okta-sdk-golang/v2`) and `hashicorp/cap` 0.14 (JWT/OIDC
  and Kubernetes auth methods). D14.3 mounts only AppRole and token; no
  machine policy may write `sys/auth`, and the root token is revoked, so
  no request reaches a go-jose v3 parser. Upstream `main` has already
  dropped v3 (Okta removed, `cap` 0.16); the next release should be clean.
- **Image form (recommended):** build our own minimal image: `COPY` the
  static `/usr/bin/bao` from the official digest onto
  `gcr.io/distroless/static-debian12:nonroot` (the app image's base),
  run as non-root with `disable_mlock = true`, exec-form healthcheck
  `bao status`. That removes busybox, apk, su-exec and the shell
  entrypoint (the official entrypoint's `chown`s are replaced by the
  volume's ownership set in `bootstrap.sh`). The rejected alternative,
  the official Alpine image unchanged, keeps the busybox findings
  (unreachable: nothing feeds untrusted input to wget, awk or the shell).
- **Decision needed from the owner (security trade-off):** accepting the
  residual HIGH go-jose v3 finding as not reachable, with a written
  waiver (task 2.2), an `audit.sh` check that `bao auth list` shows only
  `approle/` and `token/`, and a re-vet on each OpenBao release, moving to
  the first one without go-jose v3. Until the owner accepts, the image is
  not pinned in a compose file.

### Contract notes (2.0c)

Frozen for 2.2–2.8: `deploy/openbao/layout.md` (paths, fields, the
files the app's Agent renders) and `deploy/openbao/policies/*.hcl`,
checked by `scripts/server/test/bao_policy_test.sh`. Decisions the
design left open:

- **No environment segment in paths.** Each environment has its own
  server (D14.1), so the layout and the policy files are identical in
  both; separation comes from the server, not a path prefix.
- **No glob in any policy path**, which narrows D14.3's shorthand
  (`atsapbx/data/app/*`, `transit/*/atsapbx-storage-kek`): every value
  path and every Transit operation (`encrypt`, `decrypt`, `rewrap`,
  `keys` read) is named, so a new secret is readable by nobody until a
  policy names it. No `list`, no `sudo`, no `sys/` except the backup's
  `sys/storage/raft/snapshot` read (whether Raft's snapshot needs
  `sudo` could not be checked on the in-memory dev server; 2.2 confirms
  on Raft and adjusts only that line).
- **One KV entry per shared value**, not a copy under `app/` as D14.4
  listed: `engine/ari` and `engine/ami` are read by the app and the
  deploy, `coturn/turn` by the app, the deploy and coturn, so a rotation
  writes one place and the sides cannot drift. `rotate` may create,
  read and update the three `engine/*` entries only.
- **`app/database` is transitional** (`app_password`,
  `worker_password`): the migration (2.4) copies slice 1's database
  passwords there unchanged, read by the app's Agent and by the deploy's
  privileged stage; 2.6 switches both files to `database/static-creds/*`
  and destroys the entry and its policy lines.
- **The issuer's wrapping is enforced by policy**, not by the caller:
  `min_wrapping_ttl = "1s"`, `max_wrapping_ttl = "120s"` on each role's
  `secret-id`; an unwrapped request or a 300 s wrap is a 403 (the
  harness proves it).
- **`<NAME>_FILE`** (`api/internal/config`): applies to every variable
  `Load` reads. The file's content minus one trailing `\n` (or `\r\n`)
  is the value; `NAME` and `NAME_FILE` both non-empty stops start-up;
  an empty variable counts as unset (compose's `${X:-}`), and so does an
  empty file (the "is required" check then speaks); an unreadable,
  missing, directory or over-64 KiB file stops start-up naming the
  variable and the path, never content, before any "is required".
  Agent files live in `/run/atsapbx/secrets/` (the `app-secrets` tmpfs).
- **`DATABASE_PASSWORD_FILE` / `DATABASE_WORKER_PASSWORD_FILE`**: the
  matching URL must be a `postgres://` URL with a user and **no**
  password (a password in both stops start-up); `Load` composes the URL
  with the percent-encoded password, so today's pool and `MigrateUp` work
  unchanged, and keeps the paths on `Config`
  (`DatabasePasswordFile`, `DatabaseWorkerPasswordFile`) for 2.6's
  per-connection re-read in `BeforeConnect`.
- **Policy harness:** green for fmt, the no-glob rules, the full
  capability matrix (each consumer × 70-odd paths, deny by default) and
  live 200/403 reads on a dev-mode container; its last test
  (`test_configure_creates_approles`) is red until 2.3 adds
  `bao-configure.sh` (invoked with `BAO_CONTAINER` and `BAO_TOKEN`; 2.3
  may change the invocation, not the asserted roles), and 2.3 wires the
  file into `make ops-check`. The image is `OPENBAO_IMAGE`, defaulting
  to the digest under vetting (task 0.5).

**`KeyWrapper` port (agreed shape; pbx-voicemail owns the code).**
`pbx-voicemail`'s port is not on `develop` yet (its 2.1), so the shape
is recorded here and must be copied into `pbx-voicemail`'s design D13
before its 2.1 lands (coordination item for the main session). In
`api/internal/recordingstore`:

```go
// KEKID names the key that wrapped a data key. Opaque to the store:
// persisted in storage_keys.kek_id and handed back, never parsed outside
// the wrapper ("local:<id>", "transit:atsapbx-storage-kek:v<n>").
type KEKID string

// DEKBinding is what a wrapped data key is bound to; the wrapper builds
// the AAD "atsapbx-dek-v1" | tenant_id | version from it.
type DEKBinding struct {
	Tenant  shareddomain.TenantID
	Version int32
}

type KeyWrapper interface {
	// Wrap wraps dek with the current key; id is what Unwrap needs.
	Wrap(ctx context.Context, b DEKBinding, dek []byte) (wrapped []byte, id KEKID, err error)
	// Unwrap returns the data key wrapped under id for b.
	Unwrap(ctx context.Context, b DEKBinding, id KEKID, wrapped []byte) (dek []byte, err error)
	// CurrentID names the key Wrap uses now (rewrap's "previous" test).
	CurrentID(ctx context.Context) (KEKID, error)
	// CanUnwrap reports whether id is still usable (in the keyring;
	// for Transit, at or above min_decryption_version): start-up check.
	CanUnwrap(ctx context.Context, id KEKID) (bool, error)
}

// Rewrapper is optional: rewrap uses it when from and the current id
// share a backend, so the data key never leaves it (transit/rewrap).
type Rewrapper interface {
	Rewrap(ctx context.Context, b DEKBinding, from KEKID, wrapped []byte) ([]byte, KEKID, error)
}
```

Errors use the store's sentinels: `ErrUnavailable` (backend sealed or
down, retry; the hand-off keeps the spool), `ErrRefused` (unknown or
retired `kek_id`), `ErrCorrupt` (authentication failed: wrong tenant or
version binding). No error, log or audit row carries key material;
`dek` slices are the caller's to zero.

### As built (2.2, 2.3), 2026-12-28

Departures and details (files: `deploy/openbao/{Dockerfile,openbao.hcl}`,
the `openbao`, `openbao-unsealer` services and `secrets` network in
`deploy/docker-compose.server.yml`, `scripts/server/{bao-init,bao-configure}.sh`,
`scripts/server/checks/openbao.sh`, `api/cmd/openbao-unsealer`; tests
`scripts/server/test/{bao_policy,bao_server,compose,deploy}_test.sh`, all in
`make ops-check`):

- **Image** (D14.9): `deploy/openbao/Dockerfile` copies `/usr/bin/bao`
  from the pinned 2.7.4 index digest onto
  `gcr.io/distroless/static-debian12:nonroot`, itself pinned by digest
  (the app image uses the tag); uid 65532; `/openbao/data` and
  `/openbao/audit` baked 0700 so named volumes inherit the owner. Built
  in the staging workflow's arm64 matrix as
  `ghcr.io/mbaapoh/atsap-openbao:2.7.4`, **tagged by release, not
  commit**, reproducibly (`SOURCE_DATE_EPOCH=0`, no provenance manifest),
  so an ordinary deploy never recreates, and so never seals, the server;
  an upgrade changes the tag in compose and the Dockerfile together.
  `make image-scan` builds and scans it strictly with
  `quality/trivyignore-openbao`: exactly `CVE-2026-116587
  exp:2027-01-28` (Trivy stops ignoring it on that date: the monthly
  re-check). Verified locally: 0 findings with the file, 1 HIGH without.
  Promotion (D10, slice 8) must carry this tag unchanged.
- **No `disable_mlock`**: OpenBao 2.x has no mlock (the field is
  ignored with an "unknown field" warning), which is the state D14.1
  asked for. `bootstrap.sh` therefore **warns while swap is on**; the
  owner keeps swap on for the shared host and accepts the risk (D-109).
- **Audit devices are declarative** (OpenBao 2.x refuses
  `sys/audit` over the API): both devices (`file` to
  `/openbao/audit/audit.log` 0600, `stdout`) are in `openbao.hcl`; logrotate
  (90 days, `dateext`, `create 0600 65532`, `docker kill --signal=HUP`) is
  `bootstrap.sh --print-openbao-logrotate`. SIGHUP reopens both (checked).
- **Unauthenticated root generation is re-enabled**
  (`disable_unauthed_generate_root_endpoints = false` on the listener).
  OpenBao 2.7 disables it by default and its CLI `operator generate-root`
  calls the authenticated `sys/generate-root-token/*`; with the root
  token revoked (D14.2) that would lock configuration out forever. The
  ceremony therefore uses `sys/generate-root/{attempt,update}` (unseal
  shares, threshold) and decodes the OTP-XORed token locally
  (`bao_server_test.sh` `root_from_key`); the 2.8 runbook must use that
  form. Rekey stays authenticated (default): it runs under the generated
  root.
- **Per-environment paths** (one host, two stacks): host.env gains
  `SECRETS_SUBNET` (staging 10.201.3.0/24, production 10.201.4.0/24),
  `OPENBAO_TLS_DIR` (`/etc/atsapbx/<env>/openbao/tls`, 0750 root:65532,
  key 0440), `OPENBAO_AUDIT_DIR` (`/var/lib/atsapbx/<env>/openbao-audit`,
  not the task's single `/var/lib/atsapbx/openbao-audit`), and
  `OPENBAO_UNSEAL_DIR` (staging only, root 0700). The CA (10 years, P-256)
  is `/etc/atsapbx/<env>/openbao/ca/` (root 0700, key 0600, never mounted);
  the server certificate (`DNS:openbao.internal`, 1 year) is reissued by a
  bootstrap re-run within 30 days of expiry, then SIGHUP. `deploy.sh`
  refuses before anything restarts if these are missing; the deploy gate's
  tar never overwrites `openbao/issuer.token`.
- **Healthcheck** is `bao read sys/health sealedcode=200 uninitcode=200`
  (exec form, no shell): healthy while the API answers, sealed or not, so a
  sealed or uninitialised server does not fail `up --wait`; readiness of
  the app is gated by the Agent (2.4) and alerting (2.8).
- **The unsealer is a Go sidecar in the app image**
  (`api/cmd/openbao-unsealer`, stdlib only), not the OpenBao image: the
  distroless image has no shell for a loop, and keeping it out of the
  server image means changing it never restarts the server. It polls
  `sys/seal-status` every 10 s over TLS (only the stack's CA), sends the
  key from the root-only file (mounted read-only; container user 0 with
  every capability dropped, read-only root) when initialised and sealed,
  and logs state changes only, never the key. Checked against a real
  server: unsealed within one interval of a restart.
- **`bao-init.sh`**: production refuses unless stdin and stdout are a
  terminal, then runs `operator init -key-shares=3 -key-threshold=2`
  through `docker exec -it` so the output reaches the owner's terminal
  only. Staging (1/1) keeps the init answer in memory, writes the key
  0400, unseals, and hands the root token to `bao-configure.sh`, which
  revokes it; nothing is printed.
- **`bao-configure.sh`** needs a root token (env or hidden prompt;
  passed to the container as `docker exec -e BAO_TOKEN`, on no command
  line) and **always revokes it at the end** (also tokens from later
  ceremonies), then proves the token no longer works. It refuses: a
  non-root token, a policy file naming `sys/auth`, any auth method beyond
  `token/` and `approle/` (D-109), an existing mount of another type, an
  existing Transit key whose settings differ (never altered). The
  **database engine is only mounted**: its connection as
  `atsap_bao_rotator` and the static roles are task 2.6 (the role does
  not exist yet). The issuer token is **periodic 72 h**, renewed every
  12 h by `atsapbx-<env>-bao-issuer-renew.timer` (bootstrap), so it
  survives a sealed day; a still-valid one is kept on re-runs.
- **Raft snapshot needs no `sudo`**: `backup.hcl`'s `read` on
  `sys/storage/raft/snapshot` saves a snapshot on Raft (checked), so the
  2.0c contract line stands.
- **S checks**: `scripts/server/checks/openbao.sh --env <env>` (unsealed;
  no published port; 8200 refused from the default network; TLS by name
  from `secrets`; another CA refused). The root-token S check is
  `bao-configure.sh`'s own post-revocation lookup in its output.

### As built (2.4, 2.5), 2026-12-28

Files: `scripts/server/{bao-migrate-secrets,bao-agent}.sh`,
`deploy/openbao/agent/{app,deploy}.hcl`,
`deploy/docker-compose.openbao-agent.yml`, OpenBao modes in
`scripts/server/{deploy,render-app-env,render-engine-conf,rotate-engine-secrets,audit,bootstrap}.sh`,
the bundle list in `.github/workflows/staging-deploy.yml`; tests
`scripts/server/test/bao_agent_test.sh` (new, Docker) and new cases in
`{compose,render,app_env,deploy,audit}_test.sh`, all in `make ops-check`.
Runbook: `docs/runbooks/openbao-migrate.md`; rotation in
`docs/runbooks/rotate-secrets.md`.

- **The switch is a root-owned marker**, `/etc/atsapbx/<env>/openbao-migrated`,
  written by `bao-migrate-secrets.sh` (root, owner step) beside host.env,
  so the deploy user cannot flip a stack back. `deploy.sh`,
  `rotate-engine-secrets.sh` and `audit.sh` read it. A stack whose plain
  secrets are gone but which has no marker is **refused** by `deploy.sh`
  (rendering would generate new, wrong values).
- **Migration needs a root token**: no consumer policy may write
  `app/*` or `deploy/*`. Staging generates one with the on-host unseal key
  (the runbook's ceremony, one share); production prompts for one from
  `bao operator generate-root`. It is revoked at the end. Per entry:
  absent → written, equal → left alone (no new version), different →
  refused before anything is written. Optional values missing from `.env`
  (SMTP, Google, previous JWT keys) are stored as **empty fields**, so the
  Agents' `error_on_missing_key` still catches a missing entry while the app
  reads an empty `*_FILE` as unset (2.0c).
- **The deploy's one-shot Agent is `docker run --rm`**, not a compose
  profile: the same image as the server (read from the running container),
  read-only, no capabilities, as the deploy user, on `<project>_secrets`.
  `exit_after_auth` renders every template once (checked against 2.7.4);
  a missing field exits 1, and `bao-agent.sh` shreds the partial output
  (the Agent writes the templates it reached before failing).
- **The app's secret_id is unwrapped by `bao-agent.sh`**, after checking
  the wrapping token's `creation_path` through `sys/wrapping/lookup`, and
  written 0640 to `/run/atsapbx/<env>/app-agent/` (the Agent container
  gets the deploy user's group). The previous secret_id is destroyed by
  accessor. Renewed by every deploy and by
  `atsapbx-<env>-bao-app-secret-id.timer` (daily, and 3 minutes after
  boot, since `/run` is empty after a reboot).
- **`/run/atsapbx/<env>/` is a tmpfiles.d directory** (deploy user, 0750,
  with `app-agent/` and `engine-conf/`), created by `bootstrap.sh`, so
  Docker never creates a root-owned directory there.
- **Engine configuration on tmpfs (2.5)**: `ENGINE_CONF_DIR` (default
  `./engine-conf`) names the bind sources; the ten mounts use the long
  syntax with `create_host_path: false`, so after a reboot Asterisk fails
  to start (instead of Docker creating directories named `ari.conf`) until
  a deploy renders the files, as D14.5 intends.
- **Readiness of the app's Agent**: `.ready` (KV versions only) is
  rendered last; the healthcheck is `bao policy fmt .ready` (the image has
  no shell; a missing file fails it). The rotation waits for `.ready` to
  **change** after restarting the Agent (`docker cp`, no shell needed),
  because the tmpfs volume keeps the old files while the app holds it.
- **Postgres superuser**: in OpenBao mode `deploy.sh` exports an empty
  `POSTGRES_PASSWORD` (the shell wins over `--env-file`), so the first
  OpenBao deploy recreates the postgres container without it; the image
  reads it only to initialise an empty data directory. `audit.sh` then
  flags any non-empty secret key in `.env`, `app.env` or a container's
  environment, and any database URL with a password
  (`no_plain_secrets_on_disk`).
- **Rotation in OpenBao mode rotates the three engine values only**
  (`ari`, `ami`, `asterisk_engine`): the app's two roles move to the
  database engine in 2.6. KV is written first (as `rotate`, from a client
  container on the secrets network, since the role's tokens are
  CIDR-bound), then `ALTER ROLE`, so a deploy after an interrupted run
  converges on KV. The pending state is on tmpfs (`<run>/rotation`).
- **Not yet**: the issuer token stays a file in the stack directory
  (D14.3 accepts it); the alerting credential is 2.8; coturn is slice 4.

### As built (2.6), 2026-12-28

- **App (`internal/postgres`)**: `Open`, `NewPool` (the worker pool moved
  to it from `pgxpool.New`) and `MigrateUp` take `WithPasswordFile`. Each
  new connection's `BeforeConnect` reads the file (one trailing newline
  dropped); a `ConnectTracer` wrapping any configured tracer marks the
  password stale on 28P01, and the next `BeforeConnect` waits up to 60 s
  (or the context) for the file to differ, logging the wait, never the
  value. `Open`'s ping and `WithTenant`'s `Begin` retry once on 28P01;
  `MigrateUp` builds its URL from the file when it runs and retries once
  after a change. `MaxConnLifetime` unchanged.
- **The switch is driven by KV, not by a deploy-time flag.** Both Agents'
  templates branch on `atsapbx/app/database` `source`: absent, they render
  `app_password`/`worker_password`; `static`, they read
  `database/static-creds/{app,worker}` (an untaken branch is never read, so
  a stack without static roles needs no such role). The deploy's Agent
  also renders `db_source` (`kv`/`static`); with `static` the app role
  files are empty and `deploy.sh`/`rotate-engine-secrets.sh` pass
  `set-db-roles.sh --static-roles`. The app's `.ready` adds each static
  role's `last_vault_rotation` once switched, so a restarted Agent's
  re-render is observable.
- **`atsap_bao_rotator`** is created by the privileged stage (D-101) from
  `bao_rotator_password`, a field the owner step puts in
  `atsapbx/deploy/postgres` and removes after `rotate-root`; an existing
  rotator's password is never touched, its memberships must be exactly
  ADMIN on the two app roles and its attributes exactly LOGIN CREATEROLE.
  PostgreSQL 16 lets such a role `ALTER ROLE ... PASSWORD` only on roles it
  holds ADMIN OPTION on (checked: not `asterisk_engine`, not the
  superuser).
- **Network**: Postgres joins `secrets` (OpenBao's database engine
  connects to `postgres:5432`); OpenBao stays off `voip`, so 8200 is still
  reachable from `secrets` only.
- **Owner step** `scripts/server/bao-db-static.sh`: `--prepare` (first
  rotator password), deploy, `--enable` (connection, `rotate-root`, static
  roles, `source=static`, Agent restart, checks), `--rotate-now` (forced
  rotation plus Agent restart, the SPIKE-PR4 correction). Root-token code
  shared with the migration in `scripts/server/bao-root.sh`. Runbook
  `docs/runbooks/openbao-db-static.md`.
- `render-engine-conf.sh --no-generate` no longer reads the app role
  files: no engine template uses them.

### SPIKE-PR4 result (2.1, database static role; 2026-12-28)

Throwaway run: OpenBao 2.7.4 (the TOOLSET index digest) in dev mode, its
Agent (AppRole, one file template), `postgres:16-alpine` and a pgx v5.9.2
`pgxpool` prober, all on an `--internal` Docker network with no published
port; removed afterwards. Static role `app_role`, `rotation_period` 60 s,
managed by a CREATEROLE role holding ADMIN OPTION on `app_role` only.
Pool: MinConns 3, MaxConnLifetime 10 s ± 4 s (forced churn), 4 workers at
10 queries/s, two connections held for the whole run (one idle in an open
transaction). Six scheduled and two forced rotations measured.

- **Open connections survive.** Both held connections (same backend pids,
  the open transaction included) kept working through every rotation;
  0 failures.
- **A new connection with the old password** fails with SQLSTATE
  **28P01**, immediately after OpenBao's `ALTER ROLE`.
- **Scheduled rotation → Agent re-render: 0.1–1.2 s.** The Agent schedules
  its next read from the secret's `ttl`, so the file follows each
  scheduled rotation within about a second (OpenBao itself rotates up to
  ~3 s after the TTL runs out). During that gap the file holds a password
  Postgres already refuses.
- **A forced `database/rotate-role` is NOT seen by the Agent** until the
  TTL it last read runs out, i.e. up to a full `rotation_period` (7 days
  on production). `SIGHUP` reloads the config but does not re-read the
  secret, and `template_config.static_secret_render_interval` (10 s
  tested) does not apply to static credentials. Without a retry, every
  new connection failed for those 36 s (1,009 failed queries, ~30 failed
  connects/s as the pool refilled MinConns). **Restarting the Agent**
  re-rendered within 0.6 s.
- **Static-role creation rotates at once** (no `skip_import_rotation`):
  the imported password stops working the moment the role is written.
  `rotate-root` on the rotator worked; its initial password then fails.
- The Agent image runs as uid 100 (`openbao`); the tmpfs volume must be
  owned by it (it writes a temp file and renames), and the app must be
  able to read the rendered file (group or mode).

**Pick-up: re-read the file per new connection, never restart.**
`BeforeConnect` reading the file plus a 28P01 guard gave **0 failed
queries** through a forced rotation and an Agent restart 15 s later (one
failed pool connect; requests waiting for a connection stalled up to
11 s, then succeeded). pgx has no connect-retry hook (`pgconn` stops at
28P01 and `Unwrap()` hands repositories the raw pool), so the guard is
built from two hooks: a `ConnectTracer` (`ConnConfig.Tracer`) that marks
the password stale on 28P01, and `BeforeConnect`, which while stale waits
(≤ 60 s, context-bounded) for the file content to change before reading
it. A restart instead would drop every in-flight request, and the app
would still need the same wait at start.

**D14.4 holds**: static roles are right (open connections untouched, no
pool swap). Two corrections follow.

**What 2.6 must change in the app (`internal/postgres`, both pools):**
1. Build each pool with `pgxpool.ParseConfig(url-without-password)`;
   `BeforeConnect` sets `cc.Password` from `DatabasePasswordFile` /
   `DatabaseWorkerPasswordFile` (trim one trailing newline) on every
   connect; the worker pool moves from `pgxpool.New` to the same helper.
2. Install a `pgx.ConnectTracer` on `ConnConfig.Tracer` that sets a
   per-pool stale flag on SQLSTATE 28P01; `BeforeConnect` then waits up
   to 60 s (or the context) for the file's content to differ from the
   password that failed, logs the wait (never the value), clears the flag.
   Wrap the existing tracer if one is set.
3. Retry once at the pool's own entry points the app owns (`Open`'s
   ping; `WithTenant`'s `Begin`) on 28P01; raw-pool callers are covered by
   the wait in 2, which makes the next connect use the new file.
4. `MigrateUp` builds its URL from the file at the moment it runs (start
   only), with the same one-retry-after-change.
5. Leave `MaxConnLifetime` at its default (1 h): rotation needs no churn.

**And in 2.6's operations, not the app:** a forced `rotate-role` (the
staging S test, the runbook) must be followed by restarting the app's
Agent container — so the Agent must re-authenticate on restart (the
wrapped `secret_id` question of this spike's AppRole item), or the
runbook rotates by shortening the TTL instead. The privileged stage must
create the static role only once the Agent is running and the app reads
`*_FILE`, since creation rotates the password at once (D14.5 step 5).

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
- [OpenBao sealed after an unplanned reboot: no service until the owner
  unseals] → OQ-12 trade-off; OpenBaoSealed pages from the host and the
  external probe opens an issue; reboots planned in the window; Transit
  auto-unseal from a second server is the upgrade path.
- [Unseal shares lost] → 3 shares, threshold 2, kept apart; losing two
  loses OpenBao and with it every recording: the runbook's yearly share
  check (the owner proves 2 shares unseal staging).
- [The host issuer token is root-equivalent for minting `secret_id`s] →
  wraps only, for listed roles, CIDR-bound to the `secrets` network,
  `0600`; a host compromise is already total (D-108: docker group).
- [Static-role rotation races a new connection] → retry once on
  28P01 after the file changes (D14.4), measured by spike 2.1.
- [Audit device full blocks OpenBao] → two devices, logrotate, DiskFilling
  warns first.
- [Traefik is shared with the owner's other services and, since OQ-1,
  by both environments] → our routers live in one dynamic file per
  environment; the security scan covers only our ports; a Traefik
  change is a production event, made in production's window.
- [Production shares the host with staging and other services (OQ-1)]
  → shared fate: memory, CPU or disk exhaustion by staging or another
  service degrades production; one outage, Hetzner maintenance or host
  compromise affects both; staging's on-host unseal key (OQ-12b) means a
  host compromise also reaches a running production OpenBao. Mitigated
  by a memory limit on every container, the 9.0 resource check, the
  DiskFilling alert, separate deploy users and forced commands; accepted
  for the pilot; **a dedicated production host before real customers**
  (D-109).
- [Backups on the same host (OQ-4)] → lost with the host, disk or
  account; off-host target one setting away, recommended before
  customer data (D-109).
- [CrowdSec bans the owner] → owner's address in the CrowdSec allowlist
  file on the host (not in the firewall), so the owner can always SSH.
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
2. Slice 2 moves staging's secrets into OpenBao without downtime
   (D14.5): copy unchanged, switch readers, shred files, then rotate.
3. Slices 3–8 land on staging one gate at a time.
4. Slice 9 checks the shared host's free memory and disk (9.0), adds the
   production stack to it with `bootstrap.sh --env production` (OQ-1/2),
   then the first release goes through the promotion path; OpenBao is initialised
   and unsealed there by the owner (OQ-12); the restore drill and the
   security scan pass before any data is entered (OQ-3).

Rollback of this change itself: `staging-deploy.yml` can still deploy a
previous `develop` SHA; the compose rename is reversible.

**As built (1.7, gate scripts), 2026-12-28.** `scripts/server/audit.sh --env
<e>` (root, on the host) fails, naming the path or container and never a
value, on `devpassword` in `engine-conf/*`, `.env`, `app.env` or a running
container's `Config.Env`; on a `secrets/` file not `0600`/deploy-owned (or
the directory not `0700`); on a non-root `host.env`; on AMI 5038, 8088,
5432, 4222 or 8222 published on a non-loopback address. Known exception:
the Docker image store is not scanned (the `atsap-core` image still bakes
`core/conf`); follow-up: stop baking it, then scan it. `checks/
engine-secrets.sh --env <e>` (deploy user or root) checks ARI 200/401, AMI
login and the three roles with the secret and with the dev value, from the
postgres container, secrets on stdin only. K test: `test/audit_test.sh`
(stubbed `docker`), in `make ops-check`; `checks/` is shellchecked.
