#!/usr/bin/env bash
# Hands the app's two database roles to OpenBao's database engine (static
# roles: prod-readiness task 2.6, design D14.4). An owner step, as root on
# the host, on a stack already running from OpenBao (bao-migrate-secrets.sh
# done), from the owner's checkout:
#
#   tar -czf - scripts/server/bao-db-static.sh scripts/server/bao-root.sh \
#     | ssh root@<host> 'rm -rf /root/atsapbx-bao && mkdir -m 0700 /root/atsapbx-bao &&
#         tar -C /root/atsapbx-bao -xzf - && bash /root/atsapbx-bao/scripts/server/bao-db-static.sh --env staging --prepare'
#
# Three steps (docs/runbooks/openbao-db-static.md):
#
#   --prepare     puts a first password for OpenBao's own login,
#                 atsap_bao_rotator, in atsapbx/deploy/postgres. The next
#                 deploy's privileged stage (set-db-roles.sh) creates the
#                 role with it: LOGIN CREATEROLE, ADMIN OPTION on
#                 atsapbx_app and atsap_outbox_worker only (D-101: roles
#                 come from the installer).
#   --enable      after that deploy: configures database/config/atsapbx
#                 with that login, rotates its password (rotate-root: no
#                 person knows it any more) and removes the first one from
#                 KV; creates the static roles app and worker (rotation
#                 every 24 h on staging, 168 h on production), which rotate
#                 both passwords at once; switches atsapbx/app/database to
#                 source=static, so both Agents read database/static-creds;
#                 restarts the app's Agent and waits for it to render. The
#                 app's pools re-read the files per new connection and wait
#                 out the second in between (SQLSTATE 28P01, D14.4). Then
#                 checks the old passwords are refused and the app ready.
#   --rotate-now  forces a rotation of both roles (the staging S test and
#                 the runbook's "rotate now"): rotate-role, then the app's
#                 Agent restarted, since an Agent sees a forced rotation
#                 only when the ttl it last read runs out (SPIKE-PR4).
#
# Each step is idempotent. A root token is needed (bao-root.sh, sent with
# this script); it is revoked at the end. Nothing here prints a password:
# values travel on stdin or in the environment of docker exec/run.
#
# For the K tests (no host.env): BAO_CONTAINER, BAO_PG_CONTAINER,
# BAO_AGENT_CONTAINER, BAO_NETWORK, BAO_STACK_DIR, BAO_SITE (empty: no
# /readyz check) and BAO_DB_HOST replace what --env reads; ATSAPBX_ETC_DIR
# replaces /etc/atsapbx; BAO_ADDR, if set, is passed into the container.
set -euo pipefail

USAGE="usage: bao-db-static.sh --env staging|production --prepare|--enable|--rotate-now [--keep-root-token]"
ENV_NAME="" STEP="" KEEP_ROOT=0
while [ $# -gt 0 ]; do
  case "$1" in
    --env) ENV_NAME="${2:-}"; shift 2 || { echo "$USAGE" >&2; exit 2; } ;;
    --prepare | --enable | --rotate-now) STEP="${1#--}"; shift ;;
    --keep-root-token) KEEP_ROOT=1; shift ;;
    *) echo "$USAGE" >&2; exit 2 ;;
  esac
done
case "$ENV_NAME" in staging | production) ;; *) echo "$USAGE" >&2; exit 2 ;; esac
[ -n "$STEP" ] || { echo "$USAGE" >&2; exit 2; }

die() { echo "bao-db-static: $*" >&2; exit 1; }

ROTATOR=atsap_bao_rotator DB_NAME=atsapbx CONN=atsapbx
declare -A PG_ROLE=([app]=atsapbx_app [worker]=atsap_outbox_worker)
PERIOD=168h
[ "$ENV_NAME" = production ] || PERIOD=24h

CTR="${BAO_CONTAINER:-}" PG_CTR="${BAO_PG_CONTAINER:-}" AGENT_CTR="${BAO_AGENT_CONTAINER:-}"
NETWORK="${BAO_NETWORK:-}" STACK_DIR="${BAO_STACK_DIR:-}" SITE="${BAO_SITE-}" DB_HOST="${BAO_DB_HOST:-postgres}"
KEY_FILE=""
ETC_ENV_DIR="${ATSAPBX_ETC_DIR:-/etc/atsapbx}/${ENV_NAME}"
HOST_ENV="${ETC_ENV_DIR}/host.env"
# OpenBao off for this stack (D-110): refused on every path, overrides or not.
if [ -f "$HOST_ENV" ] && grep -qx 'OPENBAO=off' "$HOST_ENV"; then
  die "refused: OpenBao is off for this stack (host.env OPENBAO=off, D-110)"
fi
if [ -f "$HOST_ENV" ]; then
  hostenv() { awk -v k="$1" 'index($0, k "=") == 1 { v = substr($0, length(k) + 2) } END { print v }' "$HOST_ENV"; }
  PROJECT="$(hostenv COMPOSE_PROJECT_NAME)"
  service() { docker ps -q --filter "label=com.docker.compose.project=$PROJECT" --filter "label=com.docker.compose.service=$1"; }
  : "${CTR:=$(service openbao)}" "${PG_CTR:=$(service postgres)}" "${AGENT_CTR:=$(service openbao-agent)}"
  : "${NETWORK:=${PROJECT}_secrets}" "${STACK_DIR:=$(hostenv STACK_DIR)}"
  [ -n "${BAO_SITE+x}" ] || SITE="$(hostenv SITE_ADDRESS)"
  [ "$ENV_NAME" != staging ] || [ -z "$(hostenv OPENBAO_UNSEAL_DIR)" ] || KEY_FILE="$(hostenv OPENBAO_UNSEAL_DIR)/unseal.key"
fi
[ -n "$CTR" ] || die "no OpenBao container (--env, or BAO_CONTAINER)"
[ -n "$PG_CTR" ] || die "no postgres container (--env, or BAO_PG_CONTAINER)"
[ -n "$NETWORK" ] || die "no secrets network (--env, or BAO_NETWORK)"
[ -n "$STACK_DIR" ] && [ -f "$STACK_DIR/.env" ] || die "no stack .env (--env, or BAO_STACK_DIR)"
[ -f "${ETC_ENV_DIR}/openbao-migrated" ] || die "the stack is not running from OpenBao yet: run bao-migrate-secrets.sh and deploy first"
PG_SUPER="$(awk 'index($0, "POSTGRES_USER=") == 1 { v = substr($0, 15) } END { print v }' "$STACK_DIR/.env")"
[[ "$PG_SUPER" =~ ^[a-z_][a-z0-9_]{0,62}$ ]] || die "no valid POSTGRES_USER in ${STACK_DIR}/.env"
PG_IMAGE="$(docker inspect --format '{{.Config.Image}}' "$PG_CTR")"

# shellcheck source=scripts/server/bao-root.sh
. "$(dirname "${BASH_SOURCE[0]}")/bao-root.sh"
bao_require_unsealed
bao_root_acquire
trap bao_root_revoke EXIT

# --- helpers ---------------------------------------------------------------

exists() { bao read -format=json "$1" >/dev/null 2>&1; }
su_sql() { docker exec -i "$PG_CTR" psql -X -q -At -v ON_ERROR_STOP=1 -U "$PG_SUPER" -d postgres; }
role_exists() { [ "$(printf "select 1 from pg_roles where rolname = '%s';\n" "$1" | su_sql)" = 1 ]; }

# login <role> <password>: a password login from a client container on the
# secrets network, as OpenBao connects (the server trusts its own loopback,
# which would prove nothing).
login() {
  printf '%s\n' "$2" | docker run --rm -i --network "$NETWORK" --read-only --cap-drop ALL \
    --security-opt no-new-privileges:true -e PGCONNECT_TIMEOUT=5 --entrypoint sh "$PG_IMAGE" -c '
      IFS= read -r PGPASSWORD; export PGPASSWORD
      exec psql -X -w -At -h "$1" -U "$2" -d "$3" -c "select 1"' sh "$DB_HOST" "$1" "$DB_NAME" >/dev/null 2>&1
}

# refused <role> <password>: true only when Postgres itself refuses the
# password (28P01), never on a network or container failure, which must
# not count as proof that a password stopped working.
refused() {
  local err
  err="$(printf '%s\n' "$2" | docker run --rm -i --network "$NETWORK" --read-only --cap-drop ALL \
    --security-opt no-new-privileges:true -e PGCONNECT_TIMEOUT=5 --entrypoint sh "$PG_IMAGE" -c '
      IFS= read -r PGPASSWORD; export PGPASSWORD
      exec psql -X -w -At -h "$1" -U "$2" -d "$3" -c "select 1"' sh "$DB_HOST" "$1" "$DB_NAME" 2>&1 >/dev/null)" && return 1
  grep -q 'password authentication failed' <<<"$err"
}

# kv_put <path> <json>: writes the whole entry from stdin, check-and-set on
# the version read (refuses if someone wrote in between).
kv_put() {
  local version
  version="$(bao kv metadata get -format=json -mount=atsapbx "$1" 2>/dev/null | jq -r '.data.current_version // 0')"
  printf '%s' "$2" | bao kv put -mount=atsapbx -cas="$version" "$1" - >/dev/null
}

ready_marker() {
  [ -n "$AGENT_CTR" ] || return 0
  docker cp "$AGENT_CTR:/run/atsapbx/secrets/.ready" - 2>/dev/null | tar -xO 2>/dev/null || true
}

# restart_agent_until <pattern...>: restarts the app's Agent and waits up to
# 2 minutes for .ready to differ from before and to contain every pattern.
restart_agent_until() {
  [ -n "$AGENT_CTR" ] || die "the app's Agent is not running"
  local before now ok
  before="$(ready_marker)"
  docker restart "$AGENT_CTR" >/dev/null
  for _ in $(seq 1 60); do
    now="$(ready_marker)" ok=1
    [ -n "$now" ] && [ "$now" != "$before" ] || ok=0
    for p in "$@"; do grep -qF -- "$p" <<<"$now" || ok=0; done
    [ "$ok" -eq 0 ] || { echo "the app's Agent rendered the new database passwords"; return 0; }
    sleep 2
  done
  die "the app's Agent did not render the new passwords within 2 minutes (docker logs ${AGENT_CTR})"
}

wait_ready() {
  [ -n "$SITE" ] || return 0
  for _ in $(seq 1 60); do
    if curl -fsS -o /dev/null "https://${SITE}/readyz"; then echo "https://${SITE}/readyz ready"; return 0; fi
    sleep 2
  done
  die "https://${SITE}/readyz not ready within 2 minutes"
}

rotation_of() { bao read -format=json "database/static-roles/$1" | jq -r '.data.last_vault_rotation'; }

# --- steps -----------------------------------------------------------------

prepare() {
  echo "== ${ROTATOR}: first password"
  if exists "database/config/$CONN"; then
    echo "already enabled (database/config/${CONN} exists): nothing to do"
    return
  fi
  local have
  have="$(bao kv get -format=json -mount=atsapbx deploy/postgres)" || die "atsapbx/deploy/postgres missing (bao-migrate-secrets.sh)"
  if [ -n "$(jq -r '.data.data.bao_rotator_password // empty' <<<"$have")" ]; then
    echo "atsapbx/deploy/postgres: bao_rotator_password already there (unchanged)"
  else
    ROTATOR_PW="$(openssl rand -base64 36 | tr '+/' '-_' | tr -d '=\n')"
    export ROTATOR_PW
    kv_put deploy/postgres "$(jq -cS '.data.data + {bao_rotator_password: env.ROTATOR_PW}' <<<"$have")"
    ROTATOR_PW=""
    echo "atsapbx/deploy/postgres: bao_rotator_password written"
  fi
  echo "next: deploy (the privileged stage creates ${ROTATOR}), then bao-db-static.sh --env ${ENV_NAME} --enable"
}

enable() {
  role_exists "$ROTATOR" || die "role ${ROTATOR} missing: run --prepare, then deploy, then --enable"
  local have
  have="$(bao kv get -format=json -mount=atsapbx deploy/postgres)" || die "atsapbx/deploy/postgres missing"

  echo "== database/config/${CONN}"
  ROTATOR_PW="$(jq -r '.data.data.bao_rotator_password // empty' <<<"$have")"
  if exists "database/config/$CONN"; then
    echo "exists (unchanged)"
  else
    [ -n "$ROTATOR_PW" ] || die "no bao_rotator_password in atsapbx/deploy/postgres: run --prepare, then deploy"
    login "$ROTATOR" "$ROTATOR_PW" || die "${ROTATOR} refuses its first password (did the deploy run after --prepare?)"
    printf '%s' "$ROTATOR_PW" | bao write "database/config/$CONN" plugin_name=postgresql-database-plugin \
      allowed_roles=app,worker username="$ROTATOR" password=- password_authentication=scram-sha-256 \
      verify_connection=true \
      connection_url="postgresql://{{username}}:{{password}}@${DB_HOST}:5432/${DB_NAME}?sslmode=disable" >/dev/null
    echo "configured with ${ROTATOR}'s first password"
  fi
  # rotate-root whenever the first password still logs in: also on a re-run
  # after a run that stopped between the config and rotate-root. The first
  # password leaves KV only once Postgres refuses it.
  if [ -n "$ROTATOR_PW" ]; then
    # Always (repeating it is harmless): a failed login check must never be
    # what skips it.
    bao write -f "database/rotate-root/$CONN" >/dev/null
    echo "${ROTATOR}'s password rotated by OpenBao (rotate-root)"
    refused "$ROTATOR" "$ROTATOR_PW" || die "${ROTATOR}'s first password is not refused after rotate-root (kept in KV)"
    ROTATOR_PW=""
    kv_put deploy/postgres "$(jq -cS '.data.data | del(.bao_rotator_password)' <<<"$have")"
    echo "atsapbx/deploy/postgres: the first rotator password removed"
  fi

  echo "== static roles (rotation every ${PERIOD})"
  local appdb old_app="" old_worker="" r
  appdb="$(bao kv get -format=json -mount=atsapbx app/database)" || die "atsapbx/app/database missing"
  if [ "$(jq -r '.data.data.source // empty' <<<"$appdb")" != static ]; then
    old_app="$(jq -r '.data.data.app_password // empty' <<<"$appdb")"
    old_worker="$(jq -r '.data.data.worker_password // empty' <<<"$appdb")"
  fi
  for r in app worker; do
    if exists "database/static-roles/$r"; then
      bao write "database/static-roles/$r" db_name="$CONN" username="${PG_ROLE[$r]}" rotation_period="$PERIOD" >/dev/null
      echo "database/static-roles/${r}: exists (rotation_period ${PERIOD})"
    else
      # Creation rotates the password at once: from here until the Agent
      # renders, a new connection waits in the app's pool (28P01, ≤ 60 s).
      bao write "database/static-roles/$r" db_name="$CONN" username="${PG_ROLE[$r]}" rotation_period="$PERIOD" >/dev/null
      echo "database/static-roles/${r}: created (${PG_ROLE[$r]}'s password rotated)"
    fi
  done

  if [ "$(jq -r '.data.data.source // empty' <<<"$appdb")" != static ]; then
    kv_put app/database '{"source":"static"}'
    echo "atsapbx/app/database: source=static (the Agents read database/static-creds)"
    restart_agent_until "# database/app $(rotation_of app)" "# database/worker $(rotation_of worker)"
  else
    echo "atsapbx/app/database: already source=static"
  fi
  wait_ready

  echo "== checks"
  for r in app worker; do
    login "${PG_ROLE[$r]}" "$(bao read -field=password "database/static-creds/$r")" \
      || die "${PG_ROLE[$r]} refuses its static-creds password"
  done
  [ -z "$old_app" ] || refused atsapbx_app "$old_app" || die "atsapbx_app's old password is not refused"
  [ -z "$old_worker" ] || refused atsap_outbox_worker "$old_worker" || die "atsap_outbox_worker's old password is not refused"
  old_app="" old_worker=""
  echo "static roles in charge: both roles accept only OpenBao's current passwords"
}

rotate_now() {
  local r old_app old_worker
  for r in app worker; do exists "database/static-roles/$r" || die "no static role ${r}: run --enable first"; done
  old_app="$(bao read -field=password database/static-creds/app)"
  old_worker="$(bao read -field=password database/static-creds/worker)"
  echo "== rotate now"
  for r in app worker; do
    bao write -f "database/rotate-role/$r" >/dev/null
    echo "database/rotate-role/${r}: rotated"
  done
  restart_agent_until "# database/app $(rotation_of app)" "# database/worker $(rotation_of worker)"
  wait_ready
  refused atsapbx_app "$old_app" || die "atsapbx_app's previous password is not refused"
  refused atsap_outbox_worker "$old_worker" || die "atsap_outbox_worker's previous password is not refused"
  old_app="" old_worker=""
  for r in app worker; do
    login "${PG_ROLE[$r]}" "$(bao read -field=password "database/static-creds/$r")" || die "${PG_ROLE[$r]} refuses its new password"
  done
  echo "rotated: previous passwords refused, the app on the new ones"
}

# --enable and --rotate-now change role passwords: never while a deploy or
# an engine rotation runs (their privileged stage could set the app roles
# from KV right after the static roles took them over).
if [ "$STEP" != prepare ]; then
  # Created as the stack's owner if missing: a root-owned lock file would
  # lock the deploy user out of its own deploys.
  [ -e "$STACK_DIR/.stack.lock" ] || install -m 0644 -o "$(stat -c %u "$STACK_DIR")" -g "$(stat -c %g "$STACK_DIR")" \
    /dev/null "$STACK_DIR/.stack.lock"
  exec 9>> "$STACK_DIR/.stack.lock"
  flock -n 9 || die "a deploy or a rotation holds ${STACK_DIR}/.stack.lock; try again when it ends"
fi

case "$STEP" in
  prepare) prepare ;;
  enable) enable ;;
  rotate-now) rotate_now ;;
esac
