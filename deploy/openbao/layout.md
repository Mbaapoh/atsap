# OpenBao secret layout (contract, prod-readiness task 2.0c)

Frozen before tasks 2.2–2.8 (design D14). Changing a path, a field or a
policy after this point is a contract change: update this file, the
policy in `policies/`, `scripts/server/test/bao_policy_test.sh` and the
"Contract notes (2.0c)" in the change's `design.md` together.

## Environments

Each environment (staging, production) has **its own OpenBao server**
(D14.1), so the layout is the same on both and paths carry **no
environment segment**: a staging token can never name a production path
because it is issued by another server. The policy files are therefore
the same files in both environments. What differs per environment is
configuration, not layout: unseal (OQ-12 production, OQ-12b staging) and
the database static-role `rotation_period` (168 h production, 24 h
staging).

## Mounts

| Mount | Engine | Holds |
|---|---|---|
| `atsapbx/` | KV version 2 | static values (below) |
| `database/` | database | static roles `app` (`atsapbx_app`) and `worker` (`atsap_outbox_worker`), connection `atsapbx` as `atsap_bao_rotator` |
| `transit/` | Transit | key `atsapbx-storage-kek` (`aes256-gcm96`, not exportable, no plaintext backup, deletion not allowed) |
| `auth/approle/` | AppRole | roles `app`, `deploy`, `rotate`, `backup`, `coturn`, `alerting` |

## KV v2 values under `atsapbx/`

One KV entry per secret; the API path is `atsapbx/data/<path>`. Field
names are lower case. Every value is generated, never typed by a person,
except third-party credentials (SMTP, Google, licence) that the owner
enters once.

| Path | Fields | Slice-1 source / env variable | Readers | Writer |
|---|---|---|---|---|
| `app/jwt` | `private_key`, `previous_keys` | `.env` `ATSAPBX_JWT_KEY`, `ATSAPBX_JWT_PREVIOUS_KEYS` | app | migration (2.4); owner via ceremony |
| `app/smtp` | `user`, `password` | `ATSAPBX_SMTP_USER`, `ATSAPBX_SMTP_PASSWORD` | app | owner |
| `app/google_oidc` | `client_secret` | `GOOGLE_OIDC_CLIENT_SECRET` | app | owner |
| `app/licence` | `token` | `ATSAPBX_LICENSE_TOKEN` | app | owner |
| `app/media_signing` | `key` | `.env` `ATSAPBX_MEDIA_SIGNING_KEY` | app | migration (2.4 / `bao-migrate-secrets.sh --add-missing`); owner |
| `app/database` | `app_password`, `worker_password`; after the switch only `source` = `static` | `secrets/app_db_password`, `secrets/worker_db_password` | app, deploy | migration (2.4); `bao-db-static.sh --enable` (2.6) replaces the passwords with `source=static`, which points both Agents at `database/static-creds/*` |
| `engine/ari` | `password` | `secrets/ari_password` (`ARI_PASSWORD`) | app, deploy | rotate |
| `engine/ami` | `password` | `secrets/ami_password` (`AMI_PASSWORD`) | app, deploy | rotate |
| `engine/asterisk_engine` | `password` | `secrets/engine_db_password` | deploy | rotate |
| `coturn/turn` | `static_auth_secret` | `TURN_SHARED_SECRET` (slice 4) | app, deploy, coturn | owner / rotate later |
| `alerting/smtp` | `user`, `password` | Alertmanager's send-only credential (2.8) | deploy, alerting | owner |
| `backup/repository` | `password` | backup repository password (D8; also kept offline) | backup | owner |
| `deploy/postgres` | `password`; `bao_rotator_password` only between `bao-db-static.sh --prepare` and `--enable` | `secrets/postgres_password` (`POSTGRES_PASSWORD`) | deploy | migration; 2.6 (the rotator's first password, removed once `rotate-root` replaced it) |

ARI, AMI and the TURN secret have **one** entry each, read by both sides
(engine and app; coturn and app), rather than a copy under `app/`: a
rotation writes one place, so the two sides can never drift.

Non-secret settings (usernames such as `voipapp`, hosts, ports) stay in
the environment files; they are not in OpenBao.

## Other paths a consumer touches

| Path | Capability | Consumer |
|---|---|---|
| `database/static-creds/app`, `database/static-creds/worker` | read | app |
| `transit/encrypt/atsapbx-storage-kek`, `transit/decrypt/…`, `transit/rewrap/…` | update | app |
| `transit/keys/atsapbx-storage-kek` | read (versions, `min_decryption_version`) | app |
| `sys/storage/raft/snapshot` | read | backup |
| `auth/approle/role/<role>/secret-id` | update, response-wrapped only (wrap TTL ≤ 120 s) | issuer |
| `auth/approle/role/<role>/secret-id-accessor/destroy` | update | issuer |
| `auth/approle/role/<role>/role-id` | read (not secret) | issuer |

Rotating the Transit key (`transit/keys/atsapbx-storage-kek/rotate`),
raising `min_decryption_version` and every other `sys/` or `auth/`
configuration path belong to **no** consumer policy: they need a root
token generated with the owner's shares (D14.2 ceremony).

## Files the app's Agent renders (app-secrets tmpfs)

The app reads them through the `<NAME>_FILE` convention
(`api/internal/config`: the file wins, one trailing newline dropped,
`NAME` and `NAME_FILE` both set stops start-up, an unreadable file stops
it naming the variable and path). Directory in the app container:
`/run/atsapbx/secrets/` (the `app-secrets` tmpfs volume, files `0400`).

| Variable | File | From |
|---|---|---|
| `ATSAPBX_JWT_KEY_FILE` | `jwt_key` | `app/jwt` `private_key` |
| `ATSAPBX_JWT_PREVIOUS_KEYS_FILE` | `jwt_previous_keys` | `app/jwt` `previous_keys` |
| `ATSAPBX_SMTP_USER_FILE`, `ATSAPBX_SMTP_PASSWORD_FILE` | `smtp_user`, `smtp_password` | `app/smtp` |
| `GOOGLE_OIDC_CLIENT_SECRET_FILE` | `google_oidc_client_secret` | `app/google_oidc` |
| `ATSAPBX_LICENSE_TOKEN_FILE` | `licence_token` | `app/licence` |
| `ATSAPBX_MEDIA_SIGNING_KEY_FILE` | `media_signing_key` | `app/media_signing` `key` |
| `ARI_PASSWORD_FILE` | `ari_password` | `engine/ari` |
| `AMI_PASSWORD_FILE` | `ami_password` | `engine/ami` |
| `TURN_SHARED_SECRET_FILE` | `turn_shared_secret` | `coturn/turn` (slice 4) |
| `DATABASE_PASSWORD_FILE` | `database_password` | `app/database` `app_password`, or `database/static-creds/app` once `app/database` says `source=static` (2.6) |
| `DATABASE_WORKER_PASSWORD_FILE` | `database_worker_password` | `app/database` `worker_password`, or `database/static-creds/worker` once `source=static` (2.6) |

With `DATABASE_PASSWORD_FILE` set, `DATABASE_URL` names the user but no
password (`postgres://atsapbx_app@postgres:5432/atsapbx?sslmode=disable`);
a URL with a password plus the file stops start-up.

`GOOGLE_OIDC_CLIENT_SECRET_FILE` is not read at start-up and may be
missing then: the Google client reads it on use (a 5 s cache) and
rebuilds itself when the file's modification time or size changes, so a
secret rendered after the app starts, or rotated, turns Google on without
a restart. Until then sign-in options report Google off. The Agent's API
proxy socket is `/run/atsapbx/secrets/agent.sock` (Transit calls, 2.7).

## Policy rules (checked by `scripts/server/test/bao_policy_test.sh`)

- One policy per consumer in `policies/`: `app`, `deploy`, `rotate`,
  `backup`, `issuer`, `coturn`, `alerting`.
- **No glob** (`*` or `+`) in any policy path: every path that holds a
  value is named exactly, so a new secret is readable by nobody until a
  policy names it.
- Deny by default: nothing is granted that is not listed; no `list` on a
  mount root, no `sudo`, no `sys/` path except the backup's snapshot.
- `bao policy fmt` leaves every file unchanged.
