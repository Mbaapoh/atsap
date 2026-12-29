# Runbook: rotate the engine secrets

`scripts/server/rotate-engine-secrets.sh` (prod-readiness task 1.6, design
D3 in `openspec/changes/prod-readiness/design.md`) gives a deployed stack new
engine secrets. Run it **quarterly**, and **at once** if a value may have
leaked. It recreates the app and may restart Asterisk, so calls in progress
end (LLD-01 §22). Run it in the maintenance window.

## What it rotates

| Secret file (`<stack>/secrets/`) | Used by |
|---|---|
| `ari_password` | ARI user `voipapp` (`ari.conf`), the app's `ARI_PASSWORD` |
| `ami_password` | AMI user `voipapp` (`manager.conf`), the app's `AMI_PASSWORD` |
| `engine_db_password` | role `asterisk_engine` (`res_pgsql.conf`) |
| `app_db_password` | role `atsapbx_app` (`DATABASE_URL`) |
| `worker_db_password` | role `atsap_outbox_worker` (`DATABASE_WORKER_URL`) |

It does **not** rotate `postgres_password` (the superuser that CDR and CEL
use). Compose passes that value to the postgres service, so changing it
recreates the database container. Slice 2 (OpenBao, design D14) covers it.

The script runs these steps in order. It holds the stack lock
(`<stack>/.stack.lock`) the whole time. `deploy.sh` takes the same lock and
waits up to 15 minutes for it.

1. Writes new values to `secrets/.rotation/` (0700, files 0600). It keeps
   the old values there too, for step 5.
2. Runs `ALTER ROLE` through `set-db-roles.sh`, the deploy's privileged
   stage. The superuser runs it inside the postgres container, and the
   values go in on stdin.
3. Swaps each secret file for its new value by a rename in the same
   directory.
4. Runs `render-engine-conf.sh`, which rewrites `engine-conf/` in place
   because each file is bind-mounted. Then runs `render-app-env.sh`, which
   replaces `.env` atomically, mode 0600.
5. Reloads Asterisk: `module reload res_pgsql.so`, `manager reload`,
   `module reload res_ari.so`. If ARI or AMI still refuses the new value, it
   restarts the engine once. Then ARI, AMI and the three roles must accept
   the new values and refuse the old ones.
6. Recreates the app on the image tag it runs now. Then waits for
   `https://<site>/readyz`.
7. Removes `secrets/.rotation/`, shredding the files first.

The script never prints a value or puts one on a command line, so its
output is safe in a public CI log. Do not undo that by hand: never `cat`
`.env` or `secrets/*` in a shared terminal, a ticket or a CI step.

## Before you start

- You need root SSH to the shared host (`ssh -i ~/.ssh/mbaapoh-hetzner-labs
  root@65.21.108.94`). The deploy users' keys only run the deploy gate, so
  the script runs as the deploy user through `sudo`. It refuses to run as
  root, because files it created as root would lock the deploy user out of
  its own stack.
- The stack must have been deployed from a bundle that carries
  `rotate-engine-secrets.sh`, that is, the first deploy after task 1.6.
  Check with `ls /opt/atsapbx/rotate-engine-secrets.sh`.
- **Staging:** add a staging lock row to `docs/WORKBOARD.md` (design D13),
  because a staging check and a deploy can collide.
- **Production:** get the owner's approval first (P tier). Announce the
  window, because calls in progress end.

| Environment | Stack directory | Run as |
|---|---|---|
| staging | `/opt/atsapbx` | `deploy` |
| production | `/opt/atsapbx-prod` | `deploy-prod` |

## Run it

On the host, as root:

```sh
# 1. Dry run: checks the preconditions, prints the plan, changes nothing.
sudo -u deploy bash /opt/atsapbx/rotate-engine-secrets.sh --env staging --dry-run

# 2. The rotation.
sudo -u deploy bash /opt/atsapbx/rotate-engine-secrets.sh --env staging
```

For production, use `sudo -u deploy-prod bash
/opt/atsapbx-prod/rotate-engine-secrets.sh --env production`. The script
refuses if `--env` does not match the stack's `host.env` (`/etc/atsapbx/<env>/host.env`, root's).

A good run ends with:

```text
old values refused: ARI, AMI, asterisk_engine, atsapbx_app, atsap_outbox_worker
== app restart
...
rotated 5 secrets on staging: ari_password ami_password engine_db_password app_db_password worker_db_password; app ready
```

The step-5 checks make one failed ARI login and one failed AMI login from
the postgres container's internal address. CrowdSec's `asterisk_bf` needs 6
failures in 10 s, so it does not react.

## When it stops

**Re-run the same command.** An interrupted run leaves `secrets/.rotation/`
behind. The next run reports "an interrupted rotation is pending" and
finishes the rotation with the same values instead of generating new ones.
Every step is safe to repeat. The dry run tells you whether a rotation is
pending ("reuse the pending values").

| Message | Meaning and what to do |
|---|---|
| `another rotation or a deploy holds .../.stack.lock` | A deploy or another rotation is running. Wait for it to end, then re-run. |
| `the <project> stack is not running` | Bring the stack up with a deploy first (`postgres`, `asterisk` and `app` must be running). |
| `ALTER ROLE ... failed` or `role ... does not authenticate` (from `set-db-roles.sh`) | The database did not take the new values. Nothing has been swapped yet, unless this is a resumed run. Re-run. |
| `ARI or AMI refuses the new value after an engine restart` | Check `docker logs --tail 50 <asterisk container>`. The rendered files can be compared by name only (`ls -l /opt/atsapbx/engine-conf`). Re-run after fixing. |
| `... still accepts the old value` | A reload did not take, or something else holds the old value. Re-run. If it persists, restart the stack with a deploy and re-run. |
| `readyz is not ready after the restart` | The secrets are already rotated. Look at `docker compose -p atsapbx -f docker-compose.server.yml -f docker-compose.openbao.yml --env-file .env --env-file /etc/atsapbx/staging/host.env logs --tail 100 app` (leave out `-f docker-compose.openbao.yml` on a stack with OpenBao off) (run from the stack directory as the deploy user). Then re-run, which repeats the restart and the checks. |

A deploy that runs while a rotation is pending prints a warning. It deploys
on the current secret files, which stay consistent. Re-run the rotation
afterwards to finish it.

## On a stack running from OpenBao (task 2.5)

Once a stack has been moved into OpenBao (`docs/runbooks/openbao-migrate.md`,
marker `/etc/atsapbx/<env>/openbao-migrated`), the same command works, with
these differences:

- It rotates **three** values: `ari_password`, `ami_password` and
  `engine_db_password`. The app's two database roles move to OpenBao's
  database engine in task 2.6.
- The current values come from the deploy's one-shot Agent, on tmpfs. The
  new ones go to `atsapbx/engine/{ari,ami,asterisk_engine}` as the AppRole
  `rotate` **before** `ALTER ROLE`. So if the run stops, a deploy (which
  sets every role from OpenBao) converges on the new values.
- No file is swapped. The engine configuration is re-rendered onto
  `/run/atsapbx/<env>/engine-conf`.
- After the engine checks, it restarts the app's Agent and waits for it to
  render the new values (its `.ready` marker changes), then recreates the
  app.
- The pending state is `/run/atsapbx/<env>/rotation` (tmpfs). If a reboot
  loses it half-way, deploy, then run the rotation again.

Extra messages:

| Message | Meaning and what to do |
|---|---|
| `the deploy's Agent failed to render the engine values` | OpenBao is sealed, the issuer token expired, or a KV entry is missing. Check `docker exec <openbao> bao status`, then re-run. |
| `the rotate role's login was refused` | The issuer token or the AppRole is misconfigured. Re-run `bao-configure.sh`. |
| `the app's Agent did not render the new values within 2 minutes` | OpenBao holds the new values. Check `docker logs --tail 50 <project>-openbao-agent-1`, then re-run or deploy. |

## S tier: check it on staging (task 1.6, at the gate)

Run this from the operator's machine, as root on the host. It needs the
staging lock row. It proves two things: the old ARI password is refused,
and the app is ready.

```sh
ssh -i ~/.ssh/mbaapoh-hetzner-labs root@65.21.108.94
cd /opt/atsapbx

# Keep the current ARI value in a root-only file, for the refusal check.
( umask 077; cp secrets/ari_password /root/ari.old )

sudo -u deploy bash /opt/atsapbx/rotate-engine-secrets.sh --env staging --dry-run
sudo -u deploy bash /opt/atsapbx/rotate-engine-secrets.sh --env staging

# ari_login <file>: the HTTP status ARI answers for voipapp with the file's
# value, asked from the postgres container (ARI is not published). The value
# goes in on stdin, never on a command line.
PG="$(docker ps -q --filter label=com.docker.compose.project=atsapbx --filter label=com.docker.compose.service=postgres)"
ari_login() {
  { printf 'voipapp:%s' "$(cat "$1")" | base64 -w0; echo; } | docker exec -i "$PG" sh -c '
    IFS= read -r c
    printf "GET /ari/asterisk/info HTTP/1.0\r\nHost: asterisk\r\nAuthorization: Basic %s\r\n\r\n" "$c" \
      | nc -w 5 asterisk 8088 | head -n 1'
}
ari_login /root/ari.old                   # expect: HTTP/1.1 401 Unauthorized
ari_login /opt/atsapbx/secrets/ari_password   # expect: HTTP/1.1 200 OK

curl -fsS https://atsap.uat.mbaapoh.com/readyz && echo ready   # expect: ready
shred -u /root/ari.old
```

Record the output in the change's `coverage.md`, without any value. The
script's own checks cover AMI and the three roles.

## Tests

- K (`make ops-check`): `shellcheck`; `scripts/server/test/rotate_test.sh`,
  which needs Docker. It runs both environments' stack layouts against a
  throwaway Postgres and a stand-in engine, and checks these things. The
  old values are refused and the new ones accepted. The files are rewritten
  0600 and `.env`'s other lines are kept. A dry run changes nothing. An
  interrupted run resumes with its values. A reload that does not take
  restarts the engine. A wrong `--env` and a held lock are refused. No value
  appears in the output or in any command line.
- With `CORE_IMAGE` set, `engine_load_test.sh` checks the real engine: a
  re-render in place, then `manager reload` and `module reload res_ari.so`,
  makes ARI and AMI accept the new values and refuse the old ones, through
  the same `nc` login the script makes.

## Rolling back to a deploy from before the host.env move

Since prod-readiness 1.7, `host.env` lives in `/etc/atsapbx/<env>/` and
bootstrap removes the copy in the stack directory. A `deploy.sh` from an
older SHA still reads the stack-directory copy, so before redeploying an
older SHA, as root: `install -m 0644 /etc/atsapbx/<env>/host.env
/opt/atsapbx/` (staging). Remove it again after rolling forward.
