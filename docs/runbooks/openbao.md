# Runbook: OpenBao (operations)

Prod-readiness task 2.8 (design D14, failure modes D14.8). One OpenBao
server per environment, in the server compose, on the internal `secrets`
network only. Related runbooks:

- [openbao-migrate.md](openbao-migrate.md): moving a stack's files into OpenBao (once);
- [openbao-db-static.md](openbao-db-static.md): the app's database passwords, static roles, "rotate now";
- [rotate-secrets.md](rotate-secrets.md): ARI, AMI and `asterisk_engine` in the window.

Containers are `<project>-openbao-1`, `<project>-openbao-agent-1` (the
app's Agent) and, on staging only, `<project>-openbao-unsealer-1`.
`<project>` is `atsapbx` (staging) or `atsapbx-prod`. Run `bao` inside the
server container:

```bash
ssh root@<host>
docker exec atsapbx-openbao-1 bao status        # Sealed, Initialized, Version
```

## Running without OpenBao (self-hosted installs)

OpenBao is on for AtsaPBX's own staging and production. A partner running
AtsaPBX on their own servers may switch it off (D-110). Choose before the
stack is migrated to OpenBao. A migrated stack refuses to switch off,
because its secrets exist only in OpenBao.

```bash
# on the host, as root, once; later bootstrap runs keep the choice
OPENBAO=off bash bootstrap.sh --env production
```

With OpenBao off:

- `bootstrap.sh` sets up no OpenBao host side (internal CA, TLS, audit
  directory, run directory, timers) and disables those timers if an
  earlier run installed them. host.env gets `OPENBAO=off`.
- `deploy.sh` and `rotate-engine-secrets.sh` leave out
  `docker-compose.openbao.yml`, so no OpenBao container runs. Containers
  left from an earlier run are removed as orphans; their data volume is
  kept.
- `bao-migrate-secrets.sh`, `bao-init.sh`, `bao-configure.sh` and
  `bao-db-static.sh` refuse to run.
- The secrets stay in files on the host that only the stack's deploy user
  and root can read (`secrets/`, `.env`, `engine-conf/`; the audit checks
  their modes), as before slice 2. Switching off leaves the OpenBao
  logrotate file and the disabled timer units in place; they do nothing. The audit reports
  `secrets: plain (OpenBao off, D-110)` and does not fail for it.

What you give up:

- a stolen disk, snapshot or backup exposes the secrets;
- the database passwords change only when you run the rotation script
  (no static roles rotated by OpenBao);
- there is no audit log of secret reads.

In return there is nothing to unseal after a reboot and no key shares to
keep. To switch OpenBao on later, run `OPENBAO=on bash bootstrap.sh --env
<env>`, deploy once (the OpenBao server starts), initialise and configure it
(`bao-init.sh`, `bao-configure.sh`), then follow
[openbao-migrate.md](openbao-migrate.md).

## What keeps working while OpenBao is sealed or down

| Situation | Calls | Console / app | Engine |
|---|---|---|---|
| Sealed or down while the stack runs | continue | keeps serving with the secrets and database connections it holds; `/readyz` stays **ready** and shows `"openbao":"degraded"` | unaffected |
| The app or its Agent recreated while sealed (a deploy) | ended by the restart | starts but stays **not-ready** (`/readyz` 503, `"secrets":"waiting"`): the Agent cannot log in and renders no file, and the app waits for its `.ready` file. It comes back by itself once OpenBao is unsealed and the Agent logs in again (the Agent retries with a growing pause, up to about 5 minutes after a long seal; `docker restart <project>-openbao-agent-1` makes it retry at once). A deploy run while sealed fails early, at its own secret rendering, and recreates nothing | unaffected |
| Host reboot | ended | production: blocked until you unseal **and** redeploy. Staging: unseals itself, the app comes back by itself, Asterisk waits for a redeploy | blocked until a deploy re-renders its config |
| A scheduled database rotation while sealed | continue | the password does not change while sealed, so new connections still work | unaffected |

The Agent's token lasts at most 24 h. If OpenBao stays sealed longer, the
files keep their last values, and the Agent logs in again once unsealed.

## Unseal

**Staging** unseals itself: `openbao-unsealer` reads the one key share on
the host (root-only) every 10 s and unseals whenever it finds the server
sealed. To keep staging sealed on purpose (a drill), stop it first:
`docker stop atsapbx-openbao-unsealer-1`; `docker start` it to unseal.

**Production** has 3 Shamir shares, threshold 2, held by you (never on a
server, in a backup or in GitHub). After any restart of the server
(reboot, OOM, image change) it stays sealed until you enter 2 shares:

```bash
ssh root@<host>
docker exec -it atsapbx-prod-openbao-1 bao operator unseal   # share 1 (input hidden)
docker exec -it atsapbx-prod-openbao-1 bao operator unseal   # share 2
docker exec atsapbx-prod-openbao-1 bao status | grep Sealed  # false
```

Then:

- if the stack was running when it sealed: nothing else. The app's Agent
  logs in again by itself, and `/readyz` shows `"openbao":"ok"` within a
  minute;
- if the app was recreated while sealed: nothing else either. It was
  waiting for its files and starts once the Agent renders them. Re-run the
  failed deploy afterwards so it finishes its own steps;
- after a **reboot**: redeploy the running tag (production-deploy
  workflow, same tag; staging: "Re-run jobs" on the last staging deploy).
  The app comes back by itself, but only the deploy re-renders the engine
  configuration that Asterisk needs.

## Reissue `secret_id`s

The app's Agent logs in with an AppRole `secret_id` that the host timer
`atsapbx-<env>-bao-app-secret-id.timer` renews daily (04:41) and 3 minutes
after boot. Each deploy mints one-use `secret_id`s for itself. Both use the
**issuer token** in `<stack>/openbao/issuer.token`, renewed every 12 h by
`atsapbx-<env>-bao-issuer-renew.timer` (72 h period).

| Symptom | Fix |
|---|---|
| Agent log `no known role ID`, or a login refused (`invalid role or secret ID`, `permission denied`) | Staging: `sudo -u deploy bash /opt/atsapbx/bao-agent.sh app-secret-id --env staging`, then `docker restart atsapbx-openbao-agent-1`. Production: `sudo -u deploy-prod bash /opt/atsapbx-prod/bao-agent.sh app-secret-id --env production`, then `docker restart atsapbx-prod-openbao-agent-1`. |
| `bao-agent: ... issuer token` errors, or the timers fail | The issuer token expired (OpenBao sealed for more than 72 h). Re-run `bao-configure.sh --env <env>` with a root token (ceremony below): it writes a new issuer token. Then run the line above. |
| `systemctl list-timers \| grep atsapbx` lacks a timer | Re-run `bootstrap.sh --env <env>` as root. |

## Root token ceremony

No root token exists between operations: every script that needs one
revokes it at the end. To get one (a configuration change, a policy
update, a rekey, a recovery):

```bash
docker exec -it atsapbx-prod-openbao-1 bao operator generate-root -init      # prints a nonce and an OTP
docker exec -it atsapbx-prod-openbao-1 bao operator generate-root -nonce=<nonce>     # share 1
docker exec -it atsapbx-prod-openbao-1 bao operator generate-root -nonce=<nonce>     # share 2: prints an encoded token
docker exec -it atsapbx-prod-openbao-1 bao operator generate-root -decode=<encoded> -otp=<otp>
```

Use the token for the task: paste it at an owner script's hidden prompt,
or, for a command of your own, read it into the shell without echo or
history and pass it through the environment:

```bash
read -rsp 'Root token: ' BAO_TOKEN; echo; export BAO_TOKEN
docker exec -e BAO_TOKEN atsapbx-prod-openbao-1 bao <command>
```

Then make sure it is gone: the owner scripts revoke it; otherwise
`docker exec -e BAO_TOKEN atsapbx-prod-openbao-1 bao token revoke -self; unset BAO_TOKEN`.
Cancel a started attempt with
`docker exec atsapbx-prod-openbao-1 bao operator generate-root -cancel`.
On staging the owner scripts generate their own root token with the
on-host share.

## Transit key rotation and rewrap

The recording store's key-encryption key is `transit/keys/atsapbx-storage-kek`
(`aes256-gcm96`, not exportable, not deletable). Rotating it adds a new
version; old wrapped keys still decrypt.

```bash
# BAO_TOKEN read as in the ceremony above
docker exec -e BAO_TOKEN atsapbx-prod-openbao-1 bao write -f transit/keys/atsapbx-storage-kek/rotate
```

Rewrapping the stored tenant keys onto the newest version, and raising
`min_decryption_version` afterwards, are app operations (task 2.7); until
they ship, rotate only on a suspected compromise and do not raise
`min_decryption_version`.

## Static database roles

Scheduled rotation is automatic (24 h staging, 168 h production). For a
forced rotation, the first switch, and failures, see
[openbao-db-static.md](openbao-db-static.md).

## Share custody and replacement (production)

The three shares live apart: your password manager, an offline copy
(paper or encrypted USB) in another place, and a third custodian or safe.
If one is lost or may be exposed, **rekey**. Rekey is authenticated on
this server (`deploy/openbao/openbao.hcl`), so first get a root token
(ceremony above, which uses 2 current shares) and read it into
`BAO_TOKEN`. With `-verify`, the old shares stay valid until two of the
new ones have been entered back, so a mistyped or lost new share cannot
lock you out:

```bash
docker exec -it -e BAO_TOKEN atsapbx-prod-openbao-1 bao operator rekey -init -key-shares=3 -key-threshold=2 -verify
docker exec -it -e BAO_TOKEN atsapbx-prod-openbao-1 bao operator rekey -nonce=<nonce>   # current share 1
docker exec -it -e BAO_TOKEN atsapbx-prod-openbao-1 bao operator rekey -nonce=<nonce>   # current share 2: prints 3 new shares and a verification nonce
docker exec -it -e BAO_TOKEN atsapbx-prod-openbao-1 bao operator rekey -verify -nonce=<verification nonce>   # new share 1
docker exec -it -e BAO_TOKEN atsapbx-prod-openbao-1 bao operator rekey -verify -nonce=<verification nonce>   # new share 2: the new shares take effect
docker exec -e BAO_TOKEN atsapbx-prod-openbao-1 bao token revoke -self; unset BAO_TOKEN
```

Store the new shares as above at once and destroy the old ones. Do a
seal-and-unseal with two new shares in the window to prove them. Staging
has one share on the host by design (OQ-12b) and needs no custody.

## Checks

```bash
docker exec atsapbx-openbao-1 bao status | grep -E 'Sealed|Initialized'
curl -fsS https://atsap.uat.mbaapoh.com/readyz    # "openbao":"ok" when healthy, "degraded" when sealed
docker ps --format '{{.Names}} {{.Status}}' | grep openbao
```
