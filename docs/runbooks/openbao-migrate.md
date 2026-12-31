# Runbook: move a stack's secrets into OpenBao

Prod-readiness tasks 2.4 and 2.5 (design D14.5 in
`openspec/changes/prod-readiness/design.md`). You do this once per
environment, after OpenBao is initialised and configured (`bao-init.sh`,
`bao-configure.sh`). Afterwards the stack runs from OpenBao:

- the app's OpenBao Agent renders the app's secrets onto a tmpfs volume,
  and the app reads them through `*_FILE`;
- every deploy runs a one-shot Agent that renders the engine and database
  values onto `/run/atsapbx/<env>/` (tmpfs) and shreds them at the end;
- the engine configuration lives on `/run/atsapbx/<env>/engine-conf`, so
  no rendered engine file survives a reboot;
- `<stack>/secrets/`, `<stack>/engine-conf/` and the secret lines of
  `.env` are shredded by the first deploy that becomes ready.

The values are copied **unchanged**. Signed-in sessions survive (same JWT
key), and the only interruption is an ordinary deploy's app restart. That
deploy also recreates the postgres container once, without the superuser
password in its environment.

## Before you start

1. The stack is deployed from a commit that has `bao-agent.sh` and
   `docker-compose.openbao-agent.yml` in its bundle.
2. Re-run the bootstrap as root, so the tmpfs run directory and the
   secret_id timer exist:

   ```bash
   sudo bash scripts/server/bootstrap.sh --env staging   # or production
   ls -ld /run/atsapbx/staging /run/atsapbx/staging/app-agent /run/atsapbx/staging/engine-conf
   ```

3. OpenBao is unsealed, and no secret rotation is pending
   (`<stack>/secrets/.rotation` does not exist).

## Migrate

From your checkout, as root on the host (the same `tar | ssh` line as
`bao-configure.sh`):

```bash
tar -czf - scripts/server/bao-migrate-secrets.sh scripts/server/bao-root.sh \
  | ssh root@<host> 'rm -rf /root/atsapbx-bao && mkdir -m 0700 /root/atsapbx-bao &&
      tar -C /root/atsapbx-bao -xzf - && bash /root/atsapbx-bao/scripts/server/bao-migrate-secrets.sh --env staging'
```

- **staging** generates a root token with the on-host unseal key.
- **production** asks for a root token at a hidden prompt. Generate it
  first with 2 of the 3 shares (`bao operator generate-root`).

Either way the token is revoked at the end. The script prints one line per
KV entry (`written` or `unchanged`) and never a value. It refuses, without
writing anything, if an entry already holds other values, or if `.env`
and `secrets/` disagree (a rotation stopped half-way). It finishes by
writing `/etc/atsapbx/<env>/openbao-migrated`.

It is safe to run again: equal entries are left alone.

## Adding a new generated secret to an already-migrated stack

When a release adds a new generated KV entry (for example `app/media_signing`
from `pbx-voicemail` 4.4) to a stack whose `secrets/` directory was already
shredded, seed the missing entry before deploying so the app's OpenBao Agent
can render it and become healthy:

```bash
tar -czf - scripts/server/bao-migrate-secrets.sh scripts/server/bao-root.sh \
  | ssh root@<host> 'rm -rf /root/atsapbx-bao && mkdir -m 0700 /root/atsapbx-bao &&
      tar -C /root/atsapbx-bao -xzf - && bash /root/atsapbx-bao/scripts/server/bao-migrate-secrets.sh --env staging --add-missing'
```

Existing KV entries are never modified; any absent generated entry is written
once with a fresh `openssl rand` value (nothing printed), and running the
command again leaves it unchanged.

`deploy.sh` recreates `openbao-agent` whenever `openbao/agent/app.hcl` changes
(via the `atsapbx.agent-config-sha` label) and verifies `.ready` contains
every template entry before `set-db-roles` or replacing `app`, so a missing
KV entry fails while the old app keeps serving.

## Switch

Run the next deploy as usual (merge to `develop` for staging). Its log
shows `secrets from OpenBao`, then `secrets/ shredded` and `engine-conf/
shredded` after `/readyz` is ready. If `/readyz` never becomes ready, the
plain files stay, and a redeploy of the previous release can still read
them, as long as you also remove the marker first:

```bash
sudo rm /etc/atsapbx/staging/openbao-migrated   # rollback only, before the files are shredded
```

## Check

```bash
# audit.sh is not in the deploy bundle: send it like the other owner scripts.
tar -czf - scripts/server/audit.sh \
  | ssh root@<host> 'rm -rf /root/atsapbx-audit && mkdir -m 0700 /root/atsapbx-audit &&
      tar -C /root/atsapbx-audit -xzf - && bash /root/atsapbx-audit/scripts/server/audit.sh --env staging'
# expect: audit: ok (staging): ..., no_plain_secrets_on_disk
ssh root@<host> "docker ps --format '{{.Names}} {{.Status}}' | grep openbao-agent"   # (healthy)
curl -fsS https://atsap.uat.mbaapoh.com/readyz && echo ready
```

You stay signed in to the console through the switch.

## After a reboot

`/run` is empty after a reboot, and staging's unsealer unseals OpenBao. The
secret_id timer refills `app-agent/` 3 minutes after boot, and the app's
Agent then logs in again. Asterisk does not start until a deploy renders
`engine-conf/` again. Redeploy the running tag from the Actions tab ("Re-run
jobs"). On production, unseal with the shares first.

## Restoring postgres onto an empty volume

After the switch no compose file passes `POSTGRES_PASSWORD`, so a postgres
container started on an **empty** data volume stops at initdb. Before such
a restore, render the deploy values (`bash bao-agent.sh render-deploy --env
<env>` as the deploy user prints the directory) and start postgres once
with `POSTGRES_PASSWORD="$(cat <dir>/postgres_password)"` in the
environment; shred the directory afterwards (`bash bao-agent.sh
shred-deploy --env <env>`). A volume that already holds a cluster needs nothing.
