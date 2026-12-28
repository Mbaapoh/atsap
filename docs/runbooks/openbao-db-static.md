# Runbook: hand the app's database passwords to OpenBao

Prod-readiness task 2.6 (design D14.4). Once per environment, on a stack
already running from OpenBao ([openbao-migrate.md](openbao-migrate.md)
done). Afterwards OpenBao's database engine owns the passwords of
`atsapbx_app` and `atsap_outbox_worker` (static roles) and rotates them
itself: every **24 h on staging**, every **168 h on production**.

- OpenBao logs in to Postgres as `atsap_bao_rotator` (LOGIN CREATEROLE,
  ADMIN OPTION on the two app roles and nothing else). Its password was
  rotated by OpenBao (`rotate-root`): no person knows it.
- The app's Agent renders each role's current password to
  `database_password` / `database_worker_password`. The app's pools read
  the file for every new connection. A connection refused with SQLSTATE
  28P01, in the second between OpenBao's `ALTER ROLE` and the Agent's
  re-render, makes the next connect wait (up to 60 s) for the file to
  change. Open connections are never affected: Postgres checks a password
  only when a connection opens.
- The deploy's privileged stage stops setting those two roles' passwords
  (`set-db-roles.sh --static-roles`). `asterisk_engine` stays in KV and
  is rotated in the window ([rotate-secrets.md](rotate-secrets.md)).

## Steps

Send the script with its helper, as root on the host (the same `tar | ssh`
line for every step; production asks for a root token at a hidden prompt,
staging generates one with the on-host unseal key; either way it is
revoked at the end):

```bash
step=--prepare   # then --enable, later --rotate-now
tar -czf - scripts/server/bao-db-static.sh scripts/server/bao-root.sh \
  | ssh root@<host> "rm -rf /root/atsapbx-bao && mkdir -m 0700 /root/atsapbx-bao &&
      tar -C /root/atsapbx-bao -xzf - && bash /root/atsapbx-bao/scripts/server/bao-db-static.sh --env staging $step"
```

1. **`--prepare`** writes a first password for `atsap_bao_rotator` into
   `atsapbx/deploy/postgres`. Nothing changes in Postgres yet.
2. **Deploy** (staging: re-run the last deploy from the Actions tab). Its
   log shows `role atsap_bao_rotator: created ...`.
3. **`--enable`**:
   - configures `database/config/atsapbx` with that login, then rotates
     its password (`rotate-root`) and removes the first one from KV;
   - creates the static roles `app` and `worker`, which rotate both
     passwords **at once**;
   - sets `atsapbx/app/database` to `source=static` and restarts the app's
     Agent, then waits for it to render the new passwords;
   - checks `/readyz`, that both roles accept OpenBao's passwords, and that
     the old ones are refused.

   Calls in progress are not affected. A request that needs a new database
   connection in the few seconds between the rotation and the Agent's
   restart waits for it, then succeeds.

Every step is safe to run again. `--enable` and `--rotate-now` take the
stack lock, so they never run during a deploy or an engine rotation.

**If `--enable` stops after `database/static-roles/...: created`**, re-run
it straight away: the passwords have rotated but the Agents still render
the old ones, so the app cannot open new database connections until the
switch completes. (Open connections keep working.)

## Check

```bash
ssh root@<host> "docker exec atsapbx-openbao-agent-1 /usr/bin/bao policy fmt /run/atsapbx/secrets/.ready && echo agent ok"
curl -fsS https://atsap.uat.mbaapoh.com/readyz && echo ready
```

The next deploy's log shows
`roles atsapbx_app atsap_outbox_worker: passwords owned by OpenBao`.

## Rotate now

A scheduled rotation needs nothing: the Agent re-reads a static credential
when its ttl says a rotation happened. A **forced** rotation (suspected
leak, the staging S test) is not seen by the Agent until that ttl runs out,
so it must be followed by an Agent restart. `--rotate-now` does both, then
checks the previous passwords are refused and the app ready. Never run
`bao write -f database/rotate-role/...` by hand without restarting
`<project>-openbao-agent-1` straight after.

## Known limit

Only the pool's own entry points (`Open`, `WithTenant`) retry a refused
connect. A repository using the raw pool, or the `/readyz` ping, can see
one failed connect if it opens a **new** connection in the second between
a rotation and the Agent's re-render; the next connect waits for the new
file. Idle pooled connections are reused first, so under normal load this
is rare. A forced rotation widens that window to the Agent restart (a few
seconds); run `--rotate-now` in a quiet period on production.

## When things go wrong

| Symptom | Meaning and what to do |
|---|---|
| `role atsap_bao_rotator missing` | The deploy after `--prepare` has not run. Deploy, then `--enable`. |
| `atsap_bao_rotator refuses its first password` | The role exists with another password (an earlier attempt). As the superuser: `ALTER ROLE atsap_bao_rotator PASSWORD NULL`, `DROP ROLE atsap_bao_rotator`, then `--prepare`, deploy, `--enable`. |
| App log `database password refused; waiting for the rotated one`, then `did not change` | The Agent did not re-render within 60 s (a forced rotation without a restart, or OpenBao sealed). Restart `<project>-openbao-agent-1`; check `bao status`. |
| Alert **SecretRotationFailed** (2.8) or OpenBao log `error rotating credential` | The scheduled rotation failed: the old password stays valid and nothing breaks. Check `docker logs <project>-openbao-1` for the reason (Postgres down, rotator role changed). |
| Postgres restored onto an empty volume | Roles are cluster-wide and not in a per-database dump, so `atsap_bao_rotator` is gone and OpenBao can no longer rotate. The restore runbook (task 7.3) re-creates it: `--prepare` (it writes a new first password once `database/config/atsapbx` is deleted), deploy, `--enable`, then `--rotate-now` (the static roles already exist, so `--enable` does not rotate them). |
