# Tasks: production readiness

Shift-left cadence (D-93, `docs/TESTING.md` §8). Each task is one
commit, `prod-readiness <task>: <what>`, pushed after its gates pass:

1. `qa-engineer` writes the task's tests or checks and shows them
   failing (for a script or config task: the K check, or the S/X check
   script, red against today's staging).
2. `implementer` makes them pass and runs the fast tiers (lint, unit,
   the affected integration package on the agent's scratch database,
   wire, console vitest with lint, and every K check).
3. `code-reviewer` approves (a different agent from the implementer).
4. The main session ticks, commits, pushes and releases the task lock.

Each section ends with a **separate slice-gate task**. A gate runs, on
top of the slice's own checks: full Go integration (`-p 1`, scratch
database), `make quality`, all K checks, `audit.sh` on staging, and the
slice's S and X checks. Staging work takes the **staging lock** on the
workboard; rig work takes the rig lock (COLLABORATION §5). The test plan
is `coverage.md`; the acceptance map is `acceptance.md`.

Tiers:

| Tier | What it is |
|---|---|
| U | Go unit |
| I | Go integration (scratch database only) |
| W | RPC wire |
| E | Go e2e on the rig |
| C | console component (vitest) |
| B | Playwright with mocked transport (axe, D-103) |
| R | Playwright on the rig API |
| K | config and script checks in CI (design D13) |
| S | on the staging host, after the pipeline deploys |
| X | from outside the hosts (scan, probe, remote client) |
| P | on the production host, after the owner's approval |
| A | UAT / owner step |

**Prerequisite:** `staging-deploy` (D-108) is merged into `develop`, with
staging on the host's Traefik (owner decision 2026-12-28). **Owner
questions OQ-1 to OQ-10** (`proposal.md`) block only the tasks named
there.

## 0. Test plan, spikes and decisions

- [ ] 0.1 `coverage.md` and `acceptance.md` reviewed against the final delta specs: every scenario mapped to tiers and named checks, gaps with reasons (qa-engineer, product-owner). Verify: both files list every `#### Scenario` of the ten delta specs.
- [ ] 0.2 SPIKE-PR1 on staging, throwaway config: Asterisk 22.11 `transport-tls` on 5061 with the Let's Encrypt certificate extracted from Traefik's ACME store; baresip registers over TLS and places an SDES-SRTP call; renew the certificate file and measure whether `pjsip reload` with `allow_reload=yes` picks it up without dropping the registered TLS flow. Record the result and the fallback taken in `design.md` D4. No product commit beyond the note. Tier: S.
- [ ] 0.3 SPIKE-PR2 on a scratch database: start the previous `develop` app image against a schema one migration ahead; record the exact error and that it exits non-zero (rollback rule, design D11). Tier: I (scratch).
- [ ] 0.4 SPIKE R-S1 (OPEN-DECISIONS §3) on the rig, owner consent for 1001: confirm AMI `RTCPReceived`/`RTCPSent` arrive for a PJSIP and a WebRTC channel with loss, jitter and RTT fields; else confirm `CHANNEL(rtcp,all)` at hang-up. Record in `design.md` D9. Tier: E.
- [ ] 0.5 Record **D-109** in `docs/DECISIONS.md`: the owner's answers to OQ-1–OQ-10 and the decisions taken DT-1–DT-13, with reasons and alternatives; add approved tools to `docs/TOOLSET.md` (versions, licences) after the §6 vetting for each approved one. Verify: `make docs`.

## 1. Slice: the engine runs production configuration with its own secrets

- [ ] 1.1 Move `deploy/docker-compose.staging.yml` to `deploy/docker-compose.server.yml` and `scripts/staging/` to `scripts/server/` with `--env staging|production` and `host.env`; Mailpit behind a `staging` profile; staging workflow calls the new paths; no published port other than design D2's list. Tiers: K (`docker compose config -q` per env, published-port list check), S (staging redeploys unchanged).
- [ ] 1.2 `core/conf.prod/*.conf.tmpl` (ari, manager, http, pjsip global and transports, rtp, logger, res_pgsql, cdr_pgsql, cel_pgsql) and `render-engine-conf.sh`: secrets generated on first deploy (`0600`), named-variable rendering, refusal on `devpassword` or unrendered `${`; AMI `permit` only the internal network; no version in `user_agent`/`servername` (design D3). Tiers: K (render fixture; Asterisk loads the rendered set in a throwaway container; AMI login from a second network refused).
- [ ] 1.3 Privileged deploy stage sets the `asterisk_engine` and app role passwords from the host secrets (D-101); the app's `.env` gets ARI/AMI credentials from the same files. Tiers: I (scratch: the role authenticates with the new password only), S (staging: `/readyz` ready, Asterisk realtime reads endpoints).
- [ ] 1.4 NAT: `external_signaling_address`, `external_media_address`, `local_net`; `rtp.conf` range 10000–10999, `strictrtp`, `icesupport`; firewall and compose ranges widened to match. Tiers: K (rendered values), S (a baresip client outside registers and a call carries the public address in Contact and SDP; captured with `sngrep` on the host).
- [ ] 1.5 Security log: `logger.conf` `security` channel, `res_security_log` loaded, log volume bound to a host path, logrotate 14 days; CrowdSec `crowdsecurity/asterisk` collection acquiring it. Tiers: K (`cscli hubtest` replay of captured failed-REGISTER lines yields a ban decision), S (a wrong-password REGISTER from the owner's address writes a security event; owner step for the live ban with `cscli decisions delete` after).
- [ ] 1.6 `rotate-engine-secrets.sh` and its runbook (`docs/runbooks/rotate-secrets.md`): new values, `ALTER ROLE`, re-render, reload, app restart in the window. Tiers: K (shellcheck), S (rotate on staging: old ARI password refused, app ready).
- [ ] 1.7 **Slice-1 gate.** Staging deployed from `develop` with `conf.prod`; no `devpassword` anywhere on the host (`audit.sh`); X: ports 5038, 8088, 8080, 5432, 4222 closed from outside; full I; `make quality`. Tier: S, X.

## 2. Slice: SIP over TLS, SRTP for phones, WSS behind the proxy

- [ ] 2.1 `atsapbx-cert-sync` systemd timer: extract the site certificate and key from Traefik's ACME store with `jq` into `/opt/atsapbx/tls/`, reload Asterisk's TLS transport (or schedule the restart, per spike 0.2) and signal coturn on change (design D4). Tiers: K (shellcheck; extraction from a fixture ACME file), S (forced re-sync reloads without dropping a registered TLS phone).
- [ ] 2.2 `transport-tls` on 5061 (TLS 1.2+, cipher list, no client certificate), 5061 published, 5060 only from `SIP_ALLOW` (OQ-9). Staging and production `host.env`: `SIP_PUBLIC_TRANSPORT=tls`, `SIP_PUBLIC_PORT=5061`. Tiers: K, X (`sslscan` 5061 from outside; TLS 1.1 refused).
- [ ] 2.3 Projection: `SIP_TRUNK_TRANSPORT` (defaults to `SIP_TRANSPORT`) for trunk and ingress endpoints; `SIP_PHONE_MEDIA_ENCRYPTION` (`no`/`sdes`) on SIP extensions with `media_encryption_optimistic=no`; startup refuses `sdes` on a non-TLS phone transport; reconcile drift for both (design D5). Tiers: U (config validation), I (projected rows and drift repair on the scratch database; the default installation unchanged).
- [ ] 2.4 Browser phone over WSS through Traefik on staging: `/ws` router with WebSocket upgrade, `SIP_WEBRTC_URL=wss://<site>/ws`, DTLS-SRTP unchanged. Tiers: K (Traefik dynamic config lint), S (a console browser call on staging connects with two-way audio, owner step for the audio check).
- [ ] 2.5 Runbook `docs/runbooks/phones-tls.md`: per D-107 family (Yealink, Grandstream, Fanvil, generic), how to set TLS 5061 and SRTP and load ISRG Root X1 on old firmware; never "verify off". Verify: product-owner review.
- [ ] 2.6 **Slice-2 gate.** X: a desk phone or baresip registers over TLS from the owner's network and calls a browser extension and the carrier simulator: SRTP confirmed in a host packet capture (no clear RTP payload), plain SIP to 5060 from a non-allow-listed address gets no answer; full I; `make quality`; `audit.sh`. Tier: S, X, A.

## 3. Slice: TURN with time-limited credentials

- [ ] 3.0c **Contract (slice 3), frozen before 3.1–3.2 run in parallel.** `IceServer.credential_expires_at = 4` (`google.protobuf.Timestamp`) in `pbx.proto`; regenerated Go, OpenAPI and console TS; `docs/API.md`; MSW handler returns an expiry; `buf breaking` clean. Tier: W (contract shape).
- [ ] 3.1 Application: TURN REST credentials when `TURN_SHARED_SECRET` is set (username `<expiry>:<keyed hash of principal>`, HMAC-SHA1 credential, `TURN_CREDENTIAL_TTL` default 12 h, `gosec` suppression with reason); static D-84 credentials otherwise (design D6). Tiers: U (credential matches coturn's published test vector; username holds no email or tenant name), W (`GetSipRegistrar` returns the expiry).
- [ ] 3.2 Console: the browser phone re-reads the registrar before placing or answering a call when the credential expires within an hour. Tiers: C (refresh happens near expiry, not otherwise), B (a call after a simulated near-expiry uses the new credential).
- [ ] 3.3 coturn in the server compose: host network, `use-auth-secret`, TLS 5349 with the synced certificate, relay 49152–49407, `denied-peer-ip` private/loopback/link-local/CGNAT/ULA, quotas, no CLI, no TCP relay; firewall rules for 3478, 5349 and the relay range. Tiers: K (config lint), X (`turnutils_uclient` from outside: a valid credential allocates; an expired one is refused; a peer of `10.0.0.1` is refused).
- [ ] 3.4 **Slice-3 gate.** X/A: a browser on a mobile hotspot (owner step) or with `iceTransportPolicy=relay` forced in a test build calls through the relay on staging with two-way audio; full I; console C and B; `make quality`. Tier: S, X, A.

## 4. Slice: edge security and the external scan gate

- [ ] 4.1 `scripts/server/bootstrap.sh --env`: D-108's script generalised: unattended security upgrades without automatic reboot, `MaxAuthTries 3`, deploy user without sudo, ufw and DOCKER-USER for design D2's list, SIP `hashlimit` 20/s burst 40, the owner's address in CrowdSec's allowlist. Tiers: K (shellcheck; rule generation from a fixture `host.env`), S (re-run on staging is idempotent; `audit.sh` passes).
- [ ] 4.2 CrowdSec: `traefik` collection replacing `caddy` (owner's Traefik decision), `asterisk`, `http-cve`; acquisition of Traefik's access log and the app's JSON log; the `atsapbx/console-auth-bf` parser and scenario in `deploy/crowdsec/` (design D7). Tiers: K (`cscli hubtest` for the new scenario: 10 failures in 5 min ban, 9 do not).
- [ ] 4.3 Identity: `client_ip` on the failed-authentication warning entry, resolved through `ATSAPBX_TRUSTED_PROXIES`; an untrusted forwarding header is ignored. Tiers: U (log entry fields), W (behind a trusted proxy the original address appears).
- [ ] 4.4 Traefik production/staging routers: D-69 headers (HSTS, CSP, frame-ancestors, nosniff, referrer), TLS options (1.2+, `sniStrict`), HTTP→HTTPS redirect, rate limit on `/atsapbx.v1.AuthService/` per source, body-size limit, dashboard and API off, JSON access log; the web image reduced to a file server on :8080 (design D2). Tiers: K (config lint), X (headers present; the 21st sign-in request in a second from one address gets 429; TLS 1.1 refused on 443).
- [ ] 4.5 `scripts/server/audit.sh` (design D7 checklist) run daily by a timer writing a textfile metric, and `docs/runbooks/security-checklist.md` mapping each item to its check on both hosts. Tiers: K (shellcheck; audit against a fixture fails on each seeded miss), S (passes on staging).
- [ ] 4.6 `.github/workflows/security-scan.yml` (OQ-7): weekly, after each staging deploy, and callable by promotion; nmap TCP and UDP against `deploy/expected-ports.<env>.txt`, sslscan on 443/5061/5349, SIPp probes (anonymous OPTIONS/REGISTER/INVITE refused on 5061; no answer on 5060 from the runner); failure opens an `ops-alert` issue; never a live ban test. Tiers: K (workflow lint), X (green against staging; red when a test port is temporarily published, then closed).
- [ ] 4.7 **Slice-4 gate.** X: security scan green on staging; S: `audit.sh` green; A: the owner's live checks (console sign-in brute force from the owner's second address is banned and expires; SSH password refused); full I; `make quality`. Tier: S, X, A.

## 5. Slice: a real licence for releases

- [ ] 5.1 `api/cmd/licence-issue` (`keygen`, `sign`): offline, key from a local file, shares `licensing/domain` encoding, prints only the token; runbook `docs/runbooks/licence-issue.md`. Tier: U (a signed token verifies under the generated public key; no network import; the private key never printed).
- [ ] 5.2 Owner step (OQ-8): the owner generates the vendor key pair offline and gives the public key hex; `productionPublicKeyHex` is set; the existing dev and test flows still use their own keys. Tier: U (a token signed by the new key verifies in a release build; a dev-signed token is refused).
- [ ] 5.3 Release guard: `release`-tagged test failing on the placeholder key, run in the image job; the image job fails if `DEV_LICENCE_PUBKEY` is non-empty; "trusts exactly one key" run with the image's flags. Tiers: U, K (the job goes red when the placeholder is restored on a throwaway branch).
- [ ] 5.4 Staging licence per OQ-8 (recommended: vendor-issued, instance-bound, 90-day token in staging's host secrets) and its renewal reminder (an alert 14 days before expiry from the licence state metric). Tier: S (staging reports Licensed; the dev token is refused there).
- [ ] 5.5 **Slice-5 gate.** S: staging licensed by a vendor-issued token; K: release guard green; full U and I; `make quality`. Tier: S.

## 6. Slice: backups and a tested restore

- [ ] 6.1 `scripts/server/backup.sh` and its timer (02:30), per design D8 and OQ-4: both databases with `pg_dump -Fc` inside the Postgres container, secrets and env tarball, the recording volume when present, client-side encryption, off-host copy, retention 7 daily + 4 weekly, weekly `check`, success timestamp metric; called before every production deploy. Tiers: K (shellcheck; retention flags), S (a run on staging lands off-host; the provider's view shows no readable content).
- [ ] 6.2 `scripts/server/restore-verify.sh` weekly: latest snapshot into a scratch Postgres container, row counts compared with the dump's TOC, container removed, metric written. Tiers: K, S (passes on staging; a corrupted snapshot fails it).
- [ ] 6.3 `scripts/server/restore.sh` and `docs/runbooks/restore.md`: full restore onto a fresh host from the off-host repository with the owner's offline password and KEK copy. If `pbx-voicemail` has merged, the recording volume is restored and a voicemail plays; otherwise record that row as a follow-up task in `pbx-voicemail`'s change end. Tier: K.
- [ ] 6.4 **Slice-6 gate: the restore drill.** Owner step: a fresh throwaway host (staging rebuilt or a temporary CAX11) restored from the off-host backup using only the runbook and the owner's offline secrets; ready stack, a known user signs in, counts match; time recorded in the runbook as the drill date and RTO. Tier: S, A.

## 7. Slice: monitoring and alerting

- [ ] 7.1 App `/metrics` with `prometheus/client_golang` (TOOLSET §3): RPC counts and durations, failed sign-ins by reason, active calls by tenant and direction, readiness per dependency, outbox age; refused from outside the internal network; label check for personal data. Tiers: U (label allow-list), W (internal request served; a request with a public source address refused).
- [ ] 7.2 Call-quality telemetry (spike 0.4): pure `EstimateMOS` (HLD-07 §1.1, bounded 1.0–4.5) in `telephony/domain`; ACL turns RTCP reports into loss, jitter and MOS histograms by tenant and direction; unknown channels ignored. Tiers: U (clean call ≥ 4.0; 6 % loss + 160 ms jitter < 3.5; bounds), E (a rig call produces observations for a PJSIP and a WebRTC leg; owner consent for 1001).
- [ ] 7.3 Monitoring stack in the server compose (OQ-5): Prometheus, Alertmanager, node_exporter (textfile dir), blackbox_exporter, internal only; scrape config for app, node, CrowdSec, Traefik, blackbox (HTTPS readiness; TLS expiry on 443, 5061, 5349); Alertmanager mail through the SMTP relay (OQ-6) tagged by environment. Tiers: K (`promtool check config`, `amtool check-config`), S (targets up on staging).
- [ ] 7.4 Alert rules `deploy/monitoring/alerts.yml` (design D9 table, HLD-07 §5 subset) with `promtool test rules` unit tests for each. Tiers: K (rule tests), S (fault injection on staging: stop the app → AppNotReady mail; fake stale backup metric → BackupStale; 91 % disk on a test mount → DiskFilling).
- [ ] 7.5 `.github/workflows/prod-probe.yml` every 15 min (readiness, TLS expiry, Alertmanager Watchdog through a token-guarded path) and an `if: failure()` step on staging and production deploy workflows that opens or comments on an `ops-alert` issue naming environment, version and step. Tiers: K (workflow lint), X (probe green on staging; red and an issue opened when staging's app is stopped; a forced smoke failure on a test dispatch opens an issue).
- [ ] 7.6 **Slice-7 gate.** S/X: every alert in the table fired once on staging by fault injection and received by the owner (owner step for the inbox); full U, I, W; E for 7.2; `make quality`. Tier: S, X, A.

## 8. Slice: the production host and the promotion path

- [ ] 8.1 `scripts/server/deploy.sh <env> <tag>`: window check, drain gate (active channels to zero within 15 min, else abort; `force_window` input), pre-deploy backup on production, render, pull, `up -d` (unchanged services not recreated), smoke from the host, `DEPLOYED`/`PREVIOUS` written (design D10, OQ-10). Tiers: K (shellcheck; dry-run mode against a fixture prints the plan), S (a staging deploy with a live call waits, then proceeds when it ends).
- [ ] 8.2 `.github/workflows/production-deploy.yml`: on tag `v*`, tree match to a release-branch commit with staging images, `imagetools create` retag, security-scan job against staging, `production` environment approval, SSH deploy, outside smoke; staging workflow also runs on `release/*`. Tiers: K (workflow lint; tree-match script unit-tested with a fixture repo), X (a dry-run tag on a test environment stops at approval).
- [ ] 8.3 Owner step (OQ-1, OQ-2, OQ-6): create the production host with its Primary IP and DNS name; run `bootstrap.sh --env production`; create the GitHub `production` environment (required reviewer: owner; tags `v*` only) with `PROD_SSH_KEY`, `PROD_HOST`, `PROD_KNOWN_HOSTS`; place the licence token and SMTP credential in the host secrets. Verify: `audit.sh` passes on production; security scan against production green. Tier: P, X.
- [ ] 8.4 `scripts/server/rollback.sh` and `docs/runbooks/rollback.md` (design D11): previous tag; with a schema change, restore the pre-deploy dump first. Drill on staging for both paths, timed against 30 minutes (AC-09.4). Tiers: K, S.
- [ ] 8.5 Log hygiene: `scripts/check-workflow-hygiene.sh` in CI (no `set -x`, `env`, `printenv`, `docker compose config`, `pull_request_target` in workflows and `scripts/server/`), `::add-mask::` for derived values, remote commands print status lines only. Tier: K (red on a seeded violation, green on the tree).
- [ ] 8.6 `docs/runbooks/release.md`: the gitflow release steps of design D10, release checklist (staging smoke and scan green, upgrade notes and rollback path, drill ≤ 90 days, acceptance), upgrade-notes template (AC-09.6), the maintenance-window policy and the hotfix path. Verify: product-owner review.
- [ ] 8.7 **Slice-8 gate: first production release.** `release/0.x` → staging → `main` → tag → owner approval → production deploy in the window; P: smoke and `audit.sh` on production; X: security scan and external probe green on production; rollback drill once on production before any data (OQ-3); full tiers green on the release commit. Tier: P, X, A.

## 9. Change end

- [ ] 9.1 Full Go e2e; `make console-check`; the phone UATs `uat-auto`, `uat-placement` and `uat-inbound` (owner consent); `make quality`; `make coverage-ratchet`; security scan, `audit.sh` and the probe green on both hosts (qa-engineer).
- [ ] 9.2 Product-owner acceptance: a verdict per row of `acceptance.md` (AC-08.4, AC-08.5, AC-09.4, AC-09.6 and the operator journeys).
- [ ] 9.3 Docs: HLD-05 §4 and §5, HLD-06 §1, §2 and "Browser (WebRTC) transport, TLS and TURN", HLD-07 §2 and §5 as built (marking what stays planned); `core/conf.prod/README.md` rewritten for the templates; TOOLSET; D-108's follow-ups marked done; PROGRESS and HANDOFF; `make docs` and `openspec validate --specs --strict` (docs-steward).
- [ ] 9.4 `/opsx:archive` in the same branch; PR into `develop` reviewed by another agent; workboard claim removed after merge.
